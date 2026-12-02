// The creator's Regional hosts pages: host codes and the hosts' requests (hostcodes.js), invite a
// host (§1.2), add a host from a reply code with the approval report (§1.4), and the hosts table
// with pause / resume / remove.
import { h, append, replace, clear, fmtDate, ago, pick, copyText } from './dom.js';
import { api, seg } from './api.js';
import {
  notice, section, sub, para, small, code, strong, textInput, numberInput, selectInput, checkbox, button, buttons,
  statusArea, checksList, codeBox, table, confirm, stateBadge, badge, keyChangeAdvice,
} from './ui.js';
import { REGIONS } from './steps.js';
import { hostCodesTab, requestsTab, requestsBadge, onRequests } from './hostcodes.js';

export async function regionalPage(root, app, tab) {
  const tabs = [['hosts', 'Hosts'], ['codes', 'Host codes'], ['requests', 'Requests'], ['invite', 'Invite a host'], ['approve', 'Add a host from a reply code'], ['invites', 'Invites']];
  tab = tabs.some(([t]) => t === tab) ? tab : 'hosts';
  const body = h('div', { class: 'tab-body' }, h('p', { class: 'loading' }, 'Loading…'));
  const count = h('span', { class: 'tab-count' });
  const drawCount = () => {
    replace(count, requestsBadge(app));
    reqLink.setAttribute('aria-label', 'Requests' + (count.textContent ? ', ' + count.textContent + ' waiting' : ''));
  };
  const links = tabs.map(([t, l]) => h('a', { href: '#/regional/' + t, class: 'tab' + (t === tab ? ' active' : ''), 'aria-current': t === tab ? 'page' : null }, l, t === 'requests' ? [' ', count] : null));
  const reqLink = links[tabs.findIndex(([t]) => t === 'requests')];
  drawCount();
  replace(root, h('div', null,
    h('h1', { tabindex: '-1', id: 'page-title' }, 'Regional hosts'),
    para('People in other regions can run a server for your game. Each region has its own players, accounts and ladder, with your exact settings.'),
    h('nav', { class: 'tabs', 'aria-label': 'Regional hosts' }, links),
    body));
  // A request that arrives or is decided updates the count on the Requests tab.
  onRequests(app, async () => { await app.refresh(); drawCount(); });
  if (tab === 'requests') { await requestsTab(body, app, approvalReport); return; }
  const fn = { hosts: hostsTab, codes: hostCodesTab, invite: inviteTab, approve: approveTab, invites: invitesTab }[tab];
  await fn(body, app);
}

function creatorServers(app) {
  return (app.state.servers || []).filter((s) => ['creator', 'creator-external'].includes(pick(s, 'role', 'Role')));
}

async function inviteTab(body, app) {
  const servers = creatorServers(app);
  if (!servers.length) { replace(body, notice('info', 'Set up your own server first.')); return; }
  const srv = selectInput({ label: 'Settings from your server', options: servers.map((s) => [pick(s, 'id', 'ID'), pick(s, 'title', 'Title') + ' (' + pick(s, 'id', 'ID') + ')']), value: pick(servers[0], 'id', 'ID') });
  const region = selectInput({ label: 'Region', options: REGIONS.concat([['custom', 'Other (type it)']]), value: 'sa', onchange: (v) => { custom.hidden = v !== 'custom'; } });
  const rid = textInput({ label: 'Region id', maxlength: 16 });
  const rlabel = textInput({ label: 'Region name', maxlength: 32 });
  const custom = h('div', { hidden: true }, rid.el, rlabel.el);
  const lock = checkbox({ label: 'Lock the region id', checked: true, help: 'The host can\'t choose another region.' });
  const note = textInput({ label: 'Private note (only you see it)', placeholder: 'e.g. who you are inviting', maxlength: 64 });
  const days = numberInput({ label: 'Valid for (days)', value: 14, min: 1, max: 60, whole: true });
  const status = statusArea();
  const out = h('div');
  const make = button('Make code', async () => {
    const isCustom = region.get() === 'custom';
    const r = await api.post('/api/invites', {
      server: srv.get(), region: isCustom ? rid.get() : region.get(), label: isCustom ? rlabel.get() : (REGIONS.find(([v]) => v === region.get()) || [])[1],
      lock_region: lock.get(), note: note.get(), days: days.get(),
    });
    const keys = app.state.keys || {};
    const fp = r.fingerprint || keys.fingerprint || '';
    const relURL = (app.state.app || {}).releases_url || 'the IKEMEN GO fork\'s releases page';
    const msg = r.message || 'Download IKEMEN Server Host from ' + relURL + ', choose \'I have an invite code\' and paste this code.';
    const msgB = h('button', { type: 'button', class: 'btn btn-secondary' }, 'Copy the message');
    msgB.addEventListener('click', () => copyText(msg + '\n\n' + r.code, msgB));
    replace(out,
      codeBox('Invite code', r.code || '', r.file_name || 'invite.ikinvite'),
      sub('A message to send with it', h('p', { class: 'quote' }, msg), buttons(msgB)),
      h('div', { class: 'fp-box' },
        para('Tell them your key fingerprint ', strong('another way'), ' (a call, a voice message, a different app):'),
        h('p', { class: 'fingerprint' }, fp),
        small('Their app asks them to type the first 12 characters. It is deliberately not in the message above: a code alone proves nothing, because anyone could make one.')));
  }, { kind: 'primary', status });
  replace(body, section('Invite a host',
    para('An invite code is the other way to invite a host: one long code for one host, plus your key fingerprint, which you tell them another way. The easier way is a ', h('a', { href: '#/regional/codes' }, 'host code'), '.'),
    h('div', { class: 'grid2' }, srv.el, region.el, custom, note.el, days.el), lock.el, buttons(make), status, out));
}

async function invitesTab(body) {
  const r = await api.get('/api/invites');
  const list = Array.isArray(r) ? r : [];
  const rows = list.map((iv) => ({
    region: (iv.region || {}).label || (iv.region || {}).id || '', note: iv.note || '', status: stateBadge(expired(iv) && iv.status === 'open' ? 'expired' : iv.status),
    expires: fmtDate(iv.expires_at), used: iv.used_by || '',
    act: iv.status === 'open' ? button('Revoke', async () => {
      if (!await confirm('Revoke this invite?', 'A reply made from it will be refused.', 'Revoke', 'danger')) return;
      await api.del('/api/invites/' + seg(iv.invite_id));
      await invitesTab(body);
    }, { kind: 'danger' }) : '',
  }));
  replace(body, section('Invites',
    list.length ? table(null, [['region', 'Region'], ['note', 'Note'], ['status', 'Status'], ['expires', 'Expires'], ['used', 'Used by'], ['act', '']], rows) : para('No invites yet.')));
}

function expired(iv) { return iv.expires_at && new Date(iv.expires_at) < new Date(); }

async function approveTab(body) {
  const ta = h('textarea', { id: 'reply-code', class: 'code', rows: 5, spellcheck: 'false', placeholder: 'IKH1-REP-…' });
  const file = h('input', { type: 'file', id: 'reply-file', accept: '.ikreply,.txt' });
  file.addEventListener('change', async () => { if (file.files[0]) ta.value = (await file.files[0].text()).trim(); });
  const status = statusArea();
  const report = h('div');
  const check = button('Check this reply', async () => {
    clear(report);
    const r = await api.post('/api/approve/check', { code: ta.value.trim() });
    replace(report, approvalReport(r, ta.value.trim(), async () => { ta.value = ''; clear(report); }));
  }, { kind: 'primary', status });
  replace(body, section('Add a host from a reply code',
    para('Paste the reply code the host sent you. The app checks it and contacts their server from here, as a player would. Nothing is added until you press Add.'),
    h('div', { class: 'field' }, h('label', { for: 'reply-code' }, 'Reply code'), ta,
      h('div', { class: 'inline' }, h('label', { for: 'reply-file', class: 'small' }, 'Or load the file: '), file)),
    buttons(check), status, report));
}

// approvalReport shows CheckReply's report with "Add to the list". o.accept(allowNames), when
// given, adds the host another way (a host code request) instead of posting the reply code.
export function approvalReport(r, codeText, onDone, o = {}) {
  const rep = r.reply || {};
  const sv = rep.server || {};
  const inv = r.invite || {};
  const hc = r.host_code || null;
  const info = r.info;
  const allow = checkbox({ label: 'Allow this name anyway', help: 'The name uses a reserved word (such as "official") or your own name. Allow it only if you are sure.' });
  const status = statusArea();
  const canAdd = r.ok || r.name_only;
  const add = button('Add to the list', async () => {
    if (!r.ok && r.name_only && !allow.get()) throw new Error('Tick "Allow this name anyway" first, or ask the host to choose another name.');
    if (o.accept) await o.accept(allow.get());
    else await api.post('/api/approve/accept', { code: codeText, allow_names: allow.get() });
    replace(status, notice('ok', 'Added and published. The host\'s app will show "Approved" within about 15 minutes.'));
    if (onDone) setTimeout(onDone, 4000);
  }, { kind: 'primary', status, disabled: !canAdd });
  return section('Approval report',
    r.ok ? notice('ok', 'Every check passed.') : r.name_only ? notice('warn', 'Only the name needs your decision.') : notice('bad', 'Some checks failed. This host can\'t be added yet.'),
    table(null, [['k', 'What'], ['v', 'Value']], [
      { k: 'Operator', v: rep.operator || '' }, { k: 'Server name', v: sv.name || '' },
      { k: 'Region', v: (sv.region_label || '') + ' (' + (sv.region || '') + ')' }, { k: 'Address', v: (sv.host || '') + (sv.port && sv.port !== 443 ? ':' + sv.port : '') },
      { k: 'Server id', v: sv.id || '' }, hc ? { k: 'Your host code note', v: hc.note || '' } : { k: 'Your invite note', v: inv.note || '' },
      { k: 'Round trip', v: r.rtt_ns ? Math.round(r.rtt_ns / 1e6) + ' ms' : '' },
    ]),
    checksList(r.lines || [], { label: 'Checks' }),
    info ? h('details', { class: 'inline-details' }, h('summary', null, 'Reported by the host'),
      small('These values come from the host itself. They catch mistakes and old setups, but a dishonest host could report anything.'),
      table(null, [['k', 'What'], ['v', 'Reported by the host']], ['server_id', 'host', 'game', 'build', 'region', 'nakama_version', 'settings_digest', 'modules_digest', 'list_seq', 'signed_at'].map((k) => ({ k, v: String(info[k] === undefined ? '' : info[k]) })))) : null,
    r.name_reserved ? allow.el : null,
    buttons(add), status);
}

async function hostsTab(body, app) {
  const r = await api.get('/api/hosts');
  const hosts = Array.isArray(r) ? r : [];
  const list = (app.state.keys || {}).list || {};
  const status = statusArea();
  const action = (id, act, label, kind) => button(label, async () => {
    if (act === 'remove' && !await confirm('Remove ' + id + '?', 'Players\' games stop offering this server after their next list update. You can invite the host again later.', 'Remove', 'danger')) return;
    const res = await api.post('/api/hosts/' + seg(id) + '/' + act, {});
    await app.refresh();
    await hostsTab(body, app);
    if (res.publish_error) body.prepend(notice('warn', 'Saved, but the list could not be published: ' + res.publish_error));
  }, { kind: kind || 'secondary', status });
  const rows = hosts.map((hs) => {
    const e = hs.entry || {};
    const p = hs.poll || null;
    return {
      region: e.region_label || e.region, host: (e.host || '') + (e.port && e.port !== 443 ? ':' + e.port : ''), op: e.operator || '',
      status: h('span', null, stateBadge(e.status), hs.own ? badge('Yours', 'plain') : null),
      poll: hs.own ? 'Your own' : p ? h('span', null, p.healthy && p.info_ok && p.key_ok ? badge('OK', 'ok') : badge('Problem', 'bad'), ' ', ago(p.polled_at), p.problem ? h('span', { class: 'detail' }, ' ' + p.problem) : null) : 'Not yet',
      digest: hs.own ? '' : p ? (p.digest_match ? badge('Same', 'ok') : badge('Different', 'warn')) : '',
      seq: p && p.mirrored_seq ? String(p.mirrored_seq) : '',
      seen: p && p.creator_seen_at ? 'Seen from ' + (e.region_label || e.region) + ' ' + ago(p.creator_seen_at) : '',
      act: hs.own ? '' : h('div', { class: 'buttons buttons-tight' },
        e.status === 'paused' ? action(e.id, 'resume', 'Resume') : action(e.id, 'pause', 'Pause'), action(e.id, 'remove', 'Remove', 'danger')),
    };
  });
  const pub = button('Publish now', async () => {
    const res = await api.post('/api/publish', {});
    replace(status, notice('ok', 'Published.'));
    await app.refresh();
  }, { status });
  replace(body,
    (app.state.keys || {}).key_change_at ? keyChangeAdvice() : null,
    section('Hosts',
      small('Checked every 10 minutes from this computer. "Different" means the host reports other settings or server code than your list: usually an old setup. These reports come from the host itself.'),
      hosts.length ? table('Servers in your list', [['region', 'Region'], ['host', 'Address'], ['op', 'Operator'], ['status', 'Status'], ['poll', 'Last check'], ['digest', 'Settings'], ['seq', 'List copy'], ['seen', 'Your server seen'], ['act', '']], rows) : para('No servers in the list yet.'),
      list.published_at ? small('Your list was last published ' + ago(list.published_at) + '.') : null,
      buttons(pub), status));
}
