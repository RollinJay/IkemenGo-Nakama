package main

// The rating changes of a ranked set (nakama/modules/ikemen_rating.lua), run
// with gopher-lua on the stand-ins of nakama_titles_test.go. By default they
// are classic Elo: the loser loses what the winner gains. With the upset
// rule (upset_loss "regular", which IKEMEN_RANKING or GAME_CONFIG turns on)
// the winner of a set gains the Elo amount, and the loser of an upset (rated
// higher before the set) loses at most the regular amount, K / 2.

import (
	"strings"
	"testing"
)

const plainPowerLevels = `{"default": {"start": 9001, "top": 1000000000, "label": "Power level"}}`

// Classic Elo is the default: a settled upset takes from the loser what it
// gives the winner.
func TestRatingClassicByDefault(t *testing.T) {
	m := loadRatingLua(t, plainPowerLevels)
	m.run(t, `
local function near(a, b) return math.abs(a - b) < 0.01 end
check(rating.DEFAULTS.upset_loss == "elo", "DEFAULTS.upset_loss %s", tostring(rating.DEFAULTS.upset_loss))
local cfg = rating.config_for("hdbz", ctx_of("x"))
check(cfg.upset_loss == "elo" and cfg.k_factor == 32 and cfg.initial_rating == 1000, "defaults: %s", nk.json_encode(cfg))
check(rating.config_for("hdbz").upset_loss == "elo", "no context")

local g, l = rating.rating_changes(cfg, 1000, 1600)
check(near(g, 31.02) and near(l, 31.02), "big upset: +%.2f -%.2f", g, l)
g, l = rating.rating_changes(cfg, 1000, 1000)
check(near(g, 16) and near(l, 16), "equal: +%.2f -%.2f", g, l)
g, l = rating.rating_changes(cfg, 1200, 1000)
check(near(g, 7.69) and near(l, 7.69), "favourite wins: +%.2f -%.2f", g, l)

-- Classic Elo keeps the sum of the ratings.
local a, b = 1000, 1000
for i = 1, 100 do
    if a <= b then
        local ga, lb = rating.rating_changes(cfg, a, b); a, b = a + ga, b - lb
    else
        local gb, la = rating.rating_changes(cfg, b, a); a, b = a - la, b + gb
    end
end
check(near(a + b, 2000), "taking turns, 100 sets: %.2f + %.2f", a, b)

-- A settled set stores the new ratings: 1000 beats 1600.
player("under", 1000, 0)
player("fav", 1600, 0)
local value = {
    match_id = "set-u", session = "set-u", set = 1, game = "hdbz", status = "open",
    players = { { user_id = "under", username = "under" }, { user_id = "fav", username = "fav" } },
    claims = {},
}
store["ikemen_ranked_sets/set-u/"] = { value = value, version = "v1" }
local ok, w, lo = rating.settle_set(ctx_of("under"), value, "v1", "under", "players")
check(ok == true and near(w.rating, 1031.02) and near(lo.rating, 1568.98), "settled: %s %.2f %.2f", tostring(ok), w.rating, lo.rating)
`)
}

// The upset rule: the winner gains the Elo amount, K * (1 - expected); the
// loser of an upset (rated higher before the set) loses at most the
// regular amount, K / 2. Favourite wins and equal ratings are plain Elo.
func TestRatingUpsetLoss(t *testing.T) {
	m := loadRatingLua(t, plainPowerLevels)
	m.run(t, `
local cfg = { k_factor = 32, rating_scale = 400, upset_loss = "regular" }
local function near(a, b) return math.abs(a - b) < 0.01 end
local function changes(w, l, c)
    local gain, loss = rating.rating_changes(c or cfg, w, l)
    return gain, loss
end

-- Equal ratings: 16 and 16.
local g, l = changes(1000, 1000)
check(near(g, 16) and near(l, 16), "equal: +%.2f -%.2f", g, l)

-- The favourite wins: plain Elo, the same small amount both ways.
g, l = changes(1200, 1000)
check(near(g, 7.69) and near(l, 7.69), "favourite wins: +%.2f -%.2f", g, l)

-- A small upset (1000 beats 1100): the winner +20.48, the loser only 16.
g, l = changes(1000, 1100)
check(near(g, 20.48) and near(l, 16), "small upset: +%.2f -%.2f", g, l)

-- A big upset (1000 beats 1600): the winner +31.02, the loser 16 (not 31.02).
g, l = changes(1000, 1600)
check(near(g, 31.02) and near(l, 16), "big upset: +%.2f -%.2f", g, l)

-- A near-equal upset (1000 beats 1001): the loser loses 16, as between
-- equals; the rule has no jump at equal ratings.
g, l = changes(1000, 1001)
check(near(g, 16.05) and near(l, 16), "near-equal upset: +%.2f -%.2f", g, l)

-- Rating inflation (nakama/README.md, Claims and ratings): with players who
-- win as often as their ratings predict, the underdog breaks even on
-- average and the favourite gains K * p * (1/2 - p), p the underdog's
-- expected score: about 2 points a set at 200 apart, 0.5 at 600.
local function expected(fav, under)
    local p = 1 / (1 + math.pow(10, (fav - under) / 400))
    local ug, fl = changes(under, fav) -- the underdog wins (p)
    local fg, ul = changes(fav, under) -- the favourite wins (1 - p)
    return (1 - p) * fg - p * fl, p * ug - (1 - p) * ul
end
local fav, under = expected(1200, 1000)
check(near(fav, 2.00) and near(under, 0), "200 apart: favourite %+.3f, underdog %+.3f a set", fav, under)
fav, under = expected(1600, 1000)
check(math.abs(fav - 0.46) < 0.01 and near(under, 0), "600 apart: favourite %+.3f, underdog %+.3f a set", fav, under)

-- Two players who take turns winning (each win an upset) both gain: about
-- 0.7 points a set together.
local a, b = 1000, 1000
for i = 1, 100 do
    if a <= b then
        local ga, lb = changes(a, b); a, b = a + ga, b - lb
    else
        local gb, la = changes(b, a); a, b = a - la, b + gb
    end
end
check(a + b > 2060 and a + b < 2080, "taking turns, 100 sets: %.1f + %.1f", a, b)

-- A cfg without upset_loss is classic Elo.
g, l = changes(1000, 1600, { k_factor = 32, rating_scale = 400 })
check(near(g, 31.02) and near(l, 31.02), "no upset_loss: +%.2f -%.2f", g, l)

-- A game's GAME_CONFIG entry turns the rule on, and takes what it leaves
-- out from the defaults.
rating.GAME_CONFIG.upsets = { upset_loss = "regular" }
local c = rating.config_for("upsets", ctx_of("x"))
check(c.upset_loss == "regular" and c.k_factor == 32 and c.initial_rating == 1000 and c.rating_scale == 400, "game entry: %s", nk.json_encode(c))

-- A set on that game: 1000 beats 1600, the loser loses 16.
store["ikemen_rating/upsets/under2"] = { value = { rating = 1000, wins = 0, losses = 0, games = 0 }, version = "c1" }
store["ikemen_rating/upsets/fav2"] = { value = { rating = 1600, wins = 0, losses = 0, games = 0 }, version = "c2" }
local value = {
    match_id = "set-c", session = "set-c", set = 1, game = "upsets", status = "open",
    players = { { user_id = "under2", username = "under2" }, { user_id = "fav2", username = "fav2" } },
    claims = {},
}
store["ikemen_ranked_sets/set-c/"] = { value = value, version = "v1" }
local ok, w, lo = rating.settle_set(ctx_of("under2"), value, "v1", "under2", "players")
check(ok == true and near(w.rating, 1031.02) and near(lo.rating, 1584), "upset rule settled: %.2f %.2f", w.rating, lo.rating)
check(value.results.under2.rating_before == 1000 and value.results.fav2.rating_before == 1600, "results kept")
`)
}

// settleUpsetLua: settle_upset(game, want_loser, by) settles a set of game
// in which a 1000 player beats a 1600 player, with the winner's context
// (the server's runtime.env), and checks the loser's new rating.
const settleUpsetLua = `
local function near(a, b) return math.abs(a - b) < 0.01 end
local n = 0
function settle_upset(game, want_loser, by)
    n = n + 1
    local under, fav = "under" .. n, "fav" .. n
    store["ikemen_rating/" .. game .. "/" .. under] = { value = { rating = 1000, wins = 0, losses = 0, games = 0 }, version = "u" .. n }
    store["ikemen_rating/" .. game .. "/" .. fav] = { value = { rating = 1600, wins = 0, losses = 0, games = 0 }, version = "f" .. n }
    local id = "set-" .. n
    local value = {
        match_id = id, session = id, set = 1, game = game, status = "open",
        players = { { user_id = under, username = under }, { user_id = fav, username = fav } },
        claims = {},
    }
    store["ikemen_ranked_sets/" .. id .. "/"] = { value = value, version = "v1" }
    local ok, w, lo = rating.settle_set(ctx_of(under), value, "v1", under, by or "players")
    check(ok == true and near(w.rating, 1031.02) and near(lo.rating, want_loser),
        "%s: %s +%.2f, loser %.2f (want %.2f)", game, tostring(ok), w.rating - 1000, lo.rating, want_loser)
end
`

// IKEMEN_RANKING's preset elo_upset_rule turns the upset rule on for every
// game, without editing the modules; the server logs it when it starts.
func TestRatingSettingsDefault(t *testing.T) {
	m := loadRatingLuaWith(t, plainPowerLevels, `{"default": {"preset": "elo_upset_rule"}}`)
	m.run(t, settleUpsetLua)
	m.run(t, `
local cfg = rating.config_for("hdbz", ctx_of("x"))
check(cfg.upset_loss == "regular" and cfg.k_factor == 32, "env default: %s", nk.json_encode(cfg))
-- Without a context, the built-in settings.
check(rating.config_for("hdbz").upset_loss == "elo", "no context")
settle_upset("hdbz", 1584)
settle_upset("another", 1584)
-- A moderator's settlement goes through the same code, with its context.
settle_upset("hdbz", 1584, "moderator")
-- GAME_CONFIG is a layer above the preset...
rating.GAME_CONFIG.coded = { upset_loss = "elo", k_factor = 16 }
local c = rating.config_for("coded", ctx_of("x"))
check(c.upset_loss == "elo" and c.k_factor == 16, "GAME_CONFIG over the preset: %s", nk.json_encode(c))
`)
	if m.logged("logger_info", `ikemen ranking: default: Elo with the upset rule (the favourite loses at most K / 2; start 1000, K 32, scale 400); levels: Power level 9,001 at rating 1000 to 1,000,000,000 at 2000; no titles`) != 1 {
		t.Errorf("logs %q: want the settings once", m.logs)
	}
	if m.logged("logger_warn", "ikemen ranking") != 0 {
		t.Errorf("warnings for a valid value: %q", m.logs)
	}

	// ...and below IKEMEN_RANKING's own fields.
	over := loadRatingLuaWith(t, plainPowerLevels, `{"default": {"rating": {"upset_loss": "regular"}}}`)
	over.run(t, settleUpsetLua)
	over.run(t, `
rating.GAME_CONFIG.coded = { upset_loss = "elo", k_factor = 16 }
local c = rating.config_for("coded", ctx_of("x"))
check(c.upset_loss == "regular" and c.k_factor == 16, "IKEMEN_RANKING over GAME_CONFIG: %s", nk.json_encode(c))
settle_upset("hdbz", 1584)
`)
}

// A game's entry of IKEMEN_RANKING turns the rule on for that game only, or
// off for one game of a server that has it on.
func TestRatingSettingsPerGame(t *testing.T) {
	m := loadRatingLuaWith(t, plainPowerLevels, `{"games": {"hdbz": {"preset": "elo_upset_rule"}}}`)
	m.run(t, settleUpsetLua)
	m.run(t, `
settle_upset("hdbz", 1584)
settle_upset("other", 1568.98)
check(rating.config_for("other", ctx_of("x")).upset_loss == "elo", "other game")
`)
	if m.logged("logger_info", `ikemen ranking: default: classic Elo (start 1000, K 32, scale 400)`) != 1 ||
		m.logged("logger_info", `ikemen ranking: game "hdbz": Elo with the upset rule`) != 1 {
		t.Errorf("logs %q", m.logs)
	}

	off := loadRatingLuaWith(t, plainPowerLevels, `{"default": {"preset": "elo_upset_rule"}, "games": {"plain": {"preset": "classic_elo"}, "same": {}}}`)
	off.run(t, settleUpsetLua)
	off.run(t, `
settle_upset("hdbz", 1584)
settle_upset("plain", 1568.98)
-- An empty entry takes default's.
settle_upset("same", 1584)
`)
	if off.logged("logger_info", `ikemen ranking: game "plain": classic Elo`) != 1 || off.logged("logger_info", `ikemen ranking: game "same": Elo with the upset rule`) != 1 {
		t.Errorf("logs %q", off.logs)
	}
}

// Values that are not valid are logged and left out: the rest of the value
// still counts, and what is left out takes the layer below.
func TestRatingSettingsBadValues(t *testing.T) {
	m := loadRatingLuaWith(t, plainPowerLevels,
		`{"default": {"rating": {"upset_loss": "maybe", "k_factor": 500}}, "games": {"hdbz": {"rating": {"upset_loss": "regular"}}, "num": {"rating": {"upset_loss": 1}}}, "extra": true}`)
	m.run(t, settleUpsetLua)
	m.run(t, `
local cfg = rating.config_for("other", ctx_of("x"))
check(cfg.upset_loss == "elo" and cfg.k_factor == 32, "bad default left out: %s", nk.json_encode(cfg))
settle_upset("hdbz", 1584)
settle_upset("num", 1568.98)
settle_upset("other", 1568.98)
`)
	for _, want := range []string{
		`IKEMEN_RANKING: default.rating.upset_loss: "maybe" is not one of elo, regular; using "elo" (from the preset classic_elo)`,
		`IKEMEN_RANKING: default.rating.k_factor: 500 is more than 200; using 32 (from the preset classic_elo)`,
		`IKEMEN_RANKING: games["num"].rating.upset_loss: 1 is not one of elo, regular; using "elo" (from the preset classic_elo)`,
		`IKEMEN_RANKING: extra: unknown field (it has default and games); left out`,
	} {
		if m.logged("logger_warn", want) != 1 {
			t.Errorf("no warning %q: %q", want, m.logs)
		}
	}

	for _, text := range []string{`not json`, `[1, 2]`, `"regular"`} {
		bad := loadRatingLuaWith(t, plainPowerLevels, text)
		bad.run(t, settleUpsetLua)
		bad.run(t, `settle_upset("hdbz", 1568.98)`)
		if bad.logged("logger_warn", "IKEMEN_RANKING: it is not a JSON object; the built-in settings apply") != 1 {
			t.Errorf("%s: logs %q", text, bad.logs)
		}
		if bad.logged("logger_info", "ikemen ranking: default: classic Elo") != 1 {
			t.Errorf("%s: logs %q", text, bad.logs)
		}
	}

	// A game id too long, games not an object.
	m.run(t, `
local ranking = require("ikemen_ranking")
local s, problems = ranking.parse('{"games": {"`+strings.Repeat("g", 115)+`": {"preset": "elo_upset_rule"}}}')
check(next(s.games) == nil and #problems == 1 and problems[1].text:find("is not a game id", 1, true), "long id: %s", nk.json_encode(problems))
s, problems = ranking.parse('{"games": 3}')
check(next(s.games) == nil and #problems == 1 and problems[1].text == "must be an object; left out", "games: %s", nk.json_encode(problems))
s, problems = ranking.parse('')
check(next(s.default) == nil and #problems == 0 and not s.set, "empty")
`)

	// IKEMEN_RATING is no longer read: it is named in a warning.
	old := loadRatingLuaEnv(t, map[string]string{"IKEMEN_LEVELS": plainPowerLevels, "IKEMEN_RATING": `{"default": {"upset_loss": "regular"}}`})
	old.run(t, settleUpsetLua)
	old.run(t, `settle_upset("hdbz", 1568.98)`)
	if old.logged("logger_warn", "ikemen ranking: IKEMEN_RATING is no longer read") != 1 {
		t.Errorf("IKEMEN_RATING: logs %q", old.logs)
	}
}
