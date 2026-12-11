package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// sample is the outcome of one request: an HTTP status, or a transport error
// (status 0, err set) when no response came back.
type sample struct {
	status  int
	err     string
	latency time.Duration
	bytes   int64
}

// result holds everything the summary needs.
type result struct {
	cfg         config
	first       sample          // the request sent alone, before the load
	latencies   []time.Duration // every request after the first, sorted
	statuses    map[int]int
	errors      map[string]int
	bytes       int64
	sent        int
	elapsed     time.Duration // whole run, first request included
	loadElapsed time.Duration // concurrent phase only
	interrupted bool
}

// run sends one request on its own, so its latency is the cold start when the
// app was at 0 replicas, then the remaining cfg.Total-1 with cfg.Concurrency
// workers. With cfg.Ramp > 0 worker i starts at Ramp*i/Concurrency.
func run(ctx context.Context, cfg config, client *http.Client, progress io.Writer) *result {
	res := &result{cfg: cfg, statuses: map[int]int{}, errors: map[string]int{}}
	start := time.Now()

	res.first = do(ctx, client, cfg)
	res.add(res.first)

	var (
		issued atomic.Int64 // requests handed to workers, first one excluded
		done   atomic.Int64
		mu     sync.Mutex
		wg     sync.WaitGroup
	)
	remaining := int64(cfg.Total - 1)
	loadStart := time.Now()

	stopProgress := make(chan struct{})
	var progressDone sync.WaitGroup
	if cfg.Progress > 0 && progress != nil && remaining > 0 {
		progressDone.Add(1)
		go func() {
			defer progressDone.Done()
			t := time.NewTicker(cfg.Progress)
			defer t.Stop()
			for {
				select {
				case <-stopProgress:
					return
				case <-t.C:
					n := done.Load()
					secs := time.Since(loadStart).Seconds()
					fmt.Fprintf(progress, "  %d/%d done, %.0f req/s\n", n+1, cfg.Total, float64(n)/secs)
				}
			}
		}()
	}

	workers := cfg.Concurrency
	if int64(workers) > remaining {
		workers = int(remaining)
	}
	for i := 0; i < workers; i++ {
		delay := time.Duration(0)
		if cfg.Ramp > 0 {
			delay = cfg.Ramp * time.Duration(i) / time.Duration(cfg.Concurrency)
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			if delay > 0 {
				t := time.NewTimer(delay)
				select {
				case <-ctx.Done():
					t.Stop()
					return
				case <-t.C:
				}
			}
			var local []sample
			for ctx.Err() == nil && issued.Add(1) <= remaining {
				s := do(ctx, client, cfg)
				if s.err == errCanceled {
					break // stopped mid-request: not a failure of the target
				}
				local = append(local, s)
				done.Add(1)
			}
			mu.Lock()
			for _, s := range local {
				res.add(s)
				res.latencies = append(res.latencies, s.latency)
			}
			mu.Unlock()
		}()
	}
	wg.Wait()
	close(stopProgress)
	progressDone.Wait()

	res.loadElapsed = time.Since(loadStart)
	res.elapsed = time.Since(start)
	res.interrupted = ctx.Err() != nil && res.sent < cfg.Total
	sort.Slice(res.latencies, func(i, j int) bool { return res.latencies[i] < res.latencies[j] })
	return res
}

const errCanceled = "canceled"

func do(ctx context.Context, client *http.Client, cfg config) sample {
	req, err := http.NewRequestWithContext(ctx, cfg.Method, cfg.URL.String(), nil)
	if err != nil {
		return sample{err: err.Error()}
	}
	if cfg.Host != "" {
		req.Host = cfg.Host
	}
	req.Header.Set("User-Agent", "go-podless-loadtest")
	t0 := time.Now()
	resp, err := client.Do(req)
	if err != nil {
		return sample{err: classify(ctx, err), latency: time.Since(t0)}
	}
	// Read the whole body so the connection goes back to the pool, and so the
	// latency covers the full response, not just the headers.
	n, err := io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	s := sample{status: resp.StatusCode, latency: time.Since(t0), bytes: n}
	if err != nil {
		s.status, s.err = 0, classify(ctx, err)
		if s.err != errCanceled {
			s.err = "body: " + s.err
		}
	}
	return s
}

// classify turns a transport error into a short label so that 100000 errors
// group into a few lines of the summary.
func classify(ctx context.Context, err error) string {
	var ne net.Error
	switch {
	case ctx.Err() != nil: // the run was stopped, not the target failing
		return errCanceled
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &ne) && ne.Timeout():
		return "timeout"
	case errors.Is(err, syscall.ECONNREFUSED):
		return "connection refused"
	case errors.Is(err, syscall.ECONNRESET), errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		return "connection reset/closed"
	case errors.Is(err, syscall.EADDRNOTAVAIL):
		return "no free local ports (lower -c)"
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return "DNS: " + dnsErr.Err
	}
	msg := err.Error()
	if i := strings.LastIndex(msg, ": "); i >= 0 {
		msg = msg[i+2:]
	}
	if len(msg) > 60 {
		msg = msg[:60] + "…"
	}
	return msg
}

func (r *result) add(s sample) {
	if s.err == errCanceled {
		return
	}
	r.sent++
	r.bytes += s.bytes
	if s.err != "" {
		r.errors[s.err]++
		return
	}
	r.statuses[s.status]++
}

func ok(status int) bool { return status >= 200 && status < 400 }

// failed counts transport errors and responses with status 400 or above.
func (r *result) failed() int {
	n := 0
	for _, c := range r.errors {
		n += c
	}
	for st, c := range r.statuses {
		if !ok(st) {
			n += c
		}
	}
	return n
}

// percentile uses the nearest-rank method on an ascending slice.
func percentile(sorted []time.Duration, p float64) time.Duration {
	if len(sorted) == 0 {
		return 0
	}
	rank := int(math.Ceil(p / 100 * float64(len(sorted))))
	if rank < 1 {
		rank = 1
	}
	if rank > len(sorted) {
		rank = len(sorted)
	}
	return sorted[rank-1]
}

func (r *result) print(w io.Writer) {
	fmt.Fprintln(w)
	if r.interrupted {
		fmt.Fprintf(w, "Stopped early: %d of %d requests sent.\n\n", r.sent, r.cfg.Total)
	}
	fmt.Fprintf(w, "Requests   %d sent, %d ok (2xx/3xx), %d failed\n", r.sent, r.sent-r.failed(), r.failed())

	codes := make([]int, 0, len(r.statuses))
	for st := range r.statuses {
		codes = append(codes, st)
	}
	sort.Ints(codes)
	for _, st := range codes {
		fmt.Fprintf(w, "  HTTP %d  %d\n", st, r.statuses[st])
	}
	errs := make([]string, 0, len(r.errors))
	for e := range r.errors {
		errs = append(errs, e)
	}
	sort.Slice(errs, func(i, j int) bool { return r.errors[errs[i]] > r.errors[errs[j]] })
	for _, e := range errs {
		fmt.Fprintf(w, "  error: %s  %d\n", e, r.errors[e])
	}

	fmt.Fprintln(w)
	first := fmt.Sprintf("HTTP %d", r.first.status)
	if r.first.err != "" {
		first = "error: " + r.first.err
	}
	fmt.Fprintf(w, "First      %s in %s (the cold start, if the app was at 0 replicas)\n", first, round(r.first.latency))
	if n := len(r.latencies); n > 0 {
		fmt.Fprintf(w, "Latency    p50 %s  p95 %s  p99 %s  max %s  (%d requests after the first)\n",
			round(percentile(r.latencies, 50)), round(percentile(r.latencies, 95)),
			round(percentile(r.latencies, 99)), round(r.latencies[n-1]), n)
		fmt.Fprintf(w, "Throughput %.0f req/s over %s with %d in flight\n",
			float64(n)/r.loadElapsed.Seconds(), round(r.loadElapsed), r.cfg.Concurrency)
	}
	fmt.Fprintf(w, "Total      %s, %s received\n", round(r.elapsed), humanBytes(r.bytes))
}

func round(d time.Duration) time.Duration {
	switch {
	case d >= time.Second:
		return d.Round(10 * time.Millisecond)
	case d >= time.Millisecond:
		return d.Round(10 * time.Microsecond)
	}
	return d.Round(time.Microsecond)
}

func humanBytes(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KiB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d B", n)
}
