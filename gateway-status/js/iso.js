// Primitivas isométricas em SVG. Sem dependências.
// Coordenadas do mundo: x desce para a direita, y desce para a esquerda, z sobe.
// Tudo devolve strings SVG; a cena decide a ordem de desenho.

const C = Math.cos(Math.PI / 6);
export const S = 30; // pixels por unidade do mundo

let bb = null;
export function resetBounds() { bb = { x0: Infinity, y0: Infinity, x1: -Infinity, y1: -Infinity }; }
export function getBounds() { return bb; }
function grow(x0, y0, x1 = x0, y1 = y0) {
  if (!bb) return;
  bb.x0 = Math.min(bb.x0, x0); bb.y0 = Math.min(bb.y0, y0);
  bb.x1 = Math.max(bb.x1, x1); bb.y1 = Math.max(bb.y1, y1);
}

export const esc = (s) => String(s ?? '').replace(/[&<>"']/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));

/** Projeta um ponto do mundo na tela. */
export function P(x, y, z = 0) {
  const sx = (x - y) * C * S, sy = (x + y) * 0.5 * S - z * S;
  grow(sx, sy);
  return [sx, sy];
}
const pts = (a) => a.map((p) => p[0].toFixed(1) + ',' + p[1].toFixed(1)).join(' ');

/** Sombra chapada no chão, deslocada para longe da luz (que vem do fundo). */
export function shadow({ x, y, w, d, off = 0.35 }) {
  return `<polygon class="shadow" points="${pts([P(x + off, y + off), P(x + w + off, y + off), P(x + w + off, y + d + off), P(x + off, y + d + off)])}"/>`;
}

/** Caixa com topo e duas faces visíveis. tone escolhe as cores no CSS (.t-*). */
export function box({ x, y, z = 0, w = 1, d = 1, h = 1, tone = 'neutral', cls = '' }) {
  const top = [P(x, y, z + h), P(x + w, y, z + h), P(x + w, y + d, z + h), P(x, y + d, z + h)];
  const right = [P(x + w, y, z), P(x + w, y + d, z), P(x + w, y + d, z + h), P(x + w, y, z + h)];
  const left = [P(x, y + d, z), P(x + w, y + d, z), P(x + w, y + d, z + h), P(x, y + d, z + h)];
  return `<g class="box t-${tone} ${cls}"><polygon class="fl" points="${pts(left)}"/><polygon class="fr" points="${pts(right)}"/><polygon class="ft" points="${pts(top)}"/></g>`;
}

/**
 * Polígonos da parte VAZIA de um container cheio até a fração f (0..1):
 * faces laterais acima do nível e o teto (que só fica cheio com f >= 1).
 */
export function levelPolys({ x, y, z = 0, w, d, h }, f) {
  const k = Math.max(0, Math.min(1, f)), zl = z + h * k;
  return {
    l: pts([P(x, y + d, zl), P(x + w, y + d, zl), P(x + w, y + d, z + h), P(x, y + d, z + h)]),
    r: pts([P(x + w, y, zl), P(x + w, y + d, zl), P(x + w, y + d, z + h), P(x + w, y, z + h)]),
    t: pts([P(x, y, z + h), P(x + w, y, z + h), P(x + w, y + d, z + h), P(x, y + d, z + h)]),
    full: k >= 0.995,
  };
}

/**
 * Container de carga: caixa comprida no eixo x, com nervuras na lateral,
 * portas com travas na ponta e um friso no teto. Usado para representar pods.
 * level (0..1 ou null) desenha o nível de enchimento; key e tip permitem atualizar depois.
 */
export function container({ x, y, z = 0, w = 1.6, d = 0.8, h = 0.8, tone = 'neutral', cls = '', level = null, key = '', tip = '' }) {
  const line = (a, b, c = 'rib') => `<line class="${c}" x1="${a[0].toFixed(1)}" y1="${a[1].toFixed(1)}" x2="${b[0].toFixed(1)}" y2="${b[1].toFixed(1)}"/>`;
  let det = '';
  if (level != null) {
    const L = levelPolys({ x, y, z, w, d, h }, level);
    det += `<polygon class="empty el" points="${L.l}"/><polygon class="empty er" points="${L.r}"/><polygon class="empty et" points="${L.t}"${L.full ? ' style="display:none"' : ''}/>`;
  }
  const ribs = Math.max(4, Math.round(w / 0.16));
  for (let i = 1; i < ribs; i++) { const t = x + (w * i) / ribs; det += line(P(t, y + d, z + h * 0.1), P(t, y + d, z + h * 0.9)); }
  det += line(P(x + w, y + d / 2, z + h * 0.06), P(x + w, y + d / 2, z + h * 0.94), 'door');
  for (const f of [0.25, 0.75]) det += line(P(x + w, y + d * f, z + h * 0.12), P(x + w, y + d * f, z + h * 0.88), 'lock');
  const i = Math.min(w, d) * 0.14;
  const roof = [P(x + i, y + i, z + h), P(x + w - i, y + i, z + h), P(x + w - i, y + d - i, z + h), P(x + i, y + d - i, z + h)];
  const head = tip ? `<title>${esc(tip)}</title>` : '';
  const ref = key ? ` data-tip="pod:${esc(key)}"` : '';
  return box({ x, y, z, w, d, h, tone, cls: `ctr ${cls}` })
    .replace(/^<g /, `<g${key ? ` data-pod="${esc(key)}"` : ''}${ref} `)
    .replace(/<\/g>$/, `${det}<polygon class="roof" points="${pts(roof)}"/>${head}</g>`);
}

/**
 * Desenha um ícone (paths num quadro de 24×24) deitado no teto de uma caixa,
 * na mesma perspectiva isométrica. size em unidades do mundo; o traço não escala.
 */
export function topIcon({ x, y, z = 0, w, d, h }, paths, { size = 1.2, cls = 'icon' } = {}) {
  const k = size / 24, o = P(x + (w - size) / 2, y + (d - size) / 2, z + h);
  const ex = [(P(1, 0)[0] - P(0, 0)[0]) * k, (P(1, 0)[1] - P(0, 0)[1]) * k];
  const ey = [(P(0, 1)[0] - P(0, 0)[0]) * k, (P(0, 1)[1] - P(0, 0)[1]) * k];
  const m = [ex[0], ex[1], ey[0], ey[1], o[0], o[1]].map((n) => n.toFixed(3)).join(' ');
  return `<g class="${cls}" transform="matrix(${m})">${paths}</g>`;
}

/** Caminho fechado que arredonda os cantos de um polígono (pontos da tela) com raio r em px. */
function roundedPath(pp, r) {
  const n = pp.length, seg = [];
  for (let i = 0; i < n; i++) {
    const v = pp[i], p = pp[(i + n - 1) % n], q = pp[(i + 1) % n];
    const tp = Math.min(0.45, r / Math.hypot(p[0] - v[0], p[1] - v[1])), tq = Math.min(0.45, r / Math.hypot(q[0] - v[0], q[1] - v[1]));
    const a = [v[0] + (p[0] - v[0]) * tp, v[1] + (p[1] - v[1]) * tp], b = [v[0] + (q[0] - v[0]) * tq, v[1] + (q[1] - v[1]) * tq];
    seg.push(`${i ? 'L' : 'M'}${a[0].toFixed(1)},${a[1].toFixed(1)} Q${v[0].toFixed(1)},${v[1].toFixed(1)} ${b[0].toFixed(1)},${b[1].toFixed(1)}`);
  }
  return seg.join(' ') + ' Z';
}

let clipN = 0;
/**
 * Caixa de cantos arredondados: silhueta hexagonal macia, faces recortadas por ela,
 * brilho no teto e arestas internas suaves. Para blocos de destaque (o gateway).
 */
export function roundBox({ x, y, z = 0, w = 2, d = 2, h = 1.4, tone = 'neutral', cls = '', r = 14 }) {
  const T = P(x, y, z + h), R = P(x + w, y, z + h), Rb = P(x + w, y, z), F = P(x + w, y + d, z), Lb = P(x, y + d, z), L = P(x, y + d, z + h), C = P(x + w, y + d, z + h);
  const sil = roundedPath([T, R, Rb, F, Lb, L], r), id = `rb${++clipN}`;
  const poly = (a, c) => `<polygon class="${c}" points="${pts(a)}"/>`;
  return `<g class="rbox t-${tone} ${cls}"><clipPath id="${id}"><path d="${sil}"/></clipPath>`
    + `<g clip-path="url(#${id})">${poly([L, C, F, Lb], 'fl')}${poly([C, R, Rb, F], 'fr')}${poly([T, R, C, L], 'ft')}${poly([T, R, C, L], 'gloss')}`
    + `<path class="seam" d="M${L[0].toFixed(1)},${L[1].toFixed(1)} Q${C[0].toFixed(1)},${C[1].toFixed(1)} ${R[0].toFixed(1)},${R[1].toFixed(1)} M${C[0].toFixed(1)},${C[1].toFixed(1)} L${F[0].toFixed(1)},${F[1].toFixed(1)}"/></g>`
    + `<path class="outline" d="${sil}"/></g>`;
}

/** Ícone reto (de frente para quem olha), centrado num ponto da tela; size em px. */
export function flatIcon(paths, [sx, sy], { size = 26, cls = 'icon' } = {}) {
  const k = size / 24;
  return `<g class="${cls}" transform="translate(${(sx - size / 2).toFixed(1)},${(sy - size / 2).toFixed(1)}) scale(${k.toFixed(3)})">${paths}</g>`;
}

/** Placa fina no chão: namespaces, deployments, zonas. */
export function plate({ x, y, w, d, tone = 'plate', cls = '' }) {
  return box({ x, y, z: 0, w, d, h: 0.12, tone, cls });
}

/** Texto solto, centrado num ponto da tela. */
export function label(str, [sx, sy], cls = 'lbl', key = '') {
  return `<text class="${cls}" x="${sx.toFixed(1)}" y="${sy.toFixed(1)}" text-anchor="middle" dominant-baseline="central"${key ? ` data-k="${esc(key)}"` : ''}>${esc(str)}</text>`;
}

/**
 * Etiqueta em pílula. align: middle | start | end. reserve: largura mínima em caracteres,
 * para que textos que mudam (contagens) não precisem redesenhar a cena.
 */
export function pill(str, [sx, sy], { tone = 'plain', align = 'middle', key = '', dot = false, reserve = 0 } = {}) {
  const chars = Math.max(String(str).length, reserve);
  const w = chars * 7.2 + 20 + (dot ? 14 : 0), h = 24;
  const x = align === 'start' ? sx : align === 'end' ? sx - w : sx - w / 2;
  const y = sy - h / 2;
  grow(x - 4, y - 4, x + w + 4, y + h + 4);
  const tx = dot ? 24 : 10;
  return `<g class="pill p-${tone}" transform="translate(${x.toFixed(1)},${y.toFixed(1)})">`
    + `<rect width="${w.toFixed(1)}" height="${h}" rx="${h / 2}"/>`
    + (dot ? `<circle class="dot" cx="13" cy="${h / 2}" r="4"/>` : '')
    + `<text x="${tx}" y="${h / 2}" dominant-baseline="central"${key ? ` data-k="${esc(key)}"` : ''}>${esc(str)}</text></g>`;
}

/**
 * Seta entre dois pontos da tela, aparada nas pontas (trim em px) para parar na borda dos blocos.
 * state: idle | on | hold. on anima o tracejado e manda pacotes; hold é tracejado parado (esperando).
 */
export function arrow(a, b, { state = 'idle', trim = [30, 30], packets = 0, delay = 0 } = {}) {
  const dx = b[0] - a[0], dy = b[1] - a[1], len = Math.hypot(dx, dy) || 1;
  const ux = dx / len, uy = dy / len;
  const p0 = [a[0] + ux * trim[0], a[1] + uy * trim[0]], p1 = [b[0] - ux * trim[1], b[1] - uy * trim[1]];
  const d = `M${p0[0].toFixed(1)},${p0[1].toFixed(1)} L${p1[0].toFixed(1)},${p1[1].toFixed(1)}`;
  let out = `<path class="link ${state}" d="${d}" marker-end="url(#ah-${state})"/>`;
  for (let i = 0; i < packets; i++) {
    out += `<circle class="pkt" r="4.5"><animateMotion dur="1.6s" begin="${(delay + i * 0.8).toFixed(2)}s" repeatCount="indefinite" path="${d}"/></circle>`;
  }
  return out;
}

/** Definições compartilhadas (pontas de seta). Inclua uma vez por <svg>. */
export function defs() {
  const m = (id) => `<marker id="ah-${id}" class="ah ${id}" viewBox="0 0 10 10" refX="8" refY="5" markerWidth="7" markerHeight="7" orient="auto-start-reverse"><path d="M1,1 L9,5 L1,9 z"/></marker>`;
  const sph = '<radialGradient id="sph" cx=".35" cy=".3" r=".8"><stop class="sph0" offset="0"/><stop class="sph1" offset=".6"/><stop class="sph2" offset="1"/></radialGradient>';
  const gloss = '<linearGradient id="gloss" x1="0" y1="0" x2="0" y2="1"><stop offset="0" stop-color="#fff" stop-opacity=".22"/><stop offset="1" stop-color="#fff" stop-opacity="0"/></linearGradient>';
  return `<defs>${sph}${gloss}${m('idle')}${m('on')}${m('hold')}</defs>`;
}
