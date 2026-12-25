// A drawing of the actual board, to scale: one unit is a tenth of a
// millimetre and a Pi Zero is 65 x 30 mm. This is the closest thing Keyhole
// has to a screen, so what the drawing shows is what the board is doing.
import { h, svg, bytes, count, keyhole } from './ui.js';

export const HEADER = [ // physical pins 1 to 40: BCM number, or what it carries
  '3V3', '5V', 2, '5V', 3, 'GND', 4, 14, 'GND', 15, 17, 18, 27, 'GND', 22, 23, '3V3', 24, 10, 'GND',
  9, 25, 11, 8, 'GND', 7, 'ID', 'ID', 5, 'GND', 6, 12, 13, 'GND', 19, 16, 26, 20, 'GND', 21,
];
export const ROLE = { 2: 'SDA', 3: 'SCL', 4: '1-Wire', 14: 'TX', 15: 'RX', 10: 'MOSI', 9: 'MISO', 11: 'SCLK', 8: 'CE0', 7: 'CE1', 18: 'PWM', 12: 'PWM', 13: 'PWM', 19: 'PWM' };

const at = (i) => [83.7 + Math.floor(i / 2) * 25.4, i % 2 ? 22.3 : 47.7]; // index 0 is pin 1

function drawing(kind) {
  const r = (x, y, w, hh, cls, rx = 0) => svg('rect', { x, y, width: w, height: hh, rx, class: cls });
  const t = (x, y, s, cls = 'silk', size = 11, anchor = 'middle') => svg('text', { x, y, class: cls, 'font-size': size, 'text-anchor': anchor }, s);
  const radio = kind !== 'zero', two = kind === 'zero-2-w';
  const g = svg('g', { class: 'pcb' });
  g.append(r(0, 0, 650, 300, 'board', 30));
  // Copper under the green: a few runs from the chip to where they really go.
  g.append(svg('path', { class: 'trace', d:
    'M210 118h-32l-20 20h-30 M210 130h-28l-16 16h-38 M210 142h-24l-12 12h-46 M238 210v22l-14 14v8 M250 210v26l-10 10v8 M338 170h34l22 22v58 M338 182h26l18 18v50 ' +
    'M232 90V72l18-18 M252 90V76l24-24 M272 90V78l28-28 M292 90V76l30-30 M312 90V78l40-40 M338 104h30l54-50 M338 116h40l60-62 M338 128h50l74-74 M338 140h230l30-20h22 M338 152h236l26-14h22' }));
  for (const [x, y] of [[35, 35], [615, 35], [35, 265], [615, 265]]) {
    g.append(svg('circle', { cx: x, cy: y, r: 27, class: 'ring' }), svg('circle', { cx: x, cy: y, r: 14, class: 'hole' }));
  }
  g.append(svg('rect', { x: 71, y: 9.600, width: 508, height: 50.800, class: 'outline' }));
  const pads = HEADER.map((p, i) => {
    const [x, y] = at(i);
    const pad = svg('g', { class: 'pad', 'data-bcm': typeof p === 'number' ? p : null },
      i ? svg('circle', { cx: x, cy: y, r: 9.500 }) : r(x - 9.500, y - 9.500, 19, 19, ''), svg('circle', { cx: x, cy: y, r: 4.800, class: 'drill' }));
    return pad;
  });
  g.append(...pads);

  // microSD
  g.append(r(-24, 82, 60, 110, 'card', 4), r(4, 74, 116, 126, 'metal', 3), svg('path', { class: 'crease', d: 'M16 88h92M16 186h92M96 100v74' }));
  // The main chip. The Zero 2 W's is bigger.
  if (two) g.append(r(208, 88, 132, 124, 'chip', 3), svg('circle', { cx: 222, cy: 102, r: 4, class: 'dot' }), t(274, 148, 'RP3A0', 'etch', 17), t(274, 166, '4 CORES', 'etch', 9));
  else g.append(r(214, 90, 124, 120, 'chip', 3), svg('circle', { cx: 227, cy: 103, r: 4, class: 'dot' }), t(276, 148, 'BCM2835', 'etch', 15), t(276, 166, '512 MB', 'etch', 9));
  // Radio, under a shield on the 2 W, and the triangular antenna cut into the board.
  if (two) g.append(r(424, 92, 108, 96, 'metal', 3), svg('path', { class: 'crease', d: 'M432 100h92v80h-92z' }));
  else if (radio) g.append(r(448, 106, 52, 52, 'chip', 2), t(474, 136, 'WIFI', 'etch', 10));
  if (radio) g.append(svg('path', { class: 'antenna', d: 'M236 300l28-46h48l28 46z' }), svg('path', { class: 'feed', d: 'M288 254v-16' }));
  // Small parts.
  for (const [x, y] of [[368, 100], [368, 112], [384, 100], [384, 112], [560, 170], [560, 182], [576, 170], [156, 176], [156, 188], [170, 176], [184, 226], [196, 226], [356, 224], [356, 236]]) g.append(r(x, y, 9, 5, 'part'));
  g.append(r(380, 128, 26, 20, 'chip', 1), r(548, 196, 22, 22, 'chip', 1));
  // Bottom edge: mini HDMI, USB, power. Right edge: camera.
  g.append(r(68, 236, 112, 72, 'metal', 3), t(124, 228, 'MINI HDMI'),
    r(375, 250, 78, 57, 'metal', 3), t(414, 241, 'USB'), r(501, 250, 78, 57, 'metal', 3), t(540, 241, 'PWR IN'),
    r(626, 70, 26, 160, 'metal', 2), r(618, 74, 9, 152, 'latch', 2));
  const led = svg('rect', { x: 590, y: 222, width: 12, height: 8, rx: 1.500, class: 'led' });
  g.append(led, t(596, 216, 'ACT', 'silk', 8));
  g.append(t(410, 78, { zero: 'Pi Zero', 'zero-w': 'Pi Zero W', 'zero-2-w': 'Pi Zero 2 W' }[kind], 'silk', 15, 'start'));
  return { g, pads, led };
}

/** What the light on the real board is doing right now. */
function light(s) {
  if (s.settings.lightOff) return 'off';
  return s.net.wifi.hotspot === 'trouble' ? 'beat' : 'on';
}

/** The home page's board, with live labels pointing at the real parts. */
export function boardView(kind) {
  const { g, pads, led } = drawing(kind);
  const calls = svg('g', { class: 'calls' });
  const notes = {};
  // name: where on the board, where the label sits, which page it opens.
  // Lines leave the part straight, then bend once at 45 degrees.
  const make = (name, [px, py], [lx, ly], anchor, href) => {
    const a = svg('text', { x: lx, y: ly, 'text-anchor': anchor, class: 'c1' }), b = svg('text', { x: lx, y: ly + 21, 'text-anchor': anchor, class: 'c2' });
    const up = ly < 0, ey = up ? ly + 32 : ly - 22;
    const ex = anchor === 'middle' ? lx : anchor === 'start' ? lx + 12 : lx - 12;
    const bend = up ? ey + Math.abs(ex - px) : ey - Math.abs(ex - px);
    const link = svg('a', { href, class: 'call' }, svg('path', { d: `M${px} ${py}V${bend}L${ex} ${ey}` }), svg('circle', { cx: px, cy: py, r: 4.5 }), a, b);
    calls.append(link);
    notes[name] = (big, small, bad) => { a.textContent = big.length > 19 ? big.slice(0, 18) + '…' : big; b.textContent = small; link.classList.toggle('bad', !!bad); };
  };
  make('card', [40, 88], [-24, -86], 'start', '#/files');
  make('chip', [274.2, 104], [274.2, -86], 'middle', '#/system'); // passes between two pins
  make('pins', [566, 14], [620, -86], 'end', '#/pins');
  // A pin in use can be opened straight from the drawing.
  for (const p of pads) p.addEventListener('click', () => { if (p.dataset.bcm) location.hash = '#/pins/' + p.dataset.bcm; });
  if (kind !== 'zero') make('air', [288, 280], [230, 388], 'middle', '#/hotspot');
  make('usb', [414, 294], [436, 388], 'middle', '#/network');
  make('power', [540, 294], [610, 388], 'end', '#/system');

  const el = svg('svg', { class: 'boardview', role: 'group', 'aria-label': 'Your board' }, g, calls);
  const narrow = matchMedia('(max-width: 759px)');
  const fit = () => {
    el.setAttribute('viewBox', narrow.matches ? '-28 -6 684 320' : '-40 -112 730 532');
    calls.style.display = narrow.matches ? 'none' : '';
  };
  narrow.addEventListener('change', fit);
  fit();

  return {
    el,
    destroy: () => narrow.removeEventListener('change', fit),
    update(s, pins) {
      const { health: q, net } = s, w = net.wifi;
      led.setAttribute('class', 'led ' + light(s));
      if (pins) {
        for (const p of pads) {
          const x = p.dataset.bcm && pins.find((n) => n.bcm === +p.dataset.bcm);
          p.setAttribute('class', 'pad' + (x && x.mode && x.mode !== 'busy' ? (x.high ? ' used high' : ' used') : ''));
        }
      }
      notes.card(s.storage ? 'Storage trouble' : bytes(q.diskFree) + ' free', s.storage ? 'Running from memory' : 'of ' + bytes(q.diskTotal), s.storage || q.diskFree < 2e8);
      notes.pins(s.pins ? count(s.pins, 'pin') + ' in use' : 'No pins in use', '');
      notes.chip(q.temp ? Math.round(q.temp) + ' °C' : q.cpu + '% busy', q.hot ? 'Slowed down to cool off' : q.temp ? q.cpu + '% busy' : '', q.hot);
      const here = net.clients.filter((c) => c.via === 'wifi').length;
      notes.air?.({ on: s.settings.ssid, starting: 'Wi-Fi starting', trouble: 'Wi-Fi trouble', off: 'Wi-Fi off' }[w.hotspot] || 'Wi-Fi off',
        w.hotspot === 'on' ? (here ? count(here, 'device') + ' connected' : 'Nobody connected') : '', w.hotspot === 'trouble');
      notes.usb(net.usb.connected ? 'USB connected' : 'USB', net.usb.connected ? 'to a computer' : 'No computer');
      notes.power(q.weakPower ? 'Weak power' : 'Power', q.weakPower ? 'Try another supply' : q.hadWeak ? 'Dipped earlier' : 'Steady', q.weakPower);
    },
  };
}

/** A keyhole to look through, for signing in and setting up. */
export function peephole(kind) {
  const { g, led } = drawing(kind);
  led.setAttribute('class', 'led wait');
  const id = 'k' + Math.random().toString(36).slice(2, 7);
  return h('div', { class: 'peep', 'aria-hidden': 'true' },
    svg('svg', { viewBox: '18 0 64 104' },
      svg('defs', {}, svg('clipPath', { id }, svg('path', { d: keyhole() }))),
      svg('g', { 'clip-path': `url(#${id})` }, svg('rect', { x: 0, y: 0, width: 100, height: 104, class: 'inside' }), svg('g', { class: 'drift' }, svg('g', { transform: 'translate(-48 1) scale(.34)' }, g))),
      svg('path', { d: keyhole(), class: 'rim' })));
}
