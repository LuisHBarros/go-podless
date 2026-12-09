import { P, resetBounds, getBounds, arrow, defs, plate, levelPolys, esc } from './iso.js';
import { STATE, Client, Caddy, Gateway, Namespace, Service, Deployment, podLevel, podStates } from './k8s.js';
import { showCpu, fmtMem } from './units.js';
import { pickSource, staticSource } from './source.js';

const $ = (id) => document.getElementById(id);
const mmss = (s) => `${Math.floor(s / 60)}:${String(Math.floor(s % 60)).padStart(2, '0')}`;
const plural = (n, one, many) => `${n} ${n === 1 ? one : many}`;
const fmtRps = (r) => (r == null ? '—' : r.toLocaleString('pt-BR', { maximumFractionDigits: 1 }));

function statusText(a) {
  if (a.state === 'waking') return `acordando · segurando ${a.activeRequests}`;
  if (a.state === 'stopped') return 'desligado · 0 réplicas';
  if (a.state === 'stopping') return `desligando · encerrando ${plural(a.readyReplicas, 'pod', 'pods')}`;
  const on = a.desiredReplicas > 1 ? `ligado · ${a.readyReplicas}/${a.desiredReplicas} pods` : 'ligado';
  if (a.activeRequests > 0) return `${on} · ${plural(a.activeRequests, 'req', 'req')}`;
  return a.idleShutdownInSeconds == null ? on : `${on} · desliga em ${mmss(a.idleShutdownInSeconds)}`;
}
function gwCaption(st) {
  const total = st.apps.reduce((n, a) => n + a.activeRequests, 0);
  const held = st.apps.filter((a) => a.state === 'waking').reduce((n, a) => n + a.activeRequests, 0);
  if (held) return `${held} em espera · ${total} ativas`;
  return total ? plural(total, 'requisição ativa', 'requisições ativas') : 'sem requisições';
}

/* ---------- cena isométrica ---------- */
let sig = null; // null = cena ainda não desenhada (zero apps também dá assinatura '')
let podGeom = new Map(); // "app:i" → geometria do container, para atualizar o nível sem redesenhar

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
// Há tráfego se há requisição em andamento agora ou se houve nos últimos 10 s (requestsPerSecond).
// Só activeRequests não basta: requisições reais duram milissegundos e a busca é a cada 2 s.
const busy = (a) => a.activeRequests > 0 || (a.requestsPerSecond ?? 0) > 0;
const packets = (a) => (!busy(a) ? 0 : (a.requestsPerSecond ?? 0) >= 5 ? 2 : 1);
function link(a, b, state, packets = 0, delay = 0) {
  return arrow(P(...a.c), P(...b.c), { state, trim: [a.r, b.r], packets, delay });
}
function drawScene(st) {
  const svg = $('scene');
  const s = st.apps.map((a) => `${a.namespace}/${a.name}:${a.state}:${packets(a)}:${a.readyReplicas}/${a.desiredReplicas}`).join('|');
  if (s === sig) { // só textos mudaram: atualiza no lugar, sem reiniciar animações
    svg.querySelector('[data-k="gw"]').textContent = gwCaption(st);
    for (const a of st.apps) { const el = svg.querySelector(`[data-k="st-${CSS.escape(a.name)}"]`); if (el) el.textContent = statusText(a); }
    updateLevels(st);
    return;
  }
  sig = s;
  resetBounds();
  // um namespace por placa, na ordem em que aparecem; apps lado a lado dentro de cada placa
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

  // rótulo do cluster no canto frontal esquerdo
  const ck = P(-1.8, 11.4, 0.1);
  const plates = pieces.filter((p) => p.layer === 'plate').sort((a, b) => a.depth - b.depth);
  const blocks = pieces.filter((p) => p.layer !== 'plate').sort((a, b) => a.depth - b.depth);
  const labels = pieces.flatMap((p) => p.labels);
  labels.push(`<text class="zone" x="${(ck[0] + 14).toFixed(1)}" y="${(ck[1] - 10).toFixed(1)}">cluster K3s · NodePort ${esc(st.gateway.nodePort)}</text>`);

  const body = plates.map((p) => p.svg).join('') + blocks.map((p) => p.svg).join('') + links.join('') + labels.join('');
  const b = getBounds(), pad = 18;
  svg.setAttribute('viewBox', `${(b.x0 - pad).toFixed(0)} ${(b.y0 - pad).toFixed(0)} ${(b.x1 - b.x0 + pad * 2).toFixed(0)} ${(b.y1 - b.y0 + pad * 2).toFixed(0)}`);
  svg.innerHTML = defs() + body;
  podGeom = new Map(pieces.flatMap((p) => (p.pods || []).map((m) => [m.key, m])));
  if (paused) svg.pauseAnimations();
  setFocus(focused);
}

/* Passar o mouse sobre qualquer parte de um app (Service, pods, luz do gateway, etiquetas)
   destaca o caminho dele e esmaece os outros. */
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

/* ---------- etiqueta de hover ----------
   Cada peça da cena carrega data-tip="tipo:chave". O conteúdo é montado na hora a partir do
   último /status, então os números acompanham as atualizações sem redesenhar a cena. */
let last = null, tipRef = null, tipAt = [0, 0];
const dur = (s) => (s >= 3600 ? `${Math.round(s / 3600)} h` : s >= 60 ? `${Math.round(s / 60)} min` : `${s} s`);
const useTxt = (u, lim, fmt) => (u == null ? 'sem métricas' : lim == null ? fmt(u) : `${fmt(u)} de ${fmt(lim)} (${Math.round((u / lim) * 100)}%)`);
const noDesc = 'Sem descrição. Adicione a annotation kubernetes.io/description no Deployment.';

function tipFor(ref, st) {
  const [kind, ...rest] = ref.split(':'), key = rest.join(':');
  const app = (n) => st.apps.find((a) => a.name === n);
  const total = st.apps.reduce((n, a) => n + a.activeRequests, 0);
  const rps = st.apps.reduce((n, a) => n + (a.requestsPerSecond || 0), 0);
  switch (kind) {
    case 'internet': return {
      kind: 'Clientes', title: 'Internet',
      desc: 'Quem acessa os apps pelos seus hosts. Cada requisição chega por HTTPS no Caddy.',
      rows: [['Em andamento', total], ['Req/s', fmtRps(rps)]] };
    case 'caddy': return {
      kind: 'Proxy de borda', title: 'Caddy',
      desc: 'Termina o HTTPS e repassa cada requisição para o gateway pelo NodePort do cluster.',
      rows: [['Destino', `gateway :${st.gateway.nodePort}`]] };
    case 'gateway': {
      const on = st.apps.filter((a) => a.state === 'running').length;
      return {
        kind: 'Gateway scale-to-zero', title: 'gateway',
        desc: `Escolhe o app pelo Host, acorda o Deployment que está em 0 réplicas e segura a requisição até a porta responder. Desliga apps sem tráfego há ${dur(st.gateway.idleTimeoutSeconds)}.`,
        rows: [['Apps', `${on} de ${st.apps.length} ligados`], ['Requisições', gwCaption(st)], ['NodePort', st.gateway.nodePort], ['Namespaces', st.gateway.namespaces.join(', ')]] };
    }
    case 'ns': {
      const apps = st.apps.filter((a) => a.namespace === key);
      return { kind: 'Namespace', title: key, desc: 'Namespace observado pelo gateway. Cada app com a label gateway=enabled aparece aqui.',
        rows: [['Apps', apps.map((a) => a.name).join(', ') || 'nenhum']] };
    }
    case 'svc': {
      const a = app(key); if (!a) return null;
      const eps = a.state === 'stopped' ? [] : podStates(a), ready = eps.filter((s) => s === 'running').length;
      return { kind: 'Service', title: `svc/${a.name}`, tone: STATE[a.state].tone,
        desc: 'Endereço estável do app dentro do cluster. Reparte o tráfego entre os pods prontos; cada segmento do anel é um endpoint.',
        rows: [['Porta', a.port], ['Endpoints prontos', `${ready} de ${eps.length}`], ['Host', a.host]] };
    }
    case 'app': {
      const a = app(key); if (!a) return null;
      const rows = [['Estado', statusText(a)], ['Host', a.host], ['Réplicas', `${a.readyReplicas}/${a.desiredReplicas}`], ['Req/s', fmtRps(a.requestsPerSecond)]];
      if (a.usage) rows.push(['CPU', showCpu(a.usage.cpu)], ['Memória', fmtMem(a.usage.memory)]);
      if (a.idleShutdownInSeconds != null) rows.push(['Desliga em', mmss(a.idleShutdownInSeconds)]);
      return { kind: `Deployment · ${a.namespace}`, title: a.name, tone: STATE[a.state].tone, desc: a.description || noDesc, muted: !a.description, rows };
    }
    case 'pod': {
      const i = rest.pop(), a = app(rest.join(':')); if (!a) return null;
      const s = podStates(a)[i] || 'stopped', pod = s === 'running' ? a.pods.filter((p) => p.ready)[i] : null;
      const rows = [['Estado', s === 'waking' ? 'iniciando' : STATE[s].text], ['App', a.name]];
      if (s === 'running') rows.push(['CPU', useTxt(pod?.usage?.cpu, a.limitsQ.cpu, showCpu)], ['Memória', useTxt(pod?.usage?.memory, a.limitsQ.memory, fmtMem)]);
      return { kind: `Pod · réplica ${Number(i) + 1}`, title: pod?.name || `${a.name} (réplica ${Number(i) + 1})`, tone: STATE[s].tone,
        desc: a.description || noDesc, muted: !a.description, rows };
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

/* ---------- cartões, resumo e tabela ---------- */
// Uso somado do app contra o limite × réplicas prontas; a barra fica vermelha acima de 85%.
function useCell(a, k, fmt) {
  const per = a.limitsQ[k], n = a.readyReplicas, cap = per != null && n ? per * n : null, u = a.usage?.[k];
  const limTxt = per == null ? 'sem limite' : n > 1 ? `${fmt(per)} × ${n}` : fmt(per);
  if (u == null || !n) return `<td class="use"><span class="muted">—</span><small>limite ${esc(limTxt)}</small></td>`;
  const pct = cap ? (u / cap) * 100 : null;
  const hotPod = a.pods.some((p) => p.usage?.[k] != null && per && p.usage[k] / per > 0.85);
  return `<td class="use"><span class="uv"><span class="meter${pct > 85 ? ' hot' : ''}"><i style="width:${Math.max(2, Math.min(100, pct ?? 0)).toFixed(1)}%"></i></span><span class="num">${fmt(u)}</span></span>`
    + `<small>${pct != null ? `${Math.round(pct)}% do limite (${esc(limTxt)})` : esc(limTxt)}${hotPod ? ' · <b class="warn">pod perto do limite</b>' : ''}</small></td>`;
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
  $('m-off-who').textContent = stopping.length ? `${stopping.map((a) => a.name).join(', ')} desligando agora` : 'escalados para 0';
  $('m-req').textContent = fmtRps(rps);
  $('m-req-sub').textContent = req ? `${plural(req, 'em andamento', 'em andamento')} agora` : 'média dos últimos 10 s';
  const use = st.apps.reduce((u, a) => ({ cpu: u.cpu + (a.usage?.cpu || 0), memory: u.memory + (a.usage?.memory || 0), any: u.any || !!a.usage }), { cpu: 0, memory: 0, any: false });
  $('m-cpu').textContent = use.any ? showCpu(use.cpu) : '—';
  $('m-mem').textContent = use.any ? `${fmtMem(use.memory)} de memória` : 'sem métricas';
  $('m-next').textContent = next ? mmss(next.idleShutdownInSeconds) : '—';
  $('m-next-who').textContent = next ? next.name : 'nenhum app ocioso';
  $('m-wake-who').textContent = wake.length ? wake.map((a) => a.name).join(', ') : 'nenhum';

  let sum = `${on.length} de ${plural(st.apps.length, 'app ligado', 'apps ligados')}.`;
  if (wake.length) sum += ` ${wake.map((a) => a.name).join(', ')} ${wake.length > 1 ? 'estão' : 'está'} acordando.`;
  if (stopping.length) sum += ` ${stopping.map((a) => a.name).join(', ')} ${stopping.length > 1 ? 'estão' : 'está'} desligando.`;
  else if (!wake.length && next) sum += ` ${next.name} desliga em ${mmss(next.idleShutdownInSeconds)} se não houver requisições.`;
  $('summary').textContent = sum;
  $('src').textContent = src.label;
  $('updated').textContent = st.generatedAt ? `Atualizado ${new Date(st.generatedAt).toLocaleTimeString('pt-BR')}` : '';

  const idle = st.gateway.idleTimeoutSeconds;
  $('rows').innerHTML = st.apps.map((a) => {
    const left = a.idleShutdownInSeconds;
    const bar = a.state !== 'running' ? `<span class="muted">${a.state === 'waking' ? 'acordando' : a.state === 'stopping' ? 'desligando agora' : '—'}</span>`
      : a.activeRequests > 0 ? '<span class="muted">em uso</span>'
      : `<span class="meter"><i style="width:${Math.max(2, Math.min(100, (left / idle) * 100)).toFixed(1)}%"></i></span><span class="num">${mmss(left ?? 0)}</span>`;
    return `<tr><td><b>${esc(a.name)}</b><small class="ns">${esc(a.namespace)}</small>${a.description ? `<small class="desc">${esc(a.description)}</small>` : ''}</td><td class="mono">${esc(a.host)}</td><td class="num">${esc(a.port)}</td>`
      + `<td><span class="chip c-${STATE[a.state].tone}">${STATE[a.state].text}</span></td>`
      + `<td class="num">${a.readyReplicas}/${a.desiredReplicas}</td>${useCell(a, 'cpu', showCpu)}${useCell(a, 'memory', fmtMem)}`
      + `<td class="num">${fmtRps(a.requestsPerSecond)}${a.activeRequests ? `<small class="sub">${a.activeRequests} em andamento</small>` : ''}</td><td><span class="idle">${bar}</span></td></tr>`;
  }).join('') || '<tr><td colspan="9" class="muted">Nenhum app com a label gateway=enabled foi encontrado.</td></tr>';
}

/* ---------- controles ---------- */
let source = pickSource(), paused = false;
const render = (st) => { $('err').hidden = true; last = st; drawScene(st); drawPanels(st, source); if (tipRef) showTip(); };
const fail = (e) => { $('err').hidden = false; $('err').textContent = `Não consegui ler o status: ${e.message}`; };
function setPaused(p) {
  paused = p;
  document.documentElement.classList.toggle('paused', p);
  $('pause').textContent = p ? 'Continuar' : 'Pausar';
  $('pause').setAttribute('aria-pressed', String(p));
  const svg = $('scene');
  p ? (svg.pauseAnimations(), source.pause()) : (svg.unpauseAnimations(), source.resume());
}
function use(next) { source.stop(); source = next; sig = ''; setPaused(false); source.start(render, fail); }

$('replay').addEventListener('click', () => { sig = ''; setPaused(false); source.replay(); });
$('pause').addEventListener('click', () => setPaused(!paused));
$('apply').addEventListener('click', () => {
  try { use(staticSource(JSON.parse($('paste').value))); $('paste-msg').textContent = 'Mostrando o JSON colado.'; }
  catch (e) { $('paste-msg').textContent = `JSON inválido: ${e.message}`; }
});
$('back').addEventListener('click', () => { use(pickSource()); $('paste-msg').textContent = ''; });
$('copy').addEventListener('click', async () => {
  try { await navigator.clipboard.writeText($('example').textContent); $('copy').textContent = 'Copiado'; }
  catch { $('copy').textContent = 'Não deu para copiar'; }
  setTimeout(() => { $('copy').textContent = 'Copiar'; }, 1600);
});
fetch('status.example.json').then((r) => r.text()).then((t) => { $('example').textContent = t; $('paste').value = t; })
  .catch(() => { $('example').textContent = 'Veja status.example.json ao lado desta página.'; });

if (matchMedia('(prefers-reduced-motion: reduce)').matches) document.documentElement.classList.add('still');
source.start(render, fail);
