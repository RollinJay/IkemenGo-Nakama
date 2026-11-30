package main

import "testing"

// previewPrelude: Nakama's storage_list over the stand-in store (every
// user's objects of a collection when user_id is nil, in key order, with a
// cursor), and an http_key context (no user) with the server's env.
const previewPrelude = `
nk.storage_list = function(user_id, collection, limit, cursor)
    local keys = {}
    for k, o in pairs(store) do
        local c, key, user = string.match(k, "^(.-)/(.-)/(.*)$")
        if c == collection and (user_id == nil or user_id == "" or user == user_id) then
            keys[#keys + 1] = { k = k, key = key, user = user, o = o }
        end
    end
    table.sort(keys, function(a, b) return a.k < b.k end)
    local start = tonumber(cursor ~= nil and cursor ~= "" and cursor or "1") or 1
    local out = {}
    for i = start, math.min(#keys, start + limit - 1) do
        local e = keys[i]
        out[#out + 1] = { collection = collection, key = e.key, user_id = e.user, value = e.o.value, version = e.o.version }
    end
    local next_cursor = nil
    if start + limit <= #keys then next_cursor = tostring(start + limit) end
    return out, next_cursor
end
function admin() return { env = server_env } end
function preview(payload)
    return decode(rpcs.ikemen_ranking_preview(admin(), nk.json_encode(payload)))
end
function rpc_error(fn, ...)
    local ok, err = pcall(fn, ...)
    check(not ok, "no error")
    return type(err) == "table" and err[2] or err
end
function store_text()
    local keys = {}
    for k, o in pairs(store) do keys[#keys + 1] = k .. "=" .. tostring(o.version) .. ":" .. nk.json_encode(o.value) end
    table.sort(keys)
    return table.concat(keys, "\n")
end
`

// The hdbz2 settings as staged in split form: the levels and the title in
// IKEMEN_LEVELS, the upset rule in IKEMEN_RANKING.
func loadPreviewLua(t *testing.T) *relayLua {
	t.Helper()
	m := loadRatingLuaEnv(t, map[string]string{
		"IKEMEN_LEVELS":  hdbzLevelsWithTitles,
		"IKEMEN_RANKING": `{"default":{"preset":"elo_upset_rule"}}`,
	})
	m.run(t, previewPrelude)
	m.run(t, titlePlayers)
	m.run(t, `
for i = 1, 12 do names["p" .. string.format("%02d", i)] = "Player " .. i end
-- A player with two sets and no leaderboard entry, and another game's record.
store["ikemen_rating/hdbz/newbie"] = { value = { rating = 1016, wins = 1, losses = 1, games = 2 }, version = "n" }
store["ikemen_rating/other/p01"] = { value = { rating = 1500, wins = 3, losses = 0, games = 3 }, version = "o" }
`)
	return m
}

// ikemen_ranking_preview: the http_key only; the leaderboard before and
// after, from storage (players without an entry too), names, levels, tiers
// and titles, the counts, the log lines of the proposed value and what
// would need a reset; nothing written.
func TestRankingPreview(t *testing.T) {
	m := loadPreviewLua(t)
	m.run(t, `
local before_store = store_text()
check(rpc_error(rpcs.ikemen_ranking_preview, ctx_of("p01"), '{"game":"hdbz","ranking":""}') == 7, "a player's session is refused")
check(rpc_error(rpcs.ikemen_ranking_preview, admin(), '{"ranking":""}') == 3, "no game")
check(rpc_error(rpcs.ikemen_ranking_preview, admin(), '{"game":"hdbz"}') == 3, "no ranking")
check(rpc_error(rpcs.ikemen_ranking_preview, admin(), '{"game":"hdbz","ranking":5}') == 3, "ranking not text")
check(rpc_error(rpcs.ikemen_ranking_preview, admin(), '{"game":"' .. string.rep("g", 115) .. '","ranking":""}') == 3, "game id too long")

-- Glicko-2 with the metal tiers, as one entry (the default).
local a = preview({ game = "hdbz", ranking = '{"preset":"glicko2","tiers":{"preset":"metals"}}' })
check(a.game == "hdbz" and a.scanned == 13 and a.more == false, "scanned %s more %s", tostring(a.scanned), tostring(a.more))
check(#a.problems == 0, "problems: %s", nk.json_encode(a.problems))
check(string.find(a.summary[1], "default: Glicko-2", 1, true) and string.find(a.summary[1], "tiers by score: Bronze", 1, true), "summary: %s", a.summary[1])
check(string.find(a.summary_before[1], "default: Elo with the upset rule", 1, true), "summary before: %s", a.summary_before[1])
-- Before: the 12 players and the newbie (no placement), the title for the top ten with 100 wins.
check(a.listed_before == 13 and #a.before == 13 and a.placing_before == 0, "before: %d listed, %d rows", a.listed_before, #a.before)
local b1 = a.before[1]
check(b1.rank == 1 and b1.user_id == "p01" and b1.name == "Player 1" and b1.title == "God of Destruction" and b1.score == 1990 and b1.wins == 100, "before[1]: %s", nk.json_encode(b1))
check(b1.level_text ~= nil and b1.tier == nil, "before[1] level %s tier %s", tostring(b1.level_text), tostring(b1.tier))
check(a.before[9].title == nil and a.before[10].title == "God of Destruction" and a.before[11].title == nil, "titles by rank and wins")
check(a.before[13].user_id == "newbie" and a.before[13].rank == 13, "newbie last: %s", nk.json_encode(a.before[13]))
check(next(a.tiers_before) == nil, "no tiers before: %s", nk.json_encode(a.tiers_before))
-- After: the newbie places (5 hidden sets), everyone else is in Master; IKEMEN_LEVELS still gives the title.
check(a.listed_after == 12 and #a.after == 12 and a.placing_after == 1, "after: %d listed, %d placing", a.listed_after, a.placing_after)
check(a.after[1].tier == "Master" and a.after[1].tier_key == "master" and a.after[1].title == "God of Destruction", "after[1]: %s", nk.json_encode(a.after[1]))
check(a.tiers_after.master == 12, "tiers after: %s", nk.json_encode(a.tiers_after))
-- The system changes: stored ratings are not converted.
check(#a.warnings == 1 and string.find(a.warnings[1], "the rating system changes (elo to glicko2)", 1, true) and string.find(a.warnings[1], "reset the game's ranked data", 1, true), "warnings: %s", nk.json_encode(a.warnings))
check(store_text() == before_store, "the preview wrote to storage")

-- No IKEMEN_RANKING: the built-in settings with IKEMEN_LEVELS; Elo either way, so no warning.
local n = preview({ game = "hdbz", ranking = "" })
check(#n.warnings == 0 and string.find(n.summary[1], "(IKEMEN_RANKING is not set)", 1, true) and string.find(n.summary[1], "classic Elo", 1, true), "none: %s", nk.json_encode(n))
check(n.after[1].title == "God of Destruction" and n.listed_after == 13, "none after: %s", nk.json_encode(n.after[1]))

-- A whole value as an object, with a problem and ladder points.
local l = preview({ game = "hdbz", ranking = { default = { preset = "ladder_points", ratng = {} } } })
local found = false
for _, p in ipairs(l.problems) do if string.find(p, "did you mean rating?", 1, true) then found = true end end
check(found, "problems: %s", nk.json_encode(l.problems))
check(#l.warnings == 1 and string.find(l.warnings[1], "ladder points are turned on", 1, true), "ladder warnings: %s", nk.json_encode(l.warnings))
-- Everyone has 0 points (no points stored): Bronze, the newbie placing (3 sets, listed meanwhile).
check(l.tiers_after.bronze == 12 and l.placing_after == 1 and l.listed_after == 13, "ladder counts: %s %d", nk.json_encode(l.tiers_after), l.placing_after)
check(l.after[13].user_id == "newbie" and l.after[13].tier == "Placement 2/3", "placing row: %s", nk.json_encode(l.after[13]))

-- Placement without tiers counts the placing players too: the glicko2
-- preset (5 hidden sets), Elo with 3 hidden sets, and 3 sets not hidden
-- (the newbie listed, with the placement text).
local g = preview({ game = "hdbz", ranking = '{"preset":"glicko2"}' })
check(next(g.tiers_after) == nil and g.listed_after == 12 and g.placing_after == 1, "glicko2 counts: %d listed, %d placing", g.listed_after, g.placing_after)
local h = preview({ game = "hdbz", ranking = '{"preset":"elo_upset_rule","placement":{"sets":3,"hidden":true}}' })
check(h.listed_after == 12 and h.placing_after == 1 and #h.warnings == 0, "hidden counts: %d listed, %d placing", h.listed_after, h.placing_after)
local v = preview({ game = "hdbz", ranking = '{"preset":"elo_upset_rule","placement":{"sets":3,"hidden":false}}' })
check(v.listed_after == 13 and v.placing_after == 1, "shown counts: %d listed, %d placing", v.listed_after, v.placing_after)
check(v.after[13].user_id == "newbie" and v.after[13].tier == "Placement 2/3" and v.after[13].tier_key == nil, "placing row without tiers: %s", nk.json_encode(v.after[13]))

-- An empty server: no warnings, nothing listed.
for k in pairs(store) do store[k] = nil end
local e = preview({ game = "hdbz", ranking = '{"default":{"preset":"glicko2"}}' })
check(e.scanned == 0 and #e.before == 0 and #e.after == 0 and #e.warnings == 0, "empty: %s", nk.json_encode(e))
`)
}

// At most 2000 records are read; more says there were more.
func TestRankingPreviewLimit(t *testing.T) {
	m := loadPreviewLua(t)
	m.run(t, `
for i = 1, 2005 do
    store["ikemen_rating/hdbz/u" .. string.format("%05d", i)] = { value = { rating = 1000 + i % 300, wins = i % 7, losses = 1, games = i % 7 + 1 }, version = "v" }
end
local a = preview({ game = "hdbz", ranking = "" })
check(a.scanned == 2000 and a.more == true and #a.before == 20 and #a.after == 20, "scanned %d more %s rows %d", a.scanned, tostring(a.more), #a.before)
for i = 2, 20 do
    check(a.after[i - 1].score >= a.after[i].score, "after not sorted at %d", i)
end
`)
}

// The pure parts: whole_value, base_changes and describe_data.
func TestRankingPreviewHelpers(t *testing.T) {
	m := loadPreviewLua(t)
	m.run(t, `
local r = require("ikemen_ranking")
check(r.whole_value("") == "" and r.whole_value("  ") == "", "empty")
check(r.whole_value('{"preset":"glicko2"}') == '{"default":{"preset":"glicko2"}}', "entry")
check(r.whole_value('{"default":{}}') == '{"default":{}}' and r.whole_value('{"games":{}}') == '{"games":{}}', "whole")
check(r.whole_value("[1]") == "[1]" and r.whole_value("nope") == "nope", "not an object stays")
local function cfg(text) return r.resolve({ env = { IKEMEN_RANKING = text } }, "g") end
local function changes(a, b) return table.concat(r.base_changes(cfg(a), cfg(b)), "; ") end
check(changes("", '{"default":{"preset":"elo_upset_rule","rating":{"k_factor":20}}}') == "", "dynamics only")
check(changes("", '{"default":{"rating":{"initial_rating":1500,"rating_scale":800}}}') == "initial_rating changes (1000 to 1500); rating_scale changes (400 to 800)", "start and scale: %s", changes("", '{"default":{"rating":{"initial_rating":1500,"rating_scale":800}}}'))
check(changes('{"default":{"preset":"ladder_points"}}', "") == "ladder points are turned off", "points off")
check(changes('{"default":{"preset":"ladder_points"}}', '{"default":{"preset":"ladder_points","points":{"start":100}}}') == "points.start changes (0 to 100)", "points start")
local d = r.describe_data()
d.presets.classic_elo.rating.k_factor = 99
d.schema[1].values[1] = "x"
check(r.PRESETS.classic_elo.rating.k_factor == 32 and r.SCHEMA[1].values[1] == "classic_elo", "describe_data hands out copies")
check(d.schema[2].fields[1].label == "Rating system" and d.schema[2].index == nil, "described fields")
`)
}

// The preview's board with the server's own settings is the leaderboard's:
// the same order, names, levels and titles.
func TestRankingPreviewMatchesLeaderboard(t *testing.T) {
	m := loadPreviewLua(t)
	m.run(t, `
store["ikemen_rating/hdbz/newbie"] = nil
-- Two more players with p05's rating and wins: ties go by user id, as on the board.
player("p05a", 1950, 100)
player("p05b", 1950, 100)
local a = preview({ game = "hdbz", ranking = '{"default":{"preset":"elo_upset_rule"}}' })
local lb = decode(rpcs.ikemen_leaderboard(admin(), '{"game":"hdbz","limit":20}'))
check(#lb.records == 14 and #a.before == 14 and #a.after == 14, "%d records, %d rows", #lb.records, #a.before)
for i, r in ipairs(lb.records) do
    for _, row in ipairs({ a.before[i], a.after[i] }) do
        check(row.rank == r.rank and row.user_id == r.user_id and row.name == r.name and row.level_text == r.level_text
            and (row.title or "") == (r.title or ""), "row %d: %s vs %s", i, nk.json_encode(row), nk.json_encode(r))
    end
end
check(#a.warnings == 0, "same settings: %s", nk.json_encode(a.warnings))
`)
}
