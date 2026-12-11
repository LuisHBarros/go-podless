// Command loadtest sends a fixed number of HTTP requests through the gateway
// and prints a summary: status codes, errors, latency percentiles, throughput
// and how long the first request took (the cold start, if the app was asleep).
//
//	go run . -host books.site.com                       # 100000 requests to localhost:30080
//	go run . -n 5000 -c 20 -ramp 10s -host books.site.com
//
// It refuses to target anything but a local or private address unless
// -allow-public is given, so a typo cannot load-test a production server.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
)

type config struct {
	URL         *url.URL
	Host        string
	Method      string
	Total       int
	Concurrency int
	Ramp        time.Duration
	Timeout     time.Duration
	AllowPublic bool
	Progress    time.Duration
}

func parseConfig(args []string, stderr io.Writer) (config, error) {
	fs := flag.NewFlagSet("loadtest", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var (
		cfg    config
		rawURL string
	)
	fs.StringVar(&rawURL, "url", "http://localhost:30080/", "target URL (the gateway's app port by default)")
	fs.StringVar(&cfg.Host, "host", "", "Host header to send; the gateway picks the app by it (e.g. books.site.com)")
	fs.StringVar(&cfg.Method, "method", http.MethodGet, "HTTP method")
	fs.IntVar(&cfg.Total, "n", 100000, "total number of requests")
	fs.IntVar(&cfg.Concurrency, "c", 50, "requests in flight at the same time")
	fs.DurationVar(&cfg.Ramp, "ramp", 0, "spread the start of the concurrent workers over this time (0 = all at once)")
	fs.DurationVar(&cfg.Timeout, "timeout", 90*time.Second, "timeout per request; keep it above GATEWAY_WAKE_TIMEOUT so a cold start is measured")
	fs.BoolVar(&cfg.AllowPublic, "allow-public", false, "allow a target that is not localhost or a private address")
	fs.DurationVar(&cfg.Progress, "progress", 5*time.Second, "how often to print progress to stderr (0 = never)")
	fs.Usage = func() {
		fmt.Fprintf(fs.Output(), "Usage: loadtest [flags]\n\nSends -n requests to -url with -c in flight and prints a summary.\n\nFlags:\n")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return config{}, err
	}
	if fs.NArg() > 0 {
		return config{}, fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}

	u, err := url.Parse(rawURL)
	if err != nil {
		return config{}, fmt.Errorf("-url: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return config{}, fmt.Errorf("-url must start with http:// or https://, got %q", rawURL)
	}
	if u.Hostname() == "" {
		return config{}, fmt.Errorf("-url has no host: %q", rawURL)
	}
	cfg.URL = u
	switch {
	case cfg.Total < 1:
		return config{}, errors.New("-n must be at least 1")
	case cfg.Concurrency < 1:
		return config{}, errors.New("-c must be at least 1")
	case cfg.Ramp < 0:
		return config{}, errors.New("-ramp cannot be negative")
	case cfg.Timeout <= 0:
		return config{}, errors.New("-timeout must be positive")
	}
	if cfg.Concurrency > cfg.Total {
		cfg.Concurrency = cfg.Total
	}
	if err := checkTarget(u, cfg.AllowPublic); err != nil {
		return config{}, err
	}
	return cfg, nil
}

// checkTarget only lets local targets through without -allow-public:
// localhost, *.localhost, and loopback, private or link-local IP addresses
// (kind and k3d nodes sit on private Docker networks). Any other name is
// treated as public, even if it happens to resolve to a local address.
func checkTarget(u *url.URL, allowPublic bool) error {
	if allowPublic || isLocalHost(u.Hostname()) {
		return nil
	}
	return fmt.Errorf("%s is not a local address; pass -allow-public to load-test it on purpose", u.Hostname())
}

func isLocalHost(host string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return false
	}
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast()
}

func newClient(cfg config) *http.Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.MaxIdleConns = cfg.Concurrency
	tr.MaxIdleConnsPerHost = cfg.Concurrency
	tr.MaxConnsPerHost = 0
	return &http.Client{
		Transport: tr,
		Timeout:   cfg.Timeout,
		// Measure the response the gateway gave, not the page a redirect leads to.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func main() {
	cfg, err := parseConfig(os.Args[1:], os.Stderr)
	if errors.Is(err, flag.ErrHelp) {
		os.Exit(0)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "loadtest:", err)
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	host := cfg.Host
	if host == "" {
		host = cfg.URL.Host
	}
	fmt.Fprintf(os.Stderr, "loadtest: %d × %s %s (Host: %s), %d in flight, ramp %s. Ctrl-C stops early.\n",
		cfg.Total, cfg.Method, cfg.URL, host, cfg.Concurrency, cfg.Ramp)

	res := run(ctx, cfg, newClient(cfg), os.Stderr)
	res.print(os.Stdout)
	if res.failed() > 0 || res.interrupted {
		os.Exit(2)
	}
}
