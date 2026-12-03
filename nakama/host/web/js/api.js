// The local API (spec §2.4.6). Every request is same-origin, sends the session cookie, the
// X-Ikemen-Host header the server requires against cross-site requests, and the session's
// secret (X-Ikemen-Session). /launch puts that secret in the address (#s=...); it is moved into
// sessionStorage, which only this origin (this port) can read, and removed from the address.

export class APIError extends Error {
  constructor(status, error, detail) {
    super(detail ? error + ': ' + detail : error);
    this.status = status;
    this.error = error;
    this.detail = detail || '';
  }
}

const SESSION_KEY = 'ikemen-host-session';
let sessionSecret = '';

function takeSession() {
  const m = /^#s=([0-9a-f]{64})$/.exec(location.hash);
  if (m) {
    sessionSecret = m[1];
    try { sessionStorage.setItem(SESSION_KEY, sessionSecret); } catch (e) { /* kept in memory */ }
    history.replaceState(null, '', location.pathname + location.search);
    return;
  }
  try { sessionSecret = sessionStorage.getItem(SESSION_KEY) || ''; } catch (e) { sessionSecret = ''; }
}
takeSession();

function baseHeaders() {
  return { 'X-Ikemen-Host': '1', 'X-Ikemen-Session': sessionSecret };
}

async function request(method, path, body) {
  const opt = { method, credentials: 'same-origin', cache: 'no-store', headers: baseHeaders() };
  if (body instanceof FormData) {
    opt.body = body; // multipart: the browser sets the boundary
  } else if (body !== undefined) {
    opt.headers['Content-Type'] = 'application/json';
    opt.body = JSON.stringify(body);
  }
  let res;
  try {
    res = await fetch(path, opt);
  } catch (e) {
    throw new APIError(0, 'IKEMEN Server Host is not answering', 'Is the program still running? Start it again, then reload this page.');
  }
  if (res.status === 401) {
    onSessionLost();
    throw new APIError(401, 'Your session ended', 'Open the page again from IKEMEN Server Host (run "ikemen-host open").');
  }
  const ct = res.headers.get('Content-Type') || '';
  let data = null;
  if (ct.includes('application/json')) {
    try { data = await res.json(); } catch (e) { data = null; }
  } else if (res.ok) {
    data = { blob: await res.blob(), filename: filenameOf(res) };
  }
  if (!res.ok) {
    const err = data && data.error ? data.error : 'Request failed (' + res.status + ')';
    throw new APIError(res.status, err, data && data.detail);
  }
  return data === null ? {} : data;
}

function filenameOf(res) {
  const cd = res.headers.get('Content-Disposition') || '';
  const m = /filename="?([^";]+)"?/i.exec(cd);
  return m ? m[1] : 'download';
}

let sessionLost = () => {};
function onSessionLost() { sessionLost(); }
export function setSessionLostHandler(fn) { sessionLost = fn; }

export const api = {
  get: (p) => request('GET', p),
  post: (p, body) => request('POST', p, body === undefined ? {} : body),
  put: (p, body) => request('PUT', p, body),
  del: (p) => request('DELETE', p),
};

export function q(params) {
  const s = new URLSearchParams();
  for (const [k, v] of Object.entries(params)) if (v !== undefined && v !== null && v !== '') s.set(k, v);
  const t = s.toString();
  return t ? '?' + t : '';
}

export function seg(s) { return encodeURIComponent(String(s)); }

// Server-sent events from GET /api/events. EventSource cannot send the X-Ikemen-* headers,
// so the stream is read with fetch and parsed here. One connection serves every listener and
// reconnects with a growing delay.
const listeners = new Set();
let running = false;
let connected = null; // null: not known yet (no failure seen)
const stateListeners = new Set();

export function onEvent(fn) {
  listeners.add(fn);
  startEvents();
  return () => listeners.delete(fn);
}

export function onConnection(fn) {
  stateListeners.add(fn);
  if (connected !== null) fn(connected);
  return () => stateListeners.delete(fn);
}

function setConnected(v) {
  if (v === connected) return;
  connected = v;
  for (const fn of stateListeners) fn(v);
}

function dispatch(type, data) {
  let ev;
  try { ev = JSON.parse(data); } catch (e) { return; }
  if (ev && typeof ev === 'object' && !ev.type) ev.type = type;
  for (const fn of listeners) {
    try { fn(ev); } catch (e) { console.error(e); }
  }
}

async function startEvents() {
  if (running) return;
  running = true;
  let delay = 1000;
  for (;;) {
    try {
      const res = await fetch('/api/events', {
        credentials: 'same-origin', cache: 'no-store',
        headers: { ...baseHeaders(), Accept: 'text/event-stream' },
      });
      if (res.status === 401) { onSessionLost(); setConnected(false); running = false; return; }
      if (!res.ok || !res.body) throw new Error('events ' + res.status);
      setConnected(true);
      delay = 1000;
      const reader = res.body.pipeThrough(new TextDecoderStream()).getReader();
      let buf = '';
      for (;;) {
        const { value, done } = await reader.read();
        if (done) break;
        buf += value.replace(/\r\n?/g, '\n');
        let i;
        while ((i = buf.indexOf('\n\n')) >= 0) {
          const block = buf.slice(0, i);
          buf = buf.slice(i + 2);
          let type = 'message';
          const data = [];
          for (const line of block.split('\n')) {
            if (line.startsWith('event:')) type = line.slice(6).trim();
            else if (line.startsWith('data:')) data.push(line.slice(5).replace(/^ /, ''));
          }
          if (data.length) dispatch(type, data.join('\n'));
        }
      }
    } catch (e) {
      // fall through to the reconnect below
    }
    setConnected(false);
    await new Promise((r) => setTimeout(r, delay));
    delay = Math.min(delay * 2, 15000);
  }
}
