// QR codes, for joining the Wi-Fi with a phone's camera. Bytes only, medium
// error correction, up to version 10 (213 characters), which is plenty.
import { svg } from './ui.js';

// For versions 1 to 10: check bytes per block, then blocks of each size.
const BLOCKS = [[10, 1, 16], [16, 1, 28], [26, 1, 44], [18, 2, 32], [24, 2, 43], [16, 4, 27], [18, 4, 31], [22, 2, 38, 2, 39], [22, 3, 36, 2, 37], [26, 4, 43, 1, 44]];
const ALIGN = [[], [6, 18], [6, 22], [6, 26], [6, 30], [6, 34], [6, 22, 38], [6, 24, 42], [6, 26, 46], [6, 28, 50]];

const EXP = [], LOG = [];
for (let i = 0, x = 1; i < 255; i++) { EXP[i] = x; LOG[x] = i; x = x << 1 ^ (x & 128 ? 0x11d : 0); }
const mul = (a, b) => (a && b ? EXP[(LOG[a] + LOG[b]) % 255] : 0);

function checkBytes(data, n) {
  let g = [1];
  for (let i = 0; i < n; i++) { const next = [...g, 0]; g.forEach((c, j) => { next[j + 1] ^= mul(c, EXP[i]); }); g = next; }
  const r = [...data, ...Array(n).fill(0)];
  for (let i = 0; i < data.length; i++) { const f = r[i]; if (f) for (let j = 0; j <= n; j++) r[i + j] ^= mul(g[j], f); }
  return r.slice(data.length);
}

/** Returns rows of true (dark) and false. */
export function qr(text) {
  const bytes = [...new TextEncoder().encode(text)];
  const room = (b) => b[1] * b[2] + (b[3] || 0) * (b[4] || 0);
  const v = BLOCKS.findIndex((b, i) => bytes.length + (i < 9 ? 2 : 3) <= room(b)) + 1;
  if (!v) throw new Error('too long for a QR code');
  const [check, n1, d1, n2 = 0, d2 = 0] = BLOCKS[v - 1], total = room(BLOCKS[v - 1]);

  let bits = '0100' + bytes.length.toString(2).padStart(v < 10 ? 8 : 16, '0') + bytes.map((b) => b.toString(2).padStart(8, '0')).join('');
  bits += '0'.repeat(Math.min(4, total * 8 - bits.length));
  bits += '0'.repeat(-bits.length & 7);
  const data = bits.match(/.{8}/g).map((b) => parseInt(b, 2));
  for (let i = 0; data.length < total; i++) data.push(i % 2 ? 0x11 : 0xec);
  const blocks = [];
  for (let i = 0, at = 0; i < n1 + n2; i++) { const d = i < n1 ? d1 : d2; blocks.push(data.slice(at, at += d)); }
  const checks = blocks.map((b) => checkBytes(b, check)), out = [];
  for (let i = 0; i < Math.max(d1, d2); i++) for (const b of blocks) if (i < b.length) out.push(b[i]);
  for (let i = 0; i < check; i++) for (const c of checks) out.push(c[i]);

  const size = 17 + 4 * v, m = Array.from({ length: size }, () => Array(size).fill(null));
  const put = (x, y, on) => { if (m[y]?.[x] !== undefined) m[y][x] = on; };
  for (const [cx, cy] of [[3, 3], [size - 4, 3], [3, size - 4]]) {
    for (let y = -4; y <= 4; y++) for (let x = -4; x <= 4; x++) { const r = Math.max(Math.abs(x), Math.abs(y)); put(cx + x, cy + y, r !== 2 && r !== 4); }
  }
  const al = ALIGN[v - 1], end = al.at(-1);
  for (const cy of al) for (const cx of al) {
    if (cx === 6 && cy === 6 || cx === 6 && cy === end || cx === end && cy === 6) continue;
    for (let y = -2; y <= 2; y++) for (let x = -2; x <= 2; x++) put(cx + x, cy + y, Math.max(Math.abs(x), Math.abs(y)) !== 1);
  }
  for (let i = 8; i < size - 8; i++) { if (m[6][i] === null) m[6][i] = i % 2 === 0; if (m[i][6] === null) m[i][6] = i % 2 === 0; }
  const format = (mask) => {
    let r = mask << 10; // 00 means medium
    for (let i = 14; i >= 10; i--) if (r >> i & 1) r ^= 0x537 << (i - 10);
    const f = (mask << 10 | r) ^ 0x5412, bit = (i) => (f >> i & 1) === 1;
    for (let i = 0; i < 15; i++) {
      m[i < 6 ? i : i < 8 ? i + 1 : size - 15 + i][8] = bit(i);
      m[8][i < 8 ? size - 1 - i : i < 9 ? 7 : 14 - i] = bit(i);
    }
    m[size - 8][8] = true;
  };
  format(0);
  if (v >= 7) {
    let r = v << 12;
    for (let i = 17; i >= 12; i--) if (r >> i & 1) r ^= 0x1f25 << (i - 12);
    for (let i = 0; i < 18; i++) { const on = ((v << 12 | r) >> i & 1) === 1, a = Math.floor(i / 3), b = size - 11 + i % 3; m[a][b] = on; m[b][a] = on; }
  }
  const free = [];
  for (let right = size - 1, up = true; right > 0; right -= 2, up = !up) {
    if (right === 6) right--;
    for (let i = 0; i < size; i++) for (const x of [right, right - 1]) { const y = up ? size - 1 - i : i; if (m[y][x] === null) free.push([x, y]); }
  }
  const stream = out.flatMap((b) => [7, 6, 5, 4, 3, 2, 1, 0].map((i) => b >> i & 1));
  const MASK = [(x, y) => (x + y) % 2, (x, y) => y % 2, (x) => x % 3, (x, y) => (x + y) % 3, (x, y) => (Math.floor(y / 2) + Math.floor(x / 3)) % 2,
    (x, y) => x * y % 2 + x * y % 3, (x, y) => (x * y % 2 + x * y % 3) % 2, (x, y) => ((x + y) % 2 + x * y % 3) % 2];
  let best, least = Infinity;
  for (let k = 0; k < 8; k++) {
    format(k);
    free.forEach(([x, y], i) => { m[y][x] = !!((stream[i] || 0) ^ (MASK[k](x, y) === 0 ? 1 : 0)); });
    const p = penalty(m, size);
    if (p < least) { least = p; best = m.map((r) => [...r]); }
  }
  return best;
}

function penalty(m, size) {
  let p = 0, dark = 0;
  for (const get of [(a, b) => m[a][b], (a, b) => m[b][a]]) {
    for (let a = 0; a < size; a++) {
      let run = 1, s = '';
      for (let b = 0; b < size; b++) {
        s += get(a, b) ? 1 : 0;
        if (b && get(a, b) === get(a, b - 1)) { run++; if (run === 5) p += 3; else if (run > 5) p++; } else run = 1;
      }
      for (let b = 0; b <= size - 11; b++) { const t = s.slice(b, b + 11); if (t === '10111010000' || t === '00001011101') p += 40; }
    }
  }
  for (let y = 0; y < size; y++) for (let x = 0; x < size; x++) {
    dark += m[y][x];
    if (x && y && m[y][x] === m[y - 1][x] && m[y][x] === m[y][x - 1] && m[y][x] === m[y - 1][x - 1]) p += 3;
  }
  return p + Math.floor(Math.abs(dark * 20 / (size * size) - 10)) * 10;
}

/** Any text as a drawing. label says what it is for. */
export function code(text, label) {
  const m = qr(text), n = m.length;
  let d = '';
  m.forEach((row, y) => { for (let x = 0; x < n; x++) if (row[x]) { let w = 1; while (row[x + w]) w++; d += `M${x} ${y}h${w}v1h-${w}z`; x += w; } });
  // Always dark on white with its quiet edge, even in the dark theme, or cameras miss it.
  return svg('svg', { class: 'qr', viewBox: `-4 -4 ${n + 8} ${n + 8}`, role: 'img', 'aria-label': label, 'shape-rendering': 'crispEdges' },
    svg('rect', { x: -4, y: -4, width: n + 8, height: n + 8, fill: '#fff' }), svg('path', { d, fill: '#000' }));
}

const esc = (s) => s.replace(/[\\;,:"]/g, '\\$&');
/** A drawing of the code that joins a Wi-Fi network. */
export const wifiCode = (ssid, password) => code(`WIFI:T:WPA;S:${esc(ssid)};P:${esc(password)};;`, `QR code that joins ${ssid}`);
