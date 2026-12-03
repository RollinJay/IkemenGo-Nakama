// The setup wizards: the creator's (§1.1), the list-only creator's (§1.1a) and the volunteer's
// (§1.3). Each step has a short "Why", its own content, a Check and Back/Next. Answers are
// saved by the API after each step (wizard.json), so closing the browser loses nothing.
import { h, replace, icon } from './dom.js';
import { api, seg } from './api.js';
import { why, checksList, allPassed, checkState, statusArea, showError, notice } from './ui.js';
import * as S from './steps.js';

export const FLOWS = {
  creator: {
    title: 'Make a server for my game',
    steps: [
      { id: 'computer', title: 'This computer', why: 'A server needs a computer that stays on, has room for the programs and the database, and can be reached from the internet. Checking now saves you a 100 MB download on a computer that can\'t host.', render: (c) => S.computerStep(c, { wan: true }) },
      { id: 'programs', title: 'Programs', why: 'Your server is made of three free programs: Nakama (the game server), PostgreSQL (its database) and Caddy (the secure web front door). Each download is checked against a fingerprint built into this app.', render: S.programsStep },
      { id: 'game', title: 'Your game folder', why: 'The game folder is what players download. This app writes the server address into it and makes the zips for you.', render: S.gameStep },
      { id: 'identity', title: 'Game identity', why: 'These names tell servers and games apart. Players on different builds never meet, so the build changes whenever your game\'s content changes.', render: S.identityStep },
      { id: 'ranking', title: 'Ranking', why: 'Ranked matches change ratings with these rules. Every regional server of your game uses the same settings, so a rating means the same everywhere.', render: (c) => S.rankingStep(c, false) },
      { id: 'public', title: 'Public name (HTTPS)', why: 'Players\' games find your server by a name, not by your changing home address, and the connection is encrypted with a free certificate.', render: S.publicStep },
      { id: 'ports', title: 'Ports and router', why: 'Your router blocks connections from outside unless you tell it where to send them. Only one port is needed.', render: S.portsStep },
      { id: 'start', title: 'Start the server', why: 'This starts everything in order and checks each part, including whether the internet can reach this computer.', render: S.startStep },
      { id: 'autostart', title: 'Start with this computer', why: 'The server is only online while this computer is on and awake. Starting with the computer means you don\'t have to remember.', render: S.autostartStep },
      { id: 'keys', title: 'Your keys', why: 'Your game will trust only server lists signed with your key, so nobody else can add servers to it or change its address.', render: S.keysStep },
      { id: 'profile', title: 'Add multiplayer to your game', why: 'The game needs your server\'s address and your public key in its files, and menu items to reach the online modes.', render: S.gameFilesStep },
      { id: 'zip', title: 'Make the zip', why: 'The zip is what you share with players. It leaves out your saves, logs and anything secret.', render: S.zipStep, final: true },
    ],
  },
  external: {
    title: 'I already run a server for my game (list only)',
    steps: [
      { id: 'computer', title: 'This computer', why: 'This app will only hold your keys and sign your server list here. Your existing server keeps running as it does now.', render: (c) => S.computerStep(c, { wan: false }) },
      { id: 'game', title: 'Your game folder', why: 'This app writes your server list\'s address and your public key into the game folder and makes the zips.', render: S.gameStep },
      { id: 'identity', title: 'Game identity', why: 'These names tell servers and games apart. They must match what your existing server uses.', render: S.identityStep },
      { id: 'existing', title: 'Your existing server', why: 'The signed list describes the server you already run, and regional hosts copy its settings (ranking included), so this app needs them exactly.', render: S.existingStep },
      { id: 'keys', title: 'Your keys', why: 'Your game will trust only server lists signed with your key, so nobody else can add servers to it.', render: S.keysStep },
      { id: 'export', title: 'Where the list is served', why: 'Players\' games download the signed list from your existing web server, so it needs to serve the files this app writes.', render: S.exportStep },
      { id: 'profile', title: 'Add multiplayer to your game', why: 'The game needs your list\'s address and your public key in its files, and menu items to reach the online modes.', render: S.gameFilesStep },
      { id: 'zip', title: 'Make the zip', why: 'The zip is what you share with players. It leaves out your saves, logs and anything secret.', render: S.zipStep, final: true },
    ],
  },
  // "Host for a game": the API's join flow in host code mode (Answers.join_mode). The game
  // folder's own keys vouch for the invite the host code fetches, so no fingerprint is asked.
  host: {
    title: 'Host for a game (I have a host code)',
    api: 'join',
    mode: 'host_code',
    steps: [
      { id: 'invite', title: 'Your host code', why: 'Your copy of the game knows its creator\'s keys, so the app can check by itself that the invite it fetches with your code really comes from the creator. No fingerprint needed.', render: S.inviteStep },
      { id: 'computer', title: 'This computer', why: 'A server needs a computer that stays on, has room for the programs and the database, and can be reached from the internet. Checking now saves you a 100 MB download on a computer that can\'t host.', render: (c) => S.computerStep(c, { wan: true }) },
      { id: 'programs', title: 'Programs', why: 'Your server is made of three free programs: Nakama (the game server), PostgreSQL (its database) and Caddy (the secure web front door). The creator\'s game decides the Nakama version.', render: S.programsStep },
      { id: 'server', title: 'Your server', why: 'Players see your region and your name in the game\'s server menu.', render: S.joinServerStep },
      { id: 'public', title: 'Public name (HTTPS)', why: 'Players\' games find your server by a name, not by your changing home address, and the connection is encrypted with a free certificate.', render: S.publicStep },
      { id: 'ports', title: 'Ports and router', why: 'Your router blocks connections from outside unless you tell it where to send them. Only one port is needed.', render: S.portsStep },
      { id: 'start', title: 'Start the server', why: 'This downloads the creator\'s server code, checks it, then starts everything in order and checks each part.', render: S.startStep },
      { id: 'autostart', title: 'Start with this computer', why: 'The server is only online while this computer is on and awake. Starting with the computer means you don\'t have to remember.', render: S.autostartStep },
      { id: 'reply', title: 'Send my request', why: 'The creator adds your server to the game\'s list only after checking it from the outside. Your request tells them where it is.', render: S.replyStep, final: true },
    ],
  },
  join: {
    title: 'I have an invite code (regional host)',
    steps: [
      { id: 'invite', title: 'Your invite', why: 'The fingerprint you type proves the code really comes from the game\'s creator, the person you talked to, and not from someone pretending.', render: S.inviteStep },
      { id: 'computer', title: 'This computer', why: 'A server needs a computer that stays on, has room for the programs and the database, and can be reached from the internet. Checking now saves you a 100 MB download on a computer that can\'t host.', render: (c) => S.computerStep(c, { wan: true }) },
      { id: 'programs', title: 'Programs', why: 'Your server is made of three free programs: Nakama (the game server), PostgreSQL (its database) and Caddy (the secure web front door). The creator\'s game decides the Nakama version.', render: S.programsStep },
      { id: 'server', title: 'Your server', why: 'Players see your region and your name in the game\'s server menu.', render: S.joinServerStep },
      { id: 'public', title: 'Public name (HTTPS)', why: 'Players\' games find your server by a name, not by your changing home address, and the connection is encrypted with a free certificate.', render: S.publicStep },
      { id: 'ports', title: 'Ports and router', why: 'Your router blocks connections from outside unless you tell it where to send them. Only one port is needed.', render: S.portsStep },
      { id: 'start', title: 'Start the server', why: 'This downloads the creator\'s server code, checks it, then starts everything in order and checks each part.', render: S.startStep },
      { id: 'autostart', title: 'Start with this computer', why: 'The server is only online while this computer is on and awake. Starting with the computer means you don\'t have to remember.', render: S.autostartStep },
      { id: 'reply', title: 'Reply code', why: 'The creator adds your server to the game\'s list only after checking it from the outside. Your reply code tells them where it is.', render: S.replyStep, final: true },
    ],
  },
};

// resumeInfo tells where an unfinished setup continues. GET /api/state "wizard" is wizard.json:
// {flow, answers, step, ...}; step is the id of the step saved last (posted with check: false
// and passed). The setup is finished once its final step was saved. Returns null when nothing
// is open.
export function resumeInfo(wz) {
  const page = wizardPage(wz);
  const flow = page && FLOWS[page];
  if (!flow) return null;
  let next = 0;
  if (wz.step) {
    const j = flow.steps.findIndex((s) => s.id === wz.step);
    if (j >= 0) {
      if (flow.steps[j].final) return null;
      next = j + 1;
    }
  }
  next = Math.max(0, Math.min(flow.steps.length - 1, next));
  return { title: flow.title, href: '#/' + page + '/' + (next + 1) };
}

// wizardPage is the page (FLOWS key) of wizard.json: the API's join flow is "host" in host
// code mode.
function wizardPage(wz) {
  if (!wz || !wz.flow) return '';
  if (wz.flow === 'join' && (wz.answers || {}).join_mode === 'host_code') return 'host';
  return wz.flow;
}

// renderWizard draws step index i of the flow into root.
export async function renderWizard(root, flowID, i, app) {
  const flow = FLOWS[flowID];
  if (!flow) { replace(root, notice('bad', 'Unknown setup.')); return; }
  i = Math.max(0, Math.min(flow.steps.length - 1, i));
  const step = flow.steps[i];
  const state = app.state;
  // The answers are wizard.json's, one flat object (internal/api Answers) for every step.
  const apiFlow = flow.api || flowID;
  const wz = state.wizard && wizardPage(state.wizard) === flowID ? state.wizard : { flow: apiFlow, answers: {} };
  const answers = wz.answers || {};
  const ctx = {
    app, flow: apiFlow, mode: flow.mode || '', step: step.id, state, answers, join: wz.join || null,
    server: wz.server_id || answers.server_id || '',
    canNext: () => true,
    nextLabel: null,
  };

  const progress = h('ol', { class: 'steps', 'aria-label': 'Steps' }, flow.steps.map((s, j) => h('li', {
    class: j < i ? 'done' : j === i ? 'current' : '', 'aria-current': j === i ? 'step' : null,
  }, j < i ? h('a', { href: '#/' + flowID + '/' + (j + 1) }, s.title) : s.title)));

  const results = statusArea();
  const body = h('div', { class: 'step-body' }, h('p', { class: 'loading' }, 'Loading…'));
  const backB = h('a', { class: 'btn btn-secondary', href: i > 0 ? '#/' + flowID + '/' + i : '#/' }, icon('back'), h('span', null, i > 0 ? 'Back' : 'Home'));
  const checkB = h('button', { type: 'button', class: 'btn btn-secondary' }, icon('check'), h('span', null, 'Check'));
  const nextB = h('button', { type: 'button', class: 'btn btn-primary' }, h('span', null, step.final ? 'Finish' : 'Next'), icon('next'));

  replace(root, h('div', { class: 'wizard' },
    h('p', { class: 'flow-title' }, flow.title),
    h('h1', { tabindex: '-1', id: 'page-title' }, h('span', { class: 'step-no' }, 'Step ' + (i + 1) + ' of ' + flow.steps.length + ': '), step.title),
    h('details', { class: 'steps-box' }, h('summary', null, 'All steps'), progress),
    why(step.why), body, results,
    h('div', { class: 'buttons wizard-buttons' }, backB, checkB, nextB)));

  let rendered;
  try {
    rendered = await step.render(ctx);
    replace(body, rendered.el);
  } catch (e) {
    showError(e, body);
    rendered = { el: null };
  }
  if (rendered.hideCheck) checkB.hidden = true;
  if (rendered.nextLabel) nextB.querySelector('span').textContent = rendered.nextLabel;

  let lastBody = {};
  const post = async (checkOnly) => {
    let extra = {};
    if (rendered.collect) extra = await rendered.collect(checkOnly);
    lastBody = extra;
    const r = await api.post('/api/wizard/' + seg(step.id), { flow: apiFlow, check: !!checkOnly, ...extra });
    const checks = r.checks || [];
    replace(results, checks.length ? checksList(checks, { label: step.title + ' checks' }) : null,
      r.ok === false && !checks.length ? notice('bad', r.detail || 'This step is not done yet.') : null);
    if (rendered.onResult) await rendered.onResult(r, checkOnly);
    return r;
  };

  const guard = (fn) => async () => {
    if (checkB.disabled) return;
    checkB.disabled = nextB.disabled = true;
    try { await fn(); } catch (e) { showError(e, results); } finally { checkB.disabled = nextB.disabled = false; }
  };
  checkB.addEventListener('click', guard(() => post(true)));
  nextB.addEventListener('click', guard(async () => {
    if (rendered.canNext && !rendered.canNext()) {
      if (rendered.blockedText) replace(results, notice('bad', rendered.blockedText));
      return;
    }
    const r = await post(false);
    if (r.ok === false || (r.checks && !allPassed(r.checks))) {
      const again = (step.final ? 'Finish' : 'Next') + ' again.';
      const failed = (r.checks || []).some((c) => checkState(c) === 'fail');
      results.prepend(notice('warn', failed || r.ok === false && !(r.checks || []).length
        ? 'Fix the lines marked with a cross, then press ' + again
        : 'Some lines are still being checked. Wait until they turn green, then press ' + again));
      return;
    }
    let stay = false;
    if (rendered.afterNext) stay = (await rendered.afterNext(r, lastBody)) === 'stay';
    await app.refresh();
    if (stay) {
      results.append(notice('ok', 'Your setup is finished. ', h('a', { href: '#/dashboard' }, 'Go to the dashboard'), '.'));
      return;
    }
    if (step.final) location.hash = '#/dashboard';
    else location.hash = '#/' + flowID + '/' + (i + 2);
  }));
}
