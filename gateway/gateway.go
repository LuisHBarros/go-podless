package main

import (
	"context"
	"errors"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/client-go/kubernetes"
)

const (
	annotationHost = "gateway/host"
	annotationPort = "gateway/port"
	// annotationReplicas (optional): how many replicas the app gets on wake-up. Default 1.
	annotationReplicas = "gateway/replicas"
	maxWakeReplicas    = 10
	// annotationDescription (optional): free text about the app, shown on the dashboard.
	annotationDescription = "kubernetes.io/description"
)

// app is a Deployment published by the gateway.
type app struct {
	name, namespace, host string
	port                  int
	target                string // host:port of the Service
	selector              labels.Selector
	selectorKey           string
	proxy                 *httputil.ReverseProxy
	next                  atomic.Uint64 // round-robin position over the app's ready endpoints

	mu          sync.Mutex
	active      int64                      // requests in flight
	last        time.Time                  // idle-time reference: end of the last request (or gateway start)
	lastRequest time.Time                  // zero if no request since the gateway started
	done        [rateWindow + 1]rateBucket // finished requests per second, for requestsPerSecond

	// scaling serializes the app's scaling decisions: the waker and the reaper
	// never decide at the same time.
	scaling sync.Mutex
	// down is true after the gateway scaled the app to 0, until the cache shows
	// spec.replicas=0 or the app is woken up. Covers the watch delay.
	down atomic.Bool
	// hold is the replica count someone set by hand through /control/, or -1 (noHold) when the
	// gateway scales the app on its own. While held, the reaper leaves the app alone, and an app
	// held at 0 answers 503 instead of waking up. Lives in memory: a restart clears it.
	hold atomic.Int32
}

// noHold marks an app the gateway scales on its own (no manual hold).
const noHold = -1

// held returns the manual replica count, or noHold.
func (a *app) held() int32 { return a.hold.Load() }

// rateWindow is the requestsPerSecond window, in whole, already-closed seconds.
const rateWindow = 10

type rateBucket struct {
	sec int64 // Unix second of this bucket
	n   int64 // requests finished in it
}

func (a *app) key() string { return a.namespace + "/" + a.name }

func (a *app) begin() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.active++
	a.last = time.Now()
	a.lastRequest = a.last
}

func (a *app) end() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.active--
	a.last = time.Now()
	a.countDone(a.last)
}

// countDone adds a finished request to the bucket for t's second. Call with a.mu held.
func (a *app) countDone(t time.Time) {
	sec := t.Unix()
	b := &a.done[sec%int64(len(a.done))]
	if b.sec != sec {
		*b = rateBucket{sec: sec}
	}
	b.n++
}

// rate is the average of finished requests per second over the rateWindow
// closed seconds before now. The current second is left out: it is incomplete.
func (a *app) rate(now time.Time) float64 {
	a.mu.Lock()
	defer a.mu.Unlock()
	cur := now.Unix()
	var n int64
	for _, b := range a.done {
		if age := cur - b.sec; age >= 1 && age <= rateWindow {
			n += b.n
		}
	}
	return float64(n) / rateWindow
}

type counters struct {
	active      int64
	last        time.Time
	lastRequest time.Time
}

func (a *app) counters() counters {
	a.mu.Lock()
	defer a.mu.Unlock()
	return counters{a.active, a.last, a.lastRequest}
}

type gateway struct {
	cfg     config
	k8s     kubernetes.Interface
	cache   *clusterCache
	metrics *metricsCache

	// resolve returns the address of the app's Service. In tests it points to a local server.
	resolve   func(namespace, name string, port int) string
	transport http.RoundTripper
	pollEvery time.Duration

	mu     sync.RWMutex
	apps   map[string]*app   // by host
	warned map[string]string // Deployment → last warning, to avoid repeating it in the log

	authFailures failureLog // rejected /control/ tokens, logged at most once a minute

	// waiting counts requests held while an app wakes up, across all apps. Each one is a
	// goroutine and an open connection, so cfg.MaxWakeWaiters caps it to bound memory.
	waiting    atomic.Int64
	turnedAway failureLog // requests answered 503 because waiting was full, logged at most once a minute

	load loadTester // load tests started from the dashboard (loadtest.go)
	// loadTarget overrides the address load tests are sent to; nil means the gateway's own app
	// port on the loopback address. Set in tests.
	loadTarget *url.URL
}

func newGateway(cfg config, k8s kubernetes.Interface, cc *clusterCache, mc *metricsCache) *gateway {
	return &gateway{
		cfg:     cfg,
		k8s:     k8s,
		cache:   cc,
		metrics: mc,
		resolve: func(ns, name string, port int) string {
			return net.JoinHostPort(name+"."+ns+".svc.cluster.local", strconv.Itoa(port))
		},
		transport: &http.Transport{
			DialContext:           (&net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
			MaxIdleConns:          200,
			MaxIdleConnsPerHost:   32,
			IdleConnTimeout:       90 * time.Second,
			ExpectContinueTimeout: time.Second,
		},
		pollEvery: 250 * time.Millisecond,
		apps:      map[string]*app{},
		warned:    map[string]string{},
	}
}

func (g *gateway) newApp(d *appsv1.Deployment, host string, port int, sel labels.Selector) *app {
	target := g.resolve(d.Namespace, d.Name, port)
	a := &app{
		name:        d.Name,
		namespace:   d.Namespace,
		host:        host,
		port:        port,
		target:      target,
		selector:    sel,
		selectorKey: sel.String(),
		last:        time.Now(),
	}
	a.hold.Store(noHold)
	p := httputil.NewSingleHostReverseProxy(&url.URL{Scheme: "http", Host: target})
	director := p.Director
	p.Director = func(r *http.Request) {
		director(r)
		r.URL.Host = g.upstream(a)
	}
	p.Transport = g.transport
	p.ErrorHandler = func(w http.ResponseWriter, r *http.Request, err error) {
		if errors.Is(err, context.Canceled) {
			return // the client gave up
		}
		log.Printf("%s: proxy: %v", a.key(), err)
		w.WriteHeader(http.StatusBadGateway)
	}
	a.proxy = p
	return a
}

// rebuild recomputes the routing table from the cache. Apps that did not
// change keep their counters.
func (g *gateway) rebuild() {
	g.mu.Lock()
	defer g.mu.Unlock()
	deps := g.cache.deployments()
	apps := make(map[string]*app, len(deps))
	owner := map[string]string{}
	seen := map[string]bool{}
	for _, d := range deps {
		key := d.Namespace + "/" + d.Name
		seen[key] = true
		host := strings.ToLower(strings.TrimSpace(d.Annotations[annotationHost]))
		portStr := strings.TrimSpace(d.Annotations[annotationPort])
		port, err := strconv.Atoi(portStr)
		switch {
		case host == "" || portStr == "":
			g.warn(key, "missing gateway/host and gateway/port annotations; ignored")
			continue
		case err != nil || port < 1 || port > 65535:
			g.warn(key, "invalid gateway/port ("+portStr+"); ignored")
			continue
		case owner[host] != "":
			g.warn(key, "host "+host+" already belongs to "+owner[host]+"; ignored")
			continue
		}
		sel, err := metav1.LabelSelectorAsSelector(d.Spec.Selector)
		if err != nil {
			g.warn(key, "invalid selector: "+err.Error())
			continue
		}
		g.warn(key, "")
		owner[host] = key
		if old, ok := g.apps[host]; ok && old.key() == key && old.port == port && old.selectorKey == sel.String() {
			apps[host] = old
			continue
		}
		apps[host] = g.newApp(d, host, port, sel)
		if old, ok := g.byKey(key); ok {
			// Same Deployment, new host, port or selector: keep the manual hold.
			apps[host].hold.Store(old.held())
		}
		log.Printf("%s: published at %s → %s", key, host, apps[host].target)
	}
	for host, old := range g.apps {
		if apps[host] != old {
			if cur, ok := apps[host]; !ok || cur.key() != old.key() {
				log.Printf("%s: route %s removed", old.key(), host)
			}
		}
	}
	for key := range g.warned {
		if !seen[key] {
			delete(g.warned, key)
		}
	}
	g.apps = apps
}

// warn logs only when the Deployment's warning changes. An empty msg clears it.
func (g *gateway) warn(key, msg string) {
	if g.warned[key] == msg {
		return
	}
	if msg == "" {
		delete(g.warned, key)
		return
	}
	g.warned[key] = msg
	log.Printf("%s: %s", key, msg)
}

// byKey finds an app by namespace/name. Call with g.mu held.
func (g *gateway) byKey(key string) (*app, bool) {
	for _, a := range g.apps {
		if a.key() == key {
			return a, true
		}
	}
	return nil, false
}

// lookupKey finds an app by namespace and Deployment name.
func (g *gateway) lookupKey(namespace, name string) (*app, bool) {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.byKey(namespace + "/" + name)
}

func (g *gateway) lookup(host string) (*app, bool) {
	g.mu.RLock()
	defer g.mu.RUnlock()
	a, ok := g.apps[host]
	return a, ok
}

func (g *gateway) snapshot() []*app {
	g.mu.RLock()
	defer g.mu.RUnlock()
	list := make([]*app, 0, len(g.apps))
	for _, a := range g.apps {
		list = append(list, a)
	}
	return list
}

func requestHost(r *http.Request) string {
	host := r.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	return strings.ToLower(strings.TrimSuffix(host, "."))
}

func (g *gateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	a, ok := g.lookup(requestHost(r))
	if !ok {
		http.NotFound(w, r)
		return
	}
	a.begin()
	defer a.end()

	ctx, cancel := context.WithTimeout(r.Context(), g.cfg.WakeTimeout)
	err := g.wake(ctx, a)
	cancel()
	if errors.Is(err, errHeldStopped) {
		http.Error(w, "service stopped by the administrator", http.StatusServiceUnavailable)
		return
	}
	if errors.Is(err, errTooManyWaiters) {
		g.turnedAway.note("cold start: answered %d request(s) with 503 because GATEWAY_MAX_WAKE_WAITERS requests were already waiting")
		w.Header().Set("Retry-After", "5")
		http.Error(w, "service is starting; try again shortly", http.StatusServiceUnavailable)
		return
	}
	if err != nil {
		if r.Context().Err() == nil {
			log.Printf("%s: did not wake up: %v", a.key(), err)
		}
		w.Header().Set("Retry-After", "5")
		http.Error(w, "service unavailable", http.StatusServiceUnavailable)
		return
	}
	a.proxy.ServeHTTP(w, r)
}

// upstream picks where a request to the app goes. With ready endpoints in the
// cache it takes the next one in round-robin order, so every replica gets its
// share. Sending to the Service instead would pin the load to a few pods: the
// gateway reuses keep-alive connections and kube-proxy balances per connection,
// not per request. With no endpoint information it falls back to the Service.
func (g *gateway) upstream(a *app) string {
	if g.cache == nil {
		return a.target
	}
	eps := g.cache.endpoints(a.namespace, a.name, a.port)
	if len(eps) == 0 {
		return a.target
	}
	return eps[(a.next.Add(1)-1)%uint64(len(eps))]
}

// cachedReady reports, from the cache, whether the app has a requested and ready replica.
func (g *gateway) cachedReady(a *app) bool {
	d := g.cache.deployment(a.namespace, a.name)
	return d != nil && desiredReplicas(d) >= 1 && d.Status.ReadyReplicas >= 1
}

// wake makes sure the app has a ready replica. On the common path (app running)
// it only reads the cache; the API is called only when scaling is needed.
//
// A request that has to wait, for the scale call or for the pod, first takes a slot from
// g.waiting. With every slot taken it gets errTooManyWaiters at once instead of waiting.
func (g *gateway) wake(ctx context.Context, a *app) error {
	// Fast path. TryLock fails only while another request scales the app or the reaper checks
	// it; that request may have to wait, so it goes the slow way and takes a slot.
	if a.scaling.TryLock() {
		ready, err := g.readyLocked(a)
		a.scaling.Unlock()
		if ready || err != nil {
			return err
		}
	}
	if !g.admitWaiter() {
		return errTooManyWaiters
	}
	defer g.waiting.Add(-1)

	a.scaling.Lock()
	ready, err := g.readyLocked(a)
	if ready || err != nil {
		a.scaling.Unlock()
		return err
	}
	err = g.scaleUp(ctx, a)
	a.scaling.Unlock()
	if err != nil {
		return err
	}
	return g.waitReady(ctx, a)
}

// readyLocked reports whether the app can take the request now. Call with a.scaling held.
func (g *gateway) readyLocked(a *app) (bool, error) {
	if a.held() == 0 {
		return false, errHeldStopped
	}
	return !a.down.Load() && g.cachedReady(a), nil
}

// admitWaiter takes a slot in g.waiting, or reports false when all cfg.MaxWakeWaiters are taken.
// The caller gives the slot back with g.waiting.Add(-1).
func (g *gateway) admitWaiter() bool {
	if g.waiting.Add(1) > int64(g.cfg.MaxWakeWaiters) {
		g.waiting.Add(-1)
		return false
	}
	return true
}

// waitReady waits for the cache to show a ready replica and the Service port to accept connections.
func (g *gateway) waitReady(ctx context.Context, a *app) error {
	dialer := net.Dialer{Timeout: time.Second}
	t := time.NewTicker(g.pollEvery)
	defer t.Stop()
	for {
		if g.cachedReady(a) {
			conn, err := dialer.DialContext(ctx, "tcp", a.target)
			if err == nil {
				return conn.Close()
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
		}
	}
}

// wakeReplicas reads gateway/replicas: an integer from 1 to maxWakeReplicas.
// Missing or invalid means 1, so a typo never keeps the app from waking up.
func wakeReplicas(d *appsv1.Deployment) int32 {
	if d == nil {
		return 1
	}
	n, err := strconv.Atoi(strings.TrimSpace(d.Annotations[annotationReplicas]))
	if err != nil || n < 1 {
		return 1
	}
	return int32(min(n, maxWakeReplicas))
}

// errHeldStopped: the app was stopped by hand and stays at 0 until released.
var errHeldStopped = errors.New("stopped by hand")

// errTooManyWaiters: cfg.MaxWakeWaiters requests are already waiting on cold starts.
var errTooManyWaiters = errors.New("too many requests waiting on a cold start")

// scaleUp wakes the Deployment with gateway/replicas replicas (default 1), or with the manual
// hold when there is one. It
// only touches apps at 0 replicas: it never scales a running app up or down.
// Call with a.scaling held.
func (g *gateway) scaleUp(ctx context.Context, a *app) error {
	api := g.k8s.AppsV1().Deployments(a.namespace)
	s, err := api.GetScale(ctx, a.name, metav1.GetOptions{})
	if err != nil {
		return err
	}
	if s.Spec.Replicas < 1 {
		s.Spec.Replicas = wakeReplicas(g.cache.deployment(a.namespace, a.name))
		if n := a.held(); n >= 1 {
			s.Spec.Replicas = n
		}
		if _, err := api.UpdateScale(ctx, a.name, s, metav1.UpdateOptions{}); err != nil {
			return err
		}
		log.Printf("%s: scaled to %d", a.key(), s.Spec.Replicas)
	}
	a.down.Store(false)
	return nil
}

// scaleDown takes the Deployment to 0. Call with a.scaling held.
func (g *gateway) scaleDown(ctx context.Context, a *app) error {
	api := g.k8s.AppsV1().Deployments(a.namespace)
	s, err := api.GetScale(ctx, a.name, metav1.GetOptions{})
	if err != nil {
		return err
	}
	if s.Spec.Replicas != 0 {
		s.Spec.Replicas = 0
		if _, err := api.UpdateScale(ctx, a.name, s, metav1.UpdateOptions{}); err != nil {
			return err
		}
		log.Printf("%s: idle, scaled to 0", a.key())
	}
	a.down.Store(true)
	return nil
}

// reapOnce shuts down idle apps. It only calls the API for apps the cache shows running.
func (g *gateway) reapOnce(ctx context.Context) {
	for _, a := range g.snapshot() {
		a.scaling.Lock()
		d := g.cache.deployment(a.namespace, a.name)
		if d == nil {
			a.scaling.Unlock()
			continue
		}
		desired := desiredReplicas(d)
		if desired == 0 {
			a.down.Store(false) // the cache has caught up with the scale to 0
		}
		if a.held() != noHold {
			a.scaling.Unlock() // held by hand: the idle timeout does not apply
			continue
		}
		c := a.counters()
		if !a.down.Load() && desired > 0 && c.active == 0 && time.Since(c.last) >= g.cfg.IdleTimeout {
			cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			if err := g.scaleDown(cctx, a); err != nil {
				log.Printf("%s: scale to 0: %v", a.key(), err)
			}
			cancel()
		}
		a.scaling.Unlock()
	}
}

func (g *gateway) reap(ctx context.Context) {
	t := time.NewTicker(g.cfg.ReapInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			g.reapOnce(ctx)
		}
	}
}
