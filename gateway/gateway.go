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
	// annotationReplicas (opcional): quantas réplicas o app ganha ao acordar. Padrão 1.
	annotationReplicas = "gateway/replicas"
	maxWakeReplicas    = 10
	// annotationDescription (opcional): texto livre sobre o app, mostrado no painel.
	annotationDescription = "kubernetes.io/description"
)

// app é um Deployment publicado pelo gateway.
type app struct {
	name, namespace, host string
	port                  int
	target                string // host:porta do Service
	selector              labels.Selector
	selectorKey           string
	proxy                 *httputil.ReverseProxy

	mu          sync.Mutex
	active      int64                      // requisições em andamento
	last        time.Time                  // referência do tempo ocioso: fim da última requisição (ou início do gateway)
	lastRequest time.Time                  // zero se nenhuma requisição desde que o gateway subiu
	done        [rateWindow + 1]rateBucket // requisições terminadas por segundo, para requestsPerSecond

	// scaling serializa as decisões de escala do app: quem acorda e o reaper
	// nunca decidem ao mesmo tempo.
	scaling sync.Mutex
	// down fica true depois que o gateway escalou o app para 0, até o cache
	// mostrar spec.replicas=0 ou o app ser acordado. Cobre o atraso do watch.
	down atomic.Bool
}

// rateWindow é a janela, em segundos inteiros já fechados, de requestsPerSecond.
const rateWindow = 10

type rateBucket struct {
	sec int64 // segundo Unix deste balde
	n   int64 // requisições terminadas nele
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

// countDone soma uma requisição terminada no balde do segundo de t. Chamar com a.mu travado.
func (a *app) countDone(t time.Time) {
	sec := t.Unix()
	b := &a.done[sec%int64(len(a.done))]
	if b.sec != sec {
		*b = rateBucket{sec: sec}
	}
	b.n++
}

// rate é a média de requisições terminadas por segundo nos rateWindow segundos
// fechados antes de now. O segundo corrente fica de fora: ainda está incompleto.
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

	// resolve dá o endereço do Service do app. Nos testes aponta para um servidor local.
	resolve   func(namespace, name string, port int) string
	transport http.RoundTripper
	pollEvery time.Duration

	mu     sync.RWMutex
	apps   map[string]*app   // por host
	warned map[string]string // Deployment → último aviso, para não repetir no log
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
	p := httputil.NewSingleHostReverseProxy(&url.URL{Scheme: "http", Host: target})
	p.Transport = g.transport
	p.ErrorHandler = func(w http.ResponseWriter, r *http.Request, err error) {
		if errors.Is(err, context.Canceled) {
			return // o cliente desistiu
		}
		log.Printf("%s: proxy: %v", a.key(), err)
		w.WriteHeader(http.StatusBadGateway)
	}
	a.proxy = p
	return a
}

// rebuild refaz a tabela de rotas a partir do cache. Apps que não mudaram
// mantêm os contadores.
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
			g.warn(key, "sem as annotations gateway/host e gateway/port; ignorado")
			continue
		case err != nil || port < 1 || port > 65535:
			g.warn(key, "gateway/port inválida ("+portStr+"); ignorado")
			continue
		case owner[host] != "":
			g.warn(key, "host "+host+" já é de "+owner[host]+"; ignorado")
			continue
		}
		sel, err := metav1.LabelSelectorAsSelector(d.Spec.Selector)
		if err != nil {
			g.warn(key, "seletor inválido: "+err.Error())
			continue
		}
		g.warn(key, "")
		owner[host] = key
		if old, ok := g.apps[host]; ok && old.key() == key && old.port == port && old.selectorKey == sel.String() {
			apps[host] = old
			continue
		}
		apps[host] = g.newApp(d, host, port, sel)
		log.Printf("%s: publicado em %s → %s", key, host, apps[host].target)
	}
	for host, old := range g.apps {
		if apps[host] != old {
			if cur, ok := apps[host]; !ok || cur.key() != old.key() {
				log.Printf("%s: rota %s removida", old.key(), host)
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

// warn loga só quando o aviso do Deployment muda. msg vazio limpa o aviso.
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
	if err != nil {
		if r.Context().Err() == nil {
			log.Printf("%s: não acordou: %v", a.key(), err)
		}
		w.Header().Set("Retry-After", "5")
		http.Error(w, "serviço indisponível", http.StatusServiceUnavailable)
		return
	}
	a.proxy.ServeHTTP(w, r)
}

// cachedReady diz, pelo cache, se o app tem réplica pedida e pronta.
func (g *gateway) cachedReady(a *app) bool {
	d := g.cache.deployment(a.namespace, a.name)
	return d != nil && desiredReplicas(d) >= 1 && d.Status.ReadyReplicas >= 1
}

// wake garante que o app tem réplica pronta. No caminho comum (app ligado)
// só consulta o cache; a API só é chamada quando é preciso escalar.
func (g *gateway) wake(ctx context.Context, a *app) error {
	a.scaling.Lock()
	if !a.down.Load() && g.cachedReady(a) {
		a.scaling.Unlock()
		return nil
	}
	err := g.scaleUp(ctx, a)
	a.scaling.Unlock()
	if err != nil {
		return err
	}
	return g.waitReady(ctx, a)
}

// waitReady espera o cache mostrar réplica pronta e a porta do Service aceitar conexão.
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

// wakeReplicas lê gateway/replicas: inteiro de 1 a maxWakeReplicas. Ausente ou
// inválida vale 1, para um erro de digitação não deixar o app sem acordar.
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

// scaleUp acorda o Deployment com gateway/replicas réplicas (padrão 1). Só mexe
// em app com 0 réplicas: não reduz nem aumenta quem já está ligado.
// Chamar com a.scaling travado.
func (g *gateway) scaleUp(ctx context.Context, a *app) error {
	api := g.k8s.AppsV1().Deployments(a.namespace)
	s, err := api.GetScale(ctx, a.name, metav1.GetOptions{})
	if err != nil {
		return err
	}
	if s.Spec.Replicas < 1 {
		s.Spec.Replicas = wakeReplicas(g.cache.deployment(a.namespace, a.name))
		if _, err := api.UpdateScale(ctx, a.name, s, metav1.UpdateOptions{}); err != nil {
			return err
		}
		log.Printf("%s: escalado para %d", a.key(), s.Spec.Replicas)
	}
	a.down.Store(false)
	return nil
}

// scaleDown leva o Deployment a 0. Chamar com a.scaling travado.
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
		log.Printf("%s: ocioso, escalado para 0", a.key())
	}
	a.down.Store(true)
	return nil
}

// reapOnce desliga os apps ociosos. Só chama a API para quem o cache mostra ligado.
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
			a.down.Store(false) // o cache já alcançou a escala para 0
		}
		c := a.counters()
		if !a.down.Load() && desired > 0 && c.active == 0 && time.Since(c.last) >= g.cfg.IdleTimeout {
			cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			if err := g.scaleDown(cctx, a); err != nil {
				log.Printf("%s: escala para 0: %v", a.key(), err)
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
