package main

// Titles of ranked levels (nakama/modules/ikemen_levels.lua, "titles" in
// IKEMEN_LEVELS) and where the rating module (ikemen_rating.lua) gives them
// out, run with gopher-lua: which titles values are valid, the rank and wins
// a title needs (rank 10 against 11, 100 wins against 99, two players with
// the same score), and the title in ikemen_get_rating, ikemen_leaderboard
// and the settled set's notification. The rating module runs on the
// stand-in for Nakama's runtime module of nakama_relay_lua_test.go, with a
// stand-in for Nakama's storage and leaderboards written in Lua below.

import (
	"strconv"
	"strings"
	"testing"

	lua "github.com/yuin/gopher-lua"
)

const hdbzLevelsWithTitles = `{"default": {"start": 9001, "top": 1000000000, "label": "Power level",
	"titles": [{"name": "God of Destruction", "top": 10, "min_wins": 100}]}}`

func TestLevelsTitlesValid(t *testing.T) {
	m := loadLevels(t, `{"default": {"start": 9001, "top": 1000000000, "label": "Power level",
		"titles": [{"name": " God of Destruction ", "top": 10, "min_wins": 100}, {"name": "Super Elite", "top": 100}]},
		"games": {"other": {"label": "Rank"}, "plain": {"titles": []},
		"own": {"titles": [{"name": "Champion", "top": 1, "min_wins": 0}]}}}`)
	if len(m.logs) != 1 || !strings.HasPrefix(m.logs[0], "logger_info: ") ||
		!strings.Contains(m.logs[0], `labelled "Power level", titles "God of Destruction" (top 10, 100 wins), "Super Elite" (top 100, 0 wins); game "other": start 9001, top 1000000000, labelled "Rank", titles "God of Destruction" (top 10, 100 wins), "Super Elite" (top 100, 0 wins); game "own": start 9001, top 1000000000, labelled "Power level", titles "Champion" (top 1, 0 wins); game "plain": start 9001, top 1000000000, labelled "Power level"`) {
		t.Fatalf("logs %v", m.logs)
	}
	for _, c := range []struct {
		game       string
		rank, wins int
		want       string
	}{
		{"hdbz", 1, 100, "God of Destruction"},
		{"hdbz", 10, 100, "God of Destruction"},
		{"hdbz", 10, 250, "God of Destruction"},
		{"hdbz", 11, 100, "Super Elite"},
		{"hdbz", 10, 99, "Super Elite"},
		{"hdbz", 100, 0, "Super Elite"},
		{"hdbz", 101, 5000, ""},
		{"hdbz", 0, 5000, ""},
		{"other", 3, 120, "God of Destruction"},
		{"plain", 1, 1000, ""},
		{"own", 1, 0, "Champion"},
		{"own", 2, 1000, ""},
	} {
		got := m.call(t, `levels.title(ctx, "`+c.game+`", `+strconv.Itoa(c.rank)+`, `+strconv.Itoa(c.wins)+`) or ""`).String()
		if got != c.want {
			t.Errorf("%s rank %d, %d wins: %q, want %q", c.game, c.rank, c.wins, got, c.want)
		}
	}
	if got := m.call(t, `levels.title(ctx, "hdbz", nil, 500) or ""`).String(); got != "" {
		t.Errorf("no rank: %q", got)
	}
	if got := m.call(t, `tostring(levels.has_titles(ctx, "plain")) .. tostring(levels.has_titles(ctx, "hdbz"))`).String(); got != "falsetrue" {
		t.Errorf("has_titles: %s", got)
	}
}

// Titles that are not valid are logged and cost their entry its titles, not
// its levels.
func TestLevelsTitlesInvalid(t *testing.T) {
	cases := map[string]string{
		`[{"name": "", "top": 10}]`:                                  "default: titles[1]: name must have 1 to 32 characters",
		`[{"name": "123456789012345678901234567890123", "top": 10}]`: "name must have 1 to 32 characters",
		`[{"name": "a\u0007b", "top": 10}]`:                          "control character",
		`[{"name": 5, "top": 10}]`:                                   "name must have",
		`[{"name": "God", "top": 0}]`:                                "top must be a whole number from 1 to 1000",
		`[{"name": "God", "top": 1001}]`:                             "top must be a whole number from 1 to 1000",
		`[{"name": "God", "top": 2.5}]`:                              "top must be a whole number",
		`[{"name": "God"}]`:                                          "top must be a whole number",
		`[{"name": "God", "top": 10, "min_wins": -1}]`:               "min_wins must be a whole number of at least 0",
		`[{"name": "God", "top": 10, "min_wins": "100"}]`:            "min_wins must be a whole number",
		`[{"name": "God", "top": 10, "wins": 100}]`:                  "titles[1] has an unknown field wins",
		`[{"name": "God", "top": 10}, 5]`:                            "titles[2] must be an object",
		`{"name": "God", "top": 10}`:                                 "titles must be a list",
		`"God"`:                                                      "titles must be a list",
	}
	many := make([]string, 17)
	for i := range many {
		many[i] = `{"name": "T", "top": 1}`
	}
	cases["["+strings.Join(many, ",")+"]"] = "at most 16 titles"
	for titles, want := range cases {
		m := loadLevels(t, `{"default": {"start": 9001, "top": 1000000000, "label": "Power level", "titles": `+titles+`}}`)
		if len(m.logs) != 2 || !strings.HasPrefix(m.logs[0], "logger_error: ikemen levels: IKEMEN_LEVELS has titles that are not valid (") ||
			!strings.Contains(m.logs[0], want) || !strings.Contains(m.logs[0], "that entry has no titles") ||
			!strings.HasPrefix(m.logs[1], `logger_info: ikemen levels: levels are start 9001, top 1000000000, labelled "Power level"`) ||
			strings.Contains(m.logs[1], "titles") {
			t.Fatalf("%s: logs %v, want %q", titles, m.logs, want)
		}
		if lv, text, label := m.level(t, "hdbz", 1000); lv != 9001 || text != "9,001" || label != "Power level" {
			t.Fatalf("%s: levels %v %q %q", titles, lv, text, label)
		}
		if got := m.call(t, `levels.title(ctx, "hdbz", 1, 1000) or ""`).String(); got != "" {
			t.Fatalf("%s: title %q", titles, got)
		}
	}
	// A game's bad titles leave the default's titles alone, and the game
	// keeps its levels without titles.
	m := loadLevels(t, `{"default": {"start": 9001, "top": 1000000000, "titles": [{"name": "God", "top": 10}]},
		"games": {"g": {"label": "Rank", "titles": [{"name": "Bad", "top": 0}]}}}`)
	if len(m.logs) != 2 || !strings.Contains(m.logs[0], `games["g"]: titles[1]: top must be`) {
		t.Fatalf("logs %v", m.logs)
	}
	if got := m.call(t, `(levels.title(ctx, "hdbz", 1, 0) or "") .. "/" .. (levels.title(ctx, "g", 1, 0) or "") .. "/" .. levels.label(ctx, "g")`).String(); got != "God//Rank" {
		t.Fatalf("titles %q", got)
	}
}

// ratingLuaPrelude: a stand-in for Nakama's storage, leaderboards, users and
// notifications, then the rating module. The leaderboard ranks its entries
// as Nakama does, each with a rank of its own: by score, then subscore,
// highest first; entries with the same score and subscore go in an order of
// the stand-in's own (owner id, as Nakama's records list does).
const ratingLuaPrelude = `
nk = require("nakama")
store = {}
notes = {}
board = { exists = false, entries = {} }
names = {}
local version = 0
local function skey(collection, key, user) return collection .. "/" .. key .. "/" .. (user or "") end
nk.storage_read = function(reads)
    local out = {}
    for _, r in ipairs(reads) do
        local o = store[skey(r.collection, r.key, r.user_id)]
        if o ~= nil then
            out[#out + 1] = { collection = r.collection, key = r.key, user_id = r.user_id, value = o.value, version = o.version }
        end
    end
    return out
end
nk.storage_write = function(writes)
    for _, w in ipairs(writes) do
        local o = store[skey(w.collection, w.key, w.user_id)]
        if w.version == "*" and o ~= nil then error("exists") end
        if w.version ~= nil and w.version ~= "*" and (o == nil or o.version ~= w.version) then error("version") end
    end
    for _, w in ipairs(writes) do
        version = version + 1
        store[skey(w.collection, w.key, w.user_id)] = { value = w.value, version = tostring(version) }
    end
    return {}
end
nk.leaderboards_get_id = function(ids)
    if board.exists then return { { id = ids[1] } } end
    return {}
end
nk.leaderboard_create = function() board.exists = true end
nk.leaderboard_record_write = function(id, owner, username, score, subscore, metadata)
    -- As Nakama: a leaderboard that does not exist cannot be written.
    if not board.exists then error("leaderboard not found") end
    board.entries[owner] = { owner_id = owner, username = username, score = score, subscore = subscore, metadata = metadata }
end
nk.leaderboard_record_delete = function(id, owner) board.entries[owner] = nil end
local function ranked_entries()
    local list = {}
    for _, e in pairs(board.entries) do list[#list + 1] = e end
    table.sort(list, function(a, b)
        if a.score ~= b.score then return a.score > b.score end
        if a.subscore ~= b.subscore then return a.subscore > b.subscore end
        return a.owner_id > b.owner_id
    end)
    for i, e in ipairs(list) do e.rank = i end
    return list
end
nk.leaderboard_records_list = function(id, owners, limit, cursor, expiry)
    local list = ranked_entries()
    local start = tonumber(cursor ~= nil and cursor ~= "" and cursor or "1") or 1
    local records = {}
    if limit > 0 then
        for i = start, math.min(#list, start + limit - 1) do records[#records + 1] = list[i] end
    end
    local next_cursor = nil
    if limit > 0 and start + limit <= #list then next_cursor = tostring(start + limit) end
    local own = {}
    for _, o in ipairs(owners or {}) do
        if board.entries[o] ~= nil then own[#own + 1] = board.entries[o] end
    end
    return records, own, next_cursor, nil
end
nk.users_get_id = function(ids)
    local out = {}
    for _, id in ipairs(ids) do out[#out + 1] = { user_id = id, username = id, display_name = names[id] or id } end
    return out
end
nk.notification_send = function(user, subject, content, code, sender, persistent)
    notes[#notes + 1] = { user = user, subject = subject, content = content }
end
rating = require("ikemen_rating")
ranked = require("ikemen_ranked")

-- A player with a rating (Elo) and ranked set wins, on the leaderboard.
function player(id, elo, wins)
    local record = { rating = elo, wins = wins, losses = 0, games = wins }
    store[skey("ikemen_rating", "hdbz", id)] = { value = record, version = "p" .. id }
    nk.leaderboard_create()
    nk.leaderboard_record_write("ikemen_rating.hdbz", id, id, math.floor(elo * 1000 + 0.5), wins,
        { rating = elo, wins = wins, losses = 0, games = wins })
end
function ctx_of(user)
    return { user_id = user, username = user, env = server_env or { IKEMEN_LEVELS = levels_env } }
end
function decode(text) return nk.json_decode(text) end
`

func loadRatingLua(t *testing.T, levelsEnv string) *relayLua {
	t.Helper()
	return loadRatingLuaWith(t, levelsEnv, "")
}

// loadRatingLuaWith is loadRatingLua on a server whose runtime.env also has
// IKEMEN_RANKING = rankingEnv (when not empty), at its start (run_once, whose
// env has it and IKEMEN_LEVELS) and in every context (ctx_of).
func loadRatingLuaWith(t *testing.T, levelsEnv, rankingEnv string) *relayLua {
	t.Helper()
	return loadRatingLuaEnv(t, map[string]string{"IKEMEN_LEVELS": levelsEnv, "IKEMEN_RANKING": rankingEnv})
}

// loadRatingLuaEnv is loadRatingLua on a server whose runtime.env has env
// (empty values left out), at its start and in every context (ctx_of).
func loadRatingLuaEnv(t *testing.T, env map[string]string) *relayLua {
	t.Helper()
	m := loadRelayLua(t)
	startEnv := m.l.NewTable()
	ctxEnv := m.l.NewTable()
	for k, v := range env {
		if v != "" {
			startEnv.RawSetString(k, lua.LString(v))
			ctxEnv.RawSetString(k, lua.LString(v))
		}
	}
	m.l.SetGlobal("run_once_env", startEnv)
	m.l.SetGlobal("server_env", ctxEnv)
	m.run(t, "levels_env = [=["+env["IKEMEN_LEVELS"]+"]=]")
	m.run(t, ratingLuaPrelude)
	return m
}

// Ranks 1 to 12: player pN has rank N. Everyone has 100 wins but p9 (99).
const titlePlayers = `
for i = 1, 12 do
    player("p" .. string.format("%02d", i), 2000 - i * 10, i == 9 and 99 or 100)
end
`

func TestRatingTitlesGetRating(t *testing.T) {
	m := loadRatingLua(t, hdbzLevelsWithTitles)
	m.run(t, titlePlayers)
	m.run(t, `
local function title_of(user)
    local a = decode(rpcs.ikemen_get_rating(ctx_of(user), '{"game":"hdbz"}'))
    return a.title or "", a
end
local t, a = title_of("p01")
check(t == "God of Destruction" and a.label == "Power level" and a.wins == 100, "p01: %s %s", t, nk.json_encode(a))
check(title_of("p10") == "God of Destruction", "rank 10 holds the title")
check(title_of("p11") == "", "rank 11 does not")
check(title_of("p09") == "", "99 wins do not")
check(title_of("nobody") == "", "no entry, no title")
`)
	// Without titles in the settings, nobody's rank is looked up.
	plain := loadRatingLua(t, `{"default": {"start": 9001, "top": 1000000000, "label": "Power level"}}`)
	plain.run(t, titlePlayers)
	plain.run(t, `
local calls = 0
local list = nk.leaderboard_records_list
nk.leaderboard_records_list = function(...) calls = calls + 1; return list(...) end
local a = decode(rpcs.ikemen_get_rating(ctx_of("p01"), '{"game":"hdbz"}'))
check(a.title == nil, "no titles: %s", tostring(a.title))
-- sync_entry reads the entry once; no read for a title.
check(calls == 1, "leaderboard reads: %d", calls)
`)
}

func TestRatingTitlesLeaderboard(t *testing.T) {
	m := loadRatingLua(t, hdbzLevelsWithTitles)
	m.run(t, titlePlayers)
	m.run(t, `
local a = decode(rpcs.ikemen_leaderboard(ctx_of("p11"), '{"game":"hdbz","limit":10}'))
check(#a.records == 10 and a.cursor == "11", "page 1: %d records, cursor %s", #a.records, tostring(a.cursor))
for i, r in ipairs(a.records) do
    local want = (i == 9) and "" or "God of Destruction"
    check(r.rank == i and (r.title or "") == want, "record %d: rank %s title %s", i, tostring(r.rank), tostring(r.title))
end
check(a.mine.rank == 11 and a.mine.title == nil and a.mine.wins == 100, "mine: %s", nk.json_encode(a.mine))
local b = decode(rpcs.ikemen_leaderboard(ctx_of("p11"), '{"game":"hdbz","limit":10,"cursor":"11"}'))
check(#b.records == 2 and b.records[1].rank == 11 and b.records[1].title == nil and b.cursor == "", "page 2: %s", nk.json_encode(b))
`)
}

// Two players with the same score and wins have ranks of their own: the one
// ranked 10 holds the title, the one ranked 11 does not.
func TestRatingTitlesTies(t *testing.T) {
	m := loadRatingLua(t, hdbzLevelsWithTitles)
	m.run(t, `
for i = 1, 9 do player("a" .. i, 2000 - i * 10, 100) end
player("tie-x", 1500, 100)
player("tie-y", 1500, 100)
local a = decode(rpcs.ikemen_leaderboard(ctx_of("a1"), '{"game":"hdbz","limit":20}'))
local ranks = {}
for _, r in ipairs(a.records) do ranks[r.user_id] = r end
check(ranks["tie-y"].rank == 10 and ranks["tie-y"].title == "God of Destruction", "tie-y: %s", nk.json_encode(ranks["tie-y"]))
check(ranks["tie-x"].rank == 11 and ranks["tie-x"].title == nil, "tie-x: %s", nk.json_encode(ranks["tie-x"]))
check(decode(rpcs.ikemen_get_rating(ctx_of("tie-y"), '{"game":"hdbz"}')).title == "God of Destruction", "tie-y's rating")
check(decode(rpcs.ikemen_get_rating(ctx_of("tie-x"), '{"game":"hdbz"}')).title == nil, "tie-x's rating")
`)
}

// A set's notifications and the claim's answer carry each player's title
// before and after the set: the winner climbs from rank 11 into the top ten
// and earns the title (with their 100th win), the player they push to rank
// 11 loses it.
func TestRatingTitlesSettlement(t *testing.T) {
	m := loadRatingLua(t, hdbzLevelsWithTitles)
	m.run(t, `
for i = 1, 9 do player("a" .. i, 2000 - i * 10, 150) end
player("ten", 1500, 150)       -- rank 10: holds the title
player("climber", 1499.9, 99)  -- rank 11, one win short
local value = {
    match_id = "set-1", session = "set-1", set = 1, game = "hdbz", status = "open",
    players = { { user_id = "climber", username = "climber" }, { user_id = "ten", username = "ten" } },
    claims = {},
}
store["ikemen_ranked_sets/set-1/"] = { value = value, version = "v1" }
local ok, w, l, titles = rating.settle_set(ctx_of("climber"), value, "v1", "climber", "players")
check(ok == true, "settled: %s", tostring(ok))
check(titles.climber.before == nil and titles.climber.after == "God of Destruction", "climber: %s", nk.json_encode(titles.climber))
check(titles.ten.before == "God of Destruction" and titles.ten.after == nil, "ten: %s", nk.json_encode(titles.ten))
local by = {}
for _, n in ipairs(notes) do by[n.user] = n.content end
check(by.climber.title_before == nil and by.climber.title == "God of Destruction" and by.climber.wins == 100,
    "climber's notification: %s", nk.json_encode(by.climber))
check(by.ten.title_before == "God of Destruction" and by.ten.title == nil, "ten's notification: %s", nk.json_encode(by.ten))
`)
}

// The titles of the settings hdbz2 is to get (HDBZNakama2's community
// server) are what the README's Levels section says.
func TestLevelsTitlesReadmeExample(t *testing.T) {
	m := loadLevels(t, hdbzLevelsWithTitles)
	if !strings.Contains(m.logs[0], `levels are start 9001, top 1000000000, labelled "Power level", titles "God of Destruction" (top 10, 100 wins)`) {
		t.Fatalf("logs %v", m.logs)
	}
}
