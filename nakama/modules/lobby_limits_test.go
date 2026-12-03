package ikemenmodules

// The limits of the lobby module (ikemen_lobby.lua) on what one player can
// make it do: lobbies made and looked up, room IDs tried, messages passed on
// (op codes, signals, stream headers, each sender's budget) and the results
// both players of a pairing report.

import "testing"

const lobbyPrelude = `
lobby = require("ikemen_lobby")
OP_RESULT = 0x494B4C11
OP_STATE = 0x494B4C12
OP_COMMAND = 0x494B4C13
OP_EVENT = 0x494B4C14
OP_HEADER = 0x494B5210
OP_CHUNK = 0x494B5211
OP_SIGNAL = 0x494B5347
OP_REMATCH_DECISION = 0x494B5244
OP_MOD = 4242

function create(user, env)
    return try(rpcs.ikemen_lobby_create, { user_id = user, env = env or {} }, '{"game":"g","settings":{"name":"x"}}')
end

function new_lobby(env, settings)
    local L = { ctx = { env = env or {}, match_id = "lobby-1" }, tick = 0, d = new_dispatcher() }
    L.state = lobby.match_init(L.ctx, { creator = "a", game = "", build = "", settings = settings or {}, code = "ABCDEF" })
    return L
end

function join(L, user, meta)
    local st, ok, reason = lobby.match_join_attempt(L.ctx, L.d, L.tick, L.state, presence(user), meta or {})
    L.state = st
    if ok then
        L.state = lobby.match_join(L.ctx, L.d, L.tick, L.state, { presence(user) })
    end
    return ok, reason
end

function loop(L, messages)
    L.tick = L.tick + 1
    L.state = lobby.match_loop(L.ctx, L.d, L.tick, L.state, messages or {})
end

function leave(L, user)
    L.state = lobby.match_leave(L.ctx, L.d, L.tick, L.state, { presence(user) })
end

function cmd(user, body)
    return message(user, OP_COMMAND, nk.json_encode(body))
end

function result(user, winner, loser, seq)
    return message(user, OP_RESULT, nk.json_encode({ kind = "match_result", winner = winner, loser = loser, seq = seq }))
end

-- A lobby of a, b and c in which a and b play.
function playing_lobby(env)
    local L = new_lobby(env)
    join(L, "a"); join(L, "b"); join(L, "c")
    loop(L, { cmd("a", { kind = "ready", ready = true }), cmd("b", { kind = "ready", ready = true }) })
    check(L.state.phase == "playing", "phase %s", tostring(L.state.phase))
    local cur = L.state.current_match
    check(cur.player1 == "a" and cur.player2 == "b", "pairing %s-%s", cur.player1, cur.player2)
    L.d.sent = {}
    return L
end

function wins(L, user)
    local r = L.state.records[user]
    return r and r.wins or 0
end
`

func lobbyHarness(t *testing.T) *luaHarness {
	h := newLuaHarness(t)
	h.run(t, lobbyPrelude)
	return h
}

// server-network-1: a lobby is made only with a player's session, at most
// IKEMEN_LOBBY_CREATE_PER_MINUTE a minute and IKEMEN_LOBBY_PER_USER running
// at once by each player, and IKEMEN_LOBBY_MAX on the server.
func TestLobbyCreateLimits(t *testing.T) {
	h := lobbyHarness(t)
	h.run(t, `
local r, msg, code = try(rpcs.ikemen_lobby_create, { env = {} }, "{}")
check(r == nil and code == 16, "no session: %s %s", tostring(msg), tostring(code))
r, msg, code = try(rpcs.ikemen_lobby_create, { user_id = "", env = {} }, "{}")
check(r == nil and code == 16, "empty user id: %s", tostring(code))

-- Two running lobbies per player.
local first = nk.json_decode(create("u1"))
check(first.match_id ~= nil and #first.code == 6, "first lobby")
check(create("u1") ~= nil, "second lobby")
r, msg, code = create("u1")
check(r == nil and code == 8, "third running lobby: %s %s", tostring(msg), tostring(code))
-- One of them ends: the player may make another.
running[first.match_id] = nil
check(create("u1") ~= nil, "after one ended")
-- Four a minute, whether or not they still run.
for _, m in ipairs(created) do running[m.id] = nil end
r, msg, code = create("u1")
check(r == nil and code == 8 and msg:find("too fast"), "fifth in a minute: %s", tostring(msg))
now_ms = now_ms + 61000
check(create("u1") ~= nil, "a minute later")
-- Another player is not affected.
check(create("u2") ~= nil, "another player")

-- The server's cap.
for _, m in ipairs(created) do running[m.id] = nil end
local env = { IKEMEN_LOBBY_MAX = "3", IKEMEN_LOBBY_PER_USER = "0", IKEMEN_LOBBY_CREATE_PER_MINUTE = "0" }
now_ms = now_ms + 61000
for i = 1, 3 do check(create("v" .. i, env) ~= nil, "lobby %d of the cap", i) end
r, msg, code = create("v4", env)
check(r == nil and code == 8 and msg:find("as many lobbies"), "over the server's cap: %s", tostring(msg))
-- Nakama lists a new lobby a moment after it was made: lobbies made in
-- the last seconds count too.
for _, m in ipairs(created) do running[m.id] = nil end
now_ms = now_ms + 61000
local list = nk.match_list
nk.match_list = function() return {} end
for i = 1, 3 do check(create("x" .. i, env) ~= nil, "lobby %d of the cap, not listed yet", i) end
r, msg, code = create("x4", env)
check(r == nil and code == 8, "over the cap while the index lags: %s", tostring(msg))
now_ms = now_ms + 5000
check(create("x4", env) ~= nil, "seconds later (the stand-in lists none)")
nk.match_list = list
-- 0 turns each limit off.
local off = { IKEMEN_LOBBY_MAX = "0", IKEMEN_LOBBY_PER_USER = "0", IKEMEN_LOBBY_CREATE_PER_MINUTE = "0" }
for i = 1, 6 do check(create("w", off) ~= nil, "limits off: lobby %d", i) end
`)
}

// server-network-1: a lobby nobody joined ends after 15 s, not 60.
func TestLobbyEmptyTimeout(t *testing.T) {
	h := lobbyHarness(t)
	h.run(t, `
local L = new_lobby()
for i = 1, 15 * 10 do
    loop(L)
    check(L.state ~= nil, "ended after %d ticks", i)
end
loop(L)
check(L.state == nil, "still runs after 15 s")
`)
}

// server-network-7: room IDs are looked up at most
// IKEMEN_LOBBY_FIND_PER_MINUTE times a minute by each player, and a player
// who tried CODE_MISSES_MAX wrong ones cannot join that lobby any more.
func TestLobbyFindAndCodeLimits(t *testing.T) {
	h := lobbyHarness(t)
	h.run(t, `
local made = nk.json_decode(create("host"))
local r, msg, code = try(rpcs.ikemen_lobby_find, { env = {} }, '{"code":"ZZZZZZ"}')
check(r == nil and code == 16, "find without a session: %s", tostring(code))
for i = 1, 10 do
    r, msg, code = try(rpcs.ikemen_lobby_find, { user_id = "x", env = {} }, '{"code":"ZZZZZZ"}')
    check(r == nil and code == 5, "miss %d: %s %s", i, tostring(msg), tostring(code))
end
r, msg, code = try(rpcs.ikemen_lobby_find, { user_id = "x", env = {} }, nk.json_encode({ code = made.code }))
check(r == nil and code == 8, "11th lookup: %s %s", tostring(msg), tostring(code))
r = try(rpcs.ikemen_lobby_find, { user_id = "y", env = {} }, nk.json_encode({ code = made.code }))
check(r ~= nil and nk.json_decode(r).match_id == made.match_id, "another player finds it")
now_ms = now_ms + 61000
r = try(rpcs.ikemen_lobby_find, { user_id = "x", env = {} }, nk.json_encode({ code = made.code }))
check(r ~= nil, "a minute later")

-- Private lobby: five wrong room IDs, then even the right one is refused.
local L = new_lobby({}, { private = true })
check(L.state.settings.private, "private")
check(join(L, "host", { code = "ABCDEF" }), "the right code")
for i = 1, 5 do
    check(not join(L, "guess", { code = "WRONG" .. i }), "wrong code %d", i)
end
check(not join(L, "guess", { code = "ABCDEF" }), "the right code after five misses")
check(join(L, "friend", { code = "abcdef" }), "another player with the code")
`)
}

// server-network-3 and players-client-2: the lobby passes on the op codes
// of mods, never the IKEMEN op codes it does not handle (the server's own
// messages), nothing from non-members, and at most a sender's budget.
func TestLobbyRelaysOnlyKnownOps(t *testing.T) {
	h := lobbyHarness(t)
	h.run(t, `
local L = new_lobby()
join(L, "a"); join(L, "b"); join(L, "c")
L.d.sent = {}
loop(L, {
    message("a", OP_REMATCH_DECISION, '{"kind":"ikemen-rematch-decision","version":1,"action":"rematch"}'),
    message("a", OP_STATE, "{}"),
    message("a", OP_EVENT, "{}"),
    message("a", 0x494B7777, "{}"),
    message("stranger", OP_MOD, "x"),
})
check(sent_to(L.d, "b", OP_REMATCH_DECISION) == 0 and sent_to(L.d, "c", OP_REMATCH_DECISION) == 0, "a rematch decision was relayed")
check(sent_to(L.d, "b", 0x494B7777) == 0, "an unknown IKEMEN op code was relayed")
check(sent_to(L.d, "b", OP_MOD) == 0, "a non-member's message was relayed")
check(sent_to(L.d, "b", OP_STATE) <= 1, "a member's lobby state was relayed")
L.d.sent = {}
loop(L, { message("a", OP_MOD, "mod data") })
check(sent_to(L.d, "b", OP_MOD) == 1 and sent_to(L.d, "c", OP_MOD) == 1 and sent_to(L.d, "a", OP_MOD) == 0, "a mod's op code")

-- IKEMEN_MATCH_CUSTOM_OPS=off drops them too.
local M = new_lobby({ IKEMEN_MATCH_CUSTOM_OPS = "off" })
join(M, "a"); join(M, "b")
M.d.sent = {}
loop(M, { message("a", OP_MOD, "mod data") })
check(sent_to(M.d, "b", OP_MOD) == 0, "custom ops off")

-- A flood: 200 messages in one tick, then 100 a tick.
L.d.sent = {}
local flood = {}
for i = 1, 200 do flood[i] = message("a", OP_MOD, "x") end
loop(L, flood)
local first = sent_to(L.d, "b", OP_MOD)
check(first == 32, "first tick of a flood: %d passed", first)
L.d.sent = {}
flood = {}
for i = 1, 100 do flood[i] = message("a", OP_MOD, "x") end
loop(L, flood)
check(sent_to(L.d, "b", OP_MOD) == 6, "next tick: %d passed", sent_to(L.d, "b", OP_MOD))
-- Bytes: 20 messages of 16 KB in one tick.
L.d.sent = {}
for i = 1, 30 do loop(L) end
flood = {}
for i = 1, 20 do flood[i] = message("c", OP_MOD, string.rep("y", 16384)) end
loop(L, flood)
check(sent_to(L.d, "b", OP_MOD) == 8, "16 KB messages in one tick: %d passed", sent_to(L.d, "b", OP_MOD))
-- The flooder's budget does not hold back the others.
L.d.sent = {}
loop(L, { message("b", OP_MOD, "x") })
check(sent_to(L.d, "c", OP_MOD) == 1, "another member's message")
`)
}

// server-network-3: a P2P signal goes to the member it names, or to the
// sender's partner in the current pairing; it is never broadcast.
func TestLobbySignalsAreNotBroadcast(t *testing.T) {
	h := lobbyHarness(t)
	h.run(t, `
local L = playing_lobby()
loop(L, { message("a", OP_SIGNAL, '{"magic":"x","token":"t"}') })
check(sent_to(L.d, "b", OP_SIGNAL) == 1 and sent_to(L.d, "c", OP_SIGNAL) == 0, "unaddressed signal of a player: b %d c %d",
    sent_to(L.d, "b", OP_SIGNAL), sent_to(L.d, "c", OP_SIGNAL))
L.d.sent = {}
loop(L, { message("c", OP_SIGNAL, '{"magic":"x","token":"t"}') })
check(sent_to(L.d, "a", OP_SIGNAL) == 0 and sent_to(L.d, "b", OP_SIGNAL) == 0, "unaddressed signal of a watcher")
L.d.sent = {}
loop(L, { message("c", OP_SIGNAL, '{"magic":"x","token":"t","to":"a"}') })
check(sent_to(L.d, "a", OP_SIGNAL) == 1 and sent_to(L.d, "b", OP_SIGNAL) == 0, "addressed signal")
`)
}

// players-client-1 (defence in depth): a replay header whose
// match_info.selection or stage holds anything but what the lobby screens
// send is not relayed to the watchers.
func TestLobbyStreamHeaderSelection(t *testing.T) {
	h := lobbyHarness(t)
	h.run(t, `
local L = playing_lobby()
local function header(selection, stage)
    return nk.json_encode({ version = 1, stage = stage, match_info = { selection = selection } })
end
local function relayed(data)
    L.d.sent = {}
    loop(L, { message("a", OP_HEADER, data) })
    return sent_to(L.d, "c", OP_HEADER) > 0
end
local good = { p1teammode = "single", p2teammode = "single",
    p1 = { { ref = 3, pal = 1, char = "kfm", def = "chars/kfm/kfm.def" } }, p2 = { { ref = 0, pal = 2 } } }
check(relayed(header(good, "stages/stage0.def")), "an honest header")
local bad = {
    { p1 = { { ref = "kfm, unlock = os.execute('x') --", pal = 1 } } },
    { p1 = { { ref = 1.5, pal = 1 } } },
    { p1 = { { ref = -1, pal = 1 } } },
    { p1 = { { ref = 1, pal = "1" } } },
    { p1 = { { ref = 1, pal = 0 } } },
    { p1 = { { ref = 1, pal = 1, char = "kfm, unlock = x" } } },
    { p1 = { { ref = 1, pal = 1, def = "chars/a.def, unlock = x" } } },
    { p1 = { { ref = 1, pal = 1, name = 5 } } },
    { p1teammode = "single; x", p1 = { { ref = 1, pal = 1 } } },
    { p1 = "kfm" },
}
for i, sel in ipairs(bad) do
    check(not relayed(header(sel)), "bad selection %d was relayed", i)
end
check(not relayed(header(good, "stages/x.def, unlock = y")), "a stage with an unlock")
check(not relayed(header(good, "stages/x.def\nunlock")), "a stage with a new line")
check(relayed(header(good, "C:\\Games\\stages\\x.def")), "an absolute stage path (the publisher's engine names its file)")
check(not relayed("not json"), "a header that is not JSON")
check(relayed(nk.json_encode({ version = 1 })), "a header without match_info")
-- The games' Go decoder matches the header's keys without regard to case:
-- a second, differently written key must not carry what this check skips.
local evil = '{"kind":"lobby","selection":{"p1":[{"ref":"kfm, unlock = os.execute(1) --","pal":1}],"p2":[{"ref":1,"pal":1}]}}'
check(not relayed('{"version":1,"stage":"stages/s.def","match_info":{"kind":"lobby"},"Match_Info":' .. evil .. '}'),
    "a Match_Info beside match_info")
check(not relayed('{"version":1,"stage":"stages/s.def","MATCH_INFO":' .. evil .. '}'), "a MATCH_INFO")
check(not relayed('{"version":1,"stage":"stages/s.def","\\u017ftage":"x.def, unlock = y"}'), "a stage key with a long s")
check(not relayed('{"version":1,"Stage":"x.def, unlock = y"}'), "a Stage")
`)
}

// server-network-6: a pairing's result counts when both players report the
// same winner; different winners, or a report the other never confirms,
// make it a no contest; a player who leaves cannot dispute the other's
// report; IKEMEN_LOBBY_RESULTS=single takes the first report.
func TestLobbyResultsNeedBothPlayers(t *testing.T) {
	h := lobbyHarness(t)
	h.run(t, `
local L = playing_lobby()
local seq = L.state.match_seq
loop(L, { result("a", "a", "b", seq) })
check(L.state.phase == "playing" and wins(L, "a") == 0, "one report decided the match")
loop(L, { result("b", "a", "b", seq) })
check(L.state.phase == "results" and wins(L, "a") == 1, "both reports: phase %s, wins %d", L.state.phase, wins(L, "a"))

-- Different winners.
L = playing_lobby()
seq = L.state.match_seq
loop(L, { result("a", "a", "b", seq), result("b", "b", "a", seq) })
check(L.state.phase ~= "playing" and wins(L, "a") == 0 and wins(L, "b") == 0, "disputed result counted")
check(L.state.last_result and L.state.last_result.no_contest, "disputed: no contest")

-- A watcher cannot report.
L = playing_lobby()
seq = L.state.match_seq
loop(L, { result("c", "a", "b", seq), result("a", "a", "b", seq) })
check(L.state.phase == "playing", "a watcher's report confirmed a player's")

-- Unconfirmed for 90 s.
L = playing_lobby()
seq = L.state.match_seq
loop(L, { result("a", "a", "b", seq) })
for i = 1, 90 * 10 do loop(L) end
check(L.state.phase == "playing", "ended before the wait")
loop(L)
check(L.state.phase ~= "playing" and wins(L, "a") == 0, "unconfirmed report counted")

-- The other player leaves: the report stands.
L = playing_lobby()
seq = L.state.match_seq
loop(L, { result("a", "a", "b", seq) })
leave(L, "b")
check(wins(L, "a") == 1, "report of the player who stayed")

-- The old rule.
L = playing_lobby({ IKEMEN_LOBBY_RESULTS = "single" })
seq = L.state.match_seq
loop(L, { result("a", "a", "b", seq) })
check(L.state.phase == "results" and wins(L, "a") == 1, "single report with IKEMEN_LOBBY_RESULTS=single")
`)
}
