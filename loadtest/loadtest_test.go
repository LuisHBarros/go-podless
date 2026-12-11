package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/LuisHBarros/go-podless/loadtest/bench"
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

// The command prints status counts, the first request and the percentiles, and its progress
// lines count every finished request.
func TestRunWithProgressAndSummary(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(time.Millisecond)
		io.WriteString(w, "hello")
	}))
	defer srv.Close()
	u, _ := url.Parse(srv.URL + "/")
	cfg := config{Config: bench.Config{URL: u, Host: "books.site.com", Method: http.MethodGet, Total: 300, Concurrency: 4, Timeout: 5 * time.Second}, Progress: 20 * time.Millisecond}

	var progress strings.Builder
	res := runWithProgress(context.Background(), cfg, &progress)
	if res.Sent != 300 || res.Failed() != 0 {
		t.Fatalf("sent %d, failed %d", res.Sent, res.Failed())
	}
	if !strings.Contains(progress.String(), "/300 done") {
		t.Errorf("no progress line: %q", progress.String())
	}

	var out strings.Builder
	printSummary(&out, res)
	for _, want := range []string{"300 sent, 300 ok", "HTTP 200  300", "First      HTTP 200", "p50", "p99", "req/s"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("summary misses %q:\n%s", want, out.String())
		}
	}
}
