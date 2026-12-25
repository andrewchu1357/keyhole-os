import { h, api, act, field, toggle, toast, dialog, confirm, choice, drawer, ago } from '../ui.js';
import { code } from '../qr.js';

const topic = () => 'keyhole-' + [...crypto.getRandomValues(new Uint8Array(14))].map((n) => 'abcdefghijkmnpqrstuvwxyz23456789'[n % 32]).join('');
const ntfy = 'https://ntfy.sh/';

/** Messages to the owner's phone, on the System page. */
export function notifications() {
  const body = h('div', {}), el = h('section', {}, h('h2', {}, 'Notifications'), body);
  const draw = drawer();

  const test = act(async () => { try { await api('POST', '/api/notify/test', {}, { timeout: 40000 }); toast('Sent. Look at your phone.'); } finally { load(); } });

  const phone = (url) => [
    h('ol', { class: 'steps' },
      h('li', {}, 'Get the free ntfy app on your phone.'),
      h('li', {}, 'In it, subscribe to this topic:', h('p', {}, h('code', {}, url.slice(ntfy.length))),
        // Only this kind of link opens the app, and only on Android.
        h('p', { class: 'hint' }, 'If you are reading this on an Android phone, ', h('a', { href: url.replace('https:', 'ntfy:') }, 'open the topic in the app'), '.'))),
    code(url, "QR code with the address of the topic's web page"),
    h('p', { class: 'hint' }, "The code opens the topic's web page, which saves typing its name on a phone."),
    h('p', { class: 'soft' }, 'Messages pass through ntfy.sh. Anyone who knows the name of the topic can read them, so keep it to yourself.')];

  const setUp = act(async () => {
    const mine = ntfy + topic();
    const ok = await dialog('Notifications', (close) => {
      let way = 'ntfy';
      const box = h('div', {});
      const other = field('Address', { inputmode: 'url', autocomplete: 'off', placeholder: 'https://' }, 'A webhook from Discord or Slack, a topic on an ntfy server of your own, or anything else that takes a message as plain text.');
      const show = () => {
        const pick = choice('Send them to', way, [['ntfy', 'The ntfy app'], ['other', 'Somewhere else']], (v) => { way = v; show(); });
        box.replaceChildren(pick, ...(way === 'ntfy' ? phone(mine) : [other]));
      };
      show();
      return h('form', { onsubmit: act(async () => {
        try { await api('POST', '/api/notify', { url: way === 'ntfy' ? mine : other.value, programs: true, board: true }); } catch (e) { if (e.status !== 400) throw e; return other.fail(e.message); }
        close(true);
      }) }, box, h('div', { class: 'row end' }, h('button', { type: 'button', class: 'quiet', onclick: () => close() }, 'Cancel'), h('button', { class: 'main' }, 'Turn on')));
    });
    if (!ok) return;
    await load();
    await test();
  });

  const off = act(async () => {
    if (!await confirm('Turn off notifications?', 'Keyhole forgets where to send them.', 'Turn off')) return;
    await api('POST', '/api/notify', { url: '', programs: false, board: false });
    load();
  });

  async function load() {
    let q;
    try { q = await api('GET', '/api/notify'); } catch { return; } // the frame reports it
    draw(body, [q.url, q.programs, q.board, q.waiting, q.error, q.last && ago(q.last)], () => {
      if (!q.url) return [h('p', { class: 'soft' }, 'There is no screen on this board, so let it message your phone when something happens.'), h('div', { class: 'row' }, h('button', { onclick: setUp }, 'Set it up'))];
      const save = (key) => (on) => api('POST', '/api/notify', { [key]: on });
      return [
        h('p', {}, h('span', { class: 'state ' + (q.error ? 'bad' : 'on') }, q.error ? `The last one didn't get through: ${q.error}.` : `On, through ${new URL(q.url).hostname}`)),
        q.waiting > 0 ? h('p', { class: 'hint' }, `${q.waiting} waiting. Keyhole keeps trying for 12 hours.`) : q.last > 0 && h('p', { class: 'hint' }, `Last sent ${ago(q.last)} ago.`),
        toggle('When a program fails', q.programs, save('programs')),
        toggle('When the board is in trouble', q.board, save('board'), 'Weak power, heat, a full SD card, a sensor that goes quiet, or Tailscale signing out.'),
        h('p', { class: 'hint after' }, 'From a script: ', h('code', {}, 'keyhole notify "The door is open"')),
        h('div', { class: 'row' }, h('button', { onclick: test }, 'Send a test'),
          q.url.startsWith(ntfy) && h('button', { onclick: () => dialog('Add another phone', (close) => [...phone(q.url), h('div', { class: 'row end' }, h('button', { onclick: () => close() }, 'Close'))]) }, 'Add another phone'),
          h('button', { class: 'quiet', onclick: off }, 'Turn off'))];
    });
  }
  return { el, load };
}
