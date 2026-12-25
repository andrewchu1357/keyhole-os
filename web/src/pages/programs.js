import { h, fill, api, act, field, dialog, confirm, toast, span, more, choice, pause } from '../ui.js';
import { HEADER } from '../board.js';
import { figure } from '../chart.js';
import EXAMPLES from './examples.js';

const DAYS = ['Sun', 'Mon', 'Tue', 'Wed', 'Thu', 'Fri', 'Sat'];
const EVERY = [[1, 'minute'], [5, '5 minutes'], [10, '10 minutes'], [15, '15 minutes'], [30, '30 minutes'], [60, 'hour'], [120, '2 hours'], [180, '3 hours'], [360, '6 hours'], [720, '12 hours']];
const clock = (at) => { const [a, b] = at.split(':'); return new Date(2000, 0, 1, +a, +b).toLocaleTimeString([], { hour: 'numeric', minute: '2-digit' }); };
const pinName = (n) => `GPIO ${n} (pin ${HEADER.indexOf(n) + 1})`;

let readings = [];
/** Learn what the sensors are called, for the words below. */
export async function learnReadings() { try { readings = (await api('GET', '/api/sensors')).readings; } catch { /* the frame reports it */ } return readings; }

/** When a program runs, in words. */
export function whenWords(p) {
  if (p.when === 'always') return 'Always on';
  if (p.when === 'manual') return 'Only when you start it';
  if (p.when === 'pin') return `When GPIO ${p.pin} goes ${p.edge}`;
  if (p.when === 'reading') return `When ${readings.find((r) => r.id === p.reading)?.name || 'a reading'} goes ${p.edge} ${figure(p.limit, readings.find((r) => r.id === p.reading)?.unit)}`;
  if (!p.at) return `Every ${EVERY.find(([n]) => n === p.every)?.[1] || p.every + ' minutes'}`;
  const d = p.days || [], key = d.join('');
  return `${!d.length ? 'Every day' : key === '12345' ? 'Weekdays' : key === '06' ? 'Weekends' : d.map((i) => DAYS[i]).join(', ')} at ${clock(p.at)}`;
}

/** Its state, as [dot, words]. */
export function doing(p) {
  if (p.problem) return ['bad', p.problem];
  if (p.stopping) return ['busy', 'Stopping'];
  if (p.running) return ['on', `Running for ${span(p.since)}`];
  if (p.retrying) return ['bad', p.note];
  if (p.failed) return ['bad', p.note];
  if (p.next >= 0) return ['wait', `Next run in ${span(p.next)}`];
  if (p.when === 'reading') return ['wait', p.starts ? `Waiting, last ran ${span(p.since)} ago` : 'Waiting for the limit'];
  if (p.when === 'pin') return ['wait', p.starts ? `Waiting, last ran ${span(p.since)} ago` : 'Waiting for the pin'];
  return ['', p.note || 'Stopped'];
}

const check = (label, on, hint) => {
  const id = 'c' + Math.random().toString(36).slice(2);
  const input = h('input', { type: 'checkbox', role: 'switch', id, checked: on });
  const el = h('div', { class: 'toggle' }, h('div', {}, h('label', { for: id }, label), hint && h('p', { class: 'hint' }, hint)), input);
  Object.defineProperty(el, 'on', { get: () => input.checked });
  return el;
};

/** Add or change a program. Resolves to its id once saved. */
export async function editProgram(p) {
  await learnReadings();
  return dialog(p.id ? 'Change program' : 'Add a program', (close) => {
    const name = field('Name', { value: p.name, maxlength: 60 });
    const cmd = field('Command', { value: p.command, class: 'mono' }, 'Runs in your Files folder. For a script you uploaded, type sh and its name, such as sh lights.sh');
    const admin = check('Run as administrator', p.admin, 'Lets it change the system itself. Reading files and using pins works without this.');
    let when = p.when || 'always', every = !p.at;

    const often = field('How often', { value: String(p.every || 15), options: [...EVERY.map(([n, t]) => [String(n), 'Every ' + t]), ...(p.every && !EVERY.some(([n]) => n === p.every) ? [[String(p.every), `Every ${p.every} minutes`]] : [])] });
    const at = field('Time', { type: 'time', value: p.at || '08:00', required: true });
    const picked = new Set(p.days?.length ? p.days : [0, 1, 2, 3, 4, 5, 6]);
    const days = h('div', { class: 'days', role: 'group', 'aria-label': 'Days' }, [1, 2, 3, 4, 5, 6, 0].map((d) => h('button', { type: 'button', 'aria-pressed': String(picked.has(d)), onclick: (e) => {
      if (picked.has(d)) picked.delete(d); else picked.add(d);
      e.currentTarget.setAttribute('aria-pressed', String(picked.has(d)));
    } }, DAYS[d])));
    const pin = field('Pin', { value: String(p.pin || 17), options: HEADER.map((x) => x).filter((x) => typeof x === 'number').sort((a, b) => a - b).map((n) => [String(n), pinName(n)]) });
    const edge = field('Run it when the pin goes', { value: p.edge || 'low', options: [['low', 'Low (button to ground)'], ['high', 'High (button to 3.3 V, or a sensor)']] });

    const known = readings.some((r) => r.id === p.reading) || !p.reading ? readings : [{ id: p.reading, name: 'A sensor that is gone' }, ...readings];
    const which = field('Reading', { value: p.reading || known[0]?.id, options: known.map((r) => [r.id, `${r.name}${r.unit ? `, ${r.unit}` : ''}`]) });
    const dir = field('Run it when it goes', { value: p.when === 'reading' && p.edge || 'above', options: [['above', 'Above'], ['below', 'Below']] });
    const limit = field('This value', { value: p.limit != null && p.when === 'reading' ? String(p.limit) : '', inputmode: 'decimal', autocomplete: 'off' });

    const box = h('div', { class: 'when' });
    const draw = () => fill(box,
      choice('When it runs', when, [['always', 'Always'], ['times', 'At times'], ['pin', 'By a pin'], ['reading', 'By a sensor'], ['manual', 'By hand']], (v) => { when = v; draw(); }),
      when === 'always' && h('p', { class: 'hint' }, 'Starts with the board, and comes back if it stops with an error.'),
      when === 'manual' && h('p', { class: 'hint' }, 'Runs once each time you press Start.'),
      when === 'times' && [choice('Kind of schedule', every, [[true, 'Over and over'], [false, 'At a time of day']], (v) => { every = v; draw(); }), every ? often : h('div', { class: 'pair' }, at, days)],
      when === 'pin' && [h('div', { class: 'pair' }, pin, edge), h('p', { class: 'hint' }, 'If nothing uses that pin yet, Keyhole makes it an input for you, so a plain push button needs no other parts.')],
      when === 'reading' && (known.length ? [which, h('div', { class: 'pair' }, dir, limit), h('p', { class: 'hint' }, 'It runs once each time the limit is passed. In the script, ', h('code', {}, '$KEYHOLE_READING'), ' is the value.')]
        : h('p', { class: 'hint' }, 'Nothing is being measured yet. Set up a sensor on the ', h('a', { href: '#/sensors', onclick: () => close() }, 'Sensors'), ' page first.')));
    draw();

    const about = h('p', { class: 'hint' });
    const from = !p.id && !p.when && field('Start from an example', { options: [['', 'No, from nothing'], ...EXAMPLES.map((x, i) => [String(i), x.name])] });
    from && from.input.addEventListener('change', () => {
      const x = EXAMPLES[from.value] || { name: '', command: '', when: 'always' };
      name.value = x.name; cmd.value = x.command; when = x.when; every = !x.at;
      admin.querySelector('input').checked = !!x.admin;
      if (x.pin) { pin.value = String(x.pin); edge.value = x.edge; }
      if (x.every) often.value = String(x.every);
      if (x.at) {
        at.value = x.at;
        picked.clear();
        for (const d of x.days || [0, 1, 2, 3, 4, 5, 6]) picked.add(d);
        [1, 2, 3, 4, 5, 6, 0].forEach((d, i) => days.children[i].setAttribute('aria-pressed', String(picked.has(d))));
      }
      name.fail(''); cmd.fail('');
      about.textContent = x.note || '';
      draw();
    });

    return h('form', { onsubmit: act(async () => {
      const q = { id: p.id || '', name: name.value, command: cmd.value, admin: admin.on, when };
      if (when === 'times') {
        if (every) q.every = +often.value;
        else {
          if (!at.value) return at.fail('Pick a time.');
          if (!picked.size) return toast('Pick at least one day.', true);
          q.at = at.value; q.days = [...picked];
        }
      }
      if (when === 'pin') { q.pin = +pin.value; q.edge = edge.value; }
      if (when === 'reading') {
        const v = limit.value.trim().replace(',', '.');
        if (!known.length) return toast('Set up a sensor first.', true);
        if (!v || !Number.isFinite(+v)) return limit.fail('Type a number.');
        q.reading = which.value; q.edge = dir.value; q.limit = +v;
      }
      try {
        const { id } = await api('POST', '/api/programs', q);
        if (when === 'always' && p.when !== 'always' || !p.id && when === 'always') await api('POST', `/api/programs/${id}/start`, {});
        close(id);
      } catch (e) { if (e.status !== 400) throw e; (/name/i.test(e.message) ? name : /command/i.test(e.message) ? cmd : { fail: (m) => toast(m, true) }).fail(e.message); }
    }) }, from, from && about, name, cmd, h('p', { class: 'lab' }, 'When it runs'), box, admin,
      h('div', { class: 'row end' }, h('button', { type: 'button', class: 'quiet', onclick: () => close() }, 'Cancel'), h('button', { class: 'main' }, 'Save')));
  });
}

/** Watch what a program prints. */
export async function output(p) {
  let going = true;
  const pre = h('pre', { class: 'log', tabindex: '0' }, '');
  const look = async () => {
    while (going) {
      if (!document.hidden) {
        try {
          const t = (await api('GET', `/api/programs/${p.id}/log`)).text.replace(/\x1b\[[0-9;?]*[A-Za-z]/g, '') || 'It hasn’t printed anything yet.';
          const end = pre.scrollTop + pre.clientHeight > pre.scrollHeight - 30;
          if (pre.textContent !== t) { pre.textContent = t; if (end) pre.scrollTop = pre.scrollHeight; }
        } catch (e) { if (e.status) { toast(e.message, true); break; } }
      }
      await pause(1500, 5000);
    }
  };
  look();
  await dialog(p.name, (close) => [h('p', { class: 'soft name' }, whenWords(p), '. ', h('code', {}, p.command)), pre, h('div', { class: 'row end' }, h('button', { onclick: () => close() }, 'Close'))], { wide: true });
  going = false;
}

export const isBusy = (p) => p.running || p.retrying;

export default function programs(el, ctx) {
  const list = h('ul', { class: 'panel list programs' });
  el.append(h('header', { class: 'row apart' }, h('h1', {}, 'Programs'), h('button', { class: 'main', onclick: act(() => add()) }, 'Add a program')), list);
  let shown = '', stopped = false;

  const add = async () => { if (await editProgram({ name: '', command: '' })) { await load(); ctx.refresh(); } };
  const run = (p, what) => act(async () => { await api('POST', `/api/programs/${p.id}/${what}`, {}); await load(); ctx.refresh(); });
  const change = act(async (p) => { if (await editProgram(p)) load(); });
  const remove = act(async (p) => {
    if (!await confirm(`Remove ${p.name}?`, 'It stops now and is taken off this list. Its files stay in Files.', 'Remove')) return;
    await api('DELETE', '/api/programs/' + p.id);
    await load();
    ctx.refresh();
  });

  const row = (p) => {
    const [cls, text] = doing(p), busy = isBusy(p);
    return h('li', {},
      h('button', { class: 'pick grow', onclick: () => output(p) }, h('span', { class: 'grow' },
        h('b', { class: 'name' }, p.name), h('span', { class: 'when-words' }, whenWords(p)),
        h('small', {}, h('span', { class: 'state ' + cls }, text)),
        p.tail && h('code', { class: 'tail' }, p.tail))),
      h('button', { disabled: p.stopping, 'aria-label': `${busy ? 'Stop' : 'Start'} ${p.name}`, onclick: run(p, busy ? 'stop' : 'start') }, busy ? 'Stop' : p.when === 'always' ? 'Start' : 'Run now'),
      more('Options for ' + p.name, () => [['See what it prints', () => output(p)], ['Change', () => change(p)], null, ['Remove', () => remove(p), 'bad']]));
  };

  const load = async () => {
    let items;
    try { items = (await api('GET', '/api/programs')).items; } catch (e) { if (e.status) toast(e.message, true); return; }
    if (items.some((p) => p.when === 'reading' && !readings.some((r) => r.id === p.reading))) await learnReadings();
    if (stopped) return;
    const key = JSON.stringify(items.map((p) => [{ ...p, since: 0, next: 0 }, doing(p), whenWords(p)]));
    if (key === shown) return;
    shown = key;
    const i = [...list.querySelectorAll('button')].indexOf(document.activeElement);
    list.classList.toggle('bare', !items.length);
    fill(list, items.length ? items.map(row) : h('li', {}, h('div', { class: 'empty' }, h('h2', {}, 'Nothing here yet'),
      h('p', {}, 'A program is any command or script you want Keyhole to look after. It can stay on all the time, run at set times, or run when you press a button wired to a pin or a sensor passes a limit.'),
      h('p', {}, 'Upload a script to ', h('a', { href: '#/files' }, 'Files'), ' first, then add it here.'))));
    if (i >= 0) list.querySelectorAll('button')[i]?.focus();
  };
  load();
  return { update(s) { ctx.status = s; load(); }, destroy() { stopped = true; } };
}
