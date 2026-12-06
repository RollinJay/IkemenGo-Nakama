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
all_warnings = 0
local log_warn = nk.logger_warn
nk.logger_warn = function(text)
    if tostring(text):find("lets every account", 1, true) then all_warnings = all_warnings + 1 end
    log_warn(text)
end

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
-- on/off spelled other ways.
for _, v in ipairs({ "yes", "true", "1", "ON", "" }) do
    check(mode({ IKEMEN_TEST_AI = v, IKEMEN_TEST_AI_USERS = "a" }) == "list", "on as %q", v)
end
for _, v in ipairs({ "no", "false", "0" }) do
    check(mode({ IKEMEN_TEST_AI = v, IKEMEN_TEST_AI_USERS = "a" }) == "off", "off as %q", v)
end
-- An unknown value is off (a typo never leaves it on), with one warning.
logs = {}
for _, v in ipairs({ "disabled", "disabled", "of" }) do
    check(mode({ IKEMEN_TEST_AI = v, IKEMEN_TEST_AI_USERS = "a" }) == "off", "unknown value %q", v)
    check(not allowed({ IKEMEN_TEST_AI = v, IKEMEN_TEST_AI_USERS = "a" }, "a"), "unknown value %q allows", v)
end
local bad = 0
for _, line in ipairs(logs) do
    if line:find("logger_warn", 1, true) and line:find("is not off, on or all", 1, true) then bad = bad + 1 end
end
check(bad == 2, "warnings about unknown values: %d", bad)
-- all warns once (it was used above).
check(all_warnings == 1, "warnings about all: %d", all_warnings)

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
-- (Region terms, ikemen_regions.lua, are added either way.)
local function without_regions(q) return (q:gsub(" [%+%-]?properties%.region[%w_]*:%S*", "")) end
check(without_regions(a.query) == base and without_regions(b.query) == base and a.query == b.query, "off queries: %q %q", a.query, b.query)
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
local function user(id, props, party)
    return { presence = presence(id), properties = props, party_id = party }
end
local ctx = { env = { IKEMEN_TEST_AI_USERS = "a,b" } }
-- Two testers (unranked).
rt_before.matchmaker_matched(ctx, {
    user("a", { mode = "unranked", game = "g", test_ai = "8", test_pool = "1" }),
    user("b", { mode = "unranked", game = "g", test_ai = "0", test_pool = "1" }) })
local params = created[#created].params
check(params.mode == "unranked" and params.test_ai == true, "testers: %s %s", params.mode, tostring(params.test_ai))
-- A ranked pair with a tester (cannot come through the hook): unranked, no set.
rt_before.matchmaker_matched(ctx, {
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

-- The backstop: a test_ai value the server did not allow (a ticket that
-- went around the MatchmakerAdd hook), an invalid one, or a party ticket
-- gets no session.
local before = #created
local r, msg, code = try(rt_before.matchmaker_matched, ctx, {
    user("a", { mode = "unranked", game = "g" }),
    user("x", { mode = "unranked", game = "g", test_ai = "8", test_pool = "1" }) })
check(r == nil and code == 7, "an account not allowed: %s %s", tostring(msg), tostring(code))
r, msg, code = try(rt_before.matchmaker_matched, { env = {} }, {
    user("a", { mode = "unranked", game = "g", test_ai = "8" }),
    user("b", { mode = "unranked", game = "g" }) })
check(r == nil and code == 7, "feature off: %s", tostring(code))
r, msg, code = try(rt_before.matchmaker_matched, ctx, {
    user("a", { mode = "unranked", game = "g", test_ai = "9" }),
    user("b", { mode = "unranked", game = "g" }) })
check(r == nil and code == 7, "invalid level: %s", tostring(code))
r, msg, code = try(rt_before.matchmaker_matched, ctx, {
    user("a", { mode = "ranked", game = "g" }, "party-1"),
    user("b", { mode = "ranked", game = "g" }) })
check(r == nil and code == 9, "party ticket: %s %s", tostring(msg), tostring(code))
check(#created == before, "a session was made: %d", #created - before)
-- An empty party_id is a normal ticket.
check(rt_before.matchmaker_matched(ctx, { user("a", { mode = "unranked" }, ""), user("b", { mode = "unranked" }, "") }) ~= nil,
    "empty party_id")
`)
}

// Parties are refused: a party's matchmaker ticket would skip the
// MatchmakerAdd hook (test AI, rank properties, the Elo window).
func TestTestAINoParties(t *testing.T) {
	h := newLuaHarness(t)
	h.run(t, testAIMatchmaker)
	h.run(t, `
for _, id in ipairs({ "PartyCreate", "PartyJoin", "PartyMatchmakerAdd" }) do
    check(rt_before[id] ~= nil, "no hook for %s", id)
    local r, msg, code = try(rt_before[id], { user_id = "x", env = { IKEMEN_TEST_AI = "all" } },
        { party_matchmaker_add = { query = "*", string_properties = { test_ai = "8", mode = "unranked" } } })
    check(r == nil and code == 9 and msg == "Parties are not used by this game", "%s: %s %s", id, tostring(msg), tostring(code))
end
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
-- A test AI shares a lobby only with testers.
ok, reason = join(L, "c")
check(not ok and reason == "This lobby has a test AI: only testers may join", "a normal member: %s", tostring(reason))
check(L.state.players.a.test_ai == 8 and L.state.players.b.test_ai == 0 and L.state.players.c == nil, "levels")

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

-- A rejoin with another level: the member's level changes, the current
-- pairing keeps the levels both games check.
check(join(L, "a", { test_ai = "3" }), "rejoin with another level")
check(L.state.players.a.test_ai == 3, "member level %s", tostring(L.state.players.a.test_ai))
check(L.state.current_match.player1_test_ai == 8, "current pairing level %s", tostring(L.state.current_match.player1_test_ai))
L.d.sent = {}
L.state.dirty = true
loop(L)
st = last_state()
check(st ~= nil and st.current.player1_test_ai == 8, "current after the rejoin: %s", nk.json_encode(st and st.current or {}))

-- A rejoin without the flag is a normal member.
check(join(L, "a"), "rejoin")
check(L.state.players.a.test_ai == nil, "rejoin kept test_ai")
-- The feature off: no tester may join.
local O = new_lobby({})
ok, reason = join(O, "a", { test_ai = "8" })
check(not ok, "feature off")
check(join(O, "a"), "feature off, normal join")

-- A lobby with a normal member: a test AI may not join, a person testing
-- (level 0) may.
local P = new_lobby(env)
check(join(P, "c"), "normal member")
ok, reason = join(P, "a", { test_ai = "8" })
check(not ok and reason == "Test AI cannot join a lobby with players who are not testers", "test AI with a player: %s", tostring(reason))
check(join(P, "b", { test_ai = "0" }), "level 0 with a player")
-- A join accepted a moment ago counts; one that never arrived stops
-- counting.
local Q = new_lobby(env)
local _, ok1 = lobby.match_join_attempt(Q.ctx, Q.d, Q.tick, Q.state, presence("c"), {})
check(ok1, "pending join")
ok, reason = join(Q, "a", { test_ai = "8" })
check(not ok, "test AI with a pending player")
Q.tick = Q.tick + 1000
check(join(Q, "a", { test_ai = "8" }), "the pending join went stale")
`)
}

// Stream headers may carry test_ai_players: at most 12 levels from 0 to 8,
// and exactly the current pairing's levels (input_remap slot 0: player 1).
func TestTestAILobbyStreamHeader(t *testing.T) {
	h := lobbyHarness(t)
	h.run(t, `
-- A pairing of testers: a at level 8 (player 1), b a person (level 0).
local env = { IKEMEN_TEST_AI_USERS = "a,b,c" }
local L = new_lobby(env)
join(L, "a", { test_ai = "8" }); join(L, "b", { test_ai = "0" }); join(L, "c", { test_ai = "0" })
loop(L, { cmd("a", { kind = "ready", ready = true }), cmd("b", { kind = "ready", ready = true }) })
check(L.state.phase == "playing" and L.state.current_match.player1 == "a", "pairing")
local function relayed(data)
    L.d.sent = {}
    L.state.stream = nil
    loop(L, { message("a", OP_HEADER, data) })
    return sent_to(L.d, "c", OP_HEADER) > 0
end
local remap = '"input_remap":[0,1,2,3,4,5,6,7],'
check(relayed('{"version":2,' .. remap .. '"test_ai_players":[8,0,0,0,0,0,0,0]}'), "a valid header")
check(relayed('{"version":2,"input_remap":[0,1,0,1],"test_ai_players":[8,0,8,0]}'), "simul partners")
check(relayed('{"version":2,' .. remap .. '"test_ai_players":[8,0,0,0,0,0,0,0,0,0,0,0]}'), "12 levels")
for i, bad in ipairs({
    '{"version":1}',
    '{"version":1,"test_ai_players":[0,0]}',
    '{"version":2,"test_ai_players":[8]}',
    '{"version":2,' .. remap .. '"test_ai_players":[4]}',
    '{"version":2,' .. remap .. '"test_ai_players":[8,8]}',
    '{"version":2,' .. remap .. '"test_ai_players":[0,0,0,0,0,0,0,0,0,0,0,8]}',
    '{"version":2,"input_remap":[1,0],"test_ai_players":[8,0]}',
    '{"version":2,"input_remap":[2,1],"test_ai_players":[8,0]}',
    '{"version":2,"test_ai_players":[0,0,0,0,0,0,0,0,0,0,0,0,8]}',
    '{"version":2,"test_ai_players":[9]}',
    '{"version":2,"test_ai_players":[-1]}',
    '{"version":2,"test_ai_players":[1.5]}',
    '{"version":2,"test_ai_players":["8"]}',
    '{"version":2,"test_ai_players":8}',
    '{"version":2,"test_ai_players":{"x":8}}',
    '{"version":2,"Test_AI_Players":[8]}',
}) do
    check(not relayed(bad), "bad header %d was relayed", i)
end

-- A pairing without a test AI: no player may be made CPU.
local N = playing_lobby()
local function relayed_n(data)
    N.d.sent = {}
    N.state.stream = nil
    loop(N, { message("a", OP_HEADER, data) })
    return sent_to(N.d, "c", OP_HEADER) > 0
end
check(relayed_n('{"version":1}'), "a normal header")
check(relayed_n('{"version":1,"test_ai_players":[0,0]}'), "zero levels")
check(not relayed_n('{"version":2,"input_remap":[0,1],"test_ai_players":[0,8]}'), "a CPU in a normal pairing")
`)
}

// A ranked session never keeps a stream header that makes a player CPU
// (test_ai_players): the server's replay of the set would run that player
// as CPU.
func TestTestAIRankedReplayHeader(t *testing.T) {
	h := newLuaHarness(t)
	h.run(t, `
package.loaded["ikemen_ranked"] = nil
local ranked = require("ikemen_ranked")
ranked.create_set = function() end
local session = require("ikemen_session")
local OP_HEADER = 0x494B5210
local S = { ctx = { env = {}, match_id = "session-1" }, tick = 0, d = new_dispatcher() }
S.state = session.match_init(S.ctx, { mode = "ranked", game = "g",
    expected_users = { { presence = presence("a") }, { presence = presence("b") } } })
check(S.state.ranked, "a ranked session")
S.state = session.match_join(S.ctx, S.d, 0, S.state, { presence("a"), presence("b") })
local function kept(user)
    local buf = S.state.replay_bufs[user]
    return buf and #buf.streams or 0
end
local function header(stream, extra)
    return '{"version":1,"stream":"' .. stream .. '","input_count":8,"input_bytes":8' .. (extra or "") .. '}'
end
S.tick = S.tick + 1
S.state = session.match_loop(S.ctx, S.d, S.tick, S.state, {
    message("a", OP_HEADER, header("s1")),
    message("a", OP_HEADER, header("s2", ',"test_ai_players":[0,0]')),
    message("a", OP_HEADER, header("s3", ',"test_ai_players":[8,0]')),
    message("b", OP_HEADER, header("s4", ',"test_ai_players":8')),
})
check(kept("a") == 2, "a's streams kept: %d", kept("a"))
check(kept("b") == 0, "b's streams kept: %d", kept("b"))
`)
}
