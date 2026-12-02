// Shared page parts: fields, buttons, check lists, notices, dialogs.
import { h, append, clear, replace, icon, uid, copyText, saveText, pick } from './dom.js';
import { api, q } from './api.js';

export function notice(kind, ...content) {
  const names = { info: 'info', warn: 'warn', bad: 'cross', ok: 'check' };
  return h('div', { class: 'notice notice-' + kind, role: kind === 'bad' ? 'alert' : 'note' },
    icon(names[kind] || 'info'), h('div', { class: 'notice-body' }, content));
}

// why is the short "Why" text every step has.
export function why(...text) {
  return h('aside', { class: 'why', 'aria-label': 'Why this step' }, h('strong', null, 'Why: '), text);
}

export function section(title, ...children) {
  const id = uid('sec');
  return h('section', { class: 'card', 'aria-labelledby': id }, h('h2', { id }, title), children);
}

export function sub(title, ...children) {
  return h('div', { class: 'sub' }, h('h3', null, title), children);
}

export function para(...t) { return h('p', null, t); }
export function small(...t) { return h('p', { class: 'small' }, t); }
export function code(t) { return h('code', null, t); }
export function strong(t) { return h('strong', null, t); }

export function fieldWrap(label, input, help, extra) {
  const id = input.id || (input.id = uid('in'));
  const helpEl = help ? h('p', { class: 'help', id: id + '-help' }, help) : null;
  if (helpEl) input.setAttribute('aria-describedby', id + '-help');
  return h('div', { class: 'field' }, h('label', { for: id }, label), input, extra, helpEl);
}

export function textInput(o) {
  const input = h('input', {
    type: o.type || 'text', value: o.value === undefined || o.value === null ? '' : String(o.value),
    placeholder: o.placeholder, maxlength: o.maxlength, autocomplete: o.autocomplete || 'off',
    spellcheck: 'false', inputmode: o.inputmode, required: o.required, readonly: o.readonly,
    disabled: o.disabled,
  });
  if (o.oninput) input.addEventListener('input', o.oninput);
  const el = fieldWrap(o.label, input, o.help, o.extra);
  return { el, input, get: () => input.value.trim(), set: (v) => { input.value = v; } };
}

export function numberInput(o) {
  const input = h('input', {
    type: 'number', value: o.value === undefined || o.value === null ? '' : String(o.value),
    min: o.min, max: o.max, step: o.step || (o.whole ? 1 : 'any'), inputmode: o.whole ? 'numeric' : 'decimal',
    disabled: o.disabled,
  });
  const clamp = () => {
    if (input.value === '') return;
    let v = Number(input.value);
    if (isNaN(v)) { input.value = ''; return; }
    if (o.whole) v = Math.round(v);
    if (o.min !== undefined && v < o.min) v = o.min;
    if (o.max !== undefined && v > o.max) v = o.max;
    if (o.odd && v % 2 === 0) v = v + 1 > (o.max ?? Infinity) ? v - 1 : v + 1;
    if (String(v) !== input.value) input.value = String(v);
  };
  input.addEventListener('change', () => { clamp(); if (o.onchange) o.onchange(); });
  const range = o.min !== undefined && o.max !== undefined ? 'From ' + o.min + ' to ' + o.max + '. ' : '';
  const el = fieldWrap(o.label, input, (range + (o.help || '')).trim() || null);
  return {
    el, input,
    get: () => { clamp(); return input.value === '' ? undefined : Number(input.value); },
    set: (v) => { input.value = v === undefined || v === null ? '' : String(v); },
  };
}

export function selectInput(o) {
  const sel = h('select', { disabled: o.disabled },
    o.options.map(([v, l]) => h('option', { value: v, selected: String(v) === String(o.value) }, l)));
  if (o.onchange) sel.addEventListener('change', () => o.onchange(sel.value));
  const el = fieldWrap(o.label, sel, o.help);
  return { el, input: sel, get: () => sel.value, set: (v) => { sel.value = v; } };
}

export function checkbox(o) {
  const id = uid('cb');
  const input = h('input', { type: 'checkbox', id, checked: !!o.checked, disabled: o.disabled });
  if (o.onchange) input.addEventListener('change', () => o.onchange(input.checked));
  const helpEl = o.help ? h('span', { class: 'help', id: id + '-help' }, o.help) : null;
  if (helpEl) input.setAttribute('aria-describedby', id + '-help');
  const el = h('div', { class: 'check-field' + (o.strong ? ' check-strong' : '') },
    input, h('label', { for: id }, o.label), helpEl);
  return { el, input, get: () => input.checked, set: (v) => { input.checked = !!v; } };
}

// choiceCards: a radio group shown as cards (presets, public-name kinds, home choices).
export function choiceCards(o) {
  const name = uid('rc');
  let value = o.value;
  const inputs = [];
  const fs = h('fieldset', { class: 'choices' + (o.compact ? ' choices-compact' : '') },
    h('legend', null, o.legend),
    o.options.map((opt) => {
      const id = uid('ch');
      const input = h('input', { type: 'radio', name, id, value: opt.value, checked: opt.value === value, disabled: opt.disabled });
      inputs.push(input);
      input.addEventListener('change', () => { value = opt.value; if (o.onchange) o.onchange(value); });
      return h('div', { class: 'choice' },
        input,
        h('label', { for: id }, h('span', { class: 'choice-title' }, opt.label),
          opt.help ? h('span', { class: 'choice-help' }, opt.help) : null));
    }));
  return {
    el: fs,
    get: () => value,
    set: (v) => { value = v; for (const i of inputs) i.checked = i.value === v; },
  };
}

// button runs an async action, shows "Working..." meanwhile and reports errors in status.
export function button(label, fn, o = {}) {
  const b = h('button', { type: 'button', class: 'btn ' + (o.kind ? 'btn-' + o.kind : 'btn-secondary'), disabled: o.disabled },
    o.icon ? icon(o.icon) : null, h('span', null, label));
  b.addEventListener('click', async () => {
    if (b.getAttribute('aria-busy') === 'true') return;
    const span = b.querySelector('span');
    const old = span.textContent;
    b.setAttribute('aria-busy', 'true');
    b.disabled = true;
    if (o.busy !== false) span.textContent = o.busyLabel || 'Working…';
    if (o.status) clear(o.status);
    try {
      await fn(b);
    } catch (e) {
      showError(e, o.status);
    } finally {
      b.removeAttribute('aria-busy');
      b.disabled = false;
      span.textContent = old;
    }
  });
  return b;
}

export function buttons(...bs) { return h('div', { class: 'buttons' }, bs); }

export function showError(e, where) {
  const msg = e && e.error ? e.error : String(e && e.message ? e.message : e);
  const detail = e && e.detail ? e.detail : '';
  const box = notice('bad', h('strong', null, msg), detail ? h('span', { class: 'detail' }, ' ' + detail) : null);
  if (where) replace(where, box);
  else toast(msg + (detail ? ' ' + detail : ''), 'bad');
}

export function statusArea() { return h('div', { class: 'status-area', 'aria-live': 'polite' }); }

const toastBox = () => document.getElementById('toasts');
export function toast(msg, kind = 'info') {
  const box = toastBox();
  if (!box) return;
  const t = h('div', { class: 'toast toast-' + kind, role: kind === 'bad' ? 'alert' : 'status' }, msg);
  box.append(t);
  setTimeout(() => t.remove(), 6000);
}

// checkState normalises a check line: {ok: bool} (wizard) or {state: ok|warn|fail} (reports).
export function checkState(c) {
  if (c.state) return c.state === 'fail' ? 'fail' : c.state === 'warn' ? 'warn' : c.state === 'ok' ? 'ok' : 'wait';
  if (c.pending || c.running) return 'wait';
  if (c.warn) return 'warn';
  return c.ok ? 'ok' : 'fail';
}

export function checksList(checks, o = {}) {
  const ul = h('ul', { class: 'checks', 'aria-label': o.label || 'Checks' });
  for (const c of checks || []) {
    const st = checkState(c);
    const ic = { ok: 'check', warn: 'warn', fail: 'cross', wait: 'dot' }[st];
    const word = { ok: 'Passed', warn: 'Warning', fail: 'Problem', wait: 'Waiting' }[st];
    ul.append(h('li', { class: 'check check-' + st, 'data-id': c.id || '' },
      icon(ic), h('span', { class: 'sr' }, word + ': '),
      h('span', { class: 'check-label' }, c.label || c.id),
      c.detail ? h('span', { class: 'check-detail' }, c.detail) : null));
  }
  return ul;
}

export function allPassed(checks) {
  return (checks || []).every((c) => checkState(c) === 'ok' || checkState(c) === 'warn');
}

export function progressBar(label) {
  const p = h('progress', { max: 100, value: 0, 'aria-label': label });
  const text = h('span', { class: 'progress-text' }, '');
  const el = h('div', { class: 'progress' }, p, text);
  return {
    el,
    set(done, total) {
      if (total > 0) { p.max = total; p.value = done; text.textContent = Math.floor((done * 100) / total) + '%'; } else { p.removeAttribute('value'); text.textContent = ''; }
    },
    done() { p.max = 1; p.value = 1; text.textContent = 'Done'; },
  };
}

// codeBox shows a long code (invite or reply) with Copy and Save buttons.
export function codeBox(label, codeText, filename) {
  const id = uid('code');
  const ta = h('textarea', { id, class: 'code', readonly: true, rows: 5, spellcheck: 'false' });
  ta.value = codeText;
  const copyB = h('button', { type: 'button', class: 'btn btn-primary' }, icon('copy'), h('span', null, 'Copy'));
  copyB.addEventListener('click', async () => {
    // Without clipboard access, select the code so Ctrl+C (or a long press) copies it.
    if (!await copyText(ta.value, copyB.querySelector('span'))) { ta.focus(); ta.select(); }
  });
  const saveB = h('button', { type: 'button', class: 'btn btn-secondary' }, icon('save'), h('span', null, 'Save as file'));
  saveB.addEventListener('click', () => saveText(filename, ta.value + '\n'));
  return h('div', { class: 'field' }, h('label', { for: id }, label), ta, h('div', { class: 'buttons' }, copyB, filename ? saveB : null));
}

export function copyLine(label, value) {
  const b = h('button', { type: 'button', class: 'btn btn-small' }, icon('copy'), h('span', null, 'Copy'));
  b.addEventListener('click', () => copyText(value, b.querySelector('span')));
  return h('div', { class: 'copyline' }, label ? h('span', { class: 'copyline-label' }, label) : null, h('code', null, value), b);
}

export function pre(text) { return h('pre', { class: 'pre' }, text); }

// table: headers [[key, label]], rows of objects or arrays of cells. On narrow screens each
// row becomes a small card; data-label gives each cell its header there.
export function table(caption, headers, rows) {
  // Two columns of names and values read best as a list of facts, on phones too.
  if (headers.length === 2 && headers[0][0] === 'k' && !caption) {
    return h('dl', { class: 'facts kv' }, rows.map((r) => [h('dt', null, r.k), h('dd', null, r.v === undefined || r.v === null ? '' : r.v)]));
  }
  return h('div', { class: 'table-wrap' }, h('table', { class: 'table' },
    caption ? h('caption', null, caption) : null,
    h('thead', null, h('tr', null, headers.map(([, l]) => h('th', { scope: 'col' }, l)))),
    h('tbody', null, rows.map((r) => h('tr', null, headers.map(([k, l], i) => {
      const v = Array.isArray(r) ? r[i] : r[k];
      return h('td', { 'data-label': l }, v === undefined || v === null ? '' : v);
    }))))));
}

// passphrasePair: two password fields, at least 12 characters, matching.
export function passphrasePair(label, help) {
  const a = textInput({ label, type: 'password', autocomplete: 'new-password', help: help || 'At least 12 characters. A few unrelated words work well. It is never stored or sent anywhere but this computer.' });
  const b = textInput({ label: 'Type it again', type: 'password', autocomplete: 'new-password' });
  return {
    el: h('div', { class: 'pair' }, a.el, b.el),
    get() {
      const v = a.input.value;
      if (v.length < 12) throw new Error('The passphrase needs at least 12 characters.');
      if (v !== b.input.value) throw new Error('The two passphrases are not the same.');
      return v;
    },
    clear() { a.input.value = ''; b.input.value = ''; },
    first: a.input,
  };
}

export function passphraseOne(label) {
  const a = textInput({ label, type: 'password', autocomplete: 'current-password' });
  return { el: a.el, get: () => a.input.value, clear: () => { a.input.value = ''; } };
}

// dialog shows a modal with content and buttons; resolves with the button's value.
export function dialog(title, content, actions) {
  return new Promise((resolve) => {
    const id = uid('dlg');
    const d = h('dialog', { class: 'dialog', 'aria-labelledby': id });
    const close = (v) => { d.close(); d.remove(); resolve(v); };
    append(d, [h('h2', { id }, title), h('div', { class: 'dialog-body' }, content),
      h('div', { class: 'buttons' }, actions.map((a) => {
        const b = h('button', { type: 'button', class: 'btn ' + (a.kind ? 'btn-' + a.kind : 'btn-secondary') }, a.label);
        b.addEventListener('click', () => {
          if (a.check && !a.check()) return;
          close(a.value);
        });
        return b;
      }))]);
    d.addEventListener('cancel', (e) => { e.preventDefault(); close(undefined); });
    document.body.append(d);
    d.showModal();
  });
}

// confirmTyped asks the user to type an exact phrase (ranked reset, replace creator).
export async function confirmTyped(title, text, phrase, okLabel) {
  const t = textInput({ label: 'Type ' + phrase + ' to confirm' });
  const v = await dialog(title, [Array.isArray(text) ? text : para(text), t.el], [
    { label: 'Cancel', value: false },
    { label: okLabel || 'Confirm', value: true, kind: 'danger', check: () => t.get() === phrase },
  ]);
  return v === true;
}

export async function confirm(title, text, okLabel, kind) {
  const v = await dialog(title, Array.isArray(text) ? text : [para(text)], [
    { label: 'Cancel', value: false },
    { label: okLabel || 'OK', value: true, kind: kind || 'primary' },
  ]);
  return v === true;
}

// folderPicker lets the user choose a folder on this computer through GET /api/fs/list,
// which lists folder names only.
export function folderField(o) {
  const t = textInput({ label: o.label, value: o.value, help: o.help, placeholder: o.placeholder });
  const b = h('button', { type: 'button', class: 'btn btn-secondary btn-small' }, icon('folder'), h('span', null, 'Browse…'));
  b.addEventListener('click', async () => {
    const chosen = await pickFolder(t.get() || o.start || '');
    if (chosen) { t.set(chosen); if (o.onpick) o.onpick(chosen); }
  });
  t.el.insertBefore(h('div', { class: 'inline' }, t.input, b), t.el.querySelector('.help'));
  return t;
}

export async function pickFolder(start) {
  let current = start;
  const list = h('ul', { class: 'folders', role: 'listbox', 'aria-label': 'Folders' });
  const where = h('p', { class: 'where' });
  const err = statusArea();
  const load = async (p) => {
    clear(err);
    try {
      const r = await api.get('/api/fs/list' + q({ path: p }));
      current = r.path || p;
      where.textContent = current || 'This computer';
      const items = [];
      if (r.parent !== undefined && r.parent !== null && r.parent !== current) items.push({ name: '.. (up one folder)', path: r.parent });
      for (const d of r.roots || []) items.push({ name: d, path: d });
      for (const d of r.dirs || []) items.push({ name: d, path: r.path ? joinPath(r.path, d, r.separator || r.sep) : d });
      replace(list, items.map((it) => {
        const b = h('button', { type: 'button', class: 'folder' }, icon('folder'), h('span', null, it.name));
        b.addEventListener('click', () => load(it.path));
        return h('li', null, b);
      }));
      if (!items.length) list.append(h('li', { class: 'small' }, 'No folders here.'));
    } catch (e) { showError(e, err); }
  };
  await load(current);
  const v = await dialog('Choose a folder', [where, err, list], [
    { label: 'Cancel', value: null },
    { label: 'Use this folder', value: 'use', kind: 'primary' },
  ]);
  return v === 'use' ? current : null;
}

function joinPath(dir, name, sep) {
  const s = sep || (dir.includes('\\') && !dir.includes('/') ? '\\' : '/');
  return dir.endsWith(s) ? dir + name : dir + s + name;
}

export function badge(text, kind) { return h('span', { class: 'badge badge-' + (kind || 'plain') }, text); }

export function stateBadge(state) {
  const s = String(state || 'stopped');
  const kind = {
    running: 'ok', starting: 'wait', stopped: 'plain', failed: 'bad', active: 'ok', paused: 'warn', open: 'ok', used: 'plain', revoked: 'bad', expired: 'plain',
    used_up: 'plain', cancelled: 'bad', pending: 'wait', added: 'ok', declined: 'bad',
  }[s] || 'plain';
  const words = {
    running: 'Running', starting: 'Starting', stopped: 'Stopped', failed: 'Failed', active: 'Listed', paused: 'Paused', open: 'Open', used: 'Used', revoked: 'Revoked', expired: 'Expired',
    used_up: 'Used up', cancelled: 'Cancelled', pending: 'Waiting', added: 'Added', declined: 'Declined',
  };
  return badge(words[s] || s, kind);
}

export function serverName(s) {
  return pick(s, 'title', 'Title') ? pick(s, 'title', 'Title') + ' (' + pick(s, 'id', 'ID') + ')' : pick(s, 'id', 'ID');
}

// The note every page that talks about hosting shows.
export function phonesNote() {
  return notice('info', h('strong', null, 'Phones and tablets cannot host. '),
    'Android and iOS can\'t run the server programs (Nakama and PostgreSQL). Use a Windows, macOS or Linux computer, or a rented server (VPS). 32-bit Raspberry Pi OS is not supported either; a Pi with the 64-bit OS works.');
}

// The advice shown with every key operation (spec: accepted v1 limit after a recovery).
export function keyChangeAdvice() {
  return notice('warn', h('strong', null, 'After a key change, wait before you edit the server list. '),
    'A recovery or a revoked key is announced in one special list. That list stays published only until your next change, and for 7 days at most: players whose game has not downloaded it by then never hear that the old key is revoked. So after using the recovery key or revoking a key, don\'t add, pause or remove hosts or change the ranking for 7 days. Waiting longer than that changes nothing.');
}
