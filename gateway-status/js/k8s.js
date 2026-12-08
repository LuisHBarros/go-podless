// Componentes de Kubernetes montados com as primitivas isométricas.
// Cada componente devolve uma "peça": { layer, depth, svg, labels, c, r }
//   layer  'plate' (chão) ou 'block' (volume); a cena desenha plates, depois blocks por depth.
//   labels pílulas desenhadas por cima de tudo.
//   c      centro no mundo [x,y,z], usado pelas setas; r raio em px para aparar a seta.

import { P, S, box, plate, shadow, label, pill, container, topIcon, roundBox, flatIcon, esc } from './iso.js';
import { showCpu, fmtMem } from './units.js';

export const STATE = {
  running: { text: 'ligado', tone: 'run' },
  waking: { text: 'acordando', tone: 'wake' },
  stopping: { text: 'desligando', tone: 'stop' },
  stopped: { text: 'desligado', tone: 'off' },
};

/** Ícones 24×24 em traço, desenhados aqui (sem biblioteca). Usados no teto dos blocos. */
const ns = 'vector-effect="non-scaling-stroke"';
export const ICONS = {
  // globo: contorno, meridiano, equador e dois paralelos
  internet: `<circle cx="12" cy="12" r="9" ${ns}/><ellipse cx="12" cy="12" rx="4" ry="9" ${ns}/><path d="M3 12H21M4.6 7.5H19.4M4.6 16.5H19.4" ${ns}/>`,
  // escudo com cadeado: HTTPS na borda
  caddy: `<path d="M12 2.5L19.5 5.5V11C19.5 16 16 19.8 12 21.5C8 19.8 4.5 16 4.5 11V5.5Z" ${ns}/><rect x="8.8" y="11" width="6.4" height="5" rx="1" ${ns}/><path d="M10.3 11V9.4a1.7 1.7 0 0 1 3.4 0V11" ${ns}/>`,
  // entrada que se divide em três saídas (o gateway roteando por host); a entrada fica do lado
  // de onde vem o Caddy (+y) e as saídas apontam para os apps (-y)
  // mesma ideia, da esquerda para a direita (para gravar no teto do gateway)
  gatewayFlow: `<path d="M2 12H10M10 12L19 5M10 12H19M10 12L19 19" ${ns}/><circle cx="10" cy="12" r="1.6" ${ns}/><circle cx="20.5" cy="4.5" r="1.7" ${ns}/><circle cx="20.5" cy="12" r="1.7" ${ns}/><circle cx="20.5" cy="19.5" r="1.7" ${ns}/>`,
  gateway: `<path d="M12 21V13M12 13L5 6M12 13V6M12 13L19 6" ${ns}/><circle cx="12" cy="13" r="1.6" ${ns}/><circle cx="5" cy="4.5" r="1.8" ${ns}/><circle cx="12" cy="4.5" r="1.8" ${ns}/><circle cx="19" cy="4.5" r="1.8" ${ns}/>`,
};

const piece = (o) => ({ layer: 'block', labels: [], ...o });
const below = ([x, y], dy = 26) => [x, y + dy];

/** Bloco genérico com título no canto frontal: base para Internet, Caddy, Gateway ou qualquer serviço externo. */
export function Node({ x, y, w = 2, d = 2, h = 1.2, tone = 'neutral', title = '', icon = '', iconSize = 1.2, caption = '', captionKey = '', reserve = 0, cls = '', captionSide = 'below' }) {
  const front = P(x + w, y + d, h * 0.5);
  const svg = shadow({ x, y, w, d }) + box({ x, y, w, d, h, tone, cls })
    + (icon && ICONS[icon] ? topIcon({ x, y, w, d, h }, ICONS[icon], { size: iconSize, cls: `icon on-${tone}` }) : '')
    + (title ? label(title, front, `ttl on-${tone}`) : '');
  const lv = P(x, y + d, h * 0.5);
  const labels = !caption ? [] : captionSide === 'left'
    ? [pill(caption, [lv[0] - 14, lv[1]], { key: captionKey, reserve, align: 'end' })]
    : [pill(caption, below(P(x + w, y + d, 0), 22), { key: captionKey, reserve })];
  return piece({ depth: x + y + w + d, svg, labels, c: [x + w / 2, y + d / 2, h / 2], r: Math.max(w, d) * S * 0.62 });
}

/** Internet / clientes. */
/**
 * Internet: um globo sobre um pedestal. O globo é desenhado de frente (uma esfera não muda com
 * a perspectiva), com sombreado, meridianos e paralelos; o pedestal é um disco no chão.
 */
export function Client({ x, y, caption = 'Internet · *.site.com' }) {
  const cx = x + 0.8, cy = y + 0.8, f = (n) => n.toFixed(1);
  const K = Math.SQRT2 * Math.cos(Math.PI / 6) * S, Ky = Math.SQRT1_2 * S;
  const [bx, by] = P(cx, cy, 0), [, bt] = P(cx, cy, 0.16), R = 25;
  const [sx, sy] = P(cx, cy, 1.45);
  const rb = 0.62;
  let svg = `<ellipse class="shadow" cx="${f(bx + 7)}" cy="${f(by + 5)}" rx="${f(rb * K * 1.1)}" ry="${f(rb * Ky * 1.1)}"/>`
    // pedestal: disco baixo
    + `<path class="ped-side" d="M${f(bx - rb * K)},${f(bt)} V${f(by)} A${f(rb * K)},${f(rb * Ky)} 0 0 0 ${f(bx + rb * K)},${f(by)} V${f(bt)} Z"/>`
    + `<ellipse class="ped-top" cx="${f(bx)}" cy="${f(bt)}" rx="${f(rb * K)}" ry="${f(rb * Ky)}"/>`
    // haste
    + `<path class="ped-stem" d="M${f(bx - 3)},${f(bt)} V${f(sy + R - 2)} H${f(bx + 3)} V${f(bt)} Z"/>`
    // globo
    + `<circle class="globe" cx="${f(sx)}" cy="${f(sy)}" r="${R}"/>`
    + `<g class="globe-lines">`
    + [0.35, 0.72].map((k) => `<ellipse cx="${f(sx)}" cy="${f(sy)}" rx="${f(R * k)}" ry="${R}"/>`).join('')
    + [-0.5, 0, 0.5].map((k) => `<ellipse cx="${f(sx)}" cy="${f(sy + R * k)}" rx="${f(R * Math.sqrt(1 - k * k))}" ry="${f(R * 0.16 * Math.sqrt(1 - k * k))}"/>`).join('')
    + `</g><circle class="globe-rim" cx="${f(sx)}" cy="${f(sy)}" r="${R}"/>`;
  return piece({
    depth: x + y + 3.2, svg: `<g class="internet">${svg}</g>`,
    labels: [pill(caption, [bx, by + rb * Ky + 18])],
    c: [cx, cy, 1.2], r: 34,
  });
}

/** Proxy de borda (Caddy) que termina o HTTPS. */
/**
 * Caddy: um cadeado (ele termina o HTTPS). Corpo em caixa com o nome gravado na face da frente,
 * buraco da fechadura na ponta e a alça em arco sobre o teto.
 */
export function Caddy({ x, y, caption = 'HTTPS → NodePort' }) {
  const w = 2.1, d = 1.1, h = 1.15, f = (n) => n.toFixed(1);
  const C = Math.cos(Math.PI / 6);
  // alça: plano y = meio da caixa, pernas sobem do teto e fecham num semicírculo
  const ym = y + d / 2, xa = x + 0.42, xb = x + w - 0.42, rr = (xb - xa) / 2, leg = 0.38;
  const arc = [];
  arc.push(P(xa, ym, h), P(xa, ym, h + leg));
  for (let i = 1; i < 16; i++) { const t = Math.PI - (Math.PI * i) / 16; arc.push(P(xa + rr + rr * Math.cos(t), ym, h + leg + rr * Math.sin(t))); }
  arc.push(P(xb, ym, h + leg), P(xb, ym, h));
  const dArc = 'M' + arc.map((p) => f(p[0]) + ',' + f(p[1])).join(' L');
  // fechadura na ponta (face +x)
  const kc = P(x + w, y + d / 2, h * 0.55);
  // nome gravado na face da frente (+y), correndo ao longo de x
  const o = P(x + 0.32, y + d, h * 0.5);
  const svg = shadow({ x, y, w, d, off: 0.35 })
    + box({ x, y, w, d, h, tone: 'lock' })
    + `<path class="shackle-o" d="${dArc}"/><path class="shackle" d="${dArc}"/>`
    + `<g transform="matrix(${C.toFixed(4)} 0.5 0 1 ${f(o[0])} ${f(o[1])})"><text class="lock-name" x="0" y="0" dominant-baseline="central">Caddy</text></g>`
    + `<g class="keyhole" transform="matrix(${(-C).toFixed(4)} 0.5 0 1 ${f(kc[0])} ${f(kc[1])})"><circle cx="0" cy="-3" r="3.6"/><path d="M-2,-1 L2,-1 L3,7 L-3,7 Z"/></g>`;
  const lv = P(x, y + d, h * 0.5);
  return piece({
    depth: x + y + w + d, svg: `<g class="caddy">${svg}</g>`,
    labels: [pill(caption, [lv[0] - 14, lv[1]], { align: 'end' })],
    c: [x + w / 2, y + d / 2, h / 2], r: 44,
  });
}

/**
 * Bloco de destaque: caixa (reta, ou arredondada com round) com ícone e nome retos no centro da silhueta.
 * subtitle é uma segunda linha opcional.
 */
export function Hero({ x, y, w = 2.6, d = 2.6, h = 1.6, tone = 'gw', title = '', subtitle = '', icon = '', caption = '', captionKey = '', reserve = 0, round = false }) {
  const [cx, cy] = P(x + w / 2, y + d / 2, h / 2);
  const lines = subtitle ? 2 : 1, top = cy - (lines === 2 ? 26 : 18);
  const svg = shadow({ x, y, w, d, off: 0.4 }) + (round ? roundBox({ x, y, w, d, h, tone }) : box({ x, y, w, d, h, tone }))
    + (icon && ICONS[icon] ? flatIcon(ICONS[icon], [cx, top], { size: 26, cls: `icon flat on-${tone}` }) : '')
    + label(title, [cx, top + 30], `ttl big on-${tone}`)
    + (subtitle ? label(subtitle, [cx, top + 48], `sub on-${tone}`) : '');
  const lv = P(x, y + d, h * 0.5);
  const labels = caption ? [pill(caption, [lv[0] - 14, lv[1]], { key: captionKey, reserve, align: 'end' })] : [];
  return { layer: 'block', depth: x + y + w + d, svg, labels, c: [x + w / 2, y + d / 2, h / 2], r: Math.max(w, d) * S * 0.66 };
}

/** O gateway Go. caption muda a cada atualização (captionKey) sem redesenhar a cena. */
/**
 * O gateway Go, desenhado como um aparelho de rede baixo e largo:
 * - teto com painel rebaixado, o ícone de roteamento e o nome gravados na perspectiva;
 * - painel frontal com uma luz por app, na cor do estado do app (passe o mouse para ver qual);
 * - ponta com a porta NodePort e frestas de ventilação.
 * caption muda a cada atualização (captionKey) sem redesenhar a cena.
 */
export function Gateway({ x, y, apps = [], caption = '', nodePort = 30080 }) {
  const w = 3.9, d = 2, h = 0.8, z = 0;
  const pts = (a) => a.map((p) => p[0].toFixed(1) + ',' + p[1].toFixed(1)).join(' ');
  const quadY = (x0, x1, z0, z1, yy) => pts([P(x0, yy, z0), P(x1, yy, z0), P(x1, yy, z1), P(x0, yy, z1)]);
  const quadX = (y0, y1, z0, z1, xx) => pts([P(xx, y0, z0), P(xx, y1, z0), P(xx, y1, z1), P(xx, y0, z1)]);

  // corpo: base escura fina + carcaça clara
  let svg = shadow({ x, y, w, d, off: 0.35 })
    + box({ x: x + 0.08, y: y + 0.08, z, w: w - 0.16, d: d - 0.16, h: 0.12, tone: 'gwbase' })
    + box({ x, y, z: 0.12, w, d, h: h - 0.12, tone: 'gwbody' });

  // teto: painel rebaixado
  const i = 0.22, zt = h;
  svg += `<polygon class="gw-panel" points="${pts([P(x + i, y + i, zt), P(x + w - i, y + i, zt), P(x + w - i, y + d - i, zt), P(x + i, y + d - i, zt)])}"/>`;

  // ícone + nome gravados no teto, alinhados ao eixo x (texto corre em perspectiva)
  const C = Math.cos(Math.PI / 6), o = P(x + 0.5, y + d / 2 + 0.05, zt);
  svg += `<g transform="matrix(${C.toFixed(4)} 0.5 ${(-C).toFixed(4)} 0.5 ${o[0].toFixed(1)} ${o[1].toFixed(1)})">`
    + `<g class="icon gw-mark" transform="translate(0,-12) scale(1)">${ICONS.gatewayFlow}</g>`
    + `<text class="gw-name" x="31" y="1" dominant-baseline="central">gateway</text></g>`;

  // painel frontal (face +y): uma luz por app
  const n = Math.max(1, apps.length), x0 = x + 0.35, x1 = x + w - 0.35, step = Math.min(0.42, (x1 - x0) / n);
  const zl = 0.12 + (h - 0.12) * 0.32, s = 0.2;
  svg += `<polygon class="gw-strip" points="${quadY(x0 - 0.12, x0 + step * n - step + s + 0.12, zl - 0.1, zl + s + 0.1, y + d)}"/>`;
  apps.forEach((a, k) => {
    const st = STATE[a.state] || STATE.stopped, xa = x0 + k * step;
    svg += `<polygon class="led led-${st.tone}" points="${quadY(xa, xa + s, zl, zl + s, y + d)}"><title>${esc(a.name)} · ${st.text}</title></polygon>`;
  });

  // ponta (face +x): porta NodePort e frestas
  svg += `<polygon class="gw-port" points="${quadX(y + 0.35, y + 0.85, 0.3, 0.58, x + w)}"/>`;
  for (const f of [1.15, 1.35, 1.55]) svg += `<line class="rib" x1="${P(x + w, y + f, 0.3)[0].toFixed(1)}" y1="${P(x + w, y + f, 0.3)[1].toFixed(1)}" x2="${P(x + w, y + f, 0.62)[0].toFixed(1)}" y2="${P(x + w, y + f, 0.62)[1].toFixed(1)}"/>`;

  const lv = P(x, y + d, h * 0.5);
  const labels = [
    pill(caption, [lv[0] - 14, lv[1]], { key: 'gw', reserve: 22, align: 'end' }),
    pill(`:${nodePort}`, (([sx, sy]) => [sx + 12, sy + 10])(P(x + w, y + 0.6, 0.2)), { tone: 'host', align: 'start' }),
  ];
  return { layer: 'block', depth: x + y + w + d, svg: `<g class="gateway">${svg}</g>`, labels, c: [x + w / 2, y + d / 2, h / 2], r: 52 };
}

/** Namespace: placa grande e tracejada com o nome no canto de trás. */
export function Namespace({ x, y, w, d, name, count = 0 }) {
  return piece({
    layer: 'plate', depth: -1000,
    svg: plate({ x, y, w, d, tone: 'ns' }),
    labels: [pill(`namespace ${name}${count ? ` · ${count} ${count === 1 ? 'app' : 'apps'}` : ''}`, (([sx, sy]) => [sx + 8, sy - 16])(P(x, y, 0)), { tone: 'ns', align: 'start' })],
  });
}

/**
 * Service do Kubernetes, desenhado como um disco distribuidor (endereço estável que reparte o tráfego).
 * No topo, um anel com um segmento por endpoint: azul = pod pronto, laranja = iniciando,
 * cinza = encerrando; tracejado quando não há nenhum. O miolo é o IP do Service.
 * x, y é o canto da área 2.2 × 1.2 que o Service ocupa na cena; o disco fica centrado nela.
 */
export function Service({ x, y, app }) {
  const cx = x + 1.1, cy = y + 0.6, r = 0.72, h = 0.42;
  const K = Math.SQRT2 * Math.cos(Math.PI / 6) * S, Ky = Math.SQRT1_2 * S; // semi-eixos da elipse por unidade de raio
  const [tx, ty] = P(cx, cy, h), [, by] = P(cx, cy, 0);
  const rx = r * K, ry = r * Ky, f = (n) => n.toFixed(1);
  // ponto da elipse do topo para o ângulo t (0 = direita da tela), escala k do raio
  const at = (t, k) => [tx + Math.cos(t) * rx * k, ty + Math.sin(t) * ry * k];

  // sombra, corpo (lateral) e tampa
  let svg = `<ellipse class="shadow" cx="${f(tx + 6)}" cy="${f(by + 5)}" rx="${f(rx * 1.05)}" ry="${f(ry * 1.05)}"/>`
    + `<path class="svc-side" d="M${f(tx - rx)},${f(ty)} V${f(by)} A${f(rx)},${f(ry)} 0 0 0 ${f(tx + rx)},${f(by)} V${f(ty)} Z"/>`
    + `<path class="svc-band" d="M${f(tx - rx)},${f(by - (by - ty) * 0.42)} A${f(rx)},${f(ry)} 0 0 0 ${f(tx + rx)},${f(by - (by - ty) * 0.42)}"/>`
    + `<ellipse class="svc-top" cx="${f(tx)}" cy="${f(ty)}" rx="${f(rx)}" ry="${f(ry)}"/>`;

  // anel de endpoints
  const st = app.state === 'stopped' ? [] : podStates(app);
  const k = 0.7;
  if (!st.length) {
    svg += `<ellipse class="ep ep-none" cx="${f(tx)}" cy="${f(ty)}" rx="${f(rx * k)}" ry="${f(ry * k)}"/>`;
  } else {
    const n = st.length, gap = n > 1 ? Math.max(0.16, Math.min(0.35, 1.6 / n)) : 0, span = (Math.PI * 2) / n;
    st.forEach((s0, i) => {
      const t0 = -Math.PI / 2 + i * span + gap / 2, t1 = t0 + span - gap;
      const steps = Math.max(4, Math.ceil((t1 - t0) / 0.15));
      let d = '';
      for (let j = 0; j <= steps; j++) { const q = at(t0 + ((t1 - t0) * j) / steps, k); d += `${j ? 'L' : 'M'}${f(q[0])},${f(q[1])} `; }
      svg += `<path class="ep ep-${(STATE[s0] || STATE.stopped).tone}" d="${d}"/>`;
    });
  }
  // miolo: o IP estável
  svg += `<ellipse class="svc-hub" cx="${f(tx)}" cy="${f(ty)}" rx="${f(rx * 0.26)}" ry="${f(ry * 0.26)}"/>`;
  const ready = st.filter((s0) => s0 === 'running').length;
  svg = `<g class="service"><title>${esc(`svc/${app.name} :${app.port} · ${ready} de ${st.length} endpoints prontos`)}</title>${svg}</g>`;

  return piece({
    depth: x + y + 2.2 + 1.2, svg,
    labels: [pill(`svc/${app.name} :${app.port}`, [tx, by + ry + 18])],
    c: [cx, cy, h / 2], r: 28,
  });
}

/** Pod: container de carga cujo visual segue o estado (ligado, acordando/iniciando, desligando, desligado). */
export function Pod({ x, y, z = 0, state, w = 1.8, d = 0.9, h = 0.9, level = null, key = '', tip = '' }) {
  const st = STATE[state] || STATE.stopped;
  return (state === 'stopped' || z > 0 ? '' : shadow({ x, y, w, d, off: 0.2 }))
    + container({ x, y, z, w, d, h, tone: st.tone, cls: state === 'waking' ? 'pulse' : state === 'stopping' ? 'fade' : '', level, key, tip });
}

/**
 * Posições dos pods na placa 3×3 do Deployment. Um pod fica centrado e maior;
 * de 2 a 4, grade 2×2; acima de 4, empilha em camadas de 4 (até MAX_LAYERS).
 * A réplica i vai na vaga i % 4, camada floor(i / 4). Devolve na ordem de pintura:
 * pilhas de trás para a frente, cada pilha de baixo para cima.
 */
export const MAX_LAYERS = 3;
function podSlots(n, x, y) {
  if (n <= 1) return [{ i: 0, x: x + 0.6, y: y + 1.05, z: 0, w: 1.8, d: 0.9, h: 0.9 }];
  const h = 0.7, s = [];
  for (let i = 0; i < Math.min(n, 4 * MAX_LAYERS); i++) {
    const k = i % 4;
    s.push({ i, x: x + 0.12 + (k % 2) * 1.44, y: y + 0.55 + Math.floor(k / 2) * 1.25, z: Math.floor(i / 4) * h, w: 1.32, d: 0.7, h });
  }
  return s.sort((a, b) => a.x + a.y - (b.x + b.y) || a.z - b.z);
}

/** Nível do container: a maior fração entre CPU e memória usadas sobre o limite do pod. */
export function podLevel(pod, limits) {
  if (!pod?.usage) return null;
  const f = [pod.usage.cpu / limits.cpu, pod.usage.memory / limits.memory].filter((v) => Number.isFinite(v));
  return f.length ? Math.max(...f) : null;
}
export function podTip(pod, limits) {
  if (!pod) return '';
  const u = pod.usage;
  return `${pod.name}${u ? ` · CPU ${showCpu(u.cpu)} (limite ${showCpu(limits.cpu)}) · memória ${fmtMem(u.memory)} (limite ${fmtMem(limits.memory)})` : ' · sem métricas ainda'}`;
}

/** Estado de cada réplica: as prontas ligadas, as que faltam iniciando. */
export function podStates(app) {
  if (app.state === 'stopping') return Array.from({ length: Math.max(1, app.readyReplicas) }, () => 'stopping');
  if (app.state === 'stopped' || app.desiredReplicas === 0) return ['stopped'];
  return Array.from({ length: Math.max(1, app.desiredReplicas) }, (_, i) => (i < app.readyReplicas ? 'running' : 'waking'));
}

/** Deployment: placa com um container por réplica (empilhados de 4 em 4, até 12) e a etiqueta de estado. */
export function Deployment({ x, y, app, statusText }) {
  const w = 3, d = 3, st = STATE[app.state] || STATE.stopped;
  const states = podStates(app), slots = podSlots(states.length, x, y);
  // réplicas prontas usam as métricas dos pods prontos, na ordem em que vieram
  const ready = (app.pods || []).filter((p) => p.ready), lim = app.limitsQ;
  const meta = [];
  const pods = slots.map((p) => {
    const pod = states[p.i] === 'running' ? ready[p.i] : null, key = `${app.name}:${p.i}`;
    if (states[p.i] === 'running') meta.push({ key, i: p.i, geom: { x: p.x, y: p.y, z: p.z, w: p.w, d: p.d, h: p.h } });
    return Pod({ ...p, state: states[p.i], level: states[p.i] === 'running' ? (podLevel(pod, lim) ?? 1) : null, key, tip: podTip(pod, lim) });
  }).join('');
  const hidden = states.length - slots.length;
  const extra = '';
  return [
    piece({ layer: 'plate', depth: x + y, svg: plate({ x, y, w, d, tone: 'deploy' }) }),
    piece({
      depth: x + y + w + d,
      svg: pods + extra,
      labels: [
        pill(statusText, (([sx, sy]) => [sx + 14, sy - 24])(P(x + w, y, 0)), { tone: st.tone, dot: true, key: `st-${app.name}`, reserve: Math.max(24, statusText.length + 2), align: 'start' }),
        pill(app.host, below(P(x + w, y + d, 0), 22), { tone: 'host' }),
        ...(hidden > 0 ? [pill(`+${hidden} pods fora da pilha`, (([sx, sy]) => [sx + 16, sy - 4])(P(x + w, y + d * 0.5, 0)), { tone: 'host', align: 'start' })] : []),
      ],
      pods: meta,
      c: [x + w / 2, y + d / 2, 0.4], r: 40 + Math.min(MAX_LAYERS - 1, Math.floor((states.length - 1) / 4)) * 12,
    }),
  ];
}
