// The wizard steps. Each returns {el, collect?, onResult?, canNext?, nextLabel?, hideCheck?}.
// collect() returns the body for POST /api/wizard/<step>; the API saves it and returns checks.
import { h, append, replace, clear, icon, fmtBytes, fmtDate, pick, saveBase64, copyText } from './dom.js';
import { api, q, seg, onEvent } from './api.js';
import {
  notice, section, sub, para, small, code, strong, textInput, numberInput, selectInput, checkbox, choiceCards,
  button, buttons, statusArea, checksList, progressBar, codeBox, copyLine, pre, table, passphrasePair, folderField,
  confirm, phonesNote, badge, showError, dialog, keyChangeAdvice,
} from './ui.js';
import { rankingPanel } from './ranking.js';

export const REGIONS = [
  ['us-west', 'US West'], ['us-east', 'US East'], ['eu', 'Europe'], ['sa', 'South America'], ['asia', 'Asia'], ['oce', 'Oceania'],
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
  return notice('info', 'Your router did not say its internet address (many routers have this turned off). That is fine. If you want, open your router\'s status page, copy its "WAN IP" or "Internet IP" and type it below.', w.detail ? h('span', { class: 'detail' }, ' ' + w.detail) : null);
}

export function vpsHelp() {
  return h('details', { class: 'inline-details' }, h('summary', null, 'Use a rented server (VPS) instead'),
    para('A VPS is a computer in a data centre that you rent by the month (a small Linux one is enough). It has its own public address, so no router setup is needed.'),
    h('ol', null,
      h('li', null, 'Rent a small 64-bit Linux server (1 GB of memory or more).'),
      h('li', null, 'Log in with SSH and create a normal user: ', code('adduser ikemen'), ', then ', code('loginctl enable-linger ikemen'), '.'),
      h('li', null, 'Copy IKEMEN Server Host there and run ', code('ikemen-host run --no-browser'), ' as that user.'),
      h('li', null, 'On your own computer run ', code('ssh -L 7380:127.0.0.1:7380 ikemen@<your server>'), ' and open this page through it, or use the commands in the guide.'),
      h('li', null, 'Choose "A rented server (VPS)" at the public-name step.')));
}

// Step 1: this computer.
export function computerStep(ctx, o) {
  const m = ctx.state.machine || {};
  const a = ctx.answers.computer || {};
  const el = h('div');
  const rows = [
    ['Computer', (m.os || '?') + ' ' + (m.arch || '')],
    ['Free disk space', fmtBytes(m.free_bytes) + (m.free_bytes !== undefined && m.free_bytes < 2e9 ? ' (needs 2 GB or more)' : '')],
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

  const dir = folderField({ label: 'Data folder', value: a.data_dir || m.data_dir || m.default_data_dir || '', help: 'Where the app keeps its programs, databases, keys and logs. Not inside your game folder, and not on a USB stick formatted FAT or exFAT.' });
  el.append(sub('Where to keep the server\'s files', dir.el));
  if (m.non_ascii) {
    const useAlt = h('button', { type: 'button', class: 'btn btn-small btn-secondary' }, 'Use ' + (m.suggest_dir || 'C:\\IkemenHost'));
    useAlt.addEventListener('click', () => dir.set(m.suggest_dir || 'C:\\IkemenHost'));
    el.append(notice('warn', 'The database may fail in a folder whose name has letters outside A-Z (for example a non-English user name). ', useAlt));
  }

  let wanBox = null;
  let routerWAN = null;
  if (o.wan) {
    wanBox = h('div', null, wanText(a.wan));
    routerWAN = textInput({ label: 'Router\'s internet (WAN) address, optional', value: a.router_wan || '', placeholder: 'e.g. 203.0.113.7', inputmode: 'decimal', help: 'Only needed when the router did not answer. It stays on this computer.' });
    el.append(sub('Can people reach this computer?',
      small('The app asks your router for its internet address. It only reads; it changes nothing on the router, and nothing is sent to any website.'),
      wanBox, routerWAN.el));
  }
  return {
    el,
    canNext: () => !blocked,
    blockedText: 'Start IKEMEN Server Host as a normal user (see the commands above), then open this page again.',
    collect: () => ({ data_dir: dir.get(), router_wan: routerWAN ? routerWAN.get() : undefined }),
    onResult: (r) => { if (wanBox && r.data && r.data.wan) replace(wanBox, wanText(r.data.wan)); },
  };
}

// Step 2: programs.
export async function programsStep(ctx) {
  const el = h('div');
  const list = h('div', { class: 'program-list' });
  const status = statusArea();
  const bars = {};
  let progs = [];
  const load = async () => {
    const r = await api.get('/api/programs' + q({ flow: ctx.flow }));
    progs = r.programs || [];
    replace(list, progs.map(programRow));
    if (r.note) list.append(notice('info', r.note));
  };
  const programRow = (p) => {
    p.label = p.label || p.name;
    const bar = progressBar('Download of ' + p.name);
    bar.el.hidden = true;
    bars[p.name] = bar;
    const st = p.installed ? badge('Installed ' + (p.installed_version || ''), 'ok') : badge('Not installed', 'plain');
    const useBox = h('div', { class: 'use-existing', hidden: true });
    const pathF = folderField({ label: 'Folder that holds your copy of ' + p.label, help: p.name === 'postgresql' ? 'The PostgreSQL folder that contains bin/.' : 'The folder with the ' + p.name + ' program in it.' });
    const useStatus = statusArea();
    append(useBox, [pathF.el, buttons(button('Use this copy', async () => {
      const r = await api.post('/api/programs/use', { program: p.name, path: pathF.get() });
      replace(useStatus, r.warning ? notice('warn', r.warning) : notice('ok', 'Using version ' + (r.version || '?') + '.'));
      await load();
    }, { status: useStatus })), useStatus]);
    const useB = h('button', { type: 'button', class: 'btn btn-small btn-secondary' }, 'Use a copy I already have…');
    useB.addEventListener('click', () => { useBox.hidden = !useBox.hidden; });
    return h('div', { class: 'program card-inner' },
      h('div', { class: 'program-head' }, h('strong', null, p.label + ' ' + (p.version || '')), st),
      h('dl', { class: 'facts' },
        h('dt', null, 'Size'), h('dd', null, fmtBytes(p.size)),
        h('dt', null, 'From'), h('dd', null, h('code', { class: 'wrap' }, p.url || '')),
        h('dt', null, 'License'), h('dd', null, p.license || '')),
      p.fixed_version ? small('The game\'s creator chose this version; all servers of the game use it.') : null,
      p.problem ? notice('warn', p.problem) : null,
      bar.el, buttons(useB), useBox);
  };
  const off = onEvent((ev) => {
    if (ev.type !== 'progress' || !bars[ev.program]) return;
    bars[ev.program].el.hidden = false;
    bars[ev.program].set(ev.done, ev.total);
  });
  ctx.app.onLeave(off);
  await load();
  const dlAll = button('Download all', async () => {
    for (const p of progs.filter((x) => !x.installed)) {
      bars[p.name].el.hidden = false;
      bars[p.name].set(0, p.size || 0);
      await api.post('/api/programs/install', { program: p.name, version: p.version });
      bars[p.name].done();
    }
    await load();
  }, { kind: 'primary', status, icon: 'save' });
  append(el, [para('Each download is checked against a fingerprint built into this app before it is used.'), buttons(dlAll), status, list]);
  return { el };
}

// Step 3: the game folder.
export function gameStep(ctx) {
  const a = ctx.answers.game || {};
  const el = h('div');
  const report = h('div');
  const status = statusArea();
  const existing = folderField({ label: 'Game folder', value: a.dir || '', help: 'The folder with the game\'s program (Ikemen_GO.exe or similar), data/ and external/.' });
  const showReport = (r) => { replace(report, r ? reportView(r) : null); };
  const inspect = button('Look at this folder', async () => {
    const r = await api.post('/api/game/inspect', { dir: existing.get() });
    a.report = r; a.dir = existing.get();
    showReport(r);
  }, { status, icon: 'folder' });

  // Option C: update the engine files.
  const updStatus = statusArea();
  const tagU = releaseChoice('upd');
  const update = button('Update the engine files from the fork…', async () => {
    const plan = await api.post('/api/game/install-engine', { dir: existing.get(), mode: 'plan-update', tag: tagU.get() });
    const files = plan.files || [];
    const ok = await confirm('Replace these files?', [para('A backup zip of the current files is made first.'), pre(files.join('\n') || '(nothing to replace)')], 'Back up and replace', 'danger');
    if (!ok) return;
    const r = await api.post('/api/game/install-engine', { dir: existing.get(), mode: 'update', tag: tagU.get() });
    replace(updStatus, notice('ok', 'Updated ' + (r.files || []).length + ' files. Backup: ', code(r.backup || '')));
  }, { status: updStatus });

  // Option B: a new folder from the fork.
  const newDir = folderField({ label: 'Make the game folder here', value: a.new_dir || '', help: 'A new, empty folder.' });
  const tagN = releaseChoice('new');
  const plats = ['windows', 'linux', 'macos', 'android', 'ios'].map((p) => checkbox({ label: { windows: 'Windows', linux: 'Linux', macos: 'macOS', android: 'Android', ios: 'iOS' }[p], checked: ['windows', 'linux', 'macos'].includes(p) }));
  const newStatus = statusArea();
  const install = button('Download and unpack', async () => {
    const platforms = ['windows', 'linux', 'macos', 'android', 'ios'].filter((_, i) => plats[i].get());
    need(platforms.length, 'Tick at least one system.');
    const r = await api.post('/api/game/install-engine', { dir: newDir.get(), mode: 'new', tag: tagN.get(), platforms });
    replace(newStatus, notice('ok', 'Unpacked ' + (r.files || []).length + ' files.' + (r.mobile_dir ? ' Phone files are in ' + r.mobile_dir + '.' : '')));
    existing.set(newDir.get());
    const rep = await api.post('/api/game/inspect', { dir: newDir.get() });
    a.report = rep; a.dir = newDir.get();
    showReport(rep);
  }, { kind: 'primary', status: newStatus });

  const optA = h('div', null, existing.el, buttons(inspect), status, report,
    h('details', { class: 'inline-details' }, h('summary', null, 'Update the engine files from the fork'), small('Replaces the engine programs and scripts with the fork\'s release. Your characters, stages and settings stay.'), tagU.el, buttons(update), updStatus));
  const optB = h('div', { hidden: true }, newDir.el, tagN.el,
    h('fieldset', { class: 'choices-inline' }, h('legend', null, 'Systems to include'), plats.map((p) => p.el)),
    small('Each download is checked against the fork\'s signed checksums before it is unpacked.'), buttons(install), newStatus);
  const choice = choiceCards({
    legend: 'Your game folder', value: a.option || 'existing', compact: true,
    options: [
      { value: 'existing', label: 'I already have a game folder' },
      { value: 'new', label: 'Start a new game folder from the IKEMEN GO fork' },
    ],
    onchange: (v) => { optA.hidden = v !== 'existing'; optB.hidden = v !== 'new'; },
  });
  optA.hidden = choice.get() !== 'existing'; optB.hidden = choice.get() !== 'existing' ? false : true;
  if (a.report) showReport(a.report);
  append(el, [choice.el, optA, optB]);
  return { el, collect: () => ({ option: choice.get(), dir: existing.get() }) };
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
    get() {
      const v = c.get();
      if (v === 'nightly') { need(nightlyOK.get(), 'Tick the nightly warning first.'); return 'nightly'; }
      if (v === 'tag') { need(tag.get(), 'Type the release tag.'); return tag.get(); }
      return '';
    },
  };
}

export function reportView(r) {
  const bins = pick(r, 'engine_binaries', 'EngineBinaries') || [];
  const items = pick(r, 'menu_items', 'MenuItems') || {};
  const probs = pick(r, 'problems', 'Problems') || [];
  const sj = pick(r, 'servers_json', 'ServersJSON');
  const fork = pick(r, 'fork_engine', 'ForkEngine');
  return h('div', { class: 'report' },
    checksList([
      { label: 'Engine programs: ' + (bins.length ? bins.join(', ') : 'none found'), ok: bins.length > 0 },
      { label: fork ? 'The engine is an IKEMEN GO fork build with online play' : 'The engine is not a fork build with online play', ok: !!fork, detail: fork ? '' : 'Use "Update the engine files from the fork".' },
      { label: 'Screenpack: ' + (pick(r, 'motif', 'Motif') || 'not found'), ok: !!pick(r, 'motif', 'Motif') },
      { label: 'Online menu items: ' + Object.entries(items).map(([k, v]) => k + (v ? '' : ' (missing)')).join(', '), ok: Object.values(items).every(Boolean), warn: true },
      { label: sj ? 'Has a server file (data/online/servers.json) with ' + ((sj.servers || []).length) + ' server(s)' : 'No server file yet (it is written later)', ok: true },
    ], { label: 'What is in the folder' }),
    probs.length ? notice('warn', h('ul', null, probs.map((p) => h('li', null, p)))) : null);
}

// Step 4: game identity.
export function identityStep(ctx) {
  const a = ctx.answers.identity || {};
  const rep = (ctx.answers.game || {}).report || {};
  const sj = pick(rep, 'servers_json', 'ServersJSON') || {};
  const def = (sj.servers || []).find((s) => s.id === sj.default) || (sj.servers || [])[0] || {};
  const dirName = String((ctx.answers.game || {}).dir || '').split(/[\\/]/).filter(Boolean).pop() || '';
  const gameSug = a.game || def.game || dirName.toLowerCase().replace(/[^a-z0-9_]+/g, '_').replace(/^_+|_+$/g, '').slice(0, 32);
  const titleSug = a.title || def.name || dirName;
  const game = textInput({ label: 'Game id', value: gameSug, maxlength: 32, help: 'Lowercase letters, digits and _. Changing it later starts every rating over.' });
  const build = textInput({ label: 'Build', value: a.build || def.build || (titleSug.replace(/[^A-Za-z0-9]/g, '') + 'Online1'), maxlength: 64, help: 'Change it whenever content, [Common] config, scripts or the engine change: players on different builds never match.' });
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
  const suggest = () => { if (!touched) serverID.set((game.get() || 'game') + '-' + (region() || 'region')); };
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
      need(!creatorName.get() || RE.ascii.test(creatorName.get()), 'Use plain letters, digits and punctuation in your name.');
      const label = regionSel.get() === 'custom' ? regionLabel.get() : (REGIONS.find(([v]) => v === region()) || [])[1];
      return { game: game.get(), build: build.get(), title: title.get(), creator_name: creatorName.get(), region: region(), region_label: label, server_id: serverID.get() };
    },
  };
}

// Step 5: ranking (read-only in list-only mode).
export async function rankingStep(ctx, readonly) {
  const a = ctx.answers.ranking || {};
  const imp = (ctx.answers.existing || {}).imported || {};
  const panel = await rankingPanel(ctx.server, readonly ? imp.ranking : a.ranking, readonly ? imp.ranked_rules : a.ranked_rules, { readonly });
  return { el: panel.el, collect: () => (readonly ? {} : panel.get()) };
}

// Step 6: public name.
export function publicStep(ctx) {
  const a = ctx.answers.public || {};
  const wan = (ctx.answers.computer || ctx.answers.invite || {}).wan || {};
  const sid = ctx.server || 'server';
  const el = h('div');

  const token = textInput({ label: 'DuckDNS token', type: 'password', autocomplete: 'off', placeholder: a.token_saved ? 'Saved. Type a new one to replace it.' : '', help: 'It is kept in a protected file on this computer and only sent to DuckDNS.' });
  const name = textInput({ label: 'Your DuckDNS name', value: a.name || '', placeholder: 'mygame', help: 'Only the name part, without .duckdns.org.' });
  const useSub = checkbox({ label: 'Put this server under a sub-name', checked: a.use_sub !== false, help: 'Lets one DuckDNS name serve several servers.' });
  const preview = h('p', { class: 'preview' });
  const upd = () => { preview.textContent = 'Players will connect to: ' + (useSub.get() ? sid + '.' : '') + (name.get() || 'name') + '.duckdns.org' + (alt.get() ? ':' + (ext.get() || 8443) : ''); };
  const alt = checkbox({ label: 'My internet provider blocks incoming port 443', checked: !!a.alt_port, onchange: (v) => { altBox.hidden = !v; upd(); } });
  const ext = numberInput({ label: 'Outside port', value: a.external_port || 8443, min: 1024, max: 65535, whole: true, onchange: upd });
  const altBox = h('div', { hidden: !a.alt_port }, ext.el, small('The certificate then comes through DuckDNS instead of port 443, using a Caddy build with the DuckDNS add-on (downloaded at the Programs step). Players\' games get the port from your server list, so they need nothing extra.'));
  name.input.addEventListener('input', upd);
  useSub.input.addEventListener('change', upd);
  upd();
  const duck = h('div', null,
    h('ol', { class: 'howto' },
      h('li', null, 'Go to www.duckdns.org in your browser and sign in (with a Google, GitHub or other account).'),
      h('li', null, 'Type a name in "sub domain" and press "add domain".'),
      h('li', null, 'Copy the "token" shown at the top of the page and paste it here.')),
    token.el, name.el, useSub.el, preview, alt.el, altBox);

  const host = textInput({ label: 'Server name (host)', value: a.host || '', placeholder: 'play.example.org', help: 'The full name players connect to.' });
  const ipNote = wan.router_wan ? notice('info', 'Point an A record for this name to your public address: ', strong(wan.router_wan), ' (from your router).') : notice('info', 'Point an A record for this name to your public internet address. Your router\'s status page shows it as "WAN IP" or "Internet IP".');
  const domain = h('div', null, para('In your domain\'s DNS settings, make an A record for the name below.'), ipNote, host.el);
  const vpsHost = textInput({ label: 'Server name (host)', value: a.host || '', placeholder: 'play.example.org', help: 'A name with an A record pointing to the VPS\'s address.' });
  const vps = h('div', null, para('On a VPS, players reach the server directly on port 443; the Ports step shows the one-time command that allows it.'), vpsHost.el);

  const kind = choiceCards({
    legend: 'How players find your server', value: a.kind || 'duckdns',
    options: [
      { value: 'duckdns', label: 'Free DuckDNS name', help: 'Recommended. Free, and it follows your home address when it changes.' },
      { value: 'domain', label: 'My own domain', help: 'A name you already own.' },
      { value: 'vps', label: 'A rented server (VPS)', help: 'This app runs on a server in a data centre.' },
    ],
    onchange: (v) => { duck.hidden = v !== 'duckdns'; domain.hidden = v !== 'domain'; vps.hidden = v !== 'vps'; },
  });
  duck.hidden = kind.get() !== 'duckdns'; domain.hidden = kind.get() !== 'domain'; vps.hidden = kind.get() !== 'vps';
  append(el, [kind.el, duck, domain, vps]);
  return {
    el,
    collect: () => {
      const k = kind.get();
      if (k === 'duckdns') {
        need(token.get() || a.token_saved, 'Paste your DuckDNS token.');
        need(/^[a-z0-9-]{1,63}$/i.test(name.get()), 'Type your DuckDNS name (letters, digits and -).');
        const b = { kind: k, name: name.get(), use_sub: useSub.get(), alt_port: alt.get(), external_port: alt.get() ? ext.get() : 443 };
        if (token.get()) b.duckdns_token = token.get();
        return b;
      }
      const hv = (k === 'vps' ? vpsHost : host).get().toLowerCase();
      need(RE.host.test(hv), 'Type a full name such as play.example.org.');
      return { kind: k, host: hv, external_port: 443 };
    },
    onResult: () => { token.set(''); },
    // A volunteer's server is created once its public name is known (regional.SetupFromInvite).
    afterNext: ctx.flow !== 'join' ? null : async (r, body) => {
      const inv = ctx.answers.invite || {};
      const sv = ctx.answers.server || {};
      const host = body.kind === 'duckdns' ? (body.use_sub ? sv.server_id + '.' : '') + body.name + '.duckdns.org' : body.host;
      await api.post('/api/join/setup', {
        code: inv.code, fingerprint_prefix: inv.fingerprint_prefix,
        answers: {
          server_id: sv.server_id, region: sv.region, region_label: sv.region_label, server_name: sv.server_name, operator: sv.operator,
          public_host: host, public_port: body.external_port || 443, accept_custom_modules: !!inv.accept_custom_modules, publish_consent: false,
        },
      });
    },
  };
}

// Step 7: ports and router.
export async function portsStep(ctx) {
  const a = ctx.answers.ports || {};
  const el = h('div');
  const panel = await portsPanel(ctx.server, ctx.answers.public || {}, a);
  el.append(panel.el);
  return { el, collect: () => panel.get() };
}

// o.dashboard: shown on a server's page, where the relay choice is not saved (it is a setup
// answer), so the toggle is left out.
export async function portsPanel(serverID, pub, a, o = {}) {
  const r = await api.get('/api/ports' + q({ server: serverID }));
  const el = h('div');
  const isVPS = pub.kind === 'vps' || r.vps;
  const lan = (r.lan || [])[0] || {};
  const forwards = r.forwards || [];
  if (!isVPS) {
    el.append(sub('This computer on your network',
      table(null, [['k', 'What'], ['v', 'Value']], [
        { k: 'Address', v: String(lan.ip || '?') + (lan.interface ? ' (' + lan.interface + ')' : '') },
        { k: 'Hardware address (MAC)', v: lan.mac || '?' },
        { k: 'Router', v: r.gateway ? routerLink(r.router_url, r.gateway) : 'not found' },
      ]),
      small('These stay on this computer; they are never sent anywhere.')));
    el.append(sub('Forward this port on your router',
      table('Port forwarding', [['proto', 'Type'], ['ext', 'Outside port'], ['to', 'Send to'], ['need', 'Needed?'], ['what', 'What for']],
        forwards.map((f) => ({ proto: String(f.protocol || '').toUpperCase(), ext: String(f.external_port), to: String(f.internal_ip) + ':' + f.internal_port, need: f.required ? 'Yes' : 'Optional', what: f.purpose || '' }))),
      notice('warn', strong('Never forward 7350, 7351 or the database port.'), ' Only the ports above.'),
      r.caddy_port && r.caddy_port !== 8443 ? small('Port 8443 is already used by another program on this computer, so the server uses ' + r.caddy_port + ' instead. The table above already shows it.') : null,
      r.dhcp_text ? para(r.dhcp_text) : null,
      small('Why reserve the address: otherwise the forward breaks when the computer gets a new address from the router.'),
      (r.brand_hints || []).length ? h('details', { class: 'inline-details' }, h('summary', null, 'Where to find it on common routers'),
        table(null, [['brand', 'Router'], ['forwarding', 'Port forwarding'], ['reservation', 'Address reservation']], r.brand_hints)) : null));
  } else {
    el.append(sub('Open the port on your VPS',
      para('A VPS has no router. Open TCP 443 (and UDP ' + ((r.relay || {}).port || 17360) + ' for the relay) in your provider\'s firewall.'),
      para('The server must listen on port 443 directly. Linux allows that only after one admin command. Run one of these once (this app never runs them):'),
      pre((r.vps_commands || ['echo \'net.ipv4.ip_unprivileged_port_start=443\' | sudo tee /etc/sysctl.d/50-ikemen-host.conf && sudo sysctl --system']).join('\n')),
      small('The first lets any program of any user use port 443 and up. The second (setcap) must be run again after each Caddy update. If you prefer neither, redirect port 443 to 8443 in your provider\'s firewall.')));
  }
  if (r.firewall) el.append(firewallView(r.firewall));
  if (r.wan) el.append(sub('Your connection', wanText(r.wan)));

  const relay = checkbox({ label: 'UDP relay', checked: a.relay !== undefined ? a.relay : (r.relay || {}).enabled !== false, help: 'Helps players whose connection can\'t reach each other directly; needs the UDP forward.' });
  const upStatus = statusArea();
  const upnp = button('Try automatic (UPnP/NAT-PMP)', async () => {
    const res = await api.post('/api/ports/upnp', { enable: true, server: serverID });
    replace(upStatus, (res.status || []).map((m) => notice(m.mapped ? 'ok' : 'warn', (m.mapped ? 'Forwarded ' : 'Not forwarded ') + String(m.protocol || '').toUpperCase() + ' ' + (m.external_port || '') + '. ', m.message || '')));
  }, { status: upStatus });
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
    finds.length ? h('ul', { class: 'bare' }, finds.map((x) => h('li', null, notice(x.severity === 'error' || x.level === 'error' ? 'bad' : x.severity === 'warn' || x.level === 'warning' ? 'warn' : 'info', x.text || x.message || x.title || '')))) : small('Nothing to change.'),
    (f.commands || []).length ? h('div', null, small('To fix it, run these in an administrator terminal (this app never runs them):'), pre(f.commands.join('\n'))) : null);
}

// Step 8: start, with the live checklist.
const CHECK_ORDER = ['pg_init', 'db', 'migrate', 'nakama', 'caddy', 'internet', 'relay', 'hairpin'];
const CHECK_LABELS = {
  pg_init: 'Database folder created and started', db: 'Database "nakama" created', migrate: 'Database prepared for Nakama',
  nakama: 'Nakama running and healthy', caddy: 'Caddy running; a local secure request works',
  internet: 'The internet reached this computer (certificate obtained)', relay: 'UDP relay listening',
  hairpin: 'Players on your own network can reach it',
};

export function startStep(ctx) {
  const el = h('div');
  const listBox = h('div');
  const extra = h('div');
  const status = statusArea();
  const checks = {};
  const draw = () => {
    const list = CHECK_ORDER.filter((id) => checks[id] || id !== 'relay').map((id) => checks[id] || { id, label: CHECK_LABELS[id], state: 'wait' });
    replace(listBox, checksList(list, { label: 'Start checklist' }));
    clear(extra);
    const inet = checks.internet;
    if (inet && inet.state !== 'ok') extra.append(troubleshooting());
    const hp = checks.hairpin;
    if (hp && hp.state !== 'ok' && hp.state !== 'wait') {
      const lpStatus = statusArea();
      extra.append(notice('warn', 'Your router doesn\'t let this network reach your public address. Players outside are fine; for your own copy of the game use the local profile.'),
        buttons(button('Write a local profile for my copy', async () => {
          const r = await api.post('/api/game/write-local-profile', { server: ctx.server });
          replace(lpStatus, notice('ok', 'Written to ', code(r.path || ''), '. Start your own copy of the game with ', code('-nakama-config ' + (r.path || 'data/online/servers-local.json')), '.'));
        }, { status: lpStatus })), lpStatus);
    }
  };
  const take = (list) => { for (const c of list || []) checks[c.id] = { ...c, label: c.label || CHECK_LABELS[c.id] }; draw(); };
  const off = onEvent((ev) => {
    if (ev.type === 'check' && (!ev.server || ev.server === ctx.server) && ev.check) take([ev.check]);
  });
  ctx.app.onLeave(off);
  const start = button('Start the server', async () => {
    const r = await api.post('/api/wizard/start', { flow: ctx.flow, start: true });
    take(r.checks);
  }, { kind: 'primary', status });
  draw();
  append(el, [para('Each line turns green when that part works. The certificate line can take a few minutes.'), buttons(start), status, listBox, extra]);
  return {
    el, nextLabel: 'Next',
    onResult: (r) => take(r.checks),
    canNext: () => true,
  };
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

// Step 9: autostart.
export function autostartStep(ctx) {
  const a = ctx.answers.autostart || {};
  const os = (ctx.state.machine || {}).os;
  const status = statusArea();
  const t = checkbox({
    label: 'Start the server when I log in to this computer', checked: a.autostart !== undefined ? a.autostart : !!(ctx.state.host || {}).autostart, strong: true,
    onchange: async (v) => {
      clear(status);
      try {
        const r = await api.post('/api/autostart', { enable: v });
        replace(status, notice(r.enabled === v ? 'ok' : 'warn', r.message || (v ? 'Turned on' : 'Turned off') + (r.mechanism ? ' (' + r.mechanism + ').' : '.')),
          r.linger ? notice(r.linger.ok ? 'ok' : 'info', r.linger.message || '') : null);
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

// Step 10: keys (root, recovery, publishing key + delegation in one go).
export function keysStep(ctx) {
  const keys = ctx.state.keys || {};
  const a = ctx.answers.keys || {};
  const el = h('div');
  const status = statusArea();
  const done = h('div');
  let files = null;
  let recoverySkipped = false;

  const showDone = (r) => {
    files = r;
    const fp = r.fingerprint || keys.fingerprint;
    replace(done,
      section('Your key fingerprint',
        h('p', { class: 'fingerprint', 'aria-label': 'Fingerprint' }, fp || ''),
        para('Regional hosts type the first 12 characters of this to make sure an invite really comes from you. You can always see it on the Keys page.')),
      r.root_file || r.recovery_file ? notice('warn', strong('Download your files now. '), 'They are offered only on this page: leaving or reloading it before you saved them loses them.') : null,
      r.root_file ? sub('Root key backup',
        para('This file is your root key, locked with your passphrase. Keep it somewhere safe outside this computer, such as a USB stick or a password manager.'),
        r.root_kept === false ? notice('bad', 'You chose not to keep the root key on this computer, so this file is its only copy.') : null,
        buttons(button('Download the root key', async () => saveBase64(r.root_file.name, r.root_file.content_b64), { icon: 'save', kind: 'primary' })),
        rootTick.el) : null,
      r.recovery_file ? sub('Recovery key',
        para('Use it only if your root key is lost or stolen. Keep it away from this computer: if this computer is broken into, the recovery file must not be here.'),
        buttons(button('Download the recovery file', async () => saveBase64(r.recovery_file.name, r.recovery_file.content_b64), { icon: 'save', kind: 'primary' })),
        savedTick.el) : null,
      r.delegation || keys.delegation ? notice('ok', 'Your publishing key is ready. It signs your server list automatically until ' + fmtDate((r.delegation || keys.delegation).expires_at) + '; the dashboard reminds you to renew it 30 days before.') : null);
    if (r.root_file) saveBase64(r.root_file.name, r.root_file.content_b64);
    if (r.root_file || r.recovery_file) {
      // Closing or reloading the tab before both files are saved would lose them for good.
      const guard = (e) => {
        if (rootTick.get() && (!r.recovery_file || savedTick.get())) return;
        e.preventDefault();
        e.returnValue = '';
      };
      window.addEventListener('beforeunload', guard);
      ctx.app.onLeave(() => window.removeEventListener('beforeunload', guard));
    }
  };
  const savedTick = checkbox({ label: 'I saved the recovery file somewhere other than this computer', checked: !!a.recovery_saved, strong: true });
  const rootTick = checkbox({ label: 'I downloaded the root key file and keep a copy outside this computer', strong: true });

  if (keys.has_root || keys.fingerprint) {
    showDone({ fingerprint: keys.fingerprint, delegation: keys.delegation });
    if (keys.recovery && !keys.recovery_saved) done.append(savedTick.el);
    el.append(notice('ok', 'Your keys already exist.'), done);
    return { el, collect: () => ({ recovery_saved: savedTick.get() || !!keys.recovery_saved }) };
  }

  const root = passphrasePair('Root key passphrase');
  const keep = checkbox({ label: 'Don\'t keep the root key on this computer', help: 'Then root operations (such as renewing the publishing key every few months) ask for the backup file.' });
  const rec = passphrasePair('Recovery key passphrase', 'At least 12 characters. It may be the same as the root passphrase, but a different one is safer.');
  const skip = checkbox({ label: 'Skip the recovery key', onchange: (v) => { recBox.hidden = v; skipWarn.hidden = !v; } });
  const understand = checkbox({ label: 'I understand that without it, a stolen or lost root key means shipping a new game zip', strong: true });
  const skipWarn = h('div', { hidden: true }, understand.el);
  const recBox = h('div', null, rec.el);
  const make = button('Make my keys', async () => {
    const rp = root.get();
    let recp = '';
    if (skip.get()) {
      need(understand.get(), 'Tick that you understand what skipping the recovery key means.');
      recoverySkipped = true;
    } else {
      recp = rec.get();
      if (recp === rp) {
        const ok = await confirm('Same passphrase?', 'Your recovery passphrase is the same as your root passphrase. Anyone who learns one can open both files. Continue anyway?', 'Use the same one', 'danger');
        if (!ok) return;
      }
    }
    const r = await api.post('/api/key/root', { passphrase: rp, recovery_passphrase: recp, keep_on_disk: !keep.get() });
    root.clear(); rec.clear();
    form.hidden = true;
    showDone({ ...r, root_kept: !keep.get() });
  }, { kind: 'primary', status, icon: 'key' });
  const form = h('div', null,
    sub('(a) Root key', para('Your root key is your game\'s identity. Its public part goes into your game; the private part is locked with a passphrase you choose.'), root.el, keep.el),
    sub('(b) Recovery key', para('A second key, used only if the root key is lost or stolen. You download it once and keep it off this computer.'), recBox, skip.el, skipWarn),
    sub('(c) Publishing key', para('Made automatically. It signs your server list every day without asking for your passphrase, and your root key vouches for it for 120 days at a time.')),
    notice('warn', 'Write your passphrases down somewhere safe. Nobody can recover them, not even this app.'),
    buttons(make), status);
  el.append(form, done);
  return {
    el,
    canNext: () => {
      if (!files && !keys.fingerprint) { replace(status, notice('bad', 'Make your keys first.')); return false; }
      return true;
    },
    collect: () => {
      if (files && files.root_file) need(rootTick.get(), 'Download the root key file and tick that you keep a copy outside this computer.');
      if (files && files.recovery_file) need(savedTick.get(), 'Tick that you saved the recovery file somewhere other than this computer.');
      return { recovery_saved: savedTick.get(), skip_recovery: recoverySkipped };
    },
  };
}

// Step 10 (d)-(f): publish, write the game's server file, menu items.
export async function gameFilesStep(ctx) {
  const dir = (ctx.answers.game || {}).dir || '';
  const el = h('div');
  const pubStatus = statusArea();
  const profStatus = statusArea();
  const menuStatus = statusArea();
  let published = false;
  let written = false;
  const publish = button('Publish my server list', async () => {
    const r = await api.post('/api/publish', {});
    published = true;
    replace(pubStatus, notice('ok', 'Published (list number ' + (r.seq || '?') + ').'));
  }, { kind: 'primary', status: pubStatus });
  const write = button('Write the game\'s server file', async () => {
    const r = await api.post('/api/game/write-profile', { server: ctx.server, dir });
    written = true;
    replace(profStatus, notice('ok', 'Written: ', code(r.path || 'data/online/servers.json'), r.backup ? '. The old file is kept as ' + r.backup + '.' : '.'));
  }, { kind: 'primary', status: profStatus });

  const menuBox = h('div');
  const loadMenu = async () => {
    const rep = await api.post('/api/game/inspect', { dir });
    const items = pick(rep, 'menu_items', 'MenuItems') || {};
    const missing = Object.keys(items).filter((k) => !items[k]);
    replace(menuBox,
      para('Screenpack: ', code(pick(rep, 'motif', 'Motif') || '?')),
      checksList(Object.entries(items).map(([k, v]) => ({ label: k, ok: v, warn: !v, detail: v ? '' : 'missing' })), { label: 'Online menu items' }),
      missing.length ? buttons(button('Add the missing items', async () => {
        const r = await api.post('/api/game/add-menu-items', { dir, items: missing });
        replace(menuStatus, notice('ok', 'Added. A backup of the screenpack file is at ', code(r.backup || ''), '.'));
        await loadMenu();
      }, { status: menuStatus })) : notice('ok', 'All online menu items are there.'));
  };
  try { await loadMenu(); } catch (e) { showError(e, menuBox); }

  append(el, [
    sub('(d) Publish your server list', para('Your signed list goes online now, with your own server in it.'), buttons(publish), pubStatus),
    sub('(e) Write the game\'s server file', para('Writes data/online/servers.json in your game folder: your server, your public keys and a copy of the list. The old file is kept as a backup.'), buttons(write), profStatus),
    sub('(f) Online menu items', para('Players reach the online modes through these menu items. The app adds missing ones in the right place and keeps a backup.'), menuBox, menuStatus),
  ]);
  return {
    el,
    canNext: () => {
      if (!published && !ctx.answers.gamefiles) { replace(pubStatus, notice('bad', 'Publish your list first.')); return false; }
      if (!written && !ctx.answers.gamefiles) { replace(profStatus, notice('bad', 'Write the server file first.')); return false; }
      return true;
    },
  };
}

// Step 11: the zip.
export function zipStep(ctx) {
  const dir = (ctx.answers.game || {}).dir || '';
  const rep = (ctx.answers.game || {}).report || {};
  const bins = (pick(rep, 'engine_binaries', 'EngineBinaries') || []).join(' ').toLowerCase();
  const plats = [['windows', 'Windows', /\.exe/], ['linux', 'Linux', /linux/], ['macos', 'macOS', /mac|\.app/]].map(([v, l, re]) => [v, checkbox({ label: l, checked: !bins || re.test(bins) })]);
  const apk = textInput({ label: 'Android: the fork\'s APK file (optional)', placeholder: 'path to Ikemen_GO.apk', help: 'Only if you also want an Android zip.' });
  const status = statusArea();
  const out = h('div');
  const make = button('Make the zip', async () => {
    const r = await api.post('/api/game/zip', { server: ctx.server, dir, platforms: plats.filter(([, c]) => c.get()).map(([v]) => v), android_apk: apk.get() });
    const files = r.files || [];
    replace(out, notice('ok', 'Made ' + files.length + ' zip file(s) in ', code(r.out_dir || ''), ':'),
      h('ul', { class: 'plain-list' }, files.map((f) => h('li', null, code(typeof f === 'string' ? f : f.name || f.path), typeof f === 'object' && f.size ? ' (' + fmtBytes(f.size) + ')' : ''))),
      para('Share these with your players. Your saves, logs, keys and passwords are never put in them.'));
  }, { kind: 'primary', status, icon: 'save' });
  const el = h('div', null,
    h('fieldset', { class: 'choices-inline' }, h('legend', null, 'Systems'), plats.map(([, c]) => c.el)), apk.el,
    buttons(make), status, out);
  return { el, nextLabel: 'Finish' };
}

// List-only: the existing server.
export function existingStep(ctx) {
  const a = ctx.answers.existing || {};
  const id = ctx.answers.identity || {};
  const rep = (ctx.answers.game || {}).report || {};
  const sj = pick(rep, 'servers_json', 'ServersJSON') || {};
  const profs = sj.servers || [];
  const def = profs.find((s) => s.id === (a.server_id || sj.default)) || profs[0] || {};
  const f = {
    server_id: textInput({ label: 'Server id', value: a.server_id || def.id || id.server_id || '' }),
    public_host: textInput({ label: 'Host', value: a.public_host || def.host || '', placeholder: 'play.example.org' }),
    public_port: numberInput({ label: 'Port', value: a.public_port || def.port || 443, min: 1, max: 65535, whole: true }),
    server_key: textInput({ label: 'Server key', value: a.server_key || def.server_key || '', help: 'Public by design: the game already ships it.' }),
    region: textInput({ label: 'Region id', value: a.region || def.region || id.region || '' }),
    region_label: textInput({ label: 'Region name', value: a.region_label || id.region_label || '' }),
  };
  const pickSel = profs.length > 1 ? selectInput({
    label: 'Which of the game\'s servers is yours?', value: def.id, options: profs.map((p) => [p.id, (p.name || p.id) + ' (' + p.host + ')']),
    onchange: (v) => { const p = profs.find((x) => x.id === v) || {}; f.server_id.set(p.id || ''); f.public_host.set(p.host || ''); f.public_port.set(p.port || 443); f.server_key.set(p.server_key || ''); f.region.set(p.region || ''); },
  }) : null;
  const yml = textInput({ label: 'Its Nakama config file (nakama.yml), optional', value: a.nakama_yaml || '', placeholder: 'path to nakama.yml', help: 'The app reads only the ranking settings and the modules folder from it; its passwords stay where they are.' });
  const mods = folderField({ label: 'Its modules folder', value: a.modules_dir || '', help: 'Leave empty to use the one named in nakama.yml.' });
  const nver = textInput({ label: 'Nakama version', value: a.nakama_version || '', placeholder: '3.41.0' });
  const nprog = textInput({ label: 'Or: path to its nakama program (to read the version)', value: a.nakama_program || '' });
  const impBox = h('div');
  const showImp = (im) => {
    if (!im) return;
    replace(impBox, checksList([
      { label: 'Ranking: ' + (im.ranking ? 'set' : 'the modules\' defaults'), ok: true },
      { label: 'Ranked rules: ' + (im.ranked_rules ? 'set' : 'the modules\' defaults'), ok: true },
      { label: 'Modules: ' + (im.modules_digest || im.modules_dir || '?'), ok: !!(im.modules_digest || im.modules_dir) },
    ], { label: 'Imported' }));
  };
  showImp(a.imported);
  const el = h('div', null,
    pickSel ? pickSel.el : null,
    h('div', { class: 'grid2' }, Object.values(f).map((x) => x.el)),
    sub('Import settings from its Nakama config', yml.el, mods.el, h('div', { class: 'grid2' }, nver.el, nprog.el), impBox));
  return {
    el,
    collect: () => {
      need(RE.server.test(f.server_id.get()), 'Type the server id.');
      need(RE.host.test(f.public_host.get()), 'Type the host name players connect to.');
      need(nver.get() || nprog.get(), 'Type the Nakama version, or the path to its program.');
      return {
        server_id: f.server_id.get(), public_host: f.public_host.get().toLowerCase(), public_port: f.public_port.get(), server_key: f.server_key.get(),
        region: f.region.get(), region_label: f.region_label.get(), nakama_yaml: yml.get(), modules_dir: mods.get(), nakama_version: nver.get(), nakama_program: nprog.get(),
      };
    },
    onResult: (r) => { if (r.data && r.data.imported) showImp(r.data.imported); },
  };
}

// List-only: where the list is served.
export function exportStep(ctx) {
  const a = ctx.answers.export || {};
  const dir = folderField({ label: 'Export folder', value: a.export_dir || (ctx.state.paths || {}).export_dir || '', help: 'Every publish writes servers.json, info.json and the modules bundle here.' });
  const snip = h('div');
  const show = (d) => {
    if (!d) return;
    replace(snip,
      d.snippet ? h('div', null, para('Add this to your web server\'s Caddyfile, inside your site\'s block, then reload Caddy:'), pre(d.snippet),
        buttons(h('button', { type: 'button', class: 'btn btn-secondary', onclick: (e) => copyText(d.snippet, e.currentTarget) }, 'Copy'))) : null,
      d.url ? para('The app then checks ', code(d.url), ' until it shows your latest list' + (d.latest_seq ? ' (number ' + d.latest_seq + ')' : '') + '.') : null);
  };
  show(a);
  const el = h('div', null, dir.el, snip,
    h('details', { class: 'inline-details' }, h('summary', null, 'No Caddy? Upload the files instead'),
      para('Run ', code('ikemen-host publish --export-dir <folder>'), ' after each change and upload the folder\'s files to any HTTPS web host (for example GitHub Pages). The game then needs that address as its list address.')));
  return { el, collect: () => ({ export_dir: dir.get() }), onResult: (r) => show(r.data) };
}

// Join step 1: the invite.
export function inviteStep(ctx) {
  const a = ctx.answers.invite || {};
  const codeIn = h('textarea', { class: 'code', rows: 5, spellcheck: 'false', placeholder: 'IKH1-INV-…' });
  codeIn.value = a.code || '';
  const codeId = 'invite-code';
  codeIn.id = codeId;
  const file = h('input', { type: 'file', accept: '.ikinvite,.txt', id: 'invite-file' });
  file.addEventListener('change', async () => { if (file.files[0]) codeIn.value = (await file.files[0].text()).trim(); });
  const fp = textInput({ label: 'The first 12 characters of the creator\'s fingerprint', value: a.fingerprint_prefix || '', placeholder: 'XXXX-XXXX-XXXX', maxlength: 19, help: 'The creator tells you this another way (a call, a different app). It is not in the code on purpose.' });
  const summary = h('div');
  const accept = checkbox({ label: 'I reviewed the custom server code above and accept to run it', strong: true, checked: !!a.accept_custom_modules });
  let sum = a.summary || null;
  const draw = (s) => {
    sum = s;
    if (!s) { clear(summary); return; }
    const gs = s.settings || {};
    const inv = s.invite || {};
    const lockedRegion = inv.region || {};
    const rules = ((gs.ranked_rules || {}).default) || null;
    replace(summary, section('This invite',
      notice('ok', 'This code was made by the person whose fingerprint you typed: ', strong(s.fingerprint || '')),
      table(null, [['k', 'What'], ['v', 'Value']], [
        { k: 'Game', v: (gs.title || '') + ' (' + (gs.game || '') + ')' }, { k: 'Build', v: gs.build || '' },
        { k: 'Creator', v: gs.creator_name || inv.creator_name || '' },
        { k: 'Suggested region', v: (lockedRegion.label || '') + ' (' + (lockedRegion.id || '') + ')' + (lockedRegion.locked ? ', fixed by the creator' : '') },
        { k: 'Nakama version', v: gs.nakama_version || '' },
        { k: 'Server code (modules)', v: s.official ? 'Official fork release' + (s.official_tag ? ' ' + s.official_tag : '') : 'Custom (review below)' },
        { k: 'Expires', v: fmtDate(inv.expires_at) },
      ]),
      s.list_warning ? notice('warn', 'The creator\'s server list could not be checked right now: ' + s.list_warning + ' You can continue.') : null,
      (s.ranking_problems || []).length ? notice('warn', 'This app\'s check found problems in the creator\'s ranking settings. Tell the creator before you go on: ', h('ul', null, s.ranking_problems.map((p) => h('li', null, p)))) : null,
      (s.ranking_lines || []).length ? h('details', { class: 'inline-details' }, h('summary', null, 'Ranking settings'), h('ul', { class: 'plain-list' }, s.ranking_lines.map((l) => h('li', null, l)))) : null,
      rules ? h('details', { class: 'inline-details' }, h('summary', null, 'Ranked match rules'), table(null, [['k', 'Rule'], ['v', 'Value']], Object.entries(rules).map(([k, v]) => ({ k, v: String(v) })))) : null,
      s.modules_error ? notice('bad', 'The server code could not be checked: ' + s.modules_error) : null,
      s.review ? modulesReview(s.review, accept) : null,
      a.wan || s.wan ? sub('Can people reach this computer?', wanText(a.wan || s.wan)) : null));
  };
  draw(sum);
  const status = statusArea();
  const check = button('Check this code', async () => {
    const r = await api.post('/api/join/parse', { code: codeIn.value.trim(), fingerprint_prefix: fp.get() });
    draw(r);
  }, { kind: 'primary', status });
  const el = h('div', null,
    h('div', { class: 'field' }, h('label', { for: codeId }, 'Invite code'), codeIn,
      h('div', { class: 'inline' }, h('label', { for: 'invite-file', class: 'small' }, 'Or load the .ikinvite file: '), file)),
    fp.el, buttons(check), status, summary, phonesNote());
  return {
    el,
    collect: () => {
      need(codeIn.value.trim().startsWith('IKH1-INV-'), 'Paste the invite code (it starts with IKH1-INV-).');
      need(fp.get().replace(/[^A-Za-z0-9]/g, '').length >= 12, 'Type at least the first 12 characters of the fingerprint.');
      if (sum && sum.review) need(accept.get(), 'Review the custom server code and tick that you accept it.');
      return { code: codeIn.value.trim(), fingerprint_prefix: fp.get(), accept_custom_modules: accept.get() };
    },
    onResult: (r) => { if (r.data && r.data.summary) draw(r.data.summary); },
  };
}

export function modulesReview(rv, accept) {
  const files = (title, l) => (l && l.length ? h('p', null, strong(title + ': '), l.join(', ')) : null);
  return sub('Custom server code: please review',
    notice('warn', 'This game uses server code that is not an official fork release. Server code runs on your computer with access to your network and your server\'s database. Only accept it if you trust the creator.'),
    files('New files', rv.added), files('Changed files', rv.changed), files('Removed files', rv.removed),
    (rv.flags || []).length ? table('Lines that can reach your network, files or settings', [['file', 'File'], ['line', 'Line'], ['pattern', 'What'], ['text', 'Code']],
      rv.flags.map((f) => ({ file: f.file, line: String(f.line), pattern: f.pattern, text: h('code', null, f.text) }))) : small('No risky lines were found in the changed files.'),
    accept ? accept.el : null);
}

// Join step 3: your server.
export function joinServerStep(ctx) {
  const a = ctx.answers.server || {};
  const s = (ctx.answers.invite || {}).summary || {};
  const inv = s.invite || {};
  const gs = s.settings || {};
  const reg = inv.region || {};
  const regionId = textInput({ label: 'Region id', value: a.region || reg.id || '', readonly: !!reg.locked, help: reg.locked ? 'The creator fixed the region for this invite.' : 'Lowercase letters, digits and -.' });
  const regionLabel = textInput({ label: 'Region name', value: a.region_label || reg.label || '', maxlength: 32 });
  const sid = textInput({ label: 'Server id', value: a.server_id || ((gs.game || 'game') + '-' + (reg.id || 'region')), maxlength: 32 });
  const name = textInput({ label: 'Server name players see', value: a.server_name || ((gs.title || '') + ' (' + (reg.label || '') + ')'), maxlength: 64 });
  const op = textInput({ label: 'Your name (operator)', value: a.operator || '', maxlength: 32, help: 'Shown to players and to the creator, e.g. "Toni". Plain letters, digits and punctuation, 1 to 32 characters.' });
  const el = h('div', { class: 'grid2' }, regionId.el, regionLabel.el, sid.el, name.el, op.el);
  const plain = (v, n, max) => need(v && v.length <= max && RE.ascii.test(v) && v === v.trim() && !v.includes('  '), n + ': use 1 to ' + max + ' plain characters, no double spaces.');
  return {
    el,
    collect: () => {
      need(RE.region.test(regionId.get()), 'The region id may use only a-z, 0-9 and - (1 to 16).');
      need(RE.server.test(sid.get()), 'The server id starts with a letter or digit and uses only a-z, 0-9 and -.');
      plain(op.get(), 'Your name', 32); plain(name.get(), 'Server name', 64); plain(regionLabel.get(), 'Region name', 32);
      return { region: regionId.get(), region_label: regionLabel.get(), server_id: sid.get(), server_name: name.get(), operator: op.get() };
    },
  };
}

// Join step 8: consent and the reply code.
export function replyStep(ctx) {
  const st = ctx.state;
  const sid = ctx.server;
  const sv = (st.servers || []).find((x) => pick(x, 'id', 'ID') === sid) || {};
  const host = pick(sv, 'public_host', 'PublicHost') || '<your server>';
  const title = ((ctx.answers.invite || {}).summary || {}).settings ? ctx.answers.invite.summary.settings.title : pick(sv, 'title', 'Title') || 'the game';
  const creator = (((ctx.answers.invite || {}).summary || {}).settings || {}).creator_name || 'the creator';
  const consent = checkbox({
    strong: true, checked: !!(ctx.answers.reply || {}).publish_consent,
    label: 'Your server\'s address ' + host + ' (and so this connection\'s public IP) will be listed for every player of ' + title + '. Players\' games will contact it to measure ping. I agree.',
  });
  const out = h('div');
  const status = statusArea();
  const make = button('Make my reply code', async () => {
    need(consent.get(), 'Tick the box first: the reply code is only made with your agreement.');
    // check: false — this saves the consent (SetPublishConsent); a check-only call has no effects.
    await api.post('/api/wizard/reply', { flow: ctx.flow, publish_consent: true, check: false });
    const r = await api.get('/api/join/reply' + q({ server: sid }));
    replace(out, codeBox('Your reply code', r.code || '', r.filename || (sid + '.ikreply')),
      para('Send this code to ' + creator + '. You\'ll see "Approved" on the dashboard when they add you.'),
      r.status === 'listed' ? notice('ok', 'Listed since ' + fmtDate(r.listed_since) + '.') : notice('info', 'Waiting for approval.'));
  }, { kind: 'primary', status });
  return {
    el: h('div', null, consent.el, buttons(make), status, out),
    collect: () => { need(consent.get(), 'Tick the box first.'); return { publish_consent: true }; },
  };
}

export { wanText };
