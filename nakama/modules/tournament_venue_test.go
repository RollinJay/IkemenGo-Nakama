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
