package main

import (
	"bytes"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

// adminHandler serve o painel e o /status numa porta separada da dos apps,
// para que nenhum caminho de app colida com eles.
//
//	/          → redireciona para /ui/
//	/ui/       → painel (gateway-status), já apontando para /status
//	/status    → JSON do estado dos apps
//	/healthz   → 200 quando o processo responde
//	/readyz    → 200 quando o cache do Kubernetes está sincronizado
func (g *gateway) adminHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/status", g.handleStatus)
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("ok\n"))
	})
	mux.HandleFunc("/readyz", func(w http.ResponseWriter, r *http.Request) {
		if g.cache == nil || !g.cache.hasSynced() {
			http.Error(w, "cache não sincronizado", http.StatusServiceUnavailable)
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

// statusMeta aponta o painel para o /status do gateway.
var statusMeta = []byte(`<meta name="status-url" content="/status">`)

func uiHandler(dir string) http.Handler {
	files := http.StripPrefix("/ui/", http.FileServer(http.Dir(dir)))
	index := filepath.Join(dir, "index.html")
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/ui/" && r.URL.Path != "/ui/index.html" {
			// Sem isto o navegador reaproveita JS/CSS antigos por heurística depois de
			// um redeploy. no-cache revalida pelo Last-Modified (304 se não mudou).
			w.Header().Set("Cache-Control", "no-cache")
			files.ServeHTTP(w, r)
			return
		}
		page, err := os.ReadFile(index)
		if err != nil {
			http.Error(w, "painel não encontrado em "+dir, http.StatusNotFound)
			return
		}
		page = injectStatusMeta(page)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		http.ServeContent(w, r, "index.html", time.Time{}, bytes.NewReader(page))
	})
}

// injectStatusMeta põe a meta logo depois de <head>. O painel usa a primeira
// que achar, então uma meta já existente mais abaixo não atrapalha.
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
