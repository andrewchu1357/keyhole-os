import { h, useTag } from './ui.js';

/** Pick the colour of the name tag. */
export function colours(tags, current, onpick) {
  const el = h('fieldset', { class: 'colours' }, h('legend', {}, 'Tag color'), tags.map((t) => h('label', { 'data-tag': t },
    h('input', { type: 'radio', name: 'tag', value: t, checked: t === current, 'aria-label': t[0].toUpperCase() + t.slice(1), onchange: () => { el.value = t; useTag(t); onpick?.(t); } }), h('span', {}))));
  el.value = current;
  return el;
}
