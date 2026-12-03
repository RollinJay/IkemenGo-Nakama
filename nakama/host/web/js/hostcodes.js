// Host codes (creator side): make a short code a host types together with the game folder,
// the list of codes, the hosts' requests that arrive with them, and the Caddy block a
// list-only creator adds so the requests reach this app. The approval itself is the same
// report and the same "Add to the list" as for a reply code.
import { h, replace, clear, fmtDate, fmtTime, pick, copyText } from './dom.js';
import { api, seg, onEvent } from './api.js';
import {
  notice, section, sub, para, small, strong, textInput, numberInput, selectInput, button, buttons,
  statusArea, table, confirm, dialog, stateBadge, badge, pre,
} from './ui.js';
import { REGIONS } from './steps.js';

const REGION_ID = /^[a-z0-9-]{1,16}$/;
const MAX_REGIONS = 32;
const MAX_REASON = 200;

// The path a list served by the creator's own web server has; the join service sits next to it.
const OWN_LIST_PATH = '/.well-known/ikemen/servers.json';

function creatorServers(app) {
  return (app.state.servers || []).filter((s) => ['creator', 'creator-external'].includes(pick(s, 'role', 'Role')));
}

function isListOnly(app) {
  return creatorServers(app).some((s) => pick(s, 'role', 'Role') === 'creator-external');
}

// listPlace tells where the creator's list is served: 'own' (a web server of their own, which
// can pass host code requests on), 'upload' (uploaded to another web host only), or 'mixed'.
export function listPlace(app) {
  const urls = (((app.state.keys || {}).list || {}).list_urls) || [];
  const own = urls.filter((u) => { try { return new URL(u).pathname === OWN_LIST_PATH; } catch (e) { return false; } });
  if (!urls.length || own.length === urls.length) return 'own';
  return own.length ? 'mixed' : 'upload';
}

// pendingCount is the badge number: requests waiting for the creator.
export function pendingCount(app) {
  return Number(((app.state.creator || {}).host_requests_pending) || 0);
}

// requestsBadge is the small count shown next to "Requests" (nothing when none wait).
export function requestsBadge(app) {
  const n = pendingCount(app);
  return n > 0 ? badge(String(n), 'warn') : null;
}

// onRequests calls fn when a request arrives or is decided (the "requests" event), at most
// once a second, until the page is left.
export function onRequests(app, fn) {
  let t = null;
  const off = onEvent((ev) => {
    if (ev.type !== 'requests') return;
    clearTimeout(t);
    t = setTimeout(() => { Promise.resolve(fn()).catch(() => {}); }, 400);
  });
  app.onLeave(() => { clearTimeout(t); off(); });
}

// regionPicker is the invite page's region choice (standard regions plus "Other (type it)")
// with an Add button: the chosen regions are the only ones the code accepts; none means any.
function regionPicker() {
  const chosen = [];
  const sel = selectInput({ label: 'Region', options: REGIONS.concat([['custom', 'Other (type it)']]), value: REGIONS[0][0], onchange: (v) => { custom.hidden = v !== 'custom'; } });
  const rid = textInput({ label: 'Region id', maxlength: 16, help: 'Small letters, digits and dashes, for example "mx".' });
  const rlabel = textInput({ label: 'Region name', maxlength: 32, help: 'What players see, for example "Mexico".' });
  const custom = h('div', { class: 'grid2', hidden: true }, rid.el, rlabel.el);
  const list = h('ul', { class: 'region-list', 'aria-label': 'Only these regions' });
  const status = statusArea();
  const draw = () => {
    replace(list, chosen.length ? chosen.map((r, i) => {
      const rm = h('button', { type: 'button', class: 'btn btn-small btn-secondary', 'aria-label': 'Remove ' + r.label }, 'Remove');
      rm.addEventListener('click', () => { chosen.splice(i, 1); draw(); });
      return h('li', null, h('span', null, r.label + ' (' + r.id + ')'), rm);
    }) : h('li', { class: 'small' }, 'Any region (none chosen).'));
  };
  const add = button('Add this region', async () => {
    let r;
    if (sel.get() === 'custom') {
      if (!REGION_ID.test(rid.get())) throw new Error('The region id needs 1 to 16 small letters, digits or dashes.');
      if (!rlabel.get()) throw new Error('Type the region name.');
      r = { id: rid.get(), label: rlabel.get() };
    } else {
      r = { id: sel.get(), label: (REGIONS.find(([v]) => v === sel.get()) || [])[1] || sel.get() };
    }
    if (chosen.some((x) => x.id === r.id)) throw new Error(r.label + ' is already chosen.');
    if (chosen.length >= MAX_REGIONS) throw new Error('A host code can name at most ' + MAX_REGIONS + ' regions.');
    chosen.push(r);
    rid.set(''); rlabel.set('');
    draw();
  }, { status, busy: false });
  draw();
  const el = h('fieldset', { class: 'region-picker' },
    h('legend', null, 'Only these regions (optional)'),
    small('Leave this empty to let the host choose any region. Otherwise their app offers only the regions you add here.'),
    h('div', { class: 'grid2' }, sel.el), custom, buttons(add), status, list);
  return { el, get: () => chosen.map((r) => ({ id: r.id, label: r.label })) };
}

// codeShown is the new host code with Copy and Copy the message.
function codeShown(r) {
  const copyB = button('Copy', async (b) => { await copyText(r.code || '', b.querySelector('span')); }, { kind: 'primary', icon: 'copy', busy: false });
  const msgB = button('Copy the message', async (b) => { await copyText(r.message || r.code || '', b.querySelector('span')); }, { busy: false });
  return h('div', { class: 'hostcode-new' },
    notice('ok', 'Your host code is ready.'),
    h('p', { class: 'hostcode' }, r.code || ''),
    buttons(copyB, msgB),
    sub('The message to send with it', h('p', { class: 'quote' }, r.message || '')),
    small('Send it any way you like. The code only lets someone ask to be listed: nobody is added until you check their request and press "Add to the list". Cancel the code below if it reaches the wrong people.'));
}

// usesText is "3 of 10".
function usesText(c) {
  return (c.used_by || []).length + ' of ' + (c.max_uses || 0);
}

function regionsText(regions) {
  return (regions || []).length ? regions.map((r) => r.label || r.id).join(', ') : 'Any';
}

// hostCodesTab: make a host code, the list of codes, and (list-only) the Caddy block.
export async function hostCodesTab(body, app) {
  const servers = creatorServers(app);
  if (!servers.length) { replace(body, notice('info', 'Set up your own server first.')); return; }
  const place = isListOnly(app) ? listPlace(app) : 'own';
  const srv = servers.length > 1 ? selectInput({ label: 'Settings from your server', options: servers.map((s) => [pick(s, 'id', 'ID'), pick(s, 'title', 'Title') + ' (' + pick(s, 'id', 'ID') + ')']), value: pick(servers[0], 'id', 'ID') }) : null;
  const note = textInput({ label: 'Private note (only you see it)', placeholder: 'e.g. who you are giving it to', maxlength: 64 });
  const uses = numberInput({ label: 'How many hosts can use it', value: 10, min: 1, max: 100, whole: true, help: 'A use counts when you add a host, not when they ask.' });
  const days = numberInput({ label: 'Valid for (days)', value: 30, min: 1, max: 60, whole: true, help: 'Never longer than your publishing key allows.' });
  const regions = regionPicker();
  const status = statusArea();
  const out = h('div');
  const listBox = h('div');
  const make = button('Make a host code', async () => {
    const r = await api.post('/api/hostcodes', {
      server: srv ? srv.get() : '', note: note.get(), uses: uses.get(), days: days.get(), regions: regions.get(),
    });
    note.set('');
    replace(out, codeShown(r));
    await app.refresh();
    await drawCodes(listBox, app);
  }, { kind: 'primary', status });
  replace(body,
    place === 'upload' ? notice('warn', strong('Host codes need your own web server. '),
      'Your list is uploaded to another web host, so a host\'s request can\'t reach this app. Use ', h('a', { href: '#/regional/invite' }, 'an invite code'), ' instead.') : null,
    section('Make a host code',
      para('A host code is the easy way to invite a host: they pick your game folder in IKEMEN Server Host and type the code. Their request then shows up under ', h('a', { href: '#/regional/requests' }, 'Requests'), ' for you to check.'),
      h('div', { class: 'grid2' }, srv ? srv.el : null, note.el, uses.el, days.el),
      regions.el,
      buttons(make), status, out),
    listBox,
    isListOnly(app) ? joinSnippetBox(app) : small('Your server passes the hosts\' requests to this app by itself. Keep IKEMEN Server Host running so they arrive.'));
  onRequests(app, () => drawCodes(listBox, app));
  await drawCodes(listBox, app);
}

async function drawCodes(box, app) {
  const r = await api.get('/api/hostcodes');
  const list = Array.isArray(r) ? r : [];
  const status = statusArea();
  const rows = list.map((c) => {
    const copyB = button('Copy', async (b) => { await copyText(c.code || '', b.querySelector('span')); }, { busy: false, icon: 'copy' });
    return {
      code: h('span', { class: 'hostcode-cell' }, h('code', null, c.code || ''), ' ', copyB),
      note: c.note || '', regions: regionsText(c.regions), uses: usesText(c),
      expires: fmtDate(c.expires_at), status: stateBadge(c.status),
      act: c.status === 'open' ? button('Cancel', async () => {
        if (!await confirm('Cancel this host code?', 'Nobody can ask with it any more. Requests already sent stay in your list for you to decide, but you can\'t add them through this code.', 'Cancel the code', 'danger')) return;
        await api.del('/api/hostcodes/' + seg(c.id));
        await app.refresh();
        await drawCodes(box, app);
      }, { kind: 'danger', status }) : '',
    };
  });
  replace(box, section('Your host codes',
    list.length ? table(null, [['code', 'Code'], ['note', 'Note'], ['regions', 'Regions'], ['uses', 'Used'], ['expires', 'Expires'], ['status', 'Status'], ['act', '']], rows) : para('No host codes yet.'),
    status));
}

// requestsTab: the hosts' requests. Check shows the approval report (as for a reply code),
// with "Add to the list" in it; Decline asks for an optional reason the host sees.
export async function requestsTab(body, app, approvalReport) {
  const listBox = h('div');
  const report = h('div', { id: 'request-report' });
  replace(body, listBox, report);
  const draw = async () => {
    const r = await api.get('/api/requests');
    const codes = await api.get('/api/hostcodes').catch(() => []);
    const codeNote = {};
    for (const c of Array.isArray(codes) ? codes : []) codeNote[c.id] = c.note ? c.note + ' (' + c.code + ')' : c.code;
    const reqs = (r.requests || []);
    const pending = reqs.filter((x) => x.status === 'pending');
    const done = reqs.filter((x) => x.status !== 'pending');
    const status = statusArea();
    const where = (x) => (x.host || '') + (x.port && x.port !== 443 ? ':' + x.port : '');
    const base = (x) => ({
      op: x.operator || '', name: x.server_name || x.server_id || '', region: (x.region_label || x.region || '') + (x.region ? ' (' + x.region + ')' : ''),
      host: where(x), code: codeNote[x.code_id] || x.code_id || '', at: fmtTime(x.received_at),
    });
    const rows = pending.map((x) => ({
      ...base(x),
      act: h('div', { class: 'buttons buttons-tight' },
        button('Check', async () => {
          replace(report, h('p', { class: 'loading' }, 'Checking ' + (x.server_name || x.server_id) + '… The app contacts their server from here, as a player would.'));
          const rep = await api.post('/api/requests/' + seg(x.request_id) + '/check');
          replace(report, approvalReport(rep, '', async () => { clear(report); await app.refresh(); await draw(); }, {
            // reply_digest: only the reply this report checked is added, not one the host sent since.
            accept: (allow) => api.post('/api/requests/' + seg(x.request_id) + '/accept', { allow_names: allow, reply_digest: rep.reply_digest || '' }),
          }));
          report.scrollIntoView({ block: 'start', behavior: 'smooth' });
        }, { kind: 'primary', status }),
        button('Decline', async () => {
          const reason = await askReason(x);
          if (reason === null) return;
          await api.post('/api/requests/' + seg(x.request_id) + '/decline', { reason });
          clear(report);
          await app.refresh();
          await draw();
        }, { kind: 'danger', status })),
    }));
    const doneRows = done.map((x) => ({
      ...base(x), status: stateBadge(x.status === 'approved' ? 'added' : x.status),
      decided: x.decided_at ? fmtDate(x.decided_at) : '', reason: x.reason || '',
    }));
    const cols = [['op', 'Operator'], ['name', 'Server name'], ['region', 'Region'], ['host', 'Address'], ['code', 'From host code'], ['at', 'Received']];
    replace(listBox,
      section('Requests',
        para('Hosts who typed one of your host codes asked to be added to your server list. ', strong('Check'), ' runs the same checks as for a reply code; nothing is added until you press "Add to the list".'),
        pending.length ? table('Waiting for you', cols.concat([['act', '']]), rows) : para('No requests are waiting.'),
        status,
        doneRows.length ? h('details', { class: 'inline-details' }, h('summary', null, 'Earlier requests (' + doneRows.length + ')'),
          table(null, cols.concat([['status', 'Status'], ['decided', 'Decided'], ['reason', 'Your reason']]), doneRows)) : null,
        small('A request that waits 14 days expires. The host can then send it again.')),
      isListOnly(app) ? joinSnippetBox(app, r) : null);
  };
  onRequests(app, async () => { await app.refresh(); await draw(); });
  await draw();
}

// askReason asks for the optional decline reason; null when cancelled.
async function askReason(x) {
  const reason = textInput({ label: 'Reason (optional, the host sees it)', maxlength: MAX_REASON, placeholder: 'e.g. We already have a server in that region.' });
  const v = await dialog('Decline the request from ' + (x.operator || x.server_name || 'this host') + '?', [
    para('Their app shows "Declined by the creator" with your reason. They can send a new request while the code is open.'),
    reason.el,
  ], [
    { label: 'Cancel', value: false },
    { label: 'Decline', value: true, kind: 'danger' },
  ]);
  return v === true ? reason.get().slice(0, MAX_REASON) : null;
}

// joinSnippetBox is the list-only creator's second Caddy block: it passes host code requests
// from their web server to this app. A list uploaded to another web host (GitHub Pages, for
// example) can't do that: then it says to use invite codes. answer is GET /api/requests'
// answer when the caller has it already.
export function joinSnippetBox(app, answer) {
  const box = h('div', { class: 'join-snippet' });
  const draw = (r) => {
    const place = listPlace(app);
    if (place === 'upload') {
      replace(box, sub('Host codes',
        para('Your list is uploaded to another web host, so host codes can\'t reach this app. Host codes need your own web server; use invite codes instead.')));
      return;
    }
    const snippet = (r && r.caddy_snippet) || '';
    if (!snippet) { clear(box); return; }
    const b = h('button', { type: 'button', class: 'btn btn-secondary' }, 'Copy');
    b.addEventListener('click', () => copyText(snippet, b));
    replace(box, sub('For host codes',
      para('Add this block too, in the same site and above the first block, then reload Caddy. It passes the hosts\' requests to this app on this computer (port ' + (r.inbox_port || '?') + '):'),
      pre(snippet), buttons(b),
      small('This only works when Caddy runs on the same computer as this app, and this app keeps running. Otherwise use invite codes.'),
      place === 'mixed' ? small('Only the list address on your own web server can take requests; an uploaded copy elsewhere can\'t.') : null));
  };
  if (answer) draw(answer);
  else api.get('/api/requests').then(draw).catch(() => clear(box));
  return box;
}
