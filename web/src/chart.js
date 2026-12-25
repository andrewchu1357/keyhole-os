// A small line chart of the last day, one number at a time.
import { h, svg, fill } from './ui.js';

const clock = (ms) => new Date(ms).toLocaleTimeString([], { hour: 'numeric', minute: '2-digit' });

/** data has one value per minute, the last one being now. */
export function dayChart(title, unit, { floor = 0, ceiling = 100, height = 116 } = {}) {
  const now = h('b', {}), range = h('span', { class: 'soft' });
  const plot = h('div', { class: 'plot' });
  const el = h('figure', { class: 'chart' }, h('figcaption', {}, h('span', {}, title), now, range), plot);
  let data = [], drawnAt = 0;

  // One point for every few minutes, so the line isn't fuzz.
  const STEP = 5;
  const points = () => {
    const out = [];
    for (let i = data.length; i > 0; i -= STEP) { const part = data.slice(Math.max(0, i - STEP), i); out.unshift([-(data.length - i), part.reduce((a, b) => a + b, 0) / part.length]); }
    return out;
  };

  const draw = () => {
    const w = plot.clientWidth;
    if (!w || !data.length) return;
    const pts = points(), vals = pts.map((p) => p[1]), top = 8, base = height - 22, right = 34;
    const lo = Math.min(floor, ...vals), hi = Math.max(ceiling, ...vals);
    // The time shown grows from an hour to a day as there is more to show.
    const mins = [60, 180, 360, 720, 1440].find((m) => m >= data.length) || 1440;
    const X = (m) => (w - right) * (1 + m / mins), Y = (v) => base - (v - lo) / (hi - lo) * (base - top);
    const line = pts.map(([m, v], i) => `${i ? 'L' : 'M'}${X(m).toFixed(1)} ${Y(v).toFixed(1)}`).join('');
    const ticks = [-mins, -mins / 2, 0];
    const mark = svg('g', { class: 'mark', visibility: 'hidden' }, svg('path', { d: `M0 ${top}V${base}` }), svg('circle', { r: 4 }));
    const tip = h('div', { class: 'tip', hidden: true });
    const s = svg('svg', { width: w, height, role: 'img', 'aria-label': `${title}: now ${Math.round(vals.at(-1))}${unit}, between ${Math.round(Math.min(...vals))} and ${Math.round(Math.max(...vals))}` },
      [lo, (lo + hi) / 2, hi].map((v) => [svg('path', { class: 'grid', d: `M0 ${Y(v).toFixed(1)}H${w - right}` }), svg('text', { x: w, y: Y(v) + 4, 'text-anchor': 'end' }, Math.round(v))]),
      svg('path', { class: 'area', d: `${line}L${X(pts.at(-1)[0])} ${base}L${X(pts[0][0])} ${base}z` }), svg('path', { class: 'line', d: line }),
      ticks.map((t, i) => svg('text', { x: X(t), y: height - 4, 'text-anchor': i === 0 ? 'start' : 'middle' }, i === 2 ? 'Now' : clock(drawnAt + t * 6e4))), mark);
    const point = (e) => {
      const x = e.clientX - s.getBoundingClientRect().left;
      const p = pts.reduce((a, b) => (Math.abs(X(b[0]) - x) < Math.abs(X(a[0]) - x) ? b : a));
      mark.setAttribute('visibility', 'visible');
      mark.setAttribute('transform', `translate(${X(p[0])} 0)`);
      mark.lastChild.setAttribute('cy', Y(p[1]));
      tip.hidden = false;
      tip.textContent = `${Math.round(p[1])}${unit} at ${clock(drawnAt + p[0] * 6e4)}`;
      tip.style.left = Math.max(0, Math.min(X(p[0]) - tip.offsetWidth / 2, w - tip.offsetWidth)) + 'px';
    };
    s.addEventListener('pointermove', point);
    s.addEventListener('pointerdown', point);
    s.addEventListener('pointerleave', () => { mark.setAttribute('visibility', 'hidden'); tip.hidden = true; });
    fill(plot, s, tip);
    now.textContent = Math.round(data.at(-1)) + unit;
    range.textContent = `${Math.round(Math.min(...vals))} to ${Math.round(Math.max(...vals))}${unit}`;
  };
  const watch = new ResizeObserver(draw);
  watch.observe(plot);
  return { el, set(d) { data = d; drawnAt = Date.now(); el.hidden = !d.length; draw(); }, destroy: () => watch.disconnect() };
}

/** The same numbers by the hour, for reading out or copying. */
export function dayTable({ temp, cpu, mem }) {
  const mean = (a) => Math.round(a.reduce((x, y) => x + y, 0) / a.length), rows = [];
  for (let i = temp.length, k = 0; i > 0; i -= 60, k++) {
    const cut = (a) => mean(a.slice(Math.max(0, i - 60), i));
    rows.push(h('tr', {}, h('th', { scope: 'row' }, k ? clock(Date.now() - k * 36e5) : 'Last hour'), h('td', {}, cut(temp) ? cut(temp) + ' °C' : '–'), h('td', {}, cut(cpu) + '%'), h('td', {}, cut(mem) + '%')));
  }
  return h('table', {}, h('thead', {}, h('tr', {}, ['Hour ending', 'Temperature', 'Processor', 'Memory'].map((t) => h('th', { scope: 'col' }, t)))), h('tbody', {}, rows));
}

/** A reading in figures, with as many decimals as it is worth. */
export function figure(v, unit) {
  const a = Math.abs(v), t = Number.isInteger(v) ? String(v) : a >= 1000 ? v.toFixed(0) : a >= 100 ? v.toFixed(1).replace(/\.0$/, '') : a >= 10 ? v.toFixed(1) : String(+v.toFixed(a >= 1 ? 2 : 3));
  return t + (unit ? (unit === '%' ? '' : '\u00a0') + unit : '');
}

/** About n round numbers between two others. */
function rounds(lo, hi, n) {
  const raw = (hi - lo) / n, p = 10 ** Math.floor(Math.log10(raw)), step = [1, 2, 5, 10].map((x) => x * p).find((x) => x >= raw) || p, out = [];
  for (let v = Math.ceil(lo / step - 1e-6) * step; v <= hi + step * 1e-6; v += step) out.push(+v.toFixed(8));
  return [out, Math.max(0, -Math.floor(Math.log10(step) + 1e-9))];
}

/**
 * A line through the values of a sensor, scaled to fit them. Unlike dayChart
 * it copes with gaps: null means nothing was recorded.
 */
export function trace(unit, { height = 60, axes = false } = {}) {
  const el = h('div', { class: 'plot graph' });
  let vals = [], step = 1, band = null, at = 0;
  const draw = () => {
    const w = el.clientWidth, n = vals.length;
    const have = vals.reduce((a, v, i) => (v == null ? a : [...a, i]), []);
    if (!w || !have.length) return fill(el, axes ? null : svg('svg', { width: w, height }));
    // Enough points for the width, and lines across gaps no longer than usual.
    const per = Math.max(1, Math.ceil(n / (w / 2.500))), pts = [];
    for (let i = n; i > 0; i -= per) {
      const part = [], lows = [], highs = [];
      for (let j = Math.max(0, i - per); j < i; j++) if (vals[j] != null) { part.push(vals[j]); if (band?.[j]) { lows.push(band[j][0]); highs.push(band[j][1]); } }
      if (part.length) pts.unshift({ t: -(n - i + per / 2) * step, v: part.reduce((a, b) => a + b, 0) / part.length, lo: Math.min(...lows), hi: Math.max(...highs) });
    }
    pts.at(-1).t = Math.min(0, pts.at(-1).t + per * step / 2);
    const gaps = pts.slice(1).map((p, i) => p.t - pts[i].t).sort((a, b) => a - b), join = Math.max(per * step * 2.500, 5, (gaps[gaps.length >> 1] || 0) * 3);
    const all = band ? pts.flatMap((p) => [p.lo, p.hi]).filter(Number.isFinite) : pts.map((p) => p.v);
    let lo = Math.min(...all), hi = Math.max(...all);
    const least = Math.max(Math.abs(hi) * 0.005, 0.02) - (hi - lo);
    if (least > 0) { lo -= least / 2; hi += least / 2; }
    const pad = (hi - lo) * 0.08;
    lo -= pad; hi += pad;
    const right = axes ? 46 : 3, top = axes ? 8 : 3, base = height - (axes ? 24 : 3), mins = n * step;
    const X = (t) => (w - right) * (1 + t / mins), Y = (v) => base - (v - lo) / (hi - lo) * (base - top);
    const runs = pts.reduce((a, p, i) => { if (i && p.t - pts[i - 1].t <= join) a.at(-1).push(p); else a.push([p]); return a; }, []);
    const path = (run, k) => run.map((p, i) => `${i ? 'L' : 'M'}${X(p.t).toFixed(1)} ${Y(p[k]).toFixed(1)}`).join('') + (run.length === 1 ? 'h.01' : '');
    const [ticks, dp] = axes ? rounds(lo, hi, 4) : [[], 0], days = mins > 2880;
    const word = (t) => { const d = new Date(at + t * 6e4); return days ? d.toLocaleDateString([], { day: 'numeric', month: 'short' }) : clock(d); };
    const mark = svg('g', { class: 'mark', visibility: 'hidden' }, svg('path', { d: `M0 ${top}V${base}` }), svg('circle', { r: 4 })), tip = h('div', { class: 'tip', hidden: true });
    const now = vals[have.at(-1)];
    const s = svg('svg', { width: w, height, role: 'img', 'aria-label': `Between ${figure(Math.min(...all), unit)} and ${figure(Math.max(...all), unit)} in the last ${days ? 'month' : 'day'}, most recently ${figure(now, unit)}` },
      ticks.map((v) => [svg('path', { class: 'grid', d: `M0 ${Y(v).toFixed(1)}H${w - right}` }), svg('text', { x: w, y: Y(v) + 4, 'text-anchor': 'end' }, v.toFixed(dp))]),
      band && runs.map((r) => r.length > 1 && svg('path', { class: 'area', d: path(r, 'hi') + r.slice().reverse().map((p) => `L${X(p.t).toFixed(1)} ${Y(p.lo).toFixed(1)}`).join('') + 'z' })),
      runs.map((r) => svg('path', { class: 'line', d: path(r, 'v') })),
      axes && [-mins, -mins / 2, 0].map((t, i) => svg('text', { x: X(t), y: height - 5, 'text-anchor': i ? 'middle' : 'start' }, i === 2 ? 'Now' : word(t))), axes && mark);
    fill(el, s, axes && tip);
    if (!axes) return;
    const point = (e) => {
      const x = e.clientX - s.getBoundingClientRect().left, p = pts.reduce((a, b) => (Math.abs(X(b.t) - x) < Math.abs(X(a.t) - x) ? b : a));
      mark.setAttribute('visibility', 'visible');
      mark.setAttribute('transform', `translate(${X(p.t)} 0)`);
      mark.lastChild.setAttribute('cy', Y(p.v));
      tip.hidden = false;
      const d = new Date(at + p.t * 6e4);
      tip.textContent = `${figure(p.v, unit)}${band && Number.isFinite(p.lo) ? ` (${figure(p.lo)} to ${figure(p.hi)})` : ''}, ${days ? d.toLocaleDateString([], { weekday: 'short', day: 'numeric', month: 'short' }) + ' ' : ''}${clock(d)}`;
      tip.style.left = Math.max(0, Math.min(X(p.t) - tip.offsetWidth / 2, w - tip.offsetWidth)) + 'px';
    };
    s.addEventListener('pointermove', point);
    s.addEventListener('pointerdown', point);
    s.addEventListener('pointerleave', () => { mark.setAttribute('visibility', 'hidden'); tip.hidden = true; });
  };
  const watch = new ResizeObserver(draw);
  watch.observe(el);
  return { el, set(v, o = {}) { vals = v; step = o.step || 1; band = o.band || null; at = Date.now(); draw(); }, destroy: () => watch.disconnect() };
}
