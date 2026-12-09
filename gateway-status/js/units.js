// Kubernetes quantities: CPU in millicores, memory in bytes.

/** "500m" → 500, "1" → 1000, "0.25" → 250, "1500000n" → 1.5. null if invalid. */
export function parseCpu(q) {
  if (q == null || q === '') return null;
  const m = String(q).trim().match(/^([\d.]+)\s*(n|u|m)?$/);
  if (!m) return null;
  const v = parseFloat(m[1]);
  return m[2] === 'm' ? v : m[2] === 'u' ? v / 1000 : m[2] === 'n' ? v / 1e6 : v * 1000;
}

const MEM = { Ki: 2 ** 10, Mi: 2 ** 20, Gi: 2 ** 30, Ti: 2 ** 40, k: 1e3, K: 1e3, M: 1e6, G: 1e9, T: 1e12 };
/** "256Mi" → bytes, "1G" → bytes, "1048576" → bytes. null if invalid. */
export function parseMem(q) {
  if (q == null || q === '') return null;
  const m = String(q).trim().match(/^([\d.]+)\s*(Ki|Mi|Gi|Ti|k|K|M|G|T)?$/);
  if (!m) return null;
  return parseFloat(m[1]) * (m[2] ? MEM[m[2]] : 1);
}

// btop-style display: CPU as % of one core (100% = 1 core, can exceed 100%)
// and memory in KB, MB, GB (base 1024, like btop).

const num = (v) => (v < 10 ? v.toFixed(1) : String(Math.round(v))).replace(/\.0$/, '');

/** millicores → % of one core: 12 → "1.2%", 500 → "50%", 2300 → "230%". */
export function showCpu(mc) {
  if (mc == null) return '—';
  return `${num(mc / 10)}%`;
}

/** bytes → "512 KB", "101 MB", "1.2 GB" (base 1024). */
export function fmtMem(b) {
  if (b == null) return '—';
  const units = ['B', 'KB', 'MB', 'GB', 'TB'];
  let v = b, i = 0;
  while (v >= 1024 && i < units.length - 1) { v /= 1024; i++; }
  return `${num(v)} ${units[i]}`;
}
