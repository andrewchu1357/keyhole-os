// The first visit: name it, choose passwords, optionally go online.
import { h, fill, api, act, field, useTag, toast } from './ui.js';
import { peephole } from './board.js';
import { colours } from './colours.js';
import { countries, guessCountry } from './places.js';
import { networkPicker } from './pages/hotspot.js';
import { waitFor, zone } from './app.js';
import { wifiCode } from './qr.js';

const slug = (s) => s.toLowerCase().replace(/['’]/g, '').replace(/[^a-z0-9]+/g, '-').slice(0, 40).replace(/^-+|-+$/g, '') || 'keyhole';
const size = (s) => new TextEncoder().encode(s).length;

export default function setup(root, hello) {
  const radio = hello.wifi.present;
  const a = { name: hello.name, tag: hello.tag, ssid: '', wifiPassword: '', ownerPassword: '', country: hello.country || guessCountry(), home: null, tailnet: null };
  let nets = hello.wifi.networks || [];
  const step = h('div', { class: 'step' });
  fill(root, h('div', { class: 'door' }, h('div', { class: 'plate' }, peephole(hello.board.kind)), step));

  const steps = radio ? [name, passwords, online, note] : [name, passwords, note];
  let at = 0;
  const go = (n) => {
    at = n;
    const back = n > 0 && h('button', { type: 'button', class: 'quiet', onclick: () => go(n - 1) }, 'Back');
    const s = steps[n](back);
    fill(step, h('p', { class: 'where' }, `Setting up, step ${n + 1} of ${steps.length}`),
      hello.storage && h('div', { class: 'notice' }, `${hello.storage} Setup will be forgotten at the next restart. Try another SD card.`),
      h('form', { novalidate: true, onsubmit: act(s.next) }, h('h1', {}, s.title), s.body));
    scrollTo(0, 0);
    const title = step.querySelector('h1');
    title.setAttribute('tabindex', '-1');
    if (n) title.focus({ preventScroll: true }); // so screen readers announce the new step
  };

  function name(back) {
    const f = field('Name', { value: a.name, maxlength: 32, autocomplete: 'off' }, 'Where it lives or what it does works well, like Greenhouse.');
    const addr = h('p', { class: 'hint' });
    const show = () => { addr.textContent = `Its address will be http://${slug(f.value)}.local`; };
    f.input.addEventListener('input', show);
    show();
    const c = colours(hello.tags, a.tag);
    return { title: 'Name this Keyhole', body: [f, addr, c, h('div', { class: 'row' }, h('button', { class: 'main' }, 'Next'), back)],
      next: () => {
        const v = f.value.trim();
        if (!v) return f.fail('Give it a name first.');
        if (size(v) > 32) return f.fail('That name is too long.');
        if (!a.ssid || a.ssid === a.name) a.ssid = v;
        a.name = v; a.tag = c.value;
        useTag(a.tag);
        go(at + 1);
      } };
  }

  function passwords(back) {
    const ssid = radio && field('Wi-Fi name', { value: a.ssid, maxlength: 32, autocomplete: 'off' }, 'The network this board broadcasts.');
    const wifi = radio && field('Wi-Fi password', { type: 'password', value: a.wifiPassword, autocomplete: 'off', maxlength: 63 }, 'For joining that network. At least 8 characters.');
    const own = field('Owner password', { type: 'password', value: a.ownerPassword, autocomplete: 'new-password' }, `For this page, which controls everything.${radio ? ' Make it different from the Wi-Fi password if other people will use the Wi-Fi.' : ' At least 8 characters.'}`);
    return { title: radio ? 'Choose a Wi-Fi name and two passwords' : 'Choose a password', body: [ssid, wifi, own, h('div', { class: 'row' }, h('button', { class: 'main' }, 'Next'), back)],
      next: () => {
        if (radio) {
          if (!ssid.value.trim()) return ssid.fail('Give the network a name.');
          if (size(ssid.value) > 32) return ssid.fail('That name is too long.');
          if (wifi.value.length < 8) return wifi.fail('Use at least 8 characters.');
          if (!/^[\x20-\x7e]+$/.test(wifi.value)) return wifi.fail('Use only plain letters, numbers and symbols.');
          if (wifi.value === 'keyhole-setup') return wifi.fail('Pick a new one. Everyone knows that password.');
          a.ssid = ssid.value.trim(); a.wifiPassword = wifi.value;
        }
        if ([...own.value].length < 8) return own.fail('Use at least 8 characters.');
        a.ownerPassword = own.value;
        go(at + 1);
      } };
  }

  function online(back) {
    const where = field('Country', { value: a.country, options: countries(a.country) }, 'Wi-Fi rules differ from place to place.');
    const picker = networkPicker(nets, { chosen: a.home, scan: async () => { const r = await api('POST', '/api/setup/scan', {}, { timeout: 30000 }); nets = r.networks || []; return r; } });
    const tail = h('input', { type: 'checkbox', role: 'switch', id: 'tail', checked: !!a.tailnet, onchange: () => { more.hidden = !tail.checked; } });
    const key = field('Auth key', { value: a.tailnet?.authKey || '', autocomplete: 'off', placeholder: 'tskey-auth-…' }, 'Make one in the Tailscale admin console, under Settings, Keys. Or leave this empty, and sign in on the Network page once Keyhole is online.');
    const more = h('div', { hidden: !a.tailnet }, key);
    const leave = (home) => {
      if (!where.value) return where.fail('Pick your country.');
      a.country = where.value; a.home = home;
      a.tailnet = tail.checked ? { authKey: key.value.trim() } : null;
      if (a.tailnet?.authKey && !/^[\w-]{8,}$/.test(a.tailnet.authKey)) return key.fail("That doesn't look like an auth key.");
      go(at + 1);
    };
    return { title: 'Connect it to your home Wi-Fi?', body: [h('p', {}, 'Then it can go online, and so can anything connected to it. You can also do this later.'), where, picker,
      h('div', { class: 'toggle' }, h('div', {}, h('label', { for: 'tail' }, 'Join my Tailscale network too'), h('p', { class: 'hint' }, 'To reach this Keyhole from anywhere.')), tail), more,
      h('div', { class: 'row' }, h('button', { class: 'main' }, 'Next'), h('button', { type: 'button', onclick: act(() => leave(null)) }, 'Skip'), back)],
    next: () => {
      if (!picker.choice) return leave(null);
      if (!picker.check()) return;
      if (picker.choice.ssid === a.ssid) return toast("Keyhole's own Wi-Fi can't have the same name as your home Wi-Fi. Go back and change it.", true);
      leave(picker.choice);
    } };
  }

  function note(back) {
    const addr = location.hostname.match(/^[\d.]+$/) ? location.hostname : '10.55.0.1';
    const row = (k, v) => [h('dt', {}, k), h('dd', {}, h('b', {}, v))];
    return { title: radio ? 'Keep this somewhere safe' : 'Ready', body: [
      radio && h('p', {}, `When you finish, the network “${hello.wifi.hotspot}” goes away and this one takes its place.`),
      h('dl', { class: 'facts keep' }, radio && [row('Wi-Fi name', a.ssid), row('Wi-Fi password', a.wifiPassword)], row('This page', `http://${slug(a.name)}.local`), row('or', `http://${addr}`)),
      radio && h('ol', { class: 'steps' }, h('li', {}, 'Choose Finish.'), h('li', {}, 'In your Wi-Fi settings, join ', h('b', {}, a.ssid), '. If your phone warns that it has no internet, stay connected anyway.'), h('li', {}, 'This page carries on by itself. If its window has closed, open the address above in your browser. If a phone can’t open it, turn off mobile data for a moment.')),
      radio && h('details', { class: 'forgot' }, h('summary', {}, 'Joining with another device?'), h('p', { class: 'soft' }, 'Once you have finished, point its camera at this.'), wifiCode(a.ssid, a.wifiPassword)),
      h('div', { class: 'row' }, h('button', { class: 'main' }, 'Finish'), back)],
    next: async () => {
      try {
        await api('POST', '/api/setup', { ...a, home: a.home && { ssid: a.home.ssid, password: a.home.password }, tailnet: a.tailnet || undefined, now: Date.now(), zone: zone() }, { timeout: 45000 });
      } catch (e) {
        if (e.kind === 'claimed') return location.reload();
        throw e;
      }
      try { sessionStorage.setItem('open', '1'); } catch { /* only a flourish */ }
      waitFor(radio ? `Now join “${a.ssid}”` : 'Nearly there', radio ? 'Use the Wi-Fi password you just chose. This page carries on once you are connected.' : 'This takes a few seconds.');
    } };
  }

  go(0);
}
