# loadtest

A small Go program that sends a fixed number of HTTP requests through the gateway (100,000 by
default) and prints a summary. It has no dependencies outside the standard library.

```console
$ cd loadtest
$ go run . -host books.site.com -url http://localhost:30080/healthz -ramp 2s
loadtest: 100000 × GET http://localhost:30080/healthz (Host: books.site.com), 50 in flight, ramp 2s. Ctrl-C stops early.
  65761/100000 done, 13149 req/s

Requests   100000 sent, 100000 ok (2xx/3xx), 0 failed
  HTTP 200  100000

First      HTTP 200 in 3.01s (the cold start, if the app was at 0 replicas)
Latency    p50 3.03ms  p95 4ms  p99 5.11ms  max 13.56ms  (99999 requests after the first)
Throughput 14064 req/s over 7.11s with 50 in flight
Total      10.12s, 1.4 MiB received
```

(That output came from a local stand-in server that waits 3 s on its first request, not from a real
cluster. Your numbers depend on the app, the machine and the network.)

The runner itself is the `bench` package in [`bench/`](bench/bench.go). The gateway imports it for the
dashboard's **Load test** button, so both measure the same way.

## What it does

1. Sends **one request on its own** and times it. If the app was at 0 replicas, this is the request
   that wakes it, so its time is the cold start.
2. Sends the remaining requests with `-c` of them in flight at once. With `-ramp`, the workers start
   one after another over that time instead of all at once.
3. Prints how many requests got each HTTP status, the transport errors grouped by kind (timeout,
   connection refused…), latency p50/p95/p99/max of the requests after the first, the throughput and
   the bytes received.

Redirects are not followed: a `302` is counted as a `302`. A `2xx` or `3xx` counts as ok. A status of
400 or more, or a transport error, counts as failed. The exit code is `0` when nothing failed, `1`
for a bad flag, and `2` when a request failed or the run was stopped with Ctrl-C. Ctrl-C still
prints the summary of what was sent.

## Flags

| Flag | Default | Meaning |
|---|---|---|
| `-url` | `http://localhost:30080/` | Target URL. The default is the gateway's app NodePort. |
| `-host` | (the URL's host) | `Host` header. The gateway picks the app by it, e.g. `books.site.com`. |
| `-n` | `100000` | Total requests, the first one included. |
| `-c` | `50` | Requests in flight at the same time. |
| `-ramp` | `0` | Spread the start of the `-c` workers over this time, e.g. `30s`. |
| `-timeout` | `90s` | Timeout per request. Keep it above `GATEWAY_WAKE_TIMEOUT` (1m by default), or a slow cold start shows up as a client timeout instead of the gateway's `503`. |
| `-method` | `GET` | HTTP method. Requests have no body. |
| `-progress` | `5s` | How often to print progress to stderr. `0` turns it off. |
| `-allow-public` | `false` | Allow a target that is not local. See below. |

### Local targets only, unless you say so

Without `-allow-public` the tool only accepts `localhost`, `*.localhost`, and loopback, private or
link-local IP addresses (kind and k3d nodes sit on a private Docker network). Any other host name is
refused before a single request is sent, even one that resolves to a local address:

```console
$ go run . -url https://example.com/podless/
loadtest: example.com is not a local address; pass -allow-public to load-test it on purpose
```

## Running it locally

You need the gateway and an app in a local cluster, as in the main [Quick start](../README.md#quick-start):

```sh
gateway/deploy/deploy.sh                                # build and deploy the gateway
kubectl apply -f books.yaml                             # your app, registered as in the Quick start
kubectl scale deploy books --replicas=0                 # make sure it is asleep, for a cold start

cd loadtest
go run . -host books.site.com -url http://localhost:30080/healthz -n 10000 -c 20
```

Start with a smaller `-n` to see that everything answers `200`, then run the full 100,000. The app
scales to its `gateway/replicas` value on the first request, and the dashboard at
`http://localhost:30081/` shows the requests and the pods while the test runs.
[`gateway/deploy/test-scale.sh`](../gateway/deploy/test-scale.sh) is the shorter end-to-end check
that also counts how many requests each pod served.

Without a cluster you can still try the tool against any local server, for example
`python3 -m http.server 8000` and `go run . -url http://localhost:8000/ -n 1000`.

## Running it against the server

Through the public address, everything sits in the path: your network, TLS, **Caddy**, the gateway
and the app. Caddy terminates TLS and forwards to `:30080`, so the numbers include it. Run it from
your own machine and pass `-allow-public`:

```sh
cd loadtest
go run . -allow-public -url https://example.com/podless/ -n 1000 -c 10      # small first
go run . -allow-public -url https://example.com/podless/ -c 50 -ramp 30s     # the full 100k
```

No `-host` is needed here: the URL's host is what Caddy routes on.

To measure the gateway without Caddy and the internet in between, build the binary, copy it to the
server and run it there against the NodePort. That is a local address, so no `-allow-public`:

```sh
cd loadtest && GOOS=linux GOARCH=amd64 go build -o loadtest .
scp loadtest user@server:/tmp/
ssh user@server /tmp/loadtest -url http://127.0.0.1:30080/ -host books.site.com
```

Before you do, keep in mind:

- **The demo app will scale up.** The first request wakes it with `gateway/replicas` pods, and it
  stays up until `GATEWAY_IDLE_TIMEOUT` has passed with no traffic after the test.
- **The first request is a cold start only if the app was asleep.** Check that the dashboard shows
  it as stopped before you start, or the "First" line is just a warm request.
- **It is real load on a shared machine.** Everything else on the server (other apps, Caddy, the
  dashboard) shares its CPU and network while it runs. Start with a small `-n`, use `-ramp`, and
  stop with Ctrl-C if something looks wrong.
- **Never point it at the admin port** (`30081`). It is not meant to be reachable from outside.
