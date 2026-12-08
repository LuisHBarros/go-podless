// Fontes de dados para a tela. Todas entregam o mesmo formato (ver status.example.json)
// via onData(status). Trocar a simulação pelo gateway real é só escolher httpSource.

import { parseCpu, parseMem, fmtCpu, fmtMem } from './units.js';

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
      name: String(a.name ?? '?'), namespace: String(a.namespace ?? nsList[0]), host: String(a.host ?? ''), port: Number(a.port) || 0, state,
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
 * Simulação roteirizada de 45 s, um passo por segundo:
 *  books roda com 8 réplicas (duas camadas); as duas últimas ficam prontas em t=6
 *  t=3  chega requisição para agenda (desligado) → acordando
 *  loja roda com 14 réplicas (3 camadas cheias + "+2"), wiki com 7, notas com 0
 *  t=14 porta responde → ligado; gateway libera a requisição segurada
 *  t=28 fotos completa 10 min ocioso → desligando (réplicas pedidas 0, pod encerrando)
 *  t=36 pod some → desligado
 */
export function mockSource({ stepMs = 1000 } = {}) {
  const IDLE = 600;
  let t = 0, timer = null, onData = () => {};
  const booksLoad = [2, 3, 3, 1, 0, 0, 1, 2, 4, 2, 1, 0, 0, 0, 2, 1];
  const iso = (secAgo) => new Date(Date.now() - secAgo * 1000).toISOString().replace(/\.\d+Z$/, 'Z');

  // métricas simuladas: cada pod oscila em torno de uma base que sobe com a carga
  const wave = (i, k) => 0.5 + 0.5 * Math.sin(t / 3 + i * 1.7 + k);
  const hot = { loja: 3, books: 1 }; // um pod perto do limite de memória, para mostrar o alerta
  function metrics(name, ready, cpu, memory, active) {
    if (!ready) return { pods: [], usage: null };
    const lc = parseCpu(cpu), lm = parseMem(memory), seed = [...name].reduce((n, c) => n + c.charCodeAt(0), 0);
    const pods = Array.from({ length: ready }, (_, i) => {
      const load = Math.min(1, 0.12 + active * 0.12 + 0.25 * wave(i, seed));
      const mem = hot[name] === i ? 0.9 + 0.06 * wave(i, 2) : 0.35 + 0.3 * wave(i, seed / 7);
      return {
        name: `${name}-${(seed * 7919).toString(36).slice(-5)}-${(seed * (i + 3) * 104729).toString(36).slice(-5)}`,
        ready: true, usage: { cpu: fmtCpu(lc * load), memory: fmtMem(lm * mem) },
      };
    });
    const sum = pods.reduce((s, p) => ({ cpu: s.cpu + parseCpu(p.usage.cpu), memory: s.memory + parseMem(p.usage.memory) }), { cpu: 0, memory: 0 });
    return { pods, usage: { cpu: fmtCpu(sum.cpu), memory: fmtMem(sum.memory) } };
  }

  function frame() {
    const books = booksLoad[t % booksLoad.length];
    const agendaState = t < 3 ? 'stopped' : t < 14 ? 'waking' : 'running';
    const agendaActive = t >= 3 && t < 17 ? 1 : 0;
    const fotosLeft = Math.max(0, 28 - t);
    const fotosState = fotosLeft > 0 ? 'running' : t < 36 ? 'stopping' : 'stopped';
    const app = (namespace, name, port, cpu, memory, state, active, idleLeft, lastAgo, replicas = 1, ready = replicas) => ({
      namespace, name, host: `${name}.site.com`, port, state,
      readyReplicas: state === 'running' || state === 'stopping' ? ready : 0, desiredReplicas: state === 'stopped' || state === 'stopping' ? 0 : replicas,
      activeRequests: active,
      // vazão simulada: segue a carga, com uma oscilação para o número não ficar parado
      requestsPerSecond: state === 'running' ? Math.round((active * 9 + 2 + 3 * wave(0, port)) * 10) / 10 : 0,
      lastRequestAt: lastAgo == null ? null : iso(lastAgo),
      idleShutdownInSeconds: state === 'running' && active === 0 ? idleLeft : null,
      resources: { limits: { cpu, memory } },
      ...metrics(name, state === 'running' || state === 'stopping' ? ready : 0, cpu, memory, active),
    });
    return {
      generatedAt: iso(0),
      gateway: { namespaces: ['default', 'pessoal', 'comercio'], nodePort: 30080, idleTimeoutSeconds: IDLE, discoveryIntervalSeconds: 15 },
      apps: [
        app('default', 'books', 8080, '500m', '256Mi', 'running', books, IDLE, 0, 8, t < 6 ? 6 : 8),
        app('comercio', 'loja', 8080, '1', '1Gi', 'running', t % 7 < 3 ? 3 : 1, IDLE, 0, 14),
        app('pessoal', 'agenda', 3000, '250m', '128Mi', agendaState, agendaActive, IDLE - Math.max(0, t - 17), t >= 3 ? Math.max(0, t - 17) : 7200),
        app('comercio', 'fotos', 8000, '1', '512Mi', fotosState, 0, fotosLeft, IDLE - fotosLeft),
        app('default', 'wiki', 8080, '200m', '192Mi', 'running', 0, Math.max(0, 412 - t), 188 + t, 7),
        app('pessoal', 'notas', 5000, '100m', '64Mi', 'stopped', 0, null, 9000),
      ],
    };
  }
  const tick = () => { onData(normalize(frame())); t = Math.min(t + 1, 45); };
  return {
    kind: 'mock', label: 'Dados simulados',
    start(cb) { onData = cb; tick(); timer = setInterval(tick, stepMs); },
    pause() { clearInterval(timer); timer = null; },
    resume() { if (!timer) timer = setInterval(tick, stepMs); },
    replay() { t = 0; tick(); },
    stop() { this.pause(); },
  };
}

/**
 * Escolhe a fonte: ?status=/status na URL, ou <meta name="status-url" content="/status">.
 * Sem nenhum dos dois, usa a simulação.
 */
export function pickSource() {
  let url = null;
  try { url = new URLSearchParams(location.search).get('status'); } catch { /* sem URL */ }
  url = url || document.querySelector('meta[name="status-url"]')?.content || '';
  return url ? httpSource(url) : mockSource();
}
