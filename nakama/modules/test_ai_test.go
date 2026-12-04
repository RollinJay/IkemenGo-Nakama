package ikemenmodules

// Test AI for online tests (ikemen_test_ai.lua): which accounts the server
// runner allows, the matchmaker hook that writes test_ai only for them (and
// keeps testers and players apart), the session that is never ranked with
// a tester, and the lobby's joins, member list, label and stream headers.

import "testing"

// The permission env: IKEMEN_TEST_AI (off | on | all, default on) and
// IKEMEN_TEST_AI_USERS (comma-separated user IDs).
func TestTestAIPermission(t *testing.T) {
	h := newLuaHarness(t)
	h.run(t, `
local test_ai = require("ikemen_test_ai")
local function ctx(env) return { env = env } end
local function mode(env) return test_ai.mode(ctx(env)) end
local function allowed(env, user) return test_ai.allowed(ctx(env), user) end

-- Nothing set: off, nobody.
check(mode({}) == "off" and not allowed({}, "a"), "unset: %s", mode({}))
check(test_ai.mode(nil) == "off" and not test_ai.allowed(nil, "a"), "no context")
-- A list: only its users (spaces and empty entries ignored).
local list = { IKEMEN_TEST_AI_USERS = " a , ,b,, c d " }
check(mode(list) == "list", "list: %s", mode(list))
check(allowed(list, "a") and allowed(list, "b") and allowed(list, "cd"), "listed users")
check(not allowed(list, "c") and not allowed(list, "x") and not allowed(list, "") and not allowed(list, nil), "unlisted users")
-- on with a list is the same; on with an empty list is off.
check(mode({ IKEMEN_TEST_AI = "on", IKEMEN_TEST_AI_USERS = "a" }) == "list", "on + list")
check(mode({ IKEMEN_TEST_AI = "on", IKEMEN_TEST_AI_USERS = " , " }) == "off", "on + empty list")
-- off wins over a list.
check(mode({ IKEMEN_TEST_AI = "OFF", IKEMEN_TEST_AI_USERS = "a" }) == "off", "off + list")
check(not allowed({ IKEMEN_TEST_AI = "off", IKEMEN_TEST_AI_USERS = "a" }, "a"), "off + list allows nobody")
-- all: every account (but not an empty user ID).
check(mode({ IKEMEN_TEST_AI = " All " }) == "all", "all")
check(allowed({ IKEMEN_TEST_AI = "all" }, "anyone") and not allowed({ IKEMEN_TEST_AI = "all" }, ""), "all allows accounts")
-- An unknown value counts as on.
check(mode({ IKEMEN_TEST_AI = "yes", IKEMEN_TEST_AI_USERS = "a" }) == "list", "unknown value")

-- Levels: whole numbers 0-8, numbers or one digit.
for _, v in ipairs({ 0, 1, 8, "0", "4", "8" }) do
    check(test_ai.level(v) == tonumber(v), "level %s", tostring(v))
end
for _, v in ipairs({ 9, -1, 1.5, "9", "-1", "08", "1.5", "x", "", true, {} }) do
    check(test_ai.level(v) == nil, "level %s accepted", tostring(v))
end
`)
}

// The RPC answers whether the caller may, with its user ID, needs a
// player's session, and is rate limited.
func TestTestAIRPC(t *testing.T) {
	h := newLuaHarness(t)
	h.run(t, `
require("ikemen_test_ai")
local env = { IKEMEN_TEST_AI_USERS = "tester" }
local function call(user, e)
    return try(rpcs.ikemen_test_ai, { user_id = user, env = e or env }, "{}")
end
local r = nk.json_decode(call("tester"))
check(r.enabled == true and r.allowed == true and r.user_id == "tester" and r.max_level == 8, "tester: %s", nk.json_encode(r))
r = nk.json_decode(call("player"))
check(r.enabled == true and r.allowed == false and r.user_id == "player", "player: %s", nk.json_encode(r))
r = nk.json_decode(call("tester", {}))
check(r.enabled == false and r.allowed == false, "feature off: %s", nk.json_encode(r))
local _, msg, code = try(rpcs.ikemen_test_ai, { env = env }, "{}")
check(code == 7, "no session: %s %s", tostring(msg), tostring(code))
_, msg, code = call("")
check(code == 7, "empty user: %s", tostring(code))
-- 20 a minute per account.
for i = 2, 20 do check(call("player") ~= nil, "call %d", i) end
_, msg, code = call("player")
check(code == 8, "21st call: %s %s", tostring(msg), tostring(code))
check(call("tester") ~= nil, "another account")
now_ms = now_ms + 121000
check(call("player") ~= nil, "later")
`)
}

// testAIMatchmaker loads the matchmaker with the rating module replaced
// (it reads storage) and ranked.create_set recorded.
const testAIMatchmaker = `
package.loaded["ikemen_rating"] = {
    read_rating = function() return { rating = 1000 } end,
    ticket_rank = function() return {}, {} end,
}
sets = {}
local ranked = require("ikemen_ranked")
ranked.create_set = function(match_id, set_no, v) sets[#sets + 1] = { match_id = match_id, set_no = set_no } end
require("ikemen_matchmaker")

function ticket(user, env, props, query)
    local envelope = { matchmaker_add = { query = query or "", string_properties = props, numeric_properties = { elo_range = 100 } } }
    return rt_before.MatchmakerAdd({ user_id = user, env = env }, envelope).matchmaker_add
end

function try_ticket(user, env, props, query)
    return try(ticket, user, env, props, query)
end

function has(query, clause) return query:find(clause, 1, true) ~= nil end
`

// The hook writes test_ai and test_pool only for allowed accounts, strips
// what a game wrote itself, refuses denied accounts and ranked tickets, and
// keeps testers and players apart only while the feature is on.
func TestTestAIMatchmakerHook(t *testing.T) {
	h := newLuaHarness(t)
	h.run(t, testAIMatchmaker)
	h.run(t, `
local env = { IKEMEN_TEST_AI_USERS = "tester,tester2" }
local base = "+properties.game:g +properties.mode:unranked"

-- An allowed tester: the server's values and the pool clause.
local add = ticket("tester", env, { mode = "unranked", game = "g", qm_client = "1", test_ai_req = "8" }, base)
local p = add.string_properties
check(p.test_ai == "8" and p.test_pool == "1" and p.test_ai_req == nil, "tester props: %s %s %s", tostring(p.test_ai), tostring(p.test_pool), tostring(p.test_ai_req))
check(has(add.query, "+properties.test_pool:1") and not has(add.query, "-properties.test_pool"), "tester query: %s", add.query)
check(has(add.query, "+properties.game:g"), "the game's clauses stay: %s", add.query)
-- A person as a tester (level 0).
add = ticket("tester2", env, { mode = "unranked", game = "g", qm_client = "1", test_ai_req = "0" }, base)
check(add.string_properties.test_ai == "0" and has(add.query, "+properties.test_pool:1"), "level 0: %s", add.query)

-- A game cannot write the server's values, nor its clauses.
add = ticket("player", env, { mode = "unranked", game = "g", qm_client = "1", test_ai = "8", test_pool = "1" },
    base .. " +properties.test_pool:1 +properties.test_ai:8")
p = add.string_properties
check(p.test_ai == nil and p.test_pool == nil, "forged props kept: %s %s", tostring(p.test_ai), tostring(p.test_pool))
check(not has(add.query, "+properties.test_pool") and not has(add.query, "test_ai") and has(add.query, "-properties.test_pool:1"),
    "forged query: %s", add.query)
local envelope = { matchmaker_add = { query = base, string_properties = { mode = "unranked", qm_client = "1" }, numeric_properties = { test_ai = 8, test_pool = 1 } } }
add = rt_before.MatchmakerAdd({ user_id = "player", env = env }, envelope).matchmaker_add
check(add.numeric_properties.test_ai == nil and add.numeric_properties.test_pool == nil, "forged numeric props kept")

-- A forged clause in a tester's query does not widen it.
add = ticket("tester", env, { mode = "unranked", game = "g", qm_client = "1", test_ai_req = "4" }, base .. " -properties.test_pool:1")
check(not has(add.query, "-properties.test_pool") and has(add.query, "+properties.test_pool:1"), "tester's forged clause: %s", add.query)

-- A denied account, an invalid level, a ranked ticket.
local r, msg, code = try_ticket("player", env, { mode = "unranked", game = "g", test_ai_req = "8" }, base)
check(r == nil and code == 7 and msg == "Test AI is not allowed for this account on this server", "denied: %s %s", tostring(msg), tostring(code))
r, msg, code = try_ticket("tester", env, { mode = "unranked", game = "g", test_ai_req = "9" }, base)
check(r == nil and code == 3, "invalid level: %s %s", tostring(msg), tostring(code))
r, msg, code = try_ticket("tester", env, { mode = "ranked", game = "g", ranked_client = "2", test_ai_req = "8" }, "+properties.mode:ranked")
check(r == nil and code == 9 and msg == "Test AI is never used in ranked matches", "ranked: %s %s", tostring(msg), tostring(code))
r, msg, code = try_ticket("tester", { IKEMEN_TEST_AI = "all" }, { mode = "ranked", game = "g", test_ai_req = "0" }, "")
check(r == nil and code == 9, "ranked with all: %s", tostring(code))

-- Feature on: a normal unranked ticket stays out of the test pool; a
-- normal ranked ticket is not changed by it.
add = ticket("player", env, { mode = "unranked", game = "g", qm_client = "1" }, base)
check(has(add.query, "-properties.test_pool:1"), "player query: %s", add.query)
add = ticket("player", env, { mode = "ranked", game = "g", ranked_client = "2" }, "+properties.mode:ranked")
check(not has(add.query, "test_pool"), "ranked query: %s", add.query)

-- Feature off: no request is allowed, and a normal ticket is exactly what
-- it was before test AI existed.
r, msg, code = try_ticket("tester", {}, { mode = "unranked", game = "g", test_ai_req = "8" }, base)
check(r == nil and code == 7, "off: %s", tostring(code))
local function plain() return { mode = "unranked", game = "g", build = "b", qm_client = "1" } end
local a = ticket("player", {}, plain(), base)
local b = ticket("player", { IKEMEN_TEST_AI = "off", IKEMEN_TEST_AI_USERS = "tester" }, plain(), base)
check(a.query == base and b.query == base, "off queries: %q %q", a.query, b.query)
check(nk.json_encode(a.string_properties) == nk.json_encode(b.string_properties), "off props differ")
check(a.string_properties.test_ai == nil and a.string_properties.test_pool == nil, "off props")
`)
}

// A matched pair with a tester is never ranked: the session is unranked, is
// told about test AI and no set is recorded.
func TestTestAIMatchmakerMatched(t *testing.T) {
	h := newLuaHarness(t)
	h.run(t, testAIMatchmaker)
	h.run(t, `
local function user(id, props)
    return { presence = presence(id), properties = props }
end
-- Two testers (unranked).
rt_before.matchmaker_matched({ env = {} }, {
    user("a", { mode = "unranked", game = "g", test_ai = "8", test_pool = "1" }),
    user("b", { mode = "unranked", game = "g", test_ai = "0", test_pool = "1" }) })
local params = created[#created].params
check(params.mode == "unranked" and params.test_ai == true, "testers: %s %s", params.mode, tostring(params.test_ai))
-- A ranked pair with a tester (cannot come through the hook): unranked, no set.
rt_before.matchmaker_matched({ env = {} }, {
    user("a", { mode = "ranked", game = "g", ranked_best_of = "3", ranked_gen = "2", test_ai = "8" }),
    user("b", { mode = "ranked", game = "g", ranked_best_of = "3", ranked_gen = "2" }) })
params = created[#created].params
check(params.mode == "unranked" and params.test_ai == true and #sets == 0, "ranked with a tester: %s, %d sets", params.mode, #sets)
-- Two ranked players: ranked, a set, no test_ai.
rt_before.matchmaker_matched({ env = {} }, {
    user("a", { mode = "ranked", game = "g", ranked_best_of = "3", ranked_gen = "2" }),
    user("b", { mode = "ranked", game = "g", ranked_best_of = "3", ranked_gen = "2" }) })
params = created[#created].params
check(params.mode == "ranked" and params.test_ai == nil and #sets == 1, "ranked: %s, %d sets", params.mode, #sets)
local warned = false
for _, line in ipairs(logs) do
    if line:find("a ranked pair with test AI", 1, true) then warned = true end
end
check(warned, "no warning about the ranked pair")
`)
}

// The session of a pair with a tester is unranked, says so in its label,
// and never records a next set, even if it were ranked.
func TestTestAISessionNeverRanked(t *testing.T) {
	h := newLuaHarness(t)
	h.run(t, `
sets = {}
local ranked = require("ikemen_ranked")
ranked.create_set = function(match_id, set_no) sets[#sets + 1] = set_no end
local session = require("ikemen_session")
local OP_CHOICE = 0x494B5243
local ctx = { env = {}, match_id = "session-1" }
local state = session.match_init(ctx, { mode = "ranked", game = "g", test_ai = true,
    expected_users = { { presence = presence("a") }, { presence = presence("b") } } })
check(state.mode == "unranked" and state.ranked == false and state.test_ai == true, "session: %s %s", tostring(state.mode), tostring(state.ranked))
local _, _, l = session.match_init(ctx, { mode = "unranked", game = "g", test_ai = true, expected_users = {} })
check(type(l) == "string" and nk.json_decode(l).test_ai == true, "label: %s", tostring(l))
local _, _, plain = session.match_init(ctx, { mode = "unranked", game = "g", expected_users = {} })
check(nk.json_decode(plain).test_ai == nil, "a normal session's label: %s", plain)

-- The backstop: a session that were ranked with test AI records no next set.
local d = new_dispatcher()
state = session.match_join(ctx, d, 0, state, { presence("a"), presence("b") })
state.mode, state.ranked = "ranked", true
for _, u in ipairs({ "a", "b" }) do
    state = session.match_loop(ctx, d, 1, state, { message(u, OP_CHOICE,
        nk.json_encode({ version = 1, round = state.rematch_round, action = "new_set", set_final = true })) })
end
check(#sets == 0, "a next set was recorded: %d", #sets)
-- Without test AI the same records one.
state.test_ai = false
for _, u in ipairs({ "a", "b" }) do
    state = session.match_loop(ctx, d, 2, state, { message(u, OP_CHOICE,
        nk.json_encode({ version = 1, round = state.rematch_round, action = "new_set", set_final = true })) })
end
check(#sets == 1, "without test AI: %d sets", #sets)
`)
}

// Lobby joins with test_ai: refused for denied accounts and invalid levels,
// the server's level in the member list, the pairing and the label; a
// rejoin without it is a normal member's.
func TestTestAILobby(t *testing.T) {
	h := lobbyHarness(t)
	h.run(t, `
local env = { IKEMEN_TEST_AI_USERS = "a,b" }
local L = new_lobby(env)
local ok, reason = join(L, "a", { test_ai = "8" })
check(ok, "allowed tester: %s", tostring(reason))
ok, reason = join(L, "c", { test_ai = "8" })
check(not ok and reason == "Test AI is not allowed for this account on this server", "denied: %s", tostring(reason))
ok, reason = join(L, "b", { test_ai = "x" })
check(not ok and reason == "Invalid test AI level", "invalid: %s", tostring(reason))
check(join(L, "b", { test_ai = "0" }), "a person as a tester")
check(join(L, "c"), "a normal member")
check(L.state.players.a.test_ai == 8 and L.state.players.b.test_ai == 0 and L.state.players.c.test_ai == nil, "levels")

-- The label counts testers.
loop(L)
local label = nk.json_decode(L.d.label)
check(label.test_ai == 2, "label: %s", tostring(L.d.label))

-- The state: members and the pairing.
local function last_state()
    for i = #L.d.sent, 1, -1 do
        local m = L.d.sent[i]
        if m.op == OP_STATE then return nk.json_decode(m.data) end
    end
end
loop(L, { cmd("a", { kind = "ready", ready = true }), cmd("b", { kind = "ready", ready = true }) })
check(L.state.phase == "playing", "phase %s", tostring(L.state.phase))
local st = last_state()
check(st ~= nil, "no state sent")
local levels = {}
for _, m in ipairs(st.members or {}) do levels[m.user_id] = m.test_ai end
check(levels.a == 8 and levels.b == 0 and levels.c == nil, "member list: %s", nk.json_encode(st.members))
local cur = st.current
check(cur ~= nil and cur.player1 == "a" and cur.player1_test_ai == 8 and cur.player2_test_ai == 0, "current: %s", nk.json_encode(cur or {}))

-- A rejoin without the flag is a normal member.
check(join(L, "a"), "rejoin")
check(L.state.players.a.test_ai == nil, "rejoin kept test_ai")
-- The feature off: no tester may join.
local O = new_lobby({})
ok, reason = join(O, "a", { test_ai = "8" })
check(not ok, "feature off")
check(join(O, "a"), "feature off, normal join")
`)
}

// Stream headers may carry test_ai_players: at most 12 levels from 0 to 8.
func TestTestAILobbyStreamHeader(t *testing.T) {
	h := lobbyHarness(t)
	h.run(t, `
local L = playing_lobby()
local function relayed(data)
    L.d.sent = {}
    loop(L, { message("a", OP_HEADER, data) })
    return sent_to(L.d, "c", OP_HEADER) > 0
end
check(relayed('{"version":1,"test_ai_players":[8,0,0,0,0,0,0,0]}'), "a valid header")
check(relayed('{"version":1,"test_ai_players":[0,4]}'), "short")
check(relayed('{"version":1,"test_ai_players":[0,0,0,0,0,0,0,0,0,0,0,8]}'), "12 levels")
for i, bad in ipairs({
    '{"version":1,"test_ai_players":[0,0,0,0,0,0,0,0,0,0,0,0,8]}',
    '{"version":1,"test_ai_players":[9]}',
    '{"version":1,"test_ai_players":[-1]}',
    '{"version":1,"test_ai_players":[1.5]}',
    '{"version":1,"test_ai_players":["8"]}',
    '{"version":1,"test_ai_players":8}',
    '{"version":1,"test_ai_players":{"x":8}}',
    '{"version":1,"Test_AI_Players":[8]}',
}) do
    check(not relayed(bad), "bad header %d was relayed", i)
end
`)
}
