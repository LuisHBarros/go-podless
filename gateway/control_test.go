package main

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	k8stesting "k8s.io/client-go/testing"
)

const testToken = "0123456789abcdef0123456789abcdef-test"

// control sends a request to the admin handler as the dashboard would.
func control(t *testing.T, srv *httptest.Server, method, path, token, body string, hdr ...string) (*http.Response, map[string]any) {
	t.Helper()
	req, err := http.NewRequest(method, srv.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp, out
}

func controlServer(t *testing.T, h *harness) *httptest.Server {
	t.Helper()
	h.g.cfg.ControlToken = testToken
	srv := httptest.NewServer(h.g.adminHandler())
	t.Cleanup(srv.Close)
	return srv
}

func TestControlOffWithoutToken(t *testing.T) {
	h := newHarness(t, []string{"default"}, deployment("default", "books", "books.site.com", "8000", 1, 1))
	srv := httptest.NewServer(h.g.adminHandler())
	defer srv.Close()
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/control/session"},
		{http.MethodPut, "/control/apps/default/books/replicas"},
		{http.MethodDelete, "/control/apps/default/books/replicas"},
	} {
		resp, _ := control(t, srv, tc.method, tc.path, testToken, `{"replicas":0}`)
		if resp.StatusCode != http.StatusNotFound {
			t.Errorf("%s %s without a configured token: %d, want 404", tc.method, tc.path, resp.StatusCode)
		}
	}
	if h.updates.Load() != 0 {
		t.Error("scaled with the controls off")
	}
	if st := h.g.status(context.Background()); st.Gateway.Controls {
		t.Error("status says controls are on")
	}
}

func TestControlAuth(t *testing.T) {
	h := newHarness(t, []string{"default"}, deployment("default", "books", "books.site.com", "8000", 1, 1))
	h.g.cfg.CORSOrigin = "*"
	srv := controlServer(t, h)
	put := "/control/apps/default/books/replicas"

	resp, _ := control(t, srv, http.MethodGet, "/control/session", testToken, "")
	if resp.StatusCode != http.StatusNoContent {
		t.Errorf("right token: %d", resp.StatusCode)
	}
	// The dashboard's header, which leaves Authorization to a proxy's basic_auth.
	resp, _ = control(t, srv, http.MethodGet, "/control/session", "", "", "X-Control-Token", testToken, "Authorization", "Basic YWRtaW46eA==")
	if resp.StatusCode != http.StatusNoContent {
		t.Errorf("right X-Control-Token: %d", resp.StatusCode)
	}
	resp, _ = control(t, srv, http.MethodGet, "/control/session", "", "", "X-Control-Token", "nope")
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("wrong X-Control-Token: %d", resp.StatusCode)
	}
	for name, tok := range map[string]string{"missing": "", "wrong": strings.Repeat("x", len(testToken)), "prefix": testToken[:10]} {
		resp, _ = control(t, srv, http.MethodPut, put, tok, `{"replicas":0}`)
		if resp.StatusCode != http.StatusUnauthorized || resp.Header.Get("WWW-Authenticate") == "" {
			t.Errorf("%s token: %d %q", name, resp.StatusCode, resp.Header.Get("WWW-Authenticate"))
		}
	}
	// A browser on another site, even with the right token.
	resp, _ = control(t, srv, http.MethodPut, put, testToken, `{"replicas":0}`, "Sec-Fetch-Site", "cross-site")
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("cross-site: %d", resp.StatusCode)
	}
	resp, _ = control(t, srv, http.MethodPut, put, testToken, `{"replicas":0}`, "Sec-Fetch-Site", "same-site")
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("same-site (another subdomain): %d", resp.StatusCode)
	}
	if h.updates.Load() != 0 {
		t.Fatal("a refused request scaled the app")
	}
	// No CORS: a preflight is never approved, and /control answers carry no ACAO header.
	resp, _ = control(t, srv, http.MethodOptions, put, "", "", "Origin", "https://evil.example", "Access-Control-Request-Method", "PUT")
	if resp.StatusCode < 400 || resp.Header.Get("Access-Control-Allow-Origin") != "" {
		t.Errorf("preflight: %d ACAO=%q", resp.StatusCode, resp.Header.Get("Access-Control-Allow-Origin"))
	}
	resp, _ = control(t, srv, http.MethodPut, put, testToken, `{"replicas":2}`, "Sec-Fetch-Site", "same-origin")
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Access-Control-Allow-Origin") != "" {
		t.Errorf("same-origin: %d ACAO=%q", resp.StatusCode, resp.Header.Get("Access-Control-Allow-Origin"))
	}
	// The read-only routes stay open.
	resp, _ = control(t, srv, http.MethodGet, "/status", "", "")
	if resp.StatusCode != http.StatusOK {
		t.Errorf("/status without a token: %d", resp.StatusCode)
	}
}

func TestControlValidation(t *testing.T) {
	h := newHarness(t, []string{"default"}, deployment("default", "books", "books.site.com", "8000", 1, 1))
	srv := controlServer(t, h)
	put := "/control/apps/default/books/replicas"
	for _, tc := range []struct {
		name, path, body, ctype string
		want                    int
	}{
		{"not JSON", put, `replicas=0`, "application/x-www-form-urlencoded", http.StatusUnsupportedMediaType},
		{"text/plain", put, `{"replicas":0}`, "text/plain", http.StatusUnsupportedMediaType},
		{"bad JSON", put, `{"replicas":`, "", http.StatusBadRequest},
		{"no replicas", put, `{}`, "", http.StatusBadRequest},
		{"unknown field", put, `{"replicas":1,"namespace":"kube-system"}`, "", http.StatusBadRequest},
		{"negative", put, `{"replicas":-1}`, "", http.StatusBadRequest},
		{"too many", put, `{"replicas":11}`, "", http.StatusBadRequest},
		{"unknown app", "/control/apps/default/caddy/replicas", `{"replicas":0}`, "", http.StatusNotFound},
		{"other namespace", "/control/apps/kube-system/books/replicas", `{"replicas":0}`, "", http.StatusNotFound},
	} {
		hdr := []string{}
		if tc.ctype != "" {
			hdr = append(hdr, "Content-Type", tc.ctype)
		}
		resp, out := control(t, srv, http.MethodPut, tc.path, testToken, tc.body, hdr...)
		if resp.StatusCode != tc.want || out["error"] == nil {
			t.Errorf("%s: %d %v, want %d with an error message", tc.name, resp.StatusCode, out, tc.want)
		}
	}
	if h.updates.Load() != 0 {
		t.Error("an invalid request scaled the app")
	}
}

func TestControlHold(t *testing.T) {
	h := newHarness(t, []string{"default"}, deployment("default", "books", "books.site.com", "8000", 1, 1))
	srv := controlServer(t, h)
	g := h.g
	g.cfg.IdleTimeout = time.Minute
	books, _ := g.lookup("books.site.com")
	idle := func() {
		books.mu.Lock()
		books.last = time.Now().Add(-2 * time.Minute)
		books.mu.Unlock()
	}
	put := "/control/apps/default/books/replicas"

	// Scale up by hand and hold: the idle timeout no longer applies.
	resp, out := control(t, srv, http.MethodPut, put, testToken, `{"replicas":3}`)
	if resp.StatusCode != http.StatusOK || out["hold"] != float64(3) {
		t.Fatalf("hold at 3: %d %v", resp.StatusCode, out)
	}
	if h.lastSet.Load() != 3 || books.held() != 3 {
		t.Fatalf("lastSet=%d held=%d", h.lastSet.Load(), books.held())
	}
	idle()
	before := h.updates.Load()
	g.reapOnce(context.Background())
	if h.updates.Load() != before {
		t.Fatal("the reaper scaled a held app")
	}
	eventually(t, "watch shows 3 replicas", func() bool { return desiredReplicas(g.cache.deployment("default", "books")) == 3 })
	st := g.status(context.Background())
	if s := st.Apps[0]; s.ManualReplicas == nil || *s.ManualReplicas != 3 || s.IdleShutdownInSeconds != nil || !st.Gateway.Controls {
		t.Errorf("status while held: %+v controls=%v", s, st.Gateway.Controls)
	}

	// Stop by hand: requests answer 503 instead of waking it up.
	resp, _ = control(t, srv, http.MethodPut, put, testToken, `{"replicas":0}`)
	if resp.StatusCode != http.StatusOK || h.lastSet.Load() != 0 {
		t.Fatalf("hold at 0: %d lastSet=%d", resp.StatusCode, h.lastSet.Load())
	}
	before = h.updates.Load()
	w := h.do("books.site.com", "/", "")
	if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), "administrator") {
		t.Fatalf("request to an app stopped by hand: %d %q", w.Code, w.Body.String())
	}
	if h.updates.Load() != before {
		t.Fatal("a request woke an app stopped by hand")
	}
	if s := g.status(context.Background()).Apps[0]; s.State != "stopped" || s.DesiredReplicas != 0 {
		t.Errorf("status stopped by hand: %+v", s)
	}
	eventually(t, "watch shows 0 replicas", func() bool { return desiredReplicas(g.cache.deployment("default", "books")) == 0 })
	g.reapOnce(context.Background()) // the cache caught up; the hold must survive the reaper's pass
	if books.held() != 0 {
		t.Fatalf("hold lost after a reaper pass: %d", books.held())
	}

	// Release: the gateway takes over, and the next request wakes the app again.
	resp, out = control(t, srv, http.MethodDelete, put, testToken, "")
	if resp.StatusCode != http.StatusOK || out["hold"] != nil {
		t.Fatalf("release: %d %v", resp.StatusCode, out)
	}
	if books.held() != noHold {
		t.Fatal("still held after release")
	}
	if w := h.do("books.site.com", "/", ""); w.Code != http.StatusOK || h.lastSet.Load() != 1 {
		t.Fatalf("wake after release: %d lastSet=%d", w.Code, h.lastSet.Load())
	}
	// Releasing again is harmless.
	if resp, _ := control(t, srv, http.MethodDelete, put, testToken, ""); resp.StatusCode != http.StatusOK {
		t.Errorf("second release: %d", resp.StatusCode)
	}
}

func TestControlReleaseRestartsIdleClock(t *testing.T) {
	h := newHarness(t, []string{"default"}, deployment("default", "books", "books.site.com", "8000", 1, 1))
	srv := controlServer(t, h)
	h.g.cfg.IdleTimeout = time.Minute
	books, _ := h.g.lookup("books.site.com")
	if resp, _ := control(t, srv, http.MethodPut, "/control/apps/default/books/replicas", testToken, `{"replicas":2}`); resp.StatusCode != 200 {
		t.Fatalf("hold: %d", resp.StatusCode)
	}
	books.mu.Lock()
	books.last = time.Now().Add(-time.Hour)
	books.mu.Unlock()
	control(t, srv, http.MethodDelete, "/control/apps/default/books/replicas", testToken, "")
	before := h.updates.Load()
	h.g.reapOnce(context.Background())
	if h.updates.Load() != before {
		t.Fatal("the app was stopped right after release; it should get the full idle timeout")
	}
}

func TestControlForbiddenByRBAC(t *testing.T) {
	h := newHarness(t, []string{"sites"}, deployment("sites", "locked", "locked.site.com", "80", 1, 1))
	h.cs.PrependReactor("update", "deployments", func(a k8stesting.Action) (bool, runtime.Object, error) {
		if a.GetSubresource() != "scale" {
			return false, nil, nil
		}
		return true, nil, apierrors.NewForbidden(appsv1.Resource("deployments/scale"), "locked", errors.New("RBAC"))
	})
	srv := controlServer(t, h)
	resp, out := control(t, srv, http.MethodPut, "/control/apps/sites/locked/replicas", testToken, `{"replicas":0}`)
	if resp.StatusCode != http.StatusForbidden || out["error"] == nil {
		t.Fatalf("RBAC refusal: %d %v", resp.StatusCode, out)
	}
	if a, _ := h.g.lookup("locked.site.com"); a.held() != noHold || a.down.Load() {
		t.Error("a refused scale left a hold behind")
	}
}

func TestControlHoldSurvivesRepublish(t *testing.T) {
	h := newHarness(t, []string{"default"}, deployment("default", "books", "books.site.com", "8000", 1, 1))
	srv := controlServer(t, h)
	control(t, srv, http.MethodPut, "/control/apps/default/books/replicas", testToken, `{"replicas":2}`)
	d, err := h.cs.AppsV1().Deployments("default").Get(context.Background(), "books", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	d = d.DeepCopy()
	d.Annotations[annotationPort] = "9000"
	if _, err := h.cs.AppsV1().Deployments("default").Update(context.Background(), d, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "new port", func() bool { a, ok := h.g.lookup("books.site.com"); return ok && a.port == 9000 })
	if a, _ := h.g.lookup("books.site.com"); a.held() != 2 {
		t.Errorf("hold after the app was republished: %d, want 2", a.held())
	}
}

func TestControlToken(t *testing.T) {
	long := strings.Repeat("k", minControlToken)
	files := map[string]string{"/s/token": " " + long + "\n", "/s/short": "abc"}
	read := func(p string) ([]byte, error) {
		if v, ok := files[p]; ok {
			return []byte(v), nil
		}
		if p == "/s/denied" {
			return nil, fs.ErrPermission
		}
		return nil, fs.ErrNotExist
	}
	for _, tc := range []struct {
		name  string
		env   map[string]string
		token string
		warn  bool
	}{
		{"nothing", map[string]string{}, "", false},
		{"env", map[string]string{"GATEWAY_CONTROL_TOKEN": long}, long, false},
		{"file, trimmed", map[string]string{"GATEWAY_CONTROL_TOKEN_FILE": "/s/token"}, long, false},
		{"optional Secret missing", map[string]string{"GATEWAY_CONTROL_TOKEN_FILE": "/s/none"}, "", false},
		{"unreadable file", map[string]string{"GATEWAY_CONTROL_TOKEN_FILE": "/s/denied"}, "", true},
		{"short", map[string]string{"GATEWAY_CONTROL_TOKEN_FILE": "/s/short"}, "", true},
		{"short env", map[string]string{"GATEWAY_CONTROL_TOKEN": "hunter2"}, "", true},
		{"whitespace inside", map[string]string{"GATEWAY_CONTROL_TOKEN": long + " " + long}, "", true},
		{"both", map[string]string{"GATEWAY_CONTROL_TOKEN": long, "GATEWAY_CONTROL_TOKEN_FILE": "/s/token"}, "", true},
	} {
		tok, warn := controlToken(func(k string) (string, bool) { v, ok := tc.env[k]; return v, ok }, read)
		if tok != tc.token || (warn != "") != tc.warn {
			t.Errorf("%s: token %q warning %q", tc.name, tok, warn)
		}
	}
}
