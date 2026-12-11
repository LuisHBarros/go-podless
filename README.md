# go-podless

**Scale-to-zero for plain Kubernetes Deployments.** A small Go gateway keeps your apps at 0 replicas
while nobody uses them. On the first request it scales the app up and holds the request until the pod
answers. After a period with no traffic it scales the app back down. A built-in dashboard shows every
app, pod and request live.

No CRDs and no service mesh. You need one binary, one Role, and a label on each Deployment.

[![Go](https://img.shields.io/badge/Go-1.26-00ADD8?logo=go)](gateway/go.mod)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

```
           HTTPS                    :30080                          scale 0 → N
Internet ─────────▶ Caddy ─────────────────▶ gateway ──────────────▶ Deployment / Service
                                              │  holds the request until the pod is ready
                    dashboard ──── :30081 ────┘  /ui/ · /status · /healthz · /readyz
```

## How it works

1. The gateway watches Deployments labeled `gateway=enabled` in the configured namespaces. It builds
   a routing table from their `gateway/host` and `gateway/port` annotations.
2. A request arrives on `:8080`. The app is chosen by the `Host` header, ignoring case and any port.
   An unknown host gets `404`.
3. If the app has a ready replica, the request goes straight to a ready pod. The gateway reads the
   pods behind the Service's `gateway/port` from its EndpointSlices and takes them in turn, so every
   replica gets its share. With no endpoint information it uses
   `<name>.<namespace>.svc.cluster.local:<port>` instead. No Kubernetes API call is made on this path.
4. If the app is at 0 replicas, the gateway scales it to `gateway/replicas` (default 1). It waits until
   a replica is ready and the Service port accepts a TCP connection, then forwards the request. If
   that takes longer than `GATEWAY_WAKE_TIMEOUT`, the client gets `503` with `Retry-After: 5`.
   Concurrent requests to a sleeping app share a single scale call.
5. An app with no requests in flight and no traffic for `GATEWAY_IDLE_TIMEOUT` (default 10 min) is
   scaled back to 0.

The app receives the original `Host` header. Request and response bodies are streamed, not buffered.
If the app fails during proxying, the client gets `502`.

The gateway only scales apps that are **at 0**. If you `kubectl scale` a running app by hand, the
gateway leaves it alone until it goes idle.

The internals are described in [gateway/README.md](gateway/README.md), and the dashboard in
[gateway-status/README.md](gateway-status/README.md).
A [live demo of the dashboard](https://luishbarros.github.io/go-podless/) runs on mock data, with no
cluster behind it.
The [manual](https://luishbarros.github.io/go-podless/manual/) covers setup, configuration and
troubleshooting chapter by chapter.
Both the demo and the manual come in English and Portuguese
([manual em português](https://luishbarros.github.io/go-podless/manual/pt-br/)); the EN | PT switch
remembers the choice.

## Quick start

You need a Kubernetes cluster (kind, minikube or local k3s for the deploy script), `kubectl` and
Docker. CPU and memory usage need [metrics-server](https://github.com/kubernetes-sigs/metrics-server).
Without it, everything else still works.

### 1. Deploy the gateway

```sh
gateway/deploy/deploy.sh          # optional image tag: gateway/deploy/deploy.sh v2
```

The script does the following:

- builds `dev.local/gateway:<tag>`, which bundles the dashboard;
- loads the image into the cluster of the current `kubectl` context (kind, minikube or local k3s),
  because the image is in no registry;
- applies [`rbac.yaml`](gateway/deploy/rbac.yaml) and [`gateway.yaml`](gateway/deploy/gateway.yaml);
- restarts the Deployment and prints its logs.

The NodePort Service exposes **30080** for app traffic and **30081** for the admin port.

### 2. Register an app

Label and annotate the Deployment, and give it a Service with the **same name**. Excerpt from
[`gateway/deploy/example-app.yaml`](gateway/deploy/example-app.yaml):

```yaml
apiVersion: apps/v1
kind: Deployment
metadata:
  name: books
  namespace: books                         # its own namespace, with its own limits (below)
  labels:
    gateway: enabled                       # opt in
  annotations:
    gateway/host: books.site.com
    gateway/port: "8000"
    gateway/replicas: "4"
    kubernetes.io/description: "Book catalog (FastAPI)"
spec:
  replicas: 0                              # start asleep
  # selector, template with a readinessProbe and resources.limits…
---
apiVersion: v1
kind: Service
metadata:
  name: books                              # same name as the Deployment
  namespace: books
spec:
  selector:
    app: books
  ports:
    - port: 8000
      targetPort: 8000
```

| Annotation | Required | Meaning |
|---|---|---|
| `gateway/host` | yes | Hostname routed to this app. Lower-cased, and must be unique across the cluster. |
| `gateway/port` | yes | Port of the Service with the Deployment's name (1–65535). |
| `gateway/replicas` | no | Replicas started on wake-up. Values above 10 become 10. A missing value, a value below 1 or a non-number means 1. |
| `kubernetes.io/description` | no | Free text shown on the dashboard. |

A Deployment with a missing annotation, an invalid port or a host already taken is skipped. The log
gets one warning until the Deployment changes. The gateway decides that a pod is up from the
Deployment's `readyReplicas`, so a readinessProbe controls when the first request is forwarded.
Setting `resources.limits` lets the dashboard show usage against the limit.

The example runs in a `books` namespace of its own, which `rbac.yaml` creates together with the
gateway's Role there, and `gateway.yaml` lists in `GATEWAY_NAMESPACES`. `example-app.yaml` caps it at
two levels:

- **Per pod** (`LimitRange books-limits`): at most 500m CPU and 256 MiB; a container that sets
  nothing gets those limits and a 100m / 64 MiB request.
- **Per namespace** (`ResourceQuota books-quota`): 5 pods, 2.5 CPU and 1280 MiB of limits, 500m CPU
  and 320 MiB of requests. That fits the 4 pods it wakes with, plus one for a rolling update.
  Holding more replicas from the dashboard leaves the extra pods unscheduled.

To publish an app in another namespace, add it to `GATEWAY_NAMESPACES` and repeat the Role and
RoleBinding from `rbac.yaml` there.

### 3. Try it

These ran against a kind cluster with the gateway deployed and `books` asleep:

```console
$ curl -s -o /dev/null -w '%{http_code}\n' -H 'Host: nothing.example' localhost:30080/
404
$ curl -s localhost:30081/readyz
ok
$ curl -s localhost:30081/status
{
  "generatedAt": "2026-12-09T00:23:27Z",
  "gateway": { "namespaces": ["default", "books"], "nodePort": 30080, "idleTimeoutSeconds": 600, "discoveryIntervalSeconds": 15 },
  "apps": [
    { "name": "books", "namespace": "books", "host": "books.site.com", "port": 8000,
      "state": "stopped", "readyReplicas": 0, "desiredReplicas": 0, … }
  ]
}
```

(The `/status` output is shortened. The full format is in
[`status.example.json`](gateway-status/status.example.json).)

Waking an app was not run here, because it scales a real Deployment. To try it, run
`curl -H 'Host: books.site.com' localhost:30080/`. The first request waits for the pod.
[`gateway/deploy/test-scale.sh`](gateway/deploy/test-scale.sh) runs the whole cycle end to end:

1. puts the app to sleep;
2. wakes it with N replicas;
3. sends parallel load;
4. counts the requests each pod served.

For heavier load, [`loadtest/`](loadtest/README.md) sends 100,000 requests (configurable) and
reports status codes, latency percentiles, throughput and the cold-start time of the first request.

Open the dashboard at `http://localhost:30081/`.

### 4. Put a TLS proxy in front

The repository is set up for [Caddy](https://caddyserver.com/) running in Docker on the same host:

```caddyfile
books.site.com {
    reverse_proxy host.docker.internal:30080
}

status.site.com {
    basic_auth {
        admin <hash from: caddy hash-password>
    }
    reverse_proxy host.docker.internal:30081
}
```

In the Caddy compose service, add `extra_hosts: ["host.docker.internal:host-gateway"]`.

> **Security:** the admin port has no authentication. Block outside access to ports 30080 and 30081 in
> the host firewall so that only the proxy can reach them.

### 5. Deploy every change to main (optional)

On a single K3s host, [`gateway/deploy/updater/`](gateway/deploy/updater/README.md) redeploys the
gateway by itself. A systemd timer checks `main` every 2 minutes. When a new commit has passed CI, it
builds and rolls out that commit, and rolls back if a health check fails. GitHub holds no secret and
nothing new is opened to the internet.

> **Security:** whoever can push to `main` then runs code as root on the server. Protect `main` in
> the repository settings: require a pull request and passing CI checks, and block force pushes.

## Configuration

These are environment variables on the gateway container
([`config.go`](gateway/config.go)). All are optional.

| Variable | Default | Meaning |
|---|---|---|
| `GATEWAY_NAMESPACES` | `default` | Comma-separated namespaces to watch. Each needs the Role and RoleBinding from `rbac.yaml` (copy them and change only `metadata.namespace`). |
| `GATEWAY_IDLE_TIMEOUT` | `10m` | Time without requests before an app is scaled to 0. |
| `GATEWAY_WAKE_TIMEOUT` | `1m` | How long a request waits for its app before a `503`. |
| `GATEWAY_REAP_INTERVAL` | `30s` | How often idle apps are checked. |
| `GATEWAY_DISCOVERY_INTERVAL` | `15s` | Informer resync. Changes arrive immediately through the watch anyway. |
| `GATEWAY_METRICS_TTL` | `10s` | Cache time for metrics-server data, per namespace. |
| `GATEWAY_ADDR` | `:8080` | App traffic listener. |
| `GATEWAY_ADMIN_ADDR` | `:8081` | Admin listener. |
| `GATEWAY_NODE_PORT` | `30080` | Only reported in `/status`. |
| `GATEWAY_UI_DIR` | `/ui` | Dashboard folder. Set it to empty to turn off `/ui/` and the `/` redirect. |
| `GATEWAY_CORS_ORIGIN` | *(unset)* | `Access-Control-Allow-Origin` for `/status`. Never sent on `/control/`. |
| `GATEWAY_CONTROL_TOKEN_FILE` | `/etc/gateway-control/token` in the manifest | File with the token for [manual scaling](#manual-scaling). A missing file turns the controls off. |
| `GATEWAY_CONTROL_TOKEN` | *(unset)* | The same token as a plain variable, for local runs. Setting both turns the controls off. |
| `KUBECONFIG` | *(unset)* | Use this kubeconfig instead of the in-cluster ServiceAccount. |

Durations use Go syntax (`30s`, `10m`) and must be positive. An invalid value stops the gateway at
startup.

## Admin endpoints (`:8081`)

| Endpoint | Response |
|---|---|
| `/` | `302` to `/ui/` (only while the dashboard is turned on). |
| `/ui/` | The dashboard, already pointed at `/status`. |
| `/status` | App state as JSON. `GET` and `HEAD` only (other methods get `405`). Fields are described in [gateway-status/README.md](gateway-status/README.md#status-fields). |
| `/healthz` | `200 ok` while the process runs (liveness probe). |
| `/readyz` | `200 ok` once the Kubernetes cache has synced, `503` before that (readiness probe). |
| `GET /control/session` | `204` when the bearer token is right. Only with a control token. |
| `PUT /control/apps/{namespace}/{name}/replicas` | Body `{"replicas": N}`, `0` to `10`: scales the app to N and holds it there. Only with a control token. |
| `DELETE /control/apps/{namespace}/{name}/replicas` | Releases the hold. Only with a control token. |
| `POST /control/apps/{namespace}/{name}/loadtest` | Body `{"requests": N}`, `1` or more, no upper limit (default `1000`), with optional `concurrency` (`1` to `200`, default `50`), `rampSeconds` (`0` to `60`) and `path` (default `/`): starts a [load test](#load-test-from-the-dashboard), `202`. `409` while one runs. Only with a control token. |
| `GET /control/loadtest` | The load test in progress, or the last one, with its result. Only with a control token. |
| `DELETE /control/loadtest` | Stops the load test in progress; what was sent is kept. Only with a control token. |

## Manual scaling

The dashboard can scale each app up or down by hand. It is off until the gateway has a control token,
and the page stays read-only for anyone without it.

**A manual change is a hold.** The app stays at the count you set until you press **Auto** (or send
`DELETE`):

- held at 1 or more, the idle timeout does not apply, so the app keeps running with no traffic;
- held at 0 (**Stop**), requests get `503` instead of waking it, so it stays down;
- after **Auto**, the gateway takes over again: the count stays as it is, a running app gets a full
  idle timeout from that moment, and a stopped one wakes on its next request.

Holds live in the gateway's memory. A restart, which every deploy causes, releases them all.

**Turning it on.** Create the Secret the manifest already mounts (it is optional, so the gateway runs
fine without it), then restart the gateway:

```sh
kubectl -n default create secret generic gateway-control --from-literal=token="$(openssl rand -hex 32)"
kubectl -n default rollout restart deploy/gateway
kubectl -n default get secret gateway-control -o jsonpath='{.data.token}' | base64 -d   # the token to paste in Manage
```

A token shorter than 32 characters, or one with spaces inside, keeps the controls off and logs a
warning. To change the token, replace the Secret and restart the gateway.

**How it is protected.**

- Every `/control/` request needs the token, as `Authorization: Bearer <token>` or
  `X-Control-Token: <token>` (the dashboard sends the second, so a proxy's `basic_auth` can keep the
  `Authorization` header). It is compared in constant time. Wrong tokens get `401` and are logged at
  most once a minute.
- Browsers never add those headers on their own, so another site can't make a visitor's browser send a
  scale request (CSRF). On top of that, requests a browser marks as cross-site (`Sec-Fetch-Site`) get
  `403`, `PUT` must be `application/json`, and no CORS preflight is ever approved.
- Only apps the gateway publishes can be scaled, from 0 to 10 replicas. Kubernetes RBAC still has the
  last word: a Deployment the gateway's Role doesn't cover gets `403`.
- `/status` and the dashboard stay open. A proxy in front only needs to forward `/control/` too,
  with its headers.

```sh
curl -X PUT -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"replicas": 2}' localhost:30081/control/apps/books/books/replicas
curl -X DELETE -H "Authorization: Bearer $TOKEN" localhost:30081/control/apps/books/books/replicas
```

## Load test from the dashboard

Once the controls are unlocked, each app has a **Load test** button. Type how many requests to send
(and, if you like, how many in flight and the path), press **Start**, and a panel under the table
shows the progress, then the result: status codes, transport errors, the first request alone (the
cold start, if the app was asleep), latency p50/p95/p99/max and throughput. **Stop** ends a run early
and keeps what was measured. A reloaded page finds the run again.

The gateway does the sending, with the same runner as [`loadtest/`](loadtest/README.md). It sends the
requests to its own app port on `127.0.0.1` with the app's `Host` header, so they take the path real
traffic takes through the gateway, wake-up included, and can only reach apps the gateway publishes.
They don't pass through Caddy or TLS, so the times leave those out; use `loadtest/` from your own
machine to measure the whole path.

Limits, checked by the gateway whatever the page sends:

- at least `1` request, with no upper limit, `1` to `200` in flight, ramp-up up to 60 s, and a path
  that starts with a single `/`. Latencies past the first 1,048,576 are kept as an evenly spaced
  sample, so a huge run does not grow the gateway's memory; the counts and the max stay exact;
- one run at a time across all apps (`409` otherwise), and a run still going after 15 minutes is
  stopped, which is what bounds a very large count;
- the same token and CSRF rules as manual scaling. The result lives in memory until the next run or
  restart.

The requests use the gateway's own CPU and the app's pods like real traffic, and they wake a sleeping
app, which then stays up for the idle timeout. The page asks again before a run above 10,000.

```sh
curl -X POST -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"requests": 5000, "concurrency": 20}' localhost:30081/control/apps/books/books/loadtest
curl -H "Authorization: Bearer $TOKEN" localhost:30081/control/loadtest
```

## Development

```sh
cd gateway
go vet ./... && go test -race ./...
```

[CI](.github/workflows/ci.yml) runs the same checks, a build of the gateway image and `shellcheck`
on the deploy scripts for every pull request and every push to `main`.

`KUBECONFIG=~/.kube/config go run .` from `gateway/` starts the gateway against a cluster from your
machine. Discovery, `/status` and the dashboard work. Proxying does not, because
`*.svc.cluster.local` only resolves inside the cluster.

Keep [`status.example.json`](gateway-status/status.example.json) in step with the Go types in
[`status.go`](gateway/status.go). `TestStatusMatchesExampleContract` fails if the example has a field
that Go does not know about. Copy the file to `gateway/testdata/` after editing it.

## Limitations

- **One replica only.** Counters and state live in memory, so the manifest runs a single replica with
  `strategy: Recreate`. When the gateway is down, every app behind it is unreachable. After a
  restart, each running app gets a full idle timeout before shutdown.
- **Every request counts as traffic**, including bots, crawlers and uptime checks, so they keep apps
  awake.
- **Broad scaling permission.** The Role can scale any Deployment in the watched namespaces. Narrow it
  with `resourceNames` on `deployments/scale` to the apps you publish.
- **Manual holds are not saved.** A gateway restart releases every hold.
- **Plain HTTP to the apps.** The gateway talks to apps over plain HTTP, and TLS ends at the edge
  proxy.

## License

[MIT](LICENSE)
