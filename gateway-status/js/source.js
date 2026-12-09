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
    kind: 'live', label: `Live · ${url}`,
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
    kind: 'static', label: 'Pasted JSON',
    start(cb) { onData = cb; onData(normalize(raw)); },
    pause() {}, resume() {}, replay() { onData(normalize(raw)); }, stop() {},
  };
}

/**
 * Picks the status URL: ?status=... in the URL, or <meta name="status-url" content="...">.
 * With neither, uses /status on the same origin.
 */
export function pickSource() {
  let url = null;
  try { url = new URLSearchParams(location.search).get('status'); } catch { /* no URL */ }
  url = url || document.querySelector('meta[name="status-url"]')?.content || '';
  return httpSource(url || '/status');
}
