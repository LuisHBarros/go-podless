// Package bench sends a fixed number of HTTP requests and measures them: one request on its own
// first (the cold start, when the app was at 0 replicas), then the rest with a fixed number in
// flight. The loadtest command and the gateway's load-test button both use it.
package bench

import (
	"context"
	"errors"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// Config says what to send. Check the values before calling Run: it trusts them.
type Config struct {
	URL         *url.URL
	Host        string // Host header; empty sends the URL's host
	Method      string
	Total       int           // requests, the first one included
	Concurrency int           // requests in flight at the same time
	Ramp        time.Duration // spread the start of the workers over this time (0 = all at once)
	Timeout     time.Duration // per request
	UserAgent   string        // empty sends "go-podless-loadtest"
	// Done, when set, counts the requests that finished, the first one included, so a caller can
	// show progress while Run works.
	Done *atomic.Int64
}

// Sample is the outcome of one request: an HTTP status, or a transport error (Status 0, Err set)
// when no response came back.
type Sample struct {
	Status  int
	Err     string
	Latency time.Duration
	Bytes   int64
}

// Result holds everything a summary needs.
type Result struct {
	Config Config
	First  Sample // the request sent alone, before the load
	// Latencies of the requests after the first, sorted. Up to MaxLatencySamples it holds every
	// one of them; past that, an evenly spaced sample (every 2nd, then every 4th, and so on), so a
	// run of any size uses the same memory. Measured and Max stay exact.
	Latencies   []time.Duration
	Measured    int            // requests after the first that finished (len(Latencies) when not sampled)
	Max         time.Duration  // slowest of them
	stride      int            // keep one latency in stride; doubles each time Latencies fills up
	Statuses    map[int]int    // responses per HTTP status
	Errors      map[string]int // transport errors per kind
	Bytes       int64
	Sent        int
	Elapsed     time.Duration // whole run, first request included
	LoadElapsed time.Duration // concurrent phase only
	Interrupted bool          // the context ended before every request was sent
}

// MaxLatencySamples caps how many latencies a Result keeps (8 MiB), whatever the number of requests.
const MaxLatencySamples = 1 << 20

// flushEvery is how many samples a worker collects before it adds them to the shared Result.
const flushEvery = 256

// Run sends one request on its own, so its latency is the cold start when the app was at 0
// replicas, then the remaining cfg.Total-1 with cfg.Concurrency workers. With cfg.Ramp > 0 worker i
// starts at Ramp*i/Concurrency. Canceling ctx stops the run; what was sent is still counted.
func Run(ctx context.Context, cfg Config, client *http.Client) *Result {
	r := &runner{ctx: ctx, cfg: cfg, client: client, remaining: int64(cfg.Total - 1)}
	res := &Result{Config: cfg, Statuses: map[int]int{}, Errors: map[string]int{}, stride: 1}
	r.res = res
	start := time.Now()

	res.First = do(ctx, client, cfg)
	res.add(res.First)
	if res.First.Err != ErrCanceled {
		r.finished()
	}

	loadStart := time.Now()
	var wg sync.WaitGroup
	for i := 0; i < r.workers(); i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r.work(r.delay(i))
		}()
	}
	wg.Wait()

	res.LoadElapsed = time.Since(loadStart)
	res.Elapsed = time.Since(start)
	res.Interrupted = ctx.Err() != nil && res.Sent < cfg.Total
	sort.Slice(res.Latencies, func(i, j int) bool { return res.Latencies[i] < res.Latencies[j] })
	return res
}

// runner holds what the workers of one Run share.
type runner struct {
	ctx       context.Context
	cfg       Config
	client    *http.Client
	remaining int64        // requests for the workers, first one excluded
	issued    atomic.Int64 // requests handed to workers so far
	mu        sync.Mutex   // guards res
	res       *Result
}

// workers is how many workers to start: never more than there are requests for them.
func (r *runner) workers() int {
	if int64(r.cfg.Concurrency) > r.remaining {
		return int(r.remaining)
	}
	return r.cfg.Concurrency
}

// delay is when worker i starts, spreading the workers over cfg.Ramp.
func (r *runner) delay(i int) time.Duration {
	if r.cfg.Ramp <= 0 {
		return 0
	}
	return r.cfg.Ramp * time.Duration(i) / time.Duration(r.cfg.Concurrency)
}

// finished counts one more request done in cfg.Done, when the caller watches it.
func (r *runner) finished() {
	if r.cfg.Done != nil {
		r.cfg.Done.Add(1)
	}
}

// work waits delay, then sends requests until none are left or the run is stopped.
func (r *runner) work(delay time.Duration) {
	if !sleep(r.ctx, delay) {
		return
	}
	local := make([]Sample, 0, flushEvery)
	for r.ctx.Err() == nil && r.issued.Add(1) <= r.remaining {
		s := do(r.ctx, r.client, r.cfg)
		if s.Err == ErrCanceled {
			break // stopped mid-request: not a failure of the target
		}
		local = append(local, s)
		r.finished()
		if len(local) == flushEvery {
			r.flush(local)
			local = local[:0]
		}
	}
	r.flush(local)
}

// flush adds a worker's samples to the shared Result, so memory does not grow with the run.
func (r *runner) flush(samples []Sample) {
	if len(samples) == 0 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, s := range samples {
		r.res.add(s)
		r.res.measure(s.Latency)
	}
}

// sleep waits d, or less if ctx ends first. It reports whether ctx is still running.
func sleep(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// ErrCanceled is the Err of a request cut short because the run was stopped.
const ErrCanceled = "canceled"

func do(ctx context.Context, client *http.Client, cfg Config) Sample {
	req, err := http.NewRequestWithContext(ctx, cfg.Method, cfg.URL.String(), nil)
	if err != nil {
		return Sample{Err: err.Error()}
	}
	if cfg.Host != "" {
		req.Host = cfg.Host
	}
	ua := cfg.UserAgent
	if ua == "" {
		ua = "go-podless-loadtest"
	}
	req.Header.Set("User-Agent", ua)
	t0 := time.Now()
	resp, err := client.Do(req)
	if err != nil {
		return Sample{Err: classify(ctx, err), Latency: time.Since(t0)}
	}
	// Read the whole body so the connection goes back to the pool, and so the
	// latency covers the full response, not just the headers.
	n, err := io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	s := Sample{Status: resp.StatusCode, Latency: time.Since(t0), Bytes: n}
	if err != nil {
		s.Status, s.Err = 0, classify(ctx, err)
		if s.Err != ErrCanceled {
			s.Err = "body: " + s.Err
		}
	}
	return s
}

// classify turns a transport error into a short label so that 100000 errors
// group into a few lines of the summary.
func classify(ctx context.Context, err error) string {
	var ne net.Error
	switch {
	case ctx.Err() != nil: // the run was stopped, not the target failing
		return ErrCanceled
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &ne) && ne.Timeout():
		return "timeout"
	case errors.Is(err, syscall.ECONNREFUSED):
		return "connection refused"
	case errors.Is(err, syscall.ECONNRESET), errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		return "connection reset/closed"
	case errors.Is(err, syscall.EADDRNOTAVAIL):
		return "no free local ports (lower the concurrency)"
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return "DNS: " + dnsErr.Err
	}
	msg := err.Error()
	if i := strings.LastIndex(msg, ": "); i >= 0 {
		msg = msg[i+2:]
	}
	if len(msg) > 60 {
		msg = msg[:60] + "…"
	}
	return msg
}

func (r *Result) add(s Sample) {
	if s.Err == ErrCanceled {
		return
	}
	r.Sent++
	r.Bytes += s.Bytes
	if s.Err != "" {
		r.Errors[s.Err]++
		return
	}
	r.Statuses[s.Status]++
}

// measure records the latency of a request after the first. Every request counts in Measured and
// Max; Latencies keeps one in stride, and when it is full it drops every other entry and doubles
// the stride, so it stays an evenly spaced sample of the whole run.
func (r *Result) measure(d time.Duration) {
	if r.stride < 1 {
		r.stride = 1
	}
	if d > r.Max {
		r.Max = d
	}
	keep := r.Measured%r.stride == 0
	r.Measured++
	if !keep {
		return
	}
	if len(r.Latencies) == MaxLatencySamples {
		half := r.Latencies[:0]
		for i := 0; i < len(r.Latencies); i += 2 {
			half = append(half, r.Latencies[i])
		}
		r.Latencies = half
		r.stride *= 2
		if (r.Measured-1)%r.stride != 0 {
			return
		}
	}
	r.Latencies = append(r.Latencies, d)
}

// OK reports whether a status counts as a success: 2xx or 3xx.
func OK(status int) bool { return status >= 200 && status < 400 }

// Failed counts transport errors and responses with status 400 or above.
func (r *Result) Failed() int {
	n := 0
	for _, c := range r.Errors {
		n += c
	}
	for st, c := range r.Statuses {
		if !OK(st) {
			n += c
		}
	}
	return n
}

// Percentile of the requests after the first, nearest-rank method.
func (r *Result) Percentile(p float64) time.Duration { return Percentile(r.Latencies, p) }

// Throughput is requests per second over the concurrent phase, the first request left out.
func (r *Result) Throughput() float64 {
	if r.Measured == 0 || r.LoadElapsed <= 0 {
		return 0
	}
	return float64(r.Measured) / r.LoadElapsed.Seconds()
}

// Percentile uses the nearest-rank method on an ascending slice.
func Percentile(sorted []time.Duration, p float64) time.Duration {
	if len(sorted) == 0 {
		return 0
	}
	rank := int(math.Ceil(p / 100 * float64(len(sorted))))
	if rank < 1 {
		rank = 1
	}
	if rank > len(sorted) {
		rank = len(sorted)
	}
	return sorted[rank-1]
}

// NewClient returns a client sized for cfg.Concurrency that does not follow redirects, so a 302
// is measured as the 302 the target gave.
func NewClient(cfg Config) *http.Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.MaxIdleConns = cfg.Concurrency
	tr.MaxIdleConnsPerHost = cfg.Concurrency
	tr.MaxConnsPerHost = 0
	return &http.Client{
		Transport: tr,
		Timeout:   cfg.Timeout,
		// Measure the response the target gave, not the page a redirect leads to.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}
