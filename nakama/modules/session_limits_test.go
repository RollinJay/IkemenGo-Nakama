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
