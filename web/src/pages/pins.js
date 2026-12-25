import { h, fill, api, act, choice, pause } from '../ui.js';
import { editProgram } from './programs.js';
import { HEADER, ROLE } from '../board.js';

const volts = (p) => (p.high ? 'High, 3.3 V' : 'Low, 0 V');
const word = (p) => ({ in: p.high ? 'reads high' : 'reads low', out: p.high ? 'on' : 'off', busy: 'taken' }[p.mode] || '');

export default function pins(el, ctx) {
  let all = [], picked = +ctx.path[0] || null, stopped = false;
  const cells = {};
  const box = h('div', { class: 'panel pinbox' });
  const seg = (label, value, choices, save) => h('div', { class: 'field' }, choice(label, value, choices, save));
  let progs = [];
  const loadProgs = async () => { try { progs = (await api('GET', '/api/programs')).items.filter((p) => p.when === 'pin'); if (!stopped) draw(true); } catch { /* the frame reports it */ } };

  const grid = h('div', { class: 'header40' }, HEADER.map((p, i) => {
    const left = i % 2 === 0, side = left ? 'l' : 'r', n = i + 1;
    let lab, cls = '';
    if (typeof p === 'number') {
      const now = h('small', {}, '');
      const text = h('span', {}, `GPIO ${p}`, ROLE[p] && h('small', {}, ' ' + ROLE[p]));
      lab = h('button', { class: side, 'aria-pressed': 'false', onclick: () => { picked = p; draw(); } }, left ? [now, text] : [text, now]);
      cells[p] = { lab, now };
    } else {
      lab = h('span', { class: 'lab ' + side }, { '3V3': '3.3 V', '5V': '5 V', GND: 'Ground', ID: 'Add-on ID' }[p]);
      cls = p === 'GND' ? ' gnd' : p === 'ID' ? ' busy' : ' pow';
    }
    const dot = h('div', { class: 'dotpin' + cls + (i ? '' : ' sq'), 'aria-hidden': 'true' }, h('i', {}, n));
    if (cells[p]) cells[p].dot = dot;
    return left ? [lab, dot] : [dot, lab];
  }));

  el.append(h('header', {}, h('h1', {}, 'Pins'), h('p', { class: 'soft' }, 'The header as it looks with the SD card at the top. Pin 1 is the square one.')),
    h('div', { class: 'pinpage' }, grid, box));
  el.classList.add('wide');

  async function set(p, change) {
    const next = { mode: p.mode, pull: p.pull || 'none', high: p.high, ...change };
    const now = await api('POST', '/api/pins/' + p.bcm, next);
    all = all.map((x) => (x.bcm === p.bcm ? now : x));
    draw(true);
    ctx.refresh();
  }

  // Programs this pin starts, and a way to add one.
  function watchers(p) {
    const mine = progs.filter((x) => x.pin === p.bcm);
    const open = act(async (x) => { if (await editProgram(x)) loadProgs(); });
    return h('div', { class: 'watchers' }, mine.map((x) => h('p', {}, h('button', { class: 'text', onclick: () => open(x) }, x.name), ` runs when it goes ${x.edge}.`)),
      h('button', { onclick: () => open({ name: '', command: '', when: 'pin', pin: p.bcm, edge: p.pull === 'down' ? 'high' : 'low' }) }, mine.length ? 'Run another program' : 'Run a program when it changes'));
  }

  let drawn = '';
  function draw(force) {
    for (const p of all) {
      const c = cells[p.bcm];
      if (!c) continue;
      c.now.textContent = word(p);
      c.lab.setAttribute('aria-pressed', String(p.bcm === picked));
      c.dot.className = 'dotpin' + (p.mode === 'busy' ? ' busy' : p.mode ? ' used' + (p.high ? ' high' : '') : '');
    }
    const p = all.find((x) => x.bcm === picked);
    const key = JSON.stringify(p || null);
    if (key === drawn && !force) return;
    drawn = key;
    const at = document.activeElement, held = box.contains(at) ? [...box.querySelectorAll('button')].indexOf(at) : -1;
    if (!p) return fill(box, h('p', { class: 'soft' }, 'Pick a pin to read it or switch it.'));
    fill(box, h('h2', {}, `GPIO ${p.bcm}`), h('p', { class: 'soft' }, `Pin ${HEADER.indexOf(p.bcm) + 1} on the header`),
      p.mode === 'busy' ? h('p', { class: 'big' }, `In use by ${p.owner || 'the system'}`) : [
        seg('What the pin does', p.mode, [['', 'Not used'], ['in', 'Input'], ['out', 'Output']], (mode) => set(p, { mode, high: false })),
        p.mode && h('p', { class: 'big', 'aria-live': 'polite' }, volts(p)),
        p.mode === 'out' && seg('Level', p.high, [[true, 'On'], [false, 'Off']], (high) => set(p, { high })),
        p.mode === 'in' && [h('p', {}, h('b', {}, 'When nothing drives it')), seg('Pull', p.pull || 'none', [['none', 'Floating'], ['up', 'Pull up'], ['down', 'Pull down']], (pull) => set(p, { pull }))],
        p.mode === 'out' && h('p', { class: 'hint' }, 'Keyhole puts it back like this after a restart. In scripts: ', h('code', {}, `keyhole pin ${p.bcm} on`)),
        p.mode === 'in' && h('p', { class: 'hint' }, 'In scripts: ', h('code', {}, `keyhole pin ${p.bcm}`)),
        p.mode && watchers(p),
        !p.mode && h('p', { class: 'hint' }, 'Pins work at 3.3 volts. Putting 5 volts on one can destroy the board.')]);
    if (held >= 0) box.querySelectorAll('button')[held]?.focus();
  }

  const look = async () => {
    while (!stopped) {
      if (!document.hidden) {
        try { const r = await api('GET', '/api/pins'); if (!stopped) { all = r.pins || []; draw(); } } catch (e) {
          if (e.status) { fill(box, h('p', { class: 'badtext' }, e.message)); return; }
        }
      }
      await pause(all.some((p) => p.mode === 'in') ? 700 : 2500, 4000);
    }
  };
  draw();
  look();
  loadProgs();
  return { update(s) { ctx.status = s; }, destroy() { stopped = true; } };
}
