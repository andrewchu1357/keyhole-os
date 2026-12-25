import { h, fill, api, act, field, toggle, toast, dialog, confirm, prompt, bars, icon, count, drawer, ago } from '../ui.js';
import { countries } from '../places.js';
import { wifiCode } from '../qr.js';

/**
 * Pick a nearby network and type its password. Used here and during setup.
 * Read .choice for what was picked: null, or { ssid, open, password }.
 */
export function networkPicker(first, { scan, chosen, onchange }) {
  let nets = first || [], id = chosen ? (nets.some((n) => n.ssid === chosen.ssid) ? chosen.ssid : 0) : null; // 0 is "another network"
  const list = h('ul', { class: 'list nets', role: 'radiogroup', 'aria-label': 'Networks nearby' });
  const again = h('button', { type: 'button', class: 'text', onclick: act(async () => { nets = (await scan()).networks || []; draw(); }) }, 'Look again');
  const other = field('Network name', { maxlength: 32, value: id === 0 ? chosen.ssid : '', autocomplete: 'off', oninput: () => onchange?.() });
  const pw = field('Password', { type: 'password', value: chosen?.password || '', autocomplete: 'off', maxlength: 64 });
  const net = () => nets.find((n) => n.ssid === id);
  const draw = () => {
    if (id && !net()) nets = [{ ssid: id, signal: -90, lock: pw.value ? 'password' : 'open' }, ...nets]; // keep what was picked, even if it has gone quiet
    const row = (key, n, ...kids) => h('li', {}, h('button', { type: 'button', class: 'pick', role: 'radio', 'aria-checked': String(id === key), disabled: n?.lock === 'unsupported', onclick: () => {
      if (id !== key) pw.value = '';
      id = key;
      pw.fail(''); other.fail('');
      draw();
      if (key === 0) other.input.focus(); else if (n.lock !== 'open') pw.input.focus(); else list.querySelector('[aria-checked=true]').focus();
      onchange?.();
    } }, kids, h('span', { class: 'tick', 'aria-hidden': 'true' }, '✓')), id === key && [key === 0 && other, n?.lock !== 'open' && pw]);
    fill(list, nets.map((n) => row(n.ssid, n, bars(n.signal), h('span', { class: 'grow name' }, n.ssid, n.lock === 'unsupported' && h('small', {}, "Needs a username, which Keyhole can't use")), n.lock !== 'open' && icon('lock'))),
      row(0, null, h('span', { class: 'grow' }, nets.length ? 'Another network' : 'Type a network name')));
  };
  draw();
  const el = h('div', {}, h('div', { class: 'near' }, h('p', { class: 'hint' }, "Keyhole's radio only sees 2.4 GHz networks."), again), list);
  Object.defineProperty(el, 'choice', { get: () => {
    if (id === null) return null;
    const open = net()?.lock === 'open';
    return { ssid: id === 0 ? other.value : id, open, password: open ? '' : pw.value };
  } });
  el.fail = (e) => (/name/i.test(e) && id === 0 ? other : pw).fail(e);
  /** Complain about anything missing. True if it can be used. */
  el.check = () => {
    const c = el.choice;
    if (!c.ssid) { other.fail('Type the network name.'); return false; }
    if (!c.open && c.password.length < 8 && !(id === 0 && !c.password)) { pw.fail(c.password ? 'Wi-Fi passwords have at least 8 characters.' : 'Type the password for this network.'); return false; }
    return true;
  };
  if (!nets.length) again.click();
  return el;
}

const states = { on: ['on', 'On'], starting: ['busy', 'Starting'], trouble: ['bad', 'Not working'], off: ['', 'Off'] };
const homes = { joined: ['on', 'Connected'], joining: ['busy', 'Connecting'], 'not-found': ['bad', 'Not found'], 'wrong-password': ['bad', 'Wrong password'], failed: ['bad', "Couldn't connect"], resting: ['busy', 'Waiting before trying again'] };
const state = ([cls, text], more) => h('p', {}, h('span', { class: 'state ' + cls }, text + (more || '')));

/** The devices using Keyhole's networks. */
export const devices = (clients, ctx) => (clients.length ? h('ul', { class: 'list' }, clients.map((c) => h('li', {},
  c.via === 'wifi' && c.signal ? bars(c.signal) : null,
  h('div', { class: 'grow' }, h('span', { class: 'name' }, c.name || 'Unnamed device'), h('small', {}, `${c.ip}, ${c.via === 'usb' ? 'USB cable' : 'Wi-Fi'}, ${c.mac}`)),
  h('button', { class: 'quiet small', 'aria-label': `Rename ${c.name || 'the unnamed device'}`, onclick: act(async () => { if (await prompt('Name this device', 'Name', c.name, 'Save', (name) => api('POST', '/api/devices', { mac: c.mac, name }))) ctx.refresh(); }) }, 'Rename')))) : h('p', { class: 'soft' }, 'Nothing is connected right now.'));
export const devicesKey = (clients) => clients.map((c) => [c.name, c.ip, c.via, Math.round(c.signal / 8)]);

export default function hotspot(el, ctx) {
  const onHotspot = () => ctx.status.net.clients.length > 0;
  const chain = h('ol', { class: 'panel chain', 'aria-label': 'How the internet gets to your devices' });
  const own = h('div', {}), home = h('div', {}), who = h('div', {});
  const share = toggle('Share the internet', ctx.status.settings.shareInternet, async (on) => { await api('POST', '/api/network/options', { shareInternet: on }); ctx.refresh(); },
    "Devices on Keyhole's own network go online through this one.");

  const ads = blocking(ctx);

  el.append(h('header', {}, h('h1', {}, 'Hotspot'), h('p', { class: 'soft' }, 'Connect Keyhole to a Wi-Fi network, and it passes the internet on through a network of its own.')),
    chain, h('div', { class: 'panels' },
      h('section', {}, h('h2', {}, 'Network to connect to'), home, share),
      h('section', {}, h('h2', {}, "Keyhole's own network"), own),
      ads.el,
      h('section', {}, h('h2', {}, 'Connected to Keyhole'), who)));

  const showCode = act(async () => {
    const { ssid, password } = await api('GET', '/api/network/hotspot');
    await dialog(`Join “${ssid}”`, (close) => [h('p', { class: 'soft' }, "Point a phone's camera at this and it offers to join."), wifiCode(ssid, password),
      h('dl', { class: 'facts' }, h('dt', {}, 'Password'), h('dd', {}, h('code', {}, password))),
      h('div', { class: 'row end' }, h('button', { class: 'main', onclick: () => close() }, 'Close'))]);
  });

  const editHotspot = act(async () => {
    const cur = await api('GET', '/api/network/hotspot');
    const country = ctx.status.settings.country;
    const done = await dialog("Keyhole's own network", (close) => {
      const ssid = field('Network name', { value: cur.ssid, maxlength: 32 });
      const pw = field('Password', { type: 'password', value: cur.password, autocomplete: 'off' }, 'At least 8 characters.');
      const top = ['US', 'CA', 'TW', 'MX'].includes(country) ? 11 : 13;
      const ch = field('Channel', { value: String(cur.channel), options: [['0', 'Automatic'], ...Array.from({ length: top }, (_, i) => [String(i + 1), String(i + 1)])] }, 'Automatic picks the quietest one. While Keyhole is connected to another network, it has to use the same channel.');
      const where = field('Country', { value: country, options: countries(country) });
      return h('form', { onsubmit: act(async () => {
        try { await api('POST', '/api/network/hotspot', { ssid: ssid.value, password: pw.value, channel: +ch.value, country: where.value }); } catch (e) {
          if (e.status !== 400) throw e;
          (/password/i.test(e.message) ? pw : /channel/i.test(e.message) ? ch : /country/i.test(e.message) ? where : ssid).fail(e.message);
          return;
        }
        close({ ssid: ssid.value, same: ssid.value === cur.ssid && pw.value === cur.password });
      }) }, ssid, pw, ch, where,
        h('p', { class: 'soft' }, 'Saving restarts the Wi-Fi, so everything connected to it drops off for a few seconds.'),
        h('div', { class: 'row end' }, h('button', { type: 'button', class: 'quiet', onclick: () => close() }, 'Cancel'), h('button', { class: 'main' }, 'Save')));
    });
    if (!done) return;
    if (onHotspot()) ctx.waitFor('Restarting the Wi-Fi', done.same ? 'This page comes back by itself.' : `Join “${done.ssid}” with its new password. This page comes back once you're on it.`);
    else ctx.refresh();
  });

  /** The form for the other network's name and password, on the page or in a dialog. */
  const joinForm = (done, cancel) => {
    const go = h('button', { class: 'main', disabled: true }, 'Connect');
    const picker = networkPicker(ctx.status.net.wifi.networks, { scan: () => api('POST', '/api/network/scan', {}, { timeout: 30000 }), onchange: () => { go.disabled = false; } });
    return h('form', { onsubmit: act(async () => {
      if (!picker.check()) return;
      const { ssid, password } = picker.choice;
      try { await api('POST', '/api/network/home', { ssid, password }, { timeout: 30000 }); } catch (e) {
        if (e.status !== 400) throw e;
        return picker.fail(e.message);
      }
      done();
      toast('Connecting. This can take half a minute.');
      ctx.refresh();
    }) }, picker, h('p', { class: 'soft' }, "The board has one radio, so its own network may blink off for a few seconds while it moves to the other one's channel. Your devices rejoin by themselves."),
      h('div', { class: 'row' + (cancel ? ' end' : '') }, cancel && h('button', { type: 'button', class: 'quiet', onclick: cancel }, 'Cancel'), go));
  };
  const editHome = () => dialog('Connect to a network', (close) => joinForm(() => close(), () => close()));

  const forget = act(async () => {
    if (!await confirm('Forget this network?', `Keyhole will leave “${ctx.status.net.wifi.homeSsid}” and stop sharing its internet. Its own network stays on.`, 'Forget it')) return;
    await api('DELETE', '/api/network/home');
    ctx.refresh();
  });

  const draw = drawer();
  const stop = (name, line, cls, ...more) => h('li', { class: cls }, h('i', { 'aria-hidden': 'true' }), h('b', { class: 'name' }, name), h('span', {}, line), more);

  return {
    update(s) {
      ctx.status = s;
      const w = s.net.wifi, set = s.settings, good = w.home === 'joined', up = w.hotspot === 'on';
      const [cls, word] = homes[w.home] || homes.joining, here = s.net.clients.filter((c) => c.via === 'wifi').length;
      const flows = good && s.net.online && set.shareInternet;
      draw(chain, [set, w.home, w.homeSsid, w.hotspot, s.net.online, here], () => [
        set.home ? stop(w.homeSsid, good ? (s.net.online ? 'Connected' : 'Connected, but it has no internet') : word, good ? (s.net.online ? 'on' : 'bad') : cls) : stop('No network yet', 'Pick one below', ''),
        stop('This Keyhole', good && !set.shareInternet ? 'Not sharing the internet' : 'Joins and broadcasts', (up ? 'on' : 'bad') + (good ? ' in' : '')),
        stop(set.ssid, up ? (here ? count(here, 'device') + ' connected' : 'On, nobody connected') : (states[w.hotspot] || states.off)[1], (up ? 'on' : (states[w.hotspot] || states.off)[0]) + (flows && up ? ' in' : ''))]);
      draw(own, [w.hotspot, w.hotspotNote, w.channel, set.ssid], () => [
        state(states[w.hotspot] || states.off, up && ` as “${set.ssid}”, channel ${w.channel}`),
        w.hotspotNote ? h('p', { class: w.hotspot === 'trouble' ? 'badtext' : 'soft' }, w.hotspotNote) : h('p', { class: 'soft' }, 'Always on, whether or not the other network can be reached.'),
        h('div', { class: 'row' }, h('button', { onclick: editHotspot }, 'Change name or password'), up && h('button', { onclick: showCode }, 'Show a QR code'))]);
      draw(home, set.home ? [w.home, w.homeNote, w.homeSsid, w.homeIp, good && Math.round(w.homeSignal / 6), s.net.online] : [], () => (set.home ? [
        h('p', { class: 'row' }, h('span', { class: 'state ' + cls }, `${word}${good ? ' to' : ':'} “${w.homeSsid}”`), good && bars(w.homeSignal)),
        good && h('p', { class: 'soft' }, `Its address there is ${w.homeIp}.`, !s.net.online && ' That network has no internet right now.'),
        !good && w.homeNote && h('p', { class: w.home === 'joining' ? 'soft' : 'badtext' }, w.homeNote),
        h('div', { class: 'row' }, h('button', { onclick: editHome }, w.home === 'wrong-password' ? 'Type the password again' : 'Change'), h('button', { class: 'quiet', onclick: forget }, 'Forget')),
      ] : joinForm(() => {})));
      share.hidden = !set.home;
      share.set(set.shareInternet);
      draw(who, devicesKey(s.net.clients), () => devices(s.net.clients, ctx));
      ads.update(s);
    },
    destroy() { ads.destroy(); },
  };
}

/** Refusing to look up the names of advertisers. */
function blocking(ctx) {
  const box = h('div', {}), draw = drawer();
  let d = null, stopped = false;
  const save = async (q) => { await api('POST', '/api/network/blocking', q); await load(); ctx.refresh(); };
  const sw = toggle('Block ads and trackers', ctx.status.blocking.on, (on) => save({ on }), "For everything connected to Keyhole. Ads that come from the same place as the page itself still show, as on YouTube.");
  const names = (key, title, hint) => act(async () => {
    await dialog(title, (close) => {
      const f = field('One on each line', { type: 'area', rows: 7, value: d[key].join('\n') }, hint);
      return h('form', { onsubmit: act(async () => {
        try { await save({ [key]: f.value.split(/[\s,]+/).filter(Boolean) }); close(); } catch (e) { if (e.status !== 400) throw e; f.fail(e.message); }
      }) }, f, h('div', { class: 'row end' }, h('button', { type: 'button', class: 'quiet', onclick: () => close() }, 'Cancel'), h('button', { class: 'main' }, 'Save')));
    });
  });
  const allow = names('allow', 'Never block these', 'Such as example.com. Everything under it is let through too.');
  const block = names('block', 'Always block these', 'Such as example.com. Everything under it is blocked too.');
  async function load() {
    let q;
    try { q = await api('GET', '/api/network/blocking'); } catch { return; }
    if (stopped) return;
    d = q;
    const s = q.status;
    sw.set(s.on);
    draw(box, [s, q.lately.map((x) => [x.name, x.count]), q.allow, q.block, ctx.status.net.online], () => s.on && [
      s.names > 0 ? h('p', { class: 'after' }, `${s.blocked.toLocaleString()} of ${s.asked.toLocaleString()} lookups blocked${s.asked ? ` (${Math.round(100 * s.blocked / s.asked)}%)` : ''}.`)
        : h('p', { class: 'after' }, h('span', { class: 'state busy' }, s.busy ? 'Fetching the list' : ctx.status.net.online ? 'Fetching the list soon' : 'Waiting for the internet to fetch the list')),
      s.trouble && h('p', { class: 'badtext' }, s.trouble),
      s.names > 0 && h('p', { class: 'hint' }, `The list has ${s.names.toLocaleString()} names, fetched ${ago(s.fetched)} ago. It is renewed every week.`),
      q.lately.length > 0 && h('details', { class: 'after' }, h('summary', {}, 'Blocked lately'), h('ul', { class: 'list lately' }, q.lately.slice(0, 30).map((x) => h('li', {}, h('span', { class: 'grow name' }, x.name, h('small', {}, `${count(x.count, 'time')}, last ${ago(x.at)} ago`)),
        h('button', { class: 'small', 'aria-label': `Allow ${x.name}`, onclick: act(() => save({ allow: [...q.allow, x.name] })) }, 'Allow'))))),
      h('div', { class: 'row' }, h('button', { onclick: allow }, q.allow.length ? `Never blocked (${q.allow.length})` : 'Never block…'), h('button', { onclick: block }, q.block.length ? `Always blocked (${q.block.length})` : 'Always block…'))]);
  }
  load();
  return { el: h('section', {}, h('h2', {}, 'Ads and trackers'), sw, box), update() { load(); }, destroy() { stopped = true; } };
}
