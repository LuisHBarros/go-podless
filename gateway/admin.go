package main

import (
	"bytes"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

// adminHandler serves the dashboard and /status on a port separate from the
// apps' port, so no app path can collide with them.
//
//	/          → redirects to /ui/
//	/ui/       → dashboard (gateway-status), already pointed at /status
//	/status    → JSON with the state of the apps
//	/healthz   → 200 when the process responds
//	/readyz    → 200 when the Kubernetes cache is synced
//	/control/  → manual scaling, only with a control token (see control.go)
func (g *gateway) adminHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/status", g.handleStatus)
	g.registerControl(mux)
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("ok\n"))
	})
	mux.HandleFunc("/readyz", func(w http.ResponseWriter, r *http.Request) {
		if g.cache == nil || !g.cache.hasSynced() {
			http.Error(w, "cache not synced", http.StatusServiceUnavailable)
			return
		}
		w.Write([]byte("ok\n"))
	})
	if g.cfg.UIDir != "" {
		mux.Handle("/ui/", uiHandler(g.cfg.UIDir))
		mux.HandleFunc("/{$}", func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "/ui/", http.StatusFound)
		})
	}
	return mux
}

// statusMeta points the dashboard at the gateway's /status.
var statusMeta = []byte(`<meta name="status-url" content="/status">`)

func uiHandler(dir string) http.Handler {
	files := http.StripPrefix("/ui/", http.FileServer(http.Dir(dir)))
	index := filepath.Join(dir, "index.html")
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/ui/" && r.URL.Path != "/ui/index.html" {
			// Without this the browser heuristically reuses stale JS/CSS after a
			// redeploy. no-cache revalidates via Last-Modified (304 if unchanged).
			w.Header().Set("Cache-Control", "no-cache")
			files.ServeHTTP(w, r)
			return
		}
		page, err := os.ReadFile(index)
		if err != nil {
			http.Error(w, "dashboard not found in "+dir, http.StatusNotFound)
			return
		}
		page = injectStatusMeta(page)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		http.ServeContent(w, r, "index.html", time.Time{}, bytes.NewReader(page))
	})
}

// injectStatusMeta inserts the meta tag right after <head>. The dashboard uses
// the first one it finds, so an existing meta further down does no harm.
func injectStatusMeta(page []byte) []byte {
	i := bytes.Index(bytes.ToLower(page), []byte("<head>"))
	if i < 0 {
		return page
	}
	i += len("<head>")
	out := make([]byte, 0, len(page)+len(statusMeta)+1)
	out = append(out, page[:i]...)
	out = append(out, '\n')
	out = append(out, statusMeta...)
	return append(out, page[i:]...)
}
