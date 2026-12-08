// Quantidades do Kubernetes: CPU em millicores, memória em bytes.

/** "500m" → 500, "1" → 1000, "0.25" → 250, "1500000n" → 1.5. null se inválido. */
export function parseCpu(q) {
  if (q == null || q === '') return null;
  const m = String(q).trim().match(/^([\d.]+)\s*(n|u|m)?$/);
  if (!m) return null;
  const v = parseFloat(m[1]);
  return m[2] === 'm' ? v : m[2] === 'u' ? v / 1000 : m[2] === 'n' ? v / 1e6 : v * 1000;
}

const MEM = { Ki: 2 ** 10, Mi: 2 ** 20, Gi: 2 ** 30, Ti: 2 ** 40, k: 1e3, K: 1e3, M: 1e6, G: 1e9, T: 1e12 };
/** "256Mi" → bytes, "1G" → bytes, "1048576" → bytes. null se inválido. */
export function parseMem(q) {
  if (q == null || q === '') return null;
  const m = String(q).trim().match(/^([\d.]+)\s*(Ki|Mi|Gi|Ti|k|K|M|G|T)?$/);
  if (!m) return null;
  return parseFloat(m[1]) * (m[2] ? MEM[m[2]] : 1);
}

/** 180 → "180m", 2300 → "2.3" (cores). */
export function fmtCpu(mc) {
  if (mc == null) return '—';
  return mc < 1000 ? `${Math.round(mc)}m` : `${(mc / 1000).toFixed(mc < 10000 ? 1 : 0).replace(/\.0$/, '')}`;
}
/** bytes → "210Mi" ou "3.1Gi". */
export function fmtMem(b) {
  if (b == null) return '—';
  const mi = b / MEM.Mi;
  return mi < 1024 ? `${Math.round(mi)}Mi` : `${(mi / 1024).toFixed(1).replace(/\.0$/, '')}Gi`;
}

/** Para leitura: 180 → "180m", 1000 → "1 core", 4400 → "4.4 cores". */
export function showCpu(mc) {
  if (mc == null) return '—';
  if (mc < 1000) return fmtCpu(mc);
  const v = fmtCpu(mc);
  return `${v} ${v === '1' ? 'core' : 'cores'}`;
}
