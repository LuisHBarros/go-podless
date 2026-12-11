package bench

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestPercentile(t *testing.T) {
	var d []time.Duration
	for i := 1; i <= 100; i++ {
		d = append(d, time.Duration(i)*time.Millisecond)
	}
	for p, want := range map[float64]time.Duration{50: 50 * time.Millisecond, 95: 95 * time.Millisecond, 99: 99 * time.Millisecond, 100: 100 * time.Millisecond} {
		if got := Percentile(d, p); got != want {
			t.Errorf("p%v = %v, want %v", p, got, want)
		}
	}
	if got := Percentile([]time.Duration{7}, 99); got != 7 {
		t.Errorf("single value: got %v", got)
	}
	if got := Percentile(nil, 50); got != 0 {
		t.Errorf("empty: got %v", got)
	}
}

func testConfig(t *testing.T, rawURL string, n, c int) Config {
	t.Helper()
	u, err := url.Parse(rawURL)
	if err != nil {
		t.Fatal(err)
	}
	return Config{URL: u, Method: http.MethodGet, Total: n, Concurrency: c, Timeout: 5 * time.Second}
}

// fakeApp answers like an app behind the gateway: the first request waits for
// the app to wake up and every 50th gets a 503. It records the most requests
// in flight at once and the Host headers it saw.
type fakeApp struct {
	inFlight, maxInFlight, count atomic.Int64
	mu                           sync.Mutex
	hosts                        map[string]int
}

func (f *fakeApp) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	n := f.count.Add(1)
	cur := f.inFlight.Add(1)
	defer f.inFlight.Add(-1)
	f.noteInFlight(cur)
	f.mu.Lock()
	f.hosts[r.Host]++
	f.mu.Unlock()
	if n == 1 {
		time.Sleep(150 * time.Millisecond) // the app waking up
	}
	if n%50 == 0 {
		http.Error(w, "busy", http.StatusServiceUnavailable)
		return
	}
	time.Sleep(time.Millisecond)
	io.WriteString(w, "hello")
}

func (f *fakeApp) noteInFlight(cur int64) {
	for {
		m := f.maxInFlight.Load()
		if cur <= m || f.maxInFlight.CompareAndSwap(m, cur) {
			return
		}
	}
}

// The first request is sent alone and timed apart from the rest, like a cold
// start through the gateway; concurrency never goes above -c; the Host header
// is the one asked for; statuses are counted per code.
func TestRunAgainstServer(t *testing.T) {
	const total, conc = 500, 8
	app := &fakeApp{hosts: map[string]int{}}
	srv := httptest.NewServer(app)
	defer srv.Close()

	cfg := testConfig(t, srv.URL+"/healthz", total, conc)
	cfg.Host = "books.site.com"
	var done atomic.Int64
	cfg.Done = &done
	res := Run(context.Background(), cfg, NewClient(cfg))

	checkCounts(t, res, total, done.Load())
	if res.First.Status != 200 || res.First.Latency < 150*time.Millisecond {
		t.Fatalf("first request = %+v, want 200 after the 150ms wake-up", res.First)
	}
	if got := app.maxInFlight.Load(); got > conc {
		t.Fatalf("%d requests in flight, limit was %d", got, conc)
	}
	if app.hosts["books.site.com"] != total || len(app.hosts) != 1 {
		t.Fatalf("Host headers seen: %v", app.hosts)
	}
}

// checkCounts checks the totals of a fakeApp run of total requests.
func checkCounts(t *testing.T, res *Result, total int, done int64) {
	t.Helper()
	if res.Sent != total {
		t.Fatalf("sent %d, want %d", res.Sent, total)
	}
	if res.Statuses[200] != 490 || res.Statuses[503] != 10 {
		t.Fatalf("statuses = %v", res.Statuses)
	}
	if res.Failed() != 10 {
		t.Fatalf("failed = %d, want 10", res.Failed())
	}
	if done != int64(total) {
		t.Fatalf("Done counted %d, want %d", done, total)
	}
	if len(res.Latencies) != total-1 || res.Measured != total-1 {
		t.Fatalf("%d latencies, %d measured, want %d", len(res.Latencies), res.Measured, total-1)
	}
	if res.Max != res.Latencies[len(res.Latencies)-1] {
		t.Fatalf("max = %v, slowest kept = %v", res.Max, res.Latencies[len(res.Latencies)-1])
	}
	if res.Bytes != 490*5+10*int64(len("busy\n")) {
		t.Fatalf("bytes = %d", res.Bytes)
	}
}

func TestRunRampStaggersWorkers(t *testing.T) {
	var inFlight, maxEarly atomic.Int64
	start := time.Now()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cur := inFlight.Add(1)
		defer inFlight.Add(-1)
		if time.Since(start) < 100*time.Millisecond && cur > maxEarly.Load() {
			maxEarly.Store(cur)
		}
		time.Sleep(20 * time.Millisecond)
	}))
	defer srv.Close()

	cfg := testConfig(t, srv.URL, 200, 10)
	cfg.Ramp = time.Second // one more worker every 100ms
	res := Run(context.Background(), cfg, NewClient(cfg))
	if res.Sent != 200 || res.Failed() != 0 {
		t.Fatalf("sent %d, failed %d", res.Sent, res.Failed())
	}
	if got := maxEarly.Load(); got > 2 {
		t.Fatalf("%d requests in flight during the first 100ms of a 1s ramp", got)
	}
}

func TestRunStopsWhenCanceled(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(5 * time.Millisecond)
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	cfg := testConfig(t, srv.URL, 1_000_000, 4)
	res := Run(ctx, cfg, NewClient(cfg))
	if !res.Interrupted {
		t.Fatal("run was not marked as interrupted")
	}
	if res.Sent == 0 || res.Sent >= cfg.Total {
		t.Fatalf("sent %d", res.Sent)
	}
	if res.Failed() != 0 {
		t.Fatalf("canceled requests counted as failures: %v", res.Errors)
	}
}

func TestRunCountsTransportErrors(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	addr := srv.URL
	srv.Close() // nothing listens there any more

	cfg := testConfig(t, addr, 20, 4)
	res := Run(context.Background(), cfg, NewClient(cfg))
	if res.Sent != 20 || res.Errors["connection refused"] != 20 {
		t.Fatalf("sent %d, errors %v", res.Sent, res.Errors)
	}
	if res.First.Err != "connection refused" {
		t.Fatalf("first = %+v", res.First)
	}
}

func TestRunDoesNotFollowRedirects(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			http.Redirect(w, r, "/elsewhere", http.StatusFound)
			return
		}
		t.Errorf("redirect was followed to %s", r.URL.Path)
	}))
	defer srv.Close()

	cfg := testConfig(t, srv.URL+"/", 10, 2)
	res := Run(context.Background(), cfg, NewClient(cfg))
	if res.Statuses[http.StatusFound] != 10 || res.Failed() != 0 {
		t.Fatalf("statuses %v", res.Statuses)
	}
}

// TestMeasureKeepsMemoryBounded feeds more latencies than MaxLatencySamples: the kept sample stays
// within the cap, is evenly spaced over the whole run, and Measured and Max stay exact.
func TestMeasureKeepsMemoryBounded(t *testing.T) {
	r := &Result{}
	const n = 3*MaxLatencySamples + 5
	for i := range n {
		r.measure(time.Duration(i + 1))
	}
	if r.Measured != n || r.Max != n {
		t.Fatalf("measured %d, max %v, want %d", r.Measured, r.Max, n)
	}
	if len(r.Latencies) > MaxLatencySamples || len(r.Latencies) < MaxLatencySamples/2 {
		t.Fatalf("%d latencies kept, cap %d", len(r.Latencies), MaxLatencySamples)
	}
	if r.stride != 4 {
		t.Fatalf("stride %d, want 4", r.stride)
	}
	for i, d := range r.Latencies {
		if want := time.Duration(i*r.stride + 1); d != want {
			t.Fatalf("latencies[%d] = %v, want %v (every %dth request)", i, d, want, r.stride)
		}
	}
	// Evenly spaced, so the median of the sample is the median of the run, within one stride.
	if p50 := Percentile(r.Latencies, 50); p50 < n/2-time.Duration(r.stride) || p50 > n/2+time.Duration(r.stride) {
		t.Fatalf("p50 = %v, want about %d", p50, n/2)
	}
}
