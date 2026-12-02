// DOM helpers. Every string reaches the page as a text node or a property value: this file
// (and the whole UI) never parses HTML, so a server name such as "<b>Official</b>" stays text.

const SVGNS = 'http://www.w3.org/2000/svg';

// h('div', {class: 'x', onclick: fn}, 'text', child, [more]) builds an element.
// Attributes: class, id, for, role, aria-*, data-*, type, name, placeholder, min, max, step,
// autocomplete, title, href (internal "#/..." links only), download, rows, inputmode, pattern,
// spellcheck, maxlength. Properties: value, checked, disabled, hidden, selected, open.
// Functions under on* become event listeners.
export function h(tag, attrs, ...children) {
  const el = document.createElement(tag);
  setAttrs(el, attrs);
  append(el, children);
  return el;
}

const PROPS = new Set(['value', 'checked', 'disabled', 'hidden', 'selected', 'open', 'indeterminate']);

function setAttrs(el, attrs) {
  if (!attrs) return;
  for (const [k, v] of Object.entries(attrs)) {
    if (v === undefined || v === null || v === false && !PROPS.has(k)) continue;
    if (k.startsWith('on') && typeof v === 'function') {
      el.addEventListener(k.slice(2), v);
    } else if (k.startsWith('on')) {
      throw new Error('event handlers must be functions');
    } else if (PROPS.has(k)) {
      el[k] = v;
    } else if (k === 'style') {
      throw new Error('use classes, not style attributes (CSP)');
    } else if (k === 'href' && !String(v).startsWith('#')) {
      throw new Error('only internal links');
    } else {
      el.setAttribute(k, v === true ? '' : String(v));
    }
  }
}

export function append(el, children) {
  for (const c of children.flat(Infinity)) {
    if (c === null || c === undefined || c === false) continue;
    el.append(c instanceof Node ? c : document.createTextNode(String(c)));
  }
  return el;
}

export function clear(el) {
  while (el.firstChild) el.removeChild(el.firstChild);
  return el;
}

export function replace(el, ...children) {
  clear(el);
  return append(el, children);
}

// A small set of line icons (24x24, stroke), built with DOM calls.
const ICONS = {
  check: 'M5 12l5 5L20 7',
  cross: 'M6 6l12 12M18 6L6 18',
  warn: 'M12 3l10 18H2zM12 10v5M12 18v.5',
  info: 'M12 22a10 10 0 1 0 0-20 10 10 0 0 0 0 20zM12 11v6M12 7v.5',
  dot: 'M12 9a3 3 0 1 0 0 6 3 3 0 0 0 0-6z',
  copy: 'M9 9h11v11H9zM5 15H4V4h11v1',
  save: 'M12 3v12M7 10l5 5 5-5M5 21h14',
  folder: 'M3 6h6l2 2h10v11H3z',
  back: 'M15 6l-6 6 6 6',
  next: 'M9 6l6 6-6 6',
  server: 'M4 4h16v6H4zM4 14h16v6H4zM8 7h.5M8 17h.5',
  key: 'M14 10a4 4 0 1 0-1.2 2.8L20 20M17 17l2-2',
  globe: 'M12 22a10 10 0 1 0 0-20 10 10 0 0 0 0 20zM2 12h20M12 2c3 3 3 17 0 20M12 2c-3 3-3 17 0 20',
  people: 'M9 11a3 3 0 1 0 0-6 3 3 0 0 0 0 6zM3 20c0-4 3-6 6-6s6 2 6 6M17 11a3 3 0 1 0 0-6M21 20c0-3-2-5-4-6',
  ticket: 'M3 7h18v4a2 2 0 0 0 0 4v4H3v-4a2 2 0 0 0 0-4z',
  phone: 'M8 2h8v20H8zM11 18h2',
};

export function icon(name, cls) {
  const svg = document.createElementNS(SVGNS, 'svg');
  svg.setAttribute('viewBox', '0 0 24 24');
  svg.setAttribute('aria-hidden', 'true');
  svg.setAttribute('focusable', 'false');
  svg.setAttribute('class', 'icon' + (cls ? ' ' + cls : ''));
  const p = document.createElementNS(SVGNS, 'path');
  p.setAttribute('d', ICONS[name] || ICONS.dot);
  svg.append(p);
  return svg;
}

let idSeq = 0;
export function uid(prefix) {
  idSeq += 1;
  return (prefix || 'f') + idSeq;
}

// Formatting.
export function fmtBytes(n) {
  if (n === undefined || n === null || n < 0) return '?';
  const u = ['bytes', 'KB', 'MB', 'GB', 'TB'];
  let i = 0;
  let v = Number(n);
  while (v >= 1000 && i < u.length - 1) { v /= 1000; i++; }
  return (i === 0 ? String(v) : v.toFixed(v < 10 ? 1 : 0)) + ' ' + u[i];
}

export function fmtTime(t) {
  if (!t || String(t).startsWith('0001-')) return 'never';
  const d = new Date(t);
  if (isNaN(d)) return String(t);
  return d.toLocaleString();
}

export function fmtDate(t) {
  if (!t || String(t).startsWith('0001-')) return '';
  const d = new Date(t);
  return isNaN(d) ? String(t) : d.toLocaleDateString();
}

export function ago(t) {
  if (!t || String(t).startsWith('0001-')) return 'never';
  const s = Math.round((Date.now() - new Date(t).getTime()) / 1000);
  if (isNaN(s)) return String(t);
  if (s < 60) return 'just now';
  if (s < 3600) return Math.round(s / 60) + ' min ago';
  if (s < 86400) return Math.round(s / 3600) + ' h ago';
  return Math.round(s / 86400) + ' days ago';
}

export function fmtDuration(ms) {
  const s = Math.floor(ms / 1000);
  const d = Math.floor(s / 86400);
  const hh = Math.floor((s % 86400) / 3600);
  const mm = Math.floor((s % 3600) / 60);
  if (d > 0) return d + ' d ' + hh + ' h';
  if (hh > 0) return hh + ' h ' + mm + ' min';
  return mm + ' min';
}

// Clipboard and files.
export async function copyText(text, button) {
  let ok = false;
  try {
    await navigator.clipboard.writeText(text);
    ok = true;
  } catch (e) {
    // Fallback: select a temporary textarea so the user can press Ctrl+C.
    const ta = h('textarea', { class: 'offscreen', readonly: true, 'aria-hidden': 'true' });
    ta.value = text;
    document.body.append(ta);
    ta.select();
    try { ok = document.execCommand('copy'); } catch (e2) { ok = false; }
    ta.remove();
  }
  if (button) {
    const old = button.textContent;
    button.textContent = ok ? 'Copied' : 'Select and copy by hand';
    setTimeout(() => { button.textContent = old; }, 1800);
  }
  return ok;
}

export function saveBlob(name, blob) {
  const url = URL.createObjectURL(blob);
  const a = h('a', { download: name, class: 'offscreen' });
  a.href = url; // blob: URL made here, never a server-supplied link
  document.body.append(a);
  a.click();
  a.remove();
  setTimeout(() => URL.revokeObjectURL(url), 10000);
}

export function saveText(name, text) {
  saveBlob(name, new Blob([text], { type: 'text/plain' }));
}

export function saveBase64(name, b64) {
  const bin = atob(b64);
  const bytes = new Uint8Array(bin.length);
  for (let i = 0; i < bin.length; i++) bytes[i] = bin.charCodeAt(i);
  saveBlob(name, new Blob([bytes], { type: 'application/octet-stream' }));
}

// pick returns the first defined field of o among names (the API uses snake_case; some Go
// structs without JSON tags marshal with their Go names).
export function pick(o, ...names) {
  if (!o) return undefined;
  for (const n of names) if (o[n] !== undefined && o[n] !== null) return o[n];
  return undefined;
}
