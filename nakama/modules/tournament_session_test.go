package ikemenmodules

// The session of an online tournament set (ikemen_session.lua, mode
// "tournament"): forfeits as in ranked play, no "Play Another Set", only
// the paired players, test AI keeps the mode, the evidence it gives the
// venue (a game played, a player who left), and that it writes nothing of
// the ranked records.

import "testing"

const tournamentSessionPrelude = `
session = require("ikemen_session")
OP_CHOICE, OP_DECISION = 0x494B5243, 0x494B5244

-- A session of mode with players a and b joined (params adds to its
-- params).
function new_session(mode, params, match_id)
    local S = { ctx = { env = ENV, match_id = match_id or "session-1" }, tick = 0, d = new_dispatcher() }
    local p = { mode = mode, game = "g", expected_users = { { presence = presence("u1") }, { presence = presence("u2") } } }
    for k, x in pairs(params or {}) do p[k] = x end
    local label
    S.state, _, label = session.match_init(S.ctx, p)
    S.label = nk.json_decode(label)
    S.state = session.match_join(S.ctx, S.d, 0, S.state, { presence("u1"), presence("u2") })
    return S
end

function choose(S, user, action, extra)
    local c = { version = 1, round = S.state.rematch_round, action = action }
    for k, x in pairs(extra or {}) do c[k] = x end
    S.tick = S.tick + 1
    S.state = session.match_loop(S.ctx, S.d, S.tick, S.state, { message(user, OP_CHOICE, nk.json_encode(c)) })
end

function leave(S, user)
    S.state = session.match_leave(S.ctx, S.d, S.tick, S.state, { presence(user) })
end

-- The last rematch decision the session sent.
function decision(S)
    local out
    for _, m in ipairs(S.d.sent) do
        if m.op == OP_DECISION then out = nk.json_decode(m.data) end
    end
    return out
end
`

func tournamentSessionHarness(t *testing.T) *luaHarness {
	h := tournamentFloorHarness(t)
	h.run(t, tournamentSessionPrelude)
	return h
}

// Forfeits, new_set, joins and test AI in a tournament session.
func TestTournamentSessionMode(t *testing.T) {
	h := tournamentSessionHarness(t)
	h.run(t, `
local tt = { id = "t-1", set = "W1-1", gen = 3 }
local S = new_session("tournament", { tournament = tt })
check(S.state.mode == "tournament" and S.state.sets and not S.state.ranked, "state %s %s", S.state.mode, tostring(S.state.ranked))
check(S.label.mode == "tournament" and S.label.tournament.id == "t-1" and S.label.tournament.set == "W1-1"
    and S.label.tournament.gen == nil, "label %s", nk.json_encode(S.label))
-- A forfeit between games resolves forfeit.
choose(S, "u1", "forfeit")
local d = decision(S)
check(d.action == "forfeit" and d.source_user_id == "u1" and d.reason == "player_forfeit", "forfeit %s", nk.json_encode(d))
check(S.state.decided[1], "the set is decided after a forfeit")
-- new_set (after a set's last game) resolves exit.
S = new_session("tournament", { tournament = tt })
choose(S, "u1", "new_set", { set_final = true })
d = decision(S)
check(d.action == "exit" and d.reason == "invalid_new_set_action", "new_set %s", nk.json_encode(d))
check(S.state.set_no == 1, "another set began")
-- A departure mid-set with a choice waiting is the leaver's forfeit.
S = new_session("tournament", { tournament = tt })
choose(S, "u1", "rematch", { snapshot = { version = 1, stageNo = 1, p1teammode = "single", p2teammode = "single",
    p1 = { { ref = 1, pal = 1 } }, p2 = { { ref = 2, pal = 1 } } } })
leave(S, "u2")
d = decision(S)
check(d.action == "forfeit" and d.source_user_id == "u2" and d.reason == "opponent_left", "departure %s", nk.json_encode(d))
-- An unranked session still exits there (unchanged).
local U = new_session("unranked")
choose(U, "u1", "forfeit")
check(decision(U).action == "exit" and decision(U).reason == "invalid_forfeit_action", "unranked forfeit")
-- A stranger cannot join.
local _, okj, why = session.match_join_attempt(S.ctx, S.d, 0, S.state, presence("u9"), {})
check(okj == false and why:find("not matched", 1, true), "stranger joined: %s", tostring(why))
_, okj = session.match_join_attempt(S.ctx, S.d, 0, S.state, presence("u1"), {})
check(okj == true, "a player was refused")
-- Test AI keeps the tournament mode; it still turns ranked into unranked.
local T = new_session("tournament", { tournament = tt, test_ai = true })
check(T.state.mode == "tournament" and T.state.test_ai and T.label.test_ai == true and T.label.mode == "tournament",
    "test AI %s", nk.json_encode(T.label))
local R = new_session("ranked", { test_ai = true })
check(R.state.mode == "unranked" and not R.state.ranked, "ranked with test AI: %s", R.state.mode)
-- A bad tournament param is left out of the label.
local B = new_session("tournament", { tournament = { id = 5, set = "W1-1", gen = 1 } })
check(B.state.tournament == nil and B.label.tournament == nil, "bad tournament param kept")
`)
}

// The evidence reaches the venue's call (played on the first valid
// rematch choice while both players are in, left when a player leaves the
// other mid-set), only for the call's own session and gen; nothing is
// written to ikemen_ranked*.
func TestTournamentSessionEvidence(t *testing.T) {
	h := tournamentSessionHarness(t)
	h.run(t, `
local id = event(4)
ok("alice", "start", { id = id })
-- Online calls (the setting comes with the RPC changes; set it here).
-- (The settings call makes the venue record.)
ok("alice", "call", { id = id, action = "settings", settings = { auto_call = true } })
venue_record(id).settings.online_calls = "all"
ok("alice", "call", { id = id, action = "run" })
local c = find(venue_record(id).calls, function(x) return x.online end)
check(c and c.online, "no online call: %s", nk.json_encode(venue_record(id).calls))
c.session, c.state = "match-1", "playing"
-- The session runs (else the server's timers would put the call back).
running["match-1"] = "ikemen_session"
local ua, ub = user_of(c.a), user_of(c.b)
local function new_set_session(match_id, gen)
    local S = { ctx = { env = ENV, match_id = match_id }, tick = 0, d = new_dispatcher() }
    S.state = session.match_init(S.ctx, { mode = "tournament", tournament = { id = id, set = c.set, gen = gen or c.gen },
        expected_users = { { presence = presence(ua) }, { presence = presence(ub) } } })
    S.state = session.match_join(S.ctx, S.d, 0, S.state, { presence(ua), presence(ub) })
    return S
end
local function stored_call()
    return find(venue_record(id).calls, function(x) return x.set == c.set end)
end
written = {}
-- Another session (an old attempt) or another gen changes nothing.
local old = new_set_session("match-0")
choose(old, ua, "rematch", { snapshot = {} })
check(not stored_call().played, "an old session marked played")
local other = new_set_session("match-1", c.gen + 1)
choose(other, ua, "select")
check(not stored_call().played, "another gen marked played")
-- A player alone in the session, or a choice that is not a valid action,
-- is no evidence of a game.
local alone = { ctx = { env = ENV, match_id = "match-1" }, tick = 0, d = new_dispatcher() }
alone.state = session.match_init(alone.ctx, { mode = "tournament", tournament = { id = id, set = c.set, gen = c.gen },
    expected_users = { { presence = presence(ua) }, { presence = presence(ub) } } })
alone.state = session.match_join(alone.ctx, alone.d, 0, alone.state, { presence(ua) })
choose(alone, ua, "bogus")
choose(alone, ua, "select")
check(not stored_call().played, "a player alone marked played")
local S = new_set_session("match-1")
choose(S, ua, "bogus")
check(not stored_call().played, "an invalid action marked played")
choose(S, ua, "select", { round = S.state.rematch_round + 1 })
check(not stored_call().played, "another round's choice marked played")
-- The first valid rematch choice with both players in: played.
choose(S, ua, "select")
check(stored_call().played == true, "played %s", nk.json_encode(stored_call()))
choose(S, ub, "select")
-- A player leaves the other mid-set: left.
leave(S, ub)
local sc = stored_call()
check(sc.left.b == true and sc.left.a == false, "left %s", nk.json_encode(sc.left))
-- The last player leaving ends the session; no second note.
leave(S, ua)
check(stored_call().left.a == false, "the last player counted as leaving the other")
-- After a decided set, leaving is not noted.
stored_call().left = { a = false, b = false }
local D = new_set_session("match-1")
choose(D, ua, "exit", { set_final = true })
leave(D, ua)
check(stored_call().left.a == false, "left after the set was decided")
-- Nothing ranked was written.
for k in pairs(written) do
    check(k:find("^ikemen_tournament") ~= nil, "written outside the tournament collections: %s", k)
end
check(written.ikemen_tournament_venue, "the venue was not written")
`)
}
