package main

// Ladder points (nakama/modules/ikemen_ranking.lua, phase 4): the points
// object, rank_by points, the upset bonus, tier floors on points, the
// metals_points tier preset, the ladder_points preset, levels made from
// points, and the hidden Elo rating that matching keeps using. Run with
// gopher-lua on the stand-ins of nakama_titles_test.go.

import (
	"strings"
	"testing"
)

const ladderRanking = `{"default": {"preset": "ladder_points"}}`

// The ladder_points preset and the metals_points tier preset, exactly; a
// points object turning points on with the defaults, and false turning
// them off; the label under rank_by points.
func TestPointsPresets(t *testing.T) {
	m := rankingLua(t, nil)
	m.run(t, `
local function cfg_of(text, game) return ranking.resolve({ env = { IKEMEN_RANKING = text } }, game or "g") end
local c = cfg_of('{"default":{"preset":"ladder_points"}}')
local p = c.points
check(p.start == 0 and p.win == 20 and p.loss == 10 and p.upset_bonus_per_100 == 2 and p.upset_bonus_max == 10 and p.floor == 0, "points %s", nk.json_encode(p))
check(c.rank_by == "points" and c.levels.label == "LP" and c.levels.start == nil and c.placement.sets == 3 and c.placement.hidden == false, "ladder %s", nk.json_encode(c.placement))
check(c.rating.system == "elo" and c.rating.upset_loss == "elo" and c.rating.k_factor == 32, "hidden classic Elo %s", nk.json_encode(c.rating))
check(c["repeat"].free_sets == 3 and c["repeat"].window_hours == 24 and c["repeat"].factor == 0.5 and c["repeat"].min_weight == 0.1, "repeat")
local t = c.tiers
check(t.by == "score" and t.divisions == 3 and t.demotion_buffer == 0 and t.promotion_protect_sets == 0 and t.tier_floor == true and t.name_format == "{tier} {division}", "metals_points %s", nk.json_encode(t))
local mins = {}
for i, tier in ipairs(t.list) do mins[i] = tier.key .. ":" .. tostring(tier.min) end
check(table.concat(mins, ",") == "bronze:nil,silver:100,gold:300,platinum:600,diamond:1000", "tiers %s", table.concat(mins, ","))
-- Steps: Bronze (the floor, one), Silver and Gold and Platinum 3 each,
-- Diamond one.
local names = {}
for i, st in ipairs(c.tier_data.steps) do names[i] = st.name .. "@" .. st.floor end
check(#c.tier_data.steps == 11 and names[2] == "Silver III@100" and names[5] == "Gold III@300" and names[11] == "Diamond@1000", "steps %s", table.concat(names, ", "))
-- The tier preset on its own, and the points object on classic Elo.
local alone = cfg_of('{"default":{"tiers":{"preset":"metals_points"}}}')
check(alone.tiers.tier_floor == true and alone.tiers.list[3].min == 300 and alone.points == nil and alone.rank_by == "rating", "metals_points alone")
local on = cfg_of('{"default":{"points":{}}}')
check(on.points ~= nil and on.points.win == 20 and on.points.start == 0 and on.rank_by == "rating" and on.levels.label == "Rating", "points {} %s", nk.json_encode(on.points))
local tuned = cfg_of('{"default":{"preset":"ladder_points","points":{"win":25,"loss":12}}}')
check(tuned.points.win == 25 and tuned.points.loss == 12 and tuned.points.upset_bonus_max == 10, "merged %s", nk.json_encode(tuned.points))
-- A game turns the default's points off with false; another starts from
-- its own preset.
local split = '{"default":{"preset":"ladder_points"},"games":{"off":{"points":false},"elo":{"preset":"classic_elo"}}}'
local off = cfg_of(split, "off")
-- false also drops what the preset gives only for points: rank_by points,
-- the LP label and the metals_points tiers, named in one note.
local off_note = 'points false also leaves out the ladder_points preset\'s rank_by "points" (ranked by rating), the label "LP" and the metals_points tiers'
check(off.points == nil and off.rank_by == "rating" and off.levels.label == "Rating" and off.tiers == nil and off.tier_data == nil and #off.notes == 1 and off.notes[1] == off_note, "off %s", nk.json_encode(off.notes))
local own_off = cfg_of('{"default":{"preset":"ladder_points","points":false}}')
check(own_off.points == nil and own_off.rank_by == "rating" and own_off.levels.label == "Rating" and own_off.tiers == nil and own_off.notes[1] == off_note, "preset with false %s", nk.json_encode(own_off.notes))
-- What the entry sets itself stays: its own tiers and label.
local kept = cfg_of('{"default":{"preset":"ladder_points","points":false,"tiers":{"preset":"metals"},"levels":{"label":"Ki"}}}')
check(kept.rank_by == "rating" and kept.levels.label == "Ki" and kept.tiers.list[2].min == 1000 and #kept.notes == 1 and kept.notes[1] == 'points false also leaves out the ladder_points preset\'s rank_by "points" (ranked by rating)', "kept %s", nk.json_encode(kept.notes))
-- An IKEMEN_LEVELS that names no label for the game keeps LP (its parser
-- fills in "Rating"); a label of its own replaces it.
local function with_levels(lv, game) return ranking.resolve({ env = { IKEMEN_RANKING = '{"default":{"preset":"ladder_points"}}', IKEMEN_LEVELS = lv } }, game or "g") end
local other = with_levels('{"games":{"other":{"start":100,"top":10000,"label":"Rank"}}}')
check(other.levels.label == "LP" and other.sources["levels.label"] == "the preset ladder_points", "IKEMEN_LEVELS of another game: %s from %s", other.levels.label, tostring(other.sources["levels.label"]))
check(with_levels('{"games":{"g":{"start":100,"top":10000}}}').levels.label == "LP", "IKEMEN_LEVELS without a label")
check(with_levels('{"games":{"g":{"start":100,"top":10000,"label":"Rank"}}}').levels.label == "Rank", "IKEMEN_LEVELS label")
local score = ranking.resolve({ env = { IKEMEN_RANKING = '{"default":{"preset":"glicko2","rank_by":"conservative"}}', IKEMEN_LEVELS = '{"games":{"other":{"label":"Rank"}}}' } }, "g")
check(score.levels.label == "Score", "Score with IKEMEN_LEVELS of another game: %s", score.levels.label)
check(cfg_of(split, "elo").points == nil and cfg_of(split, "elo").rank_by == "rating" and #cfg_of(split, "elo").notes == 0, "elo")
-- Classic ranked by points with no label: LP; a label given is kept.
local named = cfg_of('{"default":{"points":{},"rank_by":"points"}}')
check(named.rank_by == "points" and named.levels.label == "LP", "label %s", named.levels.label)
check(cfg_of('{"default":{"points":{},"rank_by":"points","levels":{"label":"Ladder"}}}').levels.label == "Ladder", "own label")
`)
}

// Problems: rank_by points without points, a floor above start, a points
// value that is not an object, a field out of range, an unknown field.
func TestPointsProblems(t *testing.T) {
	m := rankingLua(t, map[string]string{"IKEMEN_RANKING": `{"default": {"preset": "ladder_points", "points": {"win": 2000, "flor": 5}},
		"games": {"nopoints": {"preset": "classic_elo", "rank_by": "points"},
		          "floor": {"points": {"start": 50, "floor": 80}},
		          "bad": {"preset": "classic_elo", "points": 5},
		          "classic": {"preset": "classic_elo", "points": {"loss": -1}}}}`})
	m.run(t, `
local c = ranking.resolve(ctx_of("a"), "g")
check(c.points.win == 20, "win out of range: the preset's %s", c.points.win)
c = ranking.resolve(ctx_of("a"), "nopoints")
check(c.rank_by == "rating" and c.points == nil and c.levels.label == "Rating", "no points: by rating")
c = ranking.resolve(ctx_of("a"), "floor")
check(c.points.floor == 50 and c.points.start == 50, "floor above start: %s", nk.json_encode(c.points))
c = ranking.resolve(ctx_of("a"), "bad")
check(c.points == nil, "points 5 turns nothing on")
`)
	for _, want := range []string{
		`IKEMEN_RANKING: default.points.win: 2000 is more than 1000; using 20 (from the preset ladder_points)`,
		`IKEMEN_RANKING: default.points.flor: unknown field (did you mean floor?); left out`,
		`IKEMEN_RANKING: games["bad"].points: 5 is not an object (or false for none); left out`,
		`IKEMEN_RANKING: games["classic"].points.loss: -1 is less than 0; using 10 (from the points defaults)`,
		`game "nopoints": rank_by "points" needs a points object; ranked by rating`,
		`game "floor": points.floor 80 is more than points.start 50; using 50`,
	} {
		if m.logged("logger_warn", want) != 1 {
			t.Errorf("no warning %q", want)
		}
	}
	for _, want := range []string{
		`ikemen ranking: default: ladder points (start 0, a win +20, a loss -10, an upset bonus of 2 per 100 rating points up to 10, floor 0), ranked by points; matched by classic Elo (start 1000, K 32, scale 400); levels: the points, labelled "LP"; repeat limit: 3 sets against one opponent within 24 hours count fully, then each 0.5 times the one before (at least 0.1); tiers by points: Bronze, Silver 100, Gold 300, Platinum 600, Diamond 1,000; 3 divisions, a tier reached is kept, and so are its points; placement: 3 sets (on the leaderboard); no titles`,
	} {
		if m.logged("logger_info", want) != 1 {
			t.Errorf("no log line %q\nlogs: %q", want, m.logs)
		}
	}
	if m.logged("logger_info", `game "floor": ladder points (start 50,`) != 1 {
		t.Errorf("no line for the floor game: %q", m.logs)
	}
}

// The maths: win and loss, the upset bonus and its cap, the weight, the
// floor, the tier floor from tier_best (only with tier_floor, rank_by
// points and tiers by score or level), and points already below a floor;
// levels from points, plain and exponential.
func TestPointsMaths(t *testing.T) {
	m := rankingLua(t, nil)
	m.run(t, `
local function cfg_of(text) return ranking.resolve({ env = { IKEMEN_RANKING = text } }, "g") end
local c = cfg_of('{"default":{"preset":"ladder_points"}}')
local function pc(w, l, weight) local a, b = ranking.points_changes(c, w, l, weight) return a .. "/" .. b end
check(pc({ rating = 1000 }, { rating = 1000 }) == "20/0", "new players: %s", pc({ rating = 1000 }, { rating = 1000 }))
check(pc({ rating = 1000, points = 40 }, { rating = 1000, points = 40 }) == "60/30", "equal")
-- The bonus: 2 per 100 below the loser, rounded down, at most 10.
check(ranking.upset_bonus(c, 1000, 1300) == 6 and ranking.upset_bonus(c, 1000, 1349) == 6 and ranking.upset_bonus(c, 1000, 1700) == 10
    and ranking.upset_bonus(c, 1300, 1000) == 0 and ranking.upset_bonus(c, 1000, 1150) == 3, "bonus")
check(pc({ rating = 1000, points = 0 }, { rating = 1300, points = 50 }) == "26/40", "an upset: +26")
-- The weight: half of 20 and 10; a quarter of 10 is 2.5, rounded up.
check(pc({ rating = 1000, points = 40 }, { rating = 1000, points = 40 }, 0.5) == "50/35", "weight 0.5: %s", pc({ rating = 1000, points = 40 }, { rating = 1000, points = 40 }, 0.5))
check(pc({ rating = 1000, points = 40 }, { rating = 1000, points = 40 }, 0.25) == "45/37", "weight 0.25: %s", pc({ rating = 1000, points = 40 }, { rating = 1000, points = 40 }, 0.25))
-- The floor (0), and the tier floor: a Gold player never drops below 300.
check(pc({ rating = 1000 }, { rating = 1000, points = 4 }) == "20/0", "floor 0")
local gold = { rating = 1000, points = 305, tier_best = "gold" }
check(ranking.points_floor(c, gold) == 300 and pc({ rating = 1000 }, gold) == "20/300", "Gold floor")
check(pc({ rating = 1000 }, { rating = 1000, points = 1500, tier_best = "diamond" }) == "20/1490" and ranking.points_floor(c, { tier_best = "diamond" }) == 1000, "Diamond floor")
check(ranking.points_floor(c, { tier_best = "bronze" }) == 0 and ranking.points_floor(c, { tier_best = "wood" }) == 0, "Bronze, an unknown key")
-- Points already below a floor (settings changed) never rise.
check(pc({ rating = 1000 }, { rating = 1000, points = 290, tier_best = "gold" }) == "20/290", "below the floor already")
-- No tier floor without tier_floor, or with tiers by rating, or when the
-- game is not ranked by points.
local loose = cfg_of('{"default":{"preset":"ladder_points","tiers":{"preset":"metals_points","tier_floor":false}}}')
check(ranking.points_floor(loose, gold) == 0, "tier_floor false")
local by_rating = cfg_of('{"default":{"preset":"ladder_points","tiers":{"preset":"metals","by":"rating","tier_floor":true}}}')
check(ranking.points_floor(by_rating, { tier_best = "gold" }) == 0, "tiers by rating")
local tracked = cfg_of('{"default":{"points":{"floor":7,"start":10},"tiers":{"preset":"metals_points"}}}')
check(ranking.points_floor(tracked, gold) == 7, "not ranked by points: points.floor only")
-- Tiers by level, plain levels: the level is the points, so Gold at 300.
local by_level = cfg_of('{"default":{"preset":"ladder_points","tiers":{"preset":"metals_points","by":"level"}}}')
check(ranking.points_floor(by_level, gold) == 300, "by level: %s", ranking.points_floor(by_level, gold))
-- Score and levels.
check(ranking.score(c, { rating = 1234, points = 77 }) == 77 and ranking.score(c, { rating = 1234 }) == 0, "score")
check(ranking.level_of(c, 325) == 325 and ranking.level_inverse(c, 325) == 325 and ranking.origin(c) == 0, "plain levels")
local started = cfg_of('{"default":{"preset":"ladder_points","points":{"start":500}}}')
check(ranking.level_of(started, 500) == 500 and ranking.score(started, {}) == 500, "start 500")
local expo = cfg_of('{"default":{"preset":"ladder_points","points":{"start":100},"levels":{"start":1000,"top":1000000,"span":900}}}')
check(ranking.level_of(expo, 100) == 1000 and ranking.level_of(expo, 1000) == 1000000 and ranking.level_of(expo, 550) == 31623, "exponential %s", ranking.level_of(expo, 550))
check(near(ranking.level_inverse(expo, 31623), 550, 0.01), "inverse")
`)
}

// A ladder through the claims: points in the records, the answers and the
// notifications; placing players listed after placed ones; the tier from
// points, a promotion, and the Gold floor holding through losses; the
// leaderboard sorted by points; get_rating, the leaderboard, the info and
// the moderators' list; the matchmaker using the hidden rating.
func TestPointsSettlement(t *testing.T) {
	m := rankingLua(t, map[string]string{"IKEMEN_RANKING": ladderRanking})
	m.run(t, `
local answer, id = play("g", "a", "b", "a")
local na, nb = note_of("a"), note_of("b")
check(na.points_before == 0 and na.points == 20 and na.label == "LP" and na.level_before == 0 and na.level == 20 and na.change_text == "+20", "a %s", nk.json_encode(na))
check(nb.points_before == 0 and nb.points == 0 and nb.level == 0 and nb.change_text == "+0" and na.placement.played == 1 and na.placement.needed == 3, "b %s", nk.json_encode(nb))
check(near(na.rating, 1016) and near(nb.rating, 984), "the hidden Elo: %s %s", na.rating, nb.rating)
check(answer.result.points_before == 0 and answer.result.points == 0 and answer.level_text == "0" and answer.opponent_level == 20 and answer.label == "LP", "b's answer %s", nk.json_encode(answer))
local set = store["ikemen_ranked_sets/" .. id .. "/"].value
check(set.results.a.points == 20 and set.results.a.points_before == 0 and set.results.b.points == 0, "kept %s", nk.json_encode(set.results))
check(record_of("g", "a").points == 20 and record_of("g", "b").points == 0, "records")
-- Placing players are listed (placement not hidden), with score 0.
check(board.entries.a.score == 0 and board.entries.b.score == 0 and board.entries.a.metadata.points == 20, "placing entries %s", nk.json_encode(board.entries.a))
-- A claim sent again: the kept points.
local again = decode(rpcs.ikemen_submit_result(ctx_of("a"), nk.json_encode({ match_id = id, winner = "a" })))
check(again.result.points == 20 and again.result.points_before == 0 and again.level_text == "20", "again %s", nk.json_encode(again))
-- A player near Gold: a promotion, then the Gold floor holds.
local hash = ranking.resolve(ctx_of("a"), "g").tier_data.hash
seed("g", "p", { rating = 1000, points = 290, wins = 15, losses = 5, games = 20, tier = "silver:2", tier_cfg = hash, tier_best = "silver" })
seed("g", "q", { rating = 1000, points = 200, wins = 10, losses = 10, games = 20, tier = "silver:1", tier_cfg = hash, tier_best = "silver" })
play("g", "p", "q", "p")
local np = note_of("p")
check(np.points == 310 and np.tier == "Gold III" and np.promoted == true and np.tier_before == "Silver I" and np.next_tier == "Gold II" and np.next_tier_level_text == "400", "promoted %s", nk.json_encode(np))
check(record_of("g", "p").tier_best == "gold", "tier_best")
play("g", "p", "q", "q")
np = note_of("p")
check(np.points == 300 and np.tier == "Gold III" and np.demoted == nil and np.tier_progress == 0, "one loss: %s", nk.json_encode(np))
play("g", "p", "q", "q")
np = note_of("p")
check(np.points == 300 and np.points_before == 300 and np.tier == "Gold III" and np.demoted == nil and np.change_text == "+0", "the Gold floor: %s", nk.json_encode(np))
check(np.weight == nil, "3 sets of the pair count fully")
play("g", "p", "q", "q")
np = note_of("p")
check(np.points == 300 and np.weight == 0.5, "the 4th: weight 0.5, still 300: %s", nk.json_encode(np))
local nq = note_of("q")
check(nq.points == nq.points_before + 10 and nq.weight == 0.5, "q's damped win: +10 %s", nk.json_encode(nq))
-- The leaderboard's score is the points; it sorts by them.
check(board.entries.p.score == 300000 and board.entries.q.score == nq.points * 1000, "scores %s %s", board.entries.p.score, board.entries.q.score)
local r = decode(rpcs.ikemen_get_rating(ctx_of("p"), '{"game":"g"}'))
check(r.points == 300 and r.score == 300 and r.rank_by == "points" and r.system == "elo" and r.level == 300 and r.label == "LP" and r.tier == "Gold III" and r.rank == 1, "get_rating %s", nk.json_encode(r))
check(r.rating ~= 300 and r.stats.peak_level == 310, "rating stays the hidden Elo; peak from points %s", nk.json_encode(r))
local lb = decode(rpcs.ikemen_leaderboard(ctx_of("a"), '{"game":"g"}'))
check(lb.rank_by == "points" and lb.label == "LP" and lb.records[1].user_id == "p" and lb.records[1].level_text == "300" and lb.records[1].tier == "Gold III", "leaderboard %s", nk.json_encode(lb.records[1]))
check(lb.records[2].user_id == "q" and lb.mine.user_id == "a" and lb.mine.placement.played == 1, "rows %s", nk.json_encode(lb))
local info = decode(rpcs.ikemen_ranking_info(ctx_of("a"), '{"game":"g"}'))
check(info.system == "elo" and info.system_name == "ladder points" and info.rank_by == "points" and info.label == "LP" and info.points.win == 20
    and info.points.loss == 10 and info.points.upset_bonus_max == 10 and info.tier_floor == true and info.levels.start_text == "0", "info %s", nk.json_encode(info))
check(info.tiers[2].min_level_text == "100" and info.tiers[3].min_value == 300 and info.tiers[5].min_level_text == "1,000", "info tiers %s", nk.json_encode(info.tiers))
-- An upset win: +20 and 2 per 100 rating points below the loser.
seed("g", "u", { rating = 900, points = 50, wins = 3, losses = 3, games = 6 })
seed("g", "v", { rating = 1300, points = 120, wins = 3, losses = 3, games = 6 })
play("g", "u", "v", "u")
check(note_of("u").points == 78 and note_of("v").points == 110, "upset: %s %s", note_of("u").points, note_of("v").points)
-- The moderators' list shows the points.
require("ikemen_moderation")
local list = decode(rpcs.ikemen_ranked_list({ env = server_env }, '{"match_id":"set-g-6"}'))
local by = {}
for _, pl in ipairs(list.sets[1].players) do by[pl.user_id] = pl end
check(by.u.result.points == 78 and by.u.result.points_before == 50 and by.u.level_text == "78", "moderators %s", nk.json_encode(list.sets[1].players))
-- Matching uses the hidden rating, never the points.
require("ikemen_matchmaker")
local envelope = { matchmaker_add = { query = "+properties.game:g", string_properties = { mode = "ranked", game = "g", ranked_client = "2", elo_scope = "near" },
    numeric_properties = { elo = 5 } } }
local add = hooks.MatchmakerAdd(ctx_of("v"), envelope).matchmaker_add
check(add.numeric_properties.elo == math.floor(record_of("g", "v").rating + 0.5) and add.string_properties.rank_level == "110" and add.string_properties.rank_label == "LP", "ticket %s %s", nk.json_encode(add.numeric_properties), nk.json_encode(add.string_properties))
`)
}

// Points tracked in a game ranked by rating: they come in the answers, but
// the levels and the leaderboard stay the rating's.
func TestPointsTrackedOnly(t *testing.T) {
	m := rankingLua(t, map[string]string{"IKEMEN_RANKING": `{"default": {"points": {"start": 100}}}`})
	m.run(t, `
play("g", "a", "b", "a")
local na = note_of("a")
check(na.points_before == 100 and na.points == 120 and na.label == "Rating" and na.level == 1016 and note_of("b").points == 90, "note %s", nk.json_encode(na))
check(board.entries.a.score == 1016000 and board.entries.a.metadata.points == 120, "entry %s", nk.json_encode(board.entries.a))
local r = decode(rpcs.ikemen_get_rating(ctx_of("a"), '{"game":"g"}'))
check(r.points == 120 and r.score == nil and r.rank_by == "rating" and r.level == 1016, "get_rating %s", nk.json_encode(r))
`)
	if m.logged("logger_info", `ikemen ranking: default: classic Elo (start 1000, K 32, scale 400); ladder points (start 100, a win +20, a loss -10, an upset bonus of 2 per 100 rating points up to 10, floor 0), not ranked by them; levels: the ratings, labelled "Rating"; no titles`) != 1 {
		t.Errorf("no log line: %q", m.logs)
	}
	if !strings.Contains(strings.Join(m.logs, "\n"), "ladder points") {
		t.Errorf("logs: %q", m.logs)
	}
}
