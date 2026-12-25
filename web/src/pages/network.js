import { h, fill, api, act, field, toggle, toast, dialog, confirm, more, choice, count, bytes, drawer } from '../ui.js';
import { code } from '../qr.js';
import { devices, devicesKey } from './hotspot.js';

const state = ([cls, text]) => h('p', {}, h('span', { class: 'state ' + cls }, text));

/** Cables, Tailscale, SSH, and who may open this page. Wi-Fi has a page of its own. */
export default function network(el, ctx) {
  const radio = ctx.status.net.wifi.present;
  const who = h('div', {});
  const lan = toggle("Open this page from networks it joins", ctx.status.settings.allowLAN, async (on) => { await api('POST', '/api/network/options', { allowLAN: on }); ctx.refresh(); },
    "Leave this off if you don't trust everyone on those networks. They would still need the owner password.");
  const whom = h('p', {});
  const parts = [cable(ctx, radio), tailscale(ctx), ssh(ctx)];
  const sleepers = machines(ctx);
  el.append(h('header', {}, h('h1', {}, 'Network')), h('div', { class: 'panels' }, parts.map((p) => p.el),
    radio && h('section', {}, h('h2', {}, 'Who can open this page'), whom, lan),
    h('section', {}, h('h2', {}, 'Connected to Keyhole'), who), sleepers));
  const draw = drawer();
  return {
    update(s) {
      ctx.status = s;
      lan.set(s.settings.allowLAN);
      whom.textContent = `Anyone ${s.tailnet.state === 'on' ? "on Keyhole's own network, its USB cable or your Tailscale network" : "on Keyhole's own network or its USB cable"} can open it, and needs the owner password to sign in.`;
      draw(who, devicesKey(s.net.clients), () => devices(s.net.clients, ctx));
      for (const p of parts) p.update(s);
    },
    destroy() { for (const p of parts) p.destroy?.(); },
  };
}

/** Computers that Keyhole can turn on, for when their owner is somewhere else. */
function machines(ctx) {
  const list = h('div', {}), el = h('section', {}, h('h2', {}, 'Wake a computer'),
    h('p', { class: 'soft' }, 'Turns on a computer on the same network that is asleep or off. It has to be set up for Wake-on-LAN, and usually needs a network cable.'), list,
    h('div', { class: 'row' }, h('button', { onclick: act(async () => {
      const near = ctx.status.net.clients.filter((c) => c.mac);
      const ok = await dialog('Add a computer', (close) => {
        const name = field('Name', { maxlength: 40, autocomplete: 'off' });
        const mac = field('Address of its network card', { autocomplete: 'off', placeholder: '3c:52:82:aa:bb:cc', spellcheck: 'false' }, 'Windows calls it the physical address, and shows it with ipconfig /all. A Mac shows it as the hardware address, in the details of its network.');
        const pick = near.length > 0 && field('Which one', { options: [['', 'Another one'], ...near.map((c) => [c.mac, c.name || c.ip])] });
        pick && pick.input.addEventListener('change', () => { if (pick.value) { mac.value = pick.value; name.value = near.find((c) => c.mac === pick.value).name || name.value; } });
        return h('form', { onsubmit: act(async () => {
          try { await api('POST', '/api/machines', { name: name.value, mac: mac.value }); } catch (e) { if (e.status !== 400) throw e; return (/card/.test(e.message) ? mac : name).fail(e.message); }
          close(true);
        }) }, pick, name, mac, h('div', { class: 'row end' }, h('button', { type: 'button', class: 'quiet', onclick: () => close() }, 'Cancel'), h('button', { class: 'main' }, 'Add')));
      });
      if (ok) load();
    }) }, 'Add a computer')));
  const draw = drawer();
  async function load() {
    let items;
    try { ({ items } = await api('GET', '/api/machines')); } catch { return; } // the frame reports it
    draw(list, items, () => items.length > 0 && h('ul', { class: 'list after' }, items.map((m) => h('li', {}, h('span', { class: 'grow' }, h('span', { class: 'name' }, m.name), h('small', {}, m.mac)),
      h('button', { class: 'small', 'aria-label': `Wake ${m.name}`, onclick: act(async () => { await api('POST', '/api/machines/wake', { name: m.name }); toast(`Told ${m.name} to wake up.`); }) }, 'Wake'),
      more('Options for ' + m.name, () => [['Remove', act(async () => { await api('POST', '/api/machines/remove', { name: m.name }); load(); }), 'bad']])))));
  }
  load();
  return el;
}

const LAYOUTS = [['us', 'US English'], ['uk', 'UK English'], ['de', 'German'], ['fr', 'French'], ['es', 'Spanish']];
const KEYS = [['enter', 'Enter'], ['tab', 'Tab'], ['esc', 'Esc'], ['ctrl+alt+delete', 'Ctrl Alt Del'], ['win', 'Windows'], ['alt+f4', 'Alt F4'], ['ctrl+c', 'Ctrl C'], ['f12', 'F12']];

/** What the computer at the other end of the cable sees. */
function cable(ctx, radio) {
  const line = h('div', {}), keyboard = h('div', {}), drive = h('div', {}), note = h('div', {}), fixed = h('div', {});
  const draw = drawer();
  let cur = ctx.status.usb;
  const save = async (change) => { await api('POST', '/api/usb', change); ctx.refresh(); };
  const net = toggle('Network adapter', cur.network, (on) => save({ network: on }), 'Lets that computer open this page.');
  const kbd = toggle('Keyboard', cur.keyboard, (on) => save({ keyboard: on }), 'Types on that computer, from here or from a script.');

  // Kept outside what is redrawn, so nothing typed is lost.
  const text = field('Type this on the computer', { type: 'area', rows: 3 });
  const layout = field('Its keyboard is set to', { value: cur.layout, options: LAYOUTS, onchange: act(() => save({ layout: layout.value })) }, 'If the wrong letters come out, pick another one.');
  const type = (q) => api('POST', '/api/usb/type', q, { timeout: 120000 });
  const typing = h('div', { class: 'under' }, h('form', { onsubmit: act(async () => {
    if (!text.value) return text.fail('Type something first.');
    try { await type({ text: text.value }); toast('Typed.'); } catch (e) { if (e.status !== 400) throw e; text.fail(e.message); }
  }) }, text, h('div', { class: 'row' }, h('button', { class: 'main' }, 'Type it'))),
  h('p', { class: 'lab after' }, 'Press a key'), h('div', { class: 'keycaps' }, KEYS.map(([k, t]) => h('button', { type: 'button', class: 'small', onclick: act(() => type({ keys: k })) }, t))),
  layout, h('p', { class: 'hint' }, 'In scripts: ', h('code', {}, 'keyhole type "hello"'), ' and ', h('code', {}, 'keyhole key ctrl+alt+delete')));
  keyboard.append(typing);

  const make = act(async () => {
    const sizes = [128e6, 512e6, 1e9, 2e9, 4e9, 8e9, 16e9, 32e9].filter((n) => n < cur.free);
    if (!sizes.length) return toast("There isn't enough room on the SD card.", true);
    await dialog('Make a drive', (close) => {
      const size = field('How big', { options: sizes.map((n) => [String(n), bytes(n)]), value: String(sizes.findLast((n) => n <= 2e9) || sizes[0]) }, `It is set aside on Keyhole's SD card, which has ${bytes(cur.free)} free.`);
      return h('form', { onsubmit: act(async () => {
        try { await api('POST', '/api/usb/drive', { size: Math.floor(+size.value / 512) * 512 }, { timeout: 180000 }); close(); setTimeout(ctx.refresh, 2500); } catch (e) { if (e.status !== 400) throw e; size.fail(e.message); }
      }) }, size, h('p', { class: 'hint' }, 'Any computer, camera or TV can use it, and single files can be up to 4 GB.'),
      h('div', { class: 'row end' }, h('button', { type: 'button', class: 'quiet', onclick: () => close() }, 'Cancel'), h('button', { class: 'main' }, 'Make it')));
    });
  });
  const pickImage = act(async () => {
    const find = async (q) => (await api('GET', `/api/files/search?q=${encodeURIComponent(q)}`)).items.filter((f) => !f.dir && f.name.toLowerCase().endsWith(q));
    const found = [...await find('.iso'), ...await find('.img')];
    await dialog('Show a disk image', (close) => (found.length ? h('form', { onsubmit: act(async () => {
      const f = new FormData(document.querySelector('dialog form')).get('image');
      if (!f) return toast('Pick one.', true);
      await save({ drive: 'image', image: f });
      close();
    }) }, h('p', { class: 'soft' }, 'The computer sees it as a drive it can read, start from, or install from.'),
    h('ul', { class: 'list images' }, found.map((f) => { const p = (f.path || f.name).replace(/^\//, ''); return h('li', {}, h('label', {}, h('input', { type: 'radio', name: 'image', value: p, checked: p === cur.image }), h('span', { class: 'grow name' }, p), h('small', {}, bytes(f.size)))); })),
    h('div', { class: 'row end' }, h('button', { type: 'button', class: 'quiet', onclick: () => close() }, 'Cancel'), h('button', { class: 'main' }, 'Show it')))
      : [h('p', {}, 'Upload a file that ends in .iso or .img to Files first. Then a computer can start or install from it.'), h('div', { class: 'row end' }, h('button', { onclick: () => close() }, 'OK'))]));
  });
  const wipe = act(async () => {
    if (!await confirm('Delete the drive?', 'Everything on it goes with it.', 'Delete it', { danger: true })) return;
    await api('DELETE', '/api/usb/drive');
    setTimeout(ctx.refresh, 2500);
  });
  const hand = (here) => act(async () => { await save({ here }); toast(here ? 'The drive is now a folder in Files.' : 'The computer has the drive.'); });

  const box = h('section', { class: 'usb' }, h('h2', {}, radio ? 'USB cable' : 'How to connect'), line, h('div', { class: 'sees' }, h('h3', {}, 'What the computer sees'), fixed, net, kbd, keyboard, drive, note));
  return { el: box, update(s) {
    cur = s.usb;
    const wired = s.net.wired.filter((x) => x.connected), on = s.net.usb;
    draw(line, [on, wired, cur.present], () => [
      on.present && state(on.connected ? ['on', 'Connected to a computer'] : ['', 'Not connected']),
      h('p', { class: 'soft' }, 'Run a data cable from the port marked USB, not PWR, to a computer. ', cur.network && ['It sees Keyhole as a network adapter, and this page is at ', h('a', { href: `http://${on.address || '10.55.1.1'}/` }, on.address || '10.55.1.1'), '. '], 'The cable powers the board too.'),
      wired.length > 0 && h('p', {}, `${count(wired.length, 'network adapter')} plugged in: ${wired.map((x) => x.ip || x.iface).join(', ')}.`)]);
    box.querySelector('.sees').hidden = !cur.present;
    net.hidden = cur.fixed;
    draw(fixed, cur.fixed, () => cur.fixed && h('p', { class: 'soft' }, "A network adapter, always, because the cable is this board's only way in. It can also be:"));
    net.set(cur.network); kbd.set(cur.keyboard);
    keyboard.hidden = !cur.keyboard;
    if (document.activeElement !== layout.input) layout.value = cur.layout;
    draw(note, cur.note, () => cur.note && h('p', { class: 'badtext' }, cur.note));
    draw(drive, [cur.drive, cur.image, cur.here, cur.size], () => {
      const seg = choice('Drive', cur.drive, [['', 'No'], ['drive', 'A USB stick'], ['image', 'A disk image']], (v) => (v === 'image' ? pickImage() : v === 'drive' && !cur.size ? make() : save({ drive: v })));
      return [h('p', { class: 'lab after' }, 'Drive'), h('p', { class: 'hint' }, 'Storage the computer can open, like a USB stick.'), seg,
        cur.drive === 'image' && h('div', { class: 'under' }, h('p', {}, 'Showing ', h('b', { class: 'name' }, cur.image), '.'), h('div', { class: 'row' }, h('button', { onclick: pickImage }, 'Show another'))),
        cur.drive === 'drive' && h('div', { class: 'under' },
          h('p', {}, cur.here ? ['Open here, as the folder ', h('a', { href: '#/files/USB%20drive' }, 'USB drive'), '. The computer sees an empty drive until you give it back.'] : `The computer has it. ${bytes(cur.size)}.`),
          h('p', { class: 'hint' }, 'Only one side can use it at a time. Eject it on the computer before you take it.'),
          h('div', { class: 'row' }, cur.here ? h('button', { class: 'main', onclick: hand(false) }, 'Give it to the computer') : h('button', { onclick: hand(true) }, 'Open it in Files'), h('button', { class: 'quiet', onclick: wipe }, 'Delete')))];
    });
  } };
}

const tails = { off: ['', 'Off'], starting: ['busy', 'Starting'], signin: ['wait', 'Waiting for you to sign in'], approval: ['wait', 'Waiting to be approved'], on: ['on', 'Connected'], trouble: ['bad', "Can't connect"] };

/** Reaching Keyhole from elsewhere, over the owner's own Tailscale network. */
function tailscale(ctx) {
  const box = h('div', {}), draw = drawer();
  let d = null, stopped = false;
  const share = toggle("Let Keyhole's devices use it", false, async (on) => { await api('POST', '/api/tailnet', { share: on }); load(); }, 'Devices on its Wi-Fi or cable can then reach everything on your tailnet.');
  const pass = (key) => async (on) => { await api('POST', '/api/tailnet', { [key]: on }); load(); setTimeout(load, 2500); };
  const routes = toggle('Reach the networks it is on', false, pass('routes'), 'Your other Tailscale devices can then use what is on the same network as Keyhole, such as a printer or a storage server.');
  const exit = toggle('Go online through it', false, pass('exit'), 'Your other Tailscale devices can then pick Keyhole as an exit node, and use the internet as if they were here.');
  const ways = h('div', {});
  const extra = h('div', { hidden: true }, share, routes, exit, ways);
  const soon = () => { ctx.refresh(); load(); setTimeout(load, 1500); setTimeout(load, 4000); };

  const start = (again) => dialog(again ? 'Use an auth key' : 'Connect to Tailscale', (close) => {
    const key = field('Auth key', { value: '', autocomplete: 'off', placeholder: 'tskey-auth-…' }, again ? 'Make one in the Tailscale admin console, under Settings, Keys.' : 'Leave this empty to sign in with a link instead. Keys are made in the Tailscale admin console, under Settings, Keys.');
    const server = field('Address', { value: d?.server || '', autocomplete: 'off', placeholder: 'https://headscale.example.com' });
    return h('form', { onsubmit: act(async () => {
      try { await api('POST', '/api/tailnet', { on: true, authKey: key.value, server: server.value }); close(); soon(); } catch (e) { if (e.status !== 400) throw e; (/key/i.test(e.message) ? key : server).fail(e.message); }
    }) }, key, h('details', { open: !!d?.server }, h('summary', {}, 'Using your own server?'), server),
    h('div', { class: 'row end' }, h('button', { type: 'button', class: 'quiet', onclick: () => close() }, 'Cancel'), h('button', { class: 'main' }, 'Connect')));
  });
  const leave = act(async () => {
    if (!await confirm('Leave this Tailscale network?', 'Keyhole signs out and can no longer be reached through it.', 'Leave')) return;
    await api('POST', '/api/tailnet/leave', {}, { timeout: 30000 });
    soon();
  });
  const off = act(async () => { await api('POST', '/api/tailnet', { on: false }); soon(); });

  async function load() {
    let q;
    try { q = await api('GET', '/api/tailnet'); } catch { return; }
    if (stopped) return;
    d = q;
    const s = q.status, online = ctx.status.net.online;
    extra.hidden = s.state !== 'on';
    share.set(q.share); routes.set(q.routes); exit.set(q.exit);
    draw(ways, [s.ways, q.server], () => {
      const said = (w) => (w.to === 'internet' ? 'the way online' : w.to), open = (s.ways || []).filter((w) => w.approved), shut = (s.ways || []).filter((w) => !w.approved);
      return [shut.length > 0 && h('p', {}, h('span', { class: 'state busy' }, `Waiting for approval: ${shut.map(said).join(', ')}`)), shut.length > 0 && h('p', { class: 'hint' }, q.server ? `Whoever runs ${q.server} has to approve this.` : ['Open ', h('a', { href: 'https://login.tailscale.com/admin/machines', target: '_blank', rel: 'noreferrer' }, 'your machines at Tailscale'), ', choose Edit route settings next to this Keyhole, and tick them.']),
        open.length > 0 && h('p', {}, h('span', { class: 'state on' }, `Open to your devices: ${open.map(said).join(', ')}`))];
    });
    draw(box, [q.on, s, q.peers, online], () => {
      if (!q.on) return [h('p', { class: 'soft' }, 'Open this page and everything on Keyhole from anywhere, through your own private Tailscale network. Nothing is opened to the rest of the internet.'),
        h('div', { class: 'row' }, h('button', { class: 'main', onclick: act(() => start()) }, 'Turn on'))];
      const wait = !online && s.state !== 'on' && 'Tailscale needs the internet, and Keyhole is offline right now. It carries on by itself once it is online.';
      return [state(s.state === 'on' && s.tailnet ? ['on', `Connected to ${s.tailnet}`] : tails[s.state] || tails.starting),
        wait && h('p', { class: 'soft' }, wait), s.note && h('p', { class: s.state === 'trouble' ? 'badtext' : 'soft' }, s.note),
        s.state === 'signin' && s.url && [h('p', {}, 'Open this link and sign in to add Keyhole:'), h('p', {}, h('a', { href: s.url, target: '_blank', rel: 'noreferrer', class: 'name' }, s.url)), code(s.url, 'QR code of the link'), h('p', { class: 'hint' }, 'Or point a phone at the code. Your device needs internet to open it.')],
        s.state === 'approval' && h('p', {}, q.server ? `Whoever runs ${q.server} has to approve this Keyhole.` : ['An administrator of the tailnet has to approve this Keyhole in the ', h('a', { href: 'https://login.tailscale.com/admin/machines', target: '_blank', rel: 'noreferrer' }, 'Tailscale admin console'), '.']),
        s.state === 'on' && [h('dl', { class: 'facts' }, h('dt', {}, 'This page'), h('dd', {}, h('a', { href: `http://${s.host || s.address}/` }, s.host || s.address)), h('dt', {}, 'Address'), h('dd', {}, s.address),
          s.expires > 0 && [h('dt', {}, 'Signed in until'), h('dd', {}, new Date(s.expires * 1000).toLocaleDateString([], { day: 'numeric', month: 'long', year: 'numeric' }))]),
        q.peers.length > 0 && h('details', { class: 'after' }, h('summary', {}, count(q.peers.length, 'other device')), h('ul', { class: 'list peers' }, q.peers.map((p) => h('li', {}, h('span', { class: 'grow' }, h('span', { class: 'state ' + (p.online ? 'on' : '') }, h('span', { class: 'name' }, p.name)), h('small', {}, [p.address, p.os].filter(Boolean).join(', ')))))))],
        h('div', { class: 'row' }, ['signin', 'trouble'].includes(s.state) && h('button', { onclick: act(() => start(true)) }, 'Use an auth key'), h('button', { class: 'quiet', onclick: off }, 'Turn off'), h('button', { class: 'quiet', onclick: leave }, 'Leave the network'))];
    });
  }
  load();
  return { el: h('section', {}, h('h2', {}, 'Tailscale'), box, extra), update() { load(); }, destroy() { stopped = true; } };
}

/** The switch for SSH, and the keys that may use it. */
function ssh(ctx) {
  const list = h('div', {}), foot = h('div', {}), draw = drawer();
  let d = null, stopped = false;
  const sw = toggle('Allow SSH', ctx.status.ssh.on, async (on) => {
    if (on && !d?.keys.length) { const ok = await add(); if (!ok) throw new Error('SSH needs the key of at least one computer.'); return; }
    await api('POST', '/api/ssh', { on });
    soon();
  }, 'For using the command line from a terminal of your own. It takes keys only, never a password.');
  const soon = () => { load(); setTimeout(load, 1500); ctx.refresh(); };

  function add() {
    return dialog('Add a key', (close) => {
      const key = field('Public key', { type: 'area', rows: 4, placeholder: 'ssh-ed25519 AAAA…', autocomplete: 'off' }, 'The contents of a file such as id_ed25519.pub on your computer.');
      const name = field('Name', { maxlength: 60, autocomplete: 'off', placeholder: 'Desk computer' }, 'Leave empty to use the one in the key.');
      return h('form', { onsubmit: act(async () => {
        try { await api('POST', '/api/ssh/add', { key: key.value, name: name.value }); close(true); soon(); } catch (e) { if (e.status !== 400) throw e; key.fail(e.message); }
      }) }, key, name, h('details', {}, h('summary', {}, "Don't have one?"), h('p', { class: 'hint after' }, 'On your computer, run ', h('code', {}, 'ssh-keygen -t ed25519'), ' and press Enter at each question. Then show the public half with ', h('code', {}, 'cat ~/.ssh/id_ed25519.pub'), ' and paste it here.')),
      h('div', { class: 'row end' }, h('button', { type: 'button', class: 'quiet', onclick: () => close(false) }, 'Cancel'), h('button', { class: 'main' }, 'Add')));
    });
  }
  const remove = (k) => act(async () => {
    if (!await confirm(`Remove ${k.name}?`, d.keys.length === 1 ? 'It was the only key, so SSH turns off too.' : 'That computer can no longer sign in over SSH.', 'Remove')) return;
    await api('POST', '/api/ssh/remove', { print: k.print });
    soon();
  });

  async function load() {
    let q;
    try { q = await api('GET', '/api/ssh'); } catch { return; }
    if (stopped) return;
    d = q;
    sw.set(q.on);
    draw(list, q.keys, () => [q.keys.length > 0 && h('ul', { class: 'list after' }, q.keys.map((k) => h('li', {}, h('span', { class: 'grow' }, h('span', { class: 'name' }, k.name), h('small', { class: 'name' }, k.print)), h('button', { class: 'small', 'aria-label': `Remove ${k.name}`, onclick: remove(k) }, 'Remove')))),
      h('div', { class: 'row' }, h('button', { onclick: act(add) }, 'Add a key'))]);
    draw(foot, [q.on, q.running, q.note, q.host, ctx.status.host], () => q.on && [
      !q.running && h('p', { class: 'badtext after' }, q.note || 'Starting.'),
      q.running && h('p', { class: 'after' }, 'Connect with ', h('code', {}, `ssh root@${ctx.status.host}`)),
      q.host && h('p', { class: 'hint after' }, 'The first time, it shows this fingerprint: ', h('code', { class: 'name' }, q.host))]);
  }
  load();
  return { el: h('section', {}, h('h2', {}, 'SSH'), sw, list, foot), update() { load(); }, destroy() { stopped = true; } };
}
