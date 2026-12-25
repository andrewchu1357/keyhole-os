import { h, api, act, field, toggle, toast, dialog, confirm, more, drawer, bytes, span } from '../ui.js';

const state = (a) => (!a.on ? ['', 'Off'] : a.ready ? ['on', `Running for ${span(a.since)}`] : !a.running && a.note ? ['bad', a.note] : ['busy', a.memory > 20 ? 'Starting. That can take a minute the first time.' : 'Starting']);

export default function apps(el, ctx) {
  const list = h('div', { class: 'panels' });
  el.append(h('header', {}, h('h1', {}, 'Apps'), h('p', { class: 'soft' }, 'Extras that come with Keyhole OS and are updated along with it. They take no memory until you turn them on.')), list);
  const draw = drawer(), cards = {};
  let stopped = false;

  /** The questions an app has. Resolves to true once saved. */
  const settings = (a, on) => dialog(a.name, (close) => {
    const fields = a.settings.map((x) => {
      const f = field(x.label, x.kind === 'choice' ? { options: x.options, value: a.values[x.key] || x.default }
        : { type: x.kind === 'password' ? 'password' : 'text', value: x.kind === 'password' ? '' : a.values[x.key] || '', autocomplete: x.kind === 'password' ? 'new-password' : 'off', placeholder: a.set[x.key] ? 'Unchanged' : '' }, x.hint);
      return { x, f };
    });
    let group = '';
    return h('form', { onsubmit: act(async () => {
      try {
        await api('POST', '/api/apps/' + a.id, { on, settings: Object.fromEntries(fields.map(({ x, f }) => [x.key, f.value])) }, { timeout: 30000 });
        close(true);
      } catch (e) {
        if (e.status !== 400) throw e;
        (fields.find(({ x }) => e.message.startsWith(x.label)) || fields[0]).f.fail(e.message);
      }
    }) }, fields.map(({ x, f }) => { const title = (x.group || '') !== group && h('h3', { class: 'group' }, x.group); group = x.group || ''; return [title, f]; }),
    h('div', { class: 'row end' }, h('button', { type: 'button', class: 'quiet', onclick: () => close() }, 'Cancel'), h('button', { class: 'main' }, on && !a.on ? 'Turn on' : 'Save')));
  });

  const flip = (a) => async (on) => {
    if (on && a.settings.some((x) => x.needed && !a.set[x.key] && !a.values[x.key])) {
      if (!await settings(a, true)) { cards[a.id].set(false, true); return; }
    } else await api('POST', '/api/apps/' + a.id, { on }, { timeout: 30000 });
    ctx.refresh();
    load();
  };

  const log = (a) => act(async () => {
    const { text } = await api('GET', `/api/apps/${a.id}/log`);
    await dialog(a.name, (close) => [h('pre', { class: 'log', tabindex: '0' }, text || 'It hasn’t said anything yet.'), h('div', { class: 'row end' }, h('button', { onclick: () => close() }, 'Close'))], { wide: true });
  })();

  const wipe = (a) => act(async () => {
    if (!await confirm(`Delete everything ${a.name} has stored?`, 'Its settings and data go, as if it had never been used.', 'Delete it', { danger: true })) return;
    await api('DELETE', '/api/apps/' + a.id);
    toast('Deleted.');
    load();
  })();

  const card = (a) => {
    let cur = a;
    const line = h('div', {}), foot = h('div', {}), sw = toggle('Turned on', a.on, (on) => flip(cur)(on));
    const box = h('section', { class: 'addon' }, h('div', { class: 'row apart' }, h('h2', {}, a.name), more('Options for ' + a.name, () => [
      a.settings.length > 0 && ['Settings', act(async () => { if (await settings(cur, cur.on)) load(); })],
      ['What it says', () => log(a)], !cur.on && cur.data > 0 && ['Delete its data', () => wipe(cur), 'bad'], ['Its website', () => open(a.site, '_blank', 'noreferrer')]].filter(Boolean))),
    line, h('p', { class: 'soft' }, a.about), sw, foot);
    return { el: box, set(on, now) { if (now) sw.querySelector('input').checked = on; else sw.set(on); }, update(n) {
      cur = n;
      this.set(n.on);
      draw(line, state(n), () => h('p', {}, h('span', { class: 'state ' + state(n)[0] }, state(n)[1])));
      const at = `${location.hostname}:${n.port}`;
      draw(foot, [n.on, n.ready, n.data > 1e6 && bytes(n.data), at], () => [
        n.ready && n.page && h('div', { class: 'row' }, h('a', { class: 'button main', href: `http://${at}/`, target: '_blank', rel: 'noreferrer' }, 'Open its page')),
        n.ready && !n.page && h('p', { class: 'after' }, 'It answers at ', h('code', {}, at), '.'),
        n.on && n.tips?.map((t) => h('p', { class: 'hint after' }, t)),
        h('p', { class: 'hint after' }, `Version ${n.version}. Uses about ${n.memory} MB of memory while it is on${n.data > 1e6 ? `, and has stored ${bytes(n.data)}` : ''}.`)]);
    } };
  };

  async function load() {
    let items;
    try { items = (await api('GET', '/api/apps')).items; } catch (e) { if (e.status) toast(e.message, true); return; }
    if (stopped) return;
    draw(list, items.map((a) => a.id), () => (items.length ? items.map((a) => (cards[a.id] = card(a)).el) : h('div', { class: 'panel empty' }, h('p', {}, "This version doesn't come with any apps."))));
    for (const a of items) cards[a.id].update(a);
  }
  load();
  return { update(s) { ctx.status = s; load(); }, destroy() { stopped = true; } };
}
