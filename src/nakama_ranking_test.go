package main

// The ranking settings (nakama/modules/ikemen_ranking.lua, IKEMEN_RANKING)
// and what the rating module (ikemen_rating.lua) does with them, run with
// gopher-lua on the stand-ins of nakama_relay_lua_test.go and
// nakama_titles_test.go: presets, merging and layers, problems and their
// fallbacks, the log lines, the Elo knobs, levels.span, the stats each
// settled set records, the pair object, titles with their conditions, kept
// and hidden titles, and the answers that carry them. The equivalence tests
// play 200 ranked sets and compare everything the players get with what
// the modules before IKEMEN_RANKING gave (testdata/ranking/*.golden).

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	lua "github.com/yuin/gopher-lua"
)

// hdbzRanking is HDBZ's setup in IKEMEN_RANKING alone (spec §4.2).
const hdbzRanking = `{"default": {"preset": "elo_upset_rule",
	"levels": {"label": "Power level", "start": 9001, "top": 1000000000},
	"titles": [{"name": "God of Destruction", "top": 10, "min_wins": 100}]}}`

// rankingLua loads the modules on a server whose runtime.env is env, with
// ranking = require("ikemen_ranking") and near(a, b).
func rankingLua(t *testing.T, env map[string]string) *relayLua {
	t.Helper()
	m := loadRatingLuaEnv(t, env)
	m.run(t, `
ranking = require("ikemen_ranking")
function near(a, b, eps) return math.abs(a - b) < (eps or 0.01) end
-- A set between a and b of game that winner wins, settled through both
-- players' claims: the second claim's answer.
local n = 0
function play(game, a, b, winner)
    n = n + 1
    local id = "set-" .. game .. "-" .. n
    ranked.create_set(id, 1, { game = game, build = "b", players = { { user_id = a, username = a }, { user_id = b, username = b } } })
    local first = decode(rpcs.ikemen_submit_result(ctx_of(a), nk.json_encode({ match_id = id, winner = winner })))
    check(first.status == "open", "first claim: %s", nk.json_encode(first))
    return decode(rpcs.ikemen_submit_result(ctx_of(b), nk.json_encode({ match_id = id, winner = winner }))), id
end
function record_of(game, user) return store["ikemen_rating/" .. game .. "/" .. user].value end
function seed(game, user, value) store["ikemen_rating/" .. game .. "/" .. user] = { value = value, version = "s" .. user } end
function note_of(user)
    local last = nil
    for _, x in ipairs(notes) do if x.user == user and x.subject == "ikemen_ranked_settled" then last = x.content end end
    return last
end
`)
	return m
}

func TestRankingBuiltIn(t *testing.T) {
	m := rankingLua(t, nil)
	m.run(t, `
local cfg = ranking.resolve(nil, "g")
check(cfg.preset == "classic_elo", "preset %s", cfg.preset)
local r = cfg.rating
check(r.system == "elo" and r.initial_rating == 1000 and r.rating_scale == 400 and r.k_factor == 32 and r.upset_loss == "elo"
    and r.provisional_sets == 0 and r.provisional_k_factor == 48 and r.floor == nil and r.max_change == nil, "rating %s", nk.json_encode(r))
check(cfg.levels.label == "Rating" and cfg.levels.start == nil and cfg.levels.span == 1000 and #cfg.titles == 0 and cfg.upset_margin == 100,
    "levels %s", nk.json_encode(cfg.levels))
local u = ranking.resolve({ env = { IKEMEN_RANKING = '{"default":{"preset":"elo_upset_rule"}}' } }, "g")
check(u.preset == "elo_upset_rule" and u.rating.upset_loss == "regular" and u.rating.k_factor == 32, "elo_upset_rule %s", nk.json_encode(u.rating))
local problems, lines = ranking.check({}, true)
check(#problems == 0 and #lines == 1, "problems %s", nk.json_encode(problems))
check(lines[1] == 'default: classic Elo (start 1000, K 32, scale 400); levels: the ratings, labelled "Rating"; no titles (IKEMEN_RANKING is not set)', "line %s", lines[1])
-- The flat config of older callers.
check(rating.DEFAULTS.k_factor == 32 and rating.DEFAULTS.upset_loss == "elo" and rating.DEFAULTS.initial_rating == 1000, "DEFAULTS")
`)
	if m.logged("logger_info", `ikemen ranking: default: classic Elo (start 1000, K 32, scale 400); levels: the ratings, labelled "Rating"; no titles (IKEMEN_RANKING is not set)`) != 1 {
		t.Fatalf("logs %q", m.logs)
	}
}

// The merge rules: a game entry without a preset starts from the finished
// default, one with a preset from that preset alone; objects merge field
// by field; titles replace whole; start and top go together.
func TestRankingMerge(t *testing.T) {
	m := rankingLua(t, map[string]string{"IKEMEN_RANKING": `{
		"default": {"preset": "elo_upset_rule", "rating": {"k_factor": 24}, "levels": {"label": "Power level", "start": 9001, "top": 1000000000},
		            "titles": [{"name": "Champion", "top": 1}]},
		"games": {
			"inherit": {"rating": {"initial_rating": 1500}, "levels": {"label": "Rank"}},
			"own": {"preset": "classic_elo", "rating": {"rating_scale": 800}},
			"none": {"titles": []},
			"plain": {"levels": {"start": 100, "top": 10000, "span": 500}, "titles": [{"name": "Veteran", "min_sets": 50}]}}}`})
	m.run(t, `
local function cfg(game) return ranking.resolve(ctx_of("x"), game) end
local d = cfg("anything")
check(d.rating.upset_loss == "regular" and d.rating.k_factor == 24 and d.levels.label == "Power level" and d.levels.start == 9001
    and #d.titles == 1 and d.titles[1].key == "champion", "default %s", nk.json_encode(d.rating))
local i = cfg("inherit")
check(i.rating.upset_loss == "regular" and i.rating.k_factor == 24 and i.rating.initial_rating == 1500
    and i.levels.label == "Rank" and i.levels.start == 9001 and i.levels.top == 1000000000 and #i.titles == 1, "inherit %s %s", nk.json_encode(i.rating), nk.json_encode(i.levels))
check(i.sources["rating.k_factor"] == "IKEMEN_RANKING's default" and i.sources["rating.initial_rating"] == 'IKEMEN_RANKING\'s games["inherit"]'
    and i.sources["rating.rating_scale"] == "the preset elo_upset_rule", "sources %s", nk.json_encode(i.sources))
local o = cfg("own")
check(o.preset == "classic_elo" and o.rating.upset_loss == "elo" and o.rating.k_factor == 32 and o.rating.rating_scale == 800
    and o.levels.label == "Rating" and o.levels.start == nil and #o.titles == 0, "own preset restarts: %s", nk.json_encode(o.rating))
check(#cfg("none").titles == 0 and cfg("none").levels.start == 9001, "titles [] gives none")
local p = cfg("plain")
check(p.levels.start == 100 and p.levels.top == 10000 and p.levels.span == 500 and #p.titles == 1 and p.titles[1].name == "Veteran", "plain")
-- The default itself (game nil or "").
check(ranking.resolve(ctx_of("x"), nil).rating.k_factor == 24 and ranking.resolve(ctx_of("x"), "").rating.k_factor == 24, "default")
-- The server's settings are made once, when the modules load, and only
-- read after (Nakama shares the modules' tables between its runtimes): the
-- same tables every time, and a game the settings do not name has the
-- default's.
check(ranking.resolve(ctx_of("x"), "inherit") == ranking.resolve(ctx_of("y"), "inherit"), "made once")
check(ranking.resolve(ctx_of("x"), "unnamed") == ranking.resolve(ctx_of("x"), nil), "an unnamed game has the default's")
-- Another runtime.env (a test's, the offline check's) is made afresh.
local other = { env = { IKEMEN_RANKING = '{"default":{"rating":{"k_factor":10}}}' } }
check(ranking.resolve(other, "inherit").rating.k_factor == 10 and ranking.resolve(other, "inherit") ~= ranking.resolve(other, "inherit"), "afresh")
`)
	if m.logged("logger_warn", "") != 0 {
		t.Fatalf("warnings %q", m.logs)
	}
	for _, want := range []string{
		`ikemen ranking: default: Elo with the upset rule (the favourite loses at most K / 2; start 1000, K 24, scale 400); levels: Power level 9,001 at rating 1000 to 1,000,000,000 at 2000; titles: "Champion" (top 1)`,
		`ikemen ranking: game "inherit": Elo with the upset rule (the favourite loses at most K / 2; start 1500, K 24, scale 400); levels: Rank 9,001 at rating 1500 to 1,000,000,000 at 2500; titles: "Champion" (top 1)`,
		`ikemen ranking: game "none": Elo with the upset rule (the favourite loses at most K / 2; start 1000, K 24, scale 400); levels: Power level 9,001 at rating 1000 to 1,000,000,000 at 2000; no titles`,
		`ikemen ranking: game "own": classic Elo (start 1000, K 32, scale 800); levels: the ratings, labelled "Rating"; no titles`,
		`ikemen ranking: game "plain": Elo with the upset rule (the favourite loses at most K / 2; start 1000, K 24, scale 400); levels: Power level 100 at rating 1000 to 10,000 at 1500; titles: "Veteran" (50 sets)`,
	} {
		if m.logged("logger_info", want) != 1 {
			t.Errorf("no line %q: %q", want, m.logs)
		}
	}
}

// The older layers: GAME_CONFIG and IKEMEN_LEVELS, under IKEMEN_RANKING.
// HDBZ's IKEMEN_LEVELS with the preset elo_upset_rule is the same config as
// spec §4.2 in IKEMEN_RANKING alone; a value that IKEMEN_RANKING overrides
// with another is named in a warning, an equal one is not.
func TestRankingLegacyLayers(t *testing.T) {
	legacy := rankingLua(t, map[string]string{"IKEMEN_LEVELS": hdbzLevelsWithTitles, "IKEMEN_RANKING": `{"default":{"preset":"elo_upset_rule"}}`})
	pure := rankingLua(t, map[string]string{"IKEMEN_RANKING": hdbzRanking})
	same := rankingLua(t, map[string]string{"IKEMEN_LEVELS": hdbzLevelsWithTitles, "IKEMEN_RANKING": hdbzRanking})
	differ := rankingLua(t, map[string]string{"IKEMEN_LEVELS": hdbzLevelsWithTitles, "IKEMEN_RANKING": `{"default":{"levels":{"label":"Ki"},"titles":[{"name":"Champion","top":1}]}}`})
	const dump = `
local c = ranking.resolve(ctx_of("x"), "hdbz")
dumped = nk.json_encode({ rating = c.rating, levels = c.levels, titles = c.titles, upset_margin = c.upset_margin })
`
	var out []string
	for _, m := range []*relayLua{legacy, pure, same} {
		m.run(t, dump)
		out = append(out, m.l.GetGlobal("dumped").String())
	}
	if out[0] != out[1] || out[1] != out[2] {
		t.Fatalf("configs differ:\n%s\n%s\n%s", out[0], out[1], out[2])
	}
	for _, m := range []*relayLua{legacy, pure, same} {
		if m.logged("logger_warn", "") != 0 {
			t.Errorf("warnings %q", m.logs)
		}
		if m.logged("logger_info", `ikemen ranking: default: Elo with the upset rule (the favourite loses at most K / 2; start 1000, K 32, scale 400); levels: Power level 9,001 at rating 1000 to 1,000,000,000 at 2000; titles: "God of Destruction" (top 10 and 100 wins)`) != 1 {
			t.Errorf("logs %q", m.logs)
		}
	}
	differ.run(t, dump)
	if differ.logged("logger_warn", `ikemen ranking: default: IKEMEN_LEVELS is overridden: IKEMEN_RANKING sets levels.label "Ki" vs "Power level"; titles ["Champion"] vs ["God of Destruction"]`) != 1 {
		t.Errorf("logs %q", differ.logs)
	}
	// GAME_CONFIG still applies, under IKEMEN_RANKING.
	legacy.run(t, `
rating.GAME_CONFIG.coded = { k_factor = 20, initial_rating = 1200, bogus = 1, floor = "x" }
local c = ranking.resolve(ctx_of("x"), "coded")
check(c.rating.k_factor == 20 and c.rating.initial_rating == 1200 and c.rating.upset_loss == "regular" and c.rating.floor == nil, "GAME_CONFIG %s", nk.json_encode(c.rating))
check(c.sources["rating.k_factor"] == "GAME_CONFIG", "source")
local problems = ranking.check(ctx_of("x").env, false)
local found = false
for _, p in ipairs(problems) do if p == 'game "coded": GAME_CONFIG["coded"].floor: "x" is not a number; left out' then found = true end end
check(found, "GAME_CONFIG problem: %s", nk.json_encode(problems))
`)
}

// Problems: each is logged, with the fallback, and the rest still counts.
func TestRankingProblems(t *testing.T) {
	many := make([]string, 33)
	for i := range many {
		many[i] = `{"name": "T` + strings.Repeat("x", i%3) + `", "min_sets": 1, "key": "t` + string(rune('a'+i%26)) + string(rune('a'+i/26)) + `"}`
	}
	m := rankingLua(t, map[string]string{"IKEMEN_RANKING": `{
		"default": {"ratng": {}, "preset": "glicko9", "rating": {"k_factor": 24, "k_facter": 3, "floor": 1500, "system": "glicko3", "provisional_sets": 2.5},
		            "levels": {"label": "", "start": 5}, "upset_margin": -1,
		            "titles": [{"name": "Kept top", "top": 3, "keep": true},
		                       {"name": "Rate", "min_win_rate": 60},
		                       {"name": "Typo", "min_wns": 100},
		                       {"name": "Nothing"},
		                       {"name": "Good", "min_wins": 5, "keep": true, "hidden": true, "description": "Five wins"},
		                       {"name": "Good!", "min_wins": 6},
		                       {"name": "Bad key", "key": "Bad Key", "min_wins": 1},
		                       {"name": "Long description", "min_wins": 1, "description": "` + strings.Repeat("d", 97) + `"},
		                       {"name": "Streak kept", "min_streak": 3, "keep": true},
		                       {"name": "Text", "min_wins": "5"}]},
		"games": {"g": {"rating": {"k_factor": 500}}, "h": {"titles": [` + strings.Join(many, ",") + `]}, "i": {"titles": {"name": "x"}}, "j": 5}}`})
	m.run(t, `
local d = ranking.resolve(ctx_of("x"), nil)
check(d.preset == "classic_elo" and d.rating.k_factor == 24 and d.rating.floor == nil and d.rating.system == "elo" and d.rating.provisional_sets == 0, "default %s", nk.json_encode(d.rating))
check(d.levels.label == "Rating" and d.levels.start == nil and d.upset_margin == 100, "levels")
check(#d.titles == 1 and d.titles[1].name == "Good" and d.titles[1].keep and d.titles[1].hidden and d.titles[1].description == "Five wins", "titles %s", nk.json_encode(d.titles))
check(ranking.resolve(ctx_of("x"), "g").rating.k_factor == 24, "g falls back to default's 24")
local h, i = ranking.resolve(ctx_of("x"), "h"), ranking.resolve(ctx_of("x"), "i")
check(#h.titles == 1 and h.titles[1].name == "Good" and #i.titles == 1 and i.titles[1].name == "Good", "too many titles, or not a list: the default's")
`)
	for _, want := range []string{
		`IKEMEN_RANKING: default.ratng: unknown field (did you mean rating?); left out`,
		`IKEMEN_RANKING: default.preset: "glicko9" is not one of classic_elo, elo_upset_rule, glicko2, ladder_points; using "classic_elo" (from the preset classic_elo)`,
		`IKEMEN_RANKING: default.rating.k_facter: unknown field (did you mean k_factor?); left out`,
		`IKEMEN_RANKING: default.rating.system: "glicko3" is not one of elo, glicko2; using "elo" (from the preset classic_elo)`,
		`IKEMEN_RANKING: default.rating.provisional_sets: 2.5 is not a whole number; using 0 (from the preset classic_elo)`,
		`IKEMEN_RANKING: default.levels.label: "" must be text of 1 to 32 characters, none of them a control character; using "Rating" (from the preset classic_elo)`,
		`IKEMEN_RANKING: default.levels: start and top go together, as numbers, top more than start; both left out (levels are the ratings, from the preset classic_elo)`,
		`IKEMEN_RANKING: default.upset_margin: -1 is less than 0; using 100 (from the preset classic_elo)`,
		`IKEMEN_RANKING: default.titles[1] ("Kept top"): a kept title cannot use top, which can stop holding; that title is left out`,
		`IKEMEN_RANKING: default.titles[2] ("Rate"): min_win_rate needs min_sets of at least 1; that title is left out`,
		`IKEMEN_RANKING: default.titles[3] ("Typo"): min_wns: unknown field (did you mean min_wins?); that title is left out`,
		`IKEMEN_RANKING: default.titles[4] ("Nothing"): it needs at least one condition (top, min_wins, min_sets, ...); that title is left out`,
		`IKEMEN_RANKING: default.titles[6] ("Good!"): key "good" is already the key of another title; that title is left out`,
		`IKEMEN_RANKING: default.titles[7] ("Bad key"): key "Bad Key" must be 1 to 24 of a-z, 0-9 and _; that title is left out`,
		`IKEMEN_RANKING: default.titles[8] ("Long description"): description must have 1 to 96 characters, none of them a control character; that title is left out`,
		`IKEMEN_RANKING: default.titles[9] ("Streak kept"): a kept title cannot use min_streak, which can stop holding; that title is left out`,
		`IKEMEN_RANKING: default.titles[10] ("Text"): min_wins: "5" is not a number; that title is left out`,
		`IKEMEN_RANKING: games["g"].rating.k_factor: 500 is more than 200; using 24 (from IKEMEN_RANKING's default)`,
		`IKEMEN_RANKING: games["h"].titles: has 33 titles, at most 32; left out (using ["Good"], from IKEMEN_RANKING's default)`,
		`IKEMEN_RANKING: games["i"].titles: must be a list; left out (using ["Good"], from IKEMEN_RANKING's default)`,
		`IKEMEN_RANKING: games["j"]: 5 is not an object; left out`,
		`ikemen ranking: default: rating.floor 1500 is more than initial_rating 1000; no floor`,
	} {
		if m.logged("logger_warn", want) != 1 {
			t.Errorf("no warning %q", want)
		}
	}
	if t.Failed() {
		t.Logf("logs:\n%s", strings.Join(m.logs, "\n"))
	}
}

// Titles that are not a list fall back to IKEMEN_LEVELS' titles, and the
// fields of an entry at the top, or default and games in an entry, say
// where they go.
func TestRankingMisplacedFields(t *testing.T) {
	m := rankingLua(t, map[string]string{"IKEMEN_LEVELS": hdbzLevelsWithTitles, "IKEMEN_RANKING": `{
		"preset": "elo_upset_rule", "default": {"preset": "elo_upset_rule", "titles": {"name": "x"}, "games": {}, "defualt": {}}}`})
	m.run(t, `
local d = ranking.resolve(ctx_of("x"), nil)
check(d.preset == "elo_upset_rule" and #d.titles == 1 and d.titles[1].name == "God of Destruction", "default %s", nk.json_encode(d.titles))
`)
	for _, want := range []string{
		`IKEMEN_RANKING: preset: this is a field of an entry: put it under "default" ({"default": {...}}); left out`,
		`IKEMEN_RANKING: default.titles: must be a list; left out (using ["God of Destruction"], from IKEMEN_LEVELS)`,
		`IKEMEN_RANKING: default.games: default and games go at the top of IKEMEN_RANKING, not in an entry; left out`,
		`IKEMEN_RANKING: default.defualt: unknown field (did you mean default?); left out`,
	} {
		if m.logged("logger_warn", want) != 1 {
			t.Errorf("no warning %q", want)
		}
	}
	if m.logged("logger_warn", "IKEMEN_LEVELS is overridden") != 0 {
		t.Errorf("an invalid titles value overrides IKEMEN_LEVELS")
	}
	if t.Failed() {
		t.Logf("logs:\n%s", strings.Join(m.logs, "\n"))
	}
}

// The log lines of HDBZ's setup and of a tuned Elo with accomplishment
// titles.
func TestRankingSummaryLines(t *testing.T) {
	m := rankingLua(t, map[string]string{"IKEMEN_RANKING": `{"default": {"preset": "classic_elo",
		"rating": {"k_factor": 40, "initial_rating": 1500, "provisional_sets": 10, "provisional_k_factor": 64, "floor": 1200, "max_change": 50},
		"levels": {"label": "Score"}, "upset_margin": 150,
		"titles": [{"name": "Unstoppable", "min_best_streak": 10, "keep": true},
		           {"name": "Giant Slayer", "min_best_upset": 300, "keep": true, "hidden": true},
		           {"name": "Veteran", "min_sets": 200, "min_opponents": 25},
		           {"name": "Contender", "top": 50, "min_win_rate": 60, "min_sets": 30},
		           {"name": "Regular", "min_sets": 30, "max_idle_days": 14},
		           {"name": "On fire", "min_streak": 5, "min_upsets": 3, "min_level": 1600, "min_peak_level": 1700}]},
		"games": {"hdbz": ` + strings.TrimPrefix(strings.TrimSuffix(hdbzRanking, "}"), `{"default": `) + `}}`})
	_ = m
	for _, want := range []string{
		`ikemen ranking: default: classic Elo (start 1500, K 40, scale 400, K 64 for a player's first 10 sets, floor 1200, at most 50 a set); levels: the ratings, labelled "Score"; titles: "Unstoppable" (a best streak of 10, kept), "Giant Slayer" (an upset of 300, kept, hidden), "Veteran" (200 sets and 25 opponents), "Contender" (top 50 and 30 sets and a 60% win rate), "Regular" (30 sets and a set within 14 days), "On fire" (level 1,600 and peak level 1,700 and a streak of 5 and 3 upset wins); upset wins from 150 apart`,
		`ikemen ranking: game "hdbz": Elo with the upset rule (the favourite loses at most K / 2; start 1000, K 32, scale 400); levels: Power level 9,001 at rating 1000 to 1,000,000,000 at 2000; titles: "God of Destruction" (top 10 and 100 wins)`,
	} {
		if m.logged("logger_info", want) != 1 {
			t.Errorf("no line %q:\n%s", want, strings.Join(m.logs, "\n"))
		}
	}
}

// Elo: with the classic settings, elo_changes is the old rating_changes
// exactly (==, 10,000 random pairs, both rules); provisional K per player;
// the floor; max_change.
func TestRankingElo(t *testing.T) {
	m := rankingLua(t, nil)
	m.run(t, `
-- The rating_changes of the modules before IKEMEN_RANKING.
local function old_changes(cfg, w, l)
    local k = cfg.k_factor
    local expected_w = 1 / (1 + math.pow(10, (l - w) / cfg.rating_scale))
    local gain = k * (1 - expected_w)
    local loss = gain
    if w < l and cfg.upset_loss == "regular" then
        loss = math.min(loss, k / 2)
    end
    return gain, loss
end
local s = 7
local function rnd() s = (s * 16807) % 2147483647; return s / 2147483647 end
for _, preset in ipairs({ "classic_elo", "elo_upset_rule" }) do
    local r = ranking.PRESETS[preset].rating
    for i = 1, 10000 do
        local w, l = rnd() * 3000, rnd() * 3000
        local g1, l1 = old_changes(r, w, l)
        local g2, l2 = ranking.elo_changes(r, w, l, math.floor(rnd() * 50), math.floor(rnd() * 50))
        check(g1 == g2 and l1 == l2, "%s %.17g %.17g: %.17g/%.17g vs %.17g/%.17g", preset, w, l, g1, l1, g2, l2)
        check(ranking.after_loss(r, l, l1) == l - l1, "no floor")
        local fg, fl = rating.rating_changes(r, w, l)
        check(fg == g1 and fl == l1, "rating_changes")
    end
end
local base = ranking.PRESETS.classic_elo.rating
local function with(t) local r = {} for k, v in pairs(base) do r[k] = v end for k, v in pairs(t) do r[k] = v end return r end
-- Equal players: 16 each way.
local g, l = ranking.elo_changes(base, 1000, 1000, 0, 0)
check(g == 16 and l == 16, "equal %s %s", g, l)
-- Provisional K for a player's first sets, per player.
local p = with({ provisional_sets = 10, provisional_k_factor = 48 })
g, l = ranking.elo_changes(p, 1000, 1000, 3, 12)
check(g == 24 and l == 16, "provisional winner: %s %s", g, l)
g, l = ranking.elo_changes(p, 1000, 1000, 10, 9)
check(g == 16 and l == 24, "provisional loser: %s %s", g, l)
-- The upset rule with provisional K: K / 2 of the loser's K.
local pu = with({ provisional_sets = 10, provisional_k_factor = 48, upset_loss = "regular" })
g, l = ranking.elo_changes(pu, 1000, 1600, 20, 2)
check(near(g, 31.02) and l == 24, "provisional upset: %s %s", g, l)
-- max_change caps both.
g, l = ranking.elo_changes(with({ max_change = 20 }), 1000, 1600, 0, 0)
check(g == 20 and l == 20, "max_change: %s %s", g, l)
-- The floor: a loss stops there; a rating below it does not drop, and is
-- not raised.
local f = with({ floor = 900 })
check(ranking.after_loss(f, 910, 16) == 900, "floor stops")
check(ranking.after_loss(f, 950, 16) == 934, "above the floor")
check(ranking.after_loss(f, 880, 16) == 880, "below the floor already")
-- Settled through the claims: a K 40 server, floor 990.
`)
	tuned := rankingLua(t, map[string]string{"IKEMEN_RANKING": `{"default": {"rating": {"k_factor": 40, "floor": 990, "provisional_sets": 1, "provisional_k_factor": 60}}}`})
	tuned.run(t, `
-- b's answer (the loser claims second): provisional K 60 both ways, and
-- b stops at the floor.
local b = play("g", "a", "b", "a")
check(b.rating == 990 and b.opponent_rating == 1030, "first set: %s", nk.json_encode(b))
-- The second set uses K 40 for both (each has played one set): a 1030
-- beats b 990 and gains 40 * (1 - expected); b stays at the floor.
b = play("g", "a", "b", "a")
check(b.rating == 990 and near(b.opponent_rating, 1030 + 40 * (1 - 1 / (1 + math.pow(10, -40 / 400)))), "second set: %s", nk.json_encode(b))
`)
}

// levels.span and the initial rating: the level formula measures from the
// initial rating over span. HDBZ: 1016 is 10,840 and 984 is 7,474.
func TestRankingLevelsSpan(t *testing.T) {
	m := rankingLua(t, map[string]string{"IKEMEN_RANKING": `{"default": {"levels": {"label": "Power level", "start": 9001, "top": 1000000000}},
		"games": {"half": {"levels": {"span": 500}}, "shifted": {"rating": {"initial_rating": 1500}}, "plain": {"preset": "classic_elo", "rating": {"initial_rating": 1500}}}}`})
	m.run(t, `
local function lv(game, r) return ranking.level_of(ranking.resolve(ctx_of("x"), game), r) end
check(lv("hdbz", 1000) == 9001 and lv("hdbz", 1016) == 10840 and lv("hdbz", 984) == 7474 and lv("hdbz", 2000) == 1000000000, "hdbz")
check(lv("half", 1500) == 1000000000 and lv("half", 1008) == 10840 and lv("half", 1000) == 9001, "span 500")
check(lv("shifted", 1500) == 9001 and lv("shifted", 1516) == 10840 and lv("shifted", 2500) == 1000000000, "initial 1500")
check(lv("plain", 1500) == 1000 and lv("plain", 1516) == 1016, "plain levels measure from the initial rating: %s", lv("plain", 1500))
-- A new player on the shifted game: rating 1500, level 9,001.
local a = decode(rpcs.ikemen_get_rating(ctx_of("new"), '{"game":"shifted"}'))
check(a.rating == 1500 and a.level == 9001 and a.level_text == "9,001", "get_rating %s", nk.json_encode(a))
`)
}

// The stats each settled set records, the pair object, and read_rating
// keeping fields it does not know.
func TestRankingStatsAndPairs(t *testing.T) {
	m := rankingLua(t, map[string]string{"IKEMEN_RANKING": `{"default": {"upset_margin": 100}}`})
	m.run(t, `
seed("g", "a", { rating = 1000, wins = 0, losses = 0, games = 0, future_field = "kept" })
seed("g", "b", { rating = 1200, wins = 0, losses = 0, games = 0 })
seed("g", "c", { rating = 1050, wins = 0, losses = 0, games = 0 })
-- a (1000) beats b (1200): an upset of 200, past the margin.
play("g", "a", "b", "a")
local a, b = record_of("g", "a"), record_of("g", "b")
check(a.future_field == "kept", "unknown fields are kept")
check(a.v == 2 and a.streak == 1 and a.best_streak == 1 and a.upset_wins == 1 and a.best_upset == 200 and a.opponents == 1, "a %s", nk.json_encode(a))
check(b.streak == -1 and b.best_streak == 0 and b.upset_wins == 0 and b.opponents == 1, "b %s", nk.json_encode(b))
check(near(a.peak, a.rating) and a.peak_rating == a.rating and b.peak == 1200 and b.peak_rating == 1200, "peaks")
check(a.first_set ~= nil and a.last_set == a.first_set, "times")
local pair = rating.read_pair("g", "a", "b")
check(pair.sets == 1 and pair.window_sets == 1 and pair.players[1] == "a" and pair.players[2] == "b" and pair.game == "g", "pair %s", nk.json_encode(pair))
local pair2, version2 = rating.read_pair("g", "b", "a")
check(pair2.sets == 1 and version2 ~= "*", "the same pair either way round: %s %s", nk.json_encode(pair2), tostring(version2))
-- a beats b again: streak 2, the pair counts 2, opponents stay 1.
play("g", "b", "a", "a")
a = record_of("g", "a")
check(a.streak == 2 and a.best_streak == 2 and a.opponents == 1, "again %s", nk.json_encode(a))
check(rating.read_pair("g", "a", "b").sets == 2 and rating.read_pair("g", "a", "b").window_sets == 2, "pair 2")
-- c (1050) beats a (about 1040): a gap under 100 is no upset win, but the
-- best upset counts any gap; a's streak breaks; both have a new opponent.
local ra = record_of("g", "a").rating
play("g", "a", "c", "c")
a, c = record_of("g", "a"), record_of("g", "c")
check(a.streak == -1 and a.best_streak == 2 and a.opponents == 2 and c.opponents == 1, "c beat a: %s %s", nk.json_encode(a), nk.json_encode(c))
if ra > 1050 then
    check(c.upset_wins == 0 and near(c.best_upset, ra - 1050), "a small upset: %s", nk.json_encode(c))
end
-- The window: a set more than 24 hours after the window's start starts a
-- new one.
local key = nil
for k, o in pairs(store) do if k:find("^ikemen_rating_pairs/") and o.value.players[2] == "b" then key = k end end
store[key].value.window_start = store[key].value.window_start - 25 * 3600
play("g", "a", "b", "b")
pair = rating.read_pair("g", "a", "b")
check(pair.sets == 3 and pair.window_sets == 1, "new window: %s", nk.json_encode(pair))
-- A loss streak keeps counting; a record from before the stats gets its
-- defaults (peak: its rating then).
seed("g", "old", { rating = 1100, wins = 5, losses = 5, games = 10 })
play("g", "old", "b", "b")
local o = record_of("g", "old")
check(o.streak == -1 and o.peak == 1100 and o.peak_rating == 1100 and o.opponents == 1 and o.wins == 5 and o.games == 11, "old record: %s", nk.json_encode(o))
-- The pair object is system-owned and unreadable by players.
for k, obj in pairs(store) do
    if k:find("^ikemen_rating_pairs/") then check(k:sub(-1) == "/", "system-owned: %s", k) end
end
`)
}

// Titles: each condition alone, AND, first held shown, kept titles by key
// (surviving a rename), hidden titles held as usual, a win rate with no
// sets.
func TestRankingTitles(t *testing.T) {
	m := rankingLua(t, nil)
	m.run(t, `
local cfg = { rating = ranking.PRESETS.classic_elo.rating, levels = { label = "Rating", span = 1000 } }
local function rec(t) local r = { rating = 1000, wins = 0, losses = 0, games = 0 } for k, v in pairs(t) do r[k] = v end return r end
local now = 2000000000
local function met(title, record, rank)
    return ranking.title_met(title, ranking.facts(cfg, record, rank, now))
end
local cases = {
    { { top = 10 }, rec({}), 10, true }, { { top = 10 }, rec({}), 11, false }, { { top = 10 }, rec({}), nil, false },
    { { min_wins = 100 }, rec({ wins = 100 }), nil, true }, { { min_wins = 100 }, rec({ wins = 99 }), nil, false },
    { { min_sets = 5 }, rec({ games = 5 }), nil, true }, { { min_sets = 5 }, rec({ games = 4 }), nil, false },
    { { min_level = 1100 }, rec({ rating = 1099.6 }), nil, true }, { { min_level = 1100 }, rec({ rating = 1099.4 }), nil, false },
    { { min_peak_level = 1200 }, rec({ peak = 1200 }), nil, true }, { { min_peak_level = 1200 }, rec({ peak = 1150 }), nil, false },
    { { min_streak = 3 }, rec({ streak = 3 }), nil, true }, { { min_streak = 3 }, rec({ streak = -5 }), nil, false },
    { { min_best_streak = 10 }, rec({ best_streak = 10 }), nil, true }, { { min_best_streak = 10 }, rec({ best_streak = 9 }), nil, false },
    { { min_upsets = 2 }, rec({ upset_wins = 2 }), nil, true }, { { min_upsets = 2 }, rec({ upset_wins = 1 }), nil, false },
    { { min_best_upset = 300 }, rec({ best_upset = 300 }), nil, true }, { { min_best_upset = 300 }, rec({ best_upset = 299.9 }), nil, false },
    { { min_opponents = 25 }, rec({ opponents = 25 }), nil, true }, { { min_opponents = 25 }, rec({ opponents = 24 }), nil, false },
    { { min_win_rate = 60, min_sets = 1 }, rec({ wins = 3, games = 5 }), nil, true }, { { min_win_rate = 60, min_sets = 1 }, rec({ wins = 2, games = 5 }), nil, false },
    { { min_win_rate = 0, min_sets = 0 }, rec({}), nil, false },
    { { max_idle_days = 14 }, rec({ last_set = now - 14 * 86400 }), nil, true }, { { max_idle_days = 14 }, rec({ last_set = now - 14 * 86400 - 1 }), nil, false },
    { { max_idle_days = 14 }, rec({}), nil, false },
    { { top = 10, min_wins = 100 }, rec({ wins = 100 }), 10, true }, { { top = 10, min_wins = 100 }, rec({ wins = 100 }), 11, false },
    { { top = 10, min_wins = 100 }, rec({ wins = 99 }), 1, false },
}
for i, c in ipairs(cases) do
    check(met(c[1], c[2], c[3]) == c[4], "case %d: %s %s rank %s", i, nk.json_encode(c[1]), nk.json_encode(c[2]), tostring(c[3]))
end
-- The first held title is shown; kept titles are held from earned, by key.
cfg.titles = {
    { key = "champ", name = "Champion", top = 1 },
    { key = "slayer", name = "Giant Slayer", min_best_upset = 300, keep = true },
    { key = "vet", name = "Veteran", min_sets = 10, hidden = true },
}
cfg.keep_titles = true
local r = rec({ games = 12, best_upset = 10, earned = { "slayer" } })
local held = ranking.titles_held(cfg, ranking.facts(cfg, r, 2, now))
check(#held == 2 and held[1].name == "Giant Slayer" and held[2].name == "Veteran", "held %s", nk.json_encode(held))
held = ranking.titles_held(cfg, ranking.facts(cfg, r, 1, now))
check(held[1].name == "Champion", "first in list order")
-- earn_kept adds keys once and returns the names.
local r2 = rec({ best_upset = 400 })
local names = ranking.earn_kept(cfg, r2, now)
check(#names == 1 and names[1] == "Giant Slayer" and r2.earned[1] == "slayer", "earned %s", nk.json_encode(r2))
check(#ranking.earn_kept(cfg, r2, now) == 0 and #r2.earned == 1, "once")
-- A rename keeps the key: still held.
cfg.titles[2] = { key = "slayer", name = "Titan Slayer", min_best_upset = 500, keep = true }
held = ranking.titles_held(cfg, ranking.facts(cfg, r2, nil, now))
check(held[1].name == "Titan Slayer", "renamed: %s", nk.json_encode(held))
-- A title no longer configured is not held.
cfg.titles = { { key = "champ", name = "Champion", top = 1 } }
check(#ranking.titles_held(cfg, ranking.facts(cfg, r2, nil, now)) == 0, "gone")
check(ranking.title_key("God of Destruction") == "god_of_destruction" and ranking.title_key("  Super-Saiyan 3!! ") == "super_saiyan_3"
    and ranking.title_key("abcdefghijklmnopqrstuvwxyz0123") == "abcdefghijklmnopqrstuvwx", "keys")
`)
}

// The answers: ikemen_get_rating's stats, titles_held, system and rank_by;
// kept titles earned in a set (the notification, the claim's result, the
// set's record); the leaderboard's metadata (version 2) and titles from it;
// get_rating storing kept titles configured after they were met.
func TestRankingAnswers(t *testing.T) {
	m := rankingLua(t, map[string]string{"IKEMEN_RANKING": `{"default": {"preset": "elo_upset_rule",
		"titles": [{"name": "Champion", "top": 2, "min_wins": 2},
		           {"name": "First Blood", "min_wins": 1, "keep": true},
		           {"name": "Giant Slayer", "min_best_upset": 100, "keep": true},
		           {"name": "Secret", "min_opponents": 2, "hidden": true}]}}`})
	m.run(t, `
seed("g", "a", { rating = 1000, wins = 0, losses = 0, games = 0 })
seed("g", "b", { rating = 1200, wins = 0, losses = 0, games = 0 })
local answer, id = play("g", "a", "b", "a")
-- b claimed second (the loser): its result has no titles earned.
check(answer.result.titles_earned == nil and answer.title == nil, "b's answer %s", nk.json_encode(answer))
local na = note_of("a")
check(#na.titles_earned == 2 and na.titles_earned[1] == "First Blood" and na.titles_earned[2] == "Giant Slayer" and na.title == "First Blood", "a's notification %s", nk.json_encode(na))
check(note_of("b").titles_earned == nil, "b's notification")
local set = store["ikemen_ranked_sets/" .. id .. "/"].value
check(set.results.a.titles_earned[1] == "First Blood" and set.results.b.titles_earned == nil, "set record")
-- a's claim sent again: the result keeps the titles earned.
local again = decode(rpcs.ikemen_submit_result(ctx_of("a"), nk.json_encode({ match_id = id, winner = "a" })))
check(again.result.titles_earned[2] == "Giant Slayer" and again.title == "First Blood", "again %s", nk.json_encode(again))
-- get_rating: stats and titles_held (list order).
local r = decode(rpcs.ikemen_get_rating(ctx_of("a"), '{"game":"g"}'))
check(r.system == "elo" and r.rank_by == "rating" and #r.titles_held == 2 and r.titles_held[1] == "First Blood" and r.titles_held[2] == "Giant Slayer", "a %s", nk.json_encode(r))
check(r.stats.streak == 1 and r.stats.best_streak == 1 and r.stats.upset_wins == 1 and r.stats.best_upset == 200 and r.stats.opponents == 1
    and r.stats.peak_level == r.level and r.stats.peak_level_text == r.level_text and r.stats.last_set ~= nil, "stats %s", nk.json_encode(r.stats))
local rb = rpcs.ikemen_get_rating(ctx_of("b"), '{"game":"g"}')
check(rb:find('"titles_held":[]', 1, true) ~= nil, "an empty list: %s", rb)
local fresh = decode(rpcs.ikemen_get_rating(ctx_of("new"), '{"game":"g"}'))
check(fresh.stats.streak == 0 and fresh.stats.peak_level == 1000 and fresh.stats.last_set == nil and fresh.games == 0, "new player %s", nk.json_encode(fresh))
-- The leaderboard's metadata, version 2, and the titles of its rows.
local e = board.entries.a.metadata
check(e.v == 2 and e.streak == 1 and e.upset_wins == 1 and e.earned[1] == "first_blood" and e.games == 1 and e.last_set ~= nil, "metadata %s", nk.json_encode(e))
play("g", "a", "b", "a")
local lb = decode(rpcs.ikemen_leaderboard(ctx_of("b"), '{"game":"g"}'))
-- b (still rated higher: the upset rule) ranks 1 without a win; a, rank
-- 2 with 2 wins, is Champion, worked out from the entry's metadata.
check(lb.records[1].user_id == "b" and lb.records[1].title == nil and lb.records[2].user_id == "a" and lb.records[2].title == "Champion"
    and lb.mine.user_id == "b" and lb.mine.title == nil, "leaderboard %s", nk.json_encode(lb))
-- Hidden titles are held as any other: Secret needs 2 opponents.
seed("g", "c", { rating = 1000, wins = 0, losses = 0, games = 0 })
play("g", "a", "c", "c")
local held = decode(rpcs.ikemen_get_rating(ctx_of("a"), '{"game":"g"}')).titles_held
check(held[#held] == "Secret", "hidden title held: %s", nk.json_encode(held))
-- A version 1 entry is rewritten by get_rating.
board.entries.c.metadata = { rating = board.entries.c.metadata.rating, wins = 1, losses = 0, games = 1 }
decode(rpcs.ikemen_get_rating(ctx_of("c"), '{"game":"g"}'))
check(board.entries.c.metadata.v == 2, "v1 entry rewritten: %s", nk.json_encode(board.entries.c.metadata))
`)
	// A kept title configured after a player met it: get_rating stores it.
	later := rankingLua(t, map[string]string{"IKEMEN_RANKING": `{"default": {"titles": [{"name": "Veteran", "min_sets": 3, "keep": true}]}}`})
	later.run(t, `
seed("g", "v", { rating = 1000, wins = 2, losses = 2, games = 4 })
local r = decode(rpcs.ikemen_get_rating(ctx_of("v"), '{"game":"g"}'))
check(r.title == "Veteran" and record_of("g", "v").earned[1] == "veteran", "stored %s", nk.json_encode(record_of("g", "v")))
`)
}

func sortedKeys(v lua.LValue) string {
	t, ok := v.(*lua.LTable)
	if !ok {
		return ""
	}
	var keys []string
	t.ForEach(func(k, _ lua.LValue) { keys = append(keys, k.String()) })
	sort.Strings(keys)
	return strings.Join(keys, ",")
}

// With IKEMEN_RANKING unset, the settled notification, the claim's answers
// and the leaderboard records have exactly the keys they had before;
// ikemen_get_rating adds stats, system, rank_by and rank only. (The loser
// of a first set has no streak or new peak, the fields a set adds only
// when they apply; TestRankingStreakFields covers them.)
func TestRankingCompatKeys(t *testing.T) {
	m := rankingLua(t, nil)
	m.run(t, `
local answer, id = play("g", "a", "b", "a")
answer_keys = answer
answer_result = answer.result
note_a = note_of("a")
again = decode(rpcs.ikemen_submit_result(ctx_of("a"), nk.json_encode({ match_id = id, winner = "a" })))
rating_a = decode(rpcs.ikemen_get_rating(ctx_of("a"), '{"game":"g"}'))
local lb = decode(rpcs.ikemen_leaderboard(ctx_of("a"), '{"game":"g"}'))
lb_top = lb
lb_record = lb.records[1]
lb_mine = lb.mine
`)
	for _, c := range []struct{ name, want string }{
		{"answer_keys", "accepted,label,level,level_text,match_id,opponent_level,opponent_level_text,opponent_rating,rating,result,settled,status"},
		{"answer_result", "change,change_text,label,level,level_before,level_before_text,level_text,rating,rating_before,won"},
		{"note_a", "change,change_text,game,label,level,level_before,level_before_text,level_text,losses,match_id,rating,rating_before,session,set,settled_by,wins,won"},
		{"again", "accepted,label,level,level_text,match_id,rating,result,settled,status"},
		{"rating_a", "games,label,level,level_text,losses,rank,rank_by,rating,stats,system,wins"},
		{"lb_top", "cursor,label,mine,records"},
		{"lb_record", "level,level_text,losses,name,rank,user_id,wins"},
		{"lb_mine", "level,level_text,losses,name,rank,user_id,wins"},
	} {
		if got := sortedKeys(m.l.GetGlobal(c.name)); got != c.want {
			t.Errorf("%s: keys %s, want %s", c.name, got, c.want)
		}
	}
}

// rankingSequenceLua plays 200 ranked sets between 12 players of "hdbz"
// (seeded near God of Destruction: 89 to 100 wins), through both players'
// claims, with get_rating and the leaderboard every 25 sets. seq_full gets
// every answer and notification as JSON (get_rating without the fields
// IKEMEN_RANKING added), seq_summary a line per set.
const rankingSequenceLua = `
seq_summary, seq_full = {}, {}
local function emit(v) seq_full[#seq_full + 1] = type(v) == "string" and v or nk.json_encode(v) end
local added = { stats = true, system = true, rank_by = true, titles_held = true, rank = true }
-- What a set's answers and notifications gained after the golden files
-- (each only when it applies): taken out before comparing.
local set_added = { streak = true, new_best_streak = true, new_peak = true }
local function without_added(v)
    if type(v) == "string" then
        local ok, t = pcall(nk.json_decode, v)
        if not ok or type(t) ~= "table" then return v end
        v = t
    end
    for k in pairs(set_added) do v[k] = nil end
    if type(v.result) == "table" then for k in pairs(set_added) do v.result[k] = nil end end
    if type(v.content) == "table" then for k in pairs(set_added) do v.content[k] = nil end end
    return v
end
local seedv = 20261129
local function rand(n) seedv = (seedv * 16807) % 2147483647; return seedv % n + 1 end
local function id_of(i) return string.format("p%02d", i) end
for i = 1, 12 do player(id_of(i), 900 + i * 40, 88 + i) end
local function rating_of(id) return store["ikemen_rating/hdbz/" .. id].value.rating end
for s = 1, 200 do
    local a = rand(12)
    local b = rand(11)
    if b >= a then b = b + 1 end
    local ia, ib = id_of(a), id_of(b)
    local fav, under = ia, ib
    if rating_of(ib) > rating_of(ia) then fav, under = ib, ia end
    local winner = rand(100) <= 62 and fav or under
    local loser = winner == ia and ib or ia
    local id = "set-" .. s
    ranked.create_set(id, 1, { game = "hdbz", build = "b", players = { { user_id = ia, username = ia }, { user_id = ib, username = ib } } })
    notes = {}
    emit(without_added(rpcs.ikemen_submit_result(ctx_of(ia), nk.json_encode({ match_id = id, winner = winner }))))
    emit(without_added(rpcs.ikemen_submit_result(ctx_of(ib), nk.json_encode({ match_id = id, winner = winner }))))
    local titles = {}
    for _, n in ipairs(notes) do
        emit(without_added({ user = n.user, subject = n.subject, content = n.content }))
        titles[n.user] = (n.content.title_before or "-") .. ">" .. (n.content.title or "-")
    end
    seq_summary[#seq_summary + 1] = string.format("%d %s>%s %.17g %.17g %s %s", s, winner, loser, rating_of(winner), rating_of(loser),
        titles[winner] or "?", titles[loser] or "?")
    if s % 25 == 0 then
        for _, p in ipairs({ "p01", "p06", "p12", id_of(a) }) do
            local r = decode(rpcs.ikemen_get_rating(ctx_of(p), '{"game":"hdbz"}'))
            for k in pairs(added) do r[k] = nil end
            emit(r)
        end
        emit(rpcs.ikemen_leaderboard(ctx_of(id_of(a)), '{"game":"hdbz","limit":20}'))
    end
end
`

// rankingSequence plays rankingSequenceLua on a server whose runtime.env is
// env: the per-set lines and the sha256 of everything the players got.
func rankingSequence(t *testing.T, env map[string]string) ([]string, string) {
	t.Helper()
	m := loadRatingLuaEnv(t, env)
	m.run(t, rankingSequenceLua)
	var summary, full []string
	m.l.GetGlobal("seq_summary").(*lua.LTable).ForEach(func(_, v lua.LValue) { summary = append(summary, v.String()) })
	m.l.GetGlobal("seq_full").(*lua.LTable).ForEach(func(_, v lua.LValue) { full = append(full, v.String()) })
	sum := sha256.Sum256([]byte(strings.Join(full, "\n")))
	if dir := os.Getenv("RANKING_SEQUENCE_DUMP"); dir != "" {
		os.WriteFile(filepath.Join(dir, strings.ReplaceAll(t.Name(), "/", "_")+".txt"), []byte(strings.Join(full, "\n")), 0644)
	}
	return summary, hex.EncodeToString(sum[:])
}

func rankingGoldenPath(name string) string {
	return filepath.Join("testdata", "ranking", name+".golden")
}

// TestRankingGoldenGenerate writes the golden files from older modules:
// RANKING_GOLDEN_MODULES names their folder (the modules before
// IKEMEN_RANKING, 7f7af627), which read IKEMEN_LEVELS and IKEMEN_RATING.
func TestRankingGoldenGenerate(t *testing.T) {
	dir := os.Getenv("RANKING_GOLDEN_MODULES")
	if dir == "" {
		t.Skip("RANKING_GOLDEN_MODULES not set")
	}
	relayLuaModulesDir = dir
	defer func() { relayLuaModulesDir = "" }()
	for name, env := range map[string]map[string]string{
		"classic": nil,
		"hdbz":    {"IKEMEN_LEVELS": hdbzLevelsWithTitles, "IKEMEN_RATING": `{"default":{"upset_loss":"regular"}}`},
	} {
		summary, sum := rankingSequence(t, env)
		text := "# The 200 ranked sets of rankingSequenceLua (nakama_ranking_test.go) on the modules before\n" +
			"# IKEMEN_RANKING (7f7af627), " + name + " settings. sha256 of everything the players got, then a line per set.\n" +
			sum + "\n" + strings.Join(summary, "\n") + "\n"
		if err := os.MkdirAll(filepath.Dir(rankingGoldenPath(name)), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(rankingGoldenPath(name), []byte(text), 0644); err != nil {
			t.Fatal(err)
		}
	}
}

func checkRankingGolden(t *testing.T, name string, env map[string]string) {
	t.Helper()
	data, err := os.ReadFile(rankingGoldenPath(name))
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, l := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if !strings.HasPrefix(l, "#") {
			lines = append(lines, l)
		}
	}
	summary, sum := rankingSequence(t, env)
	for i, l := range summary {
		if i+1 >= len(lines) || lines[i+1] != l {
			t.Fatalf("set %d differs:\n got  %s\n want %s", i+1, l, lines[min(i+1, len(lines)-1)])
		}
	}
	if len(summary) != len(lines)-1 || sum != lines[0] {
		t.Fatalf("%d sets, sha256 %s; want %d sets, %s", len(summary), sum, len(lines)-1, lines[0])
	}
}

// HDBZ's setup reproduces today's numbers and titles exactly: its
// IKEMEN_LEVELS with the preset elo_upset_rule, and spec §4.2 in
// IKEMEN_RANKING alone, give every answer and notification the modules
// before gave with IKEMEN_LEVELS and IKEMEN_RATING.
func TestRankingHDBZEquivalence(t *testing.T) {
	checkRankingGolden(t, "hdbz", map[string]string{"IKEMEN_LEVELS": hdbzLevelsWithTitles, "IKEMEN_RANKING": `{"default":{"preset":"elo_upset_rule"}}`})
	checkRankingGolden(t, "hdbz", map[string]string{"IKEMEN_RANKING": hdbzRanking})
}

// Nothing set, or the preset classic_elo, is the modules before without
// settings: classic Elo, plain levels, no titles.
func TestRankingClassicIdentity(t *testing.T) {
	checkRankingGolden(t, "classic", nil)
	checkRankingGolden(t, "classic", map[string]string{"IKEMEN_RANKING": `{"default":{"preset":"classic_elo"}}`})
}
