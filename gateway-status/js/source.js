// Fontes de dados para a tela. Todas entregam o mesmo formato (ver status.example.json)
// via onData(status).

import { parseCpu, parseMem } from './units.js';

const usageOf = (u) => (u && (u.cpu != null || u.memory != null) ? { cpu: parseCpu(u.cpu), memory: parseMem(u.memory) } : null);

/** Deriva o estado quando o gateway não manda "state". */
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
    // sem total do app, soma os pods; sem pods, nada a mostrar
    if (!a.usage && a.pods.some((p) => p.usage)) a.usage = a.pods.reduce((s, p) => ({ cpu: s.cpu + (p.usage?.cpu || 0), memory: s.memory + (p.usage?.memory || 0) }), { cpu: 0, memory: 0 });
    return a;
  });
  // agrupa por namespace, na ordem de gateway.namespaces (sort estável mantém a ordem dentro de cada um)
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

/** Busca o /status real a cada intervalMs. */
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
    kind: 'live', label: `Ao vivo · ${url}`,
    start(cb, errCb) { onData = cb; if (errCb) onError = errCb; tick(); timer = setInterval(tick, intervalMs); },
    pause() { clearInterval(timer); timer = null; },
    resume() { if (!timer) { tick(); timer = setInterval(tick, intervalMs); } },
    replay() { tick(); },
    stop() { this.pause(); },
  };
}

/** Um JSON fixo (colado pela pessoa, ou um arquivo). */
export function staticSource(raw) {
  let onData = () => {};
  return {
    kind: 'static', label: 'JSON colado',
    start(cb) { onData = cb; onData(normalize(raw)); },
    pause() {}, resume() {}, replay() { onData(normalize(raw)); }, stop() {},
  };
}

/**
 * Escolhe a URL do status: ?status=... na URL, ou <meta name="status-url" content="...">.
 * Sem nenhum dos dois, usa /status na mesma origem.
 */
export function pickSource() {
  let url = null;
  try { url = new URLSearchParams(location.search).get('status'); } catch { /* sem URL */ }
  url = url || document.querySelector('meta[name="status-url"]')?.content || '';
  return httpSource(url || '/status');
}
