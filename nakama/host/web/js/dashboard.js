// Day-to-day pages (§1.5): the dashboard with one card per server, a server's page (logs,
// ranking, ports, console, backup, updates from the creator), programs, keys and settings.
import { h, append, replace, clear, icon, fmtDate, fmtTime, fmtDuration, ago, pick, copyText, saveBase64 } from './dom.js';
import { api, q, seg, onEvent } from './api.js';
import {
  notice, section, sub, para, small, code, strong, textInput, numberInput, checkbox, button, buttons, statusArea, checksList,
  table, confirm, confirmTyped, stateBadge, badge, passphrasePair, passphraseOne, keyChangeAdvice, codeBox, phonesNote,
} from './ui.js';
import { rankingPanel } from './ranking.js';
import { portsPanel, modulesReview } from './steps.js';
import { resumeInfo } from './wizard.js';
import { shortKey } from './state.js';

const COMPONENTS = [['postgres', 'Database'], ['nakama', 'Nakama'], ['caddy', 'Caddy'], ['relay', 'Relay']];
const ROLE_TEXT = { creator: 'Your server', 'creator-external': 'Your existing server (list only)', regional: 'Regional server' };

export function sv(s) {
  const st = pick(s, 'status', 'Status') || {};
  return {
    id: pick(s, 'id', 'ID'), title: pick(s, 'title', 'Title') || '', role: pick(s, 'role', 'Role') || '', region: pick(s, 'region_label', 'RegionLabel') || pick(s, 'region', 'Region') || '',
    host: pick(s, 'public_host', 'PublicHost') || '', port: pick(s, 'public_port', 'PublicPort') || 443,
    ports: pick(s, 'ports', 'Ports') || {}, game: pick(s, 'game') || '', pending: !!pick(s, 'pending_settings', 'PendingSettings'),
    creatorName: (pick(s, 'creator_link', 'Creator') || {}).creator_name || '',
    creatorFP: (pick(s, 'creator_link', 'Creator') || {}).fingerprint || '',
    mirror: pick(s, 'mirror') || null, request: pick(s, 'request') || null, autoApply: pick(s, 'auto_apply_settings', 'AutoApplySettings') !== false,
    comps: pick(st, 'components', 'Components') || {}, lastError: pick(st, 'last_error', 'LastError') || '',
    started: pick(st, 'started', 'Started'), certExpiry: pick(st, 'cert_expiry', 'CertExpiry'), certObtained: pick(st, 'cert_obtained', 'CertObtained'),
  };
}

function running(v) { return v.comps.nakama === 'running'; }

export async function dashboardPage(root, app) {
  const st = app.state;
  const resume = resumeInfo(st.wizard);
  const servers = (st.servers || []).map(sv);
  const keys = st.keys || {};
  const cards = h('div', { class: 'cards' });
  const top = h('div');
  if (keys.delegation && (keys.delegation.expired || keys.delegation.renew_soon)) {
    top.append(notice(keys.delegation.expired ? 'bad' : 'warn',
      keys.delegation.expired ? 'Your publishing key has expired: your server list is no longer updated. ' : 'Your publishing key expires on ' + fmtDate(keys.delegation.expires_at) + '. ',
      h('a', { href: '#/keys' }, 'Renew it on the Keys page'), '.'));
  }
  if (keys.fingerprint && keys.recovery === false) top.append(notice('warn', 'You have no recovery key. If your root key is lost or stolen, you will need to ship a new game zip.'));
  const waiting = Number((st.creator || {}).host_requests_pending || 0);
  if (waiting > 0) {
    top.append(notice('info', badge(String(waiting), 'warn'), ' ', waiting === 1 ? 'A host asked to run a server for your game. ' : waiting + ' hosts asked to run a server for your game. ',
      h('a', { href: '#/regional/requests' }, 'Check the requests'), '.'));
  }
  // A host's request (sent with a host code) arriving or decided updates the count above.
  const off = onEvent((ev) => { if (ev.type === 'requests') app.refreshSoon(); });
  app.onLeave(off);
  const m = st.machine_status || {};
  if (servers.some(running)) {
    top.append(m.kept_awake === false || m.wake_lock_error
      ? notice('warn', 'This computer could not be kept awake: ' + (m.wake_lock_error || 'unknown reason') + '. Set it never to sleep in the power settings.')
      : notice('info', 'This computer is kept awake while the server runs. Closing a laptop\'s lid or choosing Sleep still stops it.'));
  }
  for (const s of servers) cards.append(serverCard(s, app));
  replace(root, h('div', null,
    h('h1', { tabindex: '-1', id: 'page-title' }, 'Dashboard'),
    top,
    servers.length ? cards : h('div', null, para('No servers yet.'), h('a', { class: 'btn btn-primary', href: '#/start' }, 'Set one up')),
    resume ? notice('info', 'A setup is not finished. ', h('a', { href: resume.href }, 'Continue it'), '.') : null));

}

function serverCard(v, app) {
  const status = statusArea();
  const ctl = (act, label, kind) => button(label, async () => {
    await api.post('/api/servers/' + seg(v.id) + '/' + act, {});
    await app.refresh();
  }, { status, kind });
  const listOnly = v.role === 'creator-external';
  const comps = listOnly ? [] : COMPONENTS.filter(([c]) => v.comps[c] !== undefined || c !== 'relay');
  const up = v.started && !String(v.started).startsWith('0001-') && running(v) ? fmtDuration(Date.now() - new Date(v.started).getTime()) : '';
  return h('article', { class: 'card server-card', 'aria-labelledby': 'srv-' + v.id },
    h('div', { class: 'card-head' }, h('h2', { id: 'srv-' + v.id }, v.title || v.id), badge(ROLE_TEXT[v.role] || v.role, 'plain')),
    h('p', { class: 'small' }, v.id + (v.region ? ' · ' + v.region : '') + (v.host ? ' · ' + v.host + (v.port !== 443 ? ':' + v.port : '') : '')),
    comps.length ? h('ul', { class: 'comp-list', 'aria-label': 'Parts' }, comps.map(([c, l]) => h('li', null, h('span', null, l), stateBadge(v.comps[c] || 'stopped')))) : null,
    listOnly ? para('Runs elsewhere. This app signs and exports its server list.') : null,
    h('dl', { class: 'facts' },
      up ? [h('dt', null, 'Running for'), h('dd', null, up)] : null,
      !listOnly ? [h('dt', null, 'Certificate'), h('dd', null, v.certObtained ? 'valid until ' + fmtDate(v.certExpiry) : 'not obtained yet')] : null),
    v.lastError ? notice('bad', v.lastError) : null,
    v.role === 'regional' ? regionalState(v) : null,
    v.pending ? notice('warn', 'Update from ' + (v.creatorName || 'the creator') + ' needs your OK. ', h('a', { href: '#/server/' + encodeURIComponent(v.id) + '/pending' }, 'Review it')) : null,
    listOnly ? null : buttons(
      running(v) ? null : ctl('start', 'Start', 'primary'),
      running(v) ? ctl('restart', 'Restart') : null,
      running(v) ? ctl('stop', 'Stop', 'danger') : null,
      h('a', { class: 'btn btn-secondary', href: '#/server/' + encodeURIComponent(v.id) + '/logs' }, 'Logs'),
      h('a', { class: 'btn btn-secondary', href: '#/server/' + encodeURIComponent(v.id) }, 'More')),
    listOnly ? buttons(h('a', { class: 'btn btn-secondary', href: '#/server/' + encodeURIComponent(v.id) }, 'More')) : null,
    status);
}

function regionalState(v) {
  const m = v.mirror || {};
  const fetchErr = m.last_error ? notice('warn', 'The creator\'s server list could not be fetched' + (m.last_try ? ' (' + ago(m.last_try) + ')' : '') + ': ' + m.last_error + '. Your server keeps running with the settings it has.') : null;
  const st = regionalListState(v, m);
  return fetchErr ? h('div', null, st, fetchErr) : st;
}

// A request sent with a host code has a status from the creator's app (request_status in the
// mirror state: pending, approved, declined or expired; request_reason when declined).
function regionalListState(v, m) {
  if (m.listed) return notice('ok', 'Approved: listed since ' + fmtDate(m.listed_since) + '.' + (m.creator_seen_at ? ' Creator\'s list last fetched ' + ago(m.creator_seen_at) + '.' : ''));
  if (m.paused) return notice('warn', 'The creator paused your server in the list. Players are not sent to it for now.');
  if (v.request) return requestState(v, v.request);
  return notice('info', 'Waiting for approval. Send your reply code to ' + (v.creatorName || 'the creator') + '. ', h('a', { href: '#/server/' + encodeURIComponent(v.id) + '/reply' }, 'Show the reply code'));
}

// requestState is where a host code server's request to the creator stands.
function requestState(v, rq) {
  const creator = v.creatorName || 'the creator';
  const status = statusArea();
  const sendAgain = (label) => button(label, async () => {
    await api.post('/api/join/send', { server: v.id, consent: true });
    replace(status, notice('ok', 'Sent. ' + creator + ' will look at it.'));
  }, { status, kind: 'secondary', busyLabel: 'Sending…' });
  const replyLink = h('a', { href: '#/server/' + encodeURIComponent(v.id) + '/reply' }, 'Show a reply code instead');
  const lastErr = rq.last_error ? small('Last check: ' + rq.last_error) : null;
  let n;
  if (rq.status === 'declined') {
    const reason = rq.reason || 'no reason given';
    n = notice('bad', 'Declined by the creator: ' + reason + (/[.!?]$/.test(reason) ? '' : '.'));
  } else if (rq.status === 'approved') {
    n = notice('ok', 'Approved. Your server appears in the game\'s list within about 15 minutes.');
  } else if (rq.status === 'expired') {
    n = notice('warn', 'Your request expired before ' + creator + ' looked at it. You can send it again.');
  } else if (!rq.sent) {
    n = notice('info', 'Your request to ' + creator + ' was not sent yet. ', replyLink);
  } else {
    return h('div', null, notice('info', 'Waiting for approval. Your request was sent to ' + creator + (rq.sent_at ? ' on ' + fmtDate(rq.sent_at) : '') + '.'), lastErr);
  }
  const again = rq.status === 'approved' ? null : buttons(sendAgain(rq.sent ? 'Send my request again' : 'Send my request'));
  return h('div', null, n, lastErr, again, status);
}

// The server page.
export async function serverPage(root, app, id, tab) {
  const s = (app.state.servers || []).find((x) => pick(x, 'id', 'ID') === id);
  if (!s) { replace(root, notice('bad', 'No server named ' + id + '.')); return; }
  const v = sv(s);
  const isCreator = v.role === 'creator';
  const tabs = [['', 'Overview'], ['logs', 'Logs']];
  if (isCreator) tabs.push(['ranking', 'Ranking']);
  if (v.role !== 'creator-external') tabs.push(['ports', 'Public name and ports']);
  if (v.role === 'regional') tabs.push(['reply', 'Reply code'], ['pending', 'Updates']);
  const body = h('div', { class: 'tab-body' });
  replace(root, h('div', null,
    h('p', null, h('a', { href: '#/dashboard' }, '← Dashboard')),
    h('h1', { tabindex: '-1', id: 'page-title' }, v.title || v.id),
    h('nav', { class: 'tabs', 'aria-label': 'Server' }, tabs.map(([t, l]) => h('a', { class: 'tab' + (t === (tab || '') ? ' active' : ''), 'aria-current': t === (tab || '') ? 'page' : null, href: '#/server/' + encodeURIComponent(id) + (t ? '/' + t : '') }, l))),
    body));
  const fn = { '': overviewTab, logs: logsTab, ranking: rankingTab, ports: portsTab, reply: replyTab, pending: pendingTab }[tab || ''] || overviewTab;
  await fn(body, app, v);
}

async function overviewTab(body, app, v) {
  const status = statusArea();
  const parts = [];
  if (v.role !== 'creator-external') {
    parts.push(section('Status',
      h('ul', { class: 'comp-list' }, COMPONENTS.map(([c, l]) => h('li', null, h('span', null, l), stateBadge(v.comps[c] || 'stopped')))),
      v.lastError ? notice('bad', v.lastError) : null,
      buttons(
        button('Start', async () => { await api.post('/api/servers/' + seg(v.id) + '/start', {}); await app.refresh(); }, { status, kind: 'primary' }),
        button('Restart', async () => { await api.post('/api/servers/' + seg(v.id) + '/restart', {}); await app.refresh(); }, { status }),
        button('Stop', async () => { await api.post('/api/servers/' + seg(v.id) + '/stop', {}); await app.refresh(); }, { status, kind: 'danger' })),
      status));
    const cstat = statusArea();
    const consoleLink = v.ports.nakama_console ? h('a', { target: '_blank', rel: 'noopener noreferrer' }, 'Open the Nakama console') : null;
    if (consoleLink) consoleLink.href = 'http://127.0.0.1:' + Number(v.ports.nakama_console) + '/';
    parts.push(section('Nakama console',
      para('Nakama\'s own admin page, on this computer only. The user name is ', code('operator'), '.'),
      buttons(consoleLink, button('Copy the console password', async (b) => {
        const r = await api.post('/api/servers/' + seg(v.id) + '/console-password', {});
        await copyText(r.password || '', b.querySelector('span'));
      }, { status: cstat, busy: false, icon: 'copy' })), cstat));
    const bstat = statusArea();
    parts.push(section('Back up',
      para('Stops this server, copies its database and settings into a zip in the app\'s backups folder, and starts it again. Players are disconnected for a moment.'),
      buttons(button('Back up now', async () => {
        if (!await confirm('Back up now?', 'The server stops for a moment while its database is copied.', 'Back up')) return;
        const r = await api.post('/api/servers/' + seg(v.id) + '/backup', {});
        replace(bstat, notice('ok', 'Saved to ', code(r.path || ''), '.'));
      }, { status: bstat })), bstat));
  } else {
    parts.push(section('List only', para('Your server runs elsewhere. Every publish writes the signed list and info files to the export folder.'),
      buttons(h('a', { class: 'btn btn-secondary', href: '#/regional/hosts' }, 'Regional hosts'))));
  }
  if (v.role === 'regional') {
    const astat = statusArea();
    const follow = checkbox({ label: 'Apply the creator\'s new settings automatically', checked: v.autoApply,
      help: 'When off, new settings wait under Updates until you apply them.', onchange: async (on) => {
        try { await api.post('/api/settings/host', { server: v.id, auto_apply_settings: on }); replace(astat, notice('ok', 'Saved.')); } catch (e) { replace(astat, notice('bad', e.message)); follow.set(!on); }
      } });
    parts.push(section('Creator\'s settings', follow.el, astat));
    const rstat = statusArea();
    const codeIn = h('textarea', { id: 'rc-code', class: 'code', rows: 4, spellcheck: 'false', placeholder: 'IKH1-INV-…' });
    const fp = textInput({ label: 'The creator\'s new fingerprint (all 16 characters)', placeholder: 'XXXX-XXXX-XXXX-XXXX' });
    parts.push(h('details', { class: 'card danger-zone' }, h('summary', null, 'Replace the creator\'s key'),
      notice('bad', strong('Be careful. '), 'A real creator changes keys through their server list, and your app follows by itself. Someone asking you to "replace the key" because they "lost it" may be trying to take over your server. Only do this after talking to the creator another way.'),
      h('div', { class: 'field' }, h('label', { for: 'rc-code' }, 'New invite code from the creator'), codeIn), fp.el,
      buttons(button('Replace the creator…', async () => {
        const code = codeIn.value.trim();
        if (!code.startsWith('IKH1-INV-')) throw new Error('Paste the new invite code (it starts with IKH1-INV-).');
        const typed = fp.get().toUpperCase().replace(/[^A-Z0-9]/g, '');
        if (typed.length !== 16) throw new Error('Type the whole new fingerprint: all 16 characters.');
        const newFP = typed.match(/.{4}/g).join('-');
        // §6.2 5: both fingerprints side by side, in red, before anything changes.
        const compare = h('dl', { class: 'facts fp-compare' },
          h('dt', null, 'The key your server follows now'), h('dd', { class: 'fingerprint bad-text' }, v.creatorFP || 'unknown'),
          h('dt', null, 'The new key you typed'), h('dd', { class: 'fingerprint bad-text' }, newFP));
        const ok = await confirmTyped('Replace the creator\'s key?', [compare,
          para('A real creator normally changes keys through the server list, and your app follows by itself without this. Go on only if the creator told you the new fingerprint themselves, another way than the code.'),
          para('Your server will follow the new key from now on. Type REPLACE to confirm.')], 'REPLACE', 'Replace');
        if (!ok) return;
        await api.post('/api/join/replace-creator', { server: v.id, code, fingerprint: newFP, confirm: 'REPLACE' });
        replace(rstat, notice('ok', 'Done. Send the new reply code to the creator.'));
      }, { status: rstat, kind: 'danger' })), rstat));
  }
  replace(body, ...parts);
}

const LOG_TABS = [['supervisor', 'App'], ['postgres', 'Database'], ['nakama', 'Nakama'], ['caddy', 'Caddy'], ['relay', 'Relay']];

async function logsTab(body, app, v) {
  let comp = 'nakama';
  const out = h('pre', { class: 'log', tabindex: '0', 'aria-label': 'Log', 'aria-live': 'off' });
  const follow = checkbox({ label: 'Follow new lines', checked: true });
  const status = statusArea();
  const tabBtns = LOG_TABS.map(([c, l]) => {
    const b = h('button', { type: 'button', class: 'tab' + (c === comp ? ' active' : ''), 'aria-pressed': String(c === comp) }, l);
    b.addEventListener('click', () => { comp = c; for (const x of tabBtns) { x.classList.toggle('active', x === b); x.setAttribute('aria-pressed', String(x === b)); } load(); });
    return b;
  });
  let count = 0;
  const addLine = (line) => {
    out.append(document.createTextNode(line + '\n'));
    count++;
    while (count > 2000 && out.firstChild) { out.removeChild(out.firstChild); count--; }
    if (follow.get()) out.scrollTop = out.scrollHeight;
  };
  const load = async () => {
    clear(out); count = 0;
    try {
      const r = await api.get('/api/servers/' + seg(v.id) + '/logs' + q({ component: comp, n: 500 }));
      for (const l of r.lines || []) addLine(l);
    } catch (e) { replace(status, notice('bad', e.message)); }
  };
  const off = onEvent((ev) => {
    if (ev.type !== 'log' || ev.component !== comp) return;
    const machineWide = comp === 'caddy' || comp === 'relay' || comp === 'supervisor';
    if (!machineWide && ev.server && ev.server !== v.id) return;
    addLine(ev.line || '');
  });
  app.onLeave(off);
  replace(body, section('Logs',
    small('The last 500 lines, then new ones as they come. Passwords and keys are removed before anything is written.'),
    h('div', { class: 'tabs tabs-small', role: 'group', 'aria-label': 'Which log' }, tabBtns), follow.el, out, status));
  await load();
}

async function rankingTab(body, app, v) {
  const r = await api.get('/api/servers/' + seg(v.id) + '/settings').catch(() => ({}));
  const panel = await rankingPanel(v.id, r.ranking, r.ranked_rules);
  const publish = checkbox({ label: 'Publish the new settings to my server list (regional hosts follow)', checked: true });
  const status = statusArea();
  const game = r.game || v.game || '';
  const save = button('Save and restart', async () => {
    const val = panel.get();
    const res = await api.post('/api/ranking/save', { server: v.id, ranking: val.ranking, ranked_rules: val.ranked_rules, publish: publish.get() });
    if (res.changed === false) { replace(status, notice('ok', 'Nothing changed.')); return; }
    replace(status, notice('ok', 'Saved' + (res.seq ? ' and published' : '') + '.' + (res.restarted ? ' Nakama restarted.' : '')),
      res.publish_error ? notice('warn', 'The list could not be published: ' + res.publish_error) : null,
      res.restart_error ? notice('warn', 'Nakama did not restart: ' + res.restart_error) : null);
  }, { kind: 'primary', status });
  const resetStatus = statusArea();
  const reset = button('Reset ranked data for ' + game + '…', async () => {
    const phrase = 'RESET ' + game;
    if (!await confirmTyped('Reset ranked data?', 'Every rating, rank, title and ranked history of ' + game + ' on this server is deleted. This cannot be undone.', phrase, 'Reset')) return;
    await api.post('/api/ranked-reset', { server: v.id, game, confirm: phrase });
    replace(resetStatus, notice('ok', 'Ranked data reset.'));
  }, { kind: 'danger', status: resetStatus });
  replace(body, section('Ranking and ranked rules', panel.el, publish.el, buttons(save), status),
    h('details', { class: 'card danger-zone' }, h('summary', null, 'Reset ranked data'),
      para('Changing how ratings are computed (for example the rating system or its starting values) mixes old and new ratings. A reset starts every rating over.'),
      buttons(reset), resetStatus));
}

// publicKind tells portsPanel whether players reach this computer directly (a VPS: the
// public-name step makes Caddy listen on port 443 only for a VPS) or through a home router.
export function publicKind(host) {
  return Number(((host || {}).caddy || {}).https_port) === 443 ? 'vps' : '';
}

async function portsTab(body, app, v) {
  const panel = await portsPanel(app, v.id, { kind: publicKind(app.state.host) }, {}, { dashboard: true });
  const status = statusArea();
  const out = h('div');
  replace(body, section('Public name and ports', panel.el,
    buttons(button('Check again', async () => {
      const r = await api.get('/api/ports' + q({ server: v.id, check: 1 }));
      replace(out, checksList(r.checks || [], { label: 'Reachability' }));
    }, { kind: 'primary', status })), status, out));
}

async function replyTab(body, app, v) {
  const r = await api.get('/api/join/reply' + q({ server: v.id }));
  replace(body, section('Reply code',
    r.code ? codeBox('Your reply code', r.code, v.id + '.ikreply') : notice('info', 'No reply code yet: finish the setup first.'),
    para('Send this code to ' + (v.creatorName || 'the creator') + '.'),
    (v.mirror || {}).listed ? notice('ok', 'Listed since ' + fmtDate(v.mirror.listed_since) + '.') : notice('info', 'Waiting for approval.')));
}

async function pendingTab(body, app, v, note) {
  if (!v.pending) { replace(body, section('Updates from the creator', para('Nothing is waiting. Changes to ranking, rules, build or title are applied by themselves.'))); return; }
  const res = await api.get('/api/settings/pending' + q({ server: v.id }));
  if (!res.pending) { replace(body, section('Updates from the creator', para('Nothing is waiting.'))); return; }
  const p = res.review || {};
  const accept = checkbox({ label: 'I reviewed the custom server code above and accept to run it', strong: true });
  const status = statusArea();
  replace(body, section('Update from ' + (v.creatorName || 'the creator'),
    note ? notice('warn', note) : null,
    para('The creator changed something that changes the code running on your computer, so it waits for your OK.'),
    table(null, [['k', 'Changed']], (p.changed || []).map((k) => ({ k }))),
    p.official ? notice('ok', 'The new server code is an official fork release' + (p.official_tag ? ' (' + p.official_tag + ')' : '') + '.') : null,
    p.review ? modulesReview(p.review, accept) : null,
    buttons(button('Apply the update', async () => {
      if (p.review && !accept.get()) throw new Error('Review the custom server code and tick that you accept it.');
      let r;
      try {
        r = await api.post('/api/settings/apply-pending', { server: v.id, digest: p.digest, accept_custom_modules: !!(p.review && accept.get()) });
      } catch (e) {
        if (e.error !== 'pending_changed' && !(e.error === 'custom_modules' && !p.review)) throw e;
        // The creator published again, or the code could not be confirmed as an official
        // release this time: show the update again instead of applying it.
        await pendingTab(body, app, v, e.error === 'pending_changed'
          ? 'The creator changed the update since you opened this page. Nothing was applied. Look at it again below.'
          : 'The server code could not be confirmed as an official release this time. Nothing was applied. Look at it below.');
        return;
      }
      replace(status, notice('ok', r && r.restarted ? 'Applied. The server is restarting.' : 'Applied. The new settings are used the next time the server starts.'));
      await app.refresh();
    }, { kind: 'primary', status })), status));
}

// Programs page.
export async function programsPage(root, app) {
  const list = await api.get('/api/programs');
  const status = statusArea();
  const upd = statusArea();
  const rows = (Array.isArray(list) ? list : []).map((p) => {
    const inst = p.installed || {};
    return {
      name: p.program, installed: inst.version ? inst.version + (inst.source === 'existing' ? ' (your copy)' : '') : 'not installed', latest: p.default || '',
      act: p.pending_swap ? small('Downloaded; used after the next start.') : inst.version && p.update_available ? button('Update', async () => {
        if (!await confirm('Update ' + p.program + '?', 'It is downloaded and checked first; the servers stop for a moment and start again.', 'Update')) return;
        const r = await api.post('/api/programs/install', { program: p.program, version: p.default });
        replace(status, notice('ok', p.program + ' updated.' + (r.note ? ' ' + r.note : '')));
        await programsPage(root, app);
      }, { status }) : '',
    };
  });
  const u = app.state.update;
  replace(root, h('div', null,
    h('h1', { tabindex: '-1', id: 'page-title' }, 'Programs'),
    section('Server programs', table(null, [['name', 'Program'], ['installed', 'Installed'], ['latest', 'This app\'s version'], ['act', '']], rows),
      small('PostgreSQL is updated only within its major version: a new major version needs a new database folder.'), status),
    section('IKEMEN Server Host', para('This is version ' + ((app.state.app || {}).version || '?') + '.'),
      u && u.newer ? notice('info', 'Version ' + u.latest + ' is available on the fork\'s releases page: ' + u.url) : null,
      buttons(button('Check for a newer IKEMEN Server Host', async () => {
        const r = await api.post('/api/update-check', {});
        replace(upd, r.newer ? notice('info', 'Version ' + r.latest + ' is available on the fork\'s releases page: ' + r.url) : notice('ok', 'You have the latest version (' + (r.latest || r.current) + ').'));
      }, { status: upd })), small('This asks GitHub once, only when you press the button (or weekly if you turn that on in Settings).'), upd)));
}

// Keys page (creator).
export async function keysPage(root, app) {
  const k = app.state.keys || {};
  const d = k.delegation || {};
  const renewStatus = statusArea();
  const fileIn = h('input', { type: 'file', id: 'root-file', accept: '.ikkey' });
  const pass = passphraseOne('Root key passphrase');
  const rootFileField = k.has_root ? null : h('div', { class: 'field' }, h('label', { for: 'root-file' }, 'Your root key file (root.ikkey)'), fileIn, small('Your root key is not kept on this computer, so the backup file is needed.'));
  // After a new root key (a recovery that made one, or add-root), the zips players have don't
  // know it yet: renewing and replacing the publishing key then need the recovery key too.
  let info = {};
  try { info = await api.get('/api/key'); } catch (e) { info = {}; }
  const needsRecovery = !!(info.renew_needs_recovery || d.needs_recovery_cosign);
  const coFile = h('input', { type: 'file', id: 'co-file', accept: '.ikkey' });
  const coPass = passphraseOne('Recovery passphrase');
  const coBox = h('details', { class: 'inline-details', open: needsRecovery },
    h('summary', null, needsRecovery ? 'Your recovery key (needed)' : 'Your recovery key (only if the page asks for it)'),
    para('Needed after you made a new root key: the game zips your players have don\'t know the new root key yet, and the recovery key vouches for it.'),
    h('div', { class: 'field' }, h('label', { for: 'co-file' }, 'Recovery file'), coFile), coPass.el);
  const rootBody = () => {
    const withRecovery = !!coFile.files[0];
    // With the root kept here the server's answer is known; with a backup file given, that file
    // may be a root the players' zips ship, so the server decides (keyPost opens the box).
    if (needsRecovery && k.has_root && !withRecovery) throw new Error('Choose your recovery file too (under "Your recovery key").');
    if (k.has_root && !withRecovery) return { passphrase: pass.get() };
    // A file goes along (multipart): the root key's backup when it is not kept here, the recovery file.
    const fd = new FormData();
    if (!k.has_root) {
      if (!fileIn.files[0]) throw new Error('Choose your root key file.');
      fd.append('file', fileIn.files[0]);
    }
    fd.append('passphrase', pass.get());
    if (withRecovery) {
      fd.append('recovery_file', coFile.files[0]);
      fd.append('recovery_passphrase', coPass.get());
    }
    return fd;
  };
  // keyPost sends a renewal or a replacement; when the server says the recovery key is needed,
  // the recovery fields open and say so.
  const keyPost = async (send) => {
    try {
      return await send(rootBody());
    } catch (e) {
      if (e.error === 'recovery_cosign') {
        coBox.open = true;
        throw new Error('This also needs your recovery key: your players\' game zips don\'t know your newest root key yet. Choose your recovery file and type its passphrase under "Your recovery key", then try again.');
      }
      throw e;
    } finally {
      pass.clear(); coPass.clear();
    }
  };
  const renew = button('Renew the publishing key', async () => {
    const r = await keyPost((b) => api.post('/api/key/delegate', b));
    replace(renewStatus, notice('ok', 'Renewed until ' + fmtDate((r.delegation || r).expires_at) + '.'));
    await app.refresh();
  }, { kind: 'primary', status: renewStatus });
  const revokeStatus = statusArea();
  const revoke = button('My publishing key was stolen: replace it', async () => {
    if (!await confirm('Replace the publishing key?', 'Use this if this computer (or a copy of its files) was broken into. A new publishing key is made, the old one is revoked in a list signed by your root key, and players follow.', 'Replace', 'danger')) return;
    await keyPost((b) => api.post('/api/key/revoke-publishing', b));
    replace(revokeStatus, notice('ok', 'The old publishing key is revoked.'), keyChangeAdvice());
    await app.refresh();
  }, { kind: 'danger', status: revokeStatus });

  // Recovery.
  const recFile = h('input', { type: 'file', id: 'rec-file', accept: '.ikkey' });
  const recPass = passphraseOne('Recovery passphrase');
  const known = (k.known_keys || []).filter((x) => x.kind !== 'recovery');
  const revokeBoxes = known.map((x) => checkbox({ label: (x.kind === 'root' ? 'Root key ' : 'Publishing key ') + shortKey(x.key) + (x.current ? ' (in use)' : ''), checked: false }));
  const newRoot = checkbox({ label: 'Make a new root key', checked: true });
  const newPass = passphrasePair('Passphrase for the new root key');
  const recStatus = statusArea();
  const recover = button('Use the recovery key', async () => {
    if (!recFile.files[0]) throw new Error('Choose your recovery file.');
    const fd = new FormData();
    fd.append('recovery_file', recFile.files[0]);
    fd.append('recovery_passphrase', recPass.get());
    known.forEach((x, i) => { if (revokeBoxes[i].get()) fd.append('revoke', x.key); });
    fd.append('new_root', newRoot.get() ? 'true' : 'false');
    if (newRoot.get()) fd.append('new_passphrase', newPass.get());
    if (!await confirm('Use the recovery key?', 'The keys you ticked are revoked for good, and your list is re-signed. This cannot be undone.', 'Go ahead', 'danger')) return;
    const r = await api.post('/api/key/recover', fd);
    recPass.clear(); newPass.clear();
    await app.refresh();
    const nfp = (app.state.keys || {}).fingerprint || '';
    const name = r.new_root_file_name || 'root.ikkey';
    replace(recStatus, notice('ok', 'Done. ' + (r.new_root_file && nfp ? 'Your fingerprint is now ' + nfp + '. Tell your regional hosts another way than an invite (a call, a different app).' : '')),
      r.new_root_file ? buttons(button('Download the new root key', async () => saveBase64(name, r.new_root_file), { kind: 'primary', icon: 'save' })) : null,
      keyChangeAdvice());
    if (r.new_root_file) saveBase64(name, r.new_root_file);
  }, { kind: 'danger', status: recStatus });

  const importStatus = statusArea();
  const impFile = h('input', { type: 'file', id: 'imp-file', accept: '.ikkey' });
  const impPass = passphraseOne('Its passphrase');
  const imp = button('Import', async () => {
    if (!impFile.files[0]) throw new Error('Choose the root key file.');
    const fd = new FormData();
    fd.append('file', impFile.files[0]);
    fd.append('passphrase', impPass.get());
    await api.post('/api/key/import', fd);
    impPass.clear();
    replace(importStatus, notice('ok', 'Imported.'));
    await app.refresh();
  }, { status: importStatus });

  replace(root, h('div', null,
    h('h1', { tabindex: '-1', id: 'page-title' }, 'Keys'),
    k.key_change_at ? keyChangeAdvice() : null,
    section('Your fingerprint', h('p', { class: 'fingerprint' }, k.fingerprint || 'No keys yet'),
      small('Regional hosts type the first 12 characters. Tell it to them another way than the invite (a call, another app).')),
    section('Publishing key',
      d.expires_at ? para('Valid until ', strong(fmtDate(d.expires_at)), '.') : para('No publishing key yet.'),
      d.expired ? notice('bad', 'It has expired: your server list is no longer updated.') : d.renew_soon ? notice('warn', 'It expires soon. Renew it now.') : null,
      needsRecovery ? notice('info', 'Renewing also needs your recovery key, because the game zips your players have only know your previous root key.') : null,
      para('Your root key vouches for the publishing key for 120 days at a time. Renewing asks for your root passphrase' + (needsRecovery ? ' and your recovery key.' : '.')),
      rootFileField, pass.el, coBox, buttons(renew), renewStatus,
      h('details', { class: 'inline-details' }, h('summary', null, 'The publishing key was stolen'), para('If this computer was broken into, replace the publishing key. It needs your root passphrase' + (needsRecovery ? ' and your recovery key (above).' : '.')), buttons(revoke), revokeStatus)),
    section('Recovery key',
      k.recovery ? para(k.recovery_saved ? 'You saved the recovery file. Keep it away from this computer.' : 'Make sure the recovery file is saved somewhere other than this computer.') : notice('warn', 'You have no recovery key.'),
      h('details', { class: 'inline-details' }, h('summary', null, 'Use the recovery key…'),
        para('Only if your root key was lost or stolen. The recovery key revokes the keys you tick and can make a new root key, without a new game zip.'),
        h('div', { class: 'field' }, h('label', { for: 'rec-file' }, 'Recovery file'), recFile), recPass.el,
        revokeBoxes.length ? h('fieldset', null, h('legend', null, 'Revoke these keys'), revokeBoxes.map((c) => c.el)) : null,
        newRoot.el, newPass.el, keyChangeAdvice(), buttons(recover), recStatus)),
    section('Root key file',
      para(k.has_root ? 'Your root key is kept on this computer, locked with your passphrase.' : 'Your root key is not kept on this computer.'),
      h('details', { class: 'inline-details' }, h('summary', null, 'Import a root key file'), h('div', { class: 'field' }, h('label', { for: 'imp-file' }, 'Root key file'), impFile), impPass.el, buttons(imp), importStatus))));
}

// Settings page.
export async function settingsPage(root, app) {
  const hc = app.state.host || {};
  const status = statusArea();
  const auto = checkbox({ label: 'Start with this computer', checked: !!(app.state.autostart || {}).on || !!hc.autostart, onchange: async (v) => {
    try { const r = await api.post('/api/autostart', { enable: v }); replace(status, checksList(r.checks || [], { label: 'Start with this computer' })); } catch (e) { replace(status, notice('bad', e.message)); auto.set(!v); }
  } });
  const upnp = checkbox({ label: 'Forward ports automatically (UPnP/NAT-PMP)', checked: !!hc.upnp, help: 'Most routers refuse port 443 this way.', onchange: async (v) => {
    try { await api.post('/api/ports/upnp', { enable: v }); replace(status, notice('ok', 'Saved.')); } catch (e) { replace(status, notice('bad', e.message)); upnp.set(!v); }
  } });
  const wake = checkbox({ label: 'Keep this computer awake while a server runs', checked: hc.wake_lock !== false });
  const weekly = checkbox({ label: 'Check for a newer IKEMEN Server Host once a week', checked: !!hc.update_check, help: 'Asks GitHub; off by default.' });
  const port = numberInput({ label: 'Port of this page', value: hc.ui_port || 7380, min: 1024, max: 65535, whole: true, help: 'Takes effect after the app restarts.' });
  const save = button('Save', async () => {
    await api.post('/api/settings', { wake_lock: wake.get(), update_check: weekly.get(), ui_port: port.get() });
    replace(status, notice('ok', 'Saved.'));
    await app.refresh();
  }, { kind: 'primary', status });
  const out = button('Log out of this page', async () => { await api.post('/api/logout', {}); location.hash = '#/'; location.reload(); });
  replace(root, h('div', null,
    h('h1', { tabindex: '-1', id: 'page-title' }, 'Settings'),
    section('Settings', auto.el, upnp.el, wake.el, weekly.el, port.el, buttons(save), status),
    section('Data folder', para(code(((app.state.paths || {}).root) || '?')),
      small('To use another folder, stop the app, move the folder, and start the app with --data <new folder>.')),
    section('Session', buttons(out)),
    phonesNote()));
}
