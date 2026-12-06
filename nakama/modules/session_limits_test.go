package ikemenmodules

// The limits of the session module (ikemen_session.lua) and the relay RPC
// (ikemen_relay.lua).

import "testing"

// players-client-2 and server-network-3: a session passes on P2P signals,
// replay streams and mods' op codes between its two players, never a
// player's rematch decision (or another IKEMEN op code that is the
// server's), and at most a sender's budget.
func TestSessionRelaysOnlyKnownOps(t *testing.T) {
	h := newLuaHarness(t)
	h.run(t, `
local session = require("ikemen_session")
local OP_SIGNAL, OP_HEADER, OP_CHUNK = 0x494B5347, 0x494B5210, 0x494B5211
local OP_REMATCH_DECISION, OP_LOBBY_STATE, OP_MOD = 0x494B5244, 0x494B4C12, 4242
local function new_session(env)
    local S = { ctx = { env = env or {}, match_id = "session-1" }, tick = 0, d = new_dispatcher() }
    S.state = session.match_init(S.ctx, { mode = "unranked", game = "g",
        expected_users = { { presence = presence("a") }, { presence = presence("b") } } })
    S.state = session.match_join(S.ctx, S.d, 0, S.state, { presence("a"), presence("b") })
    return S
end
local function loop(S, messages)
    S.tick = S.tick + 1
    S.state = session.match_loop(S.ctx, S.d, S.tick, S.state, messages)
end
local S = new_session()
loop(S, {
    message("a", OP_REMATCH_DECISION, '{"kind":"ikemen-rematch-decision","version":1,"action":"rematch","snapshot":{}}'),
    message("a", OP_LOBBY_STATE, "{}"),
    message("a", OP_SIGNAL, '{"magic":"x"}'),
    message("a", OP_HEADER, '{"version":1}'),
    message("a", OP_CHUNK, '{"sequence":0}'),
    message("a", OP_MOD, "x"),
})
check(sent_to(S.d, "b", OP_REMATCH_DECISION) == 0, "a player's rematch decision was relayed")
check(sent_to(S.d, "b", OP_LOBBY_STATE) == 0, "a player's lobby state was relayed")
check(sent_to(S.d, "b", OP_SIGNAL) == 1 and sent_to(S.d, "a", OP_SIGNAL) == 0, "signal")
check(sent_to(S.d, "b", OP_HEADER) == 1 and sent_to(S.d, "b", OP_CHUNK) == 1, "replay stream")
check(sent_to(S.d, "b", OP_MOD) == 1, "a mod's op code")

local M = new_session({ IKEMEN_MATCH_CUSTOM_OPS = "off" })
loop(M, { message("a", OP_MOD, "x"), message("a", OP_SIGNAL, "{}") })
check(sent_to(M.d, "b", OP_MOD) == 0 and sent_to(M.d, "b", OP_SIGNAL) == 1, "custom ops off")

S.d.sent = {}
local flood = {}
for i = 1, 300 do flood[i] = message("a", OP_SIGNAL, "{}") end
loop(S, flood)
check(sent_to(S.d, "b", OP_SIGNAL) == 32, "a flood of signals: %d passed", sent_to(S.d, "b", OP_SIGNAL))
`)
}

// players-client-2 (defence in depth): a rematch snapshot is taken only
// with whole-number refs, palettes and stage and word team modes, and what
// the session sends both games holds only those fields.
func TestSessionRematchSnapshotIsClean(t *testing.T) {
	h := newLuaHarness(t)
	h.run(t, `
local session = require("ikemen_session")
local OP_CHOICE, OP_DECISION = 0x494B5243, 0x494B5244
local function new_session()
    local S = { ctx = { env = {}, match_id = "session-1" }, tick = 0, d = new_dispatcher() }
    S.state = session.match_init(S.ctx, { mode = "unranked", game = "g",
        expected_users = { { presence = presence("a") }, { presence = presence("b") } } })
    S.state = session.match_join(S.ctx, S.d, 0, S.state, { presence("a"), presence("b") })
    return S
end
local function choose(S, user, snapshot)
    S.tick = S.tick + 1
    S.state = session.match_loop(S.ctx, S.d, S.tick, S.state, { message(user, OP_CHOICE,
        nk.json_encode({ version = 1, round = 1, action = "rematch", snapshot = snapshot })) })
end
local function decision(S)
    for _, m in ipairs(S.d.sent) do
        if m.op == OP_DECISION then return nk.json_decode(m.data) end
    end
end
local function snap(p1)
    return { version = 1, stageNo = 2, p1teammode = "single", p2teammode = "single",
        p1 = p1, p2 = { { ref = 4, pal = 1 } } }
end
-- Honest: both send the same; the decision carries a clean copy.
local S = new_session()
local honest = snap({ { ref = 3, pal = 2, def = "chars/x.def, unlock = os.execute(1) --" } })
honest.extra = "x"
choose(S, "a", honest)
choose(S, "b", honest)
local d = decision(S)
check(d ~= nil and d.action == "rematch", "honest rematch: %s", tostring(d and d.action))
check(d.snapshot.extra == nil and d.snapshot.p1[1].def == nil, "extra fields were passed on")
check(d.snapshot.p1[1].ref == 3 and d.snapshot.p1[1].pal == 2 and d.snapshot.stageNo == 2, "fields kept")
-- A text ref (the games take it for a select.def line) or team mode.
local bad = {
    snap({ { ref = "3", pal = 1 } }),
    snap({ { ref = "kfm, unlock = os.execute(1) --", pal = 1 } }),
    snap({ { ref = 3, pal = "1" } }),
}
local mode = snap({ { ref = 3, pal = 1 } })
mode.p1teammode = "single, x"
bad[#bad + 1] = mode
for i, b in ipairs(bad) do
    local B = new_session()
    choose(B, "a", b)
    local bd = decision(B)
    check(bd ~= nil and bd.action == "select" and bd.snapshot == nil, "bad snapshot %d: %s", i, tostring(bd and bd.action))
end
`)
}

// server-network-4: a player asks for at most IKEMEN_RELAY_PER_MINUTE relays
// (and UDP relay tickets) a minute.
func TestRelayRPCRateLimit(t *testing.T) {
	h := newLuaHarness(t)
	h.run(t, `
require("ikemen_relay")
local function call(user, env)
    return try(rpcs.ikemen_relay, { user_id = user, env = env or {} }, '{"match_id":"m.node","peer_id":"p"}')
end
for i = 1, 20 do
    local r, msg, code = call("a")
    check(r == nil and code == 9, "call %d: %s %s", i, tostring(msg), tostring(code))
end
local r, msg, code = call("a")
check(r == nil and code == 8, "21st call: %s %s", tostring(msg), tostring(code))
r, msg, code = call("b")
check(code == 9, "another player: %s", tostring(code))
now_ms = now_ms + 61000
r, msg, code = call("a")
check(code == 9, "a minute later: %s", tostring(code))
for i = 1, 40 do
    r, msg, code = call("c", { IKEMEN_RELAY_PER_MINUTE = "0" })
    check(code == 9, "limit off, call %d: %s", i, tostring(code))
end
`)
}

// A rematch prompt that runs out: the game sends Exit marked as a timeout.
// Nobody chose: the session ends. In a ranked set still being played, a
// player who chose nothing while the other chose rematch forfeits, but only
// when that player's own game reports the timeout: the chooser's timeout
// only starts a deadline (5 seconds), after which the session ends.
func TestSessionRematchTimeout(t *testing.T) {
	h := newLuaHarness(t)
	h.run(t, `
local session = require("ikemen_session")
local OP_CHOICE, OP_DECISION = 0x494B5243, 0x494B5244
local function new_session(mode)
    local S = { ctx = { env = {}, match_id = "session-1" }, tick = 0, d = new_dispatcher() }
    S.state = session.match_init(S.ctx, { mode = mode, game = "g",
        expected_users = { { presence = presence("a") }, { presence = presence("b") } } })
    S.state = session.match_join(S.ctx, S.d, 0, S.state, { presence("a"), presence("b") })
    return S
end
local function send(S, user, body)
    body.version = 1
    body.round = body.round or 1
    S.tick = S.tick + 1
    S.state = session.match_loop(S.ctx, S.d, S.tick, S.state, { message(user, OP_CHOICE, nk.json_encode(body)) })
end
local function idle(S, ticks)
    for _ = 1, ticks do
        S.tick = S.tick + 1
        S.state = session.match_loop(S.ctx, S.d, S.tick, S.state, {})
    end
end
local function decisions(S)
    local out = {}
    for _, m in ipairs(S.d.sent) do
        if m.op == OP_DECISION then out[#out + 1] = nk.json_decode(m.data) end
    end
    return out
end
local function decision(S)
    return decisions(S)[1]
end
local snap = { version = 1, stageNo = 2, p1teammode = "single", p2teammode = "single",
    p1 = { { ref = 3, pal = 1 } }, p2 = { { ref = 4, pal = 1 } } }

-- Nobody chose (unranked and ranked): exit.
for _, mode in ipairs({ "unranked", "ranked" }) do
    local S = new_session(mode)
    send(S, "a", { action = "exit", timeout = true })
    local d = decision(S)
    check(d ~= nil and d.action == "exit" and d.reason == "timeout", "%s, nobody chose: %s %s", mode, tostring(d and d.action), tostring(d and d.reason))
end
-- Unranked, a chose rematch, b's prompt ran out: exit.
local U = new_session("unranked")
send(U, "a", { action = "rematch", snapshot = snap })
send(U, "b", { action = "exit", timeout = true })
local d = decision(U)
check(d ~= nil and d.action == "exit", "unranked, b idle: %s", tostring(d and d.action))
-- Ranked, a chose rematch, the idle b's timeout arrives: b forfeits.
local R = new_session("ranked")
send(R, "a", { action = "rematch", snapshot = snap })
send(R, "b", { action = "exit", timeout = true })
d = decision(R)
check(d ~= nil and d.action == "forfeit" and d.source_user_id == "b" and d.reason == "timeout_forfeit", "ranked, b idle: %s %s", tostring(d and d.action), tostring(d and d.source_user_id))
-- Ranked, a chose rematch and a's own timeout arrives first: a cannot report
-- b idle, so nothing is decided; b's own timeout then makes b forfeit.
local R2 = new_session("ranked")
send(R2, "a", { action = "rematch", snapshot = snap })
send(R2, "a", { action = "exit", timeout = true })
check(decision(R2) == nil, "ranked, a's timeout first: decided %s", tostring(decision(R2) and decision(R2).action))
idle(R2, 10)
check(decision(R2) == nil, "ranked, a's timeout first: decided before the deadline")
send(R2, "b", { action = "exit", timeout = true })
d = decision(R2)
check(d ~= nil and d.action == "forfeit" and d.source_user_id == "b" and d.reason == "timeout_forfeit", "ranked, b's timeout after a's: %s %s", tostring(d and d.action), tostring(d and d.source_user_id))
idle(R2, 100)
check(#decisions(R2) == 1, "ranked, b's timeout after a's: %d decisions", #decisions(R2))
-- The same at once (rematch then timeout in one batch): no forfeit for b.
local R3 = new_session("ranked")
R3.tick = R3.tick + 1
R3.state = session.match_loop(R3.ctx, R3.d, R3.tick, R3.state, {
    message("a", OP_CHOICE, nk.json_encode({ version = 1, round = 1, action = "rematch", snapshot = snap })),
    message("a", OP_CHOICE, nk.json_encode({ version = 1, round = 1, action = "exit", timeout = true })),
})
check(decision(R3) == nil, "ranked, rematch and timeout at once: decided %s", tostring(decision(R3) and decision(R3).action))
-- The deadline: b sends nothing for 5 seconds (50 ticks) after a's timeout:
-- a plain exit, no forfeit.
local start = R3.tick
idle(R3, 48)
check(decision(R3) == nil, "ranked deadline: decided early")
idle(R3, 2)
d = decision(R3)
check(d ~= nil and d.action == "exit" and d.reason == "timeout" and R3.tick - start == 50, "ranked deadline: %s %s", tostring(d and d.action), tostring(d and d.reason))
idle(R3, 100)
check(#decisions(R3) == 1, "ranked deadline: %d decisions", #decisions(R3))
-- Another timeout from a before the deadline does not move it.
local R4 = new_session("ranked")
send(R4, "a", { action = "rematch", snapshot = snap })
send(R4, "a", { action = "exit", timeout = true })
start = R4.tick
idle(R4, 30)
send(R4, "a", { action = "exit", timeout = true })
idle(R4, 19)
d = decision(R4)
check(d ~= nil and d.action == "exit" and d.reason == "timeout" and R4.tick - start == 50, "ranked deadline kept: %s at %d", tostring(d and d.action), R4.tick - start)
-- b chooses in time: the usual decision, and the deadline is gone.
local R5 = new_session("ranked")
send(R5, "a", { action = "rematch", snapshot = snap })
send(R5, "a", { action = "exit", timeout = true })
idle(R5, 10)
send(R5, "b", { action = "rematch", snapshot = snap })
d = decision(R5)
check(d ~= nil and d.action == "rematch" and d.reason == "both_confirmed", "ranked, b in time: %s %s", tostring(d and d.action), tostring(d and d.reason))
idle(R5, 100)
check(#decisions(R5) == 1, "ranked, b in time: %d decisions", #decisions(R5))
check(R5.state.rematch_timeout_tick == nil, "ranked, b in time: deadline kept")
-- Ranked final match of the set: a timeout is a plain exit.
local F = new_session("ranked")
send(F, "a", { action = "new_set", set_final = true })
send(F, "b", { action = "exit", timeout = true })
d = decision(F)
check(d ~= nil and d.action == "exit", "ranked final: %s", tostring(d and d.action))
-- A plain Exit (no timeout) is unchanged.
local P = new_session("ranked")
send(P, "a", { action = "rematch", snapshot = snap })
send(P, "b", { action = "exit" })
d = decision(P)
check(d ~= nil and d.action == "exit" and d.reason == "player_exit", "plain exit: %s %s", tostring(d and d.action), tostring(d and d.reason))
`)
}

// Ranked, nobody chose: the timeout ends the session. When both games
// reported it, the player who leaves first is not marked as leaving the set
// early (which would make the set disputed). A one-sided timeout, or a plain
// leave, still is.
func TestSessionRematchTimeoutNotLeftEarly(t *testing.T) {
	h := newLuaHarness(t)
	h.run(t, `
local session = require("ikemen_session")
local ranked = require("ikemen_ranked")
local OP_CHOICE = 0x494B5243
local function new_session(id)
    local S = { ctx = { env = {}, match_id = id }, tick = 0, d = new_dispatcher() }
    S.state = session.match_init(S.ctx, { mode = "ranked", game = "g",
        expected_users = { { presence = presence("a") }, { presence = presence("b") } } })
    ranked.create_set(id, 1, { game = "g", best_of = "3", players = S.state.order })
    S.state = session.match_join(S.ctx, S.d, 0, S.state, { presence("a"), presence("b") })
    return S
end
local function left_early(id)
    local v = ranked.read_set(ranked.set_id(id, 1))
    check(v ~= nil, "no set record for %s", id)
    return #v.left_early
end
local T = new_session("session-t")
T.tick = T.tick + 1
T.state = session.match_loop(T.ctx, T.d, T.tick, T.state, {
    message("a", OP_CHOICE, nk.json_encode({ version = 1, round = 1, action = "exit", timeout = true })) })
-- b's own report arrives after a's decided (the round has moved on).
T.tick = T.tick + 1
T.state = session.match_loop(T.ctx, T.d, T.tick, T.state, {
    message("b", OP_CHOICE, nk.json_encode({ version = 1, round = 1, action = "exit", timeout = true })) })
T.state = session.match_leave(T.ctx, T.d, T.tick, T.state, { presence("b") })
check(left_early("session-t") == 0, "timeout exit: %d left early", left_early("session-t"))
-- Only one game reported a timeout (say, sent mid-match): leaving is still
-- leaving early, as with a plain exit.
local O = new_session("session-o")
O.tick = O.tick + 1
O.state = session.match_loop(O.ctx, O.d, O.tick, O.state, {
    message("a", OP_CHOICE, nk.json_encode({ version = 1, round = 1, action = "exit", timeout = true })) })
O.state = session.match_leave(O.ctx, O.d, O.tick, O.state, { presence("a") })
check(left_early("session-o") == 1, "one-sided timeout: %d left early", left_early("session-o"))
local L = new_session("session-l")
L.state = session.match_leave(L.ctx, L.d, L.tick, L.state, { presence("b") })
check(left_early("session-l") == 1, "plain leave: %d left early", left_early("session-l"))
`)
}
