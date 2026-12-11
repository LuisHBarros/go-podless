package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestIsLocalHost(t *testing.T) {
	for host, want := range map[string]bool{
		"localhost":                true,
		"LOCALHOST.":               true,
		"gateway.localhost":        true,
		"127.0.0.1":                true,
		"::1":                      true,
		"10.0.0.5":                 true,
		"172.18.0.2":               true, // kind / k3d node on a Docker network
		"192.168.1.20":             true,
		"169.254.1.1":              true,
		"fd00::1":                  true,
		"8.8.8.8":                  false,
		"example.com":              false,
		"files.example.com":        false,
		"localhost.example.com":    false,
		"127.0.0.1.nip.io":         false, // a name, even one that resolves locally
		"2001:4860:4860::8888":     false,
		"evil-localhost":           false,
		"notlocalhost":             false,
		"podless.localhost.attack": false,
	} {
		if got := isLocalHost(host); got != want {
			t.Errorf("isLocalHost(%q) = %v, want %v", host, got, want)
		}
	}
}

func TestParseConfigRefusesPublicTargetWithoutFlag(t *testing.T) {
	_, err := parseConfig([]string{"-url", "https://example.com/podless/"}, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "-allow-public") {
		t.Fatalf("want an error that mentions -allow-public, got %v", err)
	}
	cfg, err := parseConfig([]string{"-url", "https://example.com/podless/", "-allow-public"}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.URL.Host != "example.com" {
		t.Fatalf("URL host = %q", cfg.URL.Host)
	}
}

func TestParseConfigDefaults(t *testing.T) {
	cfg, err := parseConfig(nil, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Total != 100000 || cfg.Concurrency != 50 || cfg.URL.String() != "http://localhost:30080/" {
		t.Fatalf("unexpected defaults: n=%d c=%d url=%s", cfg.Total, cfg.Concurrency, cfg.URL)
	}
}

func TestParseConfigRejectsBadValues(t *testing.T) {
	for _, args := range [][]string{
		{"-n", "0"},
		{"-c", "0"},
		{"-ramp", "-1s"},
		{"-timeout", "0s"},
		{"-url", "localhost:30080"},
		{"-url", "ftp://localhost/"},
		{"-url", "http:///path"},
		{"extra"},
	} {
		if _, err := parseConfig(args, io.Discard); err == nil {
			t.Errorf("parseConfig(%q) accepted bad input", args)
		}
	}
	// More workers than requests is capped, not refused.
	cfg, err := parseConfig([]string{"-n", "3", "-c", "10"}, io.Discard)
	if err != nil || cfg.Concurrency != 3 {
		t.Fatalf("c not capped to n: c=%d err=%v", cfg.Concurrency, err)
	}
}

func TestPercentile(t *testing.T) {
	var d []time.Duration
	for i := 1; i <= 100; i++ {
		d = append(d, time.Duration(i)*time.Millisecond)
	}
	for p, want := range map[float64]time.Duration{50: 50 * time.Millisecond, 95: 95 * time.Millisecond, 99: 99 * time.Millisecond, 100: 100 * time.Millisecond} {
		if got := percentile(d, p); got != want {
			t.Errorf("p%v = %v, want %v", p, got, want)
		}
	}
	if got := percentile([]time.Duration{7}, 99); got != 7 {
		t.Errorf("single value: got %v", got)
	}
	if got := percentile(nil, 50); got != 0 {
		t.Errorf("empty: got %v", got)
	}
}

func testConfig(t *testing.T, rawURL string, n, c int) config {
	t.Helper()
	u, err := url.Parse(rawURL)
	if err != nil {
		t.Fatal(err)
	}
	return config{URL: u, Method: http.MethodGet, Total: n, Concurrency: c, Timeout: 5 * time.Second}
}

// The first request is sent alone and timed apart from the rest, like a cold
// start through the gateway; concurrency never goes above -c; the Host header
// is the one asked for; statuses are counted per code.
func TestRunAgainstServer(t *testing.T) {
	const total, conc = 500, 8
	var (
		inFlight, maxInFlight, count atomic.Int64
		hostMu                       sync.Mutex
		hosts                        = map[string]int{}
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := count.Add(1)
		cur := inFlight.Add(1)
		defer inFlight.Add(-1)
		for {
			m := maxInFlight.Load()
			if cur <= m || maxInFlight.CompareAndSwap(m, cur) {
				break
			}
		}
		hostMu.Lock()
		hosts[r.Host]++
		hostMu.Unlock()
		if n == 1 {
			time.Sleep(150 * time.Millisecond) // the app waking up
		}
		if n%50 == 0 {
			http.Error(w, "busy", http.StatusServiceUnavailable)
			return
		}
		time.Sleep(time.Millisecond)
		io.WriteString(w, "hello")
	}))
	defer srv.Close()

	cfg := testConfig(t, srv.URL+"/healthz", total, conc)
	cfg.Host = "books.site.com"
	res := run(context.Background(), cfg, newClient(cfg), nil)

	if res.sent != total {
		t.Fatalf("sent %d, want %d", res.sent, total)
	}
	if res.statuses[200] != 490 || res.statuses[503] != 10 {
		t.Fatalf("statuses = %v", res.statuses)
	}
	if res.failed() != 10 {
		t.Fatalf("failed = %d, want 10", res.failed())
	}
	if res.first.status != 200 || res.first.latency < 150*time.Millisecond {
		t.Fatalf("first request = %+v, want 200 after the 150ms wake-up", res.first)
	}
	if len(res.latencies) != total-1 {
		t.Fatalf("%d latencies, want %d", len(res.latencies), total-1)
	}
	if got := maxInFlight.Load(); got > conc {
		t.Fatalf("%d requests in flight, limit was %d", got, conc)
	}
	if hosts["books.site.com"] != total || len(hosts) != 1 {
		t.Fatalf("Host headers seen: %v", hosts)
	}
	if res.bytes != 490*5+10*int64(len("busy\n")) {
		t.Fatalf("bytes = %d", res.bytes)
	}

	var out strings.Builder
	res.print(&out)
	for _, want := range []string{"500 sent, 490 ok", "HTTP 200  490", "HTTP 503  10", "First      HTTP 200", "p50", "p99", "req/s"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("summary misses %q:\n%s", want, out.String())
		}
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
	res := run(context.Background(), cfg, newClient(cfg), nil)
	if res.sent != 200 || res.failed() != 0 {
		t.Fatalf("sent %d, failed %d", res.sent, res.failed())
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
	res := run(ctx, cfg, newClient(cfg), nil)
	if !res.interrupted {
		t.Fatal("run was not marked as interrupted")
	}
	if res.sent == 0 || res.sent >= cfg.Total {
		t.Fatalf("sent %d", res.sent)
	}
	if res.failed() != 0 {
		t.Fatalf("canceled requests counted as failures: %v", res.errors)
	}
}

func TestRunCountsTransportErrors(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	addr := srv.URL
	srv.Close() // nothing listens there any more

	cfg := testConfig(t, addr, 20, 4)
	res := run(context.Background(), cfg, newClient(cfg), nil)
	if res.sent != 20 || res.errors["connection refused"] != 20 {
		t.Fatalf("sent %d, errors %v", res.sent, res.errors)
	}
	if res.first.err != "connection refused" {
		t.Fatalf("first = %+v", res.first)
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
	res := run(context.Background(), cfg, newClient(cfg), nil)
	if res.statuses[http.StatusFound] != 10 || res.failed() != 0 {
		t.Fatalf("statuses %v", res.statuses)
	}
}
