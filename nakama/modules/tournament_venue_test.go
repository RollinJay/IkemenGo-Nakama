package ikemenmodules

// The venue (ikemen_tournament_venue.lua), offline: the call queue's order,
// assigning sets to setups (the stream setup, holds, offline, paused,
// pending and player-owned setups), reconcile's reasons, and the record's
// defaults and JSON round trip. The events come from tournaments the core
// builds and plays.

import "testing"

const tournamentVenuePrelude = `
core = require("ikemen_tournament_core")
V = require("ikemen_tournament_venue")

function must(v, msg)
    if v == nil then error(tostring(msg), 2) end
    return v
end

function refused(text, v, msg)
    if v ~= nil then error("not refused: " .. text, 2) end
    if not tostring(msg):find(text, 1, true) then
        error(string.format("refused with %q, want %q", tostring(msg), text), 2)
    end
end

function make(format, n, options)
    local t = must(core.new({ id = "t1", name = "Cup", format = format, options = options or {} }))
    for i = 1, n do must(core.add_entrant(t, { name = "P" .. i, user_id = "u" .. i })) end
    must(core.start(t))
    return t
end

-- A venue with n ready setups s1..sn (numbers 1..n), all online.
function venue(n)
    local v = V.new("t1")
    for i = 1, n do
        local s = must(V.add_setup(v, "m" .. i, "", 64, true, 0))
        check(s.id == "s" .. i and s.number == i and s.state == "ready" and s.name == "SETUP " .. i, "setup %d", i)
    end
    return v
end

function all_online(v)
    local o = {}
    for _, s in ipairs(v.setups) do o[s.id] = true end
    return o
end

function owner_of(t)
    return function(id)
        local e = core.find_entrant(t, id)
        return e and e.user_id ~= "" and e.user_id or nil
    end
end

function queue_ids(t, v)
    local out = {}
    for _, c in ipairs(V.queue(t, v)) do out[#out + 1] = c.set end
    return table.concat(out, ",")
end

function calls(v)
    local out = {}
    for _, c in ipairs(v.calls) do out[#out + 1] = c.setup .. "=" .. c.set end
    table.sort(out)
    return table.concat(out, ",")
end

function stored_t(t)
    local c = nk.json_decode(nk.json_encode(t))
    core.ensure(c)
    return c
end

function stored_v(v)
    return V.ensure(nk.json_decode(nk.json_encode(v)))
end

-- The kinds and reasons of events, as text.
function kinds(events)
    local out = {}
    for _, e in ipairs(events) do out[#out + 1] = e.kind .. (e.reason and (":" .. e.reason) or "") end
    return table.concat(out, ",")
end
`

func tournamentVenueHarness(t *testing.T) *luaHarness {
	h := newLuaHarness(t)
	h.run(t, tournamentVenuePrelude)
	return h
}

// The queue's order: the wave (bracket order), then the sets holding up the
// bracket, then the oldest ready.
func TestTournamentVenueQueueOrder(t *testing.T) {
	h := tournamentVenueHarness(t)
	h.run(t, `
local t = make("single", 8)
local v = venue(0)
check(queue_ids(t, v) == "W1-1,W1-2,W1-3,W1-4", "start %s", queue_ids(t, v))
-- W1-4's winner waits in W2-2 for W1-3: W1-3 holds up the bracket.
must(core.report(t, "W1-4", { winner = "a" }))
t = stored_t(t)
check(queue_ids(t, v) == "W1-3,W1-1,W1-2", "holding %s", queue_ids(t, v))
local q = V.queue(t, v)
check(q[1].holding == 1 and q[2].holding == 0 and q[1].wave == 1, "holding counts")

-- Double elimination: round one first, then the next wave (W2, L1), by
-- holding then gen.
local d = make("double", 16)
must(core.report(d, "W1-1", { winner = "a" }))
must(core.report(d, "W1-2", { winner = "a" }))
d = stored_t(d)
local items = V.queue(d, venue(0))
check(#items == 8 and items[1].set == "W1-3" and items[6].set == "W1-8", "wave one first: %s", queue_ids(d, venue(0)))
local later = {}
for i = 7, 8 do later[#later + 1] = items[i].set .. "/" .. items[i].wave end
check(table.concat(later, ",") == "W2-1/2,L1-1/2", "wave two %s", table.concat(later, ","))
-- The losers' round two waits on both L1-1 and a W2 loser: wave 3.
local waves = {}
for _, s in ipairs(d.sets) do if s.status == "ready" then waves[s.id] = true end end
check(not waves["L2-1"], "L2-1 ready early")

-- Swiss and pools: by round, then gen.
local sw = make("swiss", 10)
check(queue_ids(sw, venue(0)) == "S1-1,S1-2,S1-3,S1-4,S1-5", "swiss %s", queue_ids(sw, venue(0)))
local p = make("pools", 12)
local pq = V.queue(p, venue(0))
for i = 2, #pq do check(pq[i - 1].wave <= pq[i].wave, "pools by round") end
check(pq[1].wave == 1 and pq[#pq].wave == 5, "pool rounds %d-%d", pq[1].wave, pq[#pq].wave)
`)
}

// Assigning: pools never double-book a player; offline, paused, pending and
// player-owned setups get nothing; the stream setup and marks.
func TestTournamentVenueAssign(t *testing.T) {
	h := tournamentVenueHarness(t)
	h.run(t, `
-- Pools of 6 have every set ready at once: each player in one call only.
local p = make("pools", 12)
local v = venue(8)
local ev = V.assign(p, v, 100, all_online(v), owner_of(p))
local seen = {}
for _, c in ipairs(v.calls) do
    check(not seen[c.a] and not seen[c.b], "%s double-booked", c.set)
    seen[c.a], seen[c.b] = true, true
    local s = core.find_set(p, c.set)
    check(c.gen == s.gen and c.state == "called" and c.by == "auto" and c.at == 100, "call %s", c.set)
end
check(#v.calls == 6 and #ev == 6 and ev[1].kind == "call", "pools calls %d", #v.calls)
-- Nothing more to call while those play.
check(#V.assign(p, v, 101, all_online(v), owner_of(p)) == 0, "a second assign called more")

-- Swiss: more sets than setups, the first by gen.
local sw = make("swiss", 10)
local sv = venue(3)
V.assign(sw, sv, 0, all_online(sv), owner_of(sw))
check(calls(sv) == "s1=S1-1,s2=S1-2,s3=S1-3", "swiss calls %s", calls(sv))

-- Offline (s1), paused (s2), pending (s3) and player-owned (s4, linked to
-- W1-1's a) setups: only s4 (another set) and s5 get calls.
local t = make("single", 8)
local w11 = core.find_set(t, "W1-1")
local u = core.find_entrant(t, w11.a).user_id
local a = V.new("t1")
must(V.add_setup(a, "m1", "", 64, true, 0))
must(V.add_setup(a, "m2", "", 64, true, 0))
must(V.add_setup(a, "m3", "", 64, false, 0))
must(V.add_setup(a, u, "", 64, true, 0))
must(V.add_setup(a, "m5", "", 64, true, 0))
must(V.edit(a, "s2", { paused = true }))
local online = all_online(a)
online.s1 = nil
check(a.setups[3].state == "pending" and a.setups[3].number == 0, "pending setup")
check(a.setups[4].number == 3 and a.setups[5].number == 4, "numbers skip the pending setup")
V.assign(t, a, 0, online, owner_of(t))
check(calls(a) == "s4=W1-2,s5=W1-1", "skips %s", calls(a))
-- Not running: no calls.
local open = must(core.new({ id = "t2", name = "Open" }))
check(#V.assign(open, venue(2), 0, { s1 = true, s2 = true }, owner_of(open)) == 0, "calls before the start")

-- The stream setup: marked sets wait for it; with stream_takes "any" it
-- takes the next set when no marked set waits.
t = make("single", 8)
v = venue(3)
must(V.edit(v, "s1", { stream = true }))
v.marks["W1-3"] = true
V.assign(t, v, 0, all_online(v), owner_of(t))
check(calls(v) == "s1=W1-3,s2=W1-1,s3=W1-2", "marked %s", calls(v))
-- Moving the stream flag: one stream setup.
must(V.edit(v, "s2", { stream = true }))
check(not v.setups[1].stream and v.setups[2].stream, "stream moved")
must(V.edit(v, "s1", { stream = true }))

-- A marked set waits for the busy stream setup; the others do not take it.
t = make("single", 8)
v = venue(3)
must(V.edit(v, "s1", { stream = true }))
v.marks["W1-3"] = true
v.marks["W1-4"] = true
V.assign(t, v, 0, all_online(v), owner_of(t))
check(calls(v) == "s1=W1-3,s2=W1-1,s3=W1-2", "two marked %s", calls(v))
-- s3 frees up (its set has a result): W1-4 still waits for the stream setup.
must(core.report(t, "W1-2", { winner = "a" }))
V.reconcile(t, v, 0)
V.assign(t, v, 0, all_online(v), owner_of(t))
check(calls(v) == "s1=W1-3,s2=W1-1", "W1-4 went elsewhere: %s", calls(v))

-- No marked set: the stream setup takes the next ("any"), or idles ("marked").
t = make("single", 8)
v = venue(2)
must(V.edit(v, "s1", { stream = true }))
V.assign(t, v, 0, all_online(v), owner_of(t))
check(calls(v) == "s1=W1-2,s2=W1-1", "any %s", calls(v))
v = venue(2)
must(V.edit(v, "s1", { stream = true }))
v.settings.stream_takes = "marked"
V.assign(t, v, 0, all_online(v), owner_of(t))
check(calls(v) == "s2=W1-1", "marked only %s", calls(v))
-- No stream setup: marks change nothing.
v = venue(2)
v.marks["W1-4"] = true
V.assign(t, v, 0, all_online(v), owner_of(t))
check(calls(v) == "s1=W1-1,s2=W1-2", "marks without a stream setup %s", calls(v))

-- Holds last for one gen: the held set is skipped until it changes.
t = make("single", 4)
must(core.report(t, "W1-1", { winner = "a" }))
v = venue(2)
v.holds["W1-2"] = core.find_set(t, "W1-2").gen
check(queue_ids(t, v) == "", "held set queued: %s", queue_ids(t, v))
local held = V.queue(t, v, true)
check(#held == 1 and held[1].held == true, "the desk sees the held set")
check(#V.reconcile(t, v, 0) == 0 and v.holds["W1-2"] ~= nil, "the hold lasts while its gen does")
must(core.report(t, "W1-2", { winner = "a" }))
must(core.undo(t, "W1-2"))
V.reconcile(t, v, 0)
check(v.holds["W1-2"] == nil and queue_ids(t, v) == "W1-2", "hold after a new gen %s", queue_ids(t, v))

-- Manual calls: the organiser's checks.
t = make("single", 8)
v = venue(3)
local c = must(V.manual_call(t, v, "W1-2", "s2", 5))
check(c.by == "organiser" and c.setup == "s2", "manual call")
refused("SETUP 2 has a set", V.manual_call(t, v, "W1-3", "s2", 5))
refused("set W1-2 is called to SETUP 2", V.manual_call(t, v, "W1-2", "s3", 5))
refused("not ready", V.manual_call(t, v, "W2-1", "s3", 5))
refused("no setup", V.manual_call(t, v, "W1-3", "s9", 5))
-- Holds do not stop the organiser; an offline or paused setup is fine.
v.holds["W1-3"] = core.find_set(t, "W1-3").gen
must(V.edit(v, "s3", { paused = true }))
must(V.manual_call(t, v, "W1-3", "s3", 5))
local pending = V.new("t1")
must(V.add_setup(pending, "m1", "", 64, false, 0))
refused("not approved", V.manual_call(t, pending, "W1-1", "s1", 5))
-- A player in a call cannot be called again (pools).
p = make("pools", 6)
v = venue(2)
local first = V.queue(p, v)[1]
must(V.manual_call(p, v, first.set, "s1", 0))
local clash
for _, s in ipairs(p.sets) do
    if s.status == "ready" and s.id ~= first.set and (s.a == first.a or s.b == first.a) then clash = s end
end
refused("is playing on SETUP 1", V.manual_call(p, v, clash.id, "s2", 0))
-- Uncall: the setup is free, the set held for this gen.
local ev2 = must(V.uncall(p, v, first.set, 9))
check(kinds(ev2) == "ended:uncalled" and #v.calls == 0 and v.holds[first.set] == first.gen
    and v.ended.s1.reason == "uncalled", "uncall")
`)
}

// Reconcile's reasons: recorded (the setup), organiser (another result),
// disputed, changed (undo, redraw, a new gen), removed; and recent.
func TestTournamentVenueReconcile(t *testing.T) {
	h := tournamentVenueHarness(t)
	h.run(t, `
local t = make("single", 8)
local v = venue(4)
V.assign(t, v, 0, all_online(v), owner_of(t))
check(#v.calls == 4, "calls")
check(#V.reconcile(t, v, 1) == 0 and #v.calls == 4, "nothing changed")
-- The setup's report, the organiser's, a setup dispute, a removed setup.
must(core.report(t, "W1-1", { winner = "a", scores = { 2, 1 } }, "setup"))
must(core.report(t, "W1-2", { winner = "b" }, "organiser"))
must(core.flag_dispute(t, "W1-3", { setup = "s3", winner = "a" }))
v.removed = nil
must(V.remove(v, "s4"))
local ev = V.reconcile(t, v, 50)
check(kinds(ev) == "ended:recorded,result,ended:organiser,result,ended:disputed,disputed,ended:removed", "events %s", kinds(ev))
check(#v.calls == 0, "calls left %d", #v.calls)
check(v.ended.s1.reason == "recorded" and v.ended.s2.reason == "organiser" and v.ended.s3.reason == "disputed"
    and v.ended.s4 == nil, "ended %s", nk.json_encode(v.ended))
check(ev[1].user_id == "m1" and ev[7].user_id == "m4", "who to tell: %s %s", tostring(ev[1].user_id), tostring(ev[7].user_id))
check(#v.recent == 2 and v.recent[1].set == "W1-1" and v.recent[1].winner == "a" and v.recent[1].scores[2] == 1
    and v.recent[1].round.key == "quarters" and v.recent[1].setup == "s1", "recent %s", nk.json_encode(v.recent))
-- The disputed set stays out of the queue until the organiser reports it.
check(not queue_ids(t, v):find("W1-3", 1, true), "disputed set queued")
must(core.report(t, "W1-3", { winner = "a" }))
check(queue_ids(t, v):find("W1-4", 1, true) and not queue_ids(t, v):find("W1-3", 1, true), "after the report")

-- An undo: the set left ready, its call ends "changed".
t = make("single", 4)
v = venue(2)
must(core.report(t, "W1-1", { winner = "a" }))
must(core.report(t, "W1-2", { winner = "a" }))
V.assign(t, v, 0, all_online(v), owner_of(t))
check(calls(v) == "s1=W2-1", "final called %s", calls(v))
must(core.undo(t, "W1-2"))
ev = V.reconcile(t, v, 0)
check(kinds(ev) == "ended:changed" and #v.calls == 0, "undo %s", kinds(ev))
-- The refill makes W2-1 ready with a new gen: an old call of it ends too.
must(core.report(t, "W1-2", { winner = "b" }))
v.calls[1] = { set = "W2-1", gen = 1, a = "x", b = "y", setup = "s1", at = 0, state = "called" }
ev = V.reconcile(t, v, 0)
check(kinds(ev) == "ended:changed", "new gen %s", kinds(ev))

-- A redraw of a called round.
local r = make("single", 8, { redraw = true, seed = 4 })
for _ = 1, 4 do
    local x
    for _, s in ipairs(r.sets) do if s.status == "ready" then x = s break end end
    must(core.report(r, x.id, { winner = "a" }))
end
v = venue(1)
V.assign(r, v, 0, all_online(v), owner_of(r))
check(#v.calls == 1, "round two called")
must(core.redraw(r))
check(kinds(V.reconcile(r, v, 0)) == "ended:changed", "redraw")

-- A disqualification: the forfeit is a result another recorded.
local q = make("single", 4)
v = venue(1)
V.assign(q, v, 0, all_online(v), owner_of(q))
must(core.dq(q, v.calls[1].a))
check(kinds(V.reconcile(q, v, 0)) == "ended:organiser,result", "dq")

-- Marks of finished sets go; recent keeps the last 16.
local big = make("single", 64)
v = venue(8)
v.marks["W1-1"] = true
v.marks["W6-1"] = true
local played = 0
for _ = 1, 40 do
    V.assign(big, v, 0, all_online(v), owner_of(big))
    local c = v.calls[1]
    must(core.report(big, c.set, { winner = "a" }, "setup"))
    V.reconcile(big, v, 0)
    played = played + 1
end
check(#v.recent == 16, "recent %d", #v.recent)
check(v.marks["W1-1"] == nil and v.marks["W6-1"] == true, "marks %s", nk.json_encode(v.marks))
`)
}

// The record: defaults for every table and setting, setup checks, and a
// JSON round trip (storage drops empty tables).
func TestTournamentVenueRecord(t *testing.T) {
	h := tournamentVenueHarness(t)
	h.run(t, `
local v = V.ensure({})
check(type(v.setups) == "table" and type(v.calls) == "table" and type(v.holds) == "table" and type(v.marks) == "table"
    and type(v.ended) == "table" and type(v.recent) == "table" and v.next_setup == 1, "tables")
check(v.settings.auto_call == true and v.settings.noshow_seconds == 600 and v.settings.setup_mode == "approve"
    and v.settings.stream_takes == "any", "settings")
-- A setting turned off stays off.
check(V.ensure({ settings = { auto_call = false } }).settings.auto_call == false, "auto_call off")

v = V.new("t1")
local a = must(V.add_setup(v, "u1", "Booth A", 2, false, 10))
check(a.state == "pending" and a.number == 0 and a.name == "Booth A" and a.joined == 10, "pending")
check(must(V.add_setup(v, "u1", "Other", 2, false, 11)) == a, "one setup per account")
must(V.add_setup(v, "u2", "", 2, false, 12))
local _, msg, kind = V.add_setup(v, "u3", "", 2, false, 13)
check(kind == "full", "cap: %s", tostring(msg))
refused("more than 24", V.add_setup(v, "u4", string.rep("x", 25), 9, false, 0))
must(V.approve(v, "s1", 3))
check(a.state == "ready" and a.number == 3 and a.name == "Booth A", "approved %s %d", a.name, a.number)
refused("SETUP 3 is taken", V.approve(v, "s2", 3))
refused("approved already", V.approve(v, "s1"))
must(V.approve(v, "s2", nil, "Stream"))
check(v.setups[2].number == 1 and v.setups[2].name == "Stream", "next free number")
-- A setup that joined without a name is called by its number; an
-- organiser's empty name does the same for a named one.
local v2 = V.new("t2")
local unnamed = must(V.add_setup(v2, "u1", "", 4, false, 0))
local named = must(V.add_setup(v2, "u2", "Booth B", 4, false, 0))
must(V.approve(v2, unnamed.id))
must(V.approve(v2, named.id, nil, ""))
check(unnamed.name == "SETUP 1" and named.name == "SETUP 2", "default names %s %s", unnamed.name, named.name)
refused("SETUP 1 is taken", V.edit(v, "s1", { number = 1 }))
refused("from 1 to 999", V.edit(v, "s1", { number = 1000 }))
refused("unknown setup field", V.edit(v, "s1", { colour = 1 }))
refused("true or false", V.edit(v, "s1", { paused = "yes" }))
must(V.edit(v, "s1", { number = 7, name = "Booth 7", paused = true }))
check(a.number == 7 and a.name == "Booth 7" and a.paused, "edit")
check(V.check_code("t1", "u1") == V.check_code("t1", "u1") and #V.check_code("t1", "u1") == 4
    and V.check_code("t1", "u1") ~= V.check_code("t2", "u1"), "check code")

-- A full record survives storage.
local t = make("single", 8)
V.assign(t, v, 5, { s1 = true, s2 = true }, owner_of(t))
v.holds["W1-3"] = 3
v.marks["W1-4"] = true
v.recent[1] = { set = "X", round = { key = "final", n = 3 }, a = "e1", b = "e2", winner = "a", setup = "s1", at = 1 }
local back = stored_v(v)
check(nk.json_encode(back) == nk.json_encode(v), "round trip")
-- An empty record survives too (its empty tables come back).
local empty = stored_v(V.new("t9"))
check(empty.tid == "t9" and #empty.setups == 0 and next(empty.holds) == nil, "empty round trip")
`)
}

// The queue and the views look sets and entrants up by id once per row:
// they must build the tournament's indexes (core.ensure, which find_set,
// find_entrant and round_info each run) a fixed number of times, not once
// per row, or a big bracket makes every write and poll slow.
func TestTournamentVenueScale(t *testing.T) {
	h := tournamentVenueHarness(t)
	h.run(t, `
local t = make("double", 256)
-- Some results, so that later rounds are ready and pending sets wait.
for i = 1, 64 do must(core.report(t, "W1-" .. i, { winner = "a" }, "setup")) end
t = stored_t(t)
local v = venue(16)
V.assign(t, v, 0, all_online(v), owner_of(t))
check(#v.calls == 16, "calls %d", #v.calls)
local builds = 0
local real = {}
for _, name in ipairs({ "ensure", "find_set", "find_entrant", "round_info" }) do
    real[name] = core[name]
    core[name] = function(...)
        builds = builds + 1
        return real[name](...)
    end
end
local function cost(label, fn)
    builds = 0
    fn()
    check(builds <= 4, "%s built the indexes %d times", label, builds)
end
local entrant = v.calls[1].a
cost("queue", function() check(#V.queue(t, v) > 100, "queue") end)
cost("reconcile", function() V.reconcile(t, v, 1) end)
cost("board", function() V.board_view(t, v, 1) end)
cost("organiser", function() V.organiser_view(t, v, 1, all_online(v)) end)
cost("player", function() V.player_view(t, v, entrant, false, 1) end)
cost("setup", function() V.setup_view(t, v, v.setups[1], 1) end)
must(V.remove(v, "s16"))
V.reconcile(t, v, 1)
must(V.add_setup(v, "m17", "", 64, true, 0))
cost("assign", function() check(#V.assign(t, v, 1, all_online(v)) == 1, "assign") end)
local free = must(V.add_setup(v, "m18", "", 64, true, 0))
cost("manual call", function() must(V.manual_call(t, v, V.queue(t, v)[1].set, free.id, 1)) end)
for name, f in pairs(real) do core[name] = f end
`)
}

// A player's own setup is never given that player's set: not by the
// organiser's call, and a call whose setup becomes a player's (a new link
// while it runs) ends "changed".
func TestTournamentVenueOwnSetup(t *testing.T) {
	h := tournamentVenueHarness(t)
	h.run(t, `
local t = make("single", 8)
local w11, w12 = core.find_set(t, "W1-1"), core.find_set(t, "W1-2")
local p1 = core.find_entrant(t, w11.a)
local v = V.new("t1")
must(V.add_setup(v, p1.user_id, "", 64, true, 0))
must(V.add_setup(v, "m2", "", 64, true, 0))
local _, msg, kind = V.manual_call(t, v, "W1-1", "s1", 0)
check(msg == "SETUP 1 is " .. p1.name .. "'s machine" and kind == "state", "own set called: %s", tostring(msg))
must(V.manual_call(t, v, "W1-2", "s1", 0))
must(V.manual_call(t, v, "W1-1", "s2", 0))
-- The organiser links m2's account to W1-1's b: s2's call ends.
must(core.edit_entrant(t, w11.b, { user_id = "m2" }))
local ev = V.reconcile(t, v, 1)
check(kinds(ev) == "ended:changed" and calls(v) == "s1=W1-2" and v.ended.s2.reason == "changed", "relinked %s %s",
    kinds(ev), calls(v))
-- And assign does not give it back.
V.assign(t, v, 2, all_online(v))
check(calls(v) == "s1=W1-2,s2=W1-3", "assign %s", calls(v))
`)
}

// Pending setups have a cap of their own, so strangers joining cannot
// leave approved setups without room; the cap of ready setups holds for
// open joins, the organiser's adds and approvals.
func TestTournamentVenuePendingCap(t *testing.T) {
	h := tournamentVenueHarness(t)
	h.run(t, `
local v = V.new("t1")
must(V.add_setup(v, "x1", "", 3, false, 0, 2))
must(V.add_setup(v, "x2", "", 3, false, 0, 2))
local _, msg, kind = V.add_setup(v, "x3", "", 3, false, 0, 2)
check(kind == "full" and tostring(msg):find("2 setups waiting for approval", 1, true), "pending cap: %s", tostring(msg))
-- Ready setups still have room.
must(V.add_setup(v, "r1", "", 3, true, 0, 2))
must(V.add_setup(v, "r2", "", 3, true, 0, 2))
must(V.approve(v, "s1", nil, nil, 3))
_, msg, kind = V.add_setup(v, "r3", "", 3, true, 0, 2)
check(kind == "full" and tostring(msg):find("3 setups, the most it takes", 1, true), "ready cap: %s", tostring(msg))
check(#v.setups == 4 and v.setups[4].user_id == "r2", "a refused join stayed")
_, msg, kind = V.approve(v, "s2", nil, nil, 3)
check(kind == "full" and v.setups[2].state == "pending", "approve past the cap: %s", tostring(msg))
`)
}

// A marked set of the stream setup's own player cannot go to the stream
// setup: it goes to another setup rather than wait for ever.
func TestTournamentVenueMarkedOwnSet(t *testing.T) {
	h := tournamentVenueHarness(t)
	h.run(t, `
local t = make("single", 8)
local p1 = core.find_entrant(t, core.find_set(t, "W1-1").a)
for _, takes in ipairs({ "any", "marked" }) do
    local v = V.new("t1")
    must(V.add_setup(v, p1.user_id, "", 64, true, 0))
    must(V.add_setup(v, "m2", "", 64, true, 0))
    must(V.edit(v, "s1", { stream = true }))
    v.settings.stream_takes = takes
    v.marks["W1-1"] = true
    V.assign(t, v, 0, all_online(v))
    local want = takes == "any" and "s1=W1-2,s2=W1-1" or "s2=W1-1"
    check(calls(v) == want, "%s: %s", takes, calls(v))
end
`)
}

const tournamentVenueOnlinePrelude = `
-- An event of n entrants; linked(i) tells which are linked (u<i>).
function event_of(format, n, options, linked)
    local t = must(core.new({ id = "t1", name = "Cup", format = format, options = options or {} }))
    for i = 1, n do
        local f = { name = "P" .. i }
        if not linked or linked(i) then f.user_id = "u" .. i end
        must(core.add_entrant(t, f))
    end
    must(core.start(t))
    return t
end

function online_calls(v)
    local out = {}
    for _, c in ipairs(v.calls) do if c.online then out[#out + 1] = c.set end end
    table.sort(out)
    return table.concat(out, ",")
end

function setup_calls(v)
    local out = {}
    for _, c in ipairs(v.calls) do if not c.online then out[#out + 1] = c.setup .. "=" .. c.set end end
    table.sort(out)
    return table.concat(out, ",")
end

function find(list, pred)
    for _, x in ipairs(list or {}) do if pred(x) then return x end end
end

-- Every user id anywhere in a view.
function user_ids(x, out)
    out = out or {}
    if type(x) == "table" then
        for k, y in pairs(x) do
            if type(y) == "string" and y:match("^u%d+$") then out[#out + 1] = tostring(k) .. "=" .. y end
            user_ids(y, out)
        end
    end
    return out
end
`

// Online calls: all ignores setups; overflow fills setups first; unlinked
// players are skipped and listed; busy players never get two calls; the
// cap; the frozen fields; manual online calls.
func TestTournamentVenueOnlineAssign(t *testing.T) {
	h := tournamentVenueHarness(t)
	h.run(t, tournamentVenueOnlinePrelude)
	h.run(t, `
-- all: setups are not used.
local t = event_of("single", 8, { best_of = 3 })
t.rules = { rounds = 3, time = 99, switch_sides = true }
local v = venue(2)
v.settings.online_calls = "all"
local ev = V.assign(t, v, 100, all_online(v), owner_of(t))
check(online_calls(v) == "W1-1,W1-2,W1-3,W1-4" and setup_calls(v) == "", "all: %s / %s", online_calls(v), setup_calls(v))
check(#ev == 4 and ev[1].kind == "call" and ev[1].online and ev[1].setup == nil and ev[1].user_id == nil, "events %s",
    nk.json_encode(ev))
local c = v.calls[1]
check(c.state == "called" and c.at == 100 and c.since == 100 and c.by == "auto" and c.attempts == 0 and c.host == "a"
    and c.played == false and not c.left.a and not c.left.b, "call %s", nk.json_encode(c))
check(c.rules.rounds == 3 and c.rules.time == 99 and c.rules.switch_sides == nil and c.best_of == 3
    and c.sides.switch == true and c.sides.keep == false, "frozen %s", nk.json_encode(c))
-- The rules are a copy: a later change does not reach the call.
t.rules.rounds = 5
check(v.calls[1].rules.rounds == 3, "frozen rules changed")
-- The record keeps them.
v = stored_v(v)
check(v.calls[1].online and v.calls[1].rules.time == 99 and v.calls[1].sides.switch, "stored %s", nk.json_encode(v.calls[1]))

-- overflow: setups first, then online.
t = event_of("single", 8)
v = venue(2)
v.settings.online_calls = "overflow"
v.settings.host = "b"
V.assign(t, v, 0, all_online(v), owner_of(t))
check(setup_calls(v) == "s1=W1-1,s2=W1-2" and online_calls(v) == "W1-3,W1-4", "overflow %s / %s", setup_calls(v),
    online_calls(v))
check(V.call_for_set(v, "W1-3").host == "b", "host b")
-- No free setup: still online.
t = event_of("single", 8)
v = venue(0)
v.settings.online_calls = "overflow"
V.assign(t, v, 0, {}, owner_of(t))
check(online_calls(v) == "W1-1,W1-2,W1-3,W1-4", "overflow without setups %s", online_calls(v))
-- off: nothing online, as before.
t = event_of("single", 8)
v = venue(1)
V.assign(t, v, 0, all_online(v), owner_of(t))
check(setup_calls(v) == "s1=W1-1" and online_calls(v) == "", "off %s", online_calls(v))

-- Unlinked players are skipped, and listed for the organisers.
t = event_of("single", 8, nil, function(i) return i ~= 1 and i ~= 6 end)
v = venue(0)
v.settings.online_calls = "all"
V.assign(t, v, 0, {}, owner_of(t))
local skipped = {}
for _, s in ipairs(t.sets) do
    if s.status == "ready" and not V.call_for_set(v, s.id) then skipped[#skipped + 1] = s.id end
end
check(#skipped == 2 and #v.calls == 2, "unlinked skipped: %s", table.concat(skipped, ","))
local o = V.organiser_view(t, v, 0, {})
local un = {}
for _, a in ipairs(o.attention) do if a.kind == "unlinked" then un[#un + 1] = a.set .. ":" .. table.concat(a.missing, "") end end
check(#un == 2, "unlinked rows %s", table.concat(un, ","))
v.settings.online_calls = "off"
check(find(V.organiser_view(t, v, 0, {}).attention, function(a) return a.kind == "unlinked" end) == nil, "unlinked with off")

-- Pools have every set ready at once: each player in one call only.
local p = event_of("pools", 12, { pools = 2, pool_size = 6 })
v = venue(2)
v.settings.online_calls = "overflow"
V.assign(p, v, 0, all_online(v), owner_of(p))
local seen = {}
for _, x in ipairs(v.calls) do
    check(not seen[x.a] and not seen[x.b], "a player in two calls")
    seen[x.a], seen[x.b] = true, true
end
check(#v.calls == 6, "pools calls %d", #v.calls)
-- A second assign adds nothing.
check(#V.assign(p, v, 0, all_online(v), owner_of(p)) == 0, "second assign")

-- The cap.
t = event_of("single", 8)
v = venue(0)
v.settings.online_calls = "all"
V.assign(t, v, 0, {}, owner_of(t), { cap = 1 })
check(online_calls(v) == "W1-1", "cap 1 %s", online_calls(v))
refused("at most 1 online sets", V.manual_online_call(t, v, "W1-2", 0, { cap = 1 }))
v = venue(0)
v.settings.online_calls = "all"
V.assign(t, v, 0, {}, owner_of(t), { cap = 0 })
check(#v.calls == 0, "cap 0")
-- The cap is the server's: the other tournaments' calls count, asked
-- once, and only when a set could be called.
local asked = 0
local function others(n) return function() asked = asked + 1 return n end end
v = venue(0)
v.settings.online_calls = "all"
V.assign(t, v, 0, {}, owner_of(t), { cap = 3, elsewhere = others(1) })
check(#v.calls == 2 and asked == 1, "cap 3 with 1 elsewhere: %d calls, asked %d", #v.calls, asked)
refused("at most 3 online sets", V.manual_online_call(t, v, "W1-3", 0, { cap = 3, elsewhere = others(1) }))
check(V.manual_online_call(t, v, "W1-3", 0, { cap = 3, elsewhere = others(0) }) ~= nil, "manual call with room")
asked = 0
V.assign(t, v, 0, {}, owner_of(t), { cap = 64, elsewhere = others(0) })
V.assign(t, v, 0, {}, owner_of(t), { cap = 64, elsewhere = others(0) })
check(#v.calls == 4 and asked == 1, "asked with nothing to call: %d calls, asked %d", #v.calls, asked)
v = venue(0)
v.settings.online_calls = "all"
V.assign(t, v, 0, {}, owner_of(t), { cap = 2, elsewhere = others(5) })
check(#v.calls == 0, "past the cap elsewhere: %d calls", #v.calls)

-- Marked sets wait for the stream setup in overflow.
t = event_of("single", 8)
v = venue(1)
must(V.edit(v, "s1", { stream = true }))
v.marks["W1-4"] = true
v.settings.online_calls = "overflow"
V.assign(t, v, 0, {}, owner_of(t))
check(V.call_for_set(v, "W1-4") == nil and online_calls(v) == "W1-1,W1-2,W1-3", "marked %s", online_calls(v))

-- Manual online calls.
t = event_of("single", 8, nil, function(i) return i ~= 1 end)
v = venue(1)
local unlinked = find(t.sets, function(s) return s.status == "ready" and (s.a == "e1" or s.b == "e1") end)
refused("has no account linked", V.manual_online_call(t, v, unlinked.id, 0))
local s2 = find(t.sets, function(s) return s.status == "ready" and s.id ~= unlinked.id end)
local made, events = V.manual_online_call(t, v, s2.id, 7)
check(made and made.online and made.by == "organiser" and events[1].online, "manual %s", nk.json_encode(made))
refused("called already", V.manual_online_call(t, v, s2.id, 7))
refused("called online", V.manual_call(t, v, s2.id, "s1", 7))
refused("no set", V.manual_online_call(t, v, "W9-9", 7))
refused("not ready", V.manual_online_call(t, v, "W2-1", 7))
`)
}

// Reconcile and the timers of online calls: the reasons, late with the
// sides missing, and due for each action and each "not yet".
func TestTournamentVenueOnlineReconcileAndDue(t *testing.T) {
	h := tournamentVenueHarness(t)
	h.run(t, tournamentVenueOnlinePrelude)
	h.run(t, `
local t = event_of("single", 8)
local v = venue(0)
v.settings.online_calls = "all"
V.assign(t, v, 0, {}, owner_of(t))
check(#v.calls == 4, "calls")
local w1, w2, w3, w4 = core.find_set(t, "W1-1"), core.find_set(t, "W1-2"), core.find_set(t, "W1-3"), core.find_set(t, "W1-4")
-- W1-1: claims agree (players); W1-2: one claim confirmed by auto; W1-3:
-- the organiser's report; W1-4: claims disagree.
must(core.claim(t, "W1-1", w1.a, { winner = w1.a }, 1))
must(core.claim(t, "W1-1", w1.b, { winner = w1.a }, 2))
must(core.claim(t, "W1-2", w2.b, { winner = w2.b }, 3))
check(#V.reconcile(t, v, 4) == 2 and V.call_for_set(v, "W1-2") ~= nil, "one claim keeps the call")
must(core.confirm(t, "W1-2", "auto"))
must(core.report(t, "W1-3", { winner = "a" }))
must(core.claim(t, "W1-4", w4.a, { winner = w4.a }, 5))
must(core.claim(t, "W1-4", w4.b, { winner = w4.b }, 6))
local ev = V.reconcile(t, v, 10)
check(kinds(ev) == "ended:recorded,result,ended:organiser,result,ended:disputed,disputed", "events %s", kinds(ev))
check(v.ended["o:W1-2"].reason == "recorded" and v.ended["o:W1-3"].reason == "organiser"
    and v.ended["o:W1-4"].reason == "disputed" and v.ended["o:W1-1"] ~= nil, "ended %s", nk.json_encode(v.ended))
check(ev[1].online and ev[1].a == w2.a and ev[2].online and ev[2].by == "auto", "event fields %s", nk.json_encode(ev))
check(v.ended["o:W1-1"].reason == "recorded", "players' claims %s", nk.json_encode(v.ended["o:W1-1"]))
check(#v.calls == 0, "calls left %d", #v.calls)
check(v.recent[1].online and v.recent[1].setup == nil, "recent %s", nk.json_encode(v.recent[1]))
-- The ended reasons of online calls stay an hour.
V.reconcile(t, v, 10 + V.ENDED_ONLINE_SECONDS + 1)
check(next(v.ended) == nil, "old reasons kept %s", nk.json_encode(v.ended))

-- An undo: changed; an uncall: uncalled.
t = event_of("single", 4)
v = venue(0)
v.settings.online_calls = "all"
must(core.report(t, "W1-1", { winner = "a" }))
must(core.report(t, "W1-2", { winner = "a" }))
V.assign(t, v, 0, {}, owner_of(t))
check(online_calls(v) == "W2-1", "final %s", online_calls(v))
must(core.undo(t, "W1-2"))
check(kinds(V.reconcile(t, v, 0)) == "ended:changed" and v.ended["o:W2-1"].reason == "changed", "undo")
must(core.report(t, "W1-2", { winner = "b" }))
V.assign(t, v, 0, {}, owner_of(t))
ev = must(V.uncall(t, v, "W2-1", 5))
check(ev[1].reason == "uncalled" and ev[1].online and v.ended["o:W2-1"].reason == "uncalled" and v.holds["W2-1"], "uncall")

-- late: from since; a side missing; none when both are here.
t = event_of("single", 4, { auto_no_show = true })
v = venue(0)
v.settings.online_calls = "all"
v.settings.noshow_seconds = 60
V.assign(t, v, 100, {}, owner_of(t))
local c = V.call_for_set(v, "W1-1")
check(V.late(v, c, 159) == nil, "late early")
local late, gone = V.late(v, c, 170)
check(late == 10 and #gone == 2, "late %s %s", tostring(late), nk.json_encode(gone))
c.a_here = true
late, gone = V.late(v, c, 170)
check(late == 10 and #gone == 1 and gone[1] == "b", "one missing %s", nk.json_encode(gone))
c.b_here = true
check(V.late(v, c, 170) == nil, "both here")
V.back_to_called(c, 150, true)
check(c.attempts == 1 and not c.a_here and c.since == 150 and V.late(v, c, 170) == nil, "back to called")
check(V.late(v, c, 210) == 0, "late from since")

-- due: no_show only with auto_no_show and exactly one side here, late.
local function kinds_of(list)
    local out = {}
    for _, d in ipairs(list) do out[#out + 1] = d.kind .. ":" .. d.set .. (d.absent and (":" .. d.absent) or "") end
    table.sort(out)
    return table.concat(out, ",")
end
local d2 = V.call_for_set(v, "W1-2")
check(kinds_of(V.due(t, v, 170)) == "", "neither here: %s", kinds_of(V.due(t, v, 170)))
d2.b_here = true
check(kinds_of(V.due(t, v, 150)) == "", "not late yet")
check(kinds_of(V.due(t, v, 170)) == "no_show:W1-2:a", "no_show %s", kinds_of(V.due(t, v, 170)))
t.options.auto_no_show = false
check(kinds_of(V.due(t, v, 170)) == "late:W1-2:a", "auto_no_show off: %s", kinds_of(V.due(t, v, 170)))
d2.late_told = true
check(kinds_of(V.due(t, v, 170)) == "", "told once")
t.options.auto_no_show = true
d2.a_here = true
check(kinds_of(V.due(t, v, 170)) == "", "both here")

-- due: confirm once the window is over, a game played, the other silent.
local s2 = core.find_set(t, "W1-2")
d2.state, d2.session = "playing", "m1"
must(core.claim(t, "W1-2", s2.a, { winner = s2.a }, 200))
local alive = { m1 = true }
local opts = { session_alive = function(id) return alive[id] == true end }
check(kinds_of(V.due(t, v, 1000, opts)) == "", "no game played: %s", kinds_of(V.due(t, v, 1000, opts)))
d2.played = true
check(kinds_of(V.due(t, v, 379, opts)) == "", "before the window")
check(V.confirm_in(t, s2, d2, 300) == 80, "confirm_in %s", tostring(V.confirm_in(t, s2, d2, 300)))
check(kinds_of(V.due(t, v, 380, opts)) == "confirm:W1-2", "confirm %s", kinds_of(V.due(t, v, 380, opts)))
t.options.confirm_seconds = 0
check(kinds_of(V.due(t, v, 380, opts)) == "" and V.confirm_in(t, s2, d2, 380) == nil, "window off")
t.options.confirm_seconds = 180
-- The other side's claim (disagreeing): disputed, nothing due.
must(core.claim(t, "W1-2", s2.b, { winner = s2.b }, 210))
check(kinds_of(V.due(t, v, 1000, opts)) == "", "disputed")
-- A dead session: lost without a game, noresult with one; never with claims.
local d1 = V.call_for_set(v, "W1-1")
d1.state, d1.session = "playing", "m2"
alive.m2 = true
check(kinds_of(V.due(t, v, 100, opts)) == "", "alive")
check(kinds_of(V.due(t, v, 100, {})) == "", "no session check")
alive.m2 = nil
check(kinds_of(V.due(t, v, 100, opts)) == "lost:W1-1", "lost %s", kinds_of(V.due(t, v, 100, opts)))
d1.played = true
check(kinds_of(V.due(t, v, 100, opts)) == "noresult:W1-1", "noresult")
local o = V.organiser_view(t, v, 100, {}, opts)
check(find(o.attention, function(a) return a.kind == "noresult" and a.set == "W1-1" end), "noresult attention")
local s1 = core.find_set(t, "W1-1")
must(core.claim(t, "W1-1", s1.a, { winner = s1.a }, 100))
check(kinds_of(V.due(t, v, 100, opts)) == "", "claims: %s", kinds_of(V.due(t, v, 100, opts)))
`)
}

// Views of online calls: the peer's user id goes only to the call's two
// players; the board and others get none; the desk's rows and attention;
// conflicts; hidden opponents.
func TestTournamentVenueOnlineViews(t *testing.T) {
	h := tournamentVenueHarness(t)
	h.run(t, tournamentVenueOnlinePrelude)
	h.run(t, `
local t = event_of("single", 8, { best_of = 5 })
local v = venue(1)
v.settings.online_calls = "overflow"
V.assign(t, v, 0, all_online(v), owner_of(t))
local c = V.call_for_set(v, "W1-2")
check(c.online, "W1-2 online")
c.a_here, c.games = true, { 1, 0 }
local ua = core.find_entrant(t, c.a).user_id
local ub = core.find_entrant(t, c.b).user_id
local pa = V.player_view(t, v, c.a, false, 30)
check(pa.call.online and pa.call.side == "a" and pa.call.host and pa.call.peer == ub and pa.call.here.mine
    and not pa.call.here.theirs and pa.call.best_of == 5 and pa.call.setup == nil and pa.call.games[1] == 1,
    "a's call %s", nk.json_encode(pa.call))
local pb = V.player_view(t, v, c.b, false, 30)
check(pb.call.side == "b" and not pb.call.host and pb.call.peer == ua and pb.call.here.theirs, "b's call %s",
    nk.json_encode(pb.call))
-- Only the peer's user id, and only to them.
local ids = user_ids(pa)
check(#ids == 1 and ids[1] == "peer=" .. ub, "a sees %s", table.concat(ids, ","))
local other = V.call_for_set(v, "W1-3")
local po = V.player_view(t, v, other.a, false, 30)
check(po.call.peer ~= ua and po.call.peer ~= ub, "another player sees this call's ids")
-- A setup call's players get no peer.
local sc = V.call_for_set(v, "W1-1")
local ps = V.player_view(t, v, sc.a, false, 30)
check(not ps.call.online and ps.call.peer == nil and #user_ids(ps) == 0, "setup call %s", nk.json_encode(ps.call))
-- The board: no user ids, online rows, the live score.
local b = V.board_view(t, v, 30)
check(#user_ids(b) == 0, "board ids %s", table.concat(user_ids(b), ","))
local row = find(b.on_setups, function(r) return r.set == "W1-2" end)
check(row and row.setup.online and row.games[1] == 1 and b.on_setups[1].set == "W1-1", "board rows %s",
    nk.json_encode(b.on_setups))
-- The desk.
local o = V.organiser_view(t, v, 30, all_online(v), { present = { [c.a] = true } })
local oc = find(o.calls, function(r) return r.set == "W1-2" end)
check(oc.online and oc.here.a and not oc.here.b and oc.present.a and not oc.present.b and oc.attempts == 0
    and oc.played == false and oc.games[2] == 0 and oc.setup == nil, "desk row %s", nk.json_encode(oc))
check(find(o.attention, function(a) return a.kind == "offline" and a.set == "W1-2" end) == nil, "online call offline")
c.attempts = V.ATTEMPTS
o = V.organiser_view(t, v, 30, all_online(v))
check(find(o.attention, function(a) return a.kind == "noconnect" and a.set == "W1-2" end), "noconnect")

-- One claim: the players' claim panel and the desk's claimed row.
local s = core.find_set(t, "W1-2")
c.played = true
must(core.claim(t, "W1-2", s.b, { winner = s.b, scores = { 1, 3 } }, 40))
pa = V.player_view(t, v, c.a, false, 100)
check(pa.claim and pa.claim.mine == nil and pa.claim.theirs.winner == "b" and pa.claim.theirs.scores[2] == 3
    and pa.claim.confirm_in == 120, "claim panel %s", nk.json_encode(pa.claim))
pb = V.player_view(t, v, c.b, false, 100)
check(pb.claim.mine.winner == "b" and pb.claim.theirs == nil, "b's claim panel")
o = V.organiser_view(t, v, 100, all_online(v))
local cl = find(o.attention, function(a) return a.kind == "claimed" and a.set == "W1-2" end)
check(cl and cl.online and cl.confirm_in == 120 and cl.claims.b.winner == "b", "claimed %s", nk.json_encode(cl))

-- Conflicts: once per entrant and set gen, at most V.CONFLICTS, shown
-- until dismissed or the result changes.
must(core.confirm(t, "W1-2", "auto"))
V.reconcile(t, v, 200)
local row = { set = "W1-2", gen = s.done_gen, entrant = s.a, winner = "a", at = 210 }
check(V.add_conflict(v, row) and not V.add_conflict(v, row), "once")
o = V.organiser_view(t, v, 220, all_online(v))
local cf = find(o.attention, function(a) return a.kind == "conflict" end)
check(cf and cf.set == "W1-2" and cf.winner == "a" and cf.result.winner == "b" and cf.waited == 10, "conflict %s",
    nk.json_encode(cf))
v = stored_v(v)
check(#v.conflicts == 1, "stored conflicts")
check(must(V.dismiss_conflict(v, "W1-2")) == 1 and #v.conflicts == 0, "dismiss")
refused("no conflict", V.dismiss_conflict(v, "W1-2"))
for i = 1, V.CONFLICTS + 3 do
    V.add_conflict(v, { set = "W1-2", gen = s.done_gen, entrant = "x" .. i, winner = "a", at = i })
end
check(#v.conflicts == V.CONFLICTS and v.conflicts[1].entrant == "x4", "cap %d", #v.conflicts)
must(core.undo(t, "W1-2"))
V.reconcile(t, v, 300)
check(#v.conflicts == 0, "conflicts of an undone result kept")

-- Hidden opponents: the player's next set and the board's up next.
local r = event_of("single", 8, { redraw = true, seed = 3 })
for _ = 1, 4 do
    local x = find(r.sets, function(y) return y.status == "ready" end)
    must(core.report(r, x.id, { winner = x.a }))
end
local rv = venue(0)
local nx = find(r.sets, function(y) return y.status == "ready" end)
local pv = V.player_view(r, rv, nx.a, false, 0)
check(pv.next and pv.next.set == nx.id and pv.next.hidden and pv.next.opponent == nil, "next %s", nk.json_encode(pv.next))
local bv = V.board_view(r, rv, 0)
check(bv.up_next[1].hidden and bv.up_next[1].a == nil, "up next %s", nk.json_encode(bv.up_next[1]))
-- Once called, the call shows the opponent.
rv.settings.online_calls = "all"
V.assign(r, rv, 0, {}, owner_of(r))
pv = V.player_view(r, rv, nx.a, false, 0)
check(pv.call and pv.call.opponent and pv.call.opponent.name ~= nil, "called %s", nk.json_encode(pv.call))
`)
}
