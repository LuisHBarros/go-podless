// Data sources for the page. All of them deliver the same format (see status.example.json)
// via onData(status).

import { parseCpu, parseMem } from './units.js';

const usageOf = (u) => (u && (u.cpu != null || u.memory != null) ? { cpu: parseCpu(u.cpu), memory: parseMem(u.memory) } : null);

/** Derives the state when the gateway does not send "state". */
export function normalize(raw) {
  const g0 = raw?.gateway || {};
  const nsList = Array.isArray(g0.namespaces) && g0.namespaces.length ? g0.namespaces.map(String) : [String(g0.namespace ?? 'default')];
  const apps = (Array.isArray(raw?.apps) ? raw.apps : []).map((a) => {
    const ready = Number(a.readyReplicas) || 0, desired = Number(a.desiredReplicas ?? (ready > 0 ? 1 : 0)) || 0;
    const state = ['running', 'waking', 'stopping', 'stopped'].includes(a.state) ? a.state
      : desired === 0 ? (ready > 0 ? 'stopping' : 'stopped') : ready >= 1 ? 'running' : 'waking';
    return {
      name: String(a.name ?? '?'), namespace: String(a.namespace ?? nsList[0]), host: String(a.host ?? ''), description: String(a.description ?? '').trim(), port: Number(a.port) || 0, state,
      readyReplicas: ready, desiredReplicas: desired,
      activeRequests: Number(a.activeRequests) || 0,
      requestsPerSecond: a.requestsPerSecond == null ? null : Number(a.requestsPerSecond) || 0,
      lastRequestAt: a.lastRequestAt ?? null,
      idleShutdownInSeconds: a.idleShutdownInSeconds == null ? null : Number(a.idleShutdownInSeconds),
      manualReplicas: a.manualReplicas == null ? null : Number(a.manualReplicas) || 0,
      limits: { cpu: String(a.resources?.limits?.cpu ?? '—'), memory: String(a.resources?.limits?.memory ?? '—') },
      limitsQ: { cpu: parseCpu(a.resources?.limits?.cpu), memory: parseMem(a.resources?.limits?.memory) },
      pods: (Array.isArray(a.pods) ? a.pods : []).map((p) => ({ name: String(p.name ?? ''), ready: p.ready !== false, usage: usageOf(p.usage) })),
      usage: usageOf(a.usage),
    };
  }).map((a) => {
    // no app total: sum the pods; no pods: nothing to show
    if (!a.usage && a.pods.some((p) => p.usage)) a.usage = a.pods.reduce((s, p) => ({ cpu: s.cpu + (p.usage?.cpu || 0), memory: s.memory + (p.usage?.memory || 0) }), { cpu: 0, memory: 0 });
    return a;
  });
  // group by namespace, in gateway.namespaces order (stable sort keeps the order within each one)
  const rank = (ns) => { const i = nsList.indexOf(ns); return i < 0 ? nsList.length : i; };
  apps.sort((p, q) => rank(p.namespace) - rank(q.namespace));
  const g = raw?.gateway || {};
  return {
    generatedAt: raw?.generatedAt ?? null,
    gateway: {
      namespaces: [...new Set([...nsList, ...apps.map((a) => a.namespace)])], nodePort: Number(g.nodePort) || 30080,
      idleTimeoutSeconds: Number(g.idleTimeoutSeconds) || 600,
      controls: g.controls === true, maxReplicas: Number(g.maxReplicas) || 10,
    },
    apps,
  };
}

/** Fetches the real /status every intervalMs. */
export function httpSource(url, { intervalMs = 2000 } = {}) {
  let timer = null, onData = () => {}, onError = () => {};
  const tick = async () => {
    try {
      const r = await fetch(url, { cache: 'no-store' });
      if (!r.ok) throw new Error(`HTTP ${r.status}`);
      onData(normalize(await r.json()));
    } catch (e) { onError(e); }
  };
  return {
    kind: 'live', url,
    start(cb, errCb) { onData = cb; if (errCb) onError = errCb; tick(); timer = setInterval(tick, intervalMs); },
    pause() { clearInterval(timer); timer = null; },
    resume() { if (!timer) { tick(); timer = setInterval(tick, intervalMs); } },
    replay() { tick(); },
    stop() { this.pause(); },
  };
}

/** A fixed JSON (pasted by the user, or a file). */
export function staticSource(raw) {
  let onData = () => {};
  return {
    kind: 'static',
    start(cb) { onData = cb; onData(normalize(raw)); },
    pause() {}, resume() {}, replay() { onData(normalize(raw)); }, stop() {},
  };
}

/** Random variation of ±k (a fraction) around v, for the demo. */
const wobble = (v, k) => v * (1 + (Math.random() * 2 - 1) * k);
const sumUsage = (pods) => pods.reduce((s, p) => ({ cpu: s.cpu + (p.usage?.cpu || 0), memory: s.memory + (p.usage?.memory || 0) }), { cpu: 0, memory: 0 });

/**
 * Moves one app of a demo frame forward to `now`. `shiftAtLoad` is how far the file's clock was
 * behind the real one when it loaded; apps with traffic keep their last request this recent.
 */
function demoApp(a, { now, elapsed, idle, shiftAtLoad, shiftNow }) {
  const busy = a.activeRequests > 0 || a.requestsPerSecond > 0;
  if (a.idleShutdownInSeconds != null) {
    // the countdown runs to 0 and starts again, as if a request had just arrived
    const start = a.idleShutdownInSeconds, left = start - (elapsed % (start + 1));
    a.idleShutdownInSeconds = left;
    a.lastRequestAt = new Date(now - (idle - left) * 1000).toISOString();
  } else if (a.lastRequestAt) {
    a.lastRequestAt = new Date(Date.parse(a.lastRequestAt) + (busy ? shiftNow : shiftAtLoad)).toISOString();
  }
  if (busy && a.state === 'running') {
    a.requestsPerSecond = Math.round(wobble(a.requestsPerSecond || 0, 0.15) * 10) / 10;
    a.activeRequests = Math.max(0, Math.round(wobble(a.activeRequests, 0.5)));
  }
  for (const p of a.pods) {
    if (p.usage) p.usage = { cpu: wobble(p.usage.cpu || 0, 0.1), memory: wobble(p.usage.memory || 0, 0.03) };
  }
  if (a.pods.some((p) => p.usage)) a.usage = sumUsage(a.pods);
}

/** One demo frame: the loaded file, normalized and moved forward to `now`. */
function demoFrame(base, loadedAt, now) {
  const st = normalize(base);
  const shiftAtLoad = base.generatedAt ? loadedAt - Date.parse(base.generatedAt) : 0;
  const ctx = {
    now, elapsed: Math.floor((now - loadedAt) / 1000), idle: st.gateway.idleTimeoutSeconds,
    shiftAtLoad, shiftNow: shiftAtLoad + (now - loadedAt),
  };
  st.generatedAt = new Date(now).toISOString();
  for (const a of st.apps) demoApp(a, ctx);
  return st;
}

/**
 * Demo mode, for a copy of the page with no gateway behind it (GitHub Pages).
 * Reads a /status file on the same origin once and replays it every intervalMs as if it were live:
 * timestamps follow the clock, request rates and pod usage move a little, and idle-shutdown
 * countdowns run and restart.
 */
export function demoSource(file, { intervalMs = 2000 } = {}) {
  let timer = null, base = null, loadedAt = 0, onData = () => {}, onError = () => {};
  const tick = async () => {
    try {
      if (!base) {
        const r = await fetch(new URL(file, location.href), { cache: 'no-store' });
        if (!r.ok) throw new Error(`HTTP ${r.status}`);
        base = await r.json();
        loadedAt = Date.now();
      }
      onData(demoFrame(base, loadedAt, Date.now()));
    } catch (e) { onError(e); }
  };
  const run = () => { void tick(); timer = setInterval(tick, intervalMs); };
  return {
    kind: 'demo',
    start(cb, errCb) {
      onData = cb;
      if (errCb) onError = errCb;
      run();
    },
    pause() { clearInterval(timer); timer = null; },
    resume() { if (!timer) run(); },
    replay() { void tick(); },
    stop() { this.pause(); },
  };
}

/**
 * Picks the status URL: ?status=... in the URL, or <meta name="status-url" content="...">.
 * With neither, uses /status on the same origin.
 * ?demo in the URL, or <meta name="status-mode" content="demo">, replays a file instead of polling a
 * gateway (demoSource()): <meta name="status-url"> if the page has one, else status.example.json.
 */
export function pickSource() {
  let url = null, demo = false;
  try { const q = new URLSearchParams(location.search); url = q.get('status'); demo = q.has('demo'); } catch { /* no URL */ }
  const meta = document.querySelector('meta[name="status-url"]')?.content || '';
  demo = demo || document.querySelector('meta[name="status-mode"]')?.content === 'demo';
  // the demo reads only files the page names itself, never a URL from the address bar
  if (demo) return demoSource(meta || 'status.example.json');
  return httpSource(url || meta || '/status');
}
