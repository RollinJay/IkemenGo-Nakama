package main

// The upset rule of the ratings (nakama/modules/ikemen_rating.lua), run with
// gopher-lua on the stand-ins of nakama_titles_test.go: the winner of a set
// gains the Elo amount; the loser of an upset (rated higher before the set)
// loses at most the regular amount, K / 2.

import "testing"

// The upset rule: the winner gains the Elo amount, K * (1 - expected); the
// loser of an upset (rated higher before the set) loses at most the
// regular amount, K / 2. Favourite wins and equal ratings are plain Elo;
// upset_loss = "elo" makes upsets symmetric again.
func TestRatingUpsetLoss(t *testing.T) {
	m := loadRatingLua(t, `{"default": {"start": 9001, "top": 1000000000, "label": "Power level"}}`)
	m.run(t, `
local cfg = rating.config_for("hdbz")
check(cfg.upset_loss == "regular" and cfg.k_factor == 32, "defaults")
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

-- upset_loss = "elo": classic Elo, the loser loses what the winner gains.
local classic = { k_factor = 32, rating_scale = 400, upset_loss = "elo" }
g, l = changes(1000, 1600, classic)
check(near(g, 31.02) and near(l, 31.02), "classic big upset: +%.2f -%.2f", g, l)
g, l = changes(1000, 1000, classic)
check(near(g, 16) and near(l, 16), "classic equal")

-- A game's entry takes what it leaves out from the defaults.
rating.GAME_CONFIG.classic = { upset_loss = "elo" }
local c = rating.config_for("classic")
check(c.upset_loss == "elo" and c.k_factor == 32 and c.initial_rating == 1000 and c.rating_scale == 400, "game entry: %s", nk.json_encode(c))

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
check(ok == true and near(w.rating, 1031.02) and near(lo.rating, 1584), "settled: %s %.2f %.2f", tostring(ok), w.rating, lo.rating)
check(value.results.under.rating_before == 1000 and value.results.fav.rating_before == 1600, "results kept")

-- The same set on a game with classic Elo.
store["ikemen_rating/classic/under2"] = { value = { rating = 1000, wins = 0, losses = 0, games = 0 }, version = "c1" }
store["ikemen_rating/classic/fav2"] = { value = { rating = 1600, wins = 0, losses = 0, games = 0 }, version = "c2" }
value = {
    match_id = "set-c", session = "set-c", set = 1, game = "classic", status = "open",
    players = { { user_id = "under2", username = "under2" }, { user_id = "fav2", username = "fav2" } },
    claims = {},
}
store["ikemen_ranked_sets/set-c/"] = { value = value, version = "v1" }
ok, w, lo = rating.settle_set(ctx_of("under2"), value, "v1", "under2", "players")
check(ok == true and near(w.rating, 1031.02) and near(lo.rating, 1568.98), "classic settled: %.2f %.2f", w.rating, lo.rating)
`)
}
