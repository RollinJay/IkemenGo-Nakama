package main

// Tiers and placement (nakama/modules/ikemen_ranking.lua, IKEMEN_RANKING's
// tiers, placement, min_tier and show_tier_as_title) and what the rating
// module (ikemen_rating.lua), the matchmaker and the moderators' list do
// with them, run with gopher-lua on the stand-ins of
// nakama_relay_lua_test.go and nakama_titles_test.go.

import (
	"strings"
	"testing"
)

// metalsRanking is classic Elo with the metals tiers, an apex tier
// (Legend: Master's floor and the top 2) and an announcement.
const metalsRanking = `{"default": {"tiers": {"preset": "metals", "list": [
	{"key": "bronze", "name": "Bronze"}, {"key": "silver", "name": "Silver", "min": 1000},
	{"key": "gold", "name": "Gold", "min": 1100, "announce": "Welcome to {tier}!"}, {"key": "platinum", "name": "Platinum", "min": 1200},
	{"key": "diamond", "name": "Diamond", "min": 1325}, {"key": "master", "name": "Master", "min": 1475},
	{"key": "legend", "name": "Legend", "min": 1475, "top": 2, "announce": "You are a {tier}!"}]}}}`

// saiyanTiers is the optional HDBZ tier ladder (spec §4.2), by Power level.
const saiyanTiers = `{"by": "level", "demotion_buffer": 25, "promotion_protect_sets": 2,
	"list": [{"key":"earthling","name":"Earthling"},
	         {"key":"saiyan","name":"Saiyan","min":9001},
	         {"key":"elite","name":"Saiyan Elite","min":100000},
	         {"key":"ssj","name":"Super Saiyan","min":1000000,"announce":"You transformed into {tier}!"},
	         {"key":"ssj2","name":"Super Saiyan 2","min":10000000},
	         {"key":"ssj3","name":"Super Saiyan 3","min":100000000},
	         {"key":"ssjg","name":"Super Saiyan God","min":1000000000}]}`

// The steps of the metals preset: floors, names, one division for the
// floor tier and the highest; Legend is an apex tier.
func TestTiersSteps(t *testing.T) {
	m := rankingLua(t, map[string]string{"IKEMEN_RANKING": metalsRanking})
	m.run(t, `
local cfg = ranking.resolve(ctx_of("x"), nil)
local td = cfg.tier_data
check(td ~= nil and #td.steps == 14 and #td.apex == 1 and #td.hash == 8, "steps %d", td and #td.steps or -1)
local want = {
    { "Bronze", -math.huge }, { "Silver III", 1000 }, { "Silver II", 1033.333 }, { "Silver I", 1066.667 },
    { "Gold III", 1100 }, { "Gold II", 1133.333 }, { "Gold I", 1166.667 },
    { "Platinum III", 1200 }, { "Platinum II", 1241.667 }, { "Platinum I", 1283.333 },
    { "Diamond III", 1325 }, { "Diamond II", 1375 }, { "Diamond I", 1425 }, { "Master", 1475 },
}
for i, w in ipairs(want) do
    local st = td.steps[i]
    check(st.name == w[1] and (st.floor == w[2] or near(st.floor, w[2], 0.001)), "step %d: %s %s", i, st.name, tostring(st.floor))
end
check(td.apex[1].name == "Legend" and td.apex[1].top == 2 and td.apex[1].floor == 1475, "apex")
-- The same tiers give the same fingerprint; another list another one.
local other = ranking.resolve({ env = { IKEMEN_RANKING = '{"default":{"tiers":{"preset":"metals","demotion_buffer":30}}}' } }, nil)
check(other.tier_data.hash ~= td.hash and #other.tier_data.steps == 14, "fingerprint")
-- A two-division name format and division names.
local named = ranking.resolve({ env = { IKEMEN_RANKING = '{"default":{"tiers":{"divisions":2,"division_names":["Low","Mid","High"],"name_format":"{division} {tier}","list":[{"key":"a","name":"A"},{"key":"b","name":"B","min":1000},{"key":"c","name":"C","min":1100,"divisions":3},{"key":"d","name":"D","min":1300}]}}}' } }, nil)
local names = {}
for _, st in ipairs(named.tier_data.steps) do names[#names + 1] = st.name end
check(table.concat(names, ",") == "A,Mid B,High B,Low C,Mid C,High C,D", "names %s", table.concat(names, ","))
`)
}

// A player's tier after each set: the buffer keeps a first loss in Silver
// III, a promotion is protected for promotion_protect_sets sets, a
// demotion goes past the buffer, tier_floor keeps the best tier reached,
// min_sets holds a player one tier lower, and changed tiers recompute.
func TestTiersHysteresis(t *testing.T) {
	m := rankingLua(t, map[string]string{"IKEMEN_RANKING": metalsRanking})
	m.run(t, `
local cfg = ranking.resolve(ctx_of("x"), nil)
local function after(before, rating, games)
    local a = {}
    for k, v in pairs(before) do a[k] = v end
    a.rating, a.games = rating, games
    local change = ranking.update_tier(cfg, a, before)
    return a, change
end
local new = { rating = 1000, games = 0 }
check(ranking.tier_view(cfg, new).name == "Silver III", "a new player is Silver III")
local r1, c1 = after(new, 984, 1)
check(r1.tier == "silver:0" and not c1.demoted and r1.tier_cfg == cfg.tier_data.hash and r1.tier_best == "silver", "984 keeps Silver III: %s", nk.json_encode(r1))
local v = ranking.tier_view(cfg, r1)
check(v.at_risk and v.progress == 0 and v.next_name == "Silver II" and near(v.next_value, 1033.333, 0.001), "at risk %s", nk.json_encode(v))
local r2, c2 = after(r1, 974, 2)
check(r2.tier == "bronze:0" and c2.demoted, "974 is past the buffer: %s", nk.json_encode(r2))
local r3, c3 = after(r2, 1101, 3)
check(r3.tier == "gold:0" and c3.promoted and r3.tier_hold == 5 and c3.announce == "Welcome to Gold III!", "promoted: %s %s", nk.json_encode(r3), nk.json_encode(c3))
-- The next two sets cannot demote; the third can.
local r4, c4 = after(r3, 1000, 4)
check(r4.tier == "gold:0" and not c4.demoted, "protected 1")
local r5 = after(r4, 1000, 5)
check(r5.tier == "gold:0", "protected 2")
local r6, c6 = after(r5, 1000, 6)
check(r6.tier == "silver:0" and c6.demoted and r6.tier_best == "gold", "demoted after protection: %s", nk.json_encode(r6))
-- Progress within a division.
local p = ranking.tier_view(cfg, { rating = 1050, games = 9, tier = "silver:1", tier_cfg = cfg.tier_data.hash })
check(p.name == "Silver II" and p.progress == 50 and not p.at_risk and p.division == 2 and p.tier_index == 2, "progress %s", nk.json_encode(p))
-- The highest step has no next tier.
local top = ranking.tier_view(cfg, { rating = 1600, games = 9 })
check(top.name == "Master" and top.next_name == nil and top.progress == nil and top.division == 0, "top %s", nk.json_encode(top))
-- A record kept with other tiers gets the step its value reaches.
local old = ranking.tier_view(cfg, { rating = 1150, games = 9, tier = "silver:0", tier_cfg = "00000000" })
check(old.name == "Gold II", "other tiers recompute: %s", old.name)

-- tier_floor: a tier reached is kept.
local floor = ranking.resolve({ env = { IKEMEN_RANKING = '{"default":{"tiers":{"preset":"metals","tier_floor":true}}}' } }, nil)
local f0 = { rating = 1105, games = 10, tier = "gold:0", tier_cfg = floor.tier_data.hash, tier_best = "gold" }
local f1 = {}
for k, val in pairs(f0) do f1[k] = val end
f1.rating, f1.games = 900, 11
ranking.update_tier(floor, f1, f0)
check(f1.tier == "gold:0", "tier floor: %s", f1.tier)

-- min_sets: Gold needs 20 sets; a player with 10 stays in Silver I.
local sets = ranking.resolve({ env = { IKEMEN_RANKING = '{"default":{"tiers":{"divisions":3,"list":[{"key":"silver","name":"Silver"},{"key":"gold","name":"Gold","min":1100,"min_sets":20},{"key":"top","name":"Top","min":1500}]}}}' } }, nil)
check(ranking.tier_view(sets, { rating = 1150, games = 10 }).name == "Silver", "min_sets 10")
check(ranking.tier_view(sets, { rating = 1150, games = 20 }).name == "Gold III", "min_sets 20")
`)
}

// Apex tiers need the rank: Legend is for Master players in the top 2.
func TestTiersApex(t *testing.T) {
	m := rankingLua(t, map[string]string{"IKEMEN_RANKING": metalsRanking})
	m.run(t, `
local cfg = ranking.resolve(ctx_of("x"), nil)
check(cfg.uses_rank, "an apex tier reads the rank")
local rec = { rating = 1500, games = 30 }
check(ranking.tier_view(cfg, rec, 2).name == "Legend" and ranking.tier_view(cfg, rec, 2).apex, "rank 2 is Legend")
check(ranking.tier_view(cfg, rec, 3).name == "Master", "rank 3 is Master")
check(ranking.tier_view(cfg, rec, nil).name == "Master", "no rank: Master")
check(ranking.tier_view(cfg, { rating = 1400, games = 30 }, 1).name == "Diamond II", "rank 1 below Master's floor")
-- In answers: a, rated 1500 and ranked 1, is Legend on the leaderboard and
-- in get_rating.
player("a", 1500, 10)
player("b", 1300, 10)
player("c", 1200, 10)
local lb = decode(rpcs.ikemen_leaderboard(ctx_of("c"), '{"game":"hdbz"}'))
check(lb.tiers == true and lb.records[1].tier == "Legend" and lb.records[1].tier_key == "legend" and lb.records[1].tier_index == 7
    and lb.records[1].division == 0 and lb.records[2].tier == "Platinum I" and lb.records[2].tier_progress == nil, "rows %s", nk.json_encode(lb.records))
check(lb.mine.tier == "Platinum III" and lb.mine.tier_progress == 0 and lb.mine.next_tier == "Platinum II", "mine %s", nk.json_encode(lb.mine))
local r = decode(rpcs.ikemen_get_rating(ctx_of("a"), '{"game":"hdbz"}'))
check(r.tier == "Legend" and r.rank == 1 and r.next_tier == nil, "get_rating %s", nk.json_encode(r))
`)
}

// The answer to the claim that settles a set has the notification's tier
// fields, apex tiers included, and not the kept steps' flags: b is Legend
// (the top 1) before and after the set that promotes its kept step from
// Diamond I to Master.
func TestTiersApexAnswer(t *testing.T) {
	m := rankingLua(t, map[string]string{"IKEMEN_RANKING": `{"default": {"tiers": {"preset": "metals", "list": [
		{"key": "bronze", "name": "Bronze"}, {"key": "silver", "name": "Silver", "min": 1000},
		{"key": "gold", "name": "Gold", "min": 1100}, {"key": "platinum", "name": "Platinum", "min": 1200},
		{"key": "diamond", "name": "Diamond", "min": 1325}, {"key": "master", "name": "Master", "min": 1475, "min_sets": 40},
		{"key": "legend", "name": "Legend", "min": 1475, "top": 1}]}}}`})
	m.run(t, `
local hash = ranking.resolve(ctx_of("x"), "hdbz").tier_data.hash
nk.leaderboard_create()
seed("hdbz", "a", { rating = 1300, wins = 5, losses = 5, games = 10 })
seed("hdbz", "b", { rating = 1480, wins = 39, losses = 0, games = 39, tier = "diamond:2", tier_cfg = hash })
nk.leaderboard_record_write("ikemen_rating.hdbz", "a", "a", 1300000, 5, { v = 2, rating = 1300, wins = 5, losses = 5, games = 10 })
nk.leaderboard_record_write("ikemen_rating.hdbz", "b", "b", 1480000, 39, { v = 2, rating = 1480, wins = 39, losses = 0, games = 39, tier = "diamond:2", tier_cfg = hash })
local answer = play("hdbz", "a", "b", "b")
local nb = note_of("b")
check(nb.tier == "Legend" and nb.tier_before == "Legend" and nb.promoted == nil, "note %s", nk.json_encode(nb))
local set = store["ikemen_ranked_sets/set-hdbz-1/"].value
check(set.results.b.tier == "Master" and set.results.b.promoted == true, "kept %s", nk.json_encode(set.results.b))
local r = answer.result
check(r.tier == "Legend" and r.tier_before == "Legend" and r.promoted == nil and r.demoted == nil and r.tier_key == "legend", "answer %s", nk.json_encode(r))
`)
}

// tier_floor keeps tier_best when the tiers change (any edit changes their
// fingerprint): the step worked out again is not below it, in the view and
// after a set, won or lost, and a loss never moves a player up.
func TestTiersFloorChanged(t *testing.T) {
	m := rankingLua(t, map[string]string{"IKEMEN_RANKING": `{"default": {"tiers": {"preset": "metals", "tier_floor": true}}}`})
	m.run(t, `
local cfg = ranking.resolve(ctx_of("x"), nil)
local function before()
    return { rating = 1010, games = 10, tier = "silver:0", tier_cfg = "deadbeef", tier_best = "diamond" }
end
check(ranking.tier_view(cfg, before()).name == "Diamond III", "view %s", ranking.tier_view(cfg, before()).name)
for _, rating in ipairs({ 960, 1040 }) do
    local after = before()
    after.rating, after.games = rating, 11
    local change = ranking.update_tier(cfg, after, before())
    check(after.tier == "diamond:0" and after.tier_cfg == cfg.tier_data.hash and not change.promoted and not change.demoted,
        "%s: %s %s", rating, tostring(after.tier), nk.json_encode(change))
end
-- Without tier_floor, the same record is worked out from its rating.
local plain = ranking.resolve({ env = { IKEMEN_RANKING = '{"default":{"tiers":{"preset":"metals"}}}' } }, nil)
check(ranking.tier_view(plain, before()).name == "Silver III", "no floor")
`)
}

// With placement.hidden false, placing players are listed after every
// placed player, so they take no rank from them: q (10 sets) is ranked 1
// and holds Champion though p, still placing, has a higher rating.
func TestTiersPlacingRank(t *testing.T) {
	m := rankingLua(t, map[string]string{"IKEMEN_RANKING": `{"default": {"placement": {"sets": 3, "hidden": false},
		"titles": [{"name": "Champion", "top": 1}]}}`})
	m.run(t, `
seed("g", "p", { rating = 1031, wins = 2, losses = 0, games = 2 })
seed("g", "q", { rating = 1020, wins = 6, losses = 4, games = 10 })
local rp = decode(rpcs.ikemen_get_rating(ctx_of("p"), '{"game":"g"}'))
local rq = decode(rpcs.ikemen_get_rating(ctx_of("q"), '{"game":"g"}'))
check(rp.rank == nil and rp.placement.played == 2 and rp.title == nil, "p %s", nk.json_encode(rp))
check(rq.rank == 1 and rq.title == "Champion", "q %s", nk.json_encode(rq))
check(board.entries.p.score == 0 and board.entries.p.metadata.rating == 1031, "p's entry %s", nk.json_encode(board.entries.p))
local lb = decode(rpcs.ikemen_leaderboard(ctx_of("p"), '{"game":"g"}'))
check(lb.records[1].user_id == "q" and lb.records[1].title == "Champion" and lb.records[2].user_id == "p"
    and lb.records[2].placement.played == 2 and lb.records[2].level_text == "1,031", "rows %s", nk.json_encode(lb.records))
-- Placement ends: p's entry gets its rating as its score.
seed("g", "p", { rating = 1031, wins = 3, losses = 0, games = 3 })
decode(rpcs.ikemen_get_rating(ctx_of("p"), '{"game":"g"}'))
check(board.entries.p.score == 1031000, "placed %s", nk.json_encode(board.entries.p))
`)
}

// Placement: no tier, no title and no leaderboard entry while placing;
// placed (with the tier) on the set that ends it.
func TestTiersPlacement(t *testing.T) {
	m := rankingLua(t, map[string]string{"IKEMEN_RANKING": `{"default": {"tiers": {"preset": "metals"}, "placement": {"sets": 2},
		"titles": [{"name": "Starter", "min_sets": 1}]}}`})
	m.run(t, `
local r = decode(rpcs.ikemen_get_rating(ctx_of("a"), '{"game":"g"}'))
check(r.placement.label == "Placement" and r.placement.played == 0 and r.placement.needed == 2 and r.tier == nil and r.rank == nil, "new %s", nk.json_encode(r))
local answer = play("g", "a", "b", "a")
local na = note_of("a")
check(na.placement.played == 1 and na.tier == nil and na.title == nil and na.placed == nil, "set 1 %s", nk.json_encode(na))
check(board.entries.a == nil and board.entries.b == nil, "no entries while placing")
check(answer.result.placement.played == 1, "answer %s", nk.json_encode(answer.result))
local lb = decode(rpcs.ikemen_leaderboard(ctx_of("a"), '{"game":"g"}'))
check(lb.placement.played == 1 and lb.mine == nil and #lb.records == 0, "leaderboard %s", nk.json_encode(lb))
play("g", "a", "b", "a")
na = note_of("a")
check(na.placed == true and na.tier == "Silver III" and na.placement == nil and na.title == "Starter" and na.title_before == nil, "placed %s", nk.json_encode(na))
local nb = note_of("b")
check(nb.placed == true and nb.tier == "Bronze", "b placed %s", nk.json_encode(nb))
check(board.entries.a ~= nil and board.entries.a.metadata.tier == "silver:0", "entry %s", nk.json_encode(board.entries.a and board.entries.a.metadata))
local set = store["ikemen_ranked_sets/set-g-2/"].value
check(set.results.a.placed == true and set.results.a.tier == "Silver III" and set.results.a.tier_before == nil, "kept %s", nk.json_encode(set.results.a))
`)
}

// A set's notification and answer: tier_before, promoted and the
// announcement, demoted; show_tier_as_title gives older games the tier as
// a title; min_tier titles.
func TestTiersSettlement(t *testing.T) {
	m := rankingLua(t, map[string]string{"IKEMEN_RANKING": `{"default": {"tiers": {"preset": "metals", "list": [
		{"key": "bronze", "name": "Bronze"}, {"key": "silver", "name": "Silver", "min": 1000},
		{"key": "gold", "name": "Gold", "min": 1100, "announce": "Welcome to {tier}!"}, {"key": "master", "name": "Master", "min": 1475}]},
		"show_tier_as_title": true,
		"titles": [{"name": "Golden", "min_tier": "gold", "min_wins": 1}]}}`})
	m.run(t, `
seed("g", "a", { rating = 1090, wins = 0, losses = 3, games = 3 })
seed("g", "b", { rating = 1090, wins = 0, losses = 3, games = 3 })
local answer = play("g", "a", "b", "a")
local na, nb = note_of("a"), note_of("b")
check(na.promoted and na.tier_before == "Silver I" and na.tier == "Gold III" and na.tier_announce == "Welcome to Gold III!" and na.title == "Golden"
    and na.title_before == "Silver I", "a %s", nk.json_encode(na))
check(nb.tier == "Silver I" and not nb.demoted and nb.title == "Silver I" and nb.title_before == "Silver I", "b %s", nk.json_encode(nb))
-- b claimed second: its answer's result has its tier block.
check(answer.result.tier == "Silver I" and answer.result.tier_at_risk == nil and answer.result.next_tier == "Gold III", "answer %s", nk.json_encode(answer.result))
local set = store["ikemen_ranked_sets/set-g-1/"].value
check(set.results.a.promoted and set.results.a.tier == "Gold III" and set.results.a.tier_before == "Silver I", "kept %s", nk.json_encode(set.results.a))
-- The claim sent again carries the kept tier fields.
local again = decode(rpcs.ikemen_submit_result(ctx_of("a"), nk.json_encode({ match_id = "set-g-1", winner = "a" })))
check(again.result.tier == "Gold III" and again.result.promoted == true, "again %s", nk.json_encode(again.result))
-- b loses three times: demoted past the buffer.
seed("g", "b", { rating = 1040, wins = 0, losses = 3, games = 3, tier = "silver:2", tier_cfg = ranking.resolve(ctx_of("b"), "g").tier_data.hash })
play("g", "a", "b", "a")
nb = note_of("b")
check(nb.demoted and nb.tier_before == "Silver I" and nb.tier == "Silver II", "b demoted %s", nk.json_encode(nb))
-- The rows of the leaderboard: b holds no title, so its tier is its title.
local lb = decode(rpcs.ikemen_leaderboard(ctx_of("b"), '{"game":"g"}'))
check(lb.records[1].title == "Golden" and lb.records[2].title == lb.records[2].tier, "rows %s", nk.json_encode(lb.records))
`)
}

// Streaks of two wins or more, a new best streak and a new peak are in the
// notification only when they apply.
func TestRankingStreakFields(t *testing.T) {
	m := rankingLua(t, nil)
	m.run(t, `
play("g", "a", "b", "a")
local na, nb = note_of("a"), note_of("b")
check(na.streak == nil and na.new_peak == nil and nb.streak == nil, "first set %s", nk.json_encode(na))
play("g", "a", "b", "a")
na = note_of("a")
check(na.streak == 2 and na.new_best_streak == true and na.new_peak == true, "second win %s", nk.json_encode(na))
play("g", "a", "b", "b")
play("g", "a", "b", "a")
play("g", "a", "b", "a")
na = note_of("a")
check(na.streak == 2 and na.new_best_streak == nil, "not a new best %s", nk.json_encode(na))
`)
}

// Tiers by level: the HDBZ ladder's thresholds are the Power levels shown
// (1,000,000 is Super Saiyan from rating 1405.4).
func TestTiersByLevel(t *testing.T) {
	m := rankingLua(t, map[string]string{"IKEMEN_RANKING": `{"default": {"preset": "elo_upset_rule",
		"levels": {"label": "Power level", "start": 9001, "top": 1000000000},
		"titles": [{"name": "God of Destruction", "top": 10, "min_wins": 100}],
		"tiers": ` + saiyanTiers + `}}`})
	m.run(t, `
local cfg = ranking.resolve(ctx_of("x"), nil)
local want = { 1000, 1207.2, 1405.4, 1603.6, 1801.8, 2000 }
for i, w in ipairs(want) do
    check(near(cfg.tier_data.steps[i + 1].floor, w, 0.05), "step %d floor %s", i + 1, tostring(cfg.tier_data.steps[i + 1].floor))
end
-- From the rating at which the level shown is 1,000,000.
local s = cfg.tier_data.steps[4].floor
check(ranking.level_of(cfg, s) == 1000000 and ranking.level_of(cfg, s - 0.0001) < 1000000, "level at the floor")
check(ranking.tier_view(cfg, { rating = 1000, games = 0 }).name == "Saiyan", "a new player (9,001) is a Saiyan")
check(ranking.tier_view(cfg, { rating = 1406, games = 3 }).name == "Super Saiyan", "1406")
local info = ranking.info(cfg, {}, "hdbz")
check(info.tiers[4].min_level_text == "1,000,000" and info.tiers[2].min_level_text == "9,001" and info.tiers[1].min_value == nil and #info.tiers[4].divisions == 0, "info %s", nk.json_encode(info.tiers))
local early = ranking.tier_fields(cfg, ranking.tier_view(cfg, { rating = 900, games = 3 }), {})
check(early.tier == "Earthling" and early.next_tier == "Saiyan" and early.next_tier_level_text == "9,001", "next %s", nk.json_encode(early))
seed("g", "a", { rating = 1400, wins = 5, losses = 0, games = 5, tier = "elite:0", tier_cfg = cfg.tier_data.hash })
seed("g", "b", { rating = 1400, wins = 5, losses = 0, games = 5, tier = "elite:0", tier_cfg = cfg.tier_data.hash })
play("g", "a", "b", "a")
local na = note_of("a")
check(na.tier == "Super Saiyan" and na.tier_announce == "You transformed into Super Saiyan!" and na.promoted, "transformed %s", nk.json_encode(na))
`)
	for _, want := range []string{
		`ikemen ranking: default: Elo with the upset rule (the favourite loses at most K / 2; start 1000, K 32, scale 400); levels: Power level 9,001 at rating 1000 to 1,000,000,000 at 2000; tiers by Power level: Earthling, Saiyan 9,001, Saiyan Elite 100,000, Super Saiyan 1,000,000, Super Saiyan 2 10,000,000, Super Saiyan 3 100,000,000, Super Saiyan God 1,000,000,000; demotion buffer 25, 2 sets kept after a promotion; titles: "God of Destruction" (top 10 and 100 wins)`,
	} {
		if m.logged("logger_info", want) != 1 {
			t.Errorf("no line %q:\n%s", want, strings.Join(m.logs, "\n"))
		}
	}
}

// What is wrong with a tiers object costs only that entry its tiers; a
// title whose min_tier names no tier is left out; false turns the
// default's tiers off for a game.
func TestTiersProblems(t *testing.T) {
	m := rankingLua(t, map[string]string{"IKEMEN_RANKING": `{"default": {"tiers": {"preset": "metals", "demotion_bufer": 3, "divisions": 9},
		"titles": [{"name": "Gold", "min_tier": "gold"}, {"name": "Typo", "min_tier": "gld"}, {"name": "Kept", "min_tier": "gold", "keep": true}]},
		"games": {
			"order": {"tiers": {"list": [{"key": "a", "name": "A"}, {"key": "b", "name": "B", "min": 1100}, {"key": "c", "name": "C", "min": 1000}]}},
			"dup": {"tiers": {"list": [{"key": "a", "name": "A"}, {"key": "a", "name": "B", "min": 1100}]}},
			"format": {"tiers": {"preset": "metals", "name_format": "{division}"}},
			"apex": {"tiers": {"list": [{"key": "a", "name": "A", "top": 3}, {"key": "b", "name": "B", "min": 1100}]}},
			"apexmid": {"tiers": {"list": [{"key": "b", "name": "B"}, {"key": "s", "name": "S", "min": 1000},
				{"key": "l", "name": "L", "min": 1000, "top": 10}, {"key": "g", "name": "G", "min": 1100}]}},
			"floor": {"tiers": {"list": [{"key": "a", "name": "A", "min": 900}]}},
			"preset": {"tiers": {"preset": "wood"}},
			"off": {"tiers": false},
			"level": {"tiers": {"by": "level", "list": [{"key": "a", "name": "A"}, {"key": "b", "name": "B", "min": 0.2}]}}}}`})
	m.run(t, `
local d = ranking.resolve(ctx_of("x"), nil)
check(d.tiers.divisions == 3 and d.tiers.demotion_buffer == 25 and #d.titles == 1 and d.titles[1].name == "Gold", "default %s", nk.json_encode(d.titles))
for _, g in ipairs({ "order", "dup", "format", "apex", "apexmid", "floor", "preset" }) do
    local c = ranking.resolve(ctx_of("x"), g)
    check(c.tiers ~= nil and c.tiers.divisions == 3, "%s falls back to the default's tiers", g)
end
check(ranking.resolve(ctx_of("x"), "off").tiers == nil and ranking.resolve(ctx_of("x"), "off").tier_data == nil, "false: no tiers")
check(ranking.resolve(ctx_of("x"), "level").tiers == nil, "a level below 1: no tiers")
-- The title with min_tier on a game without tiers is left out there.
check(#ranking.resolve(ctx_of("x"), "off").titles == 0, "off has no tier for min_tier")
`)
	for _, want := range []string{
		`IKEMEN_RANKING: default.tiers.demotion_bufer: unknown field (did you mean demotion_buffer?); left out`,
		`IKEMEN_RANKING: default.tiers.divisions: 9 is more than 5; using 3`,
		`IKEMEN_RANKING: default.titles[3] ("Kept"): a kept title cannot use min_tier, which can stop holding; that title is left out`,
		`IKEMEN_RANKING: games["order"].tiers: list[3] ("C"): min 1000 is less than the tier before it: tiers go lowest first; the tiers are left out (using the tiers from IKEMEN_RANKING's default)`,
		`IKEMEN_RANKING: games["dup"].tiers: list[2]: key "a" is already the key of another tier; the tiers are left out`,
		`IKEMEN_RANKING: games["format"].tiers: name_format "{division}" must contain {tier} (and may contain {division}), at most 32 characters; the tiers are left out`,
		`IKEMEN_RANKING: games["apex"].tiers: list[1] ("A"): the first tier is the floor: it cannot have top; the tiers are left out`,
		`IKEMEN_RANKING: games["apexmid"].tiers: list[4] ("G"): a tier without top comes after a tier with top: apex tiers come last; the tiers are left out`,
		`IKEMEN_RANKING: games["floor"].tiers: list[1] ("A"): the first tier is the floor: it has no min; the tiers are left out`,
		`IKEMEN_RANKING: games["preset"].tiers: preset: "wood" is not one of metals, metals_points; the tiers are left out`,
		`ikemen ranking: default: titles[2] ("Typo"): min_tier "gld" names no tier of this game; that title is left out`,
		`ikemen ranking: game "level": tiers: "B" has min 0.2, which is not a level (1 to 9,000,000,000,000,000); no tiers`,
		`ikemen ranking: game "off": titles[1] ("Gold"): min_tier "gold" names no tier of this game; that title is left out`,
	} {
		if m.logged("logger_warn", want) != 1 {
			t.Errorf("no warning %q", want)
		}
	}
	if t.Failed() {
		t.Logf("logs:\n%s", strings.Join(m.logs, "\n"))
	}
}

// ikemen_ranking_info: the tiers, the titles in words (hidden ones only
// for a caller who holds them), placement and the matching window.
func TestRankingInfo(t *testing.T) {
	m := rankingLua(t, map[string]string{"IKEMEN_RANKING": `{"default": {"preset": "elo_upset_rule", "tiers": {"preset": "metals"}, "placement": {"sets": 3, "hidden": false},
		"titles": [{"name": "God of Destruction", "top": 10, "min_wins": 100},
		           {"name": "Golden", "min_tier": "gold", "description": "Reach Gold"},
		           {"name": "Secret", "min_wins": 1, "hidden": true, "keep": true}]}}`})
	m.run(t, `
require("ikemen_matchmaker")
local info = decode(rpcs.ikemen_ranking_info(ctx_of("a"), '{"game":"g"}'))
check(info.system == "elo" and info.system_name == "Elo with the upset rule" and info.label == "Rating" and info.rank_by == "rating", "head %s", nk.json_encode(info))
check(info.placement.sets == 3 and info.placement.hidden == false and info.levels.start_text == "1,000" and info.levels.top_text == nil, "placement %s", nk.json_encode(info))
check(#info.tiers == 6 and info.tiers[2].name == "Silver" and info.tiers[2].min_value == 1000 and info.tiers[2].min_level_text == "1,000"
    and #info.tiers[2].divisions == 3 and info.tiers[2].divisions[1] == "Silver III" and info.tiers[6].divisions[1] == nil, "tiers %s", nk.json_encode(info.tiers))
check(#info.titles == 2 and info.titles[1].text == "Top 10 and 100 wins" and info.titles[2].text == "Reach Gold", "titles %s", nk.json_encode(info.titles))
check(info.matching.near_range == 200 and info.matching.open == true, "matching %s", nk.json_encode(info.matching))
seed("g", "a", { rating = 1000, wins = 1, losses = 0, games = 1, earned = { "secret" } })
seed("g", "b", { rating = 1000, wins = 0, losses = 1, games = 1 })
check(#decode(rpcs.ikemen_ranking_info(ctx_of("a"), '{"game":"g"}')).titles == 2, "placing: a holds no title yet")
seed("g", "a", { rating = 1000, wins = 3, losses = 0, games = 3, earned = { "secret" } })
local held = decode(rpcs.ikemen_ranking_info(ctx_of("a"), '{"game":"g"}'))
check(#held.titles == 3 and held.titles[3].name == "Secret" and held.titles[3].keep == true, "held %s", nk.json_encode(held.titles))
check(#decode(rpcs.ikemen_ranking_info({ env = server_env }, '{"game":"g"}')).titles == 2, "http_key: no hidden title")
local ok, err = pcall(rpcs.ikemen_ranking_info, ctx_of("a"), '{}')
check(not ok and err[2] == 3, "no game")
ok, err = pcall(rpcs.ikemen_ranking_info, ctx_of("a"), '{"game":"`+strings.Repeat("x", 115)+`"}')
check(not ok and err[2] == 3, "a long game id")
local plain = decode(rpcs.ikemen_ranking_info({ env = {} }, '{"game":"g"}'))
check(rpcs.ikemen_ranking_info({ env = {} }, '{"game":"g"}'):find('"tiers":[]', 1, true) and plain.system_name == "classic Elo", "plain")
`)
}

// The matchmaker writes the rank_* properties of a ranked ticket and
// deletes those a game sent; an unranked ticket keeps none.
func TestTiersTicketRank(t *testing.T) {
	m := rankingLua(t, map[string]string{"IKEMEN_RANKING": `{"default": {"tiers": {"preset": "metals"}, "placement": {"sets": 2},
		"titles": [{"name": "Starter", "min_sets": 1}]}}`})
	m.run(t, `
require("ikemen_matchmaker")
names.a = "Alice"
local function ticket(user, mode)
    local envelope = { matchmaker_add = { query = "+properties.game:g",
        string_properties = { mode = mode, game = "g", ranked_client = "2", elo_scope = "near", rank_tier = "God", rank_title = "Forged", rank_x = "x" },
        numeric_properties = { rank_step = 99, elo = 5000 } } }
    return hooks.MatchmakerAdd(ctx_of(user), envelope).matchmaker_add
end
local add = ticket("a", "ranked")
local s, n = add.string_properties, add.numeric_properties
check(s.rank_name == "Alice" and s.rank_level == "1,000" and s.rank_label == "Rating" and s.rank_tier == "Placement 0/2" and n.rank_step == -1
    and s.rank_title == nil and s.rank_x == nil, "placing %s %s", nk.json_encode(s), nk.json_encode(n))
check(not add.query:find("rank_", 1, true), "not in the query: %s", add.query)
seed("g", "a", { rating = 1040, wins = 2, losses = 0, games = 2 })
add = ticket("a", "ranked")
s, n = add.string_properties, add.numeric_properties
check(s.rank_tier == "Silver II" and n.rank_step == 2 and s.rank_title == "Starter" and s.rank_level == "1,040", "placed %s %s", nk.json_encode(s), nk.json_encode(n))
add = ticket("a", "unranked")
check(add.string_properties.rank_tier == nil and add.numeric_properties.rank_step == nil and add.string_properties.rank_name == nil, "unranked")
`)
}

// The moderators' list carries each player's tier.
func TestTiersModeratorList(t *testing.T) {
	m := rankingLua(t, map[string]string{"IKEMEN_RANKING": metalsRanking})
	m.run(t, `
local moderation = require("ikemen_moderation")
play("g", "a", "b", "a")
local list = decode(rpcs.ikemen_ranked_list({ env = server_env }, '{"match_id":"set-g-1"}'))
local set = list.sets[1]
local by = {}
for _, p in ipairs(set.players) do by[p.user_id] = p end
check(by.a.tier == "Silver III" and by.a.next_tier == "Silver II" and by.b.tier == "Silver III" and by.b.tier_at_risk == true, "players %s", nk.json_encode(set.players))
`)
}
