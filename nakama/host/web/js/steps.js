// The wizard steps. Each returns {el, collect?, onResult?, canNext?, nextLabel?, hideCheck?, afterNext?}.
// collect() returns the body for POST /api/wizard/<step>: fields of the API's Answers (one flat
// object for every step, internal/api/answers.go) plus the secrets (token, root_passphrase,
// recovery_passphrase), which are never saved. The API saves the answers and returns
// {ok, checks, data}. afterNext may return 'stay' to keep the page after the last step.
import { h, append, replace, clear, fmtBytes, fmtDate, pick, saveBase64, copyText } from './dom.js';
import { api, q, onEvent } from './api.js';
import { joinSnippetBox } from './hostcodes.js';
import {
  notice, section, sub, para, small, code, strong, textInput, numberInput, selectInput, checkbox, choiceCards,
  button, buttons, statusArea, checksList, progressBar, codeBox, copyLine, pre, table, passphrasePair, folderField,
  confirm, phonesNote, badge, showError,
} from './ui.js';
import { rankingPanel } from './ranking.js';

// The shared region table (nakama/hostproto/regions.go), [id, label] in its order; a test keeps
// this copy equal to it.
export const REGIONS = [
  ['us-west', 'NA West'], ['us-east', 'NA East'], ['latam', 'Central America'], ['sa', 'South America'],
  ['eu', 'Europe'], ['me', 'Middle East'], ['af', 'Africa'], ['sas', 'South Asia'],
  ['sea', 'Southeast Asia'], ['asia', 'East Asia'], ['oce', 'Oceania'],
];

const RE = {
  game: /^[a-z0-9_]{1,32}$/,
  build: /^[A-Za-z0-9._-]{1,64}$/,
  region: /^[a-z0-9-]{1,16}$/,
  server: /^[a-z0-9][a-z0-9-]{0,31}$/,
  host: /^(?=.{4,253}$)([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z][a-z0-9-]{0,61}[a-z0-9]$/i,
  ascii: /^[\x20-\x7e]+$/,
};

function need(cond, msg) { if (!cond) throw new Error(msg); }

// liveServer is the step's server id when that server exists already (the ranking and ports
// pages ask about it), otherwise "".
function liveServer(ctx) {
  return (ctx.state.servers || []).some((s) => s.id === ctx.server) ? ctx.server : '';
}

function wanText(w) {
  if (!w) return null;
  const st = w.state || 'unknown';
  if (st === 'cgnat') {
    return notice('bad', strong('Your internet provider shares one public address among many homes, '),
      'so nobody can reach a server at your home. Ask your provider for a public IPv4 address, or use a rented server (VPS) instead.', vpsHelp());
  }
  if (st === 'double_nat') {
    return notice('bad', strong('There are two routers between this computer and the internet. '),
      'Forwarding a port then needs both of them set up, which many providers\' boxes don\'t allow. Put the provider\'s box in "bridge mode", or use a rented server (VPS).', vpsHelp());
  }
  if (st === 'mismatch') return notice('warn', 'Your router\'s internet address differs from the one your public name points to. The name may still be updating, or a VPN is in use.');
  if (st === 'ok') return notice('ok', 'Your router has a public internet address' + (w.router_wan ? ' (' + w.router_wan + ')' : '') + '. People can reach this computer once the port is forwarded.');
  return notice('info', 'Your router did not say its internet address (many routers have this turned off). That is fine. If you want, open your router\'s status page, copy its "WAN IP" or "Internet IP", type it below and press Check.', w.detail ? h('span', { class: 'detail' }, ' ' + w.detail) : null);
}

export function vpsHelp() {
  return h('details', { class: 'inline-details' }, h('summary', null, 'Use a rented server (VPS) instead'),
    para('A VPS is a computer in a data centre that you rent by the month (a small Linux one is enough). It has its own public address, so no router setup is needed.'),
    h('ol', null,
      h('li', null, 'Rent a small 64-bit Linux server (1 GB of memory or more).'),
      h('li', null, 'Log in with SSH and create a normal user: ', code('adduser ikemen'), ', then ', code('loginctl enable-linger ikemen'), '.'),
      h('li', null, 'As that user, unpack IKEMEN Server Host into the folder ', code('~/ikemen-host'), ' and run ', code('~/ikemen-host/ikemen-host run --background --no-browser'), '. It keeps running after you log out of SSH.'),
      h('li', null, 'On your own computer run ', code('ssh -L 7380:127.0.0.1:7380 ikemen@<your server>'), ', then ', code('ssh ikemen@<your server> ~/ikemen-host/ikemen-host open --print'), ' and open the address it prints.'),
      h('li', null, 'Choose "A rented server (VPS)" at the public-name step.')));
}

// Step: this computer.
export function computerStep(ctx, o) {
  const m = ctx.state.machine || {};
  const a = ctx.answers;
  const el = h('div');
  const rows = [
    ['Computer', (m.os || '?') + ' ' + (m.arch || '')],
    ['Free disk space', fmtBytes(m.free_bytes) + (m.free_bytes !== undefined && m.free_bytes < 2 * 1024 ** 3 ? ' (needs 2 GB or more)' : '')],
    ['Runs as administrator', m.is_admin || m.is_root ? 'Yes' : 'No'],
  ];
  append(el, [table(null, [['k', 'What'], ['v', 'Found']], rows.map(([k, v]) => ({ k, v })))]);

  let blocked = false;
  if (m.is_root && m.os !== 'windows') {
    blocked = true;
    el.append(notice('bad', strong('Don\'t run IKEMEN Server Host as root. '), 'The database refuses to run as root. Create a normal user and run the app as that user:'),
      pre('sudo adduser ikemen\nsudo loginctl enable-linger ikemen\nsu - ikemen\n./ikemen-host'),
      copyLine(null, 'sudo adduser ikemen && sudo loginctl enable-linger ikemen'));
  } else if (m.is_admin && m.os === 'windows') {
    el.append(notice('warn', 'You started this app as an administrator. It works, but it is safer to run it as your normal user.'));
  }
  if (m.os === 'windows' && m.arch === 'arm64') el.append(notice('info', 'On Windows on ARM, Nakama and PostgreSQL run as x64 programs through Windows\' built-in emulation.'));
  if (m.smart_app_control === 'on' || m.smart_app_control === 'evaluation') {
    el.append(notice('bad', strong('Smart App Control is on. '), 'It blocks programs that are not signed, including the server programs, and has no exception list. The server cannot run on this PC unless Smart App Control is turned off in Windows Security (it cannot be turned back on without resetting Windows). A rented server (VPS) avoids this.', vpsHelp()));
  }
  el.append(phonesNote());

  el.append(sub('Where the server\'s files are kept',
    para(h('code', { class: 'wrap' }, m.data_dir || '?')),
    small('The app keeps its programs, databases, keys and logs here. To use another folder (not inside your game folder, and not on a USB stick formatted FAT or exFAT), close the app and start it again with ', code('--data <folder>'), '.')));
  if (m.non_ascii) {
    el.append(notice('warn', 'The database may fail in a folder whose name has letters outside A-Z (for example a non-English user name). Start the app with ', code('--data ' + (m.suggest_dir || 'C:\\IkemenHost')), ' instead.'));
  }

  let wanBox = null;
  let routerWAN = null;
  if (o.wan) {
    wanBox = h('div', null, small('Press Check to ask your router.'));
    routerWAN = textInput({ label: 'Router\'s internet (WAN) address, optional', value: a.wan_ip || '', placeholder: 'e.g. 203.0.113.7', inputmode: 'decimal', help: 'Only needed when the router did not answer. It stays on this computer.' });
    el.append(sub('Can people reach this computer?',
      small('The app asks your router for its internet address. It only reads; it changes nothing on the router, and nothing is sent to any website.'),
      wanBox, routerWAN.el));
  }
  return {
    el,
    canNext: () => !blocked,
    blockedText: 'Start IKEMEN Server Host as a normal user (see the commands above), then open this page again.',
    collect: () => (routerWAN ? { wan_ip: routerWAN.get() } : {}),
    onResult: (r) => { if (wanBox && r.data && r.data.wan) replace(wanBox, wanText(r.data.wan)); },
  };
}

// Step: programs. The Download button and Next run the same step: it downloads what is
// missing (each file checked against the fingerprint built into this app) with progress bars.
export async function programsStep(ctx) {
  const el = h('div');
  const list = h('div', { class: 'program-list' });
  const status = statusArea();
  const bars = {};
  const join = ctx.join || null;
  const load = async () => {
    const rows = await api.get('/api/programs');
    replace(list, (Array.isArray(rows) ? rows : []).map(programRow));
  };
  const programRow = (p) => {
    const name = p.program;
    const inst = p.installed || {};
    const bar = progressBar('Download of ' + name);
    bar.el.hidden = true;
    bars[name] = bar;
    const fixed = join && name === 'nakama' && join.nakama_version ? join.nakama_version : '';
    const st = inst.version ? badge('Installed ' + inst.version + (inst.source === 'existing' ? ' (your copy)' : ''), 'ok') : badge('Not installed', 'plain');
    const useBox = h('div', { class: 'use-existing', hidden: true });
    const pathF = folderField({ label: 'Your copy of ' + name, help: name === 'postgresql' ? 'The PostgreSQL folder that contains bin/.' : 'The full path of the ' + name + ' program.' });
    const useStatus = statusArea();
    append(useBox, [pathF.el, buttons(button('Use this copy', async () => {
      const r = await api.post('/api/programs/use', { program: name, path: pathF.get() });
      replace(useStatus, r.warning ? notice('warn', r.warning) : notice('ok', 'Using version ' + (r.version || '?') + '.'));
      await load();
    }, { status: useStatus })), useStatus]);
    const useB = h('button', { type: 'button', class: 'btn btn-small btn-secondary' }, 'Use a copy I already have…');
    useB.addEventListener('click', () => { useBox.hidden = !useBox.hidden; });
    return h('div', { class: 'program card-inner' },
      h('div', { class: 'program-head' }, h('strong', null, name + ' ' + (fixed || p.default || '')), st),
      h('dl', { class: 'facts' },
        p.size ? [h('dt', null, 'Size'), h('dd', null, fmtBytes(p.size))] : null,
        p.url ? [h('dt', null, 'From'), h('dd', null, h('code', { class: 'wrap' }, p.url))] : null,
        h('dt', null, 'License'), h('dd', null, p.license || '')),
      fixed ? small('The game\'s creator chose Nakama ' + fixed + '; all servers of the game use it.') : null,
      p.pending_swap ? notice('info', 'An update is downloaded; it is put in place when the servers start next.') : null,
      bar.el, buttons(useB), useBox);
  };
  const off = onEvent((ev) => {
    if (ev.type !== 'progress' || !bars[ev.program]) return;
    bars[ev.program].el.hidden = false;
    bars[ev.program].set(ev.done, ev.total);
  });
  ctx.app.onLeave(off);
  await load();
  const results = h('div');
  const dlAll = button('Download what is missing', async () => {
    const r = await api.post('/api/wizard/programs', { flow: ctx.flow, check: false });
    for (const b of Object.values(bars)) b.done();
    replace(results, checksList(r.checks || [], { label: 'Programs' }));
    await load();
  }, { kind: 'primary', status, icon: 'save', busyLabel: 'Downloading…' });
  append(el, [para('The downloads are about 60 MB together (about 150 MB once installed).'), buttons(dlAll), status, results, list]);
  return { el, collect: () => ({}) };
}

// Step: the game folder.
export function gameStep(ctx) {
  const a = ctx.answers;
  const el = h('div');
  const report = h('div');
  const status = statusArea();
  const existing = folderField({ label: 'Game folder', value: a.game_dir || '', help: 'The folder with the game\'s program (Ikemen_GO.exe or similar), data/ and external/.' });
  const showReport = (r) => { replace(report, r ? reportView(r) : null); };
  const inspect = button('Look at this folder', async () => {
    const r = await api.post('/api/game/inspect', { dir: existing.get() });
    showReport(r.report);
  }, { status, icon: 'folder' });

  // Update the engine files.
  const updStatus = statusArea();
  const tagU = releaseChoice('upd');
  const update = button('Update the engine files from the fork…', async () => {
    const rel = tagU.get();
    const plan = await api.post('/api/game/install-engine', { dir: existing.get(), engine: { mode: 'plan-update', ...rel } });
    const files = plan.files || [];
    const ok = await confirm('Replace these files?', [para('A backup zip of the current files is made first.'), pre(files.join('\n') || '(nothing to replace)')], 'Back up and replace', 'danger');
    if (!ok) return;
    const r = await api.post('/api/game/install-engine', { dir: existing.get(), engine: { mode: 'update', ...rel } });
    replace(updStatus, notice('ok', 'Updated ' + (r.files || []).length + ' files from ' + (r.release || 'the fork') + '. The backup is in the app\'s backups folder.'));
  }, { status: updStatus });

  // A new folder from the fork.
  const newDir = folderField({ label: 'Make the game folder here', value: '', help: 'A new, empty folder (its full path).' });
  const tagN = releaseChoice('new');
  const PLATS = ['windows', 'linux', 'macos', 'android', 'ios'];
  const plats = PLATS.map((p) => checkbox({ label: { windows: 'Windows', linux: 'Linux', macos: 'macOS', android: 'Android', ios: 'iOS' }[p], checked: ['windows', 'linux', 'macos'].includes(p) }));
  const newStatus = statusArea();
  let unpacked = '';
  const engineNew = () => {
    const platforms = PLATS.filter((_, i) => plats[i].get());
    need(platforms.length, 'Tick at least one system.');
    return { mode: 'new', ...tagN.get(), platforms };
  };
  const install = button('Download and unpack', async () => {
    const r = await api.post('/api/game/install-engine', { dir: newDir.get(), engine: engineNew() });
    unpacked = newDir.get();
    replace(newStatus, notice('ok', 'Unpacked ' + (r.files || []).length + ' files from ' + (r.release || 'the fork') + '.'));
    existing.set(newDir.get());
    const rep = await api.post('/api/game/inspect', { dir: newDir.get() });
    showReport(rep.report);
  }, { kind: 'primary', status: newStatus });

  const optA = h('div', null, existing.el, buttons(inspect), status, report,
    h('details', { class: 'inline-details' }, h('summary', null, 'Update the engine files from the fork'), small('Replaces the engine programs and scripts with the fork\'s release. Your characters, stages and settings stay.'), tagU.el, buttons(update), updStatus));
  const optB = h('div', { hidden: true }, newDir.el, tagN.el,
    h('fieldset', { class: 'choices-inline' }, h('legend', null, 'Systems to include'), plats.map((p) => p.el)),
    small('Each download is checked against the fork\'s signed checksums before it is unpacked.'), buttons(install), newStatus);
  const choice = choiceCards({
    legend: 'Your game folder', value: 'existing', compact: true,
    options: [
      { value: 'existing', label: 'I already have a game folder' },
      { value: 'new', label: 'Start a new game folder from the IKEMEN GO fork' },
    ],
    onchange: (v) => { optA.hidden = v !== 'existing'; optB.hidden = v !== 'new'; },
  });
  append(el, [choice.el, optA, optB]);
  return {
    el,
    collect: () => {
      if (choice.get() === 'new' && unpacked !== newDir.get()) {
        need(newDir.get(), 'Choose the folder for the new game.');
        return { game_dir: newDir.get(), engine: engineNew() };
      }
      const dir = choice.get() === 'new' ? newDir.get() : existing.get();
      need(dir, 'Choose the game folder.');
      return { game_dir: dir, engine: null };
    },
    onResult: (r) => { if (r.data && r.data.report) showReport(r.data.report); },
  };
}

function releaseChoice(name) {
  const tag = textInput({ label: 'Release tag', placeholder: 'e.g. v1.0.0' });
  const nightlyOK = checkbox({ label: 'I understand that the nightly build changes all the time and may be broken' });
  const box = h('div', { hidden: true }, tag.el);
  const nbox = h('div', { hidden: true }, notice('warn', 'The nightly build is a moving build: what you get today may differ from tomorrow\'s.'), nightlyOK.el);
  const c = choiceCards({
    legend: 'Which release', compact: true, value: 'latest',
    options: [{ value: 'latest', label: 'The latest release (recommended)' }, { value: 'nightly', label: 'Nightly build' }, { value: 'tag', label: 'A release I name' }],
    onchange: (v) => { box.hidden = v !== 'tag'; nbox.hidden = v !== 'nightly'; },
  });
  return {
    el: h('div', { 'data-release': name }, c.el, box, nbox),
    // The engine answers' tag fields (EngineAnswers: tag, nightly_ok).
    get() {
      const v = c.get();
      if (v === 'nightly') { need(nightlyOK.get(), 'Tick the nightly warning first.'); return { tag: 'nightly', nightly_ok: true }; }
      if (v === 'tag') { need(tag.get(), 'Type the release tag.'); return { tag: tag.get() }; }
      return { tag: '' };
    },
  };
}

// The screenpack's online menu items, as players see them.
const MENU_NAMES = { onlinematch: 'Online match', onlineranked: 'Ranked match', onlinelobby: 'Lobbies', onlinerankings: 'Rankings', onlinetournaments: 'Tournaments', onlineserver: 'Server choice' };
const menuName = (k) => MENU_NAMES[k] || k;

export function reportView(r) {
  const bins = pick(r, 'engine_binaries', 'EngineBinaries') || [];
  const items = pick(r, 'menu_items', 'MenuItems') || {};
  const probs = pick(r, 'problems', 'Problems') || [];
  const sj = pick(r, 'servers_json', 'ServersJSON');
  const fork = pick(r, 'fork_engine', 'ForkEngine');
  const motifRead = pick(r, 'motif_read', 'MotifRead');
  return h('div', { class: 'report' },
    checksList([
      { label: 'Engine programs: ' + (bins.length ? bins.join(', ') : 'none found'), ok: bins.length > 0 },
      { label: fork ? 'The engine is an IKEMEN GO fork build with online play' : 'The engine is not a fork build with online play', ok: !!fork, detail: fork ? '' : 'Use "Update the engine files from the fork".' },
      { label: 'Screenpack: ' + (pick(r, 'motif', 'Motif') || 'not found'), ok: !!motifRead, detail: motifRead ? '' : 'The file cannot be read.' },
      motifRead ? { label: 'Online menu items: ' + Object.entries(items).map(([k, v]) => menuName(k) + (v ? '' : ' (missing)')).join(', '), ok: Object.values(items).every(Boolean), warn: true } : null,
      { label: sj ? 'Has a server file (data/online/servers.json) with ' + ((sj.servers || []).length) + ' server(s)' : 'No server file yet (it is written later)', ok: true },
    ].filter(Boolean), { label: 'What is in the folder' }),
    probs.length ? notice('warn', h('ul', null, probs.map((p) => h('li', null, p)))) : null);
}

// Step: game identity. The suggestions come from the game folder (its name, and an existing
// servers.json).
export async function identityStep(ctx) {
  const a = ctx.answers;
  let sug = {};
  if (a.game_dir && !a.game) {
    try { sug = (await api.post('/api/game/inspect', { dir: a.game_dir })).suggest || {}; } catch (e) { sug = {}; }
  }
  const dirName = String(a.game_dir || '').split(/[\\/]/).filter(Boolean).pop() || '';
  const gameSug = a.game || sug.game || '';
  const titleSug = a.title || sug.title || dirName;
  const game = textInput({ label: 'Game id', value: gameSug, maxlength: 32, help: 'Lowercase letters, digits and _. Changing it later starts every rating over.' });
  const build = textInput({ label: 'Build', value: a.build || sug.build || (titleSug.replace(/[^A-Za-z0-9]/g, '') + 'Online1'), maxlength: 64, help: 'Change it whenever content, [Common] config, scripts or the engine change: players on different builds never match.' });
  const title = textInput({ label: 'Title', value: titleSug, maxlength: 48, help: 'Your game\'s name as players see it (up to 48 characters).' });
  const creatorName = textInput({ label: 'Your name as the game\'s creator', value: a.creator_name || '', maxlength: 32, help: 'Shown to regional hosts and in the server menu.' });
  const custom = h('div', { hidden: true });
  const regionId = textInput({ label: 'Region id', value: a.region || '', maxlength: 16, help: 'Lowercase letters, digits and -.' });
  const regionLabel = textInput({ label: 'Region name', value: a.region_label || '', maxlength: 32 });
  append(custom, [regionId.el, regionLabel.el]);
  const known = REGIONS.some(([v]) => v === a.region);
  const serverID = textInput({ label: 'Server id', value: a.server_id || '', maxlength: 32, help: 'Usually <game>-<region>.' });
  let touched = !!a.server_id;
  serverID.input.addEventListener('input', () => { touched = true; });
  const regionSel = selectInput({
    label: 'Your server\'s region', value: a.region ? (known ? a.region : 'custom') : 'us-west',
    options: REGIONS.concat([['custom', 'Other (type it)']]),
    onchange: (v) => { custom.hidden = v !== 'custom'; suggest(); },
  });
  custom.hidden = regionSel.get() !== 'custom';
  const region = () => (regionSel.get() === 'custom' ? regionId.get() : regionSel.get());
  const suggest = () => { if (!touched) serverID.set((game.get() || 'game').replace(/_/g, '-') + '-' + (region() || 'region')); };
  game.input.addEventListener('input', suggest);
  regionId.input.addEventListener('input', suggest);
  suggest();
  const el = h('div', { class: 'grid2' }, game.el, build.el, title.el, creatorName.el, regionSel.el, custom, serverID.el);
  return {
    el,
    collect: () => {
      need(RE.game.test(game.get()), 'The game id may use only a-z, 0-9 and _ (1 to 32).');
      need(RE.build.test(build.get()), 'The build may use only letters, digits, . _ and - (1 to 64).');
      need(title.get() && title.get().length <= 48, 'Type a title (up to 48 characters).');
      need(RE.region.test(region()), 'The region id may use only a-z, 0-9 and - (1 to 16).');
      need(RE.server.test(serverID.get()), 'The server id starts with a letter or digit and uses only a-z, 0-9 and - (up to 32).');
      need(creatorName.get() && RE.ascii.test(creatorName.get()), 'Type your name with plain letters, digits and punctuation.');
      const label = regionSel.get() === 'custom' ? regionLabel.get() : (REGIONS.find(([v]) => v === region()) || [])[1];
      return { game: game.get(), build: build.get(), title: title.get(), creator_name: creatorName.get(), region: region(), region_label: label, server_id: serverID.get() };
    },
  };
}

// Step: ranking.
export async function rankingStep(ctx) {
  const a = ctx.answers;
  const panel = await rankingPanel(liveServer(ctx), a.ranking, a.ranked_rules);
  return { el: panel.el, collect: () => panel.get() };
}

// Step: public name.
export function publicStep(ctx) {
  const a = ctx.answers.public || {};
  const sid = ctx.answers.server_id || ctx.server || 'server';
  const el = h('div');
  const saved = !!ctx.state.duckdns_token_saved;

  const token = textInput({ label: 'DuckDNS token', type: 'password', autocomplete: 'off', placeholder: saved ? 'Saved. Type a new one to replace it.' : '', help: 'It is kept in a protected file on this computer and only sent to DuckDNS.' });
  const name = textInput({ label: 'Your DuckDNS name', value: a.kind === 'duckdns' ? a.name || '' : '', placeholder: 'mygame', help: 'Only the name part, without .duckdns.org.' });
  const useSub = checkbox({ label: 'Put this server under a sub-name', checked: a.kind !== 'duckdns' || !!a.sub, help: 'Lets one DuckDNS name serve several servers.' });
  const preview = h('p', { class: 'preview' });
  const upd = () => { preview.textContent = 'Players will connect to: ' + (useSub.get() ? sid + '.' : '') + (name.get() || 'name') + '.duckdns.org' + (alt.get() ? ':' + (ext.get() || 8443) : ''); };
  const alt = checkbox({ label: 'My internet provider blocks incoming port 443', checked: !!a.alt_port, onchange: (v) => { altBox.hidden = !v; upd(); } });
  const ext = numberInput({ label: 'Outside port', value: a.alt_port && a.port ? a.port : 8443, min: 1024, max: 65535, whole: true, onchange: upd });
  const altBox = h('div', { hidden: !a.alt_port }, ext.el, small('The certificate then comes through DuckDNS instead of port 443. That needs Caddy with the DuckDNS add-on, which this app does not download: get the caddy-duckdns file for your system from the IKEMEN release page, unpack it and run ', code('ikemen-host programs use caddy <the caddy program from it>'), ' first. Players\' games get the port from your server list, so they need nothing extra.'));
  name.input.addEventListener('input', upd);
  useSub.input.addEventListener('change', upd);
  upd();
  const duck = h('div', null,
    h('ol', { class: 'howto' },
      h('li', null, 'Go to www.duckdns.org in your browser and sign in (with a Google, GitHub or other account).'),
      h('li', null, 'Type a name in "sub domain" and press "add domain".'),
      h('li', null, 'Copy the "token" shown at the top of the page and paste it here.')),
    token.el, name.el, useSub.el, preview, alt.el, altBox);

  const host = textInput({ label: 'Server name (host)', value: a.kind === 'domain' ? a.host || '' : '', placeholder: 'play.example.org', help: 'The full name players connect to.' });
  const domain = h('div', null, para('In your domain\'s DNS settings, make an A record for the name below.'),
    notice('info', 'Point an A record for this name to your public internet address. Your router\'s status page shows it as "WAN IP" or "Internet IP".'), host.el);
  const vpsHost = textInput({ label: 'Server name (host)', value: a.kind === 'vps' ? a.host || '' : '', placeholder: 'play.example.org', help: 'A name with an A record pointing to the VPS\'s address.' });
  const vps = h('div', null, para('On a VPS, players reach the server directly on port 443; the Ports step shows the one-time command that allows it.'), vpsHost.el);
  // Test mode only (IKEMEN_HOST_TEST=1): a *.ikemen.test name served on a local port.
  const testHost = textInput({ label: 'Test name', value: a.kind === 'test' ? a.host || '' : '', placeholder: 'creator.ikemen.test' });
  const testPort = numberInput({ label: 'Port', value: a.kind === 'test' ? a.port || '' : '', min: 1024, max: 65535, whole: true });
  const test = h('div', null, notice('warn', 'Test mode: this name works only on this computer.'), testHost.el, testPort.el);

  const options = [
    { value: 'duckdns', label: 'Free DuckDNS name', help: 'Recommended. Free, and it follows your home address when it changes.' },
    { value: 'domain', label: 'My own domain', help: 'A name you already own.' },
    { value: 'vps', label: 'A rented server (VPS)', help: 'This app runs on a server in a data centre.' },
  ];
  if (ctx.state.test_mode) options.push({ value: 'test', label: 'Test name (test mode)', help: 'A *.ikemen.test name for tests on this computer.' });
  const show = (v) => { duck.hidden = v !== 'duckdns'; domain.hidden = v !== 'domain'; vps.hidden = v !== 'vps'; test.hidden = v !== 'test'; };
  const kind = choiceCards({ legend: 'How players find your server', value: a.kind || 'duckdns', options, onchange: show });
  show(kind.get());
  append(el, [kind.el, duck, domain, vps, test]);
  return {
    el,
    collect: () => {
      const k = kind.get();
      const pub = { kind: k, name: '', sub: '', host: '', port: 0, alt_port: false };
      if (k === 'duckdns') {
        need(token.get() || saved, 'Paste your DuckDNS token.');
        need(/^[a-z0-9-]{1,63}$/i.test(name.get()), 'Type your DuckDNS name (letters, digits and -).');
        Object.assign(pub, { name: name.get().toLowerCase(), sub: useSub.get() ? sid : '', alt_port: alt.get(), port: alt.get() ? ext.get() : 443 });
        const b = { public: pub };
        if (token.get()) b.token = token.get();
        return b;
      }
      if (k === 'test') {
        need(/\.ikemen\.test$/.test(testHost.get()), 'Type a name ending in .ikemen.test.');
        need(testPort.get(), 'Type the port.');
        return { public: Object.assign(pub, { host: testHost.get().toLowerCase(), port: testPort.get() }) };
      }
      const hv = (k === 'vps' ? vpsHost : host).get().toLowerCase();
      need(RE.host.test(hv), 'Type a full name such as play.example.org.');
      return { public: Object.assign(pub, { host: hv, port: 443 }) };
    },
    onResult: (r, checkOnly) => { if (!checkOnly) token.set(''); },
  };
}

// Step: ports and router.
export async function portsStep(ctx) {
  const a = ctx.answers;
  const el = h('div');
  const panel = await portsPanel(ctx, liveServer(ctx), a.public || {}, a);
  el.append(panel.el);
  return { el, collect: () => panel.get() };
}

// portsPanel is the Ports page (GET /api/ports: StepResult whose data holds the forwards, this
// computer's address, the router, the firewall). o.dashboard: shown on a server's page, where
// the relay choice is not saved (it is a setup answer), so the toggle is left out.
export async function portsPanel(ctx, serverID, pub, a, o = {}) {
  const res = await api.get('/api/ports' + q({ server: serverID }));
  const d = res.data || {};
  const hostCfg = ctx.state.host || {};
  const relayCfg = hostCfg.relay || {};
  const el = h('div');
  const isVPS = pub.kind === 'vps';
  const lan = d.lan || {};
  const gw = d.gateway || {};
  const forwards = d.forwards || [];
  if (!isVPS) {
    el.append(sub('This computer on your network',
      table(null, [['k', 'What'], ['v', 'Value']], [
        { k: 'Address', v: String(lan.ip || '?') + (lan.interface ? ' (' + lan.interface + ')' : '') },
        { k: 'Hardware address (MAC)', v: lan.mac || '?' },
        { k: 'Router', v: gw.address ? routerLink(gw.admin_url, gw.address) : 'not found' },
      ]),
      small('These stay on this computer; they are never sent anywhere.')));
    el.append(sub('Forward this port on your router',
      forwards.length ? table('Port forwarding', [['proto', 'Type'], ['ext', 'Outside port'], ['to', 'Send to'], ['need', 'Needed?'], ['what', 'What for']],
        forwards.map((f) => ({ proto: String(f.protocol || '').toUpperCase(), ext: String(f.external_port), to: String(f.internal_ip) + ':' + f.internal_port, need: f.required ? 'Yes' : 'Optional', what: f.purpose || '' })))
        : para('This computer\'s network address was not found, so the table can\'t be filled in.'),
      notice('warn', strong(d.never_forward || 'Never forward Nakama\'s own ports or the database port.'), ' Only the ports above.'),
      d.caddy_port && d.caddy_port !== 8443 ? small('Port 8443 is already used by another program on this computer, so the server uses ' + d.caddy_port + ' instead. The table above already shows it.') : null,
      d.dhcp_reservation ? para(d.dhcp_reservation) : null,
      (d.brand_hints || []).length ? h('details', { class: 'inline-details' }, h('summary', null, 'Where to find it on common routers'),
        table(null, [['brand', 'Router'], ['forwarding', 'Port forwarding'], ['reservation', 'Address reservation']], d.brand_hints)) : null));
  } else {
    el.append(sub('Open the port on your VPS',
      para('A VPS has no router. Open TCP 443 (and UDP ' + (relayCfg.port || 17360) + ' for the relay) in your provider\'s firewall.'),
      para('The server must listen on port 443 directly. Linux allows that only after one admin command. Run one of these once (this app never runs them):'),
      pre('echo \'net.ipv4.ip_unprivileged_port_start=443\' | sudo tee /etc/sysctl.d/50-ikemen-host.conf && sudo sysctl --system\nsudo setcap cap_net_bind_service=+ep <data folder>/programs/caddy/caddy'),
      small('The first lets any program of any user use port 443 and up. The second (setcap) must be run again after each Caddy update. If you prefer neither, redirect port 443 to 8443 in your provider\'s firewall.')));
  }
  if (d.firewall) el.append(firewallView(d.firewall));
  if (d.wan) el.append(sub('Your connection', wanText(d.wan)));

  const relay = checkbox({ label: 'UDP relay', checked: a.relay !== undefined && a.relay !== null ? !!a.relay : relayCfg.enabled !== false, help: 'Helps players whose connection can\'t reach each other directly; needs the UDP forward.' });
  const upStatus = statusArea();
  const showMaps = (list) => replace(upStatus, (list || []).map((m) => notice(m.mapped ? 'ok' : 'warn',
    (m.mapped ? 'Forwarded ' : 'Not forwarded ') + String(m.protocol || '').toUpperCase() + ' ' + (m.external_port || '') + '. ', m.message || '')));
  const upnp = button('Try automatic (UPnP/NAT-PMP)', async () => {
    const r = await api.post('/api/ports/upnp', { enable: true });
    replace(upStatus, notice('info', r.note || 'Turned on. The router is asked in the background.'));
    await new Promise((ok) => setTimeout(ok, 3000));
    const again = await api.get('/api/ports' + q({ server: serverID }));
    if (((again.data || {}).upnp_status || []).length) showMaps(again.data.upnp_status);
  }, { status: upStatus });
  if ((d.upnp_status || []).length) showMaps(d.upnp_status);
  el.append(sub('Options', o.dashboard ? null : relay.el,
    isVPS ? null : h('div', null,
      notice('info', 'Most routers refuse to open port 443 automatically; you will probably need the manual steps above. Automatic forwarding lasts while the app runs and is removed when it stops.'),
      buttons(upnp), upStatus)));
  return { el, get: () => ({ relay: relay.get() }) };
}

function routerLink(url, gw) {
  // Only a plain http://<address>/ link to the router (no paths, no other hosts).
  if (url && /^http:\/\/(\d{1,3}\.){3}\d{1,3}\/$|^http:\/\/\[[0-9a-f:]+\]\/$/i.test(url)) {
    const link = h('a', { target: '_blank', rel: 'noopener noreferrer' }, String(gw));
    link.href = url;
    return h('span', null, link, ' (opens your router\'s page)');
  }
  return String(gw);
}

export function firewallView(f) {
  const finds = f.findings || [];
  return sub('Firewall',
    finds.length ? h('ul', { class: 'bare' }, finds.map((x) => h('li', null, notice(x.severity === 'error' ? 'bad' : x.severity === 'warn' ? 'warn' : 'info', x.text || '')))) : small('Nothing to change.'),
    (f.commands || []).length ? h('div', null, small('To fix it, run these in an administrator terminal (this app never runs them):'), pre(f.commands.join('\n'))) : null);
}

// Step: start, with the checklist the API answers (internal/api checklist).
export function startStep(ctx) {
  const el = h('div');
  const listBox = h('div');
  const extra = h('div');
  const status = statusArea();
  const draw = (checks) => {
    replace(listBox, checks.length ? checksList(checks, { label: 'Start checklist' }) : null);
    clear(extra);
    const by = Object.fromEntries(checks.map((c) => [c.id, c]));
    const cert = by.certificate;
    if (cert && (cert.warn || !cert.ok)) extra.append(troubleshooting());
    const hp = by.hairpin;
    if (hp && hp.warn && ctx.answers.game_dir) {
      const lpStatus = statusArea();
      extra.append(notice('warn', 'Your router doesn\'t let this network reach your public address. Players outside are fine; for your own copy of the game use the local profile.'),
        buttons(button('Write a local profile for my copy', async () => {
          const r = await api.post('/api/game/write-local-profile', { dir: ctx.answers.game_dir, server: ctx.server || ctx.answers.server_id });
          replace(lpStatus, checksList(r.checks || [], { label: 'Local profile' }));
        }, { status: lpStatus })), lpStatus);
    }
  };
  const start = button('Start the server', async () => {
    replace(listBox, notice('info', 'Starting: the database, Nakama and Caddy start in turn. The first start takes a minute or two.'));
    const r = await api.post('/api/wizard/start', { flow: ctx.flow, check: false });
    draw(r.checks || []);
    await ctx.app.refresh();
  }, { kind: 'primary', status, busyLabel: 'Starting…' });
  append(el, [para('Each line turns green when that part works. The certificate line can take a few minutes; press Check to look again.'), buttons(start), status, listBox, extra]);
  return { el, onResult: (r) => draw(r.checks || []) };
}

function troubleshooting() {
  return h('details', { class: 'inline-details', open: true }, h('summary', null, 'The internet has not reached this computer yet'),
    h('ul', null,
      h('li', null, 'Check the port forward on your router: TCP 443 to this computer\'s address and the port shown at the Ports step.'),
      h('li', null, 'Make sure this computer\'s address is reserved on the router and has not changed.'),
      h('li', null, 'Allow the server through this computer\'s firewall (the Ports step shows how).'),
      h('li', null, 'Check that your public name points to your current internet address.'),
      h('li', null, 'Some providers block incoming port 443: go back to the public-name step and choose the alternate port.'),
      h('li', null, 'Test from a phone on mobile data (not your Wi-Fi): open your server\'s name followed by /healthcheck in its browser.')));
}

// Step: autostart.
export function autostartStep(ctx) {
  const a = ctx.answers;
  const os = (ctx.state.machine || {}).os;
  const status = statusArea();
  const t = checkbox({
    label: 'Start the server when I log in to this computer', checked: a.autostart !== undefined && a.autostart !== null ? !!a.autostart : !!(ctx.state.autostart || {}).on, strong: true,
    onchange: async (v) => {
      clear(status);
      try {
        const r = await api.post('/api/autostart', { enable: v });
        replace(status, checksList(r.checks || [], { label: 'Start with this computer' }));
      } catch (e) { showError(e, status); t.set(!v); }
    },
  });
  const el = h('div', null, t.el, status,
    para('The server is only online while this computer is on and awake. While a server runs, the app keeps the computer from going to sleep by itself.'),
    notice('info', 'Closing a laptop\'s lid or choosing Sleep still stops the server.'),
    os === 'windows' ? small('Windows starts it when you log in, not at power-on. For a start without logging in, use Windows\' automatic sign-in.') : null,
    os === 'darwin' ? small('If your game folder is under Desktop, Documents or Downloads, macOS may ask to allow access to "Files and Folders".') : null,
    os === 'linux' ? small('On Linux the server can keep running after you log out ("linger"); the app tries to turn that on and shows the result.') : null);
  return { el, collect: () => ({ autostart: t.get() }) };
}

// Step: keys (root, recovery, publishing key and the first signed list in one go, through
// POST /api/key/setup; its answer holds the key files, offered only on this page).
export function keysStep(ctx) {
  const keys = ctx.state.keys || {};
  const a = ctx.answers.recovery_key || {};
  const el = h('div');
  const status = statusArea();
  const done = h('div');
  let files = null;
  let recoverySkipped = false;

  const savedTick = checkbox({ label: 'I saved the recovery file somewhere other than this computer', checked: !!a.saved || !!keys.recovery_saved, strong: true });
  const rootTick = checkbox({ label: 'I downloaded the root key file and keep a copy outside this computer', strong: true });
  const showDone = (d) => {
    files = d;
    const fp = d.fingerprint || keys.fingerprint;
    replace(done,
      section('Your key fingerprint',
        h('p', { class: 'fingerprint', 'aria-label': 'Fingerprint' }, fp || ''),
        para('Regional hosts type the first 12 characters of this to make sure an invite really comes from you. Tell it to them another way than the invite (a call, a different app). You can always see it on the Keys page.')),
      d.root_file || d.recovery_file ? notice('warn', strong('Download your files now. '), 'They are offered only on this page: leaving or reloading it before you saved them loses them.') : null,
      d.root_file ? sub('Root key backup',
        para('This file is your root key, locked with your passphrase. Keep it somewhere safe outside this computer, such as a USB stick or a password manager.'),
        d.kept_on_disk === false ? notice('bad', 'You chose not to keep the root key on this computer, so this file is its only copy.') : null,
        buttons(button('Download the root key', async () => saveBase64(d.root_file_name || 'root.ikkey', d.root_file), { icon: 'save', kind: 'primary' })),
        rootTick.el) : null,
      d.recovery_file ? sub('Recovery key',
        para('Use it only if your root key is lost or stolen. Keep it away from this computer: if this computer is broken into, the recovery file must not be here.'),
        buttons(button('Download the recovery file', async () => saveBase64(d.recovery_file_name || 'recovery.ikkey', d.recovery_file), { icon: 'save', kind: 'primary' })),
        savedTick.el) : null,
      keys.delegation || d.root_file ? notice('ok', 'Your publishing key is ready. It signs your server list automatically for 120 days at a time; the dashboard reminds you to renew it 30 days before.') : null);
    if (d.root_file) saveBase64(d.root_file_name || 'root.ikkey', d.root_file);
    if (d.root_file || d.recovery_file) {
      // Closing or reloading the tab before both files are saved would lose them for good.
      const guard = (e) => {
        if (rootTick.get() && (!d.recovery_file || savedTick.get())) return;
        e.preventDefault();
        e.returnValue = '';
      };
      window.addEventListener('beforeunload', guard);
      ctx.app.onLeave(() => window.removeEventListener('beforeunload', guard));
    }
  };

  if (keys.fingerprint) {
    showDone({ fingerprint: keys.fingerprint });
    if (keys.recovery && !keys.recovery_saved) done.append(savedTick.el);
    el.append(notice('ok', 'Your keys already exist.'), done);
    return { el, collect: () => ({ recovery_key: { saved: savedTick.get() || !!keys.recovery_saved } }) };
  }

  const root = passphrasePair('Root key passphrase');
  const keep = checkbox({ label: 'Don\'t keep the root key on this computer', help: 'Then root operations (such as renewing the publishing key every few months) ask for the backup file.' });
  const rec = passphrasePair('Recovery key passphrase', 'At least 12 characters. It may be the same as the root passphrase, but a different one is safer.');
  const skip = checkbox({ label: 'Skip the recovery key', onchange: (v) => { recBox.hidden = v; skipWarn.hidden = !v; } });
  const understand = checkbox({ label: 'I understand that without it, a stolen or lost root key means shipping a new game zip', strong: true });
  const skipWarn = h('div', { hidden: true }, understand.el);
  const recBox = h('div', null, rec.el);
  const checksBox = h('div');
  const make = button('Make my keys', async () => {
    const rp = root.get();
    let recp = '';
    if (skip.get()) {
      need(understand.get(), 'Tick that you understand what skipping the recovery key means.');
    } else {
      recp = rec.get();
      if (recp === rp) {
        const ok = await confirm('Same passphrase?', 'Your recovery passphrase is the same as your root passphrase. Anyone who learns one can open both files. Continue anyway?', 'Use the same one', 'danger');
        if (!ok) return;
      }
    }
    const r = await api.post('/api/key/setup', {
      passphrase: rp, recovery_passphrase: recp, keep_root: !keep.get(),
      recovery_skip: skip.get(), recovery_skip_understood: skip.get() && understand.get(),
    });
    replace(checksBox, checksList(r.checks || [], { label: 'Your keys' }));
    if (!r.ok) return;
    root.clear(); rec.clear();
    recoverySkipped = skip.get();
    form.hidden = true;
    showDone(r.data || {});
    await ctx.app.refresh();
  }, { kind: 'primary', status, icon: 'key' });
  const form = h('div', null,
    sub('(a) Root key', para('Your root key is your game\'s identity. Its public part goes into your game; the private part is locked with a passphrase you choose.'), root.el, keep.el),
    sub('(b) Recovery key', para('A second key, used only if the root key is lost or stolen. You download it once and keep it off this computer.'), recBox, skip.el, skipWarn),
    sub('(c) Publishing key', para('Made automatically. It signs your server list every day without asking for your passphrase, and your root key vouches for it for 120 days at a time.')),
    notice('warn', 'Write your passphrases down somewhere safe. Nobody can recover them, not even this app.'),
    buttons(make), status);
  el.append(form, checksBox, done);
  return {
    el,
    hideCheck: true,
    canNext: () => {
      if (!files && !keys.fingerprint) { replace(status, notice('bad', 'Make your keys first.')); return false; }
      return true;
    },
    collect: () => {
      if (files && files.root_file) need(rootTick.get(), 'Download the root key file and tick that you keep a copy outside this computer.');
      if (files && files.recovery_file) need(savedTick.get(), 'Tick that you saved the recovery file somewhere other than this computer.');
      return { recovery_key: { saved: savedTick.get(), skip: recoverySkipped, skip_understood: recoverySkipped } };
    },
  };
}

// Step: publish, write the game's server file, menu items (POST /api/wizard/profile).
export async function gameFilesStep(ctx) {
  const dir = ctx.answers.game_dir || '';
  const sid = ctx.server || ctx.answers.server_id || '';
  const el = h('div');
  const pubStatus = statusArea();
  const profStatus = statusArea();
  const menuStatus = statusArea();
  let written = false;
  const publish = button('Publish my server list again', async () => {
    const r = await api.post('/api/publish', {});
    replace(pubStatus, notice('ok', 'Published.'));
  }, { status: pubStatus });
  const write = button('Write the game\'s server file', async () => {
    const r = await api.post('/api/game/write-profile', { dir, server: sid });
    written = r.ok !== false;
    replace(profStatus, checksList(r.checks || [], { label: 'Server file' }));
  }, { kind: 'primary', status: profStatus });

  const menuBox = h('div');
  const loadMenu = async () => {
    const rep = (await api.post('/api/game/inspect', { dir })).report || {};
    const items = pick(rep, 'menu_items', 'MenuItems') || {};
    const missing = Object.keys(items).filter((k) => !items[k]);
    replace(menuBox,
      para('Screenpack: ', code(pick(rep, 'motif', 'Motif') || '?')),
      checksList(Object.entries(items).map(([k, v]) => ({ label: menuName(k), ok: true, warn: !v, detail: v ? '' : 'missing' })), { label: 'Online menu items' }),
      missing.length ? buttons(button('Add the missing items', async () => {
        const r = await api.post('/api/game/add-menu-items', { dir, items: missing });
        replace(menuStatus, notice('ok', 'Added. A backup of the screenpack file is kept next to it' + (r.backup ? ': ' + String(r.backup).split(/[\\/]/).pop() : '') + '.'));
        await loadMenu();
      }, { status: menuStatus })) : notice('ok', 'All online menu items are there.'));
  };
  if (dir) { try { await loadMenu(); } catch (e) { showError(e, menuBox); } } else menuBox.append(notice('bad', 'Choose the game folder first (step "Your game folder").'));

  append(el, [
    sub('(d) Your server list', para('Your signed list went online when your keys were made, with your own server in it.'), buttons(publish), pubStatus),
    sub('(e) Write the game\'s server file', para('Writes data/online/servers.json in your game folder: your server, your public keys and a copy of the list. The old file is kept as a backup. Next writes it too if you haven\'t.'), buttons(write), profStatus),
    sub('(f) Online menu items', para('Players reach the online modes through these menu items. The app adds missing ones in the right place and keeps a backup.'), menuBox, menuStatus),
  ]);
  return { el, collect: () => ({ write_game_profile: !written, add_menu_items: false, write_local_profile: false }) };
}

// Step: the zip (the last step; Make the zip saves it and shows the files).
export async function zipStep(ctx) {
  let bins = '';
  if (ctx.answers.game_dir) {
    try { bins = (pick((await api.post('/api/game/inspect', { dir: ctx.answers.game_dir })).report || {}, 'engine_binaries', 'EngineBinaries') || []).join(' ').toLowerCase(); } catch (e) { bins = ''; }
  }
  const plats = [['windows', 'Windows', /\.exe/], ['linux', 'Linux', /linux/], ['macos', 'macOS', /mac|\.app|\.command/]].map(([v, l, re]) => [v, checkbox({ label: l, checked: !bins || re.test(bins) })]);
  const apk = textInput({ label: 'Android: the fork\'s APK file (optional)', placeholder: 'full path to Ikemen_GO.apk', help: 'Only if you also want an Android zip.' });
  const out = h('div');
  const el = h('div', null,
    h('fieldset', { class: 'choices-inline' }, h('legend', null, 'Systems'), plats.map(([, c]) => c.el)), apk.el, out);
  return {
    el,
    nextLabel: 'Make the zip',
    collect: () => {
      const platforms = plats.filter(([, c]) => c.get()).map(([v]) => v);
      need(platforms.length || apk.get(), 'Tick at least one system.');
      return { zip: { platforms, android_apk: apk.get() } };
    },
    afterNext: (r) => {
      const files = (r.data || {}).files || [];
      replace(out, notice('ok', 'Made ' + files.length + ' zip file(s):'),
        h('ul', { class: 'plain-list' }, files.map((f) => h('li', null, code(f)))),
        para('Share these with your players. Your saves, logs, keys and passwords are never put in them.'));
      return 'stay';
    },
  };
}

// List-only: the existing server, its settings and where the list files go.
export async function existingStep(ctx) {
  const all = ctx.answers;
  const a = all.existing || {};
  let profs = [];
  let defID = '';
  if (all.game_dir) {
    try {
      const rep = (await api.post('/api/game/inspect', { dir: all.game_dir })).report || {};
      const sj = pick(rep, 'servers_json', 'ServersJSON') || {};
      profs = sj.servers || [];
      defID = sj.default || '';
    } catch (e) { profs = []; }
  }
  const def = profs.find((s) => s.id === (a.server_id || defID)) || profs[0] || {};
  const f = {
    server_id: textInput({ label: 'Server id', value: a.server_id || def.id || all.server_id || '' }),
    public_host: textInput({ label: 'Host', value: a.public_host || def.host || '', placeholder: 'play.example.org' }),
    public_port: numberInput({ label: 'Port', value: a.public_port || def.port || 443, min: 1, max: 65535, whole: true }),
    server_key: textInput({ label: 'Server key', value: a.server_key || def.server_key || '', help: 'Public by design: the game already ships it.' }),
    region: textInput({ label: 'Region id', value: a.region || def.region || all.region || '' }),
    region_label: textInput({ label: 'Region name', value: a.region_label || all.region_label || '' }),
  };
  const pickSel = profs.length > 1 ? selectInput({
    label: 'Which of the game\'s servers is yours?', value: def.id, options: profs.map((p) => [p.id, (p.name || p.id) + ' (' + p.host + ')']),
    onchange: (v) => { const p = profs.find((x) => x.id === v) || {}; f.server_id.set(p.id || ''); f.public_host.set(p.host || ''); f.public_port.set(p.port || 443); f.server_key.set(p.server_key || ''); f.region.set(p.region || ''); },
  }) : null;
  const yml = textInput({ label: 'Its Nakama config file (nakama.yml), optional', value: a.nakama_yaml || '', placeholder: 'full path to nakama.yml', help: 'The app reads only the ranking settings and the modules folder from it; its passwords stay where they are.' });
  const mods = folderField({ label: 'Its modules folder', value: a.modules_dir || '', help: 'Leave empty to use the one named in nakama.yml.' });
  const nver = textInput({ label: 'Nakama version', value: a.nakama_version || '', placeholder: '3.41.0' });
  const nprog = textInput({ label: 'Or: path to its nakama program (to read the version)', value: (all.program_paths || {}).nakama || '' });
  const exp = folderField({ label: 'Export folder', value: a.export_dir || (ctx.state.paths || {}).export_dir || '', help: 'Every publish writes servers.json, info.json and the modules bundle here. Leave empty for a folder inside the app\'s data folder.' });
  const listURL = textInput({ label: 'List address (only if another web host serves the files)', value: a.list_url || '', placeholder: 'https://…/servers.json',
    help: 'Leave empty when your server serves the export folder at /.well-known/ikemen/. If you upload the files somewhere else (GitHub Pages, for example), type the full address of the uploaded servers.json.' });
  const snip = h('div');
  const el = h('div', null,
    pickSel ? pickSel.el : null,
    h('div', { class: 'grid2' }, Object.values(f).map((x) => x.el)),
    sub('Import settings from its Nakama config', small('Regional hosts copy the ranking settings from here. Changing ranking stays your existing server\'s job: change it there, then import again.'), yml.el, mods.el, h('div', { class: 'grid2' }, nver.el, nprog.el)),
    sub('Where the list files go', exp.el, listURL.el), snip);
  return {
    el,
    collect: () => {
      need(RE.server.test(f.server_id.get()), 'Type the server id.');
      need(RE.host.test(f.public_host.get()), 'Type the host name players connect to.');
      need(nver.get() || nprog.get(), 'Type the Nakama version, or the path to its program.');
      const lu = listURL.get().trim();
      need(!lu || /^https:\/\/[^\s/]+\/\S*$/i.test(lu), 'The list address must be a full address starting with https://, ending with the uploaded servers.json.');
      const body = {
        existing: {
          server_id: f.server_id.get(), public_host: f.public_host.get().toLowerCase(), public_port: f.public_port.get(), server_key: f.server_key.get(),
          region: f.region.get(), region_label: f.region_label.get(), nakama_yaml: yml.get(), modules_dir: mods.get(), nakama_version: nver.get(),
          export_dir: exp.get(), list_url: lu,
        },
      };
      if (nprog.get()) body.program_paths = { nakama: nprog.get() };
      return body;
    },
    onResult: (r) => { if (r.data && r.data.caddy_snippet) replace(snip, caddySnippet(r.data.caddy_snippet)); },
  };
}

function caddySnippet(text) {
  const b = h('button', { type: 'button', class: 'btn btn-secondary' }, 'Copy');
  b.addEventListener('click', () => copyText(text, b));
  return h('div', null, para('Add this to your web server\'s Caddyfile, inside your site\'s block, then reload Caddy:'), pre(text), buttons(b));
}

// List-only: where the list is served. Check looks whether the web server serves the latest list.
export function exportStep(ctx) {
  const snip = h('div');
  const urls = h('div');
  const show = (d) => {
    if (!d) return;
    replace(snip, d.caddy_snippet ? caddySnippet(d.caddy_snippet) : null);
    replace(urls, (d.list_urls || []).length ? para('Players\' games download the list from ', code(d.list_urls.join(', ')), '.') : null,
      d.export_dir ? para('The files are in ', code(d.export_dir), '.') : null);
  };
  const el = h('div', null, para('Press Check to see whether your web server serves your latest list.'), urls, snip, joinSnippetBox(ctx.app || { state: ctx.state }),
    h('details', { class: 'inline-details' }, h('summary', null, 'No Caddy? Upload the files instead'),
      para('Run ', code('ikemen-host publish --export-dir <folder>'), ' after each change and upload the folder\'s files to any HTTPS web host (for example GitHub Pages). Then go back to the step "Your existing server" and type the uploaded servers.json\'s address in "List address", so your list, your invites and the game\'s server file point there.')));
  return { el, collect: () => ({}), onResult: (r) => show(r.data) };
}

// Join: the invite (pasted with the fingerprint), or in host code mode the game folder and the
// host code (the game's own keys vouch for the invite).
export function inviteStep(ctx) {
  if (ctx.mode === 'host_code') return hostCodeStep(ctx);
  const a = ctx.answers;
  const codeIn = h('textarea', { class: 'code', rows: 5, spellcheck: 'false', placeholder: 'IKH1-INV-…' });
  codeIn.value = a.invite || '';
  const codeId = 'invite-code';
  codeIn.id = codeId;
  const file = h('input', { type: 'file', accept: '.ikinvite,.txt', id: 'invite-file' });
  file.addEventListener('change', async () => { if (file.files[0]) codeIn.value = (await file.files[0].text()).trim(); });
  const fp = textInput({ label: 'The first 12 characters of the creator\'s fingerprint', value: a.fingerprint || '', placeholder: 'XXXX-XXXX-XXXX', maxlength: 19, help: 'The creator tells you this another way (a call, a different app). It is not in the code on purpose.' });
  const summary = h('div');
  const accept = checkbox({ label: 'I reviewed the custom server code above and accept to run it', strong: true, checked: !!a.accept_custom_modules });
  let sum = null;
  const draw = (s) => { sum = s; inviteSummary(summary, s, accept); };
  const status = statusArea();
  const parse = async () => draw(await api.post('/api/join/parse', { code: codeIn.value.trim(), fingerprint_prefix: fp.get() }));
  const check = button('Check this code', parse, { kind: 'primary', status });
  if (a.invite && a.fingerprint) parse().catch(() => {});
  const el = h('div', null,
    small('Got a host code (HOST-…) instead? ', h('a', { href: '#/host/1' }, 'Host for a game with a host code'), '.'),
    h('div', { class: 'field' }, h('label', { for: codeId }, 'Invite code'), codeIn,
      h('div', { class: 'inline' }, h('label', { for: 'invite-file', class: 'small' }, 'Or load the .ikinvite file: '), file)),
    fp.el, buttons(check), status, summary, phonesNote());
  return {
    el,
    hideCheck: true,
    collect: () => {
      need(codeIn.value.trim().startsWith('IKH1-INV-'), 'Paste the invite code (it starts with IKH1-INV-).');
      need(fp.get().replace(/[^A-Za-z0-9]/g, '').length >= 12, 'Type at least the first 12 characters of the fingerprint.');
      if (sum && sum.review) need(accept.get(), 'Review the custom server code and tick that you accept it.');
      return { join_mode: '', invite: codeIn.value.trim(), fingerprint: fp.get(), accept_custom_modules: accept.get() };
    },
    onResult: (r) => { if (r.data && r.data.invite) draw(r.data); },
  };
}

// hostCodeStep is "Your host code": the game folder (or its servers.json) and the code.
function hostCodeStep(ctx) {
  const a = ctx.answers;
  const folder = folderField({ label: 'Your game folder', value: a.game_folder || '',
    help: 'The folder of the game you want to host for (with its data folder). On a server without the whole game, the game\'s data/online/servers.json file works too.' });
  const codeIn = textInput({ label: 'Host code', value: a.host_code || '', placeholder: 'HOST-XXXX-XXXX-XXXX', maxlength: 64,
    help: 'The game\'s creator gave you this code. Capital letters and dashes don\'t matter.' });
  const summary = h('div');
  const accept = checkbox({ label: 'I reviewed the custom server code above and accept to run it', strong: true, checked: !!a.accept_custom_modules });
  let sum = null;
  const draw = (s) => { sum = s; inviteSummary(summary, s, accept); };
  const status = statusArea();
  const noList = h('div');
  const parse = async () => {
    clear(noList);
    try {
      draw(await api.post('/api/join/parse', { game_folder: folder.get(), host_code: codeIn.get() }));
    } catch (e) {
      draw(null);
      if (e && e.error === 'game_folder') {
        replace(noList, notice('info', 'Without the online list in the game\'s files, use an invite code instead: ', h('a', { href: '#/join/1' }, 'I have an invite code'), '.'));
      }
      throw e;
    }
  };
  const check = button('Check this code', parse, { kind: 'primary', status });
  // Only a code that already passed is checked again by itself (wrong tries are counted).
  if (a.game_folder && a.host_code && ctx.join && ctx.join.host_code) parse().catch(() => {});
  const el = h('div', null, folder.el, codeIn.el, buttons(check), status, noList, summary, phonesNote());
  return {
    el,
    hideCheck: true,
    collect: () => {
      need(folder.get(), 'Choose your game folder (or its servers.json file).');
      need(codeIn.get().replace(/[^A-Za-z0-9]/g, '').length >= 12, 'Type the host code (it looks like HOST-XXXX-XXXX-XXXX).');
      if (sum && sum.review) need(accept.get(), 'Review the custom server code and tick that you accept it.');
      return { join_mode: 'host_code', game_folder: folder.get(), host_code: codeIn.get(), accept_custom_modules: accept.get() };
    },
    onResult: (r) => { if (r.data && r.data.invite) draw(r.data); },
  };
}

// inviteSummary draws "This invite" (the same for a pasted invite and a host code).
function inviteSummary(summary, s, accept) {
  if (!s) { clear(summary); return; }
  const gs = s.settings || {};
  const inv = s.invite || {};
  const hc = s.host_code || null;
  const lockedRegion = inv.region || {};
  const rules = ((gs.ranked_rules || {}).default) || null;
  const regionRow = hc
    ? { k: 'Regions', v: (hc.regions || []).length ? hc.regions.map((r) => r.label + ' (' + r.id + ')').join(', ') : 'Any region' }
    : { k: 'Suggested region', v: (lockedRegion.label || '') + ' (' + (lockedRegion.id || '') + ')' + (lockedRegion.locked ? ', fixed by the creator' : '') };
  replace(summary, section('This invite',
    hc ? notice('ok', 'Your game\'s own keys confirm this invite comes from ', strong(gs.creator_name || 'the game\'s creator'), '.')
      : notice('ok', 'This code was made by the person whose fingerprint you typed: ', strong(s.fingerprint || '')),
    table(null, [['k', 'What'], ['v', 'Value']], [
      { k: 'Game', v: (gs.title || '') + ' (' + (gs.game || '') + ')' }, { k: 'Build', v: gs.build || '' },
      { k: 'Creator', v: gs.creator_name || '' },
      regionRow,
      { k: 'Nakama version', v: gs.nakama_version || '' },
      { k: 'Server code (modules)', v: s.official ? 'Official fork release' + (s.official_tag ? ' ' + s.official_tag : '') : 'Custom (review below)' },
      { k: 'Expires', v: fmtDate(inv.expires_at) },
    ]),
    s.list_warning ? notice('warn', 'The creator\'s server list could not be checked right now: ' + s.list_warning + ' You can continue.') : null,
    (s.ranking_problems || []).length ? notice('warn', 'This app\'s check found problems in the creator\'s ranking settings. Tell the creator before you go on: ', h('ul', null, s.ranking_problems.map((p) => h('li', null, p)))) : null,
    (s.ranking_lines || []).length ? h('details', { class: 'inline-details' }, h('summary', null, 'Ranking settings'), h('ul', { class: 'plain-list' }, s.ranking_lines.map((l) => h('li', null, l)))) : null,
    rules ? h('details', { class: 'inline-details' }, h('summary', null, 'Ranked match rules'), table(null, [['k', 'Rule'], ['v', 'Value']], Object.entries(rules).map(([k, v]) => ({ k, v: String(v) })))) : null,
    s.modules_error ? notice('bad', 'The server code could not be checked: ' + s.modules_error) : null,
    s.review ? modulesReview(s.review, accept) : null));
}

// The custom-modules review: every added file in full and every changed file as a diff from
// this app's own modules, with the lines worth a look listed first. The automatic check is a
// reading aid only; it never says code is safe.
export function modulesReview(rv, accept) {
  const files = (title, l) => (l && l.length ? h('p', null, strong(title + ': '), l.join(', ')) : null);
  const diffView = (text) => h('pre', { class: 'pre code-view' }, String(text || '').split('\n').map((l) => {
    const c = l.startsWith('@@') ? 'diff-hunk' : (l.startsWith('+') && !l.startsWith('+++') ? 'diff-add' : (l.startsWith('-') && !l.startsWith('---') ? 'diff-del' : null));
    return h('span', c ? { class: c } : null, l + '\n');
  }));
  const fileView = (f) => h('details', { class: 'inline-details' },
    h('summary', null, f.name + (f.status === 'added' ? ' (new file, whole code)' : ' (changed: differences from this app\'s own file)')),
    f.status === 'added' ? h('pre', { class: 'pre code-view' }, f.text || '') : diffView(f.diff));
  return sub('Custom server code: please review',
    notice('warn', 'This game uses server code that is not an official fork release. Server code runs on your computer with access to your network and your server\'s whole database (every player\'s data). Only accept it if you trust the creator.'),
    rv.note ? notice('warn', 'Why it is reviewed: ' + rv.note + '.') : null,
    files('New files', rv.added), files('Changed files', rv.changed), files('Removed files', rv.removed),
    (rv.flags || []).length ? table('Lines worth a look', [['file', 'File'], ['line', 'Line'], ['pattern', 'What'], ['text', 'Code']],
      rv.flags.map((f) => ({ file: f.file, line: String(f.line), pattern: f.pattern, text: h('code', null, f.text) }))) : null,
    small('Automatic checks cannot prove this code is safe: they only point at some lines. Read the code below before you accept it.'),
    (rv.files || []).map(fileView),
    accept ? accept.el : null);
}

// Join: your server. The defaults come from the invite (wizard.json "join"). With a host code
// the region is a list: the code's regions when the creator chose some, else the standard
// regions and "Other (type it)".
export function joinServerStep(ctx) {
  const a = ctx.answers;
  const j = ctx.join || {};
  const hc = j.host_code || null;
  const allowed = hc && (hc.regions || []).length ? hc.regions.map((r) => [r.id, r.label]) : null;
  let regionId;
  let regionEls;
  const regionLabel = textInput({ label: 'Region name', value: a.region_label || j.region_label || '', maxlength: 32 });
  if (hc) {
    const opts = allowed || REGIONS;
    const known = opts.some(([id]) => id === a.region);
    const start = a.region ? (known || allowed ? a.region : 'other') : (opts[0] || [''])[0];
    const other = textInput({ label: 'Your region id', value: known ? '' : a.region || '', maxlength: 16, help: 'Lowercase letters, digits and - (for example br-south).' });
    const labelOf = (id) => (opts.find(([x]) => x === id) || [id, ''])[1];
    let prev = start;
    const regionPick = selectInput({
      label: 'Region', value: start, options: allowed ? opts : [...opts, ['other', 'Other (type it)']],
      help: allowed ? 'The creator chose the regions this host code is for.' : 'Where your server is. Players pick servers by region.',
      onchange: (v) => {
        other.el.hidden = v !== 'other';
        // Names that were the defaults for the region before follow the new one.
        if (sid.get() === defaultID(prev)) sid.set('');
        if (name.get() === defaultName(labelOf(prev))) name.set('');
        if (v !== 'other') regionLabel.set(labelOf(v));
        prev = v;
      },
    });
    other.el.hidden = start !== 'other';
    if (!regionLabel.get() && start !== 'other') regionLabel.set(labelOf(start));
    regionId = { get: () => (regionPick.get() === 'other' ? other.get() : regionPick.get()) };
    regionEls = [regionPick.el, other.el];
  } else {
    const t = textInput({ label: 'Region id', value: a.region || j.region || '', readonly: !!j.region_locked, help: j.region_locked ? 'The creator fixed the region for this invite.' : 'Lowercase letters, digits and -.' });
    regionId = t;
    regionEls = [t.el];
  }
  const defaultID = (region) => String(j.game || 'game').replace(/_/g, '-') + '-' + region;
  const defaultName = (label) => (j.title || '') + ' (' + label + ')';
  const sid = textInput({ label: 'Server id', value: a.server_id || defaultID(j.region || regionId.get() || 'region'), maxlength: 32,
    help: hc ? 'Leave it empty to use the game\'s name and your region.' : undefined });
  if (hc && !a.server_id) sid.set('');
  const name = textInput({ label: 'Server name players see', value: a.server_name || (hc ? '' : (j.title || '') + ' (' + (j.region_label || '') + ')'), maxlength: 64,
    help: hc ? 'Leave it empty for "' + (j.title || 'the game') + ' (your region name)".' : undefined });
  const op = textInput({ label: 'Your name (operator)', value: a.operator || '', maxlength: 32, help: 'Shown to players and to the creator, e.g. "Toni". Plain letters, digits and punctuation, 1 to 32 characters.' });
  const el = h('div', { class: 'grid2' }, ...regionEls, regionLabel.el, sid.el, name.el, op.el);
  const plain = (v, n, max) => need(v && v.length <= max && RE.ascii.test(v) && v === v.trim() && !v.includes('  '), n + ': use 1 to ' + max + ' plain characters, no double spaces.');
  return {
    el,
    collect: () => {
      need(RE.region.test(regionId.get()), 'The region id may use only a-z, 0-9 and - (1 to 16).');
      if (!hc || sid.get()) need(RE.server.test(sid.get()), 'The server id starts with a letter or digit and uses only a-z, 0-9 and -.');
      plain(op.get(), 'Your name', 32);
      if (!hc || name.get()) plain(name.get(), 'Server name', 64);
      plain(regionLabel.get(), 'Region name', 32);
      return { region: regionId.get(), region_label: regionLabel.get(), server_id: sid.get(), server_name: name.get(), operator: op.get() };
    },
    onResult: (r) => {
      const d = r.data || {};
      if (hc && d.server_id && !sid.get()) sid.set(d.server_id);
      if (hc && d.server_name && !name.get()) name.set(d.server_name);
    },
  };
}

// Join: consent and the reply code. The consent is saved only by a real post (check: false).
// In host code mode the last step sends the request to the creator's site instead; when that
// fails, the reply code is offered as the other way.
export function replyStep(ctx) {
  const st = ctx.state;
  const sid = ctx.server;
  const sv = (st.servers || []).find((x) => x.id === sid) || {};
  const j = ctx.join || {};
  const hostMode = ctx.mode === 'host_code';
  const host = sv.public_host ? sv.public_host + (sv.public_port && sv.public_port !== 443 ? ':' + sv.public_port : '') : '<your server>';
  const title = j.title || sv.game_title || 'the game';
  const creator = j.creator_name || 'the creator';
  const consent = checkbox({
    strong: true, checked: !!ctx.answers.publish_consent,
    label: 'Your server\'s address ' + host + ' (and so this connection\'s public IP) will be listed for every player of ' + title + '. Players\' games will contact it to measure ping. I agree.',
  });
  const out = h('div');
  const showCode = (c) => {
    if (!c) return;
    replace(out, codeBox('Your reply code', c, sid + '.ikreply'),
      para('Send this code to ' + creator + '. You\'ll see "Approved" on the dashboard when they add you.'));
  };
  if (!hostMode) {
    return {
      el: h('div', null, consent.el, out),
      nextLabel: 'Make my reply code',
      collect: () => { need(consent.get(), 'Tick the box first: the reply code is only made with your agreement.'); return { publish_consent: true }; },
      afterNext: (r) => { showCode((r.data || {}).code || ''); return 'stay'; },
    };
  }
  const fbStatus = statusArea();
  const fallback = () => buttons(button('Make a reply code instead', async () => {
    await api.post('/api/join/consent', { server: sid, consent: true });
    const r = await api.get('/api/join/reply' + q({ server: sid }));
    showCode(r.code || '');
  }, { status: fbStatus }));
  return {
    el: h('div', null, consent.el, out, fbStatus),
    nextLabel: 'Send my request',
    collect: () => { need(consent.get(), 'Tick the box first: your request is only sent with your agreement.'); return { publish_consent: true }; },
    onResult: (r, checkOnly) => {
      if (!checkOnly && (r.data || {}).send_failed) {
        replace(out, notice('warn', 'Your request could not be sent (see the line above). Try again later with Send my request, or make a reply code and send it to ' + creator + ' yourself.'), fallback());
      }
    },
    afterNext: () => {
      replace(out, notice('ok', 'Sent. ' + creator + ' will look at it. The dashboard shows "Waiting for approval" until they decide.'));
      return 'stay';
    },
  };
}

export { wanText };
