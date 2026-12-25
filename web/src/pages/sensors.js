import { h, fill, api, act, field, toggle, toast, dialog, confirm, prompt, choice, more, drawer, ago } from '../ui.js';
import { trace, figure } from '../chart.js';
import { HEADER } from '../board.js';
import { editProgram, whenWords } from './programs.js';

const pinName = (n) => `GPIO ${n} (pin ${HEADER.indexOf(n) + 1})`;

/** One reading up close: its chart, and what can be done with it. */
async function look(r, ctx, changed) {
  let long = false, going = true, name = r.name;
  const big = h('p', { class: 'big' }), chart = trace(r.unit, { height: 220, axes: true }), seg = h('div', {}), none = h('p', { class: 'soft', hidden: true }, 'Nothing was recorded in this time.');
  const load = async () => {
    try {
      const d = await api('GET', `/api/readings/${encodeURIComponent(r.id)}${long ? '?days=31' : ''}`);
      const v = long ? d.month.map((x) => x && x[1]) : d.day;
      none.hidden = v.some((x) => x != null);
      chart.set(v, { step: long ? 60 : 1, band: long && d.month.map((x) => x && [x[0], x[2]]) });
    } catch (e) { if (e.status) { toast(e.message, true); going = false; } }
  };
  const pick = () => fill(seg, choice('Time shown', long, [[false, 'Last day'], [true, 'Last month']], (v) => { long = v; pick(); return load(); }));
  const now = async () => {
    const x = (await api('GET', '/api/sensors')).readings.find((x) => x.id === r.id);
    if (x) { r = x; big.textContent = figure(x.value, x.unit); }
  };
  pick();
  big.textContent = figure(r.value, r.unit);
  const t = setInterval(() => { if (!document.hidden) { now().catch(() => {}); if (!long) load(); } }, 10000);
  load();
  await dialog(name, (close) => [
    h('p', { class: 'soft' }, r.old ? `${r.source}. Nothing new for ${ago(r.at)}.` : r.source), big, seg, h('div', { class: 'tracebox' }, chart.el, none),
    h('div', { class: 'row' },
      h('button', { onclick: act(async () => { const { url } = await api('GET', '/api/notify'); close(); if (await editProgram({ name: '', command: url ? `keyhole notify "${r.name.replaceAll('"', '')} is $KEYHOLE_READING ${r.unit}"` : '', when: 'reading', reading: r.id, edge: 'above', limit: Math.round(r.value + 5) })) location.hash = '#/programs'; }) }, 'Run a program at a limit'),
      h('a', { class: 'button', href: `/api/readings/${encodeURIComponent(r.id)}/file`, download: '' }, 'Download as a table'),
      h('button', { onclick: act(async () => {
        const n = await prompt('Rename this reading', 'Name', r.name, 'Rename', (v) => api('POST', `/api/readings/${encodeURIComponent(r.id)}`, { name: v }));
        if (n) { close(); changed(); }
      }) }, 'Rename'),
      h('button', { class: 'quiet', onclick: act(async () => { await api('POST', `/api/readings/${encodeURIComponent(r.id)}`, { hidden: !r.hidden }); close(); changed(); }) }, r.hidden ? 'Show it on the page' : 'Hide'),
      h('button', { class: 'quiet', onclick: act(async () => {
        if (!await confirm(`Forget ${r.name}?`, 'Its history is deleted. If the sensor is still there, it starts again from nothing.', 'Forget it', { danger: true })) return;
        await api('DELETE', `/api/readings/${encodeURIComponent(r.id)}`);
        close();
        changed();
      }) }, 'Forget')),
    h('div', { class: 'row end' }, h('button', { onclick: () => close() }, 'Close'))], { wide: true });
  clearInterval(t);
  chart.destroy();
}

const links = { off: ['', 'Off'], connecting: ['busy', 'Connecting'], on: ['on', 'Connected'], trouble: ['bad', "Can't connect"] };

export default function sensors(el, ctx) {
  const tiles = h('div', { class: 'readings' }), hidden = h('div', {}), found = h('div', {}), probes = h('div', {}), mqtt = h('div', {});
  const save = async (change) => { await api('POST', '/api/sensors', change); setTimeout(load, 1500); await load(); };
  const i2c = toggle('I2C sensors', false, (on) => save({ i2c: on }), 'On GPIO 2 and 3 (pins 3 and 5). Temperature, humidity, pressure, light, CO2, voltage and current.');
  const wire = toggle('1-Wire sensors', false, (on) => save({ oneWire: on }), 'On GPIO 4 (pin 7), like the DS18B20 thermometer. They need a 4.7 kΩ resistor between that pin and 3.3 V.');
  el.classList.add('wide');
  el.append(h('header', {}, h('h1', {}, 'Sensors'), h('p', { class: 'soft' }, 'What is being measured, by sensors on the pins and by your own programs. Keyhole keeps a month of it.')),
    tiles, hidden, h('div', { class: 'panels' },
      h('section', {}, h('h2', {}, 'Sensors on the pins'), i2c, wire, probes, found),
      h('section', {}, h('h2', {}, 'From your programs'),
        h('p', { class: 'soft' }, 'Anything a script can work out can be charted here too. Use this line in it, or try it in the Terminal:'),
        h('pre', { class: 'log' }, 'keyhole log "Water tank" 73 %'),
        h('p', { class: 'hint after' }, 'And ', h('code', {}, 'keyhole read "Water tank"'), ' gives the number back.')),
      h('section', {}, h('h2', {}, 'Pass readings on'), mqtt)));

  const draw = drawer(), lines = {};
  let d = null, stopped = false, sparked = 0;

  const spark = async () => {
    try {
      const day = await api('GET', '/api/sensors/day');
      sparked = Date.now();
      for (const [id, l] of Object.entries(lines)) l.set(day[id] || [], { step: 15 });
    } catch { /* the frame reports it */ }
  };

  const tile = (r) => {
    lines[r.id] ||= trace(r.unit, { height: 54 });
    return h('button', { class: 'reading' + (r.old ? ' old' : ''), onclick: () => look(r, ctx, load) },
      h('span', { class: 'name' }, r.name), h('b', {}, figure(r.value, r.unit)), lines[r.id].el, h('small', {}, r.old ? `Nothing new for ${ago(r.at)}` : r.source));
  };

  const addProbe = act(async () => {
    const free = HEADER.filter((n) => typeof n === 'number' && n !== 2 && n !== 3 && n !== 4 && !d.probes.some((p) => p.pin === n)).sort((a, b) => a - b);
    await dialog('Add a DHT sensor', (close) => {
      const kind = field('Which one', { options: [['dht22', 'DHT22 or AM2302 (white)'], ['dht11', 'DHT11 (blue)']], value: 'dht22' });
      const pin = field('Its data wire is on', { options: free.map((n) => [String(n), pinName(n)]), value: '17' });
      return h('form', { onsubmit: act(async () => {
        try { await save({ probes: [...d.probes, { pin: +pin.value, kind: kind.value }] }); close(); } catch (e) { if (e.status !== 400) throw e; pin.fail(e.message); }
      }) }, kind, pin, h('p', { class: 'hint' }, 'Bare sensors with four legs need a 10 kΩ resistor between the data wire and 3.3 V. The ones on a small board have it already.'),
      h('div', { class: 'row end' }, h('button', { type: 'button', class: 'quiet', onclick: () => close() }, 'Cancel'), h('button', { class: 'main' }, 'Add')));
    });
  });

  const setMQTT = act(async () => {
    const m = d.mqtt;
    await dialog('Send readings to an MQTT broker', (close) => {
      const host = field('Broker', { value: m.host, autocomplete: 'off', placeholder: '192.168.1.20' }, 'Its address. Use 127.0.0.1 for the Mosquitto app on this Keyhole.');
      const port = field('Port', { value: String(m.port || 1883), inputmode: 'numeric' }, '1883 is usual. 8883 is for encrypted connections.');
      const user = field('User name', { value: m.user, autocomplete: 'off' }, 'Leave empty if it needs none.');
      const pw = field('Password', { type: 'password', autocomplete: 'off', placeholder: m.hasPassword ? 'Unchanged' : '' });
      const topic = field('Start topics with', { value: m.topic || 'keyhole', autocomplete: 'off' });
      return h('form', { onsubmit: act(async () => {
        try {
          await api('POST', '/api/sensors/mqtt', { on: true, host: host.value.trim(), port: +port.value || 0, user: user.value, topic: topic.value.trim(), ...(pw.value || !user.value ? { password: pw.value } : {}) });
          close();
          setTimeout(load, 1500);
          load();
        } catch (e) { if (e.status !== 400) throw e; (/port/i.test(e.message) ? port : /topic/i.test(e.message) ? topic : host).fail(e.message); }
      }) }, host, h('div', { class: 'pair' }, user, pw), h('div', { class: 'pair' }, port, topic),
      h('p', { class: 'hint' }, 'Home Assistant finds the readings and pins by itself, and can switch pins that are outputs.'),
      h('div', { class: 'row end' }, h('button', { type: 'button', class: 'quiet', onclick: () => close() }, 'Cancel'), h('button', { class: 'main' }, 'Save')));
    });
  });

  async function load() {
    let q;
    try { q = await api('GET', '/api/sensors'); } catch (e) { if (e.status) toast(e.message, true); return; }
    if (stopped) return;
    d = q;
    i2c.set(q.i2c); wire.set(q.oneWire);
    const seen = q.readings.filter((r) => !r.hidden), away = q.readings.filter((r) => r.hidden);
    draw(tiles, seen.map((r) => [r.id, r.name, r.value, r.old && ago(r.at), r.source]), () => (seen.length ? seen.map(tile) : h('div', { class: 'panel empty' }, h('h2', {}, 'Nothing is being measured yet'),
      h('p', {}, 'Wire a sensor to the pins and switch its kind on below. Keyhole finds it by itself and starts a chart. A script can add its own numbers too.'))));
    if (seen.some((r) => !lines[r.id]?.filled) || Date.now() - sparked > 60000) spark().then(() => seen.forEach((r) => { if (lines[r.id]) lines[r.id].filled = true; }));
    draw(hidden, away.map((r) => [r.id, r.name]), () => (away.length ? h('p', { class: 'soft hiddenones' }, 'Hidden: ', away.map((r, i) => [i > 0 && ', ', h('button', { class: 'text', onclick: () => look(r, ctx, load) }, r.name)])) : null));
    draw(probes, q.probes, () => [h('ul', { class: 'list probes' }, q.probes.map((p) => h('li', {}, h('span', { class: 'grow' }, `${p.kind.toUpperCase()} on ${pinName(p.pin)}`),
      h('button', { class: 'small', onclick: act(() => save({ probes: q.probes.filter((x) => x !== p) })) }, 'Remove')))),
    h('div', { class: 'row' }, h('button', { onclick: addProbe }, 'Add a DHT11 or DHT22'), h('button', { class: 'quiet', onclick: act(async () => { await api('POST', '/api/sensors/look', {}); setTimeout(load, 1500); toast('Looking for sensors.'); }) }, 'Look again'))]);
    const on = q.i2c || q.oneWire || q.probes.length > 0;
    draw(found, [on, q.devices, q.trouble], () => on && [Object.values(q.trouble).map((t) => h('p', { class: 'badtext after' }, t)),
      q.devices.length ? h('ul', { class: 'list after' }, q.devices.map((x) => h('li', {}, h('span', { class: 'grow' }, h('span', { class: 'state ' + (x.error ? 'bad' : 'on') }, x.name), h('small', {}, x.error || x.where)))))
        : !Object.keys(q.trouble).length && h('p', { class: 'soft after' }, 'No sensor has answered yet. Check that it has 3.3 V and ground, and that its data wires are on the right pins.')]);
    const m = q.mqtt, [cls, text] = links[m.state] || links.off;
    draw(mqtt, m, () => (m.on ? [h('p', {}, h('span', { class: 'state ' + cls }, `${text}${m.state === 'on' ? ' to' : ':'} ${m.host}`)), m.note && h('p', { class: 'badtext' }, m.note),
      h('p', { class: 'soft' }, 'Topics begin with ', h('code', {}, `${m.topic || 'keyhole'}/${ctx.status.host.replace(/\.local$/, '')}/`)),
      h('div', { class: 'row' }, h('button', { onclick: setMQTT }, 'Change'), h('button', { class: 'quiet', onclick: act(async () => { await api('POST', '/api/sensors/mqtt', { on: false, host: m.host, port: m.port, user: m.user, topic: m.topic }); load(); }) }, 'Stop sending'))]
      : [h('p', { class: 'soft' }, 'Send every reading, and the state of the pins, to an MQTT broker. Smart home programs such as Home Assistant can use them from there.'),
        h('div', { class: 'row' }, h('button', { onclick: setMQTT }, 'Set it up'))]));
  }
  load();
  return { update(s) { ctx.status = s; load(); }, destroy() { stopped = true; Object.values(lines).forEach((l) => l.destroy()); } };
}
