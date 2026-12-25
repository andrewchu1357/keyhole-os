import { h, fill, api, act, send, toast, dialog, confirm, prompt, icon, bytes, count, more, menu, ApiError } from '../ui.js';
import { editProgram } from './programs.js';

const enc = encodeURIComponent;
const href = (p) => '#/files' + (p ? '/' + p.split('/').map(enc).join('/') : '');
const join = (dir, name) => (dir ? dir + '/' : '') + name;
const TEXT = /(^|\/)(\.[^/]+|[^./]+)$|\.(txt|md|sh|py|js|mjs|json|ya?ml|toml|ini|conf|cfg|csv|tsv|log|html?|css|xml|svg|c|h|cpp|go|rs|lua|pl|rb|service|env|sql)$/i;

function when(sec) {
  const d = new Date(sec * 1000), now = new Date();
  if (d.getFullYear() < 2020) return ''; // written before the clock was set
  if (d.toDateString() === now.toDateString()) return d.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' });
  return d.toLocaleDateString([], { day: 'numeric', month: 'short', year: d.getFullYear() === now.getFullYear() ? undefined : 'numeric' });
}

function checkName(n) {
  if (n.includes('/')) throw new ApiError("Names can't contain a slash.");
  if (n === '.' || n === '..') throw new ApiError('Pick a different name.');
}

const KINDS = [['image', /\.(png|jpe?g|gif|webp|avif|bmp|svg|ico)$/i], ['sound', /\.(mp3|wav|ogg|oga|m4a|flac|aac|opus)$/i], ['film', /\.(mp4|webm|mov|m4v|ogv)$/i]];
const MIME = { svg: 'image/svg+xml', jpg: 'image/jpeg', mp3: 'audio/mpeg', wav: 'audio/wav', m4a: 'audio/mp4', flac: 'audio/flac', mp4: 'video/mp4', m4v: 'video/mp4', mov: 'video/mp4', webm: 'video/webm' };
const kindOf = (f) => (f.dir ? 'folder' : KINDS.find(([, re]) => re.test(f.name))?.[0] || (f.exec ? 'script' : 'file'));
const editable = (f) => !f.dir && f.size <= 512 * 1024;
const VIEW_LIMIT = 60e6; // a preview is held in the browser's memory

export default function files(el, ctx) {
  const dir = ctx.path.filter(Boolean).join('/');
  const list = h('ul', { class: 'panel list files' });
  const uploads = h('div', { class: 'uploads' });
  const pickFiles = h('input', { type: 'file', multiple: true, hidden: true, onchange: () => { upload([...pickFiles.files].map((f) => [f.name, f])); pickFiles.value = ''; } });
  const pickFolder = h('input', { type: 'file', webkitdirectory: true, hidden: true, onchange: () => { upload([...pickFolder.files].map((f) => [f.webkitRelativePath, f])); pickFolder.value = ''; } });
  let items = [], found = null, stopped = false, sort = 'name', down = false;
  const chosen = new Set();
  try { [sort, down] = JSON.parse(sessionStorage.getItem('files-sort')) || [sort, down]; } catch { /* first visit */ }

  const parts = ctx.path.filter(Boolean);
  const title = h('h1', { class: 'crumbs' }, parts.length ? h('a', { href: href('') }, 'Files') : 'Files',
    parts.map((p, i) => [h('span', { class: 'slash', 'aria-hidden': 'true' }, '/'), i === parts.length - 1 ? h('span', { 'aria-current': 'page' }, p) : h('a', { href: href(parts.slice(0, i + 1).join('/')) }, p)]));
  const find = h('input', { type: 'search', placeholder: dir ? 'Search this folder' : 'Search files', 'aria-label': 'Search by name', autocomplete: 'off', oninput: () => search() });
  const addBtn = h('button', { 'aria-haspopup': 'menu', onclick: () => menu(addBtn, [['New file', newFile], ['New folder', newFolder], null, ['Upload a whole folder', () => pickFolder.click()], ['Download everything here', () => { location.href = '/api/files/get?path=' + enc(dir); }]]) }, 'More');
  const bar = h('div', { class: 'row filebar' });

  el.append(h('header', { class: 'row apart' }, title, h('div', { class: 'row' }, h('div', { class: 'finder' }, icon('search'), find), h('button', { class: 'main', onclick: () => pickFiles.click() }, 'Upload'), addBtn)),
    uploads, bar, list, pickFiles, pickFolder);

  const load = async () => {
    try { items = (await api('GET', '/api/files?path=' + enc(dir))).items || []; } catch (e) {
      if (!stopped) fill(list, h('li', {}, h('p', { class: 'empty' }, e.message)));
      return;
    }
    for (const n of chosen) if (!items.some((f) => f.name === n)) chosen.delete(n);
    if (!stopped) draw();
  };

  let turn = 0;
  const search = async () => {
    const q = find.value.trim(), mine = ++turn;
    if (!q) { found = null; draw(); return; }
    await new Promise((r) => setTimeout(r, 250));
    if (mine !== turn || stopped) return;
    try { const r = await api('GET', `/api/files/search?path=${enc(dir)}&q=${enc(q)}`); if (mine === turn) { found = r; draw(); } } catch (e) { toast(e.message, true); }
  };

  const order = { name: (a, b) => a.name.localeCompare(b.name, undefined, { numeric: true }), size: (a, b) => a.size - b.size, mod: (a, b) => a.mod - b.mod };
  const sorter = (key, text) => h('button', { class: 'sorter', 'aria-label': `Sort by ${text.toLowerCase()}`, 'aria-pressed': String(sort === key), onclick: () => {
    if (sort === key) down = !down; else { sort = key; down = key !== 'name'; }
    try { sessionStorage.setItem('files-sort', JSON.stringify([sort, down])); } catch { /* storage is blocked */ }
    draw();
  } }, text, sort === key && h('span', { 'aria-hidden': 'true' }, down ? ' ↓' : ' ↑'));

  // f.path is only there for search results, which can be in any folder.
  const pathOf = (f) => f.path || join(dir, f.name);
  const row = (f) => h('li', { class: chosen.has(f.name) && !f.path ? 'chosen' : null },
    !f.path && h('input', { type: 'checkbox', 'aria-label': 'Choose ' + f.name, checked: chosen.has(f.name), onchange: (e) => { if (e.target.checked) chosen.add(f.name); else chosen.delete(f.name); e.target.closest('li').classList.toggle('chosen', e.target.checked); drawBar(); } }),
    h('button', { class: 'pick', onclick: () => openItem(f) }, icon(kindOf(f)), h('span', { class: 'grow name' }, f.name, f.path?.includes('/') && h('small', {}, 'in ' + f.path.split('/').slice(0, -1).join('/')))),
    h('span', { class: 'size' }, f.dir ? '' : bytes(f.size)), h('span', { class: 'date' }, when(f.mod)), more('Options for ' + f.name, () => options(f)));

  const draw = () => {
    drawBar();
    const show = found ? found.items : items;
    if (!show.length) {
      return fill(list, h('li', {}, h('div', { class: 'empty' }, found ? h('p', {}, `Nothing here has “${find.value.trim()}” in its name.`) : [h('h2', {}, dir ? 'This folder is empty' : 'Nothing here yet'),
        h('p', {}, 'Upload something, or drag files and folders onto this page. Everything you put here stays when Keyhole restarts or updates.')])));
    }
    const sorted = [...show].sort((a, b) => b.dir - a.dir || (down ? -1 : 1) * order[sort](a, b));
    fill(list, h('li', { class: 'top' }, !found && h('input', { type: 'checkbox', 'aria-label': 'Choose everything', checked: chosen.size === items.length, onchange: (e) => { chosen.clear(); if (e.target.checked) for (const f of items) chosen.add(f.name); draw(); } }),
      h('span', { class: 'pick' }, sorter('name', 'Name')), h('span', { class: 'size' }, sorter('size', 'Size')), h('span', { class: 'date' }, sorter('mod', 'Changed')), h('span', { class: 'dots' })),
    sorted.map(row), found && !found.all && h('li', {}, h('p', { class: 'soft' }, 'There are more. Type more of the name to narrow it down.')));
  };

  const drawBar = () => {
    bar.hidden = !chosen.size || !!found;
    fill(bar, h('b', {}, `${count(chosen.size, 'item')} chosen`), h('button', { onclick: act(() => move([...chosen])) }, 'Move'), h('button', { class: 'badtext', onclick: act(() => remove([...chosen])) }, 'Delete'),
      h('button', { class: 'quiet', onclick: () => { chosen.clear(); draw(); } }, 'Clear'));
  };

  const editHref = (f) => '#/edit/' + pathOf(f).split('/').map(enc).join('/');
  const openItem = (f) => {
    if (f.dir) { location.hash = href(pathOf(f)); return; }
    if (['image', 'sound', 'film'].includes(kindOf(f)) && f.size < VIEW_LIMIT) return view(f);
    if (editable(f) && TEXT.test(f.name)) { location.hash = editHref(f); return; }
    dialog(f.name, (close) => [h('p', { class: 'soft' }, `${bytes(f.size)}. There is no preview for this kind of file.`), h('div', { class: 'row end' }, h('button', { class: 'quiet', onclick: () => close() }, 'Close'), editable(f) && h('button', { onclick: () => { close(); location.hash = editHref(f); } }, 'Open as text'), h('button', { class: 'main', onclick: () => { close(); get(f); } }, 'Download'))]);
  };

  const get = (f) => { location.href = '/api/files/get?path=' + enc(pathOf(f)); };
  const go = (fn) => act(fn);

  function options(f) {
    const path = pathOf(f), at = path.split('/').slice(0, -1).join('/');
    return [f.dir ? ['Open', () => openItem(f)] : editable(f) && ['Edit as text', () => { location.hash = editHref(f); }],
      [f.dir ? 'Download as a zip file' : 'Download', () => get(f)],
      !f.dir && ['Run it as a program', go(() => program(f, path))], null,
      ['Rename', go(async () => { if (await prompt('Rename', 'New name', f.name, 'Rename', async (v) => { checkName(v); if (v !== f.name) await api('POST', '/api/files/move', { from: path, to: join(at, v) }); })) again(); })],
      !f.dir && ['Make a copy', go(async () => {
        const n = f.name.replace(/(\.[^.]+)?$/, ' copy$1');
        if (await prompt('Make a copy', 'Name of the copy', n, 'Copy', async (v) => { checkName(v); await api('POST', '/api/files/copy', { from: path, to: join(at, v) }, { timeout: 300000 }); })) again();
      })],
      !f.path && ['Move to another folder', go(() => move([f.name]))],
      !f.dir && [f.exec ? 'Mark as not runnable' : 'Mark as runnable', go(async () => { await api('POST', '/api/files/exec', { path, on: !f.exec }); again(); })], null,
      ['Delete', go(() => remove([f.name], path, f.dir)), 'bad']];
  }
  const again = () => (found ? search() : load());

  async function program(f, path) {
    const run = f.exec ? './' : /\.sh$/.test(f.name) ? 'sh ' : './';
    const q = "'" + path.replaceAll("'", "'\\''") + "'", easy = /^[\w./-]+$/.test(path);
    const cmd = run + (easy ? path : q);
    if (run === './' && !f.exec) await api('POST', '/api/files/exec', { path, on: true });
    if (await editProgram({ name: f.name.replace(/\.[^.]+$/, ''), command: cmd })) location.hash = '#/programs';
  }

  async function remove(names, path, folder) {
    const one = names.length === 1, inside = folder ?? items.some((f) => f.dir && names.includes(f.name));
    if (!await confirm(one ? `Delete ${names[0]}?` : `Delete ${count(names.length, 'item')}?`, (inside ? 'Everything inside folders is deleted too. ' : '') + 'This can’t be undone.', 'Delete', { danger: true })) return;
    await api('POST', '/api/files/delete', { paths: path ? [path] : names.map((n) => join(dir, n)) }, { timeout: 120000 });
    again();
    ctx.refresh();
  }

  async function view(f) {
    const kind = kindOf(f), all = (found ? found.items : [...items].sort(order.name)).filter((x) => kindOf(x) === kind && x.size < VIEW_LIMIT);
    let i = all.findIndex((x) => pathOf(x) === pathOf(f)), url;
    const stage = h('div', { class: 'stage' }), size = h('p', { class: 'soft' });
    let now = 0;
    const show = async () => {
      const x = all[i], mine = ++now;
      const head = stage.closest('dialog')?.querySelector('h2');
      if (head) head.textContent = x.name;
      size.textContent = bytes(x.size) + (all.length > 1 ? `, ${i + 1} of ${all.length}` : '');
      fill(stage, h('p', { class: 'soft' }, 'Opening'));
      try {
        const res = await fetch('/api/files/get?path=' + enc(pathOf(x)));
        if (!res.ok) throw new Error();
        const blob = new Blob([await res.arrayBuffer()], { type: MIME[x.name.split('.').at(-1).toLowerCase()] || '' });
        if (mine !== now) return;
        URL.revokeObjectURL(url);
        url = URL.createObjectURL(blob);
        const bad = () => fill(stage, h('p', { class: 'soft' }, "This browser can't show this file. Download it instead."));
        fill(stage, kind === 'image' ? h('img', { src: url, alt: x.name, onerror: bad }) : h(kind === 'sound' ? 'audio' : 'video', { src: url, controls: true, onerror: bad }));
      } catch { if (mine === now) fill(stage, h('p', { class: 'soft' }, "This file couldn't be opened.")); }
    };
    const step = (d) => { i = (i + d + all.length) % all.length; show(); };
    show();
    await dialog(f.name, (close) => {
      const box = h('div', { class: 'viewer', onkeydown: (e) => { if (all.length > 1 && kind === 'image') { if (e.key === 'ArrowRight') step(1); if (e.key === 'ArrowLeft') step(-1); } } }, size, stage, h('div', { class: 'row end' },
        all.length > 1 && [h('button', { class: 'quiet', onclick: () => step(-1) }, 'Previous'), h('button', { class: 'quiet', onclick: () => step(1) }, 'Next')],
        h('button', { onclick: () => get(all[i]) }, 'Download'), h('button', { class: 'main', onclick: () => close() }, 'Close')));
      return box;
    }, { wide: true });
    now++;
    URL.revokeObjectURL(url);
  }

  async function move(names) {
    const paths = names.map((n) => join(dir, n));
    const to = await dialog(names.length === 1 ? `Move ${names[0]}` : `Move ${count(names.length, 'item')}`, (close) => {
      let at = dir;
      const where = h('p', { class: 'soft' }), box = h('ul', { class: 'list' });
      const here = h('button', { class: 'main', onclick: () => close({ to: at }) }, 'Move here');
      const open = async (p) => {
        at = p;
        where.textContent = 'In ' + (p ? 'Files/' + p : 'Files');
        here.disabled = p === dir;
        try {
          const sub = (await api('GET', '/api/files?path=' + enc(p))).items.filter((x) => x.dir && !paths.includes(join(p, x.name)));
          if (at !== p) return;
          fill(box, p && h('li', {}, h('button', { class: 'pick', onclick: () => open(p.split('/').slice(0, -1).join('/')) }, icon('back'), 'Back')),
            sub.map((x) => h('li', {}, h('button', { class: 'pick', onclick: () => open(join(p, x.name)) }, icon('folder'), x.name))),
            !sub.length && h('li', {}, h('span', { class: 'soft' }, 'No folders in here')));
        } catch (e) { toast(e.message, true); }
      };
      open(dir);
      return [where, box, h('div', { class: 'row end' }, h('button', { class: 'quiet', onclick: () => close() }, 'Cancel'), here)];
    });
    if (!to) return;
    try { for (const n of names) await api('POST', '/api/files/move', { from: join(dir, n), to: join(to.to, n) }); } finally { load(); }
  }

  async function newFolder() {
    if (await prompt('New folder', 'Name', '', 'Create', async (v) => { checkName(v); await api('POST', '/api/files/folder', { path: join(dir, v) }); })) load();
  }

  async function newFile() {
    const n = await prompt('New file', 'Name', '', 'Create', async (v) => { checkName(v); await send('/api/files/upload?path=' + enc(join(dir, v)), new Blob([''])).done; });
    if (n) location.hash = editHref({ name: n });
  }

  /** list holds [name or path inside this folder, file]. */
  async function upload(todo) {
    if (!todo.length) return;
    const many = todo.length > 1;
    const bar = h('progress', { max: 1, value: 0 }), pct = h('span', { class: 'soft' }), name = h('span', { class: 'name' });
    let stop = () => {}, ended = false, done = 0, always = null;
    const total = todo.reduce((n, [, f]) => n + f.size, 0) || 1;
    const line = h('div', { class: 'panel upload' }, h('div', { class: 'row apart' }, name, h('span', { class: 'row' }, pct, h('button', { class: 'text', onclick: () => { ended = true; stop(); } }, 'Cancel'))), bar);
    uploads.append(line);
    let sent = 0;
    try {
      if (total > ctx.status.health.diskFree - 2e7) throw new ApiError(`That is ${bytes(total)}, and only ${bytes(ctx.status.health.diskFree)} is free.`);
      for (const [rel, f] of todo) {
        if (ended) break;
        name.textContent = rel;
        const put = async (replace) => {
          const s = send(`/api/files/upload?path=${enc(join(dir, rel))}${replace ? '&replace=1' : ''}`, f, (p) => { bar.value = (done + p * f.size) / total; pct.textContent = (many ? `${sent + 1} of ${todo.length}, ` : '') + (p < 1 ? Math.floor(bar.value * 100) + '%' : 'saving'); });
          stop = s.cancel;
          await s.done;
        };
        try { await put(always === true); sent++; } catch (e) {
          if (e.kind !== 'exists') throw e;
          let yes = always;
          if (yes === null) {
            yes = await dialog(`Replace ${rel}?`, (close) => [h('p', {}, 'There is already a file with that name.'), h('div', { class: 'row end' },
              h('button', { class: 'quiet', onclick: () => close(false) }, 'Skip it'), many && h('button', { onclick: () => close('all') }, 'Replace all'), h('button', { class: 'main', onclick: () => close(true) }, 'Replace'))]);
            if (yes === 'all') always = true;
          }
          if (yes) { await put(true); sent++; }
        }
        done += f.size;
      }
      if (sent && !ended) toast(sent === 1 ? `${todo.at(-1)[0]} uploaded` : `${count(sent, 'file')} uploaded`);
    } catch (e) { if (e.kind !== 'cancelled') toast(e.message || "The upload didn't finish.", true); }
    line.remove();
    ctx.refresh();
    if (!stopped) load();
  }

  // A dropped folder has to be read one level at a time.
  async function walk(entry, at = '') {
    if (entry.isFile) return [[at + entry.name, await new Promise((ok, no) => { entry.file(ok, no); })]];
    const r = entry.createReader(), out = [];
    for (;;) {
      const some = await new Promise((ok, no) => { r.readEntries(ok, no); });
      if (!some.length) return out;
      for (const e of some) out.push(...await walk(e, `${at}${entry.name}/`));
    }
  }

  let depth = 0;
  const main = el.closest('main');
  const drag = {
    dragenter: (e) => { if (e.dataTransfer?.types.includes('Files')) { depth++; el.classList.add('drop'); } },
    dragleave: () => { if (--depth <= 0) { depth = 0; el.classList.remove('drop'); } },
    dragover: (e) => { if (e.dataTransfer?.types.includes('Files')) e.preventDefault(); },
    drop: act(async (e) => {
      depth = 0;
      el.classList.remove('drop');
      const got = [...e.dataTransfer.items].filter((i) => i.kind === 'file').map((i) => i.webkitGetAsEntry?.() || i.getAsFile()).filter(Boolean);
      const todo = [];
      for (const g of got) todo.push(...(g instanceof File ? [[g.name, g]] : await walk(g)));
      if (got.length && !todo.length) toast('There were no files in that folder.', true);
      upload(todo);
    }),
  };
  for (const [k, f] of Object.entries(drag)) main.addEventListener(k, f);
  load();
  return {
    update(s) { ctx.status = s; },
    destroy() { stopped = true; for (const [k, f] of Object.entries(drag)) main.removeEventListener(k, f); },
  };
}
