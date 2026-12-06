package ikemenmodules

// A new event's default rules (ikemen_tournament.lua, default_rules): an
// event created without match rules gets the server's ranked rules for its
// game (IKEMEN_RANKED_RULES, its games entry or its default), and one
// without options.best_of gets the ranked best_of. An organiser's own
// choice always wins (rules {} too: no rules), and a server without
// IKEMEN_RANKED_RULES creates events as before (no rules, no fixed
// best-of). list and get answer the defaults (default_rules,
// default_best_of) for newer games' create forms. Over the stand-in Nakama
// of luaharness_test.go and the tournament RPC prelude
// (tournament_rpc_test.go).

import "testing"

// The ranked rules hdbz2 runs (its runtime.env), plus a games entry.
const tournamentDefaultRulesPrelude = `
HDBZ_RULES = '{"default":{"best_of":3,"switch_sides":false,"winner_keeps_selection":true,"rounds":3,"time":99,' ..
    '"life":100,"game_speed":0,"max_draw_games":1,"auto_guard":false,"guard_break":false,"dizzy":false,' ..
    '"red_life":true},"games":{"other":{"best_of":5,"rounds":1}}}'

-- keys: the sorted keys of t, joined by commas.
function keys(t)
    local out = {}
    for k in pairs(t or {}) do out[#out + 1] = k end
    table.sort(out)
    return table.concat(out, ",")
end
`

func tournamentDefaultRulesHarness(t *testing.T) *luaHarness {
	h := tournamentRPCHarness(t)
	h.run(t, tournamentDefaultRulesPrelude)
	return h
}

// With IKEMEN_RANKED_RULES, create without rules or best_of takes the
// ranked rules of the event's game: the match fields and the set rules
// clean_rules takes (never best_of, which is the option), and best_of as
// options.best_of; a sets' best-of follows it.
func TestTournamentDefaultRulesFromRanked(t *testing.T) {
	h := tournamentDefaultRulesHarness(t)
	h.run(t, `
ENV.IKEMEN_RANKED_RULES = HDBZ_RULES
local v = ok("alice", "create", { name = "Cup", entrants = { { name = "P1" }, { name = "P2" } } })
local r = v.rules
check(keys(r) == "auto_guard,dizzy,game_speed,guard_break,life,max_draw_games,red_life,rounds,switch_sides,time,v," ..
    "winner_keeps_selection", "rule fields %s", nk.json_encode(r))
check(r.v == 1 and r.rounds == 3 and r.time == 99 and r.life == 100 and r.max_draw_games == 1 and r.red_life == true
    and r.winner_keeps_selection == true and r.switch_sides == false and r.dizzy == false, "rules %s", nk.json_encode(r))
check(v.options.best_of == 3, "best_of %s", tostring(v.options.best_of))
-- Stored so, and a started event's sets play best of 3.
local stored = store["ikemen_tournament/" .. v.id .. "/"].value
check(stored.rules.rounds == 3 and stored.options.best_of == 3, "stored %s", nk.json_encode(stored.rules))
ok("alice", "start", { id = v.id })
check(ok("alice", "get", { id = v.id }).sets[1].best_of == 3, "the set's best_of")

-- A games entry: its own fields, the default's for the rest.
v = ok("alice", "create", { name = "Other", game = "other" })
check(v.rules.rounds == 1 and v.rules.time == 99 and v.rules.winner_keeps_selection == true and v.options.best_of == 5,
    "games entry %s best_of %s", nk.json_encode(v.rules), tostring(v.options.best_of))

-- list answers the defaults of the default entry (the create form sends
-- no game); get those of the event's game. Both to any caller.
local list = ok("bob", "list", {})
check(list.default_best_of == 3 and list.default_rules.rounds == 3 and list.default_rules.time == 99
    and list.default_rules.best_of == nil, "list defaults %s %s", nk.json_encode(list.default_rules),
    tostring(list.default_best_of))
local got = ok("bob", "get", { id = v.id })
check(got.default_best_of == 5 and got.default_rules.rounds == 1, "get defaults %s %s",
    nk.json_encode(got.default_rules), tostring(got.default_best_of))
-- An unchanged get answers only {unchanged, since}.
local again = ok("bob", "get", { id = v.id, since = got.since })
check(again.unchanged == true and again.default_rules == nil, "unchanged %s", nk.json_encode(again))
`)
}

// An organiser's own rules and best-of win over the defaults: rules are
// taken as given (nothing filled in beside them), rules {} means none,
// and options without best_of still get the default best_of, which update
// can take off again (no fixed score).
func TestTournamentDefaultRulesExplicitWins(t *testing.T) {
	h := tournamentDefaultRulesHarness(t)
	h.run(t, `
ENV.IKEMEN_RANKED_RULES = HDBZ_RULES
local v = ok("alice", "create", { name = "Cup", rules = { rounds = 2, time = 60 }, options = { best_of = 1 } })
check(keys(v.rules) == "rounds,time,v" and v.rules.rounds == 2 and v.rules.time == 60, "own rules %s",
    nk.json_encode(v.rules))
check(v.options.best_of == 1, "own best_of %s", tostring(v.options.best_of))
v = ok("alice", "create", { name = "Bare", rules = {} })
check(next(v.rules) == nil and v.options.best_of == 3, "rules {} %s best_of %s", nk.json_encode(v.rules),
    tostring(v.options.best_of))
-- The 49cf9e8d create form: options with sign-up only (BEST OF: ANY).
v = ok("alice", "create", { name = "Form", format = "single", options = { signup = "closed" } })
check(v.options.best_of == 3 and v.options.signup == "closed" and v.rules.rounds == 3, "form %s",
    nk.json_encode(v.options))
-- pools_best_of and the rest stay the organiser's.
v = ok("alice", "create", { name = "Pools", format = "pools", options = { pools_best_of = 1 } })
check(v.options.best_of == 3 and v.options.pools_best_of == 1, "pools %s", nk.json_encode(v.options))
-- update sets the options whole: without best_of, no fixed score.
v = ok("alice", "update", { id = v.id, options = { pools_best_of = 1 } })
check(v.options.best_of == nil and v.options.pools_best_of == 1, "updated %s", nk.json_encode(v.options))
-- Bad rules are still refused, defaults or not.
denied(3, "best_of is an option", "alice", "create", { name = "Bad", rules = { best_of = 3 } })
`)
}

// Without IKEMEN_RANKED_RULES (unset or blank), create is as before these
// defaults: no rules, no fixed best-of, and list and get answer no
// defaults. A value that is not JSON gives the built-in ranked rules, as
// ranked sets get.
func TestTournamentDefaultRulesUnset(t *testing.T) {
	h := tournamentDefaultRulesHarness(t)
	h.run(t, `
for _, value in ipairs({ false, "", "  " }) do
    ENV.IKEMEN_RANKED_RULES = value or nil
    local v = ok("alice", "create", { name = "Cup" })
    check(next(v.rules) == nil and v.options.best_of == nil, "%q: rules %s best_of %s", tostring(value),
        nk.json_encode(v.rules), tostring(v.options.best_of))
    check(v.default_rules == nil and v.default_best_of == nil, "create answered defaults")
    local got = ok("alice", "get", { id = v.id })
    check(got.default_rules == nil and got.default_best_of == nil, "get defaults %s", nk.json_encode(got.default_rules))
    local list = ok("alice", "list", {})
    check(list.default_rules == nil and list.default_best_of == nil, "list defaults")
    ok("alice", "delete", { id = v.id })
end
ENV.IKEMEN_RANKED_RULES = "not json"
local v = ok("alice", "create", { name = "Built-in" })
check(v.rules.rounds == 2 and v.rules.time == 99 and v.rules.winner_keeps_selection == false and v.options.best_of == 3,
    "built-in %s best_of %s", nk.json_encode(v.rules), tostring(v.options.best_of))
`)
}
