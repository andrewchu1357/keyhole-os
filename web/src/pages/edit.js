// Editing a text file, full page: #/edit/folder/name
import { h, fill, api, act, send, toast, icon } from '../ui.js';

const enc = encodeURIComponent;

export default function edit(el, ctx) {
  const parts = ctx.path.filter(Boolean), path = parts.join('/'), name = parts.at(-1) || '';
  const back = '#/files' + parts.slice(0, -1).map((p) => '/' + enc(p)).join('');
  const area = h('textarea', { 'aria-label': 'Contents of ' + name, spellcheck: 'false', autocapitalize: 'off', autocorrect: 'off', autocomplete: 'off', wrap: 'off' });
  const nums = h('div', { class: 'nums', 'aria-hidden': 'true' });
  const state = h('span', { class: 'soft', role: 'status' });
  const save = h('button', { class: 'main', onclick: act(() => store()) }, 'Save');
  let saved = '', crlf = false, ready = false, lines = 0;

  el.classList.add('wide', 'editor');
  const paper = h('div', { class: 'paper', hidden: true }, nums, area);
  el.append(h('header', { class: 'row apart' }, h('div', { class: 'row title' }, h('a', { class: 'button quiet', href: back, 'aria-label': 'Back to the folder' }, icon('back')), h('h1', { class: 'name' }, name)), h('div', { class: 'row' }, state, save)), paper);

  const dirty = () => ready && area.value !== saved;
  const show = () => {
    const n = area.value.split('\n').length;
    if (n !== lines) { lines = n; nums.textContent = Array.from({ length: n }, (_, i) => i + 1).join('\n'); }
    state.textContent = dirty() ? 'Not saved yet' : '';
    save.disabled = !dirty();
  };
  async function store() {
    if (!dirty()) return;
    const text = area.value;
    state.textContent = 'Saving';
    try { await send(`/api/files/upload?replace=1&path=${enc(path)}`, new Blob([crlf ? text.replace(/\n/g, '\r\n') : text])).done; } catch (e) { show(); throw e; }
    saved = text;
    show();
    toast(name + ' saved');
  }

  area.addEventListener('input', show);
  area.addEventListener('scroll', () => { nums.scrollTop = area.scrollTop; });
  area.addEventListener('keydown', (e) => {
    if (e.key === 'Tab' && !e.altKey && !e.ctrlKey && !e.metaKey) {
      if (e.shiftKey) return; // still a way out for people who use the keyboard to move around
      e.preventDefault();
      // execCommand is the only way to insert text that undo knows about.
      if (!document.execCommand('insertText', false, '\t')) { area.setRangeText('\t', area.selectionStart, area.selectionEnd, 'end'); show(); }
    }
  });
  const keys = (e) => { if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 's') { e.preventDefault(); if (!save.disabled) save.click(); } };
  const leaving = (e) => { if (dirty()) e.preventDefault(); };
  addEventListener('keydown', keys);
  addEventListener('beforeunload', leaving);

  save.disabled = true;
  api('GET', '/api/files/text?path=' + enc(path)).then(({ text }) => {
    crlf = text.includes('\r\n');
    area.value = text;
    saved = area.value;
    ready = true;
    paper.hidden = false;
    show();
    area.focus({ preventScroll: true });
    area.setSelectionRange(0, 0);
  }).catch((e) => fill(el, h('header', {}, h('h1', {}, name)), h('p', { class: 'empty' }, e.message), h('a', { class: 'button', href: back }, 'Back to the folder')));

  return { unsaved: dirty, forget() { ready = false; }, destroy() { removeEventListener('keydown', keys); removeEventListener('beforeunload', leaving); } };
}
