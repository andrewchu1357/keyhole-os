// A very small headless-browser driver, so testing the page needs nothing
// installed: it talks to Chromium's debugging port directly.
import { spawn } from 'node:child_process';
import { mkdtempSync, rmSync, writeFileSync, readdirSync, existsSync } from 'node:fs';
import { homedir, tmpdir } from 'node:os';
import { join } from 'node:path';

function findChrome() {
  if (process.env.CHROME) return process.env.CHROME;
  const base = join(homedir(), '.cache/ms-playwright');
  for (const d of existsSync(base) ? readdirSync(base).sort().reverse() : []) {
    for (const p of ['chrome-linux/headless_shell', 'chrome-linux/chrome']) if (existsSync(join(base, d, p))) return join(base, d, p);
  }
  throw new Error('set CHROME to a Chromium or Chrome program');
}

export async function launch() {
  const dir = mkdtempSync(join(process.env.WORK || tmpdir(), 'chrome-'));
  // No sandbox: Ubuntu won't let an uninstalled Chromium make one. This only ever opens our own page on this machine.
  const p = spawn(findChrome(), ['--headless', '--no-sandbox', '--remote-debugging-port=0', '--no-first-run', '--disable-gpu', '--hide-scrollbars', `--user-data-dir=${dir}`, 'about:blank'], { stdio: ['ignore', 'ignore', 'pipe'] });
  const url = await new Promise((ok, no) => {
    let s = '';
    p.stderr.on('data', (d) => { s += d; const m = /ws:\/\/\S+/.exec(s); if (m) ok(m[0]); });
    p.on('exit', () => no(new Error('the browser stopped: ' + s)));
  });
  const ws = new WebSocket(url);
  await new Promise((ok) => { ws.onopen = ok; });
  let n = 0;
  const waiting = new Map(), hear = [];
  ws.onmessage = (e) => {
    const m = JSON.parse(e.data);
    if (m.id) { const w = waiting.get(m.id); waiting.delete(m.id); if (m.error) w.no(new Error(m.error.message)); else w.ok(m.result); } else for (const f of hear) f(m);
  };
  const call = (method, params = {}, sessionId) => new Promise((ok, no) => { const id = ++n; waiting.set(id, { ok, no }); ws.send(JSON.stringify({ id, method, params, sessionId })); });
  return {
    page: (o) => page(call, hear, o),
    close: async () => { const gone = new Promise((r) => { p.on('exit', r); }); try { await Promise.race([call('Browser.close'), wait(1500)]); } catch { /* already gone */ } p.kill(); await Promise.race([gone, wait(3000)]); rmSync(dir, { recursive: true, force: true, maxRetries: 5 }); },
  };
}

export const wait = (ms) => new Promise((r) => setTimeout(r, ms));

async function page(call, hear, { width = 1280, height = 860, phone = false, dark = false, still = true, scale = 1 } = {}) {
  const { browserContextId } = await call('Target.createBrowserContext');
  const { targetId } = await call('Target.createTarget', { url: 'about:blank', browserContextId });
  const { sessionId } = await call('Target.attachToTarget', { targetId, flatten: true });
  const c = (m, p) => call(m, p, sessionId);
  const errors = [];
  hear.push((m) => {
    if (m.sessionId !== sessionId) return;
    if (m.method === 'Runtime.exceptionThrown') errors.push(m.params.exceptionDetails.exception?.description || m.params.exceptionDetails.text);
    if (m.method === 'Runtime.consoleAPICalled' && m.params.type === 'error') errors.push(m.params.args.map((a) => a.value || a.description).join(' '));
    if (m.method === 'Log.entryAdded' && m.params.entry.level === 'error' && !/status of 4\d\d/.test(m.params.entry.text)) errors.push(m.params.entry.text + ' ' + (m.params.entry.url || ''));
  });
  await Promise.all([c('Page.enable'), c('Runtime.enable'), c('Log.enable'), c('Network.enable')]);
  await c('Emulation.setDeviceMetricsOverride', { width, height, deviceScaleFactor: scale, mobile: phone });
  if (phone) await c('Emulation.setTouchEmulationEnabled', { enabled: true });
  await c('Emulation.setEmulatedMedia', { features: [{ name: 'prefers-color-scheme', value: dark ? 'dark' : 'light' }, { name: 'prefers-reduced-motion', value: still ? 'reduce' : 'no-preference' }] });

  const run = async (fn, ...args) => {
    const r = await c('Runtime.evaluate', { expression: `(${fn})(...${JSON.stringify(args)})`, awaitPromise: true, returnByValue: true });
    if (r.exceptionDetails) throw new Error(r.exceptionDetails.exception?.description || r.exceptionDetails.text);
    return r.result.value;
  };
  const until = async (what, fn, ...args) => {
    for (let i = 0; i < 100; i++) { try { const v = await run(fn, ...args); if (v) return v; } catch { /* mid-navigation */ } await wait(100); }
    throw new Error(`never happened: ${what}\npage says: ${(await run(() => document.body.innerText)).slice(0, 600)}`);
  };
  // Finds a visible control by its label or text, like a person would.
  const FIND = `(t) => {
    const top = [...document.querySelectorAll('dialog[open]')].at(-1) || document;
    const seen = (e) => e.checkVisibility?.() && !e.disabled;
    const label = [...top.querySelectorAll('label')].find((l) => l.textContent.trim() === t && l.htmlFor && seen(document.getElementById(l.htmlFor)));
    if (label) return document.getElementById(label.htmlFor);
    const all = [...top.querySelectorAll('button, a, summary, [role=radio], input[aria-label], text')].filter(seen);
    return all.find((e) => e.getAttribute('aria-label') === t || e.textContent.trim() === t) || all.find((e) => e.textContent.includes(t));
  }`;
  const spot = async (t) => {
    await until(`“${t}” is on the page`, `(t) => !!(${FIND})(t)`, t);
    return run(`(t) => { const e = (${FIND})(t); e.scrollIntoView({ block: 'center' }); const r = e.getBoundingClientRect(); return [r.x + r.width / 2, r.y + r.height / 2]; }`, t);
  };
  const self = {
    errors, run, until, call: c,
    goto: async (url) => { await c('Page.navigate', { url }); await until('the page loads', () => document.readyState === 'complete' && document.getElementById('root')?.childElementCount > 0); },
    click: async (t) => { const [x, y] = await spot(t); for (const type of ['mousePressed', 'mouseReleased']) await c('Input.dispatchMouseEvent', { type, x, y, button: 'left', clickCount: 1 }); await wait(60); },
    type: async (t, text) => { await spot(t); await run(`(t) => { const e = (${FIND})(t); e.focus(); e.select?.(); }`, t); await c('Input.insertText', { text }); },
    keys: (text) => c('Input.insertText', { text }),
    enter: async () => { for (const type of ['keyDown', 'keyUp']) await c('Input.dispatchKeyEvent', { type, key: 'Enter', code: 'Enter', windowsVirtualKeyCode: 13, text: type === 'keyDown' ? '\r' : undefined }); },
    choose: (t, v) => run(`(t, v) => { const e = (${FIND})(t); e.value = v; e.dispatchEvent(new Event('change')); }`, t, v),
    sees: (t) => until(`the page says “${t}”`, (t) => document.body.innerText.includes(t), t),
    text: () => run(() => document.body?.innerText || '').catch(() => ''), // empty while the page is reloading
    shot: async (file, full) => {
      const r = await c('Page.captureScreenshot', { format: 'png', captureBeyondViewport: !!full, ...(full ? { clip: { ...(await run(() => ({ width: innerWidth, height: document.documentElement.scrollHeight }))), x: 0, y: 0, scale: 1 } } : {}) });
      writeFileSync(file, Buffer.from(r.data, 'base64'));
    },
    // Things a person would notice: sideways scrolling, clipped or tiny text.
    layout: () => run(() => {
      const out = [];
      if (document.documentElement.scrollWidth > innerWidth + 1) {
        const wide = [...document.querySelectorAll('body *')].find((e) => e.getBoundingClientRect().right > innerWidth + 1 && !e.closest('svg, .term, .keys, pre'));
        out.push(`scrolls sideways: ${document.documentElement.scrollWidth} > ${innerWidth} because of ${wide?.outerHTML.slice(0, 140)}`);
      }
      for (const e of document.querySelectorAll('main *, .step *, dialog *')) {
        if (![...e.childNodes].some((n) => n.nodeType === 3 && n.data.trim().length > 5) || !e.checkVisibility() || e.closest('.xterm, svg, .nums')) continue;
        const r = e.getBoundingClientRect(), line = parseFloat(getComputedStyle(e).lineHeight) || 20;
        if (r.height > line * 2.5 && r.width < 90) out.push(`squeezed: ${Math.round(r.width)} wide, ${Math.round(r.height)} tall: ${e.textContent.slice(0, 40)}`);
        if (e.scrollWidth > e.clientWidth + 2 && e.clientWidth && getComputedStyle(e).overflowX === 'visible' && getComputedStyle(e).display !== 'inline') out.push(`spills out: ${e.textContent.slice(0, 60)}`);
      }
      return out;
    }),
  };
  return self;
}
