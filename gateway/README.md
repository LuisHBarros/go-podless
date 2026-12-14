# Gateway internals

How the Go gateway works inside. To deploy, configure and use it, see the [root README](../README.md).

## Watch-based cache

[`cache.go`](cache.go) runs four informers per watched namespace:

- **Deployments** filtered by `gateway=enabled`;
- **all Pods**, because pods do not inherit the Deployment's label;
- **all Services** and **EndpointSlices**, to route each request to a ready pod (see below).

Every Deployment event calls `rebuild()` ([`gateway.go`](gateway.go)), which recomputes the
host → app table. An app whose namespace/name, port and selector did not change keeps its
`*app` value, and so keeps its counters. The test `TestDiscovery` checks this:

```go
books, _ := g.lookup("books.site.com")
// ... create the "photos" Deployment through the API ...
eventually(t, "photos published", func() bool { _, ok := g.lookup("photos.site.com"); return ok })
if again, _ := g.lookup("books.site.com"); again != books {
	t.Error("books was recreated and lost its counters")
}
```

All of these read only the cache:

- routing, including the choice of pod;
- the check whether an app is ready;
- the reaper's check whether an app is running;
- `/status`.

The Kubernetes API is called only for `GetScale`/`UpdateScale`. `TestRunningAppSkipsAPI` sends 5
requests to a running app and asserts zero API calls.

## Load balancing across replicas

The gateway does not send requests to the Service's virtual IP. kube-proxy balances per TCP
connection, and the gateway keeps connections alive, so the first connections, which all opened
while only one pod was ready, would keep carrying the load (issue #1).

Instead, `upstream()` ([`gateway.go`](gateway.go)) picks a pod for every request:

1. `endpoints()` ([`cache.go`](cache.go)) finds the Service port whose number is `gateway/port`, then
   collects the ready addresses for that port name from the Service's EndpointSlices. The pod port
   comes from the slice, so a `targetPort` that differs from the Service port works. IPv4 addresses
   are preferred over IPv6.
2. The app takes them round-robin.
3. With no Service, no matching port or no ready endpoint in the cache, the request goes to the
   Service address as before.

The original `Host` header is kept. `TestBalancesAcrossReadyEndpoints` sends 10 requests to two
ready pods and expects 5 on each, none on a pod that is not ready, and a fallback to the Service
once the slices are gone.

## Wake-up

`wake()` decides under the app's `scaling` mutex:

1. **Fast path:** if the app is not marked `down` and the cache shows a ready replica, it returns at
   once.
2. **Otherwise** `scaleUp()` reads the scale. Only when the scale is `< 1` does it set the scale to
   `gateway/replicas`. Then it clears `down`.
3. The mutex is released. `waitReady()` polls every 250 ms until the cache shows a ready replica and a
   TCP dial to the Service succeeds.

The first request does the scaling. Requests that come in while it runs wait on the mutex, then find
the scale already ≥ 1 and make no update. `TestColdStartConcurrent` sends 20 parallel requests of
1 MiB each to a sleeping app. It expects every one to return 200, with exactly one `UpdateScale` call.

### Cap on waiting requests

A waiting request is a goroutine and an open connection, about 25 KiB in all, held for up to
`GATEWAY_WAKE_TIMEOUT`. A burst against a sleeping app could hold enough of them to push the gateway
past its 128 MiB limit, so `gateway.waiting` counts them across all apps and stops at
`GATEWAY_MAX_WAKE_WAITERS` (default 500):

- The fast path takes the mutex with `TryLock` and needs no slot. A running app is never turned away.
- Any request that may wait, on the mutex or in `waitReady()`, takes a slot first and gives it back
  when `wake()` returns.
- With every slot taken, the request gets `503` with `Retry-After: 5` at once. The rejections are
  logged at most once a minute, with a count.

500 is about 12 MiB of waiting requests and stays above the dashboard load test's top concurrency
(200). `TestColdStartWaiterCap` fills a cap of 3, checks that the fourth request gets `503` without
waiting while a running app still answers `200`, then wakes the app and checks that the three are
served and their slots freed.

## Idle shutdown and the `down` flag

Each app records `active` (requests in flight) and `last` (the end of the last request, or the moment
the app was registered). Every `GATEWAY_REAP_INTERVAL`, `reapOnce()` takes each app's `scaling` mutex.
It scales the app to 0 when all of these hold:

- the app is not already `down`;
- the cache shows `spec.replicas > 0`;
- `active == 0`;
- `time.Since(last) >= GATEWAY_IDLE_TIMEOUT`.

After a scale-down the watch can take a moment to deliver `spec.replicas=0`. Meanwhile the cache
still says the app is ready. The `down` flag covers that gap:

- `wake()` ignores the cache's "ready" while `down` is set, so a new request scales the app back up;
- `/status` reports `desiredReplicas: 0`, so the state shows as `stopping`;
- the reaper clears `down` once the cache shows 0 replicas.

`TestReaper` covers all three, plus a busy app and an app that is already stopped (no API call).

Because `last` starts when the app is registered, a restarted gateway gives every running app a full
idle timeout.

## Requests per second

`requestsPerSecond` in `/status` is the average number of finished requests over the last
10 *completed* seconds. The current second is left out, because it is still partial. It uses a ring
of 11 per-second buckets keyed by Unix second, so stale buckets are ignored. From
`TestRequestsPerSecond`, 25 requests finished just now give:

```go
a.rate(now.Add(2 * time.Second))                     // 2.5
a.rate(now.Add((rateWindow + 2) * time.Second))      // 0, outside the window
```

## /status and metrics

[`status.go`](status.go) builds the response from the cache and the in-memory counters.
`idleShutdownInSeconds` is set only when the app wants at least one replica and has no requests in
flight. Pod usage comes from `metrics.k8s.io`:

- it is fetched at most once per `GATEWAY_METRICS_TTL` for each namespace;
- failures are cached too, so a missing metrics-server is not queried on every call;
- a failure is logged once for each distinct error;
- each pod's usage adds up its containers, with CPU in millicores (`180m`) and memory rounded up to Mi
  (`210Mi`).

## Admin server and dashboard

[`admin.go`](admin.go) serves the dashboard folder at `/ui/`. It rewrites `index.html` to put
`<meta name="status-url" content="/status">` right after `<head>`, which points the page at the
gateway's own `/status`. Every UI file is sent with `Cache-Control: no-cache`, so a redeploy is never
hidden by browser caching.

## Process

[`main.go`](main.go) runs two `http.Server`s. The app server allows 10 s to read request headers and
keeps idle connections for 2 min. On SIGTERM both servers get 25 s to drain, which fits inside the
manifest's 30 s `terminationGracePeriodSeconds`. If the cache has not synced within 1 min of startup,
the process exits with a hint to check the RBAC.

## Tests

```sh
go vet ./... && go test -race ./...
```

[`gateway_test.go`](gateway_test.go) uses a fake clientset whose scale reactor marks the requested
replicas ready (`autoBoot`), plus a local `httptest` backend in place of the Services. Tests that
need pods behind a Service create a Service and EndpointSlices pointing at their own local servers.
