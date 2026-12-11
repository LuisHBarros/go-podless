package main

// Load tests from the dashboard, behind the same control token as manual scaling (control.go).
//
//	POST   /control/apps/{namespace}/{name}/loadtest  {"requests": N, "concurrency": C, "rampSeconds": R, "path": "/"}
//	                                                  → 202, starts a run against that app
//	GET    /control/loadtest                          → the run in progress, or the last one
//	DELETE /control/loadtest                          → stops the run in progress
//
// The gateway sends the requests to its own app port on the loopback address, with the app's Host
// header, so they take the same path as real traffic through the gateway (wake-up included) and
// can only reach apps the gateway publishes. They do not go through the proxy or TLS in front of
// the gateway. Only one run at a time, the request count is capped (maxLoadRequests) and so are the
// concurrency, the ramp and the length of a run.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/LuisHBarros/go-podless/loadtest/bench"
)

const (
	defaultLoadRequests    = 1000
	maxLoadRequests        = 100000
	defaultLoadConcurrency = 50
	maxLoadConcurrency     = 200
	maxLoadRamp            = time.Minute
	// maxLoadDuration stops a run that is still going after this long, whatever is left.
	maxLoadDuration = 15 * time.Minute
	maxLoadPath     = 200
)

// loadRun is one load test. The fields set at the start never change; the rest is guarded by
// loadTester.mu.
type loadRun struct {
	id                    int64
	namespace, name, host string
	path                  string
	requests, concurrency int
	ramp                  time.Duration
	started               time.Time
	done                  atomic.Int64 // finished requests, for the progress bar
	cancel                context.CancelFunc

	finished time.Time // zero while running
	stopped  bool      // someone pressed Stop
	result   *bench.Result
}

// loadTester holds the run in progress, or the last one, so a reloaded dashboard finds it again.
type loadTester struct {
	mu   sync.Mutex
	last *loadRun
	ids  int64
}

type loadRequest struct {
	Requests    *int   `json:"requests"`
	Concurrency *int   `json:"concurrency"`
	RampSeconds *int   `json:"rampSeconds"`
	Path        string `json:"path"`
}

// loadState is what GET /control/loadtest answers.
type loadState struct {
	// State is "idle" (no run since the gateway started), "running", "done" or "stopped".
	State          string      `json:"state"`
	ID             int64       `json:"id,omitempty"`
	Namespace      string      `json:"namespace,omitempty"`
	Name           string      `json:"name,omitempty"`
	Host           string      `json:"host,omitempty"`
	Path           string      `json:"path,omitempty"`
	Requests       int         `json:"requests,omitempty"`
	Concurrency    int         `json:"concurrency,omitempty"`
	RampSeconds    int         `json:"rampSeconds,omitempty"`
	StartedAt      *time.Time  `json:"startedAt,omitempty"`
	FinishedAt     *time.Time  `json:"finishedAt,omitempty"`
	Done           int64       `json:"done"`
	ElapsedSeconds float64     `json:"elapsedSeconds"`
	Result         *loadResult `json:"result,omitempty"`
	MaxRequests    int         `json:"maxRequests"`
	MaxConcurrency int         `json:"maxConcurrency"`
}

type loadResult struct {
	Sent     int            `json:"sent"`
	OK       int            `json:"ok"`
	Failed   int            `json:"failed"`
	Statuses map[string]int `json:"statuses"` // HTTP status → count
	Errors   map[string]int `json:"errors"`   // transport error kind → count
	// First is the request sent alone before the load: the cold start, if the app was asleep.
	First             loadFirst   `json:"first"`
	LatencyMs         loadLatency `json:"latencyMs"`
	RequestsPerSecond float64     `json:"requestsPerSecond"`
	Bytes             int64       `json:"bytes"`
	Interrupted       bool        `json:"interrupted"`
}

type loadFirst struct {
	Status int     `json:"status,omitempty"`
	Error  string  `json:"error,omitempty"`
	Ms     float64 `json:"ms"`
}

type loadLatency struct {
	P50 float64 `json:"p50"`
	P95 float64 `json:"p95"`
	P99 float64 `json:"p99"`
	Max float64 `json:"max"`
}

func ms(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }

func (g *gateway) registerLoadTest(mux *http.ServeMux) {
	mux.Handle("POST /control/apps/{namespace}/{name}/loadtest", g.controlAuth(http.HandlerFunc(g.handleLoadStart)))
	mux.Handle("GET /control/loadtest", g.controlAuth(http.HandlerFunc(g.handleLoadState)))
	mux.Handle("DELETE /control/loadtest", g.controlAuth(http.HandlerFunc(g.handleLoadStop)))
}

func (g *gateway) handleLoadStart(w http.ResponseWriter, r *http.Request) {
	a, ok := g.controlApp(w, r)
	if !ok {
		return
	}
	if mt, _, err := mime.ParseMediaType(r.Header.Get(headerContentType)); err != nil || mt != "application/json" {
		controlError(w, http.StatusUnsupportedMediaType, "send a JSON body with Content-Type: application/json")
		return
	}
	var req loadRequest
	dec := json.NewDecoder(io.LimitReader(r.Body, 1<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		controlError(w, http.StatusBadRequest, `send {"requests": N}`)
		return
	}
	cfg, msg := g.loadConfig(a, req)
	if msg != "" {
		controlError(w, http.StatusBadRequest, msg)
		return
	}
	run, ok := g.load.start(g.runContext(), a, cfg)
	if !ok {
		controlError(w, http.StatusConflict, "a load test is already running; stop it or wait for it to finish")
		return
	}
	log.Printf("%s: load test started by hand: %d requests, %d in flight", a.key(), run.requests, run.concurrency)
	w.Header().Set(headerContentType, jsonContentType)
	w.WriteHeader(http.StatusAccepted)
	_ = json.NewEncoder(w).Encode(g.load.state())
}

func (g *gateway) handleLoadState(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, g.load.state())
}

func (g *gateway) handleLoadStop(w http.ResponseWriter, r *http.Request) {
	if g.load.stop() {
		log.Print("load test stopped by hand")
	}
	writeJSON(w, g.load.state())
}

// loadConfig checks the request and turns it into a bench.Config aimed at the gateway's own app
// port. It returns a message for the caller when a value is out of range.
func (g *gateway) loadConfig(a *app, req loadRequest) (bench.Config, string) {
	n, c, ramp := defaultLoadRequests, defaultLoadConcurrency, 0
	if req.Requests != nil {
		n = *req.Requests
	}
	if req.Concurrency != nil {
		c = *req.Concurrency
	}
	if req.RampSeconds != nil {
		ramp = *req.RampSeconds
	}
	switch {
	case n < 1 || n > maxLoadRequests:
		return bench.Config{}, fmt.Sprintf("requests must be between 1 and %d", maxLoadRequests)
	case c < 1 || c > maxLoadConcurrency:
		return bench.Config{}, fmt.Sprintf("concurrency must be between 1 and %d", maxLoadConcurrency)
	case ramp < 0 || time.Duration(ramp)*time.Second > maxLoadRamp:
		return bench.Config{}, fmt.Sprintf("rampSeconds must be between 0 and %d", int(maxLoadRamp/time.Second))
	}
	if c > n {
		c = n
	}
	base, err := g.loadBase()
	if err != nil {
		return bench.Config{}, "the gateway cannot work out its own app address"
	}
	u, msg := loadURL(base, req.Path)
	if msg != "" {
		return bench.Config{}, msg
	}
	return bench.Config{
		URL:         u,
		Host:        a.host,
		Method:      http.MethodGet,
		Total:       n,
		Concurrency: c,
		Ramp:        time.Duration(ramp) * time.Second,
		// Longer than a wake-up, so a slow cold start shows as the gateway's own 503, not a timeout.
		Timeout:   g.cfg.WakeTimeout + 30*time.Second,
		UserAgent: "go-podless-dashboard-loadtest",
	}, ""
}

// loadURL puts an app path on the gateway's own address. Only a path and a query are taken from
// the request, so the requests cannot leave the gateway.
func loadURL(base *url.URL, path string) (*url.URL, string) {
	if path == "" {
		path = "/"
	}
	bad := "path must start with a single / and be at most " + strconv.Itoa(maxLoadPath) + " characters"
	if len(path) > maxLoadPath || !strings.HasPrefix(path, "/") || strings.HasPrefix(path, "//") || strings.ContainsAny(path, "\\#\r\n\t ") {
		return nil, bad
	}
	p, err := url.Parse(path)
	if err != nil || p.Scheme != "" || p.Host != "" || p.User != nil {
		return nil, bad
	}
	u := *base
	u.Path, u.RawPath, u.RawQuery = p.Path, p.RawPath, p.RawQuery
	return &u, ""
}

// loadBase is the gateway's own app port on the loopback address, from GATEWAY_ADDR.
func (g *gateway) loadBase() (*url.URL, error) {
	if g.loadTarget != nil {
		return g.loadTarget, nil
	}
	host, port, err := net.SplitHostPort(g.cfg.Addr)
	if err != nil {
		return nil, err
	}
	if ip := net.ParseIP(host); host == "" || ip == nil || ip.IsUnspecified() {
		host = "127.0.0.1"
	}
	return &url.URL{Scheme: "http", Host: net.JoinHostPort(host, port), Path: "/"}, nil
}

// runContext ends when the gateway shuts down, so a run does not outlive it.
func (g *gateway) runContext() context.Context {
	if g.ctx != nil {
		return g.ctx
	}
	return context.Background()
}

// start begins a run unless one is going. It reports false when one is.
func (l *loadTester) start(parent context.Context, a *app, cfg bench.Config) (*loadRun, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.last != nil && l.last.finished.IsZero() {
		return nil, false
	}
	l.ids++
	ctx, cancel := context.WithTimeout(parent, maxLoadDuration)
	run := &loadRun{
		id: l.ids, namespace: a.namespace, name: a.name, host: cfg.Host,
		path: cfg.URL.RequestURI(), requests: cfg.Total, concurrency: cfg.Concurrency, ramp: cfg.Ramp,
		started: time.Now(), cancel: cancel,
	}
	cfg.Done = &run.done
	l.last = run
	go func() {
		defer cancel()
		client := bench.NewClient(cfg)
		res := bench.Run(ctx, cfg, client)
		client.CloseIdleConnections()
		l.mu.Lock()
		run.result, run.finished = res, time.Now()
		l.mu.Unlock()
		log.Printf("%s/%s: load test finished: %d sent, %d failed", run.namespace, run.name, res.Sent, res.Failed())
	}()
	return run, true
}

// stop cancels the run in progress. It reports whether there was one.
func (l *loadTester) stop() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.last == nil || !l.last.finished.IsZero() {
		return false
	}
	l.last.stopped = true
	l.last.cancel()
	return true
}

func (l *loadTester) state() loadState {
	l.mu.Lock()
	defer l.mu.Unlock()
	st := loadState{State: "idle", MaxRequests: maxLoadRequests, MaxConcurrency: maxLoadConcurrency}
	run := l.last
	if run == nil {
		return st
	}
	started := run.started
	st.ID, st.Namespace, st.Name, st.Host, st.Path = run.id, run.namespace, run.name, run.host, run.path
	st.Requests, st.Concurrency, st.RampSeconds = run.requests, run.concurrency, int(run.ramp/time.Second)
	st.StartedAt, st.Done = &started, run.done.Load()
	switch {
	case run.finished.IsZero():
		st.State = "running"
		st.ElapsedSeconds = time.Since(run.started).Seconds()
	default:
		st.State = "done"
		if run.stopped || run.result.Interrupted {
			st.State = "stopped"
		}
		finished := run.finished
		st.FinishedAt = &finished
		st.ElapsedSeconds = run.finished.Sub(run.started).Seconds()
		st.Result = summarize(run.result)
	}
	return st
}

func summarize(r *bench.Result) *loadResult {
	out := &loadResult{
		Sent: r.Sent, Failed: r.Failed(), Statuses: map[string]int{}, Errors: map[string]int{},
		First:             loadFirst{Status: r.First.Status, Error: r.First.Err, Ms: ms(r.First.Latency)},
		RequestsPerSecond: r.Throughput(), Bytes: r.Bytes, Interrupted: r.Interrupted,
	}
	out.OK = out.Sent - out.Failed
	if r.First.Err == bench.ErrCanceled {
		out.First = loadFirst{Error: r.First.Err}
	}
	for st, n := range r.Statuses {
		out.Statuses[strconv.Itoa(st)] = n
	}
	for e, n := range r.Errors {
		out.Errors[e] = n
	}
	if n := len(r.Latencies); n > 0 {
		out.LatencyMs = loadLatency{P50: ms(r.Percentile(50)), P95: ms(r.Percentile(95)), P99: ms(r.Percentile(99)), Max: ms(r.Latencies[n-1])}
	}
	return out
}
