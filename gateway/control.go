package main

// Manual scaling, for the dashboard's controls. Off unless a control token is configured
// (GATEWAY_CONTROL_TOKEN_FILE or GATEWAY_CONTROL_TOKEN); with no token these routes do not exist.
//
//	GET    /control/session                            → 204 when the token is right
//	PUT    /control/apps/{namespace}/{name}/replicas   {"replicas": N} → scale to N and hold it there
//	DELETE /control/apps/{namespace}/{name}/replicas   → release the hold; the gateway takes over again
//
// A hold pins the replica count: the idle timeout does not scale a held app to 0, and an app held at
// 0 answers 503 instead of waking up, until someone releases it. Holds live in the gateway's
// memory, so a restart (every deploy) releases them all.
//
// Every route needs the token, as "Authorization: Bearer <token>" or "X-Control-Token: <token>". The
// dashboard uses the second, so a proxy's own basic_auth can keep the Authorization header. A
// browser never adds either header by itself,
// so another site cannot make a logged-in visitor's browser send a scale request (CSRF); on top of
// that, requests a browser marks as cross-site are refused, PUT needs a JSON body (which a plain
// cross-site form cannot send) and no route answers CORS preflights.
//
// Only apps the gateway publishes can be scaled, and Kubernetes RBAC still decides: the gateway
// cannot scale a Deployment its Role does not cover, whatever the request says.

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"mime"
	"net/http"
	"strings"
	"sync"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// controlTokenHeader carries the token when the Authorization header belongs to a proxy in front.
const controlTokenHeader = "X-Control-Token"

const (
	headerContentType = "Content-Type"
	jsonContentType   = "application/json; charset=utf-8"
)

// controlsEnabled reports whether the manual controls are on.
func (g *gateway) controlsEnabled() bool { return g.cfg.ControlToken != "" }

// registerControl adds the /control/ routes to the admin mux, if a token is configured.
func (g *gateway) registerControl(mux *http.ServeMux) {
	if !g.controlsEnabled() {
		return
	}
	mux.Handle("GET /control/session", g.controlAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})))
	mux.Handle("PUT /control/apps/{namespace}/{name}/replicas", g.controlAuth(http.HandlerFunc(g.handleHold)))
	mux.Handle("DELETE /control/apps/{namespace}/{name}/replicas", g.controlAuth(http.HandlerFunc(g.handleRelease)))
	g.registerLoadTest(mux)
}

// controlAuth checks the bearer token and refuses cross-site browser requests.
func (g *gateway) controlAuth(next http.Handler) http.Handler {
	want := sha256.Sum256([]byte(g.cfg.ControlToken))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		// Sent by every current browser. "same-origin" is the dashboard itself, "none" a request the
		// user typed. Anything else came from another site. curl sends no such header.
		if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" && site != "none" {
			controlError(w, http.StatusForbidden, "cross-site request refused")
			return
		}
		got, ok := r.Header.Get(controlTokenHeader), true
		if got == "" {
			got, ok = strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		}
		// Comparing hashes keeps the comparison constant-time and hides the token's length.
		sum := sha256.Sum256([]byte(strings.TrimSpace(got)))
		if !ok || subtle.ConstantTimeCompare(sum[:], want[:]) != 1 {
			// Nothing taken from the request goes into the log, so a caller cannot forge log lines.
			g.authFailures.note("control: rejected %d request(s) with a missing or wrong token")
			w.Header().Set("WWW-Authenticate", `Bearer realm="go-podless"`)
			controlError(w, http.StatusUnauthorized, "missing or wrong control token")
			return
		}
		next.ServeHTTP(w, r)
	})
}

type holdRequest struct {
	Replicas *int32 `json:"replicas"`
}

type holdResponse struct {
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	// Hold is the manual replica count, or null when the gateway scales the app on its own.
	Hold *int32 `json:"hold"`
}

func (g *gateway) handleHold(w http.ResponseWriter, r *http.Request) {
	a, ok := g.controlApp(w, r)
	if !ok {
		return
	}
	if mt, _, err := mime.ParseMediaType(r.Header.Get(headerContentType)); err != nil || mt != "application/json" {
		controlError(w, http.StatusUnsupportedMediaType, "send a JSON body with Content-Type: application/json")
		return
	}
	var req holdRequest
	dec := json.NewDecoder(io.LimitReader(r.Body, 1<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil || req.Replicas == nil {
		controlError(w, http.StatusBadRequest, `send {"replicas": N}`)
		return
	}
	n := *req.Replicas
	if n < 0 || n > maxWakeReplicas {
		controlError(w, http.StatusBadRequest, fmt.Sprintf("replicas must be between 0 and %d", maxWakeReplicas))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	if err := g.holdAt(ctx, a, n); err != nil {
		status, msg := http.StatusBadGateway, "Kubernetes did not accept the change"
		switch {
		case apierrors.IsForbidden(err):
			status, msg = http.StatusForbidden, "the gateway's Kubernetes Role does not allow scaling this app"
		case apierrors.IsNotFound(err):
			status, msg = http.StatusNotFound, "the Deployment no longer exists"
		case errors.Is(err, context.DeadlineExceeded):
			status, msg = http.StatusGatewayTimeout, "Kubernetes did not answer in time"
		}
		// Only the gateway's own wording goes into the log, never values taken from the request.
		log.Printf("%s: manual scale failed: %s", a.key(), msg)
		controlError(w, status, msg)
		return
	}
	log.Printf("%s: held at %d by hand", a.key(), a.held())
	writeJSON(w, holdResponse{Namespace: a.namespace, Name: a.name, Hold: &n})
}

func (g *gateway) handleRelease(w http.ResponseWriter, r *http.Request) {
	a, ok := g.controlApp(w, r)
	if !ok {
		return
	}
	if g.release(a) {
		log.Printf("%s: hold released by hand; scaling on its own again", a.key())
	}
	writeJSON(w, holdResponse{Namespace: a.namespace, Name: a.name})
}

// controlApp finds the app named in the path. Only apps the gateway publishes can be controlled.
func (g *gateway) controlApp(w http.ResponseWriter, r *http.Request) (*app, bool) {
	a, ok := g.lookupKey(r.PathValue("namespace"), r.PathValue("name"))
	if !ok {
		controlError(w, http.StatusNotFound, "no app published by the gateway has that namespace and name")
	}
	return a, ok
}

// holdAt scales the app to n and holds it there.
func (g *gateway) holdAt(ctx context.Context, a *app, n int32) error {
	a.scaling.Lock()
	defer a.scaling.Unlock()
	api := g.k8s.AppsV1().Deployments(a.namespace)
	s, err := api.GetScale(ctx, a.name, metav1.GetOptions{})
	if err != nil {
		return err
	}
	if s.Spec.Replicas != n {
		s.Spec.Replicas = n
		if _, err := api.UpdateScale(ctx, a.name, s, metav1.UpdateOptions{}); err != nil {
			return err
		}
	}
	a.hold.Store(n)
	a.down.Store(n == 0)
	return nil
}

// release hands the app back to the gateway. The replica count stays as it is, and the idle clock
// starts again from now, so a running app gets the full idle timeout before it is stopped.
// Reports whether there was a hold.
func (g *gateway) release(a *app) bool {
	a.scaling.Lock()
	defer a.scaling.Unlock()
	had := a.hold.Swap(noHold) != noHold
	if had {
		a.mu.Lock()
		a.last = time.Now()
		a.mu.Unlock()
	}
	return had
}

func controlError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set(headerContentType, jsonContentType)
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set(headerContentType, jsonContentType)
	_ = json.NewEncoder(w).Encode(v)
}

// failureLog logs a repeated failure at most once a minute, with a count, so a scan or a burst
// cannot flood the log.
type failureLog struct {
	mu     sync.Mutex
	last   time.Time
	missed int
}

// note counts one failure. format takes the count as its only verb.
func (f *failureLog) note(format string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.missed++
	if time.Since(f.last) < time.Minute {
		return
	}
	log.Printf(format, f.missed)
	f.last, f.missed = time.Now(), 0
}
