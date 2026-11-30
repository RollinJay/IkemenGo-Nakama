package main

// Glicko-2, repeat-opponent damping, the conservative score, the
// leaderboard's time limits with their sweep, and the matching windows
// from the ranking settings (nakama/modules/ikemen_ranking.lua, phase 3),
// run with gopher-lua on the stand-ins of nakama_titles_test.go. The
// Glicko-2 maths is checked against Glickman's own worked example and the
// spec's golden values (spec §5.2), and a simulation checks that ratings
// find the players' hidden skill.

import (
	"strings"
	"testing"

	lua "github.com/yuin/gopher-lua"
)

const glicko2Ranking = `{"default": {"preset": "glicko2", "tiers": {"preset": "metals"}}}`

// Glickman's worked example ("Example of the Glicko-2 system"): a player
// rated 1500 with RD 200 and volatility 0.06 plays three games in one
// rating period, tau 0.5: a win against 1400 (RD 30) and losses against
// 1550 (RD 100) and 1700 (RD 300). Afterwards: 1464.06, RD 151.52,
// volatility 0.05999.
func TestGlicko2GlickmanExample(t *testing.T) {
	m := rankingLua(t, nil)
	m.run(t, `
local c = 400 / math.log(10)
check(near(c, 173.7178, 0.0001), "c %s", c)
local mu, phi, sigma, steps = ranking.glicko2_period(0.5, 0, 200 / c, 0.06, {
    { mu = (1400 - 1500) / c, phi = 30 / c, s = 1 },
    { mu = (1550 - 1500) / c, phi = 100 / c, s = 0 },
    { mu = (1700 - 1500) / c, phi = 300 / c, s = 0 },
})
-- (The published 1464.06 comes from mu' rounded to 4 places, -0.2069;
-- unrounded it is 1464.05.)
check(near(1500 + c * mu, 1464.06, 0.02) and near(c * phi, 151.52) and math.abs(sigma - 0.05999) < 0.00001,
    "Glickman's example: %.4f %.4f %.6f", 1500 + c * mu, c * phi, sigma)
check(steps < ranking.GLICKO2_ITERATIONS, "converged in %d steps", steps)
-- The Glicko-2 scale of the example in Glickman's own numbers.
check(near(mu, -0.2069, 0.0001) and near(phi, 0.8722, 0.0001), "mu' %.4f phi' %.4f", mu, phi)
`)
}

// The spec's golden values (σ 0.06, τ 0.5, scale 400, start 1000), idle RD
// growth, the RD clamps, extreme inputs, order independence, the least
// weight, and states rounded to 1e-6.
func TestGlicko2Golden(t *testing.T) {
	m := rankingLua(t, nil)
	m.run(t, `
local cfg = ranking.resolve({ env = { IKEMEN_RANKING = '{"default":{"preset":"glicko2"}}' } }, "g")
check(cfg.rating.system == "glicko2" and cfg.rating.rd_initial == 350 and cfg.rating.rd_min == 30 and cfg.rating.rd_max == 350
    and cfg.rating.volatility == 0.06 and cfg.rating.tau == 0.5 and cfg.rating.rating_period_days == 7, "preset %s", nk.json_encode(cfg.rating))
local now = 1800000000
local function p(rating, rd, vol) return { rating = rating, rd = rd, vol = vol or 0.06, last_set = now } end
-- Two new players (no rd yet: rd_initial).
local w, l = ranking.glicko2_changes(cfg, { rating = 1000 }, { rating = 1000 }, now)
check(near(w.rating, 1162.31) and near(w.rd, 290.32) and near(l.rating, 837.69) and near(l.rd, 290.32), "new vs new %s %s", nk.json_encode(w), nk.json_encode(l))
w, l = ranking.glicko2_changes(cfg, p(1000, 80), p(1200, 80), now)
check(near(w.rating, 1026.36) and near(l.rating, 1173.64) and near(w.rd, 79.20) and near(l.rd, 79.20) and w.vol == 0.060004, "1000/80 beats 1200/80: %s %s", nk.json_encode(w), nk.json_encode(l))
for _, c in ipairs({ { 1, 1017.28, 78.71 }, { 0.5, 1008.85, 79.67 }, { 0.25, 1004.48, 80.17 } }) do
    w = ranking.glicko2_changes(cfg, p(1000, 80), p(1000, 80), now, c[1])
    check(near(w.rating, c[2]) and near(w.rd, c[3]), "weight %s: %s", c[1], nk.json_encode(w))
end
-- Idle growth: 4 periods of 7 days from RD 80 is 82.67; 3.9 periods are 3.
check(near(ranking.rd_now(cfg, p(1000, 80), now + 28 * 86400), 82.67), "4 idle periods: %s", ranking.rd_now(cfg, p(1000, 80), now + 28 * 86400))
check(near(ranking.rd_now(cfg, p(1000, 80), now + 27 * 86400), ranking.rd_now(cfg, p(1000, 80), now + 21 * 86400), 0.000001), "whole periods")
check(ranking.rd_now(cfg, p(1000, 80), now) == 80, "no idle time")
-- The clamps: idle growth stops at rd_max; a set cannot take RD below
-- rd_min (150 here: two players at 150 would come out at about 138).
check(ranking.rd_now(cfg, p(1000, 80), now + 100 * 365 * 86400) == 350, "rd_max")
local floor150 = ranking.resolve({ env = { IKEMEN_RANKING = '{"default":{"preset":"glicko2","rating":{"rd_min":150}}}' } }, "g")
w, l = ranking.glicko2_changes(floor150, p(1000, 150), p(1000, 150), now)
check(w.rd == 150 and l.rd == 150, "rd_min: %s %s", w.rd, l.rd)
w = ranking.glicko2_changes(cfg, p(1000, 150), p(1000, 150), now)
check(w.rd > 135 and w.rd < 145, "unclamped: %s", w.rd)
-- No idle growth with rating_period_days 0.
local still = ranking.resolve({ env = { IKEMEN_RANKING = '{"default":{"preset":"glicko2","rating":{"rating_period_days":0}}}' } }, "g")
check(ranking.rd_now(still, p(1000, 80), now + 1000 * 86400) == 80, "period 0")
-- Order independence: each player is updated from the values before the
-- set, so the loser's result is the loser's own rating period.
local a, b = p(1100, 120, 0.07), p(950, 60, 0.05)
local c = 400 / math.log(10)
w, l = ranking.glicko2_changes(cfg, a, b, now)
local mu, phi, sigma = ranking.glicko2_period(0.5, -50 / c, 60 / c, 0.05, { { mu = 100 / c, phi = 120 / c, s = 0 } })
check(near(l.rating, 1000 + c * mu, 0.000001) and near(l.rd, c * phi, 0.000001) and near(l.vol, sigma, 0.000001), "loser's own period")
local w2, l2 = ranking.glicko2_changes(cfg, a, b, now)
check(w2.rating == w.rating and l2.rd == l.rd and a.rating == 1100 and b.rd == 60, "the same inputs, the same states; the records are not changed")
-- Extreme inputs (R gap 3000, RD 500, tau 1.2) converge within the fixed
-- number of steps, both ways.
local wild = ranking.resolve({ env = { IKEMEN_RANKING = '{"default":{"preset":"glicko2","rating":{"rd_initial":500,"rd_max":500,"tau":1.2,"volatility":0.2}}}' } }, "g")
for _, pair in ipairs({ { p(0, 500, 0.2), p(3000, 500, 0.2) }, { p(3000, 500, 0.2), p(0, 500, 0.2) } }) do
    local x, y = ranking.glicko2_changes(wild, pair[1], pair[2], now)
    for _, v in ipairs({ x.rating, x.rd, x.vol, y.rating, y.rd, y.vol }) do
        check(v == v and v ~= math.huge and v ~= -math.huge, "extreme: %s %s", nk.json_encode(x), nk.json_encode(y))
    end
    local _, _, _, steps = ranking.glicko2_period(1.2, (pair[1].rating - 1000) / c, 500 / c, 0.2, { { mu = (pair[2].rating - 1000) / c, phi = 500 / c, s = 1 } })
    check(steps < ranking.GLICKO2_ITERATIONS, "extreme: %d steps", steps)
end
-- The least weight (min_weight 0.1): a small, finite change.
w = ranking.glicko2_changes(cfg, p(1000, 80), p(1000, 80), now, 0.1)
check(w.rating > 1000 and w.rating < 1002 and w.rd > 80, "weight 0.1: %s", nk.json_encode(w))
-- States are rounded to 1e-6.
for _, v in ipairs({ w.rating, w.rd, w.vol, l.rating, l.rd, l.vol }) do
    check(math.abs(v * 1000000 - math.floor(v * 1000000 + 0.5)) < 0.0001, "round6 %.12f", v)
end
-- max_change and the floor apply to the change of the rating.
local capped = ranking.resolve({ env = { IKEMEN_RANKING = '{"default":{"preset":"glicko2","rating":{"max_change":100,"floor":900}}}' } }, "g")
w, l = ranking.glicko2_changes(capped, { rating = 1000 }, { rating = 950 }, now)
check(w.rating == 1100 and l.rating == 900, "max_change and floor: %s %s", nk.json_encode(w), nk.json_encode(l))
`)
}

// The repeat weight: free_sets 3, factor 0.5: 1, 1, 1, 0.5, 0.25, 0.125,
// then 0.1 for every later set; off with free_sets 0.
func TestRepeatWeight(t *testing.T) {
	m := rankingLua(t, nil)
	m.run(t, `
local on = ranking.resolve({ env = { IKEMEN_RANKING = '{"default":{"repeat":{"free_sets":3}}}' } }, "g")
local want = { 1, 1, 1, 0.5, 0.25, 0.125, 0.1, 0.1, 0.1 }
for n, w in ipairs(want) do
    check(ranking.repeat_weight(on, n) == w, "set %d: %s", n, ranking.repeat_weight(on, n))
end
local off = ranking.resolve(nil, "g")
check(off["repeat"].free_sets == 0 and ranking.repeat_weight(off, 50) == 1, "off")
local g2 = ranking.resolve({ env = { IKEMEN_RANKING = '{"default":{"preset":"glicko2"}}' } }, "g")
check(g2["repeat"].free_sets == 3 and g2["repeat"].window_hours == 24 and g2["repeat"].factor == 0.5 and g2["repeat"].min_weight == 0.1, "glicko2 preset")
check(ranking.resolve({ env = { IKEMEN_RANKING = '{"default":{"preset":"elo_upset_rule"}}' } }, "g")["repeat"].free_sets == 0, "HDBZ's preset: off")
-- Elo with a weight: equal players, weight 0.5: 8 each way.
local gain, loss = ranking.elo_changes(off.rating, 1000, 1000, 0, 0, 0.5)
check(gain == 8 and loss == 8, "elo 0.5: %s %s", gain, loss)
gain, loss = ranking.elo_changes(ranking.PRESETS.elo_upset_rule.rating, 1000, 1600, 0, 0, 0.5)
check(near(gain, 15.51) and loss == 8, "upset rule 0.5: %s %s", gain, loss)
`)
}

// Glicko-2 settled through the claims: the first set of two new players,
// rd in the answers and the records, placement (5 hidden sets) and the
// tier it gives; a repeat opponent's 4th set within 24 hours counts half,
// and leaves streaks and peaks alone.
func TestGlicko2Settlement(t *testing.T) {
	m := rankingLua(t, map[string]string{"IKEMEN_RANKING": glicko2Ranking})
	m.run(t, `
local answer, id = play("g", "a", "b", "a")
local na, nb = note_of("a"), note_of("b")
check(near(na.rating, 1162.31) and near(na.rd, 290.32) and near(nb.rating, 837.69) and near(nb.rd, 290.32), "set 1: %s %s", nk.json_encode(na), nk.json_encode(nb))
check(na.weight == nil and na.placement.played == 1 and na.placement.needed == 5 and na.tier == nil, "placing: %s", nk.json_encode(na))
check(near(answer.result.rd, 290.32) and answer.result.system == "glicko2" and near(answer.opponent_rating, 1162.31), "b's answer %s", nk.json_encode(answer))
local ra = record_of("g", "a")
check(near(ra.rd, 290.32) and ra.vol > 0.0599 and ra.vol < 0.0601 and ra.games == 1, "record %s", nk.json_encode(ra))
check(store["ikemen_ranked_sets/" .. id .. "/"].value.results.a.system == "glicko2", "kept system")
local r = decode(rpcs.ikemen_get_rating(ctx_of("a"), '{"game":"g"}'))
check(r.system == "glicko2" and r.rank_by == "rating" and near(r.rd, 290.32) and r.score == nil and r.placement.played == 1 and r.rank == nil, "get_rating %s", nk.json_encode(r))
check(board.entries.a == nil and board.entries.b == nil, "placing players are not listed")
-- Sets 2 and 3 of the pair count fully; the 4th counts half.
play("g", "a", "b", "a")
play("g", "a", "b", "a")
check(record_of("g", "a").streak == 3 and note_of("a").streak == 3 and note_of("a").weight == nil, "3 in a row")
local peak = record_of("g", "a").peak
local before = record_of("g", "a").rating
answer, id = play("g", "a", "b", "a")
na = note_of("a")
check(na.weight == 0.5 and na.streak == nil and na.new_peak == nil and answer.result.weight == 0.5, "set 4: %s / %s", nk.json_encode(na), nk.json_encode(answer.result))
local set = store["ikemen_ranked_sets/" .. id .. "/"].value
check(set.results.a.weight == 0.5 and set.results.b.weight == 0.5, "kept weight")
ra = record_of("g", "a")
check(ra.streak == 3 and ra.peak == peak and ra.rating > before and ra.games == 4, "a damped win: streak and peak kept %s", nk.json_encode(ra))
check(record_of("g", "b").streak == -4, "a loss streak still grows: %s", record_of("g", "b").streak)
local pair = rating.read_pair("g", "a", "b")
check(pair.sets == 4 and pair.window_sets == 4, "pair %s", nk.json_encode(pair))
-- The 5th set of a ends placement: placed, with a tier, and listed.
play("g", "a", "c", "a")
na = note_of("a")
check(na.placed == true and na.tier ~= nil and na.placement == nil and na.weight == nil, "placed: %s", nk.json_encode(na))
check(board.entries.a ~= nil and board.entries.a.metadata.rd ~= nil and board.entries.a.metadata.vol ~= nil and board.entries.c == nil, "listed %s", nk.json_encode(board.entries.a))
r = decode(rpcs.ikemen_get_rating(ctx_of("a"), '{"game":"g"}'))
check(r.rank == 1 and r.tier ~= nil and r.placement == nil, "placed get_rating %s", nk.json_encode(r))
local lb = decode(rpcs.ikemen_leaderboard(ctx_of("a"), '{"game":"g"}'))
check(lb.system == "glicko2" and lb.rank_by == "rating" and lb.records[1].user_id == "a" and lb.records[1].tier ~= nil, "leaderboard %s", nk.json_encode(lb))
-- The moderators' list: the weight of the 4th set, the pair's counts, RD.
require("ikemen_moderation")
local list = decode(rpcs.ikemen_ranked_list({ env = server_env }, '{"match_id":"' .. id .. '"}'))
set = list.sets[1]
local by = {}
for _, p in ipairs(set.players) do by[p.user_id] = p end
check(set.pair.sets == 4 and set.pair.window_sets == 4 and by.a.result.weight == 0.5 and by.b.result.weight == 0.5 and by.a.rd ~= nil, "moderators %s", nk.json_encode(set))
-- ikemen_ranking_info.
local info = decode(rpcs.ikemen_ranking_info(ctx_of("a"), '{"game":"g"}'))
check(info.system == "glicko2" and info.system_name == "Glicko-2" and info.rank_by == "rating" and info.matching.near_range == 200
    and info.matching.max_near_range == 600 and info["repeat"].free_sets == 3 and info["repeat"].window_hours == 24, "info %s", nk.json_encode(info))
`)
	if m.logged("logger_info", "counted 0.5 (set 4 against each other within 24 hours)") != 1 {
		t.Errorf("no log of the damped set: %q", m.logs)
	}
}

// Repeat damping under Elo, and its window: the 4th set of a pair within 24
// hours counts half, the 5th a quarter, then 0.125, then 0.1; a set 24
// hours after the window started starts a new one. Upsets in damped sets
// do not count.
func TestRepeatDampingElo(t *testing.T) {
	m := rankingLua(t, map[string]string{"IKEMEN_RANKING": `{"default": {"repeat": {"free_sets": 3}}}`})
	m.run(t, `
-- (A global clock: gopher-lua can close a main chunk's upvalue early.)
T0 = 1800000000
nk.time = function() return T0 * 1000 end
local weights = {}
for i = 1, 8 do
    local before_a = store["ikemen_rating/g/a"] and record_of("g", "a")
    local before_b = store["ikemen_rating/g/b"] and record_of("g", "b")
    local ra = before_a and before_a.rating or 1000
    local rb = before_b and before_b.rating or 1000
    local ga = before_a and before_a.games or 0
    local gb = before_b and before_b.games or 0
    play("g", "a", "b", "a")
    local w = note_of("a").weight or 1
    weights[i] = w
    local gain, loss = ranking.elo_changes(ranking.resolve(ctx_of("a"), "g").rating, ra, rb, ga, gb, w)
    check(near(record_of("g", "a").rating, ra + gain, 0.000001) and near(record_of("g", "b").rating, rb - loss, 0.000001), "set %d changes", i)
    if i == 3 then peak3 = record_of("g", "a").rating end
end
check(nk.json_encode(weights) == "[1,1,1,0.5,0.25,0.125,0.1,0.1]", "weights %s", nk.json_encode(weights))
-- The damped sets raised a's rating but not their peak, stored or shown.
local a = record_of("g", "a")
check(a.peak == peak3 and a.peak_rating == peak3 and a.rating > peak3, "peak after damped sets: %s", nk.json_encode(a))
local stats = decode(rpcs.ikemen_get_rating(ctx_of("a"), '{"game":"g"}')).stats
check(stats.peak_level == math.floor(peak3 + 0.5), "peak_level %s (peak %s)", stats.peak_level, peak3)
-- b, now rated far below a, wins a damped set: not an upset.
local upsets = record_of("g", "b").upset_wins
play("g", "a", "b", "b")
check(note_of("b").weight == 0.1 and record_of("g", "b").upset_wins == upsets and record_of("g", "b").best_upset == 0, "a damped upset")
-- 24 hours after the window started: a new window.
T0 = T0 + 24 * 3600
play("g", "a", "b", "b")
check(note_of("b").weight == nil and record_of("g", "b").upset_wins == upsets + 1, "a new window")
local pair = rating.read_pair("g", "a", "b")
check(pair.sets == 10 and pair.window_sets == 1 and pair.window_start == T0, "pair %s", nk.json_encode(pair))
-- window_hours 1.
`)
	short := rankingLua(t, map[string]string{"IKEMEN_RANKING": `{"default": {"repeat": {"free_sets": 1, "window_hours": 1, "factor": 0.2, "min_weight": 0.05}}}`})
	short.run(t, `
-- (A global clock: gopher-lua can close a main chunk's upvalue early.)
T0 = 1800000000
nk.time = function() return T0 * 1000 end
play("g", "a", "b", "a")
T0 = T0 + 1800
play("g", "a", "b", "a")
check(note_of("a").weight == 0.2, "second set within the hour: %s", tostring(note_of("a").weight))
play("g", "a", "b", "a")
check(note_of("a").weight == 0.05, "third: the least weight: %s", tostring(note_of("a").weight))
T0 = T0 + 1800
play("g", "a", "b", "a")
check(note_of("a").weight == nil, "an hour after the window started")
`)
}

// rank_by conservative: the score is the rating less 2 RD (idle growth
// included); levels, the leaderboard's order and its score come from it.
// The sweep rescored an idle player's entry.
func TestRankByConservative(t *testing.T) {
	m := rankingLua(t, map[string]string{"IKEMEN_RANKING": `{"default": {"preset": "glicko2", "rank_by": "conservative", "placement": {"sets": 0}, "repeat": {"free_sets": 0}}}`})
	m.run(t, `
-- (A global clock: gopher-lua can close a main chunk's upvalue early.)
T0 = 1800000000
nk.time = function() return T0 * 1000 end
local cfg = ranking.resolve(ctx_of("a"), "g")
check(cfg.rank_by == "conservative" and cfg.conservative_factor == 2 and cfg.levels.label == "Score", "settings")
check(ranking.score(cfg, { rating = 1000 }) == 300, "a new player: 1000 - 2 x 350")
seed("g", "a", { rating = 1200, rd = 60, vol = 0.06, wins = 5, losses = 5, games = 10, last_set = T0 })
seed("g", "b", { rating = 1150, rd = 40, vol = 0.06, wins = 5, losses = 5, games = 10, last_set = T0 })
play("g", "a", "b", "a")
local ra, rb = record_of("g", "a"), record_of("g", "b")
local sa, sb = ra.rating - 2 * ra.rd, rb.rating - 2 * rb.rd
check(board.entries.a.score == math.floor(sa * 1000 + 0.5) and board.entries.b.score == math.floor(sb * 1000 + 0.5), "entry scores %s %s", board.entries.a.score, board.entries.b.score)
local r = decode(rpcs.ikemen_get_rating(ctx_of("a"), '{"game":"g"}'))
check(near(r.score, sa, 0.000001) and r.level == math.floor(sa + 0.5) and r.rank_by == "conservative" and r.rating == ra.rating and r.label == "Score", "get_rating %s", nk.json_encode(r))
check(note_of("a").level == math.floor(sa + 0.5), "the notification's level is the score's")
-- Ten idle periods later the RDs have grown: the leaderboard's first page
-- sweeps, and rescoring lowers both entries.
T0 = T0 + 70 * 86400
local lb = decode(rpcs.ikemen_leaderboard(ctx_of("c"), '{"game":"g"}'))
local na = ra.rating - 2 * ranking.rd_now(cfg, ra)
check(board.entries.a.score == math.floor(na * 1000 + 0.5) and na < sa, "rescored %s (was %s)", board.entries.a.score, math.floor(sa * 1000 + 0.5))
check(lb.records[1].level == math.floor(na + 0.5) and lb.rank_by == "conservative", "rows %s", nk.json_encode(lb.records))
local state = store["ikemen_ranking_state/g/"]
check(state ~= nil and state.value.sweep_at == T0 and state.value.sweep_cursor == "", "state %s", nk.json_encode(state and state.value))
`)
	if m.logged("logger_info", "ikemen ranked: leaderboard of g swept: 0 entries removed, 2 rescored") != 1 {
		t.Errorf("no sweep log: %q", m.logs)
	}
}

// The leaderboard's time limits: max_rd and active_days take idle players
// off at the sweep, and ikemen_get_rating takes the caller's own entry off;
// a set lists them again. A classic game never sweeps; a sweep is due
// sweep_minutes after the last one ended; a big leaderboard is swept in
// batches of 200, and each batch is claimed with a versioned write.
func TestLeaderboardTimeLimits(t *testing.T) {
	m := rankingLua(t, map[string]string{"IKEMEN_RANKING": `{"default": {"repeat": {"free_sets": 0}},
		"games": {"rd": {"preset": "glicko2", "placement": {"sets": 0}, "leaderboard": {"max_rd": 100}},
		          "idle": {"leaderboard": {"active_days": 30, "sweep_minutes": 60}}}}`})
	m.run(t, `
-- (A global clock: gopher-lua can close a main chunk's upvalue early.)
T0 = 1800000000
nk.time = function() return T0 * 1000 end
-- max_rd: two players at RD 50 play; 8 years idle takes them over 100.
seed("rd", "a", { rating = 1100, rd = 50, vol = 0.06, wins = 5, losses = 5, games = 10, last_set = T0 })
seed("rd", "b", { rating = 1000, rd = 50, vol = 0.06, wins = 5, losses = 5, games = 10, last_set = T0 })
play("rd", "a", "b", "a")
check(board.entries.a ~= nil and board.entries.b ~= nil, "listed")
local cfg = ranking.resolve(ctx_of("a"), "rd")
T0 = T0 + 400 * 7 * 86400
check(ranking.rd_now(cfg, record_of("rd", "a")) > 100, "RD over 100: %s", ranking.rd_now(cfg, record_of("rd", "a")))
local lb = decode(rpcs.ikemen_leaderboard(ctx_of("x"), '{"game":"rd"}'))
check(#lb.records == 0 and next(board.entries) == nil, "swept: %s", nk.json_encode(lb))
-- A set lists the winner again (RD back under 100? not after one set from
-- 107: still off), so it is the RD that decides, not the set alone.
play("rd", "a", "b", "a")
check(ranking.listed(cfg, record_of("rd", "a")) == (ranking.rd_now(cfg, record_of("rd", "a")) <= 100), "listed by RD")
board.entries = {}
-- active_days: the caller's get_rating takes their own entry off; the
-- sweep takes the other's.
T0 = 1800000000
play("idle", "a", "b", "a")
check(board.entries.a ~= nil and board.entries.b ~= nil, "idle: listed")
T0 = T0 + 30 * 86400
decode(rpcs.ikemen_get_rating(ctx_of("a"), '{"game":"idle"}'))
check(board.entries.a ~= nil, "30 days: still listed")
-- (That call swept: the state says when.)
local state = store["ikemen_ranking_state/idle/"].value
check(state.sweep_at == T0 and state.sweep_cursor == "", "state %s", nk.json_encode(state))
local swept_at = state.sweep_at
T0 = T0 + 1
local r = decode(rpcs.ikemen_get_rating(ctx_of("a"), '{"game":"idle"}'))
check(board.entries.a == nil and r.rank == nil, "31 days: a's own entry is off (%s)", nk.json_encode(board.entries))
check(board.entries.b ~= nil and store["ikemen_ranking_state/idle/"].value.sweep_at == swept_at, "b's stays until the next sweep")
-- The next sweep comes sweep_minutes (60) after the last ended.
T0 = T0 + 58 * 60
decode(rpcs.ikemen_leaderboard(ctx_of("x"), '{"game":"idle"}'))
check(store["ikemen_ranking_state/idle/"].value.sweep_at == swept_at and board.entries.b ~= nil, "not due")
T0 = T0 + 119
decode(rpcs.ikemen_leaderboard(ctx_of("x"), '{"game":"idle"}'))
check(store["ikemen_ranking_state/idle/"].value.sweep_at == T0 and board.entries.b == nil, "due (60 minutes after the last): b is off")
-- A set lists them again.
play("idle", "a", "b", "b")
check(board.entries.a ~= nil and board.entries.b ~= nil, "listed again")
`)
	if m.logged("logger_info", "ikemen ranked: leaderboard entry of a for idle removed (outside the leaderboard's time limits)") != 1 {
		t.Errorf("no removal log: %q", m.logs)
	}
	// Batches of 200, from a cursor of the next entry's owner (as Nakama's
	// cursors, which survive the deletions); the claim is a versioned write.
	big := rankingLua(t, map[string]string{"IKEMEN_RANKING": `{"default": {"leaderboard": {"active_days": 1}}}`})
	big.run(t, `
-- (A global clock: gopher-lua can close a main chunk's upvalue early.)
T0 = 1800000000
nk.time = function() return T0 * 1000 end
nk.leaderboard_create()
for i = 1, 250 do
    local id = string.format("p%03d", i)
    nk.leaderboard_record_write("ikemen_rating.g", id, id, (1000 + i) * 1000, 1, { v = 2, rating = 1000 + i, wins = 1, losses = 0, games = 1, last_set = T0 - 2 * 86400 })
end
nk.leaderboard_records_list = function(id, owners, limit, cursor, expiry)
    local list = {}
    for _, e in pairs(board.entries) do list[#list + 1] = e end
    table.sort(list, function(a, b) return a.score > b.score end)
    local records, started, next_cursor = {}, cursor == nil or cursor == "", nil
    for i, e in ipairs(list) do
        if not started and e.owner_id == cursor then started = true end
        if started then
            if #records == limit then next_cursor = e.owner_id break end
            e.rank = i
            records[#records + 1] = e
        end
    end
    return records, {}, next_cursor
end
local versions = {}
local write = nk.storage_write
nk.storage_write = function(writes)
    if writes[1].collection == "ikemen_ranking_state" then versions[#versions + 1] = writes[1].version end
    return write(writes)
end
decode(rpcs.ikemen_get_rating(ctx_of("x"), '{"game":"g"}'))
local left = 0
for _ in pairs(board.entries) do left = left + 1 end
local state = store["ikemen_ranking_state/g/"]
check(left == 50 and state.value.sweep_cursor ~= "" and state.value.sweep_at == nil, "first batch: %d left, %s", left, nk.json_encode(state.value))
decode(rpcs.ikemen_get_rating(ctx_of("x"), '{"game":"g"}'))
check(next(board.entries) == nil and store["ikemen_ranking_state/g/"].value.sweep_cursor == "" and store["ikemen_ranking_state/g/"].value.sweep_at == T0, "second batch")
check(versions[1] == "*" and versions[2] == state.version, "claims %s", nk.json_encode(versions))
-- A claim that loses (another call claimed the batch) sweeps nothing.
nk.leaderboard_record_write("ikemen_rating.g", "q", "q", 1000, 1, { v = 2, rating = 1000, wins = 1, losses = 0, games = 1, last_set = T0 - 2 * 86400 })
store["ikemen_ranking_state/g/"].value.sweep_at = T0 - 3600 * 2
nk.storage_write = function(writes)
    if writes[1].collection == "ikemen_ranking_state" then error("version") end
    return write(writes)
end
decode(rpcs.ikemen_leaderboard(ctx_of("x"), '{"game":"g"}'))
check(board.entries.q ~= nil, "a lost claim sweeps nothing")
`)
	// A classic game never sweeps.
	classic := rankingLua(t, nil)
	classic.run(t, `
play("g", "a", "b", "a")
decode(rpcs.ikemen_leaderboard(ctx_of("a"), '{"game":"g"}'))
decode(rpcs.ikemen_get_rating(ctx_of("a"), '{"game":"g"}'))
check(store["ikemen_ranking_state/g/"] == nil and not ranking.time_dependent(ranking.resolve(ctx_of("a"), "g")), "no sweep state")
`)
}

// The matching windows come from the ranking settings: near_range, open,
// max_old_range, and the near window widened by the player's RD (idle
// growth included) up to max_near_range; the matchmaker's GAME_CONFIG is a
// lower layer under IKEMEN_RANKING. The window stays mutual.
func TestMatchingFromSettings(t *testing.T) {
	m := loadRelayLua(t)
	b := strings.Replace(mustRead(t, "../nakama/modules/ikemen_matchmaker.lua"),
		"local GAME_CONFIG = {\n", "local GAME_CONFIG = {\n    [\"coded\"] = { elo_range = 50, open_matching = false, max_elo_range = 70 },\n    [\"both\"] = { elo_range = 50 },\n    [\"bad\"] = { elo_range = -5, bogus = 1 },\n", 1)
	m.run(t, `package.preload["ikemen_matchmaker"] = function() `+"\n"+b+"\nend")
	m.run(t, `
records = {}
package.loaded["ikemen_rating"] = { read_rating = function(user_id) return records[user_id] or { rating = 1000, games = 0 } end }
nk = require("nakama")
nk.storage_write = function() end
require("ikemen_matchmaker")
ranking = require("ikemen_ranking")
local env = { IKEMEN_RANKING = [[{"default": {"matching": {"near_range": 300, "max_old_range": 500}},
    "games": {"closed": {"matching": {"open": false}}, "both": {"matching": {"near_range": 120}},
              "g2": {"preset": "glicko2"}, "g2cap": {"preset": "glicko2", "rating": {"rd_initial": 500, "rd_max": 500}, "matching": {"max_near_range": 400}}}}]] }
local function ticket(user, game, scope, range)
    local envelope = { matchmaker_add = { query = "", string_properties = { mode = "ranked", game = game, ranked_client = "2", elo_scope = scope },
        numeric_properties = { elo_range = range or 100 } } }
    return hooks.MatchmakerAdd({ user_id = user, env = env }, envelope).matchmaker_add
end
local function window(add) local n = add.numeric_properties return n.elo_range, n.elo_lo, n.elo_hi end
records.a = { rating = 1000, games = 10 }
local r, lo, hi = window(ticket("a", "g", "near"))
check(r == 300 and lo == 700 and hi == 1300, "near_range 300: %s %s %s", r, lo, hi)
r = window(ticket("a", "g", "open"))
check(r == -1, "open")
local add = ticket("a", "closed", "open")
check(add.string_properties.elo_scope == "near" and add.numeric_properties.elo_range == 300, "open off: near")
r = window(ticket("a", "g", nil, 800))
check(r == 500, "an older game, clamped to max_old_range: %s", r)
r = window(ticket("a", "g", nil, 150))
check(r == 150, "an older game's own window: %s", r)
-- The matchmaker's GAME_CONFIG under IKEMEN_RANKING: the old names.
r = window(ticket("a", "coded", "near"))
check(r == 300, "IKEMEN_RANKING's default wins over GAME_CONFIG: %s", r)
r = window(ticket("a", "both", "near"))
check(r == 120, "the game's entry: %s", r)
local plain = function(user, game, scope, range)
    local envelope = { matchmaker_add = { query = "", string_properties = { mode = "ranked", game = game, ranked_client = "2", elo_scope = scope },
        numeric_properties = { elo_range = range or 100 } } }
    return hooks.MatchmakerAdd({ user_id = user, env = {} }, envelope).matchmaker_add
end
add = plain("a", "coded", "open")
check(add.string_properties.elo_scope == "near" and add.numeric_properties.elo_range == 50, "GAME_CONFIG alone: %s", nk.json_encode(add.numeric_properties))
check(plain("a", "coded", nil, 100).numeric_properties.elo_range == 70, "GAME_CONFIG max_elo_range")
check(plain("a", "bad", "near").numeric_properties.elo_range == 200, "a bad GAME_CONFIG value is left out")
local notes = ranking.resolve({ env = {} }, "bad").notes
check(#notes == 2 and notes[1] == 'the matchmaker\'s GAME_CONFIG["bad"].bogus: unknown field; left out'
    and notes[2] == 'the matchmaker\'s GAME_CONFIG["bad"].elo_range: -5 is less than 0; left out', "notes %s", nk.json_encode(notes))
-- widen_by_rd: a new player (RD 350) searches 350 wide; a settled one
-- (RD 80) the near_range; an idle one wider again; at most max_near_range.
-- (A global clock: gopher-lua can close a main chunk's upvalue early.)
T0 = 1800000000
nk.time = function() return T0 * 1000 end
records.n = { rating = 1000, games = 0 }
records.s = { rating = 1000, games = 50, rd = 80, vol = 0.06, last_set = T0 }
r, lo, hi = window(ticket("n", "g2", "near"))
check(r == 350 and lo == 650 and hi == 1350, "new player: %s %s %s", r, lo, hi)
check(window(ticket("s", "g2", "near")) == 200, "settled: near_range")
T0 = T0 + 10 * 365 * 86400
r = window(ticket("s", "g2", "near"))
check(r > 240 and r < 260 and r == math.floor(ranking.rd_now(ranking.resolve({ env = env }, "g2"), records.s) + 0.5), "idle 10 years: %s", r)
records.w = { rating = 1000, games = 0, rd = 500 }
check(window(ticket("w", "g2cap", "near")) == 400, "max_near_range")
-- Mutual: both clauses on every ranked ticket.
add = ticket("n", "g2", "near")
check(add.query:find("-properties.elo_lo:>1000", 1, true) and add.query:find("-properties.elo_hi:<1000", 1, true), "mutual: %s", add.query)
`)
}

// Values that do not fit together fall back, with a reason, and the log
// lines name Glicko-2, the conservative score, the time limits, the
// matching windows and the repeat limit.
func TestGlicko2SettingsProblems(t *testing.T) {
	m := rankingLua(t, map[string]string{"IKEMEN_RANKING": `{"default": {"preset": "glicko2"},
		"games": {
			"elo": {"preset": "classic_elo", "rank_by": "conservative", "leaderboard": {"max_rd": 100}, "matching": {"widen_by_rd": true}},
			"rd": {"rating": {"rd_initial": 100, "rd_min": 150, "rd_max": 80}, "matching": {"near_range": 300, "max_near_range": 250}, "leaderboard": {"max_rd": 50}},
			"upset": {"rating": {"upset_loss": "regular", "volatility": 0.5, "tau": 2}, "conservative_factor": 4, "leaderboard": {"active_days": 0, "sweep_minutes": 1}, "repeat": {"factor": 2, "min_weight": 0}},
			"full": {"rank_by": "conservative", "conservative_factor": 3, "leaderboard": {"max_rd": 150, "active_days": 30},
			         "matching": {"open": false, "max_old_range": 400}, "repeat": {"free_sets": 1, "window_hours": 12, "factor": 0.25, "min_weight": 0.05},
			         "rating": {"rating_period_days": 0}}}}`})
	m.run(t, `
local e = ranking.resolve(ctx_of("x"), "elo")
check(e.rank_by == "rating" and e.leaderboard.max_rd == nil and e.matching.widen_by_rd == false, "elo %s", nk.json_encode(e.matching))
local rd = ranking.resolve(ctx_of("x"), "rd")
check(rd.rating.rd_min == 100 and rd.rating.rd_max == 100 and rd.matching.max_near_range == 300 and rd.leaderboard.max_rd == 100, "rd %s", nk.json_encode(rd.rating))
local u = ranking.resolve(ctx_of("x"), "upset")
check(u.rating.upset_loss == "elo" and u.rating.volatility == 0.06 and u.rating.tau == 0.5 and u.conservative_factor == 2 and u.leaderboard.active_days == nil
    and u.leaderboard.sweep_minutes == 60 and u["repeat"].factor == 0.5 and u["repeat"].min_weight == 0.1, "upset %s", nk.json_encode(u.rating))
local f = ranking.resolve(ctx_of("x"), "full")
check(f.rank_by == "conservative" and f.leaderboard.max_rd == 150 and f.matching.open == false and f["repeat"].window_hours == 12 and ranking.time_dependent(f), "full")
`)
	for _, want := range []string{
		`ikemen ranking: game "elo": rank_by "conservative" needs rating.system glicko2; ranked by rating`,
		`ikemen ranking: game "elo": leaderboard.max_rd needs rating.system glicko2; no RD limit`,
		`ikemen ranking: game "elo": matching.widen_by_rd needs rating.system glicko2; not widened`,
		`ikemen ranking: game "rd": rating.rd_min 150 is more than rd_initial 100; using 100`,
		`ikemen ranking: game "rd": rating.rd_max 80 is less than rd_initial 100; using 100`,
		`ikemen ranking: game "rd": matching.max_near_range 250 is less than near_range 300; using 300`,
		`ikemen ranking: game "rd": leaderboard.max_rd 50 is less than rating.rd_min 100, so nobody could be listed; using 100`,
		`ikemen ranking: game "upset": rating.upset_loss "regular" is for the elo system; glicko2 has no upset rule`,
		`ikemen ranking: IKEMEN_RANKING: games["upset"].rating.volatility: 0.5 is more than 0.2; using 0.06 (from the preset glicko2)`,
		`ikemen ranking: IKEMEN_RANKING: games["upset"].rating.tau: 2 is more than 1.2; using 0.5 (from the preset glicko2)`,
		`ikemen ranking: IKEMEN_RANKING: games["upset"].conservative_factor: 4 is more than 3; using 2 (from the preset glicko2)`,
		`ikemen ranking: IKEMEN_RANKING: games["upset"].leaderboard.active_days: 0 is less than 1; left out (none, from the preset glicko2)`,
		`ikemen ranking: IKEMEN_RANKING: games["upset"].leaderboard.sweep_minutes: 1 is less than 5; using 60 (from the preset glicko2)`,
		`ikemen ranking: IKEMEN_RANKING: games["upset"].repeat.factor: 2 is more than 1; using 0.5 (from the preset glicko2)`,
		`ikemen ranking: IKEMEN_RANKING: games["upset"].repeat.min_weight: 0 is less than 0.01; using 0.1 (from the preset glicko2)`,
	} {
		if m.logged("logger_warn", want) != 1 {
			t.Errorf("no warning %q", want)
		}
	}
	for _, want := range []string{
		`ikemen ranking: default: Glicko-2 (start 1000, scale 400, RD 350 for a new player, 30 to 350, volatility 0.06, tau 0.5, RD grows every 7 idle days); levels: the ratings, labelled "Rating"; matching: near 200, widened by RD up to 600, open on; repeat limit: 3 sets against one opponent within 24 hours count fully, then each 0.5 times the one before (at least 0.1); placement: 5 sets (not on the leaderboard meanwhile); no titles`,
		`ikemen ranking: game "elo": classic Elo (start 1000, K 32, scale 400); levels: the ratings, labelled "Rating"; no titles`,
		`ikemen ranking: game "full": Glicko-2 (start 1000, scale 400, RD 350 for a new player, 30 to 350, volatility 0.06, tau 0.5, RD does not grow while idle); levels: the scores, labelled "Score"; ranked by rating less 3 RD; listed after a set within 30 days; listed while RD is at most 150; matching: near 200, widened by RD up to 600, open off, older games at most 400; repeat limit: 1 set against one opponent within 12 hours counts fully, then each 0.25 times the one before (at least 0.05); placement: 5 sets (not on the leaderboard meanwhile); no titles`,
	} {
		if m.logged("logger_info", want) != 1 {
			t.Errorf("no line %q", want)
		}
	}
	if t.Failed() {
		t.Logf("logs:\n%s", strings.Join(m.logs, "\n"))
	}
}

// Simulation: 200 players with a hidden skill play 20,000 sets against
// random opponents, the winner drawn from the skill gap. The ratings must
// find the order of the skills (Spearman's rank correlation at least 0.9)
// under classic Elo and under Glicko-2, and classic Elo keeps the sum of
// the ratings.
func TestRankingConvergence(t *testing.T) {
	m := rankingLua(t, nil)
	m.run(t, `
local seed = 12345
local function rnd() seed = (seed * 16807) % 2147483647; return seed / 2147483647 end
local function gauss() return math.sqrt(-2 * math.log(rnd())) * math.cos(2 * math.pi * rnd()) end
local function ranks(values)
    local idx = {}
    for i = 1, #values do idx[i] = i end
    table.sort(idx, function(a, b) return values[a] < values[b] end)
    local r = {}
    for pos, i in ipairs(idx) do r[i] = pos end
    return r
end
local function spearman(x, y)
    local rx, ry = ranks(x), ranks(y)
    local n, d2 = #x, 0
    for i = 1, n do d2 = d2 + (rx[i] - ry[i]) ^ 2 end
    return 1 - 6 * d2 / (n * (n * n - 1))
end
results = {}
for _, preset in ipairs({ "classic_elo", "glicko2" }) do
    local cfg = ranking.resolve({ env = { IKEMEN_RANKING = '{"default":{"preset":"' .. preset .. '"}}' } }, "g")
    local skill, players = {}, {}
    for i = 1, 200 do
        skill[i] = 1000 + 200 * gauss()
        players[i] = { rating = 1000, games = 0 }
    end
    local now = 1800000000
    for _ = 1, 20000 do
        local a = math.floor(rnd() * 200) + 1
        local b = math.floor(rnd() * 199) + 1
        if b >= a then b = b + 1 end
        local pa = 1 / (1 + 10 ^ ((skill[b] - skill[a]) / 400))
        local w, l = a, b
        if rnd() >= pa then w, l = b, a end
        local pw, pl = players[w], players[l]
        if preset == "glicko2" then
            local nw, nl = ranking.glicko2_changes(cfg, pw, pl, now)
            pw.rating, pw.rd, pw.vol = nw.rating, nw.rd, nw.vol
            pl.rating, pl.rd, pl.vol = nl.rating, nl.rd, nl.vol
            pw.last_set, pl.last_set = now, now
        else
            local gain, loss = ranking.elo_changes(cfg.rating, pw.rating, pl.rating, pw.games, pl.games)
            pw.rating = pw.rating + gain
            pl.rating = ranking.after_loss(cfg.rating, pl.rating, loss)
        end
        pw.games, pl.games = pw.games + 1, pl.games + 1
        now = now + 60
    end
    local ratings, sum = {}, 0
    for i = 1, 200 do
        ratings[i] = players[i].rating
        sum = sum + players[i].rating
    end
    local rho = spearman(skill, ratings)
    results[#results + 1] = string.format("%s %.4f", preset, rho)
    check(rho >= 0.9, "%s: Spearman %.4f", preset, rho)
    for i = 1, 200 do check(ratings[i] == ratings[i], "%s: a rating that is not a number", preset) end
    if preset == "classic_elo" then
        check(math.abs(sum - 200000) < 0.000001, "classic Elo keeps the sum: %.9f", sum)
    end
end
`)
	t.Logf("Spearman: %s", luaStrings(m, "results"))
}

// luaStrings is the global Lua list of strings name, joined.
func luaStrings(m *relayLua, name string) string {
	var out []string
	if tbl, ok := m.l.GetGlobal(name).(*lua.LTable); ok {
		tbl.ForEach(func(_, v lua.LValue) { out = append(out, v.String()) })
	}
	return strings.Join(out, ", ")
}
