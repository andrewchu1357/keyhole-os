import { h, fill, api, act, send, field, toggle, toast, dialog, confirm, bytes, span, choice } from '../ui.js';
import { notifications } from './notify.js';
import { dayChart, dayTable } from '../chart.js';
import { zone } from '../app.js';
import { colours } from '../colours.js';

const TAGS = ['green', 'red', 'blue', 'amber', 'plum', 'slate'];

export default function system(el, ctx) {
  const facts = h('dl', { class: 'facts' });
  const upd = h('div', {});
  const name = field('Name', { value: ctx.status.name, maxlength: 32 }, 'It also becomes the address of this page.');
  const tags = colours(TAGS, ctx.status.tag);
  let sending = null, stopped = false;

  const saveName = act(async () => {
    let host;
    try { host = (await api('POST', '/api/system/name', { name: name.value, tag: tags.value })).host; } catch (e) { if (e.status !== 400) throw e; return name.fail(e.message); }
    ctx.refresh();
    if (location.hostname.endsWith('.local') && location.hostname !== host && location.hostname !== 'keyhole.local') {
      await dialog('This page has moved', () => [h('p', {}, 'The new name changes its address, so you need to sign in there once.'),
        h('div', { class: 'row end' }, h('a', { class: 'button', href: `http://${host}/` }, 'Go to ' + host))]);
    } else toast('Saved');
  });

  const password = act(async () => {
    const ok = await dialog('Change the owner password', (close) => {
      const old = field('Password now', { type: 'password', autocomplete: 'current-password' });
      const next = field('New password', { type: 'password', autocomplete: 'new-password' }, 'At least 8 characters.');
      return h('form', { onsubmit: act(async () => {
        try { await api('POST', '/api/system/password', { old: old.value, new: next.value }, { timeout: 30000 }); } catch (e) {
          if (e.kind === 'password' || e.kind === 'wait') return old.fail(e.message);
          if (e.status === 400) return next.fail(e.message);
          throw e;
        }
        close(true);
      }) }, old, next, h('p', { class: 'soft' }, 'Every other browser gets signed out.'),
        h('div', { class: 'row end' }, h('button', { type: 'button', class: 'quiet', onclick: () => close() }, 'Cancel'), h('button', { class: 'main' }, 'Change it')));
    });
    if (ok) toast('Password changed');
  });

  const showLog = act(async () => {
    const pre = h('pre', { class: 'log', tabindex: '0' });
    let going = true, last = '';
    const look = async () => {
      const text = ((await api('GET', '/api/system/log')).lines || []).join('\n') || 'Nothing yet.';
      if (text === last) return;
      const end = !last || pre.scrollTop + pre.clientHeight > pre.scrollHeight - 30;
      pre.textContent = last = text;
      if (end) requestAnimationFrame(() => { pre.scrollTop = pre.scrollHeight; });
    };
    await look();
    (async () => { while (going) { await new Promise((ok) => setTimeout(ok, 2500)); if (going && !document.hidden) try { await look(); } catch { /* the frame reports it */ } } })();
    await dialog('Log', (close) => [h('p', { class: 'soft' }, 'It keeps up by itself. The number is seconds since the board started.'), pre, h('div', { class: 'row end' }, h('button', { onclick: () => close() }, 'Close'))], { wide: true });
    going = false;
  });

  const setZone = act(async () => {
    const now = ctx.status.settings.zone, here = zone();
    const names = [...new Set([here, now, 'UTC', ...(Intl.supportedValuesOf?.('timeZone') || [])])].filter(Boolean);
    const ok = await dialog('Time zone', (close) => {
      const f = field('Time zone', { value: now || here, options: names.map((n) => [n, n.replaceAll('_', ' ') + (n === here ? ' (this browser)' : '')]) });
      return h('form', { onsubmit: act(async () => { try { await api('POST', '/api/system/zone', { zone: f.value }); close(true); } catch (e) { if (e.status !== 400) throw e; f.fail(e.message); } }) }, f,
        h('p', { class: 'soft' }, 'Programs that run at a time of day use this. Programs already running notice after they restart.'),
        h('div', { class: 'row end' }, h('button', { type: 'button', class: 'quiet', onclick: () => close() }, 'Cancel'), h('button', { class: 'main' }, 'Save')));
    });
    if (ok) { toast('Saved'); ctx.refresh(); }
  });

  const pickBackup = h('input', { type: 'file', accept: '.json,application/json', hidden: true, onchange: async () => {
    const f = pickBackup.files[0];
    pickBackup.value = '';
    if (!f) return;
    let b;
    try { b = JSON.parse(await f.text()); } catch { /* handled below */ }
    if (!b?.keyhole || !b.settings?.name) return toast("That isn't a settings backup from Keyhole.", true);
    const t = b.settings;
    const done = await dialog('Restore these settings?', (close) => {
      const pw = field('Owner password', { type: 'password', autocomplete: 'current-password' });
      return h('form', { onsubmit: act(async () => {
        try { close(await api('POST', '/api/system/restore', { password: pw.value, backup: b }, { timeout: 30000 })); } catch (e) { if (e.kind === 'password' || e.kind === 'wait') return pw.fail(e.message); throw e; }
      }) }, h('p', {}, `“${t.name}”, saved ${new Date(b.made).toLocaleDateString([], { day: 'numeric', month: 'long', year: 'numeric' })}, with ${t.programs?.length || 0} programs. It replaces the name, Wi-Fi, programs and pins on this board. The owner password and your files stay as they are.`), pw,
        h('div', { class: 'row end' }, h('button', { type: 'button', class: 'quiet', onclick: () => close() }, 'Cancel'), h('button', { class: 'main' }, 'Restore')));
    });
    if (done) ctx.waitFor('Restoring', done.moved ? `Join “${done.ssid}” with the password it had when the backup was made. This page comes back once you're on it.` : 'The Wi-Fi restarts, and then this page comes back by itself.');
  } });

  const theme = h('div', {});
  const drawTheme = () => {
    const now = document.documentElement.dataset.theme || '';
    fill(theme, choice('Appearance', now, [['', 'Match this device'], ['light', 'Light'], ['dark', 'Dark']], (v) => {
      if (v) document.documentElement.dataset.theme = v; else delete document.documentElement.dataset.theme;
      try { if (v) localStorage.setItem('theme', v); else localStorage.removeItem('theme'); } catch { /* storage is blocked */ }
      drawTheme();
    }));
  };
  drawTheme();
  const zoneText = h('p', {}), battery = h('p', { class: 'hint' });

  const temp = dayChart('Temperature', ' °C', { floor: 20, ceiling: 80 }), cpu = dayChart('Processor', '%'), mem = dayChart('Memory', '%');
  const table = h('div', { class: 'scroll' });
  let polled = 0;
  const day = async () => { try { const d = await api('GET', '/api/history'); if (stopped) return; temp.set(d.temp.some((x) => x > 0) ? d.temp : []); cpu.set(d.cpu); mem.set(d.mem); fill(table, d.cpu.length ? dayTable(d) : h('p', { class: 'soft' }, 'The first readings appear within a minute.')); } catch { /* the frame reports it */ } };

  const restart = act(async () => {
    if (!await confirm('Restart now?', 'Programs stop, and Wi-Fi goes away for under a minute.', 'Restart')) return;
    await api('POST', '/api/system/restart', {});
    ctx.waitFor('Restarting', "Your device should rejoin Keyhole's network by itself. If this page doesn't come back, check that it did.");
  });

  const off = act(async () => {
    if (!await confirm('Turn off?', 'To start it again, unplug the power and plug it back in.', 'Turn off')) return;
    await api('POST', '/api/system/off', {});
    fill(document.getElementById('root'), h('div', { class: 'waiting' }, h('h1', {}, 'Turning off'), h('p', {}, 'Wait until the green light on the board stops blinking and goes out. Then you can unplug it.')));
  });

  const erase = act(async () => {
    const ok = await dialog('Erase everything?', (close) => {
      const pw = field('Owner password', { type: 'password', autocomplete: 'current-password' });
      return h('form', { onsubmit: act(async () => {
        try { await api('POST', '/api/system/erase', { password: pw.value }, { timeout: 30000 }); } catch (e) { if (e.kind === 'password' || e.kind === 'wait') return pw.fail(e.message); throw e; }
        close(true);
      }) }, h('p', {}, 'All files, programs, pins, passwords and Wi-Fi settings on this board are deleted, and it goes back to how it was when new. This can’t be undone.'), pw,
        h('div', { class: 'row end' }, h('button', { type: 'button', class: 'quiet', onclick: () => close() }, 'Cancel'), h('button', { class: 'danger' }, 'Erase everything')));
    });
    if (ok) fill(document.getElementById('root'), h('div', { class: 'waiting' }, h('h1', {}, 'Erasing'), h('p', {}, 'When it is done, the board starts up like new. Look for its original Wi-Fi network, whose name starts with Keyhole, and set it up again.')));
  });

  const pick = h('input', { type: 'file', accept: '.khu', hidden: true, onchange: async () => {
    const f = pick.files[0];
    pick.value = '';
    if (!f) return;
    if (!f.name.endsWith('.khu')) return toast("That isn't a Keyhole OS update. The file's name ends in .khu.", true);
    const s = send('/api/system/update', f, (p) => { sending.p = p; draw(ctx.status); });
    sending = { p: 0, stop: s.cancel };
    draw(ctx.status);
    try { await s.done; toast('The update is ready to start'); } catch (e) { if (e.kind !== 'cancelled') toast(e.message, true); }
    sending = null;
    ctx.refresh();
    if (!stopped) draw(ctx.status);
  } });

  const startUpdate = act(async () => {
    await api('POST', '/api/system/update/start', {});
    ctx.waitFor('Starting the new version', 'This takes about a minute. If the new version has trouble, Keyhole goes back to the old one by itself.');
  });

  let was = '';
  function draw(s) {
    const u = s.update, key = JSON.stringify([sending && Math.floor(sending.p * 100), u, s.version]);
    if (key === was) return;
    was = key;
    if (sending) {
      const p = sending.p;
      return fill(upd, h('p', { class: 'row apart' }, p < 1 ? `Sending it to Keyhole, ${Math.floor(p * 100)}%` : 'Checking it and saving it to the SD card', p < 1 && h('button', { class: 'text', onclick: () => sending.stop() }, 'Cancel')), h('progress', { max: 1, value: p < 1 ? p : null }));
    }
    const waiting = u.last?.state === 'ready';
    fill(upd, h('p', {}, u.trial ? `Trying out version ${s.version}. It is kept once it has run well for a minute.` : waiting ? `Version ${u.last.to} is ready. Starting it restarts the board.` : `This is version ${s.version}.`),
      !waiting && !u.trial && h('p', { class: 'soft' }, "Updates come as a file ending in .khu. Your files and settings stay, and if a new version doesn't start properly, Keyhole goes back to this one."),
      h('div', { class: 'row' }, waiting && h('button', { class: 'main', onclick: startUpdate }, 'Start it now'), !u.trial && h('button', { onclick: () => pick.click() }, waiting ? 'Use a different file' : 'Choose an update file')));
  }

  const light = toggle('Status light', !ctx.status.settings.lightOff, async (on) => { await api('POST', '/api/system/light', { off: !on }); ctx.refresh(); }, 'The green light stays on while Keyhole is running well.');

  const tell = notifications();

  const sec = (title, ...kids) => h('section', {}, h('h2', {}, title), kids);
  el.append(h('header', {}, h('h1', {}, 'System')),
    h('section', { class: 'today' }, h('h2', {}, 'The last day'), h('div', { class: 'charts' }, temp.el, cpu.el, mem.el), h('details', {}, h('summary', {}, 'Show the numbers'), table)),
    h('div', { class: 'panels' },
      sec('This board', facts),
      sec('Name', h('form', { onsubmit: saveName }, name, tags, h('button', { class: 'main' }, 'Save'))),
      sec('Update', upd, pick),
      sec('Backup', h('p', { class: 'soft' }, 'SD cards wear out. Keep a copy of your settings, and a copy of your files, somewhere else. The settings file has your Wi-Fi passwords in it.'),
        h('div', { class: 'row' }, h('a', { class: 'button', href: '/api/system/backup' }, 'Save settings'), h('a', { class: 'button', href: '/api/files/get?path=' }, 'Save all files'), h('button', { class: 'quiet', onclick: () => pickBackup.click() }, 'Restore settings')), pickBackup),
      tell.el,
      sec('Clock', zoneText, battery, h('div', { class: 'row' }, h('button', { onclick: setZone }, 'Change time zone'))),
      sec('Appearance', theme, light),
      sec('Owner', h('div', { class: 'row' }, h('button', { onclick: password }, 'Change the owner password'),
        h('button', { onclick: act(async () => { await api('POST', '/api/signout', {}); location.hash = ''; location.reload(); }) }, 'Sign out'))),
      sec('If something is wrong', h('p', { class: 'soft' }, 'The report has the log and technical details, without your passwords.'),
        h('div', { class: 'row' }, h('button', { onclick: showLog }, 'Show the log'), h('a', { class: 'button', href: '/api/system/report' }, 'Download a report'))),
      sec('Power', h('p', { class: 'soft' }, 'Turn it off here before unplugging it, so nothing is lost halfway through being saved.'),
        h('div', { class: 'row' }, h('button', { onclick: restart }, 'Restart'), h('button', { onclick: off }, 'Turn off'))),
      sec('Start over', h('p', { class: 'soft' }, 'Erases everything you have put on this board.'), h('div', { class: 'row' }, h('button', { class: 'badtext', onclick: erase }, 'Erase everything')))),
    h('p', { class: 'soft credits' }, h('a', { href: '/credits.txt', target: '_blank' }, 'Credits and licenses')));

  return {
    update(s) {
      ctx.status = s;
      const q = s.health;
      const row = (k, v, bad) => v && [h('dt', {}, k), h('dd', { class: bad ? 'badtext' : null }, v)];
      fill(facts, row('Board', s.board.model), row('Processor', `${q.cpu}% busy${q.mhz ? `, ${q.cores > 1 ? q.cores + ' cores' : '1 core'} at ${q.mhz} MHz` : ''}`),
        q.temp > 0 && row('Temperature', `${Math.round(q.temp)} °C${q.hot ? ', slowed down to cool off' : ''}`, q.hot),
        row('Memory', `${bytes(q.memUsed)} of ${bytes(q.memTotal)} used`), row('Storage', `${bytes(q.diskFree)} of ${bytes(q.diskTotal)} free`, q.diskFree < 2e8),
        row('Power', q.weakPower ? 'Too weak right now' : q.hadWeak ? 'Dipped since the last start' : 'Steady', q.weakPower), row('Running for', span(q.uptime)));
      light.set(!s.settings.lightOff);
      const z = s.settings.zone, at = new Date(s.now).toLocaleString([], { weekday: 'long', hour: 'numeric', minute: '2-digit', timeZone: z || 'UTC' });
      battery.textContent = s.clockModule ? `The ${s.clockModule} on the pins keeps the time while the board is off.` : '';
      zoneText.textContent = z ? `It is ${at} in ${z.split('/').at(-1).replaceAll('_', ' ')}.` : `It is ${at}, UTC. Choose where this board is, so programs run at the right time.`;
      if (Date.now() - polled > 55000) { polled = Date.now(); day(); tell.load(); }
      draw(s);
    },
    destroy() { stopped = true; for (const c of [temp, cpu, mem]) c.destroy(); sending?.stop(); document.documentElement.dataset.tag = ctx.status.tag; },
  };
}
