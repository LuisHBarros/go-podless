# Gateway status dashboard

A static page (HTML, CSS and JavaScript ES modules, with no build step) that draws the gateway's apps
as an isometric scene. The scene shows the Internet, Caddy and the gateway, one plate per namespace,
and each app's Service and Deployment with one shipping container per pod. Under the scene are metric
cards and an apps table. The page reads the gateway's `/status` every 2 seconds.

## Pointing it at a gateway

The gateway serves this folder at `/ui/` on its admin port and points the page at its own `/status`.
Nothing else is needed. To serve the page somewhere else, the status URL is chosen in this order
(`pickSource()` in [`js/source.js`](js/source.js)):

1. the `?status=<url>` query parameter, e.g. `index.html?status=http://localhost:30081/status`;
2. `<meta name="status-url" content="<url>">` in the page;
3. `/status` on the same origin.

If the URL is on another origin, set `GATEWAY_CORS_ORIGIN` on the gateway.

## Manual scaling

When the gateway has a control token (see the main README), the page offers a **Manage** button. It
asks for the token, checks it with `GET /control/session`, and keeps it in `sessionStorage` for that tab
only. The apps table then gets a **Controls** column: **−** and **+** set the replica count and hold
it there, **Stop** holds the app at 0, and **Auto** hands it back to the gateway. **Lock controls**
forgets the token. Without the token, the page stays read-only and looks as before.

The same column has a **Load test** button per app. It opens a small form for the number of requests
(1 or more, no upper limit; the gateway stops a run after 15 minutes), how many in flight (1 to 200) and the path, then starts the run with
`POST /control/apps/{namespace}/{name}/loadtest`. While it goes, a panel under the table polls
`GET /control/loadtest` once a second for the progress and offers **Stop**; at the end it shows the
status codes, errors, the first request (the cold start), p50/p95/p99/max and throughput. The gateway
checks every value again and runs one test at a time, so the buttons are disabled while one runs.

The controls call `/control/` on the page's own origin, or the same-origin URL in
`<meta name="control-url" content="...">`. The address bar can't change it: `?status=` may point at
another gateway's `/status`, but the token never leaves the page's origin, and the controls are only
shown when `/status` is on that origin too. The demo and a pasted JSON never show them.

## Demo mode

Open the page with `?demo` (or add `<meta name="status-mode" content="demo">`) to run it with no
gateway behind it. It reads [`status.example.json`](status.example.json), or the file named in
`<meta name="status-url">`, once and replays it every 2 seconds as if it were live: timestamps follow
the clock, request rates and pod usage move a little, and idle-shutdown countdowns run and restart.
The badge reads "Demo · mock data" ("Demo · dados fictícios" in Portuguese). The demo ignores `?status=`, so a link can't point it elsewhere.

The [Pages workflow](../.github/workflows/pages.yml) publishes this folder in demo mode to
<https://luishbarros.github.io/go-podless/> on every push to `main`. To try it locally:

```sh
cd gateway-status && python3 -m http.server 8000   # then open http://localhost:8000/?demo
```

## Pasting your own JSON

Without a gateway, open **"Try it with your own JSON"** at the bottom of the page and paste a
`/status` response. Live polling stops until you click **Back to live**.

## Languages

The page speaks English and Portuguese (Brazil). The **EN | PT** switch in the header changes it on the
spot and saves the choice in `localStorage` under `go-podless:lang`, the same key the
[manual](../manual/) uses, so on GitHub Pages the choice carries over between the demo and the manual.
With nothing saved, a browser set to Portuguese opens in Portuguese and every other browser in English.
The **Manual** button follows the language.

All text lives in [`js/i18n.js`](js/i18n.js). Static text in `index.html` points at it with
`data-i18n` (plain text), `data-i18n-html` (text with markup) or `data-i18n-aria` (an `aria-label`);
`app.js` and `k8s.js` call `t('key', { vars })`. To add a language, add it to `LANGS` and copy the
`en` table.

## Status fields

The contract is [`status.example.json`](status.example.json). It covers the four states and is
produced by [`gateway/status.go`](../gateway/status.go). `normalize()` in `js/source.js` accepts any
field as missing and fills in a default.

| Field | Meaning |
|---|---|
| `gateway.namespaces` | Watched namespaces. The scene draws one plate for each, in this order. |
| `gateway.nodePort`, `idleTimeoutSeconds`, `discoveryIntervalSeconds` | Gateway settings. |
| `apps[].name`, `namespace`, `host`, `port`, `description` | From the Deployment and its annotations. |
| `apps[].state` | `running`, `waking`, `stopping` or `stopped`. If it is missing, the page works it out: ready ≥ 1 → `running`; desired ≥ 1 and ready 0 → `waking`; desired 0 with a pod still ready → `stopping`; otherwise `stopped`. |
| `apps[].readyReplicas`, `desiredReplicas` | The Deployment's `status.readyReplicas` and `spec.replicas`. |
| `apps[].activeRequests` | Requests in flight in the gateway. |
| `apps[].requestsPerSecond` | Average over the last 10 completed seconds, rounded to 1 decimal place. |
| `apps[].lastRequestAt` | Start of the most recent request, or `null` if there has been none since the gateway started. |
| `gateway.controls`, `maxReplicas` | Whether the gateway has manual scaling on, and the most replicas a hold can ask for. |
| `apps[].idleShutdownInSeconds` | Seconds until the idle shutdown. `null` while there are requests in flight, the app is scaled to 0, or it is held by hand. |
| `apps[].manualReplicas` | The replica count the app is held at by hand, or `null` when the gateway scales it on its own. |
| `apps[].resources.limits` | Pod limit (sum of its containers), e.g. `{"cpu": "500m", "memory": "256Mi"}`. |
| `apps[].pods[]` | `name`, `ready` and `usage` of each pod. `usage` is `null` until metrics-server reports the pod. |
| `apps[].usage` | Total of the pods' usage, or `null`. If it is missing, the page adds up `pods[].usage`. |

## Reading the scene

- **Colors:** blue means running, orange means waking or a replica starting, gray means stopping, and
  a dashed outline means stopped.
- **Arrows:** moving dots mean traffic in the last 10 s. A still orange dashed arrow means requests
  are held while the app wakes.
- **Container fill:** each container fills up to the higher of the pod's CPU/limit and memory/limit.
- **Table usage bar:** the table compares each app's total usage with `limit × ready replicas`. The
  bar turns red above 85%, and a note appears when a single pod is above 85% of its limit.
- **Service ring:** each segment of the ring on top of the Service disc is one endpoint.
- **Gateway lights:** the gateway's front panel has one light per app.
- **Many pods:** containers stack 4 at a time, up to 12. Beyond that, a "+N pods not stacked" label
  appears.

Hovering a piece shows a tooltip built from the latest status, and highlights that app's path through
the scene.

## Adding a scene component

Components live in [`js/k8s.js`](js/k8s.js) and use the primitives in [`js/iso.js`](js/iso.js)
(`box`, `plate`, `container`, `pill`, `arrow`…). A component returns a piece:

```js
{ layer: 'block', depth, svg, labels, c: [x, y, z], r }
```

`drawScene()` in [`js/app.js`](js/app.js) paints things in this order:

1. plates;
2. blocks sorted by `depth`;
3. arrows, which run between pieces' `c` centers and are trimmed by `r` pixels;
4. labels.

Namespace, for example, is a plate with a pill label:

```js
export function Namespace({ x, y, w, d, name, count = 0 }) {
  return piece({
    layer: 'plate', depth: -1000,
    svg: `<g data-tip="ns:${esc(name)}">${plate({ x, y, w, d, tone: 'ns' })}</g>`,
    labels: [pill(`namespace ${name}`, screenPoint, { tone: 'ns', align: 'start' })], // simplified
  });
}
```

A new `tone` needs a `.t-<tone>` rule in [`css/app.css`](css/app.css) for the three faces (`.ft` top,
`.fr` right, `.fl` left). Set `data-app="<name>"` to make the piece take part in hover highlighting.
Set `data-tip="<kind>:<key>"` and add a matching case in `tipFor()` to give it a tooltip.
