// Start-up and routing. Pages are addressed by the part after "#", so the program serves a
// single page and the browser's Back button works.
import { h, replace, icon, pick } from './dom.js';
import { api, setSessionLostHandler, onConnection, onEvent } from './api.js';
import { normalizeState } from './state.js';
import { notice, para, small, showError, phonesNote } from './ui.js';
import { renderWizard, resumeInfo, FLOWS } from './wizard.js';
import { regionalPage } from './regional.js';
import { dashboardPage, serverPage, programsPage, keysPage, settingsPage } from './dashboard.js';

const main = document.getElementById('main');
const nav = document.getElementById('nav');
const banner = document.getElementById('banner');

const app = {
  state: {},
  leaveFns: [],
  onLeave(fn) { this.leaveFns.push(fn); },
  async refresh() {
    this.state = normalizeState(await api.get('/api/state'));
    drawNav();
    return this.state;
  },
  refreshSoon() {
    clearTimeout(this.timer);
    this.timer = setTimeout(async () => {
      try { await this.refresh(); if (location.hash === '' || location.hash.startsWith('#/dashboard')) route(); } catch (e) { /* shown on next action */ }
    }, 800);
  },
};

function roles() {
  const servers = app.state.servers || [];
  const r = new Set(servers.map((s) => pick(s, 'role', 'Role')));
  return { any: servers.length > 0, creator: r.has('creator') || r.has('creator-external'), regional: r.has('regional') };
}

function drawNav() {
  const r = roles();
  const cur = location.hash.split('/')[1] || '';
  const link = (href, label, ic, key) => h('a', { href, class: 'nav-link' + (cur === key ? ' active' : ''), 'aria-current': cur === key ? 'page' : null }, icon(ic), h('span', null, label));
  replace(nav,
    r.any ? link('#/dashboard', 'Dashboard', 'server', 'dashboard') : null,
    // The first page stays reachable once a server exists: a new build or another role runs a
    // setup again from there.
    link('#/start', r.any ? 'Set up' : 'Start', r.any ? 'next' : 'server', 'start'),
    r.creator ? link('#/regional', 'Regional hosts', 'people', 'regional') : null,
    r.creator ? link('#/keys', 'Keys', 'key', 'keys') : null,
    r.any ? link('#/programs', 'Programs', 'save', 'programs') : null,
    link('#/settings', 'Settings', 'dot', 'settings'));
}

function homePage(root) {
  const resume = resumeInfo(app.state.wizard);
  const choice = (href, title, text, ic) => h('a', { class: 'home-choice', href }, icon(ic, 'icon-big'), h('span', { class: 'choice-title' }, title), h('span', { class: 'choice-help' }, text));
  replace(root, h('div', { class: 'home' },
    h('h1', { tabindex: '-1', id: 'page-title' }, 'IKEMEN Server Host'),
    para('Run online servers for your IKEMEN GO game: matchmaking, ranked play and lobbies, on this computer or a rented server.'),
    resume ? notice('info', 'You started "' + resume.title + '". ', h('a', { href: resume.href }, 'Continue where you left off'), '.') : null,
    h('nav', { class: 'home-choices', 'aria-label': 'What do you want to do?' },
      choice('#/creator/1', 'Make a server for my game', 'You made a game and want online play for it. This computer runs the server.', 'server'),
      choice('#/external/1', 'I already run a server for my game (list only)', 'Your server runs already. This app adds keys, invites and a signed server list for regional hosts.', 'globe'),
      choice('#/host/1', 'Host for a game (I have a host code)', 'A game\'s creator gave you a host code. You need the game\'s folder and the code.', 'people'),
      choice('#/join/1', 'I have an invite code', 'A game\'s creator sent you an invite code and told you their fingerprint.', 'ticket')),
    phonesNote(),
    small('Everything happens on this computer. This page is only reachable from this computer.')));
}

async function route() {
  for (const fn of app.leaveFns.splice(0)) { try { fn(); } catch (e) { /* ignore */ } }
  // A hand-typed address with a broken %-escape must not stop the page.
  const dec = (s) => { try { return decodeURIComponent(s); } catch (e) { return s; } };
  const parts = location.hash.replace(/^#\/?/, '').split('/').map(dec);
  const [page, a, b] = parts;
  drawNav();
  try {
    if (!page) {
      if (roles().any) await dashboardPage(main, app); else homePage(main);
    } else if (page === 'start') homePage(main);
    else if (FLOWS[page]) await renderWizard(main, page, (parseInt(a, 10) || 1) - 1, app);
    else if (page === 'dashboard') await dashboardPage(main, app);
    else if (page === 'server') await serverPage(main, app, a, b);
    else if (page === 'regional') await regionalPage(main, app, a);
    else if (page === 'programs') await programsPage(main, app);
    else if (page === 'keys') await keysPage(main, app);
    else if (page === 'settings') await settingsPage(main, app);
    else replace(main, notice('bad', 'This page does not exist.'), h('a', { href: '#/' }, 'Home'));
  } catch (e) {
    showError(e, main);
  }
  const t = document.getElementById('page-title');
  if (t && document.activeElement === document.body) t.focus({ preventScroll: true });
}

setSessionLostHandler(() => {
  replace(banner, notice('bad', 'Your session ended. Open this page again from IKEMEN Server Host: run "ikemen-host open" in a terminal, or start the app again.'));
});

onConnection((ok) => {
  document.body.classList.toggle('offline', !ok);
});

// One event stream for the whole page: status changes refresh the state shown.
onEvent((ev) => {
  if (ev.type === 'status' || ev.type === 'job' || ev.type === 'requests') app.refreshSoon();
});

// The skip link must not change the address (pages live after "#").
document.querySelector('.skip').addEventListener('click', (e) => { e.preventDefault(); main.focus(); });

window.addEventListener('hashchange', () => { window.scrollTo(0, 0); route(); });

(async () => {
  try {
    await app.refresh();
    const ver = document.getElementById('version');
    if (ver) ver.textContent = 'Version ' + ((app.state.app || {}).version || '?');
  } catch (e) {
    showError(e, main);
    return;
  }
  route();
})();
