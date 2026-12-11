import { P, resetBounds, getBounds, arrow, defs, plate, levelPolys, esc } from './iso.js';
import { STATE, Client, Caddy, Gateway, Namespace, Service, Deployment, podLevel, podStates } from './k8s.js';
import { showCpu, fmtMem } from './units.js';
import { pickSource, staticSource } from './source.js';
import { t, fmtNum, fmtTime, manualUrl, applyStatic, mountSwitcher } from './i18n.js';
import { controller } from './control.js';
import { loadTestUI } from './loadtest.js';

const $ = (id) => document.getElementById(id);
const mmss = (s) => `${Math.floor(s / 60)}:${String(Math.floor(s % 60)).padStart(2, '0')}`;
const fmtRps = (r) => (r == null ? '—' : fmtNum(r, { maximumFractionDigits: 1 }));
const stateText = (s) => t(`state.${s}`);

function statusText(a) {
  if (a.state === 'waking') return t('st.waking', { n: a.activeRequests });
  if (a.state === 'stopped') return a.manualReplicas === 0 ? t('st.heldstop') : t('st.stopped');
  if (a.state === 'stopping') return t('st.stopping', { n: a.readyReplicas });
  const on = a.desiredReplicas > 1 ? t('st.running.pods', { ready: a.readyReplicas, desired: a.desiredReplicas }) : stateText('running');
  if (a.activeRequests > 0) return `${on} · ${t('st.reqs', { n: a.activeRequests })}`;
  if (a.manualReplicas != null) return `${on} · ${t('st.held')}`;
  return a.idleShutdownInSeconds == null ? on : `${on} · ${t('st.stopsin', { t: mmss(a.idleShutdownInSeconds) })}`;
}
function gwCaption(st) {
  const total = st.apps.reduce((n, a) => n + a.activeRequests, 0);
  const held = st.apps.filter((a) => a.state === 'waking').reduce((n, a) => n + a.activeRequests, 0);
  if (held) return t('gw.waiting', { held, total });
  return total ? t('gw.active', { n: total }) : t('gw.none');
}

/* ---------- isometric scene ---------- */
let sig = null; // null = scene not drawn yet (zero apps also gives signature '')
let podGeom = new Map(); // "app:i" → container geometry, to update the level without redrawing

function updateLevels(st) {
  const svg = $('scene');
  for (const a of st.apps) {
    const ready = a.pods.filter((p) => p.ready);
    for (const [key, m] of podGeom) {
      if (!key.startsWith(a.name + ':')) continue;
      const g = svg.querySelector(`[data-pod="${CSS.escape(key)}"]`);
      if (!g) continue;
      const pod = ready[m.i], L = levelPolys(m.geom, podLevel(pod, a.limitsQ) ?? 1);
      g.querySelector('.el')?.setAttribute('points', L.l);
      g.querySelector('.er')?.setAttribute('points', L.r);
      const top = g.querySelector('.et'); if (top) top.style.display = L.full ? 'none' : '';
    }
  }
}
// There is traffic if a request is in flight now or there was one in the last 10 s (requestsPerSecond).
// activeRequests alone is not enough: real requests last milliseconds and polling runs every 2 s.
const busy = (a) => a.activeRequests > 0 || (a.requestsPerSecond ?? 0) > 0;
const packets = (a) => (!busy(a) ? 0 : (a.requestsPerSecond ?? 0) >= 5 ? 2 : 1);
function link(a, b, state, packets = 0, delay = 0) {
  return arrow(P(...a.c), P(...b.c), { state, trim: [a.r, b.r], packets, delay });
}
function drawScene(st) {
  const svg = $('scene');
  const s = st.apps.map((a) => `${a.namespace}/${a.name}:${a.state}:${packets(a)}:${a.readyReplicas}/${a.desiredReplicas}`).join('|');
  if (s === sig) { // only texts changed: update in place, without restarting animations
    svg.querySelector('[data-k="gw"]').textContent = gwCaption(st);
    for (const a of st.apps) { const el = svg.querySelector(`[data-k="st-${CSS.escape(a.name)}"]`); if (el) el.textContent = statusText(a); }
    updateLevels(st);
    return;
  }
  sig = s;
  resetBounds();
  // one namespace per plate, in order of appearance; apps side by side within each plate
  const g = 5.6, groups = [];
  for (const a of st.apps) { let grp = groups.find((q) => q.ns === a.namespace); if (!grp) groups.push(grp = { ns: a.namespace, apps: [] }); grp.apps.push(a); }
  let cur = 0;
  for (const grp of groups) { grp.x = cur; cur += (grp.apps.length - 1) * g + 7; }
  const span = Math.max(3, cur - 4), mid = span / 2;
  const any = st.apps.some(busy), flowAll = Math.max(0, ...st.apps.map(packets));
  const pieces = [], links = [];

  pieces.push({ layer: 'plate', depth: -2000, labels: [], svg: plate({ x: -1.8, y: -5.2, w: span + 3.6, d: 16.6, tone: 'cluster' }) });
  for (const grp of groups) pieces.push(Namespace({ x: grp.x - 1, y: -4.4, w: (grp.apps.length - 1) * g + 5, d: 8.6, name: grp.ns, count: grp.apps.length }));

  const client = Client({ x: mid - 0.8, y: 17.4 });
  const caddy = Caddy({ x: mid - 1.05, y: 13.4 });
  const gw = Gateway({ x: mid - 1.95, y: 7.6, apps: st.apps, caption: gwCaption(st), nodePort: st.gateway.nodePort });
  pieces.push(client, caddy, gw);
  links.push(`<g class="flow">${link(client, caddy, any ? 'on' : 'idle', flowAll)}${link(caddy, gw, any ? 'on' : 'idle', flowAll, 0.4)}</g>`);

  groups.flatMap((grp) => grp.apps.map((a, j) => [a, grp.x + j * g])).forEach(([a, ax]) => {
    const svc = Service({ x: ax + 0.4, y: 1.9, app: a });
    const dep = Deployment({ x: ax, y: -3.6, app: a, statusText: statusText(a) });
    pieces.push(svc, ...dep);
    const flow = busy(a), hold = a.state === 'waking', n = hold ? 0 : packets(a);
    links.push(`<g class="flow" data-app="${esc(a.name)}">${link(gw, svc, hold ? 'hold' : flow ? 'on' : 'idle', n, 0.8)}${link(svc, dep[1], hold ? 'hold' : flow ? 'on' : 'idle', n, 1.2)}</g>`);
  });

  // cluster label in the front-left corner
  const ck = P(-1.8, 11.4, 0.1);
  const plates = pieces.filter((p) => p.layer === 'plate').sort((a, b) => a.depth - b.depth);
  const blocks = pieces.filter((p) => p.layer !== 'plate').sort((a, b) => a.depth - b.depth);
  const labels = pieces.flatMap((p) => p.labels);
  labels.push(`<text class="zone" x="${(ck[0] + 14).toFixed(1)}" y="${(ck[1] - 10).toFixed(1)}">${esc(t('scene.cluster', { port: st.gateway.nodePort }))}</text>`);

  const body = plates.map((p) => p.svg).join('') + blocks.map((p) => p.svg).join('') + links.join('') + labels.join('');
  const b = getBounds(), pad = 18;
  svg.setAttribute('viewBox', `${(b.x0 - pad).toFixed(0)} ${(b.y0 - pad).toFixed(0)} ${(b.x1 - b.x0 + pad * 2).toFixed(0)} ${(b.y1 - b.y0 + pad * 2).toFixed(0)}`);
  svg.innerHTML = defs() + body;
  podGeom = new Map(pieces.flatMap((p) => (p.pods || []).map((m) => [m.key, m])));
  if (paused) svg.pauseAnimations();
  setFocus(focused);
}

/* Hovering any part of an app (Service, pods, gateway light, labels)
   highlights its path and dims the others. */
let focused = null;
function setFocus(name) {
  const svg = $('scene');
  focused = name;
  svg.classList.toggle('focus', name != null);
  for (const el of svg.querySelectorAll('[data-app]')) el.classList.toggle('hl', el.dataset.app === name);
}
$('scene').addEventListener('pointerover', (e) => {
  const name = e.target.closest?.('[data-app]')?.dataset.app ?? null;
  if (name !== focused) setFocus(name);
});
$('scene').addEventListener('pointerleave', () => setFocus(null));

/* ---------- hover tooltip ----------
   Every piece of the scene carries data-tip="kind:key". The content is built on the fly from the
   latest /status, so the numbers follow updates without redrawing the scene. */
let last = null, tipRef = null, tipAt = [0, 0];
const dur = (s) => (s >= 3600 ? t('dur.h', { n: Math.round(s / 3600) }) : s >= 60 ? t('dur.min', { n: Math.round(s / 60) }) : t('dur.s', { n: s }));
const useTxt = (u, lim, fmt) => (u == null ? t('no.metrics') : lim == null ? fmt(u) : t('tip.use', { used: fmt(u), lim: fmt(lim), pct: Math.round((u / lim) * 100) }));

function tipFor(ref, st) {
  const [kind, ...rest] = ref.split(':'), key = rest.join(':');
  const app = (n) => st.apps.find((a) => a.name === n);
  const total = st.apps.reduce((n, a) => n + a.activeRequests, 0);
  const rps = st.apps.reduce((n, a) => n + (a.requestsPerSecond || 0), 0);
  switch (kind) {
    case 'internet': return {
      kind: t('tip.clients'), title: 'Internet',
      desc: t('tip.internet.desc'),
      rows: [[t('tip.inflight'), total], [t('tip.rps'), fmtRps(rps)]] };
    case 'caddy': return {
      kind: t('tip.edge'), title: 'Caddy',
      desc: t('tip.caddy.desc'),
      rows: [[t('tip.target'), `gateway :${st.gateway.nodePort}`]] };
    case 'gateway': {
      const on = st.apps.filter((a) => a.state === 'running').length;
      return {
        kind: t('tip.gw'), title: 'gateway',
        desc: t('tip.gw.desc', { idle: dur(st.gateway.idleTimeoutSeconds) }),
        rows: [[t('tip.apps'), t('tip.apps.running', { on, total: st.apps.length })], [t('tip.requests'), gwCaption(st)], ['NodePort', st.gateway.nodePort], [t('tip.namespaces'), st.gateway.namespaces.join(', ')]] };
    }
    case 'ns': {
      const apps = st.apps.filter((a) => a.namespace === key);
      return { kind: t('tip.ns'), title: key, desc: t('tip.ns.desc'),
        rows: [[t('tip.apps'), apps.map((a) => a.name).join(', ') || t('none')]] };
    }
    case 'svc': {
      const a = app(key); if (!a) return null;
      const eps = a.state === 'stopped' ? [] : podStates(a), ready = eps.filter((s) => s === 'running').length;
      return { kind: 'Service', title: `svc/${a.name}`, tone: STATE[a.state].tone,
        desc: t('tip.svc.desc'),
        rows: [[t('tip.port'), a.port], [t('tip.endpoints'), t('tip.endpoints.n', { ready, total: eps.length })], [t('tip.host'), a.host]] };
    }
    case 'app': {
      const a = app(key); if (!a) return null;
      const rows = [[t('tip.state'), statusText(a)], [t('tip.host'), a.host], [t('tip.replicas'), `${a.readyReplicas}/${a.desiredReplicas}`], [t('tip.rps'), fmtRps(a.requestsPerSecond)]];
      if (a.usage) rows.push([t('tip.cpu'), showCpu(a.usage.cpu)], [t('tip.mem'), fmtMem(a.usage.memory)]);
      if (a.idleShutdownInSeconds != null) rows.push([t('tip.stopsin'), mmss(a.idleShutdownInSeconds)]);
      return { kind: `Deployment · ${a.namespace}`, title: a.name, tone: STATE[a.state].tone, desc: a.description || t('tip.nodesc'), muted: !a.description, rows };
    }
    case 'pod': {
      const i = rest.pop(), a = app(rest.join(':')); if (!a) return null;
      const s = podStates(a)[i] || 'stopped', pod = s === 'running' ? a.pods.filter((p) => p.ready)[i] : null;
      const rows = [[t('tip.state'), stateText(s === 'waking' ? 'starting' : s)], [t('tip.app'), a.name]];
      if (s === 'running') rows.push([t('tip.cpu'), useTxt(pod?.usage?.cpu, a.limitsQ.cpu, showCpu)], [t('tip.mem'), useTxt(pod?.usage?.memory, a.limitsQ.memory, fmtMem)]);
      return { kind: t('tip.pod', { n: Number(i) + 1 }), title: pod?.name || t('tip.pod.title', { app: a.name, n: Number(i) + 1 }), tone: STATE[s].tone,
        desc: a.description || t('tip.nodesc'), muted: !a.description, rows };
    }
  }
  return null;
}

function showTip() {
  const el = $('tip'), t = tipRef && last ? tipFor(tipRef, last) : null;
  if (!t) { el.classList.remove('show'); return; }
  el.innerHTML = `<div class="tip-k">${t.tone ? `<i class="tip-dot d-${t.tone}"></i>` : ''}${esc(t.kind)}</div>`
    + `<div class="tip-t">${esc(t.title)}</div>`
    + `<p class="tip-d${t.muted ? ' muted' : ''}">${esc(t.desc)}</p>`
    + (t.rows?.length ? `<dl>${t.rows.map(([k, v]) => `<dt>${esc(k)}</dt><dd>${esc(v)}</dd>`).join('')}</dl>` : '');
  el.classList.add('show');
  placeTip();
}
function placeTip() {
  const el = $('tip'), [x, y] = tipAt, w = el.offsetWidth, h = el.offsetHeight, gap = 16;
  const left = x + gap + w > innerWidth - 8 ? x - gap - w : x + gap;
  const top = y + gap + h > innerHeight - 8 ? y - gap - h : y + gap;
  el.style.left = `${Math.max(8, left)}px`; el.style.top = `${Math.max(8, top)}px`;
}
$('scene').addEventListener('pointermove', (e) => {
  tipAt = [e.clientX, e.clientY];
  const ref = e.target.closest?.('[data-tip]')?.dataset.tip ?? null;
  if (ref !== tipRef) { tipRef = ref; showTip(); } else if (ref) placeTip();
});
$('scene').addEventListener('pointerleave', () => { tipRef = null; showTip(); });
addEventListener('scroll', () => { if (tipRef) { tipRef = null; showTip(); } }, { passive: true });

/* ---------- cards, summary and table ---------- */
// The app's total usage against limit × ready replicas; the bar turns red above 85%.
function useCell(a, k, fmt) {
  const per = a.limitsQ[k], n = a.readyReplicas, cap = per != null && n ? per * n : null, u = a.usage?.[k];
  const limTxt = per == null ? t('use.nolimit') : n > 1 ? `${fmt(per)} × ${n}` : fmt(per);
  if (u == null || !n) return `<td class="use"><span class="muted">—</span><small>${esc(t('use.limit', { lim: limTxt }))}</small></td>`;
  const pct = cap ? (u / cap) * 100 : null;
  const hotPod = a.pods.some((p) => p.usage?.[k] != null && per && p.usage[k] / per > 0.85);
  return `<td class="use"><span class="uv"><span class="meter${pct > 85 ? ' hot' : ''}"><i style="width:${Math.max(2, Math.min(100, pct ?? 0)).toFixed(1)}%"></i></span><span class="num">${fmt(u)}</span></span>`
    + `<small>${esc(pct != null ? t('use.pct', { pct: Math.round(pct), lim: limTxt }) : limTxt)}${hotPod ? ` · <b class="warn">${esc(t('use.hot'))}</b>` : ''}</small></td>`;
}

function drawPanels(st, src) {
  const by = (s) => st.apps.filter((a) => a.state === s);
  const on = by('running'), wake = by('waking'), off = by('stopped'), stopping = by('stopping');
  const req = st.apps.reduce((n, a) => n + a.activeRequests, 0);
  const rps = st.apps.some((a) => a.requestsPerSecond != null) ? st.apps.reduce((n, a) => n + (a.requestsPerSecond || 0), 0) : null;
  const next = on.filter((a) => a.idleShutdownInSeconds != null).sort((a, b) => a.idleShutdownInSeconds - b.idleShutdownInSeconds)[0];

  $('m-on').textContent = `${on.length}/${st.apps.length}`;
  $('m-wake').textContent = wake.length;
  $('m-off').textContent = off.length;
  $('m-off-who').textContent = stopping.length ? t('card.stopping.sub', { names: stopping.map((a) => a.name).join(', ') }) : t('card.stopped.sub');
  $('m-req').textContent = fmtRps(rps);
  $('m-req-sub').textContent = req ? t('card.rps.flight', { n: req }) : t('card.rps.sub');
  const use = st.apps.reduce((u, a) => ({ cpu: u.cpu + (a.usage?.cpu || 0), memory: u.memory + (a.usage?.memory || 0), any: u.any || !!a.usage }), { cpu: 0, memory: 0, any: false });
  $('m-cpu').textContent = use.any ? showCpu(use.cpu) : '—';
  $('m-mem').textContent = use.any ? t('card.mem', { mem: fmtMem(use.memory) }) : t('no.metrics');
  $('m-next').textContent = next ? mmss(next.idleShutdownInSeconds) : '—';
  $('m-next-who').textContent = next ? next.name : t('card.next.none');
  $('m-wake-who').textContent = wake.length ? wake.map((a) => a.name).join(', ') : t('none');

  const names = (list) => ({ names: list.map((a) => a.name).join(', '), many: list.length > 1 });
  let sum = t('sum.running', { on: on.length, total: st.apps.length });
  if (wake.length) sum += t('sum.waking', names(wake));
  if (stopping.length) sum += t('sum.stopping', names(stopping));
  else if (!wake.length && next) sum += t('sum.next', { name: next.name, t: mmss(next.idleShutdownInSeconds) });
  $('summary').textContent = sum;
  $('src').textContent = t(`src.${src.kind}`, { url: src.url });
  $('updated').textContent = st.generatedAt ? t('updated', { time: fmtTime(new Date(st.generatedAt)) }) : '';

  const idle = st.gateway.idleTimeoutSeconds;
  $('rows').innerHTML = st.apps.map((a) => {
    const left = a.idleShutdownInSeconds;
    const bar = a.state !== 'running' ? `<span class="muted">${a.state === 'waking' ? esc(stateText('waking')) : a.state === 'stopping' ? esc(t('row.stopping')) : '—'}</span>`
      : a.activeRequests > 0 ? `<span class="muted">${esc(t('row.inuse'))}</span>`
      : `<span class="meter"><i style="width:${Math.max(2, Math.min(100, (left / idle) * 100)).toFixed(1)}%"></i></span><span class="num">${mmss(left ?? 0)}</span>`;
    return `<tr><td><b>${esc(a.name)}</b><small class="ns">${esc(a.namespace)}</small>${a.description ? `<small class="desc">${esc(a.description)}</small>` : ''}</td><td class="mono">${esc(a.host)}</td><td class="num">${esc(a.port)}</td>`
      + `<td><span class="chip c-${STATE[a.state].tone}">${esc(stateText(a.state))}</span>${heldNote(a)}</td>`
      + `<td class="num">${a.readyReplicas}/${a.desiredReplicas}</td>${useCell(a, 'cpu', showCpu)}${useCell(a, 'memory', fmtMem)}`
      + `<td class="num">${fmtRps(a.requestsPerSecond)}${a.activeRequests ? `<small class="sub">${esc(t('row.flight', { n: a.activeRequests }))}</small>` : ''}</td><td><span class="idle">${bar}</span></td>${ctlCell(a, st)}</tr>`;
  }).join('') || `<tr><td colspan="10" class="muted">${esc(t('apps.empty'))}</td></tr>`;
  drawControls(st);
}

/* ---------- manual scaling ----------
   Shown only to someone who unlocked them with the control token, only when the gateway has them
   on, and only on the live view of this page's own gateway. */
const ctl = controller();
const pending = new Set(); // "namespace/name" of apps with a request in flight
const sameOrigin = (u) => { try { return new URL(u, location.href).origin === location.origin; } catch { return false; } };
const ctlOffered = (st) => ctl.available && st.gateway.controls && source.kind === 'live' && sameOrigin(source.url);
const ctlShown = (st) => ctlOffered(st) && ctl.unlocked;
const baseOf = (a) => a.manualReplicas ?? a.desiredReplicas;
const lt = loadTestUI(ctl, {
  onAuthLost: () => { ctlSay(t('ctl.err.token'), true); if (last) render(last); },
  redraw: () => { if (last) render(last); },
});

function ctlCell(a, st) {
  if (!ctlShown(st)) return '<td class="ctl"></td>';
  const key = `${a.namespace}/${a.name}`, busy = pending.has(key), n = baseOf(a), max = st.gateway.maxReplicas;
  const btn = (act, label, aria, off) => `<button type="button" data-act="${act}" aria-label="${esc(aria)}"${busy || off ? ' disabled' : ''}>${esc(label)}</button>`;
  return `<td class="ctl"><span class="ctl-row" data-ns="${esc(a.namespace)}" data-name="${esc(a.name)}">`
    + btn('down', '−', t('ctl.down', { app: a.name, n: Math.max(0, n - 1) }), n <= 0)
    + `<span class="num">${n}</span>`
    + btn('up', '+', t('ctl.up', { app: a.name, n: Math.min(max, n + 1) }), n >= max)
    + btn('stop', t('ctl.stop'), t('ctl.stop.aria', { app: a.name }), a.manualReplicas === 0)
    + (a.manualReplicas != null ? btn('auto', t('ctl.auto'), t('ctl.auto.aria', { app: a.name }), false) : '')
    + `<span class="ctl-gap"></span>${lt.button(a)}`
    + '</span></td>';
}

function drawControls(st) {
  const offered = ctlOffered(st);
  $('unlock').hidden = !offered;
  $('unlock').textContent = t(ctl.unlocked ? 'btn.lock' : 'btn.unlock');
  document.querySelector('table.stack').classList.toggle('ctl-on', ctlShown(st));
  if (ctlShown(st)) lt.shown();
  else { $('ctl-msg').hidden = true; lt.hide(); }
}

function ctlSay(msg, bad = false) {
  const el = $('ctl-msg');
  el.hidden = !msg; el.textContent = msg; el.classList.toggle('warn', bad);
}

// heldNote is the line under the state chip when someone holds the app at a count by hand.
function heldNote(a) {
  if (a.manualReplicas == null) return '';
  return `<small class="sub">${esc(t('row.held', { n: a.manualReplicas }))}</small>`;
}

async function act(a, kind) {
  const key = `${a.namespace}/${a.name}`, n = baseOf(a), max = last.gateway.maxReplicas;
  let target = 0;
  if (kind === 'up') target = Math.min(max, n + 1);
  else if (kind === 'down') target = Math.max(0, n - 1);
  if (kind !== 'auto' && target === 0 && !confirm(t('ctl.confirmstop', { app: a.name }))) return;
  pending.add(key); render(last);
  try {
    if (kind === 'auto') await ctl.release(a); else await ctl.hold(a, target);
    ctlSay(kind === 'auto' ? t('ctl.done.auto', { app: a.name }) : t('ctl.done.hold', { app: a.name, n: target }));
  } catch (e) {
    ctlSay(e.status === 401 ? t('ctl.err.token') : t('ctl.err', { app: a.name, msg: e.message }), true);
  } finally {
    pending.delete(key);
    if (last) render(last);
    source.replay();
  }
}

$('rows').addEventListener('click', (e) => {
  const b = e.target.closest('button[data-act]'), row = b?.closest('.ctl-row');
  if (!b || !row || !last) return;
  const a = last.apps.find((x) => x.namespace === row.dataset.ns && x.name === row.dataset.name);
  if (!a) return;
  if (b.dataset.act === 'load') lt.open(a); else void act(a, b.dataset.act);
});

$('unlock').addEventListener('click', () => {
  if (ctl.unlocked) {
    ctl.lock();
    lt.reset();
    ctlSay('');
    if (last) render(last);
    return;
  }
  $('ctl-form-msg').textContent = '';
  $('ctl-token').value = '';
  $('ctl-dialog').showModal();
});
$('ctl-cancel').addEventListener('click', () => $('ctl-dialog').close());
$('ctl-form').addEventListener('submit', async (e) => {
  e.preventDefault();
  const btn = e.submitter;
  if (btn) btn.disabled = true;
  try {
    await ctl.unlock($('ctl-token').value);
    $('ctl-token').value = '';
    $('ctl-dialog').close();
    if (last) render(last);
  } catch (err) {
    $('ctl-form-msg').textContent = err.status === 401 ? t('ctl.err.badtoken') : t('ctl.err.check', { msg: err.message });
  } finally {
    if (btn) btn.disabled = false;
  }
});

/* ---------- controls ---------- */
let source = pickSource(), paused = false;
const render = (st) => { $('err').hidden = true; last = st; drawScene(st); drawPanels(st, source); if (tipRef) showTip(); };
const fail = (e) => { $('err').hidden = false; $('err').textContent = t('err.read', { msg: e.message }); };
function setPaused(p) {
  paused = p;
  document.documentElement.classList.toggle('paused', p);
  $('pause').textContent = t(p ? 'btn.resume' : 'btn.pause');
  $('pause').setAttribute('aria-pressed', String(p));
  const svg = $('scene');
  p ? (svg.pauseAnimations(), source.pause()) : (svg.unpauseAnimations(), source.resume());
}
function use(next) { source.stop(); source = next; sig = ''; setPaused(false); source.start(render, fail); }

$('replay').addEventListener('click', () => { sig = ''; setPaused(false); source.replay(); });
$('pause').addEventListener('click', () => setPaused(!paused));
$('apply').addEventListener('click', () => {
  try { use(staticSource(JSON.parse($('paste').value))); $('paste-msg').textContent = t('try.showing'); }
  catch (e) { $('paste-msg').textContent = t('try.invalid', { msg: e.message }); }
});
$('back').addEventListener('click', () => { use(pickSource()); $('paste-msg').textContent = ''; });
$('copy').addEventListener('click', async () => {
  try { await navigator.clipboard.writeText($('example').textContent); $('copy').textContent = t('btn.copied'); }
  catch { $('copy').textContent = t('btn.copyfail'); }
  setTimeout(() => { $('copy').textContent = t('btn.copy'); }, 1600);
});
fetch('status.example.json').then((r) => r.text()).then((t) => { $('example').textContent = t; $('paste').value = t; })
  .catch(() => { $('example').textContent = t('ep.missing'); });

/* ---------- language ----------
   Static text comes from data-i18n attributes; the rest is redrawn from the last status. The table's
   mobile labels (data-l, set by the observer in index.html) follow because the rows are rebuilt. */
function applyLang() {
  applyStatic();
  $('manual').href = manualUrl();
  $('pause').textContent = t(paused ? 'btn.resume' : 'btn.pause');
  $('paste-msg').textContent = '';
  if (last) { sig = null; render(last); }
}
mountSwitcher($('lang'), applyLang);
applyLang();

if (matchMedia('(prefers-reduced-motion: reduce)').matches) document.documentElement.classList.add('still');
source.start(render, fail);
