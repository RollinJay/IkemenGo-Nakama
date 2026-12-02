// The ranking editor (generated from GET /api/ranking/describe) and the ranked match rules form.
// The editor writes a sparse override: fields left empty keep the preset's value.
import { h, clear, replace, append } from './dom.js';
import { numberInput, textInput, selectInput, checkbox, choiceCards, sub, small, notice, button, statusArea, checksList, buttons } from './ui.js';
import { api } from './api.js';

const PRESET_TEXT = {
  classic_elo: 'Win and loss are equal. Simple and standard.',
  elo_upset_rule: 'Beating a stronger player pays fully, but the favourite loses at most half. Ratings creep up over time.',
  glicko2: 'New and returning players move fast. 5 hidden placement matches. Repeat matches against the same person count less.',
  ladder_points: 'Climb by points (+20 a win, -10 a loss, a bonus for upsets) through metal ranks you can\'t fall out of. A hidden rating keeps matchmaking fair.',
};

const COND_TEXT = {
  top: 'Top N on the leaderboard', min_wins: 'Wins (at least)', min_sets: 'Ranked sets played (at least)',
  min_level: 'Level (at least)', min_peak_level: 'Best level ever (at least)', min_streak: 'Current win streak (at least)',
  min_best_streak: 'Best win streak (at least)', min_upsets: 'Upset wins (at least)', min_best_upset: 'Biggest upset (rating points)',
  min_opponents: 'Different opponents (at least)', min_win_rate: 'Win rate % (at least)', max_idle_days: 'Played within the last N days',
  min_tier: 'Tier key (at least)',
};

// Main-area objects; everything else of the schema goes under Advanced.
const MAIN = new Set(['preset', 'levels', 'tiers', 'titles', 'placement', 'matching', 'repeat']);

function isObj(v) { return v && typeof v === 'object' && !Array.isArray(v); }
function clone(v) { return v === undefined ? undefined : JSON.parse(JSON.stringify(v)); }

// rankingEditor(describe, value, {readonly}) -> {el, get(): ranking JSON or null}
export function rankingEditor(desc, value, o = {}) {
  const whole = isObj(value) ? clone(value) : {};
  const cfg = isObj(whole.default) ? whole.default : {};
  const presets = desc.presets || {};
  const order = desc.preset_order || Object.keys(presets);
  const getters = []; // functions that write their part into an object
  const ro = !!o.readonly;
  const el = h('div', { class: 'ranking' });

  let preset = cfg.preset || 'elo_upset_rule';
  const base = () => presets[preset] || {};

  // 1. Preset cards.
  const presetCards = choiceCards({
    legend: 'Ranking style',
    value: preset,
    options: order.map((p) => ({ value: p, label: cap((desc.preset_names || {})[p] || p), help: PRESET_TEXT[p] || '', disabled: ro })),
    onchange: (v) => { preset = v; refreshOnly(); },
  });
  getters.push((out) => { out.preset = preset; });

  // 2. What players see.
  const lv = isObj(cfg.levels) ? cfg.levels : {};
  const label = textInput({ label: 'Name of the number', value: lv.label || '', placeholder: (base().levels || {}).label || 'Rating', maxlength: 32, help: 'For example Rating, Power level or LP.', readonly: ro });
  const scaled = lv.start !== undefined || lv.top !== undefined;
  const lvStart = numberInput({ label: 'A new player shows', value: lv.start, min: 1, max: 9e15, disabled: ro });
  const lvTop = numberInput({ label: 'A top player shows', value: lv.top, min: 1, max: 9e15, disabled: ro });
  const scaleBox = h('div', { class: 'pair', hidden: !scaled }, lvStart.el, lvTop.el);
  const shown = choiceCards({
    legend: 'Numbers players see', compact: true, value: scaled ? 'scaled' : 'plain',
    options: [
      { value: 'plain', label: 'Plain rating numbers', disabled: ro },
      { value: 'scaled', label: 'Scaled levels', help: 'You choose what a new and a top player show, e.g. 9001 to a billion.', disabled: ro },
    ],
    onchange: (v) => { scaleBox.hidden = v !== 'scaled'; },
  });
  getters.push((out) => {
    const l = {};
    if (isObj(cfg.levels)) Object.assign(l, cfg.levels);
    delete l.label; delete l.start; delete l.top;
    if (label.get()) l.label = label.get();
    if (shown.get() === 'scaled') {
      if (lvStart.get() !== undefined) l.start = lvStart.get();
      if (lvTop.get() !== undefined) l.top = lvTop.get();
    }
    setOrDel(out, 'levels', l);
  });

  // 3. Ranks (tiers).
  const tiersVal = cfg.tiers;
  let tierMode = tiersVal === false ? 'none' : isObj(tiersVal) && tiersVal.preset && !tiersVal.list ? 'preset:' + tiersVal.preset : isObj(tiersVal) && tiersVal.list ? 'custom' : 'default';
  const tierOpts = [{ value: 'default', label: 'Same as the ranking style', help: 'Ladder points has metal ranks; the others have none.' }, { value: 'none', label: 'No ranks' }];
  for (const tp of desc.tier_preset_order || []) tierOpts.push({ value: 'preset:' + tp, label: tp === 'metals' ? 'Metal ranks (Bronze to Master)' : tp === 'metals_points' ? 'Metal ranks for ladder points' : tp });
  tierOpts.push({ value: 'custom', label: 'My own ranks' });
  const tierEditor = tierListEditor(desc, isObj(tiersVal) ? tiersVal : (desc.tier_presets || {}).metals || {}, ro);
  tierEditor.el.hidden = tierMode !== 'custom';
  const tierCards = choiceCards({
    legend: 'Ranks', compact: true, value: tierMode,
    options: tierOpts.map((x) => ({ ...x, disabled: ro })),
    onchange: (v) => { tierMode = v; tierEditor.el.hidden = v !== 'custom'; },
  });
  getters.push((out) => {
    if (tierMode === 'default') delete out.tiers;
    else if (tierMode === 'none') out.tiers = false;
    else if (tierMode.startsWith('preset:')) out.tiers = { preset: tierMode.slice(7) };
    else out.tiers = tierEditor.get();
  });

  // 4. Titles.
  const titles = titlesEditor(desc, Array.isArray(cfg.titles) ? cfg.titles : [], ro);
  getters.push((out) => { const t = titles.get(); if (t.length) out.titles = t; else delete out.titles; });

  // 5. Placement, matching, repeat limit (from the schema).
  const schemaByName = {};
  for (const f of desc.schema || []) schemaByName[f.name] = f;
  const mainObjs = ['placement', 'matching', 'repeat'].filter((n) => schemaByName[n]).map((n) => objectForm(schemaByName[n], cfg[n], base, ro));
  for (const m of mainObjs) getters.push(m.write);

  // 6. Advanced: every other schema field.
  const adv = (desc.schema || []).filter((f) => !MAIN.has(f.name)).map((f) => f.kind === 'object' ? objectForm(f, cfg[f.name], base, ro) : scalarForm(f, cfg[f.name], () => base()[f.name], ro));
  for (const a of adv) getters.push(a.write);

  const advBox = h('details', { class: 'advanced' }, h('summary', null, 'Advanced settings'),
    small('Leave a field empty to keep the ranking style\'s value (shown in grey). Fields marked "Elo only", "Glicko-2 only" or "Ladder points only" apply only to that system.'),
    adv.map((a) => a.el));

  function refreshOnly() {
    const sys = ((cfg.rating && cfg.rating.system) || (base().rating || {}).system || 'elo');
    const pts = cfg.points !== false && (isObj(cfg.points) || isObj(base().points) || base().rank_by === 'points');
    for (const node of el.querySelectorAll('[data-only]')) {
      const only = node.getAttribute('data-only');
      node.classList.toggle('not-applicable', (only === 'elo' && sys !== 'elo') || (only === 'glicko2' && sys !== 'glicko2') || (only === 'points' && !pts));
    }
    for (const node of el.querySelectorAll('input[data-preset-path]')) {
      const v = getPath(base(), node.getAttribute('data-preset-path'));
      node.placeholder = v === undefined ? '' : String(v);
    }
  }

  append(el, [
    presetCards.el,
    sub('What players see', label.el, shown.el, scaleBox),
    sub('Ranks', tierCards.el, tierEditor.el),
    sub('Titles', small('Titles reward accomplishments, hardest first. A player gets the first title whose conditions they meet.'), titles.el),
    sub('Placement, matching and repeat opponents', mainObjs.map((m) => m.el)),
    advBox,
  ]);
  if (ro) el.classList.add('readonly');
  refreshOnly();

  return {
    el,
    get() {
      const out = {};
      for (const g of getters) g(out);
      // Unknown keys of the original stay (the editor never drops what it does not show).
      for (const [k, v] of Object.entries(cfg)) if (!(k in out) && !knownKey(desc, k)) out[k] = v;
      whole.default = out;
      return whole;
    },
  };
}

function knownKey(desc, k) { return k === 'preset' || k === 'titles' || k === 'tiers' || (desc.schema || []).some((f) => f.name === k); }

function cap(s) { return s ? s.charAt(0).toUpperCase() + s.slice(1) : s; }

function setOrDel(out, k, obj) { if (obj && Object.keys(obj).length) out[k] = obj; else delete out[k]; }

function getPath(o, p) { return p.split('.').reduce((a, k) => (a && typeof a === 'object' ? a[k] : undefined), o); }

function onlyTag(f) {
  return f.only ? h('span', { class: 'only-tag' }, { elo: 'Elo only', glicko2: 'Glicko-2 only', points: 'Ladder points only' }[f.only] || f.only) : null;
}

// scalarForm renders one schema field; empty means "the preset's value".
function scalarForm(f, cur, presetVal, ro, path) {
  const p = path ? path + '.' + f.name : f.name;
  let ctl;
  if (f.kind === 'enum') {
    ctl = selectInput({ label: f.label, value: cur === undefined ? '' : cur, help: f.help, disabled: ro, options: [['', 'Same as the style']].concat((f.values || []).map((v) => [v, v])) });
    ctl.read = () => ctl.get() || undefined;
  } else if (f.kind === 'bool') {
    ctl = selectInput({ label: f.label, value: cur === undefined ? '' : String(cur), help: f.help, disabled: ro, options: [['', 'Same as the style'], ['true', 'Yes'], ['false', 'No']] });
    ctl.read = () => (ctl.get() === '' ? undefined : ctl.get() === 'true');
  } else if (f.kind === 'number' || f.kind === 'whole') {
    ctl = numberInput({ label: f.label, value: cur, min: f.min, max: f.max, whole: f.kind === 'whole', help: f.help, disabled: ro });
    ctl.input.setAttribute('data-preset-path', p);
    ctl.read = () => ctl.get();
  } else if (f.kind === 'name' || f.kind === 'key') {
    ctl = textInput({ label: f.label, value: cur, help: f.help, maxlength: 32, readonly: ro });
    ctl.input.setAttribute('data-preset-path', p);
    ctl.read = () => ctl.get() || undefined;
  } else {
    // A kind this UI does not know: keep the current value untouched.
    return { el: null, write: (out) => { if (cur !== undefined) out[f.name] = cur; } };
  }
  const el = h('div', { class: 'schema-field', 'data-only': f.only || null }, ctl.el, onlyTag(f));
  return { el, write: (out) => { const v = ctl.read(); if (v === undefined) delete out[f.name]; else out[f.name] = v; } };
}

function objectForm(f, cur, base, ro) {
  const obj = isObj(cur) ? cur : {};
  const parts = (f.fields || []).map((sf) => scalarForm(sf, obj[sf.name], null, ro, f.name));
  const el = h('fieldset', { class: 'schema-object', 'data-only': f.only || null },
    h('legend', null, f.label, onlyTag(f)), f.help ? small(f.help) : null, parts.map((x) => x.el));
  return {
    el,
    write: (out) => {
      if (cur === false) { out[f.name] = false; return; }
      const o = {};
      for (const [k, v] of Object.entries(obj)) if (!(f.fields || []).some((sf) => sf.name === k)) o[k] = v;
      for (const x of parts) x.write(o);
      setOrDel(out, f.name, o);
    },
  };
}

function tierListEditor(desc, tiers, ro) {
  const rows = h('div', { class: 'rows' });
  const by = selectInput({ label: 'Ranks follow', value: tiers.by || 'score', disabled: ro, options: [['score', 'The ranked score'], ['rating', 'The rating'], ['level', 'The level players see']] });
  const divisions = numberInput({ label: 'Divisions per rank', value: tiers.divisions || 1, min: 1, max: (desc.limits || {}).divisions || 5, whole: true, help: 'For example 3 gives Gold I, Gold II, Gold III.', disabled: ro });
  const add = (t) => {
    const name = textInput({ label: 'Name', value: t.name || '', maxlength: 32, readonly: ro });
    const key = textInput({ label: 'Key', value: t.key || '', maxlength: (desc.limits || {}).key || 24, help: 'Short id: a-z, 0-9, _', readonly: ro });
    const min = numberInput({ label: 'Starts at', value: t.min, min: 0, disabled: ro });
    const rm = h('button', { type: 'button', class: 'btn btn-small btn-danger', disabled: ro, 'aria-label': 'Remove this rank' }, 'Remove');
    const row = h('div', { class: 'row-item' }, name.el, key.el, min.el, rm);
    row.read = () => {
      const o = { ...t };
      o.name = name.get(); o.key = key.get() || name.get().toLowerCase().replace(/[^a-z0-9_]+/g, '_').slice(0, 24);
      if (min.get() === undefined) delete o.min; else o.min = min.get();
      return o;
    };
    rm.addEventListener('click', () => row.remove());
    rows.append(row);
  };
  for (const t of tiers.list || []) add(t);
  const addB = h('button', { type: 'button', class: 'btn btn-secondary btn-small', disabled: ro }, 'Add a rank');
  addB.addEventListener('click', () => add({}));
  return {
    el: h('div', { class: 'tier-editor' }, small('Lowest rank first. The lowest rank starts at 0.'), by.el, divisions.el, rows, addB),
    get() {
      const out = {};
      for (const [k, v] of Object.entries(tiers)) if (k !== 'preset') out[k] = v;
      out.by = by.get(); out.divisions = divisions.get() || 1;
      out.list = [...rows.children].map((r) => r.read()).filter((t) => t.name);
      return out;
    },
  };
}

function titlesEditor(desc, list, ro) {
  const conds = desc.title_conditions || [];
  const condNames = conds.map((c) => c.name);
  const rows = h('div', { class: 'rows' });
  const max = (desc.limits || {}).titles || 32;
  const add = (t) => {
    const name = textInput({ label: 'Title', value: t.name || '', maxlength: 32, readonly: ro });
    const keep = checkbox({ label: 'Keep it forever once earned', checked: !!t.keep, disabled: ro });
    const condBox = h('div', { class: 'conds' });
    const addCond = (k, v) => {
      const c = conds.find((x) => x.name === k) || conds[0];
      const sel = selectInput({ label: 'Condition', value: c.name, disabled: ro, options: condNames.map((n) => [n, COND_TEXT[n] || n]) });
      const val = c.kind === 'key' ? textInput({ label: 'Value', value: v, readonly: ro }) : numberInput({ label: 'Value', value: v, min: c.min, max: c.max, whole: c.kind === 'whole', disabled: ro });
      const rm = h('button', { type: 'button', class: 'btn btn-small', disabled: ro, 'aria-label': 'Remove this condition' }, 'Remove');
      const cr = h('div', { class: 'cond' }, sel.el, val.el, rm);
      cr.read = () => [sel.get(), val.get()];
      rm.addEventListener('click', () => cr.remove());
      condBox.append(cr);
    };
    for (const [k, v] of Object.entries(t)) if (condNames.includes(k)) addCond(k, v);
    const addC = h('button', { type: 'button', class: 'btn btn-small btn-secondary', disabled: ro }, 'Add a condition');
    addC.addEventListener('click', () => addCond(condNames[0], undefined));
    const rm = h('button', { type: 'button', class: 'btn btn-small btn-danger', disabled: ro, 'aria-label': 'Remove this title' }, 'Remove title');
    const row = h('div', { class: 'row-item title-item' }, name.el, condBox, h('div', { class: 'buttons' }, addC, rm), keep.el);
    row.read = () => {
      const o = {};
      for (const [k, v] of Object.entries(t)) if (!condNames.includes(k) && k !== 'name' && k !== 'keep') o[k] = v;
      o.name = name.get();
      if (keep.get()) o.keep = true;
      for (const c of condBox.children) { const [k, v] = c.read(); if (v !== undefined && v !== '') o[k] = v; }
      return o;
    };
    rm.addEventListener('click', () => row.remove());
    rows.append(row);
  };
  for (const t of list) add(t);
  const addB = h('button', { type: 'button', class: 'btn btn-secondary btn-small', disabled: ro }, 'Add a title');
  addB.addEventListener('click', () => { if (rows.children.length < max) add({ top: 10 }); });
  return { el: h('div', null, rows, addB), get: () => [...rows.children].map((r) => r.read()).filter((t) => t.name) };
}

// Ranked match rules (IKEMEN_RANKED_RULES "default"); ranges from ikemen_match_rules.lua.
const RULES = [
  { k: 'best_of', label: 'Best of (games in a set)', min: 1, max: 99, def: 3, odd: true, help: 'An odd number.' },
  { k: 'rounds', label: 'Rounds to win a game', min: 1, max: 10, def: 2 },
  { k: 'time', label: 'Round time (seconds)', min: 10, max: 999, def: 99, none: 'No time limit' },
  { k: 'life', label: 'Life (%)', min: 10, max: 300, def: 100 },
  { k: 'game_speed', label: 'Game speed', min: -9, max: 9, def: 0, help: '0 is normal.' },
  { k: 'max_draw_games', label: 'Draw games allowed', min: -1, max: 10, def: 1, help: '-1: no limit.' },
  { k: 'switch_sides', label: 'Players switch sides between games', bool: true, def: false },
  { k: 'winner_keeps_selection', label: 'The winner keeps their character', bool: true, def: false },
  { k: 'auto_guard', label: 'Auto guard', bool: true, def: false },
  { k: 'guard_break', label: 'Guard break', bool: true, def: false },
  { k: 'dizzy', label: 'Dizzy', bool: true, def: false },
  { k: 'red_life', label: 'Red life', bool: true, def: true },
];

export function rankedRulesForm(value, o = {}) {
  const whole = isObj(value) ? clone(value) : {};
  const cur = isObj(whole.default) ? whole.default : {};
  const ro = !!o.readonly;
  const ctls = RULES.map((r) => {
    const v = cur[r.k] === undefined ? r.def : cur[r.k];
    if (r.bool) { const c = checkbox({ label: r.label, checked: !!v, disabled: ro }); return { r, el: c.el, get: () => c.get() }; }
    const n = numberInput({ label: r.label, value: r.none && v === -1 ? r.def : v, min: r.min, max: r.max, whole: true, odd: r.odd, help: r.help, disabled: ro });
    let noneC = null;
    if (r.none) {
      noneC = checkbox({ label: r.none, checked: v === -1, disabled: ro, onchange: (x) => { n.input.disabled = x || ro; } });
      n.input.disabled = v === -1 || ro;
    }
    return { r, el: h('div', null, n.el, noneC ? noneC.el : null), get: () => (noneC && noneC.get() ? -1 : n.get() === undefined ? r.def : n.get()) };
  });
  const el = h('div', { class: 'rules grid2' }, ctls.map((c) => c.el));
  return {
    el,
    get() {
      const d = { ...cur };
      for (const c of ctls) d[c.r.k] = c.get();
      whole.default = d;
      return whole;
    },
  };
}

// rankingPanel: the editor, the rules and a Check button, for a server (or the embedded
// modules when the server does not exist yet).
export async function rankingPanel(serverID, ranking, rules, o = {}) {
  const desc = await api.get('/api/ranking/describe' + (serverID ? '?server=' + encodeURIComponent(serverID) : ''));
  const ed = rankingEditor(desc, ranking, o);
  const rf = rankedRulesForm(rules, o);
  const result = statusArea();
  const check = button('Check', async () => {
    const r = await api.post('/api/ranking/check', { server: serverID || '', ranking: ed.get(), ranked_rules: rf.get() });
    const lines = (r.problems || []).map((p) => ({ label: p, ok: false })).concat((r.lines || []).map((l) => ({ label: l, ok: true })));
    replace(result, (r.problems || []).length ? notice('bad', 'The server would refuse these settings. Fix the problems below.') : notice('ok', 'The server accepts these settings. This is what it will log:'), checksList(lines, { label: 'Ranking check' }));
  }, { status: result, icon: 'check' });
  const el = h('div', null,
    o.readonly ? notice('info', 'These settings come from your existing server. Change them there, then import again.') : null,
    ed.el,
    sub('Ranked match rules', small('The rules of every ranked set. Values out of range are corrected.'), rf.el),
    buttons(check), result);
  return { el, get: () => ({ ranking: ed.get(), ranked_rules: rf.get() }) };
}
