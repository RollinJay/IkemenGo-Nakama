package ikemenmodules

// The venue over the stand-in Nakama (tournament_rpc_test.go's harness):
// setups joining and the organisers' answers, calls (the first ones in the
// start's own write), the floor's four views, roles and caps, the poll
// rate, polls that never write, and a venue-only change against a stale
// tournament.

import "testing"

const tournamentFloorPrelude = `
ENV.IKEMEN_TOURNAMENT_POLLS_PER_MINUTE = "0"

-- Counts the storage writes.
writes = 0
local counted = nk.storage_write
nk.storage_write = function(w)
    writes = writes + 1
    return counted(w)
end

-- A single-elimination event of n players P1..Pn linked to u1..un.
function event(n, options)
    local list = {}
    for i = 1, n do list[i] = { name = "P" .. i, user_id = "u" .. i } end
    return ok("alice", "create", { name = "Cup", format = "single", options = options or { best_of = 3 }, entrants = list }).id
end

-- Setups m1..mn joined, approved (numbers 1..n) and online.
function setups(id, n)
    for i = 1, n do
        local j = ok("m" .. i, "setup", { id = id, action = "join" })
        if j.setup.state ~= "ready" then ok("alice", "setup", { id = id, action = "approve", setup = j.setup.id }) end
        ok("m" .. i, "floor", { id = id })
    end
end

function venue_record(id)
    local o = store["ikemen_tournament_venue/" .. id .. "/"]
    return o and o.value
end

-- The user linked to entrant id ("P3" is e3 is u3 here).
function user_of(id) return "u" .. id:sub(2) end

-- The a player of a set of the stored tournament.
function core_set_a(id, set)
    for _, x in ipairs(store["ikemen_tournament/" .. id .. "/"].value.sets) do
        if x.id == set then return x.a end
    end
end

function find(list, pred)
    for _, x in ipairs(list or {}) do if pred(x) then return x end end
end
`

func tournamentFloorHarness(t *testing.T) *luaHarness {
	h := tournamentRPCHarness(t)
	h.run(t, tournamentFloorPrelude)
	return h
}

// Setups and calls from the first join to the board.
func TestTournamentFloorSetupsAndCalls(t *testing.T) {
	h := tournamentFloorHarness(t)
	h.run(t, `
local id = event(8)
-- A setup joins: pending until an organiser approves it.
local j = ok("m1", "setup", { id = id, action = "join", name = "Booth" })
check(j.as == "setup" and j.setup.state == "pending" and j.setup.number == 0 and #j.setup.check == 4 and j.call == nil
    and j.joined == true, "join %s", nk.json_encode(j))
check(ok("m1", "setup", { id = id, action = "join" }).setup.id == j.setup.id, "one setup per account")
check(venue_record(id) ~= nil and #venue_record(id).setups == 1, "the venue was made")

-- Roles.
denied(7, "Only the tournament's organisers", "m1", "setup", { id = id, action = "approve", setup = j.setup.id })
denied(7, "Only the tournament's organisers", "u1", "setup", { id = id, action = "remove", setup = j.setup.id })
denied(7, "Only the tournament's organisers", "u1", "call", { id = id, action = "run" })
denied(7, "Only the tournament's organisers", "m1", "call", { id = id, action = "hold", set = "W1-1" })
denied(3, "http_key", "", "setup", { id = id, action = "join" })
denied(7, "not a setup", "zed", "floor", { id = id, as = "setup" })
denied(7, "Only the tournament's organisers", "m1", "floor", { id = id, as = "organiser" })
denied(3, "unknown field", "m1", "setup", { id = id, action = "join", colour = "red" })
denied(3, "action must be", "alice", "setup", { id = id, action = "dance", setup = j.setup.id })
denied(5, "No such setup", "alice", "setup", { id = id, action = "approve", setup = "s9" })

-- The organiser's desk: the pending setup, with its check code and user.
local o = ok("alice", "floor", { id = id })
check(o.as == "organiser" and o.counts.pending_setups == 1 and o.counts.entrants == 8, "desk %s", nk.json_encode(o.counts))
local att = find(o.attention, function(a) return a.kind == "setup" end)
check(att and att.check == j.setup.check and att.setup.name == "Booth", "attention %s", nk.json_encode(o.attention))
check(o.setups[1].user_id == "m1" and o.setups[1].online == true and o.setups[1].is_player == false, "setups %s",
    nk.json_encode(o.setups))
o = ok("alice", "setup", { id = id, action = "approve", setup = j.setup.id })
check(o.setups[1].state == "ready" and o.setups[1].number == 1 and o.setups[1].name == "Booth", "approved %s",
    nk.json_encode(o.setups[1]))
ok("m2", "setup", { id = id, action = "join" })
ok("m3", "setup", { id = id, action = "join" })
ok("alice", "setup", { id = id, action = "approve", setup = "s2", number = 5, name = "Stream" })
denied(9, "SETUP 5 is taken", "alice", "setup", { id = id, action = "approve", setup = "s3", number = 5 })
ok("alice", "setup", { id = id, action = "approve", setup = "s3" })
-- A pending setup (m4) never gets a call; a player's own setup (u1) never
-- gets their set.
ok("m4", "setup", { id = id, action = "join" })
for _, m in ipairs({ "m1", "m2", "m3", "m4" }) do ok(m, "floor", { id = id }) end
check(ok("m4", "floor", { id = id }).setup.state == "pending", "m4 pending")

-- The start calls the first sets in its own write.
local before = writes
local sv = ok("alice", "start", { id = id })
check(writes == before + 1, "the start wrote %d times", writes - before)
local rec = venue_record(id)
check(#rec.calls == 3, "calls after the start %d", #rec.calls)
for _, c in ipairs(rec.calls) do check(c.setup ~= "s4", "the pending setup got a call") end

-- The setup's floor: its call, with the players, best-of, round and rules.
local f = ok("m1", "floor", { id = id })
check(f.as == "setup" and f.call and f.call.best_of == 3 and f.call.round.key == "quarters" and f.call.a.name
    and f.call.b.id and f.call.state == "called" and f.call.waited == 0 and f.call.noshow_seconds == 600, "setup floor %s",
    nk.json_encode(f.call))
check(not nk.json_encode(f):find("user_id", 1, true) and not nk.json_encode(f):find('"m1"', 1, true), "user ids in %s",
    nk.json_encode(f))
-- The player's floor: the call, the setup and the opponent.
local p = ok(user_of(f.call.a.id), "floor", { id = id })
check(p.as == "player" and p.call and p.call.set == f.call.set and p.call.setup.number == 1
    and p.call.opponent.name == f.call.b.name and p.you.entrant == f.call.a.id, "player floor %s", nk.json_encode(p))
-- The board: three on the setups, one up next.
local b = ok("zed", "floor", { id = id })
check(b.as == "board" and #b.on_setups == 3 and #b.up_next == 1 and b.standings == nil, "board %s", nk.json_encode(b))
check(not nk.json_encode(b):find("user_id", 1, true), "user ids on the board")
local waiting = b.up_next[1].set
local wp = ok(user_of(core_set_a(id, waiting)), "floor", { id = id })
check(wp.next and wp.next.set == waiting and wp.next.ahead == 0 and wp.next.status == "ready", "waiting player %s",
    nk.json_encode(wp.next))
-- since: unchanged while nothing changed.
check(ok("zed", "floor", { id = id, since = b.since }).unchanged == true, "unchanged")
check(ok("zed", "get", { id = id }).sets[1].round_info ~= nil, "round_info in the view")

-- Uncall: the set is held for its gen, and the free setup takes the set
-- that waited, in the same write.
o = ok("alice", "call", { id = id, action = "uncall", set = f.call.set })
check(#o.calls == 3 and find(o.calls, function(c) return c.set == waiting end).setup.id == "s1"
    and find(o.queue, function(q) return q.set == f.call.set end).held == true, "uncall %s / %s", nk.json_encode(o.calls),
    nk.json_encode(o.queue))
-- Uncall that one too: nothing left to call, the setup shows why.
ok("alice", "call", { id = id, action = "uncall", set = waiting })
local idle = ok("m1", "floor", { id = id })
check(idle.call == nil and idle.ended.reason == "uncalled" and idle.ended.set == waiting, "ended %s", nk.json_encode(idle))
-- By hand from here: auto_call off.
ok("alice", "call", { id = id, action = "settings", settings = { auto_call = false } })
ok("alice", "call", { id = id, action = "hold", set = f.call.set, on = false })
check(#venue_record(id).calls == 2, "auto_call off still called")
-- Remove a setup (its call ends), call by hand.
local s3
for _, c in ipairs(venue_record(id).calls) do if c.setup == "s3" then s3 = c end end
o = ok("alice", "setup", { id = id, action = "remove", setup = "s3" })
check(find(o.setups, function(x) return x.id == "s3" end) == nil and find(o.calls, function(c) return c.setup.id == "s3" end) == nil,
    "removed setup")
denied(9, "Stream has a set", "alice", "call", { id = id, action = "call", set = s3.set, setup = "s2" })
ok("alice", "setup", { id = id, action = "approve", setup = "s4" })
o = ok("alice", "call", { id = id, action = "call", set = s3.set, setup = "s4" })
check(find(o.calls, function(c) return c.set == s3.set end).setup.id == "s4"
    and find(o.calls, function(c) return c.set == s3.set end).by == "organiser", "manual call")
-- Marks, timers, settings and their checks.
ok("alice", "call", { id = id, action = "mark", set = "W3-1" })
check(venue_record(id).marks["W3-1"] == true, "mark")
denied(9, "not ready", "alice", "call", { id = id, action = "hold", set = "W3-1" })
denied(5, "No such set", "alice", "call", { id = id, action = "mark", set = "W9-9" })
denied(3, "noshow_seconds", "alice", "call", { id = id, action = "settings", settings = { noshow_seconds = 30 } })
denied(3, "unknown setting", "alice", "call", { id = id, action = "settings", settings = { colour = 1 } })
denied(3, "setup_mode", "alice", "call", { id = id, action = "settings", settings = { setup_mode = "maybe" } })
o = ok("alice", "call", { id = id, action = "settings", settings = { noshow_seconds = 300 } })
check(o.settings.noshow_seconds == 300 and o.settings.auto_call == false, "settings %s", nk.json_encode(o.settings))
denied(9, "not called", "alice", "call", { id = id, action = "restart_timer", set = "W3-1" })
-- A no-show by the organiser, with a call: the call ends "organiser".
local c1 = venue_record(id).calls[1]
o = ok("alice", "call", { id = id, action = "no_show", set = c1.set, absent = "b" })
local done = find(ok("alice", "get", { id = id }).sets, function(x) return x.id == c1.set end)
check(done.status == "done" and done.kind == "no_show" and done.winner == done.a and done.by == "organiser", "no-show %s",
    nk.json_encode(done))
check(venue_record(id).ended[c1.setup].reason == "organiser", "ended %s", nk.json_encode(venue_record(id).ended))
-- With auto_call off, a free setup's poll calls nothing; run calls now.
local n = #venue_record(id).calls
ok("m1", "floor", { id = id })
check(#venue_record(id).calls == n, "auto_call off still called")
ok("alice", "call", { id = id, action = "run" })
check(#venue_record(id).calls > n, "run called nothing")

-- The cap of approved setups per tournament: a join waits, its approval
-- is refused (and the cap of setups waiting has its own test).
ENV.IKEMEN_TOURNAMENT_SETUPS = "3" -- s1, s2 and s4 are left
local m9 = ok("m9", "setup", { id = id, action = "join" }).setup.id
denied(8, "the most it takes", "alice", "setup", { id = id, action = "approve", setup = m9 })
ok("alice", "setup", { id = id, action = "remove", setup = m9 })
ENV.IKEMEN_TOURNAMENT_SETUPS = nil
-- A setup leaves; add (LAN scripts, the http_key) makes a ready setup.
check(ok("m2", "setup", { id = id, action = "leave" }).left == true, "leave")
denied(5, "not a setup", "m2", "setup", { id = id, action = "leave" })
o = ok("", "setup", { id = id, action = "add", user_id = "lan-pc-1", number = 9 })
local lan = find(o.setups, function(x) return x.user_id == "lan-pc-1" end)
check(lan and lan.state == "ready" and lan.number == 9, "add %s", nk.json_encode(o.setups))
denied(3, "user_id must be an id", "", "setup", { id = id, action = "add", user_id = "bad id!" })

-- Deleting the tournament deletes its venue.
ok("alice", "delete", { id = id })
check(venue_record(id) == nil, "the venue survived the delete")
for c in pairs(written) do check(c:sub(1, #"ikemen_tournament") == "ikemen_tournament", "wrote %s", c) end
`)
}

// Open setup mode approves at once; a player's own setup is flagged and
// never gets their set.
func TestTournamentFloorOpenModeAndOwnSets(t *testing.T) {
	h := tournamentFloorHarness(t)
	h.run(t, `
local id = event(2)
ok("alice", "call", { id = id, action = "settings", settings = { setup_mode = "open" } })
local j = ok("u1", "setup", { id = id, action = "join" })
check(j.setup.state == "ready" and j.setup.number == 1, "open mode %s", nk.json_encode(j.setup))
local o = ok("alice", "floor", { id = id })
check(o.setups[1].is_player == true, "is_player")
ok("alice", "start", { id = id })
ok("u1", "floor", { id = id, as = "setup" })
check(#venue_record(id).calls == 0, "a player's setup got their own set")
-- Another setup takes it.
ok("m1", "setup", { id = id, action = "join" })
ok("m1", "floor", { id = id })
check(#venue_record(id).calls == 1 and venue_record(id).calls[1].setup == "s2", "m1 %s", nk.json_encode(venue_record(id).calls))
-- u1 asks as a player: the call names SETUP 2.
local p = ok("u1", "floor", { id = id, as = "player" })
check(p.call and p.call.setup.number == 2, "player %s", nk.json_encode(p))
-- Default as: a setup that is also a player gets the setup view.
check(ok("u1", "floor", { id = id }).as == "setup", "default as")
`)
}

// Polls that find nothing to call never write; the poll rate has its own
// key; presence goes after seen_seconds.
func TestTournamentFloorPolls(t *testing.T) {
	h := tournamentFloorHarness(t)
	h.run(t, `
local id = event(2)
setups(id, 2)
local before = writes
for _ = 1, 3 do
    ok("m1", "floor", { id = id })
    ok("alice", "floor", { id = id })
    ok("zed", "floor", { id = id })
    ok("u1", "floor", { id = id })
end
check(writes == before, "polls before the start wrote %d times", writes - before)
ok("alice", "start", { id = id })
check(#venue_record(id).calls == 1, "the one set is called")
before = writes
for _ = 1, 3 do
    ok("m2", "floor", { id = id })
    ok("alice", "floor", { id = id })
end
check(writes == before, "polls of an empty queue wrote %d times", writes - before)

-- Presence: a setup that stops polling goes offline (the desk says so).
now_ms = now_ms + 31000
local o = ok("alice", "floor", { id = id })
local off = find(o.attention, function(a) return a.kind == "offline" end)
check(off ~= nil and not o.setups[1].online, "offline %s", nk.json_encode(o.attention))
-- An organiser's since changes every 10 s (online flags, timers).
local again = ok("alice", "floor", { id = id, since = o.since })
check(again.unchanged == true, "organiser unchanged")
now_ms = now_ms + 10000
check(ok("alice", "floor", { id = id, since = o.since }).unchanged == nil, "organiser since refreshes")

-- The poll rate is its own: reads and changes are not counted with it.
ENV.IKEMEN_TOURNAMENT_POLLS_PER_MINUTE = "2"
ENV.IKEMEN_TOURNAMENT_READS_PER_MINUTE = "1"
ok("zed", "floor", { id = id })
ok("zed", "floor", { id = id })
denied(8, "Too many requests", "zed", "floor", { id = id })
ok("zed", "get", { id = id })
denied(8, "Too many requests", "zed", "get", { id = id })
-- The http_key is never limited.
ok("", "floor", { id = id, as = "board" })
ok("", "floor", { id = id, as = "board" })
ok("", "floor", { id = id, as = "board" })
now_ms = now_ms + 120000
ok("zed", "floor", { id = id })
`)
}

// A venue-only change made against a tournament another writer changed
// starts again (every tournament write rewrites the venue too); one that
// keeps losing gives up.
func TestTournamentFloorConcurrency(t *testing.T) {
	h := tournamentFloorHarness(t)
	h.run(t, `
local id = event(4)
setups(id, 1)
interfere = 1
local read = nk.storage_read
nk.storage_read = function(reads)
    local out = read(reads)
    if interfere > 0 and reads[1].collection == "ikemen_tournament_venue" then
        interfere = interfere - 1
        -- Another writer changes the tournament, and so rewrites the venue.
        local t = nk.json_decode(nk.json_encode(store["ikemen_tournament/" .. id .. "/"].value))
        t.rules_text = "set by the other writer"
        local v = nk.json_decode(nk.json_encode(store["ikemen_tournament_venue/" .. id .. "/"].value))
        nk.storage_write({ { collection = "ikemen_tournament", key = id, value = t },
            { collection = "ikemen_tournament_venue", key = id, value = v } })
    end
    return out
end
local o = ok("alice", "call", { id = id, action = "settings", settings = { noshow_seconds = 120 } })
check(o.settings.noshow_seconds == 120 and ok("alice", "get", { id = id }).rules_text == "set by the other writer",
    "both changes kept")
interfere = 100
denied(10, "kept changing", "alice", "call", { id = id, action = "settings", settings = { noshow_seconds = 180 } })
interfere = 0
check(venue_record(id).settings.noshow_seconds == 120, "the dropped change was written")
`)
}

// A big event over the RPCs: every poll and write builds the tournament's
// indexes a fixed number of times, not once per set or entrant.
func TestTournamentFloorScale(t *testing.T) {
	h := tournamentFloorHarness(t)
	h.run(t, `
local core = require("ikemen_tournament_core")
local list = {}
for i = 1, 256 do list[i] = { name = "P" .. i, user_id = "u" .. i } end
local id = ok("alice", "create", { name = "Big", format = "double", options = { best_of = 3 }, entrants = list }).id
setups(id, 8)
ok("alice", "start", { id = id })
check(#venue_record(id).calls == 8, "calls %d", #venue_record(id).calls)
local builds = 0
local real = {}
for _, name in ipairs({ "ensure", "find_set", "find_entrant", "round_info" }) do
    real[name] = core[name]
    core[name] = function(...)
        builds = builds + 1
        return real[name](...)
    end
end
local function cost(label, user, rpc, payload)
    builds = 0
    ok(user, rpc, payload)
    check(builds <= 12, "%s built the indexes %d times", label, builds)
end
cost("organiser poll", "alice", "floor", { id = id })
cost("board poll", "zed", "floor", { id = id })
cost("player poll", "u1", "floor", { id = id })
cost("setup poll", "m1", "floor", { id = id })
cost("write", "alice", "update", { id = id, rules_text = "Bring pads" })
cost("get", "zed", "get", { id = id })
for name, f in pairs(real) do core[name] = f end
`)
}

// Strangers cannot crowd out setups or flood the organisers: pending
// setups have their own cap, the organiser can still add and approve up to
// IKEMEN_TOURNAMENT_SETUPS, and an account's joins send 4114 once an hour.
func TestTournamentFloorSetupSpam(t *testing.T) {
	h := tournamentFloorHarness(t)
	h.run(t, `
ENV.IKEMEN_TOURNAMENT_SETUPS = "2"
ENV.IKEMEN_TOURNAMENT_PENDING_SETUPS = "2"
local id = event(4)
local x1 = ok("x1", "setup", { id = id, action = "join" }).setup.id
ok("x2", "setup", { id = id, action = "join" })
denied(8, "2 setups waiting for approval", "x3", "setup", { id = id, action = "join" })
ok("alice", "setup", { id = id, action = "add", user_id = "m1" })
ok("alice", "setup", { id = id, action = "approve", setup = x1 })
denied(8, "2 setups, the most it takes", "alice", "setup", { id = id, action = "add", user_id = "m2" })
ENV.IKEMEN_TOURNAMENT_SETUPS = nil
ENV.IKEMEN_TOURNAMENT_PENDING_SETUPS = nil

-- One account joining and leaving again and again: one 4114.
local mark = #sent_notes
for _ = 1, 5 do
    ok("spam", "setup", { id = id, action = "join" })
    ok("spam", "setup", { id = id, action = "leave" })
end
local function told(code)
    local n = 0
    for i = mark + 1, #sent_notes do
        if sent_notes[i].user == "alice" and sent_notes[i].code == code then n = n + 1 end
    end
    return n
end
check(told(4114) == 1, "4114 sent %d times", told(4114))
ok("other", "setup", { id = id, action = "join" })
check(told(4114) == 2, "another account's join was not told")
now_ms = now_ms + 3601000
ok("spam", "setup", { id = id, action = "join" })
check(told(4114) == 3, "an hour later the join was not told")
`)
}

// A player whose next set waits for its other player has no opponent yet:
// not themselves (the "a and b or a" idiom gave the player back when b was
// nil, and HDBZ showed "VS PLAYERA" to PlayerA).
func TestTournamentFloorNextWithoutOpponent(t *testing.T) {
	h := tournamentFloorHarness(t)
	h.run(t, `
local id = event(4, { best_of = 3 })
ok("alice", "start", { id = id })
local a = core_set_a(id, "W1-1")
ok("alice", "report", { id = id, set = "W1-1", winner = a, scores = { 2, 0 } })
local p = ok(user_of(a), "floor", { id = id })
check(p.next and p.next.set == "W2-1" and p.next.status == "pending" and p.next.opponent == nil and not p.next.hidden,
    "next %s", nk.json_encode(p.next))
-- Once the other semi-final is in, the opponent is its winner.
local w2 = core_set_a(id, "W1-2")
ok("alice", "report", { id = id, set = "W1-2", winner = w2, scores = { 2, 1 } })
p = ok(user_of(a), "floor", { id = id })
local opp = p.next and p.next.opponent
check(opp and opp.name == "P" .. w2:sub(2), "next after W1-2 %s", nk.json_encode(p.next))
`)
}
