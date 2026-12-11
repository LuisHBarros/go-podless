package main

import (
	"context"
	"fmt"
	"io"
	"sort"
	"sync/atomic"
	"time"

	"github.com/LuisHBarros/go-podless/loadtest/bench"
)

// runWithProgress runs the test and, every cfg.Progress, prints how far it got to w.
func runWithProgress(ctx context.Context, cfg config, w io.Writer) *bench.Result {
	var done atomic.Int64
	bc := cfg.Config
	bc.Done = &done

	stop := make(chan struct{})
	finished := make(chan struct{})
	if cfg.Progress > 0 && w != nil && cfg.Total > 1 {
		go func() {
			defer close(finished)
			start := time.Now()
			t := time.NewTicker(cfg.Progress)
			defer t.Stop()
			for {
				select {
				case <-stop:
					return
				case <-t.C:
					n := done.Load()
					fmt.Fprintf(w, "  %d/%d done, %.0f req/s\n", n, cfg.Total, float64(n)/time.Since(start).Seconds())
				}
			}
		}()
	} else {
		close(finished)
	}
	res := bench.Run(ctx, bc, bench.NewClient(bc))
	close(stop)
	<-finished
	return res
}

func printSummary(w io.Writer, r *bench.Result) {
	fmt.Fprintln(w)
	if r.Interrupted {
		fmt.Fprintf(w, "Stopped early: %d of %d requests sent.\n\n", r.Sent, r.Config.Total)
	}
	fmt.Fprintf(w, "Requests   %d sent, %d ok (2xx/3xx), %d failed\n", r.Sent, r.Sent-r.Failed(), r.Failed())

	codes := make([]int, 0, len(r.Statuses))
	for st := range r.Statuses {
		codes = append(codes, st)
	}
	sort.Ints(codes)
	for _, st := range codes {
		fmt.Fprintf(w, "  HTTP %d  %d\n", st, r.Statuses[st])
	}
	errs := make([]string, 0, len(r.Errors))
	for e := range r.Errors {
		errs = append(errs, e)
	}
	sort.Slice(errs, func(i, j int) bool { return r.Errors[errs[i]] > r.Errors[errs[j]] })
	for _, e := range errs {
		fmt.Fprintf(w, "  error: %s  %d\n", e, r.Errors[e])
	}

	fmt.Fprintln(w)
	first := fmt.Sprintf("HTTP %d", r.First.Status)
	if r.First.Err != "" {
		first = "error: " + r.First.Err
	}
	fmt.Fprintf(w, "First      %s in %s (the cold start, if the app was at 0 replicas)\n", first, round(r.First.Latency))
	if n := len(r.Latencies); n > 0 {
		fmt.Fprintf(w, "Latency    p50 %s  p95 %s  p99 %s  max %s  (%d requests after the first)\n",
			round(r.Percentile(50)), round(r.Percentile(95)),
			round(r.Percentile(99)), round(r.Latencies[n-1]), n)
		fmt.Fprintf(w, "Throughput %.0f req/s over %s with %d in flight\n",
			r.Throughput(), round(r.LoadElapsed), r.Config.Concurrency)
	}
	fmt.Fprintf(w, "Total      %s, %s received\n", round(r.Elapsed), humanBytes(r.Bytes))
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
