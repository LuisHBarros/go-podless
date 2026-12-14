package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strconv"
	"strings"
	"time"
)

// config comes from environment variables, all optional.
type config struct {
	Namespaces        []string      // GATEWAY_NAMESPACES (comma-separated list)
	Addr              string        // GATEWAY_ADDR: app traffic
	AdminAddr         string        // GATEWAY_ADMIN_ADDR: /status, /ui/, /healthz
	NodePort          int           // GATEWAY_NODE_PORT: informational only, shown in /status
	IdleTimeout       time.Duration // GATEWAY_IDLE_TIMEOUT: time without requests before scaling to 0
	WakeTimeout       time.Duration // GATEWAY_WAKE_TIMEOUT: how long a request waits for the pod to come up
	MaxWakeWaiters    int           // GATEWAY_MAX_WAKE_WAITERS: requests that may wait on cold starts at once, all apps together
	ReapInterval      time.Duration // GATEWAY_REAP_INTERVAL: how often to look for idle apps
	DiscoveryInterval time.Duration // GATEWAY_DISCOVERY_INTERVAL: cache resync (changes arrive immediately via watch)
	MetricsTTL        time.Duration // GATEWAY_METRICS_TTL: cache for metrics-server data
	UIDir             string        // GATEWAY_UI_DIR: dashboard folder; empty disables /ui/
	CORSOrigin        string        // GATEWAY_CORS_ORIGIN: Access-Control-Allow-Origin for /status
	// ControlToken turns on the /control/ routes (manual scaling) when set. It comes from
	// GATEWAY_CONTROL_TOKEN_FILE (a mounted Secret) or GATEWAY_CONTROL_TOKEN. Empty disables them.
	ControlToken string
	// ControlWarning explains why a configured token was not used, for the startup log.
	ControlWarning string
}

// defaultMaxWakeWaiters caps the requests held while apps wake up. Each one costs about 25 KiB
// (two goroutines, the connection's buffers and the request), so 500 is about 12 MiB, which leaves
// room under the manifest's 128 MiB limit. It stays above the dashboard load test's top
// concurrency (maxLoadConcurrency), so a load test on a sleeping app is never turned away.
const defaultMaxWakeWaiters = 500

// minControlToken is the shortest token accepted. A short token could be guessed, so the
// controls stay off instead of running with it.
const minControlToken = 32

func defaultConfig() config {
	return config{
		Namespaces:        []string{"default"},
		Addr:              ":8080",
		AdminAddr:         ":8081",
		NodePort:          30080,
		IdleTimeout:       10 * time.Minute,
		WakeTimeout:       time.Minute,
		MaxWakeWaiters:    defaultMaxWakeWaiters,
		ReapInterval:      30 * time.Second,
		DiscoveryInterval: 15 * time.Second,
		MetricsTTL:        10 * time.Second,
		UIDir:             "/ui",
	}
}

// loadConfig takes os.LookupEnv (or a stand-in in tests).
func loadConfig(lookupEnv func(string) (string, bool)) (config, error) {
	getenv := func(k string) string { v, _ := lookupEnv(k); return v }
	c := defaultConfig()
	if v := getenv("GATEWAY_NAMESPACES"); v != "" {
		c.Namespaces = splitList(v)
		if len(c.Namespaces) == 0 {
			return c, fmt.Errorf("GATEWAY_NAMESPACES is empty")
		}
	}
	str := func(key string, dst *string) {
		if v, ok := lookupEnv(key); ok {
			*dst = v
		}
	}
	if v := getenv("GATEWAY_ADDR"); v != "" {
		c.Addr = v
	}
	if v := getenv("GATEWAY_ADMIN_ADDR"); v != "" {
		c.AdminAddr = v
	}
	str("GATEWAY_UI_DIR", &c.UIDir)
	str("GATEWAY_CORS_ORIGIN", &c.CORSOrigin)

	c.ControlToken, c.ControlWarning = controlToken(lookupEnv, os.ReadFile)

	if v := getenv("GATEWAY_NODE_PORT"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			return c, fmt.Errorf("GATEWAY_NODE_PORT: %w", err)
		}
		c.NodePort = n
	}
	if err := positiveInt("GATEWAY_MAX_WAKE_WAITERS", getenv("GATEWAY_MAX_WAKE_WAITERS"), &c.MaxWakeWaiters); err != nil {
		return c, err
	}
	for key, dst := range map[string]*time.Duration{
		"GATEWAY_IDLE_TIMEOUT":       &c.IdleTimeout,
		"GATEWAY_WAKE_TIMEOUT":       &c.WakeTimeout,
		"GATEWAY_REAP_INTERVAL":      &c.ReapInterval,
		"GATEWAY_DISCOVERY_INTERVAL": &c.DiscoveryInterval,
		"GATEWAY_METRICS_TTL":        &c.MetricsTTL,
	} {
		v := getenv(key)
		if v == "" {
			continue
		}
		d, err := time.ParseDuration(v)
		if err != nil || d <= 0 {
			return c, fmt.Errorf("%s=%q: use a positive duration, such as 10m or 30s", key, v)
		}
		*dst = d
	}
	return c, nil
}

// positiveInt sets *dst from v, a positive integer. An empty v leaves *dst as it is.
func positiveInt(key, v string, dst *int) error {
	if v == "" {
		return nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 {
		return fmt.Errorf("%s=%q: use a positive integer, such as 500", key, v)
	}
	*dst = n
	return nil
}

// controlToken reads the token for the /control/ routes. Any problem turns the controls off and
// returns a warning instead of an error: the gateway keeps routing traffic either way, and a
// missing Secret (the default) is not a mistake.
func controlToken(lookupEnv func(string) (string, bool), readFile func(string) ([]byte, error)) (token, warning string) {
	file, _ := lookupEnv("GATEWAY_CONTROL_TOKEN_FILE")
	env, _ := lookupEnv("GATEWAY_CONTROL_TOKEN")
	file, env = strings.TrimSpace(file), strings.TrimSpace(env)
	switch {
	case file != "" && env != "":
		return "", "both GATEWAY_CONTROL_TOKEN and GATEWAY_CONTROL_TOKEN_FILE are set; manual controls are off"
	case file != "":
		b, err := readFile(file)
		if errors.Is(err, fs.ErrNotExist) {
			return "", "" // optional Secret not created: controls off, nothing to warn about
		}
		if err != nil {
			return "", fmt.Sprintf("reading %s: %v; manual controls are off", file, err)
		}
		token = strings.TrimSpace(string(b))
	default:
		token = env
	}
	switch {
	case token == "":
		return "", ""
	case len(token) < minControlToken:
		return "", fmt.Sprintf("the control token has %d characters, fewer than %d; manual controls are off", len(token), minControlToken)
	case strings.ContainsAny(token, " \t\r\n"):
		return "", "the control token contains whitespace; manual controls are off"
	}
	return token, ""
}

func splitList(s string) []string {
	var out []string
	seen := map[string]bool{}
	for _, p := range strings.Split(s, ",") {
		p = strings.TrimSpace(p)
		if p != "" && !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	return out
}
