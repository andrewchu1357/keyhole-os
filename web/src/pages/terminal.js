import { h, fill, api, act, icon, confirm, leftAlone } from '../ui.js';

let loaded;
/** xterm.js is big, so it is only fetched when a terminal is first opened. */
function library() {
  const script = (src) => new Promise((ok, no) => { document.head.append(h('script', { src, onload: ok, onerror: () => no(new Error(src)) })); });
  loaded ||= (async () => {
    document.head.append(h('link', { rel: 'stylesheet', href: '/vendor/xterm.css' }));
    await script('/vendor/xterm.js');
    await script('/vendor/addon-fit.js');
  })().catch((e) => { loaded = null; throw e; });
  return loaded;
}

export default function terminal(el, ctx) {
  const screen = h('div', { class: 'term' });
  const keys = h('div', { class: 'keys', role: 'toolbar', 'aria-label': 'Extra keys' });
  const ended = h('div', { class: 'row', hidden: true });
  el.classList.add('wide');
  const tabs = h('div', { class: 'tabs', role: 'group', 'aria-label': 'Open terminals' });
  el.append(h('header', {}, h('h1', {}, 'Terminal'), h('p', { class: 'soft' }, 'You are the administrator here. What you start keeps running if you close this page. Only what you save in the Files folder stays after a restart. ', h('a', { href: '#/network' }, ctx.status.ssh.on ? 'SSH is on' : 'Use SSH instead'))),
    h('div', { class: 'termwrap' }, tabs, screen, ended, keys));

  let term, fit, ws, stopped = false, ctrl = false, beat, watch, id = 0, all = [];
  const drawTabs = () => fill(tabs, all.map((t) => h('span', { class: 'tab' + (t.id === id ? ' on' : '') },
    h('button', { 'aria-pressed': String(t.id === id), onclick: () => { if (t.id !== id) open(t.id); term.focus(); } }, `Terminal ${t.id}`, t.doing && h('small', {}, t.doing)),
    h('button', { class: 'shut', 'aria-label': `End terminal ${t.id}`, onclick: act(async () => {
      await list(); // what it was doing may be over by now
      const now = all.find((x) => x.id === t.id);
      if (now?.doing && !await confirm(`End terminal ${t.id}?`, `“${now.doing}” is still running in it, and will be stopped.`, 'End it', { danger: true })) return;
      if (now) await api('DELETE', '/api/terminals/' + t.id);
      const rest = all.filter((x) => x.id !== t.id); // it can take a moment to go
      if (t.id === id) open(rest.length ? rest.at(-1).id : 0);
      setTimeout(list, 500);
    }) }, icon('close')))),
  all.length < 4 && h('button', { class: 'quiet new', 'aria-label': 'New terminal', onclick: () => { open(0); term.focus(); } }, icon('plus')));
  let tabKey = '';
  const list = async () => {
    try { all = (await api('GET', '/api/terminals')).items; } catch { return; }
    const k = JSON.stringify([id, all.map((t) => [t.id, t.doing])]);
    if (!stopped && k !== tabKey) { tabKey = k; drawTabs(); }
  };
  const open = (n) => { id = n; term.reset(); connect(); };

  const size = () => ws?.readyState === 1 && ws.send(JSON.stringify({ rows: term.rows, cols: term.cols }));
  const type = (s) => ws?.readyState === 1 && ws.send(new TextEncoder().encode(s));

  function connect() {
    ended.hidden = true;
    let why = '';
    const old = ws, mine = new WebSocket(`ws://${location.host}/api/terminal${id ? '?id=' + id : ''}`);
    ws = mine;
    old?.close();
    mine.binaryType = 'arraybuffer';
    mine.onopen = () => { fit.fit(); size(); };
    mine.onmessage = (e) => {
      if (typeof e.data !== 'string') return term.write(new Uint8Array(e.data));
      const m = JSON.parse(e.data);
      why = m.end || why;
      if (m.id) { id = m.id; list(); }
    };
    mine.onclose = () => {
      if (stopped || ws !== mine) return;
      const over = /ended|most/.test(why);
      list();
      fill(ended, h('p', {}, why || 'The connection to Keyhole dropped. Whatever was running still is.'),
        h('button', { class: 'main', onclick: () => { open(over ? 0 : id); term.focus(); } }, over ? 'Open a new one' : 'Carry on here'));
      ended.hidden = false;
      fit.fit();
    };
  }

  const press = (s) => () => { type(s); term.focus(); };
  const ctrlKey = h('button', { 'aria-pressed': 'false', onclick: () => { ctrl = !ctrl; ctrlKey.setAttribute('aria-pressed', String(ctrl)); term.focus(); } }, 'Ctrl');
  fill(keys, h('button', { onclick: press('\x1b') }, 'Esc'), h('button', { onclick: press('\t') }, 'Tab'), ctrlKey,
    [['\x1b[A', '↑', 'Up'], ['\x1b[B', '↓', 'Down'], ['\x1b[D', '←', 'Left'], ['\x1b[C', '→', 'Right']].map(([s, t, n]) => h('button', { 'aria-label': n, onclick: press(s) }, t)),
    ['|', '/', '-', '~'].map((c) => h('button', { onclick: press(c) }, c)));
  // Keep the on-screen keyboard open while these are used.
  keys.addEventListener('pointerdown', (e) => e.preventDefault());

  library().then(() => {
    if (stopped) return;
    term = new window.Terminal({ fontSize: 14, fontFamily: 'ui-monospace, "SF Mono", Menlo, Consolas, "DejaVu Sans Mono", monospace', cursorBlink: true, scrollback: 3000,
      theme: { background: '#101513', foreground: '#dfe7e2', cursor: '#6dff9b', cursorAccent: '#101513', selectionBackground: '#37564499', black: '#1c2420', red: '#f0897c', green: '#7ed09c', yellow: '#e5bd62', blue: '#85b5ea', magenta: '#d49bcd', cyan: '#7fcac9', white: '#dfe7e2', brightBlack: '#7c8a82' } });
    fit = new window.FitAddon.FitAddon();
    term.loadAddon(fit);
    term.open(screen);
    term.onData((d) => {
      if (ctrl && d.length === 1) {
        const c = d.toUpperCase().charCodeAt(0);
        if (c >= 64 && c < 96) d = String.fromCharCode(c - 64);
        ctrl = false;
        ctrlKey.setAttribute('aria-pressed', 'false');
      }
      type(d);
    });
    term.onResize(size);
    let t;
    watch = new ResizeObserver(() => { clearTimeout(t); t = setTimeout(() => !stopped && fit.fit(), 60); });
    watch.observe(screen);
    let n = 0;
    beat = setInterval(() => { if (++n % 8 === 0) size(); if (!document.hidden && (n % 5 === 0 || !leftAlone())) list(); }, 3000); // Keyhole hangs up on silent pages
    list().then(() => { // pick up where they left off
      if (stopped) return;
      id = all.findLast((t) => !t.open)?.id || (all.length === 4 ? all[3].id : 0);
      connect();
      term.focus();
    });
  }).catch(() => fill(screen, h('p', { style: 'color:#dfe7e2' }, "The terminal couldn't be loaded. Reload the page to try again.")));

  return { destroy() { stopped = true; clearInterval(beat); watch?.disconnect(); ws?.close(); term?.dispose(); } };
}
