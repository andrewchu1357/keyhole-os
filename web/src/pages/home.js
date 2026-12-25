import { h, fill, api, act } from '../ui.js';
import { dayChart, figure } from '../chart.js';
import { doing, isBusy, output } from './programs.js';
import { boardView } from '../board.js';

/** Things worth the owner's attention, most urgent first. */
function worries(s, refresh) {
  const { health: q, net, update: u } = s, w = net.wifi, out = [];
  const add = (text, ...more) => out.push(h('div', { class: 'notice' }, h('p', {}, text), more.length > 0 && h('div', { class: 'row' }, more)));
  const link = (to, text) => h('a', { href: '#/' + to }, text);
  if (s.storage) add(`${s.storage} Keyhole is running from memory, so nothing you change now will be kept. Try another SD card.`);
  if (q.weakPower) add("The board isn't getting enough power, which can damage the SD card. Try a different power supply or a shorter, thicker cable.");
  if (q.hot) add('The board is too hot and has slowed itself down. Give it some air.');
  if (!s.storage && q.diskFree < 2e8) add('Storage is almost full.', link('files', 'Look through files'));
  if (w.hotspot === 'trouble') add(w.hotspotNote || "Keyhole's Wi-Fi isn't working.", link('hotspot', 'Open Hotspot'));
  if (['not-found', 'wrong-password', 'failed', 'resting'].includes(w.home)) add(`Not connected to ${w.homeSsid}. ${w.homeNote}`, link('hotspot', 'Open Hotspot'));
  const t = s.tailnet;
  if (t.state === 'signin') add('Tailscale is waiting for you to sign in.', link('network', 'Open Network'));
  if (t.state === 'approval') add('Keyhole is waiting to be approved in your Tailscale network.', link('network', 'Open Network'));
  if (t.state === 'trouble') add(`Tailscale isn't working. ${t.note || ''}`, link('network', 'Open Network'));
  if (t.state === 'on' && t.expires && t.expires * 1000 - Date.now() < 7 * 864e5) add('Tailscale will want you to sign in again within a week.', link('network', 'Open Network'));
  if (s.usb.note) add(s.usb.note, link('network', 'Open Network'));
  if (u.trial) out.push(h('div', { class: 'notice good' }, h('p', {}, `Trying out version ${s.version}. It is kept once it has run well for a minute.`)));
  else if (u.last?.state === 'done' || u.last?.state === 'failed') {
    const good = u.last.state === 'done';
    out.push(h('div', { class: 'notice' + (good ? ' good' : '') },
      h('p', {}, good ? `Updated to version ${u.last.to}.` : `Version ${u.last.to} didn't start properly, so Keyhole went back to ${u.last.from}. Nothing was lost.`),
      h('div', { class: 'row' }, h('button', { class: 'text', onclick: act(async () => { await api('POST', '/api/system/update/seen', {}); refresh(); }) }, 'OK'))));
  }
  return out;
}

export default function home(el, ctx) {
  const view = boardView(ctx.board.kind);
  const notices = h('div', { class: 'worries' });
  const reach = h('dl', { class: 'facts' });
  const temp = dayChart('Temperature', ' °C', { floor: 20, ceiling: 80, height: 104 }), cpu = dayChart('Processor', '%', { height: 104 });
  const soon = h('p', { class: 'soft' }, 'The first readings appear within a minute.');
  const progs = h('ul', { class: 'list' });
  const values = h('ul', { class: 'list values' }), sensed = h('section', { class: 'sensed', hidden: true }, h('h2', {}, h('a', { href: '#/sensors' }, 'Sensors')), values);
  const measure = async () => {
    try {
      const all = (await api('GET', '/api/sensors')).readings.filter((r) => !r.hidden && !r.old);
      if (stopped) return;
      sensed.hidden = !all.length;
      fill(values, all.slice(0, 6).map((r) => h('li', {}, h('span', { class: 'grow name' }, r.name), h('b', {}, figure(r.value, r.unit)))));
    } catch { /* the frame reports it */ }
  };
  let shown = '', polled = 0;
  const programs = async () => {
    try {
      const { items } = await api('GET', '/api/programs');
      const key = JSON.stringify(items.map((p) => [p.id, p.name, isBusy(p), p.stopping, doing(p)]));
      if (stopped || key === shown) return;
      shown = key;
      const i = [...progs.querySelectorAll('button')].indexOf(document.activeElement);
      fill(progs, items.slice(0, 6).map((p) => { const [cls, text] = doing(p), busy = isBusy(p); return h('li', {}, h('button', { class: 'pick', onclick: () => output(p) }, h('span', { class: 'grow' }, h('b', { class: 'name' }, p.name), h('small', {}, h('span', { class: 'state ' + cls }, text)))),
        h('button', { class: 'small', disabled: p.stopping, 'aria-label': `${busy ? 'Stop' : 'Start'} ${p.name}`, onclick: act(async () => { await api('POST', `/api/programs/${p.id}/${busy ? 'stop' : 'start'}`, {}); await programs(); ctx.refresh(); }) }, busy ? 'Stop' : 'Start')); }),
      !items.length && h('li', {}, h('p', { class: 'soft' }, 'None yet. Keyhole can keep a script running, or run one at set times or at the press of a button. ', h('a', { href: '#/programs' }, 'Add one'))));
      if (i >= 0) progs.querySelectorAll('button')[i]?.focus();
    } catch { /* the frame reports it */ }
  };
  const day = async () => { try { const d = await api('GET', '/api/history'); if (stopped) return; soon.hidden = d.cpu.length > 0; temp.set(d.temp.some((x) => x > 0) ? d.temp : []); cpu.set(d.cpu); } catch { /* the frame reports it */ } };
  el.append(
    h('header', {}, h('h1', {}, ctx.board.model.replace(/ Rev.*/, ''))), notices,
    h('div', { class: 'boardwrap' }, view.el),
    h('div', { class: 'panels below' },
      h('section', { class: 'day' }, h('h2', {}, h('a', { href: '#/system' }, 'Today')), temp.el, cpu.el, soon),
      sensed,
      h('section', { class: 'progs' }, h('h2', {}, h('a', { href: '#/programs' }, 'Programs')), progs),
      h('section', { class: 'reach' }, h('h2', {}, 'Where to find this page'), reach)));
  let pins = null, said = '', stopped = false;
  const look = async () => {
    try { pins = (await api('GET', '/api/pins')).pins; if (!stopped) view.update(ctx.status, pins); } catch { /* the frame reports it */ }
  };
  look();
  const a = (host) => h('a', { href: `http://${host}/` }, host);
  return {
    update(s) {
      ctx.status = s;
      view.update(s, pins);
      if (s.pins) look();
      programs();
      if (s.sensors.fresh || !sensed.hidden) measure();
      if (Date.now() - polled > 55000 || !soon.hidden) { polled = Date.now(); day(); }
      const list = worries(s, ctx.refresh), now = list.map((n) => n.textContent).join();
      if (now !== said) { said = now; fill(notices, list); }
      const w = s.net.wifi, rows = [];
      if (w.hotspot === 'on') rows.push([`On Wi-Fi “${s.settings.ssid}”`, [a(s.host), ' or ', a(w.address)]]);
      if (s.net.usb.present) rows.push(['Through a USB cable', [a(s.host), ' or ', a(s.net.usb.address)]]);
      if (w.home === 'joined') rows.push([`On “${w.homeSsid}”`, s.settings.allowLAN ? [a(s.host), ' or ', a(w.homeIp)] : ['Turned off. ', h('a', { href: '#/network' }, 'Change')]]);
      if (s.tailnet.state === 'on') rows.push(['Over Tailscale', [a(s.tailnet.host || s.tailnet.address)]]);
      const key = JSON.stringify([s.tailnet.host, rows.map((r) => r[0]), s.host, s.settings.allowLAN, w.homeIp]);
      if (reach.dataset.key !== key) { reach.dataset.key = key; fill(reach, rows.map(([k, v]) => [h('dt', {}, k), h('dd', {}, v)])); }
    },
    destroy() { stopped = true; view.destroy(); temp.destroy(); cpu.destroy(); },
  };
}
