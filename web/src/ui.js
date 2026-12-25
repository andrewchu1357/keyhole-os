// Small helpers shared by every page.

/** Build an element. Text is always set as text, never as HTML. */
export function h(tag, props, ...kids) {
  const el = document.createElement(tag);
  for (const [k, v] of Object.entries(props || {})) {
    if (v == null || v === false) continue;
    if (k.startsWith('on')) el.addEventListener(k.slice(2), v);
    else if (k === 'class') el.className = v;
    else if (k === 'value') el.value = v;
    else if (k === 'checked') el.checked = v;
    else el.setAttribute(k, v === true ? '' : v);
  }
  put(el, kids);
  return el;
}

function put(el, kids) {
  for (const k of kids.flat(Infinity)) {
    if (k == null || k === false) continue;
    el.append(k instanceof Node ? k : String(k));
  }
}

/** Replace an element's contents. */
export function fill(el, ...kids) {
  el.replaceChildren();
  put(el, kids);
  return el;
}

export function svg(tag, props, ...kids) {
  const el = document.createElementNS('http://www.w3.org/2000/svg', tag);
  for (const [k, v] of Object.entries(props || {})) if (v != null && v !== false) el.setAttribute(k, v);
  put(el, kids);
  return el;
}

export class ApiError extends Error {
  constructor(message, status, kind) {
    super(message);
    this.status = status;
    this.kind = kind;
  }
}

// What a page asks for whenever the status comes in, it gets together with the
// next status. That makes one request out of three or four.
let along = null;
export function takeIn(brought, update) {
  const asked = new Set();
  along = { brought, asked };
  try { update(); } finally { along = null; }
  return [...asked].filter((p) => /^\/api\/[a-z/]+$/.test(p)).map((p) => p.slice(5));
}

/** Call Keyhole. Throws ApiError; status 0 means it couldn't be reached. */
export async function api(method, path, body, { timeout = 12000 } = {}) {
  if (along && method === 'GET') {
    along.asked.add(path);
    if (along.brought?.[path]) return along.brought[path];
  }
  const stop = new AbortController();
  const t = setTimeout(() => stop.abort(), timeout);
  let res, data;
  try {
    res = await fetch(path, {
      method,
      signal: stop.signal,
      headers: body === undefined ? {} : { 'Content-Type': 'application/json' },
      body: body === undefined ? undefined : JSON.stringify(body),
    });
    data = await res.json();
  } catch {
    throw new ApiError("Can't reach this Keyhole. Check you're still on its network.", 0, 'offline');
  } finally {
    clearTimeout(t);
  }
  if (!res.ok) {
    if (data.kind === 'signin') location.reload();
    throw new ApiError(data.error || 'Something went wrong.', res.status, data.kind);
  }
  return data;
}

/** Send a file, reporting progress from 0 to 1. */
export function send(path, blob, onProgress) {
  const x = new XMLHttpRequest();
  const done = new Promise((ok, fail) => {
    x.open('PUT', path);
    x.upload.onprogress = (e) => e.lengthComputable && onProgress?.(e.loaded / e.total);
    x.onload = () => {
      let d = {};
      try { d = JSON.parse(x.responseText); } catch { /* not JSON */ }
      if (x.status < 300) ok(d);
      else fail(new ApiError(d.error || 'The upload failed.', x.status, d.kind));
    };
    x.onerror = () => fail(new ApiError('The connection dropped during the upload.', 0, 'offline'));
    x.onabort = () => fail(new ApiError('Upload cancelled.', 0, 'cancelled'));
    x.send(blob);
  });
  return { done, cancel: () => x.abort() };
}

export function toast(text, bad) {
  const t = h('div', { class: 'toast' + (bad ? ' bad' : '') }, text);
  document.getElementById('toasts').append(t);
  setTimeout(() => t.classList.add('gone'), bad ? 7000 : 3500);
  setTimeout(() => t.remove(), bad ? 7400 : 3900);
}

/** Run an action from a button: block double presses and show any error. */
export function act(fn) {
  return async (e) => {
    if (e instanceof Event) e.preventDefault();
    const b = e?.submitter || (e instanceof Event ? e.currentTarget : null);
    if (b?.getAttribute?.('aria-busy') === 'true') return;
    b?.setAttribute?.('aria-busy', 'true');
    try {
      await fn(e);
    } catch (err) {
      if (err instanceof ApiError) toast(err.message, true);
      else { console.error(err); toast('Something went wrong on this page. Reload it and try again.', true); }
    } finally {
      b?.removeAttribute?.('aria-busy');
    }
  };
}

let ids = 0;

/** A labelled input. Returns the wrapper with .input, .value and .fail(). */
export function field(label, props = {}, hint) {
  const id = 'f' + ++ids;
  const { options, reveal, ...rest } = props;
  const input = options
    ? h('select', { id, ...rest }, options.map(([v, t]) => h('option', { value: v }, t)))
    : h(props.type === 'area' ? 'textarea' : 'input', { id, autocapitalize: 'off', autocorrect: 'off', spellcheck: 'false', ...rest, type: props.type === 'area' ? null : props.type || 'text' });
  if (options && props.value != null) input.value = props.value;
  const err = h('p', { class: 'err', id: id + 'e', role: 'alert' });
  input.setAttribute('aria-describedby', id + 'h ' + id + 'e');
  let box = input;
  if (props.type === 'password') {
    const b = h('button', { type: 'button', class: 'show', onclick: () => {
      const hid = input.type === 'password';
      input.type = hid ? 'text' : 'password';
      b.textContent = hid ? 'Hide' : 'Show';
    } }, 'Show');
    box = h('div', { class: 'with-show' }, input, b);
  }
  const el = h('div', { class: 'field' }, h('label', { for: id }, label), hint && h('p', { class: 'hint', id: id + 'h' }, hint), box, err);
  el.input = input;
  Object.defineProperty(el, 'value', { get: () => input.value, set: (v) => { input.value = v; } });
  el.fail = (msg) => {
    err.textContent = msg || '';
    input.setAttribute('aria-invalid', msg ? 'true' : 'false');
    if (msg) input.focus();
  };
  input.addEventListener('input', () => el.fail(''));
  return el;
}

/** An on/off switch that saves as soon as it is flipped. */
export function toggle(label, on, save, hint) {
  const id = 'f' + ++ids;
  const input = h('input', { type: 'checkbox', role: 'switch', id, checked: on, onchange: async () => {
    input.disabled = true;
    try { await save(input.checked); } catch (e) { input.checked = !input.checked; toast(e.message, true); }
    input.disabled = false;
  } });
  const el = h('div', { class: 'toggle' }, h('div', {}, h('label', { for: id }, label), hint && h('p', { class: 'hint' }, hint)), input);
  el.set = (v) => { if (document.activeElement !== input && !input.disabled) input.checked = v; };
  return el;
}

/** Open a dialog. build(close) returns its contents; resolves with close's argument. */
export function dialog(title, build, { wide } = {}) {
  return new Promise((done) => {
    let result;
    const close = (v) => { result = v; d.close(); };
    const d = h('dialog', { class: wide ? 'wide' : null, 'aria-label': title });
    d.addEventListener('close', () => { d.remove(); done(result); });
    // A press outside closes it, unless something may have been typed in it.
    // Where the press began matters: selecting text can end outside.
    d.addEventListener('pointerdown', (e) => { if (e.target === d && !d.querySelector('input, textarea, select')) close(); });
    fill(d, h('div', { class: 'dlg' }, h('h2', {}, title), build(close)));
    document.body.append(d);
    d.showModal();
  });
}

/** Close whatever is open, because the page under it is going away. */
export function closeDialogs() { for (const d of document.querySelectorAll('dialog')) d.close(); }

/**
 * A menu that drops from a button, or slides up from the bottom of a phone.
 * items: [text, action, 'bad'?], with null for a dividing line.
 */
export function menu(button, items) {
  const d = h('dialog', { class: 'menu', role: 'menu', 'aria-label': button.getAttribute('aria-label') });
  fill(d, items.filter((i) => i !== false).map((i) => (i ? h('button', { role: 'menuitem', class: i[2] === 'bad' ? 'badtext' : null, onclick: () => { d.close(); i[1](); } }, i[0]) : h('hr'))));
  d.addEventListener('pointerdown', (e) => { if (e.target === d) { const r = d.getBoundingClientRect(); if (e.clientX < r.left || e.clientX > r.right || e.clientY < r.top || e.clientY > r.bottom) d.close(); } });
  d.addEventListener('close', () => { d.remove(); button.setAttribute('aria-expanded', 'false'); });
  d.addEventListener('keydown', (e) => {
    const all = [...d.querySelectorAll('button')], step = { ArrowDown: 1, ArrowUp: -1 }[e.key];
    if (step) { e.preventDefault(); all[(all.indexOf(document.activeElement) + step + all.length) % all.length].focus(); }
  });
  document.body.append(d);
  button.setAttribute('aria-expanded', 'true');
  d.showModal();
  if (innerWidth > 759) {
    const b = button.getBoundingClientRect(), r = d.getBoundingClientRect();
    d.style.left = Math.max(8, Math.min(b.right - r.width, innerWidth - r.width - 8)) + 'px';
    d.style.top = (b.bottom + r.height + 12 > innerHeight ? Math.max(8, b.top - r.height - 4) : b.bottom + 4) + 'px';
  }
}

/** The three dots that open a menu. items is called when it opens. */
export function more(label, items) {
  const b = h('button', { type: 'button', class: 'quiet dots', 'aria-label': label, 'aria-haspopup': 'menu', onclick: (e) => { e.stopPropagation(); menu(b, items()); } }, icon('more'));
  return b;
}

/** Choose one of a few things. onpick may be async. */
export function choice(label, value, options, onpick) {
  return h('div', { class: 'seg', role: 'group', 'aria-label': label }, options.map(([v, t]) =>
    h('button', { type: 'button', 'aria-pressed': String(v === value), onclick: act(async () => { if (v !== value) await onpick(v); }) }, t)));
}

/** Ask before doing something that can't be undone. */
export function confirm(title, text, yes, { danger } = {}) {
  return dialog(title, (close) => [
    h('p', {}, text),
    h('div', { class: 'row end' },
      h('button', { type: 'button', class: 'quiet', onclick: () => close(false) }, 'Cancel'),
      h('button', { type: 'button', class: danger ? 'danger' : 'main', onclick: () => close(true), autofocus: !danger }, yes)),
  ]);
}

/** Ask for one line of text. */
export function prompt(title, label, value, yes, check) {
  return dialog(title, (close) => {
    const f = field(label, { value, autofocus: true });
    requestAnimationFrame(() => {
      f.input.focus();
      const dot = value ? value.lastIndexOf('.') : -1;
      f.input.setSelectionRange(0, dot > 0 ? dot : value?.length || 0);
    });
    return h('form', { onsubmit: act(async () => {
      const v = f.value.trim();
      if (!v) return f.fail('Type a name first.');
      try { await check(v); close(v); } catch (e) { f.fail(e.message); }
    }) }, f, h('div', { class: 'row end' },
      h('button', { type: 'button', class: 'quiet', onclick: () => close() }, 'Cancel'),
      h('button', { class: 'main' }, yes)));
  });
}

export function bytes(n) {
  if (n < 1000) return n + ' B';
  for (const u of ['KB', 'MB', 'GB', 'TB']) {
    n /= 1000;
    if (n < 999.5 || u === 'TB') return (n < 10 ? n.toFixed(1) : Math.round(n)) + ' ' + u;
  }
}

export function span(sec) {
  const m = Math.floor(sec / 60), hr = Math.floor(m / 60), d = Math.floor(hr / 24);
  const s = (n, w) => `${n} ${w}${n === 1 ? '' : 's'}`;
  if (d) return s(d, 'day') + (hr % 24 ? ' ' + s(hr % 24, 'hour') : '');
  if (hr) return s(hr, 'hour') + (m % 60 ? ' ' + s(m % 60, 'minute') : '');
  if (m) return s(m, 'minute');
  return 'less than a minute';
}

/** How long ago a time in seconds since 1970 was, in words. */
export const ago = (at) => span(Math.max(0, Date.now() / 1000 - at)).split(' ').slice(0, 2).join(' ').replace('less than', 'less than a minute');

/**
 * Makes draw(box, key, build), which fills a box again only when what it
 * shows has changed, so that buttons in it don't lose focus.
 */
export function drawer() {
  const last = new Map();
  return (box, key, build) => {
    const k = JSON.stringify(key);
    if (last.get(box) === k) return;
    last.set(box, k);
    const i = box.contains(document.activeElement) ? [...box.querySelectorAll('button, a, input, select')].indexOf(document.activeElement) : -1;
    fill(box, build());
    if (i >= 0) box.querySelectorAll('button, a, input, select')[i]?.focus();
  };
}

export const count = (n, w, many = w + 's') => `${n} ${n === 1 ? w : many}`;

/** Wi-Fi strength as four bars, with words for screen readers. */
export function bars(dbm) {
  const n = dbm >= -55 ? 4 : dbm >= -66 ? 3 : dbm >= -76 ? 2 : 1;
  return svg('svg', { class: 'bars', viewBox: '0 0 19 14', role: 'img', 'aria-label': ['', 'Weak', 'Fair', 'Good', 'Strong'][n] + ' signal' },
    [1, 2, 3, 4].map((i) => svg('rect', { x: (i - 1) * 5, y: 14 - i * 3.5, width: 4, height: i * 3.5, class: i <= n ? 'on' : '' })));
}

const icons = {
  folder: 'M3 6.500A1.500 1.500 0 0 1 4.500 5H9l2 2.500h8.500A1.500 1.500 0 0 1 21 9v8.500a1.500 1.500 0 0 1-1.500 1.500h-15A1.500 1.500 0 0 1 3 17.500z',
  file: 'M6 3.500h8l4.500 4.500v12a.5.5 0 0 1-.5.5H6a.5.5 0 0 1-.5-.5V4a.5.5 0 0 1 .5-.5zM14 3.500V8h4.500',
  script: 'M6 3.500h8l4.500 4.500v12a.5.5 0 0 1-.5.5H6a.5.5 0 0 1-.5-.5V4a.5.5 0 0 1 .5-.5zM9 11l2.500 2.250L9 15.500M13 16h3',
  more: 'M12 5.500v.01M12 12v.01M12 18.500v.01',
  back: 'M14.500 5l-7 7 7 7',
  image: 'M4 5h16v14H4zM4 16l4.500-4.500 3.500 3.500 3-3L20 16.500M9 9v.01',
  sound: 'M9 18a2.500 2.500 0 1 1-2.500-2.500H9zm0 0V6l10-2v11m0 0a2.500 2.500 0 1 1-2.500-2.500H19',
  film: 'M4 5.500h16v13H4zM10 9.500l4.500 2.500-4.500 2.500z',
  search: 'M10.500 17a6.500 6.500 0 1 0 0-13 6.500 6.500 0 0 0 0 13zM15.500 15.500L20 20',
  plus: 'M12 5v14M5 12h14',
  close: 'M6 6l12 12M18 6L6 18',
  board: 'M3 7.500A1.500 1.500 0 0 1 4.500 6h15A1.500 1.500 0 0 1 21 7.500v9a1.500 1.500 0 0 1-1.500 1.500h-15A1.500 1.500 0 0 1 3 16.500zM9 10.500h5v4H9zM6 8.500v.01M17.500 9v5.500',
  hotspot: 'M4 10a11.500 11.500 0 0 1 16 0M6.800 13a7.500 7.500 0 0 1 10.400 0M9.600 16a3.500 3.500 0 0 1 4.800 0M12 19v.01',
  network: 'M9 3.500v5M15 3.500v5M6.500 8.500h11v4a5.500 5.500 0 0 1-11 0zM12 18v3',
  programs: 'M4 5.500h16v13H4zM10 9v6l5-3z',
  pins: 'M8 4v5M12 4v5M16 4v5M5.500 9h13v6h-13zM8 15v5M12 15v5M16 15v5',
  sensors: 'M10 14.500V5a2 2 0 0 1 4 0v9.500a4 4 0 1 1-4 0zM12 9v8M17 6h2.500M17 9.500h2.500',
  apps: 'M4.500 4.500h6v6h-6zM13.500 4.500h6v6h-6zM4.500 13.500h6v6h-6zM16.500 13.500v6M13.500 16.500h6',
  terminal: 'M3.500 5h17v14h-17zM7 9.500l3 2.500-3 2.500M12.500 15H17',
  system: 'M4 7h9M17 7h3M4 12h3M11 12h9M4 17h10M18 17h2M15 5v4M9 10v4M16 15v4',
  lock: 'M7 10.500V8a5 5 0 0 1 10 0v2.500M5.500 10.500h13v9h-13z',
};
export function icon(name) {
  return svg('svg', { class: 'icon ' + name, viewBox: '0 0 24 24', 'aria-hidden': 'true' }, svg('path', { d: icons[name] }));
}

/** The outline of a keyhole, s times its usual size, with its middle at x, y. */
export function keyhole(x = 50, y = 52, s = 1) {
  const p = (a, b) => `${(x + (a - 50) * s).toFixed(2)} ${(y + (b - 52) * s).toFixed(2)}`, r = `${27 * s} ${27 * s} 0 0 0 `;
  return `M${p(50, 8)}A${r}${p(36.7, 58.5)}L${p(28, 96)}L${p(72, 96)}L${p(63.3, 58.5)}A${r}${p(50, 8)}z`;
}

/** The device's name tag. */
export function tag(name, colour, big) {
  return h('span', { class: 'fob' + (big ? ' big' : ''), 'data-tag': colour }, h('i', { 'aria-hidden': 'true' }), h('b', {}, name));
}
export function useTag(colour) { document.documentElement.dataset.tag = colour; }

export const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

// An open page that nobody has touched for three minutes looks less often,
// until somebody does.
let touched = Date.now();
const napping = new Set();
export const leftAlone = () => Date.now() - touched > 180000;
for (const kind of ['pointerdown', 'pointermove', 'touchmove', 'keydown', 'wheel']) {
  addEventListener(kind, (e) => {
    if (kind === 'pointermove' && !e.movementX && !e.movementY) return; // the page moved, not the pointer
    const was = leftAlone();
    touched = Date.now();
    if (was) for (const up of napping) up();
  }, { passive: true, capture: true });
}

/** Wait before looking again: `ms`, or `long` while the page is left alone. */
export const pause = (ms, long = 15000) => new Promise((r) => {
  const up = () => { clearTimeout(t); napping.delete(up); r(); }, t = setTimeout(up, leftAlone() ? long : ms);
  napping.add(up);
});
