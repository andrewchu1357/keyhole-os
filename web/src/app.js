// The frame around every page: signing in, the list of pages, and keeping
// what they show up to date.
import { h, svg, fill, api, act, field, tag, useTag, sleep, pause, takeIn, bytes, count, span, icon, keyhole, closeDialogs, confirm } from './ui.js';
import { peephole } from './board.js';

const root = document.getElementById('root');
const calm = matchMedia('(prefers-reduced-motion: reduce)');

/** Cover everything until Keyhole answers again, then carry on. */
export async function waitFor(title, ...text) {
  const w = h('div', { class: 'waiting', role: 'alert' }, peephole(kind), h('h1', {}, title), text.map((t) => h('p', {}, t)));
  document.body.append(w);
  let was = false; // has it gone quiet yet?
  for (let i = 0; ; i++) {
    await sleep(2000);
    try {
      await api('GET', '/api/hello', undefined, { timeout: 3500 });
      if (was || i > 9) return location.reload();
    } catch { was = true; }
  }
}

/** The plate of the keyhole swings away and you are inside. */
function open() {
  if (calm.matches) return;
  const g = svg('path', { 'fill-rule': 'evenodd' });
  const o = h('div', { class: 'opening', 'aria-hidden': 'true' }, svg('svg', { viewBox: '0 0 100 100', preserveAspectRatio: 'xMidYMid slice' }, g));
  document.body.append(o);
  const t0 = performance.now(), ms = 620;
  const step = (t) => {
    const p = Math.max(0, Math.min(1, (t - t0) / ms));
    g.setAttribute('d', 'M-400-400h900v900h-900z' + keyhole(50, 50, 0.35 + 9 * p * p * p));
    if (p < 1) requestAnimationFrame(step); else o.remove();
  };
  requestAnimationFrame(step);
  setTimeout(() => o.remove(), 1500); // in case the tab was hidden
}

let kind = 'zero-w';
/** The time zone this browser is in, such as Europe/London. */
export const zone = () => Intl.DateTimeFormat().resolvedOptions().timeZone || '';

export async function start(opening) {
  let hello;
  try { hello = await api('GET', '/api/hello'); } catch { return waitFor('Looking for Keyhole', "Check that this device is on Keyhole's network."); }
  kind = hello.board.kind;
  useTag(hello.tag);
  document.title = hello.name;
  if (!hello.claimed) return (await import('./setup.js')).default(root, hello);
  if (!hello.signedIn) return signIn(hello);
  if (opening) open();
  inside(hello);
}

function signIn(hello) {
  const pw = field('Owner password', { type: 'password', autocomplete: 'current-password', autofocus: true });
  const form = h('form', { onsubmit: act(async () => {
    if (!pw.value) return pw.fail('Type the owner password.');
    try { await api('POST', '/api/signin', { password: pw.value, now: Date.now(), zone: zone() }, { timeout: 30000 }); } catch (e) {
      if (e.kind === 'password' || e.kind === 'wait') { pw.fail(e.message); pw.input.select(); return; }
      if (e.kind === 'unclaimed') return location.reload();
      throw e;
    }
    await start(true);
  }) },
    // Lets password managers tell one Keyhole from another.
    h('input', { type: 'text', name: 'username', autocomplete: 'username', value: hello.name, hidden: true, tabindex: '-1' }),
    pw, h('div', { class: 'row' }, h('button', { class: 'main' }, 'Sign in')));
  fill(root, h('div', { class: 'door signin' },
    h('div', { class: 'plate' }, peephole(kind)),
    h('div', { class: 'step' }, tag(hello.name, hello.tag, true), h('h1', {}, 'Sign in'), form,
      h('details', { class: 'forgot' }, h('summary', {}, 'Forgot the password?'),
        h('ol', { class: 'steps' },
          h('li', {}, 'Unplug the board and put its SD card in a computer. A drive called KEYHOLE appears.'),
          h('li', {}, 'Add an empty file to that drive called ', h('b', {}, 'reset-password'), '.'),
          h('li', {}, 'Put the card back and plug the board in. It starts setup again', hello.board.radio && ', on the Wi-Fi name and password it had when it was new', '.')),
        h('p', { class: 'soft' }, 'Your files, programs and pins stay as they are.')))));
  pw.input.focus();
}

const homeWords = { joining: 'Joining', 'not-found': "Can't find", 'wrong-password': 'Wrong password for', failed: "Can't join", resting: 'Taking a break from' };

/** Each page: address, name, and the live line under it in the list. */
const PAGES = [
  ['', 'Board', (s) => [s.board.model.replace(/^Raspberry Pi/, 'Pi').replace(/ Rev.*/, '')]],
  ['hotspot', 'Hotspot', (s) => {
    const w = s.net.wifi, n = s.net.clients.length;
    if (w.hotspot === 'trouble') return ['Wi-Fi trouble', true];
    if (homeWords[w.home] && w.home !== 'joining') return [`${homeWords[w.home]} ${w.homeSsid}`, true];
    return [`${count(n, 'device')}, ${s.net.online ? 'online' : 'no internet'}`];
  }],
  ['network', 'Network', (s) => {
    if (['signin', 'approval'].includes(s.tailnet.state)) return ['Tailscale needs you to sign in', true];
    if (s.tailnet.state === 'trouble') return ['Tailscale has trouble', true];
    if (!s.net.wifi.present) return [`${count(s.net.clients.length, 'device')} connected`];
    return [s.net.usb.connected ? 'USB cable connected' : s.net.wired.some((x) => x.connected) ? 'Adapter connected' : 'No cable'];
  }],
  ['files', 'Files', (s) => s.storage ? ['Storage trouble', true] : [bytes(s.health.diskFree) + ' free', s.health.diskFree < 2e8]],
  ['programs', 'Programs', (s) => [s.programs.total ? `${s.programs.running} of ${s.programs.total} running` : 'None yet']],
  ['pins', 'Pins', (s) => [s.pins ? count(s.pins, 'pin') + ' in use' : 'None in use']],
  ['sensors', 'Sensors', (s) => {
    const x = s.sensors;
    if (x.bad) return ['A sensor has trouble', true];
    if (x.mqtt === 'trouble') return ["Can't reach the MQTT broker", true];
    return [x.fresh ? count(x.fresh, 'reading') : x.total ? 'Nothing new coming in' : 'None yet'];
  }],
  ['apps', 'Apps', (s) => (s.apps.running < s.apps.on && s.health.uptime > 60 ? [`${s.apps.running} of ${s.apps.on} running`] : [s.apps.on ? `${s.apps.on} on` : 'None turned on'])],
  ['terminal', 'Terminal', () => ['Command line']],
  ['system', 'System', (s) => {
    const u = s.update;
    if (s.health.hot) return ['Too hot, slowed down', true];
    if (s.health.weakPower) return ['Weak power supply', true];
    if (u.last?.state === 'ready') return ['An update is ready to start'];
    return ['On for ' + span(s.health.uptime).split(' ').slice(0, 2).join(' ').replace('less than', 'less than a minute')];
  }],
];

function inside(hello) {
  const rows = {}, pages = PAGES.filter(([id]) => id !== 'hotspot' || hello.board.radio);
  const nav = h('nav', { 'aria-label': 'Pages' }, pages.map(([id, name]) => {
    const line = h('span', {}, '\u00a0');
    const a = h('a', { href: '#/' + id }, icon(id === 'files' ? 'folder' : id || 'board'), h('div', {}, h('b', {}, name), line));
    rows[id] = { a, line };
    return a;
  }));
  const fobBox = h('div', { class: 'tagbox' }, tag(hello.name, hello.tag));
  const main = h('main', { tabindex: '-1' });
  const lost = h('div', { class: 'lost', role: 'alert', hidden: true }, "Can't reach this Keyhole. Check you're still on its network. This page keeps trying.");
  const app = h('div', { class: 'app' }, h('div', { class: 'side' }, fobBox, nav), main);
  fill(root, app);

  let page = null, status = null, turn = 0, where = location.hash, wake = () => {}, also = [];
  const refresh = () => { wake(); };

  const show = (s) => {
    status = s;
    for (const [id, , live] of pages) {
      const [text, bad] = live(s);
      if (rows[id].line.textContent !== text) rows[id].line.textContent = text;
      rows[id].line.className = bad ? 'badtext' : '';
    }
    if (hello.name !== s.name || hello.tag !== s.tag) {
      Object.assign(hello, { name: s.name, tag: s.tag });
      fill(fobBox, tag(s.name, s.tag));
      useTag(s.tag);
      document.title = s.name;
    }
    if (page?.update) also = takeIn(s.with, () => page.update(s));
  };

  const go = async () => {
    if (page?.unsaved?.() && location.hash !== where) { // stay put until they decide
      const to = location.hash;
      history.replaceState(null, '', where);
      if (await confirm('Leave without saving?', 'What you typed since the last save will be lost.', 'Leave', { danger: true })) { page.forget(); location.hash = to; }
      return;
    }
    const mine = ++turn;
    where = location.hash;
    closeDialogs();
    const plain = (s) => { try { return decodeURIComponent(s); } catch { return s; } };
    const [id, ...rest] = location.hash.replace(/^#\/?/, '').split('/');
    const file = id === 'edit' ? 'edit' : null;
    const known = pages.find((p) => p[0] === (file ? 'files' : id)) || pages[0];
    page?.destroy?.();
    page = null;
    for (const [k, r] of Object.entries(rows)) {
      if (k === known[0]) r.a.setAttribute('aria-current', 'page'); else r.a.removeAttribute('aria-current');
    }
    app.className = 'app ' + (known[0] ? 'away' : 'at-home');
    const body = h('div', { class: 'page' });
    fill(main, lost, known[0] && !file && h('a', { class: 'backlink', href: '#/' }, icon('back'), hello.name), body);
    let mod;
    try { mod = await import(`./pages/${file || known[0] || 'home'}.js`); } catch {
      if (mine === turn) fill(body, h('p', { class: 'empty' }, "This page couldn't be loaded. Check you're still on Keyhole's network."), h('button', { onclick: go }, 'Try again'));
      return;
    }
    if (!status) await first;
    if (mine !== turn) return;
    page = mod.default(body, { board: hello.board, status, refresh, waitFor, path: rest.map(plain) });
    also = page.update ? takeIn(null, () => page.update(status)) : [];
    if (known[0] || turn > 1) { scrollTo(0, 0); main.focus({ preventScroll: true }); }
  };

  let ready;
  const first = new Promise((r) => { ready = r; });
  (async () => {
    for (;;) {
      if (!document.hidden) {
        try {
          show(await api('GET', '/api/status' + (also.length ? '?with=' + also : ''), undefined, { timeout: 8000 }));
          lost.hidden = true;
          ready();
        } catch (e) { if (e.status === 0) lost.hidden = false; else console.error(e); }
      }
      await Promise.race([pause(4000), new Promise((r) => { wake = r; })]);
    }
  })();
  document.addEventListener('visibilitychange', () => { if (!document.hidden) wake(); });
  addEventListener('hashchange', go);
  go();
}

let fresh = false;
try { fresh = !!sessionStorage.getItem('open'); sessionStorage.removeItem('open'); } catch { /* storage is blocked */ }
start(fresh);
