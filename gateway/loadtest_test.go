package main

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const loadPath = "/control/apps/default/books/loadtest"

// waitLoad polls GET /control/loadtest until the run is no longer running.
func waitLoad(t *testing.T, srv *httptest.Server) map[string]any {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		_, st := control(t, srv, http.MethodGet, "/control/loadtest", testToken, "")
		if st["state"] != "running" {
			return st
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("load test still running after 10s")
	return nil
}

// The run goes through the gateway's own app handler with the app's Host header, so it reaches
// the app (waking it if needed) and nothing else.
func TestLoadTestThroughGateway(t *testing.T) {
	h := newHarness(t, []string{"default"}, deployment("default", "books", "books.site.com", "8000", 1, 1))
	apps := httptest.NewServer(h.g)
	defer apps.Close()
	h.g.loadTarget, _ = url.Parse(apps.URL + "/")
	srv := controlServer(t, h)

	_, st := control(t, srv, http.MethodGet, "/control/loadtest", testToken, "")
	if st["state"] != "idle" || st["maxRequests"] != nil || st["maxSeconds"] != float64(maxLoadDuration/time.Second) {
		t.Fatalf("before any run: %v", st)
	}

	resp, st := control(t, srv, http.MethodPost, loadPath, testToken, `{"requests":120,"concurrency":6,"path":"/healthz?x=1"}`)
	if resp.StatusCode != http.StatusAccepted || st["name"] != "books" || st["requests"] != float64(120) {
		t.Fatalf("start: %d %v", resp.StatusCode, st)
	}
	st = waitLoad(t, srv)
	if st["state"] != "done" || st["done"] != float64(120) || st["path"] != "/healthz?x=1" {
		t.Fatalf("after the run: %v", st)
	}
	res := st["result"].(map[string]any)
	if res["sent"] != float64(120) || res["ok"] != float64(120) || res["failed"] != float64(0) {
		t.Fatalf("result: %v", res)
	}
	if res["statuses"].(map[string]any)["200"] != float64(120) {
		t.Fatalf("statuses: %v", res["statuses"])
	}
	if first := res["first"].(map[string]any); first["status"] != float64(200) {
		t.Fatalf("first: %v", first)
	}
	if lat := res["latencyMs"].(map[string]any); lat["p99"].(float64) <= 0 || lat["p50"].(float64) > lat["p99"].(float64) {
		t.Fatalf("latency: %v", lat)
	}
}

func TestLoadTestDefaultsToAThousand(t *testing.T) {
	h := newHarness(t, []string{"default"}, deployment("default", "books", "books.site.com", "8000", 1, 1))
	apps := httptest.NewServer(h.g)
	defer apps.Close()
	h.g.loadTarget, _ = url.Parse(apps.URL + "/")
	srv := controlServer(t, h)

	resp, st := control(t, srv, http.MethodPost, loadPath, testToken, `{}`)
	if resp.StatusCode != http.StatusAccepted || st["requests"] != float64(defaultLoadRequests) || st["concurrency"] != float64(defaultLoadConcurrency) {
		t.Fatalf("defaults: %d %v", resp.StatusCode, st)
	}
	if st = waitLoad(t, srv); st["done"] != float64(defaultLoadRequests) {
		t.Fatalf("after the run: %v", st)
	}
}

func TestLoadTestRefusesBadInput(t *testing.T) {
	h := newHarness(t, []string{"default"}, deployment("default", "books", "books.site.com", "8000", 1, 1))
	var hits atomic.Int64
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1) }))
	defer target.Close()
	h.g.loadTarget, _ = url.Parse(target.URL + "/")
	srv := controlServer(t, h)

	for _, tc := range []struct {
		path, token, body string
		want              int
	}{
		{loadPath, "", `{"requests":10}`, http.StatusUnauthorized},
		{loadPath, "wrong-token-wrong-token-wrong-token", `{"requests":10}`, http.StatusUnauthorized},
		{"/control/apps/default/nope/loadtest", testToken, `{"requests":10}`, http.StatusNotFound},
		{"/control/apps/kube-system/coredns/loadtest", testToken, `{"requests":10}`, http.StatusNotFound},
		{loadPath, testToken, `{"requests":0}`, http.StatusBadRequest},
		{loadPath, testToken, `{"requests":-5}`, http.StatusBadRequest},
		{loadPath, testToken, `{"requests":99999999999999999999}`, http.StatusBadRequest}, // past int64
		{loadPath, testToken, `{"requests":1.5}`, http.StatusBadRequest},
		{loadPath, testToken, `{"requests":"10"}`, http.StatusBadRequest},
		{loadPath, testToken, `{"requests":10,"concurrency":201}`, http.StatusBadRequest},
		{loadPath, testToken, `{"requests":10,"concurrency":0}`, http.StatusBadRequest},
		{loadPath, testToken, `{"requests":10,"rampSeconds":61}`, http.StatusBadRequest},
		{loadPath, testToken, `{"requests":10,"path":"//evil.example/"}`, http.StatusBadRequest},
		{loadPath, testToken, `{"requests":10,"path":"http://evil.example/"}`, http.StatusBadRequest},
		{loadPath, testToken, `{"requests":10,"path":"no-slash"}`, http.StatusBadRequest},
		{loadPath, testToken, `{"requests":10,"url":"http://evil.example/"}`, http.StatusBadRequest},
		{loadPath, testToken, `{"requests":10,"host":"other.site.com"}`, http.StatusBadRequest},
	} {
		resp, _ := control(t, srv, http.MethodPost, tc.path, tc.token, tc.body)
		if resp.StatusCode != tc.want {
			t.Errorf("POST %s %s: %d, want %d", tc.path, tc.body, resp.StatusCode, tc.want)
		}
	}
	// No JSON content type: a plain cross-site form cannot start a run.
	req, _ := http.NewRequest(http.MethodPost, srv.URL+loadPath, strings.NewReader("requests=10"))
	req.Header.Set("Authorization", "Bearer "+testToken)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if resp, err := http.DefaultClient.Do(req); err != nil || resp.StatusCode != http.StatusUnsupportedMediaType {
		t.Errorf("form body: %v %v", resp, err)
	}
	// A browser request from another site.
	if resp, _ := control(t, srv, http.MethodPost, loadPath, testToken, `{"requests":10}`, "Sec-Fetch-Site", "cross-site"); resp.StatusCode != http.StatusForbidden {
		t.Errorf("cross-site: %d", resp.StatusCode)
	}
	if hits.Load() != 0 {
		t.Errorf("%d requests sent by refused calls", hits.Load())
	}
}

// Only one run at a time; Stop ends it early and keeps what was measured.
func TestLoadTestOneAtATimeAndStop(t *testing.T) {
	h := newHarness(t, []string{"default"}, deployment("default", "books", "books.site.com", "8000", 1, 1))
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(5 * time.Millisecond)
	}))
	defer target.Close()
	h.g.loadTarget, _ = url.Parse(target.URL + "/")
	srv := controlServer(t, h)

	if resp, _ := control(t, srv, http.MethodPost, loadPath, testToken, `{"requests":10000000,"concurrency":2}`); resp.StatusCode != http.StatusAccepted {
		t.Fatalf("first run: %d", resp.StatusCode)
	}
	if resp, _ := control(t, srv, http.MethodPost, loadPath, testToken, `{"requests":10}`); resp.StatusCode != http.StatusConflict {
		t.Fatalf("second run while the first is going: %d, want 409", resp.StatusCode)
	}
	time.Sleep(100 * time.Millisecond)
	if resp, _ := control(t, srv, http.MethodDelete, "/control/loadtest", "", ""); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("stop without the token: %d", resp.StatusCode)
	}
	if resp, _ := control(t, srv, http.MethodDelete, "/control/loadtest", testToken, ""); resp.StatusCode != http.StatusOK {
		t.Fatalf("stop: %d", resp.StatusCode)
	}
	st := waitLoad(t, srv)
	res := st["result"].(map[string]any)
	if st["state"] != "stopped" || res["interrupted"] != true || res["sent"].(float64) < 1 || res["sent"].(float64) >= 10000000 || res["failed"] != float64(0) {
		t.Fatalf("after stop: %v", st)
	}
	// Free again.
	if resp, _ := control(t, srv, http.MethodPost, loadPath, testToken, `{"requests":5}`); resp.StatusCode != http.StatusAccepted {
		t.Fatalf("run after stop: %d", resp.StatusCode)
	}
	waitLoad(t, srv)
}

func TestLoadTestRoutesOffWithoutToken(t *testing.T) {
	h := newHarness(t, []string{"default"}, deployment("default", "books", "books.site.com", "8000", 1, 1))
	srv := httptest.NewServer(h.g.adminHandler())
	defer srv.Close()
	for _, m := range []string{http.MethodGet, http.MethodDelete} {
		if resp, _ := control(t, srv, m, "/control/loadtest", testToken, ""); resp.StatusCode != http.StatusNotFound {
			t.Errorf("%s /control/loadtest with controls off: %d", m, resp.StatusCode)
		}
	}
	if resp, _ := control(t, srv, http.MethodPost, loadPath, testToken, `{"requests":1}`); resp.StatusCode != http.StatusNotFound {
		t.Errorf("POST with controls off: %d", resp.StatusCode)
	}
}

func TestLoadBase(t *testing.T) {
	for addr, want := range map[string]string{
		":8080":          "http://127.0.0.1:8080/",
		"0.0.0.0:8080":   "http://127.0.0.1:8080/",
		"[::]:9000":      "http://127.0.0.1:9000/",
		"10.0.0.7:80":    "http://10.0.0.7:80/",
		"localhost:8080": "http://127.0.0.1:8080/",
	} {
		g := &gateway{cfg: config{Addr: addr}}
		u, err := g.loadBase()
		if err != nil || u.String() != want {
			t.Errorf("Addr %q: %v %v, want %s", addr, u, err, want)
		}
	}
}

func TestLoadURL(t *testing.T) {
	base, _ := url.Parse("http://127.0.0.1:8080/")
	for path, want := range map[string]string{
		"":                  "http://127.0.0.1:8080/",
		"/":                 "http://127.0.0.1:8080/",
		"/api/books?page=2": "http://127.0.0.1:8080/api/books?page=2",
		"/a%20b":            "http://127.0.0.1:8080/a%20b",
	} {
		u, msg := loadURL(base, path)
		if msg != "" || u.String() != want {
			t.Errorf("path %q: %v %q, want %s", path, u, msg, want)
		}
	}
	for _, bad := range []string{"//x.example/", "http://x.example/", "x", "/a b", "/a#b", `/a\b`, "/" + strings.Repeat("a", maxLoadPath)} {
		if _, msg := loadURL(base, bad); msg == "" {
			t.Errorf("path %q accepted", bad)
		}
	}
}
