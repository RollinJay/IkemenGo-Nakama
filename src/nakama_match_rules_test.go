package main

// The server's side of who sets the match rules (nakama/modules/
// ikemen_match_rules.lua, the matchmaker and the lobby), run with gopher-lua
// and the stand-in for Nakama's runtime module of nakama_relay_lua_test.go:
// IKEMEN_RANKED_RULES parsed and clamped, the server's rules written into
// every ranked ticket over the player's, the players' ranked clauses taken
// out of the query, the ranked generations kept apart, and the lobby
// creator's rules kept with the lobby's settings.

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/yuin/gopher-lua/parse"
)

// The scripts and modules these rules changed parse.
func TestMatchRulesScriptsParse(t *testing.T) {
	for _, path := range []string{
		"../external/script/lobby.lua", "../external/script/options.lua", "../external/script/main.lua",
		"../nakama/modules/ikemen_match_rules.lua", "../nakama/modules/ikemen_matchmaker.lua",
		"../nakama/modules/ikemen_regions.lua",
		"../nakama/modules/ikemen_levels.lua", "../nakama/modules/ikemen_ranked.lua",
		"../nakama/modules/ikemen_lobby.lua", "../nakama/modules/ikemen_session.lua",
	} {
		f, err := os.Open(filepath.FromSlash(path))
		if err != nil {
			t.Fatal(err)
		}
		_, err = parse.Parse(f, path)
		f.Close()
		if err != nil {
			t.Errorf("%s: %v", path, err)
		}
	}
}

func TestRankedRulesParseAndClamp(t *testing.T) {
	m := loadRelayLua(t)
	m.run(t, `
local rules = require("ikemen_match_rules")
local d = rules.DEFAULT

-- Not set: the built-in rules, no problems.
local s, problems = rules.parse_ranked(nil)
check(#problems == 0 and s.default.best_of == 3 and s.default.rounds == 2 and s.default.time == 99 and s.default.red_life == true,
    "built-in rules: %s", rules.describe(s.default))

-- A valid value: default and a game's entry, which takes what it leaves
-- out from default.
s, problems = rules.parse_ranked('{"default":{"best_of":5,"rounds":3,"time":-1,"switch_sides":true},"games":{"hdbz":{"best_of":1,"life":150}}}')
check(#problems == 0, "problems: %s", table.concat(problems, "; "))
check(s.default.best_of == 5 and s.default.rounds == 3 and s.default.time == -1 and s.default.switch_sides == true and s.default.life == 100,
    "default: %s", rules.describe(s.default))
local g = s.games.hdbz
check(g.best_of == 1 and g.life == 150 and g.rounds == 3 and g.switch_sides == true, "game entry: %s", rules.describe(g))
check(rules.ranked({ env = { IKEMEN_RANKED_RULES = '{"games":{"x":{"rounds":4}}}' } }, "x").rounds == 4, "ranked() of a game")
check(rules.ranked({ env = { IKEMEN_RANKED_RULES = '{"games":{"x":{"rounds":4}}}' } }, "y").rounds == 2, "ranked() of another game")

-- Out of range: clamped, and said so.
s, problems = rules.parse_ranked('{"default":{"best_of":4,"rounds":0,"time":5,"life":1000,"game_speed":-30,"max_draw_games":50}}')
local e = s.default
check(e.best_of == 5 and e.rounds == 1 and e.time == 10 and e.life == 300 and e.game_speed == -9 and e.max_draw_games == 10,
    "clamped: %s", rules.describe(e))
check(#problems == 6, "clamp problems: %s", table.concat(problems, "; "))
s = rules.parse_ranked('{"default":{"best_of":200,"time":5000}}')
check(s.default.best_of == 99 and s.default.time == 999, "upper bounds: %s", rules.describe(s.default))

-- Unknown fields and wrong types: left out (default kept), said so.
s, problems = rules.parse_ranked('{"default":{"bestof":5,"rounds":"many","dizzy":"yes"},"other":1}')
check(s.default.best_of == 3 and s.default.rounds == 2 and s.default.dizzy == true, "lenient: %s", rules.describe(s.default))
check(#problems == 3, "problems: %s", table.concat(problems, "; "))

-- Not JSON: the built-in rules.
s, problems = rules.parse_ranked("best of 5")
check(s.default.best_of == 3 and #problems == 1, "not JSON")

-- The ticket properties: every field, as text, and the version.
local p = rules.ticket_properties(rules.parse_ranked('{"default":{"best_of":7,"guard_break":true}}').default)
check(p.ranked_rules == "1" and p.ranked_best_of == "7" and p.ranked_guard_break == "true" and p.ranked_rounds == "2"
    and p.ranked_time == "99" and p.ranked_red_life == "true" and p.ranked_switch_sides == "false", "ticket properties")
`)
}

// matchmakerLua loads the matchmaker with the rating module replaced (it
// reads storage) and storage writes recorded.
const matchmakerLua = `
package.loaded["ikemen_rating"] = { read_rating = function() return { rating = 1000 } end }
local nk = require("nakama")
writes = {}
nk.storage_write = function(objects) for _, o in ipairs(objects) do writes[#writes + 1] = o end end
require("ikemen_matchmaker")

function ticket(props, query)
    local envelope = { matchmaker_add = { query = query, string_properties = props, numeric_properties = { elo_range = 100 } } }
    return hooks.MatchmakerAdd({ user_id = "u", env = { IKEMEN_RANKED_RULES = server_rules } }, envelope).matchmaker_add
end
`

func TestMatchmakerWritesServerRules(t *testing.T) {
	m := loadRelayLua(t)
	m.run(t, matchmakerLua)
	m.run(t, `
server_rules = '{"default":{"best_of":5,"rounds":3,"time":60,"switch_sides":true}}'

-- A player whose options ask for best of 7 and 1 round, from a new game.
local add = ticket({ mode = "ranked", game = "g", build = "b", region = "r", ranked_best_of = "7", ranked_switch_sides = "false",
    ranked_winner_keeps_selection = "true", ranked_rounds = "1", ranked_client = "2" },
    "+properties.build:b +properties.game:g +properties.mode:ranked +properties.ranked_best_of:7 +properties.ranked_switch_sides:false +properties.ranked_winner_keeps_selection:true +properties.region:r")
local p = add.string_properties
check(p.ranked_best_of == "5" and p.ranked_switch_sides == "true" and p.ranked_winner_keeps_selection == "false"
    and p.ranked_rounds == "3" and p.ranked_time == "60" and p.ranked_rules == "1", "server rules written: best of %s, rounds %s", p.ranked_best_of, p.ranked_rounds)
check(p.ranked_gen == "2" and p.ranked_client == nil, "generation %s, client %s", tostring(p.ranked_gen), tostring(p.ranked_client))
check(not add.query:find("ranked_best_of") and not add.query:find("ranked_switch") and not add.query:find("ranked_winner"),
    "the player's ranked clauses stayed: %s", add.query)
check(add.query:find("+properties.ranked_gen:2", 1, true) and add.query:find("+properties.game:g", 1, true)
    and add.query:find("+properties.elo:>=900", 1, true), "query: %s", add.query)

-- An older game (no ranked_client): generation 1, same server rules.
add = ticket({ mode = "ranked", game = "g", build = "b", ranked_best_of = "9" }, "+properties.mode:ranked +properties.ranked_best_of:9")
check(add.string_properties.ranked_best_of == "5" and add.string_properties.ranked_gen == "1"
    and add.query:find("+properties.ranked_gen:1", 1, true) and not add.query:find("ranked_best_of:9"), "older game: %s", add.query)

-- Unranked: the default set fields, no rules, no generation; the casual
-- pool is not split by players' ranked options.
add = ticket({ mode = "unranked", game = "g", ranked_best_of = "9", ranked_switch_sides = "true", ranked_client = "2", qm_client = "1" },
    "+properties.game:g +properties.mode:unranked +properties.ranked_best_of:9 +properties.ranked_switch_sides:true")
p = add.string_properties
check(p.ranked_best_of == "3" and p.ranked_switch_sides == "false" and p.ranked_rules == nil and p.ranked_gen == nil, "unranked properties")
check((add.query:gsub(" [%+%-]?properties%.region[%w_]*:%S*", "")) == "+properties.game:g +properties.mode:unranked", "unranked query: %s", add.query)

-- The built-in rules when the server sets none.
server_rules = nil
add = ticket({ mode = "ranked", game = "g", ranked_client = "2" }, "")
check(add.string_properties.ranked_best_of == "3" and add.string_properties.ranked_rounds == "2"
    and add.query:find("^%+properties%.ranked_gen:2"), "built-in rules: %s", add.query)
`)
}

func TestMatchmakerMatchedUsesTicketRules(t *testing.T) {
	m := loadRelayLua(t)
	m.run(t, matchmakerLua)
	m.run(t, `
server_rules = '{"default":{"best_of":5,"rounds":3,"life":150}}'
local function user(id, gen)
    local p = ticket({ mode = "ranked", game = "g", build = "b", ranked_client = gen }, "").string_properties
    return { presence = presence(id), properties = p }
end

-- Two new games: a ranked session with the server's rules, recorded in
-- the set.
local id = hooks.matchmaker_matched({ env = {} }, { user("a", "2"), user("b", "2") })
local params = created[#created].params
check(params.mode == "ranked" and params.ranked_best_of == "5", "session %s best of %s", params.mode, tostring(params.ranked_best_of))
check(type(params.ranked_rules) == "table" and params.ranked_rules.rounds == 3 and params.ranked_rules.life == 150
    and params.ranked_rules.best_of == nil, "session rules")
local set = writes[1] and writes[1].value
check(set ~= nil and set.best_of == 5 and set.rules.rounds == 3, "set record")

-- A new and an older game (if a query let them meet): unranked.
hooks.matchmaker_matched({ env = {} }, { user("c", "2"), user("d", nil) })
params = created[#created].params
check(params.mode == "unranked" and params.ranked_rules == nil, "mixed generations: %s", params.mode)
`)
	if m.logged("logger_warn", "tickets differ in ranked_gen") != 1 {
		t.Fatalf("no warning about the generations: %v", m.logs)
	}
}

// A lobby keeps its creator's rules with its settings; settings from an
// older game (no rules) keep them, invalid values are left out or clamped.
func TestLobbyKeepsCreatorRules(t *testing.T) {
	m := loadRelayLua(t)
	m.run(t, `
local lobby = require("ikemen_lobby")
local ctx = { match_id = "lobby.node", env = {} }
lstate = lobby.match_init(ctx, { creator = "a", game = "", build = "",
    settings = { name = "L", rounds = 0, time = 0, rules = { rounds = 3, time = 60, life = 500, game_speed = 2, guard_break = true, dizzy = "x", cheat = 1 } } })
local r = lstate.settings.rules
check(r ~= nil and r.v == 1 and r.rounds == 3 and r.time == 60 and r.life == 300 and r.game_speed == 2 and r.guard_break == true,
    "creator's rules: %s", require("nakama").json_encode(r or {}))
check(r.dizzy == nil and r.cheat == nil and r.best_of == nil, "invalid or unknown rules kept")

local d = new_dispatcher()
d.match_label_update = function() end
lstate = lobby.match_join(ctx, d, 1, lstate, { presence("a"), presence("b") })
local function settings(from, body)
    d = new_dispatcher()
    d.match_label_update = function() end
    lstate = lobby.match_loop(ctx, d, 2, lstate, { message(presence(from), body, OP_LOBBY_COMMAND) })
end
OP_LOBBY_COMMAND = 0x494B4C13
-- An older game's settings: no rules, the creator's stay.
settings("a", '{"kind":"settings","settings":{"rounds":2}}')
check(lstate.settings.rounds == 2 and lstate.settings.rules ~= nil and lstate.settings.rules.life == 300, "older host's settings")
-- New rules from the host replace them.
settings("a", '{"kind":"settings","settings":{"rules":{"life":80}}}')
check(lstate.settings.rules.life == 80 and lstate.settings.rules.rounds == nil, "host's new rules")
-- Only the host changes them.
settings("b", '{"kind":"settings","settings":{"rules":{"life":200}}}')
check(lstate.settings.rules.life == 80, "a member changed the rules")
`)
}
