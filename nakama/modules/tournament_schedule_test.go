package ikemenmodules

// Phase 4's start times and check-in window over the stand-in Nakama
// (tournament_rpc_test.go's harness): starts_at, starts_in and
// checkin_minutes in create and update (and their checks), the view's
// starts_in, can_delete, features and now, the window that shows open with
// no write and opens for real on the next write (a player's checkin, a
// start, a floor poll), the list's rows and upcoming filter, and that the
// 49cf9e8d game's payloads still make unscheduled events.

import "testing"

const tournamentSchedulePrelude = `
ENV.IKEMEN_TOURNAMENT_POLLS_PER_MINUTE = "0"
-- The server's now (now_ms of the harness), in seconds: a whole minute.
N = math.floor(now_ms / 1000)
BASE_MS = now_ms

function stored(id) return store["ikemen_tournament/" .. id .. "/"] end

function row_of(list, id)
    for _, r in ipairs(list.tournaments) do if r.id == id then return r end end
end

-- Entrants Bob, Carol and Dan, linked to bob, carol and dan.
function linked3()
    return { { name = "Bob", user_id = "bob" }, { name = "Carol", user_id = "carol" }, { name = "Dan", user_id = "dan" } }
end
`

func tournamentScheduleHarness(t *testing.T) *luaHarness {
	h := tournamentRPCHarness(t)
	h.run(t, tournamentSchedulePrelude)
	return h
}

// starts_at, starts_in and checkin_minutes: their ranges, clearing, the
// state they need, and that the options never change with them.
func TestTournamentScheduleValidation(t *testing.T) {
	h := tournamentScheduleHarness(t)
	h.run(t, `
local v = ok("alice", "create", { name = "Cup", options = { best_of = 3, signup = "open" } })
local id = v.id
local options = nk.json_encode(stored(id).value.options)
check(v.starts_at == nil and v.starts_in == nil and v.checkin_minutes == 0, "unscheduled %s", nk.json_encode(v))

denied(3, "starts_at is in the past: it must be within the next 90 days", "alice", "update", { id = id, starts_at = N - 120 })
denied(3, "starts_at must be within the next 90 days", "alice", "update", { id = id, starts_at = N + 90 * 86400 + 60 })
denied(3, "whole seconds", "alice", "update", { id = id, starts_at = N + 3600.5 })
denied(3, "whole seconds", "alice", "update", { id = id, starts_at = "tomorrow" })
check(stored(id).value.starts_at == nil, "a refusal was written")
-- A minute of slack for the caller's clock; up to the 90th day.
v = ok("alice", "update", { id = id, starts_at = N - 30 })
check(v.starts_at == N - 30 and v.starts_in == -30, "slack %s %s", tostring(v.starts_at), tostring(v.starts_in))
v = ok("alice", "update", { id = id, starts_at = N + 90 * 86400 })
check(v.starts_at == N + 90 * 86400, "the 90th day")
ENV.IKEMEN_TOURNAMENT_SCHEDULE_DAYS = "366"
v = ok("alice", "update", { id = id, starts_at = N + 300 * 86400 })
check(v.starts_at == N + 300 * 86400 and v.features.schedule_days == 366, "366 days")
ENV.IKEMEN_TOURNAMENT_SCHEDULE_DAYS = nil
-- The time it has may be sent back as it is (a schedule form's save).
v = ok("alice", "update", { id = id, starts_at = N + 300 * 86400, checkin_minutes = 15 })
check(v.checkin_minutes == 15 and v.features.schedule_days == 90, "sent back")

-- starts_in: seconds from the server's now, rounded to the minute.
v = ok("alice", "update", { id = id, starts_in = 3620 })
check(v.starts_at == N + 3600 and stored(id).value.starts_at == N + 3600, "starts_in 3620 %s", tostring(v.starts_at))
v = ok("alice", "update", { id = id, starts_in = 3640 })
check(v.starts_at == N + 3660 and v.starts_in == 3660, "starts_in 3640 %s", tostring(v.starts_at))
denied(3, "not both", "alice", "update", { id = id, starts_at = N + 600, starts_in = 600 })
denied(3, "starts_in must be whole seconds", "alice", "update", { id = id, starts_in = 1.5 })
denied(3, "starts_at must be within the next 90 days", "alice", "update", { id = id, starts_in = 91 * 86400 })

-- The window: 0 to 240 minutes, and only with a start time.
denied(3, "checkin_minutes must be a whole number from 0 to 240", "alice", "update", { id = id, checkin_minutes = 241 })
v = ok("alice", "update", { id = id, checkin_minutes = 240 })
check(v.checkin_minutes == 240, "240 minutes")
-- 0 takes the start time off, and its window; so does false.
v = ok("alice", "update", { id = id, starts_at = 0 })
check(v.starts_at == nil and v.starts_in == nil and v.checkin_minutes == 0, "cleared %s", nk.json_encode(v))
check(stored(id).value.starts_at == nil, "stored cleared")
denied(3, "checkin_minutes needs a start time", "alice", "update", { id = id, checkin_minutes = 30 })
v = ok("alice", "update", { id = id, starts_in = 7200, checkin_minutes = 30 })
v = ok("alice", "update", { id = id, starts_at = false })
check(v.starts_at == nil and v.checkin_minutes == 0, "false cleared")
-- JSON null is no change.
v = ok("alice", "update", { id = id, starts_in = 7200 })
v = ok("alice", "update", '{"id":"' .. id .. '","starts_at":null,"name":"Renamed"}')
check(v.starts_at == N + 7200 and v.name == "Renamed", "null changed the start time")
-- Only organisers.
denied(7, "organisers", "bob", "update", { id = id, starts_at = N + 600 })
check(nk.json_encode(stored(id).value.options) == options, "options changed %s", nk.json_encode(stored(id).value.options))

-- create takes them as update does.
denied(3, "starts_at is in the past", "alice", "create", { name = "Past", starts_at = N - 120 })
denied(3, "checkin_minutes needs a start time", "alice", "create", { name = "Window", checkin_minutes = 30 })
v = ok("alice", "create", { name = "Later", starts_in = 86400, checkin_minutes = 60, options = { best_of = 5 } })
check(v.starts_at == N + 86400 and v.checkin_minutes == 60 and v.options.best_of == 5, "create %s", nk.json_encode(v))

-- Once it has started: code 9, for the window too.
local r = ok("carol", "create", { name = "Running", entrants = { { name = "A" }, { name = "B" } }, starts_in = 600 }).id
ok("carol", "start", { id = r })
denied(9, "the start time can change only before the tournament starts", "carol", "update", { id = r, starts_at = N + 900 })
denied(9, "the start time can change only before the tournament starts", "carol", "update", { id = r, checkin_minutes = 0 })
denied(9, "the start time can change only before the tournament starts", "carol", "update", { id = r, starts_at = 0 })
check(stored(r).value.starts_at == N + 600, "the start time stays after the start")
`)
}

// The view's new fields: starts_at, starts_in (from the server's clock),
// checkin_minutes, features, now and can_delete (the creator and the
// http_key; not an admin).
func TestTournamentScheduleViewFields(t *testing.T) {
	h := tournamentScheduleHarness(t)
	h.run(t, `
local v = ok("alice", "create", { name = "Cup", admins = { "adam" }, starts_in = 7200, checkin_minutes = 30 })
check(v.starts_at == N + 7200 and v.starts_in == 7200 and v.checkin_minutes == 30 and v.now == N, "create %s",
    nk.json_encode(v))
check(v.features.schedule == true and v.features.running == 1 and v.features.schedule_days == 90, "features %s",
    nk.json_encode(v.features))
check(v.can_delete == true, "the creator can delete")
now_ms = now_ms + 600 * 1000
local g = ok("bob", "get", { id = v.id })
check(g.starts_at == N + 7200 and g.starts_in == 6600 and g.now == N + 600 and g.checkin_minutes == 30, "get %s %s",
    tostring(g.starts_in), tostring(g.now))
check(g.can_delete == false and g.organiser == false, "a player")
g = ok("adam", "get", { id = v.id })
check(g.can_delete == false and g.organiser == true, "an admin cannot delete")
g = ok("", "get", { id = v.id })
check(g.can_delete == true, "the http_key can delete")
ENV.IKEMEN_TOURNAMENT_RUNNING = "0"
check(ok("bob", "get", { id = v.id }).features.running == 0, "features.running follows the setting")
ENV.IKEMEN_TOURNAMENT_RUNNING = nil
-- Past the start time, starts_in goes negative; nothing starts.
now_ms = BASE_MS + 7300 * 1000
g = ok("bob", "get", { id = v.id })
check(g.starts_in == -100 and g.state == "open", "late %s %s", tostring(g.starts_in), g.state)
-- An unscheduled event has none of them but features, now and can_delete.
g = ok("alice", "get", { id = ok("alice", "create", { name = "Plain" }).id })
check(g.starts_at == nil and g.starts_in == nil and g.checkin_minutes == 0 and g.features.schedule and g.now ~= nil
    and g.can_delete, "plain %s", nk.json_encode(g))
`)
}

// The check-in window: closed until checkin_minutes before the start
// time; from then on reads show it open with no write (and get's since
// moves once), and the next write opens it for real: a 49cf9e8d player's
// checkin, a floor poll. The organisers' close stands, and a new start
// time arms it again.
func TestTournamentScheduleWindow(t *testing.T) {
	h := tournamentScheduleHarness(t)
	h.run(t, `
local T0 = N + 3600
local id = ok("alice", "create", { name = "Cup", entrants = linked3(), starts_at = T0, checkin_minutes = 30 }).id
now_ms = BASE_MS + 29 * 60 * 1000
local g = ok("bob", "get", { id = id })
check(g.checkin.open == false and g.checkin.used == false, "open at 29 minutes")
denied(9, "Check-in is not open", "bob", "checkin", { id = id })
local since = g.since
now_ms = BASE_MS + 31 * 60 * 1000
local version = stored(id).version
g = ok("bob", "get", { id = id, since = since })
check(g.unchanged == nil and g.checkin.open == true and g.checkin.used == true, "closed at 31 minutes %s",
    nk.json_encode(g.checkin))
check(g.since == since .. "/w", "since %s after %s", tostring(g.since), since)
check(ok("bob", "get", { id = id, since = g.since }).unchanged == true, "since moved again")
check(stored(id).version == version and stored(id).value.checkin.open == false, "a read wrote the window")
-- A 49cf9e8d game's checkin: the write opens the window, then checks in.
local v = ok("bob", "checkin", { id = id })
local c = stored(id).value.checkin
check(c.open == true and c.used == true and c.auto_at == T0, "materialized %s", nk.json_encode(c))
check(entrant_of(v, "Bob").checked_in == true, "bob checked in")
g = ok("bob", "get", { id = id, since = g.since })
check(g.unchanged == nil and g.since:sub(-2) ~= "/w", "since after the write %s", tostring(g.since))

-- The organisers' close stands, poll after poll and write after write.
ok("alice", "update", { id = id, checkin = "close" })
for i = 1, 3 do
    now_ms = now_ms + 60 * 1000
    check(ok("carol", "get", { id = id }).checkin.open == false, "close did not stand (poll %d)", i)
    ok("alice", "floor", { id = id })
end
denied(9, "Check-in is not open", "carol", "checkin", { id = id })
check(stored(id).value.checkin.open == false, "a write opened it again")

-- A new start time arms it again; the organiser desk's poll opens it.
ok("alice", "update", { id = id, starts_at = T0 + 3600 })
check(ok("carol", "get", { id = id }).checkin.open == false, "open before the new window")
now_ms = (T0 + 3600 - 30 * 60) * 1000
check(ok("carol", "get", { id = id }).checkin.open == true, "the new window is not open")
version = stored(id).version
local f = ok("alice", "floor", { id = id })
c = stored(id).value.checkin
check(stored(id).version ~= version and c.open == true and c.auto_at == T0 + 3600, "floor %s", nk.json_encode(c))
check(ok("carol", "checkin", { id = id }) ~= nil, "carol's check-in")
-- off after the window: it stays off.
ok("alice", "update", { id = id, checkin = "off" })
now_ms = now_ms + 60 * 1000
ok("dan", "floor", { id = id })
g = ok("dan", "get", { id = id })
check(g.checkin.open == false and g.checkin.used == false and stored(id).value.checkin.used == false, "off %s",
    nk.json_encode(g.checkin))
`)
}

// A start in the window: it opened check-in, so who did not check in is
// left out, as with an organiser's check-in, and fewer than 2 checked-in
// entrants refuse the start (code 3, as there).
func TestTournamentScheduleWindowAtStart(t *testing.T) {
	h := tournamentScheduleHarness(t)
	h.run(t, `
local id = ok("alice", "create", { name = "Cup", entrants = linked3(), starts_in = 3600, checkin_minutes = 30 }).id
now_ms = BASE_MS + 31 * 60 * 1000
ok("bob", "checkin", { id = id })
local version = stored(id).version
denied(3, "at least 2 entrants", "alice", "start", { id = id })
check(stored(id).version == version and stored(id).value.state == "open", "a refused start wrote")
ok("carol", "checkin", { id = id })
local v = ok("alice", "start", { id = id })
check(v.state == "running" and entrant_of(v, "Dan").dropped == true and entrant_of(v, "Dan").absent == true
    and not entrant_of(v, "Bob").dropped and not entrant_of(v, "Carol").dropped, "start %s", nk.json_encode(v.entrants))
check(v.checkin.open == false and v.starts_at == N + 3600, "after the start %s", nk.json_encode(v.checkin))

-- Started before the window: no check-in, nobody left out.
local early = ok("alice", "create", { name = "Early", entrants = linked3(), starts_in = 7200, checkin_minutes = 30 }).id
ok("alice", "report", { id = id, set = v.sets[1].id, winner = "a" })
v = ok("alice", "start", { id = early })
check(v.state == "running" and v.checkin.used == false and not entrant_of(v, "Dan").dropped, "early start")
`)
}

// An organiser's update that moves or takes off the start time while the
// window is due (and nobody has written it open yet) does not latch it
// open: a postpone arms the window for the new time, taking the start
// time off leaves check-in off (so START keeps everyone), and a move that
// is still in its window opens it for the new time. An organiser's own
// checkin in the same call still stands.
func TestTournamentScheduleWindowRearm(t *testing.T) {
	h := tournamentScheduleHarness(t)
	h.run(t, `
local T0 = N + 3600
local a = ok("alice", "create", { name = "Postponed", entrants = linked3(), starts_at = T0, checkin_minutes = 30 }).id
local b = ok("alice", "create", { name = "Cleared", entrants = linked3(), starts_at = T0, checkin_minutes = 30 }).id
local c = ok("alice", "create", { name = "Nudged", entrants = linked3(), starts_at = T0, checkin_minutes = 30 }).id
local d = ok("alice", "create", { name = "Reopened", entrants = linked3(), starts_at = T0, checkin_minutes = 30 }).id
now_ms = BASE_MS + 31 * 60 * 1000

-- Postponed a day: check-in stays closed and unused, and the window opens
-- again 30 minutes before the new time.
local v = ok("alice", "update", { id = a, starts_at = T0 + 86400 })
local s = stored(a).value.checkin
check(v.checkin.open == false and v.checkin.used == false and s.open == false and s.used == false
    and s.auto_at == nil, "postponed %s", nk.json_encode(s))
now_ms = (T0 + 86400 - 29 * 60) * 1000
check(ok("bob", "get", { id = a }).checkin.open == true, "the new window did not open")
ok("bob", "checkin", { id = a })
check(stored(a).value.checkin.auto_at == T0 + 86400, "auto_at %s", nk.json_encode(stored(a).value.checkin))
now_ms = BASE_MS + 31 * 60 * 1000

-- Start time taken off: check-in off, and START keeps all three.
v = ok("alice", "update", { id = b, starts_at = 0 })
s = stored(b).value.checkin
check(v.starts_at == nil and s.open == false and s.used == false, "cleared %s", nk.json_encode(s))
v = ok("alice", "start", { id = b })
check(v.state == "running" and not entrant_of(v, "Bob").dropped and not entrant_of(v, "Carol").dropped
    and not entrant_of(v, "Dan").dropped, "start after clearing %s", nk.json_encode(v.entrants))

-- Moved 5 minutes earlier, still in its window: open for the new time.
v = ok("alice", "update", { id = c, starts_at = T0 - 300 })
s = stored(c).value.checkin
check(s.open == true and s.used == true and s.auto_at == T0 - 300, "nudged %s", nk.json_encode(s))

-- Postponed with an organiser's checkin = open in the same call: it stands.
v = ok("alice", "update", { id = d, starts_at = T0 + 86400, checkin = "open" })
s = stored(d).value.checkin
check(s.open == true and s.used == true, "reopened %s", nk.json_encode(s))
`)
}

// The list's rows: starts_at, starts_in and checkin (an organiser's open
// check-in, and a window that is due, with no write), the upcoming filter,
// features and now, and index rows from before the schedule.
func TestTournamentScheduleList(t *testing.T) {
	h := tournamentScheduleHarness(t)
	h.run(t, `
local a = ok("alice", "create", { name = "Scheduled", starts_in = 7200, checkin_minutes = 30 }).id
local b = ok("bob", "create", { name = "Plain" }).id
local c = ok("bob", "create", { name = "Manual" }).id
ok("bob", "update", { id = c, checkin = "open" })
local d = ok("carol", "create", { name = "Running", entrants = { { name = "A" }, { name = "B" } } }).id
ok("carol", "start", { id = d })
local e = ok("dan", "create", { name = "Finished", entrants = { { name = "A" }, { name = "B" } } }).id
local ev = ok("dan", "start", { id = e })
ok("dan", "report", { id = e, set = ev.sets[1].id, winner = "a" })
-- An index row written before the schedule (no new fields).
store["ikemen_tournament_index/0-old/"] = { version = "1", value = { id = "0-old", name = "Old", game = "", format = "single",
    state = "open", creator = "erin", admins = {}, entrants = 0, created = N - 86400, updated = N - 86400, members = {} } }

local list = ok("zed", "list", { limit = 100 })
check(list.now == N and list.features.schedule == true and list.features.running == 1 and list.features.schedule_days == 90,
    "answer %s %s", tostring(list.now), nk.json_encode(list.features))
check(#list.tournaments == 6, "rows %d", #list.tournaments)
local ra = row_of(list, a)
check(ra.starts_at == N + 7200 and ra.starts_in == 7200 and ra.checkin == false, "scheduled row %s", nk.json_encode(ra))
local rb = row_of(list, b)
check(rb.starts_at == nil and rb.starts_in == nil and rb.checkin == false, "plain row %s", nk.json_encode(rb))
check(row_of(list, c).checkin == true, "a manual check-in does not show")
check(row_of(list, d).checkin == false and row_of(list, e).state == "finished", "running and finished rows")
local old = row_of(list, "0-old")
check(old ~= nil and old.name == "Old" and old.starts_at == nil and old.checkin == false, "old row %s", nk.json_encode(old))

-- In the window: the row shows check-in, with nothing written.
now_ms = BASE_MS + 91 * 60 * 1000
local version = stored(a).version
ra = row_of(ok("zed", "list", { limit = 100 }), a)
check(ra.checkin == true and ra.starts_in == 7200 - 91 * 60, "window row %s", nk.json_encode(ra))
check(stored(a).version == version, "the list wrote")
-- Opened for real: the index row says so.
ok("alice", "floor", { id = a })
check(store["ikemen_tournament_index/" .. a .. "/"].value.checkin_open == true, "index checkin_open")
check(row_of(ok("zed", "list", { limit = 100 }), a).checkin == true, "the row after the write")

-- upcoming: the open and running ones.
local up = ok("zed", "list", { limit = 100, upcoming = true })
check(#up.tournaments == 5 and row_of(up, e) == nil and row_of(up, d) ~= nil and row_of(up, "0-old") ~= nil,
    "upcoming %d", #up.tournaments)
check(#ok("zed", "list", { limit = 100, upcoming = true, state = "finished" }).tournaments == 0, "upcoming finished")
check(#ok("zed", "list", { limit = 100, upcoming = true, state = "open" }).tournaments == 4, "upcoming open")
local mine = ok("bob", "list", { limit = 100, upcoming = true, mine = true })
check(#mine.tournaments == 2 and row_of(mine, b) and row_of(mine, c), "upcoming mine %d", #mine.tournaments)
`)
}

// The 49cf9e8d game's payloads (src/tournament_organiser_test.go): its
// create and updates work as before and make an unscheduled event.
func TestTournamentScheduleOldPayloads(t *testing.T) {
	h := tournamentScheduleHarness(t)
	h.run(t, `
local v = ok("alice", "create", { name = "FRIDAY", format = "single", options = { signup = "open" } })
local id = v.id
check(v.starts_at == nil and v.checkin_minutes == 0 and stored(id).value.starts_at == nil, "create %s", nk.json_encode(v))
ok("bob", "join", { id = id, name = "Bob" })
ok("carol", "join", { id = id, name = "Carol" })
v = ok("alice", "update", { id = id, checkin = "open" })
check(v.checkin.open == true and v.starts_at == nil, "check-in window")
v = ok("alice", "update", { id = id, rules = { rounds = 3 }, format = "double", options = { best_of = 3 } })
check(v.format == "double" and v.rules.rounds == 3 and v.options.best_of == 3 and v.starts_at == nil, "save")
ok("bob", "checkin", { id = id })
ok("carol", "checkin", { id = id })
local list = ok("bob", "list", { state = "all", limit = 100, mine = true })
check(#list.tournaments == 1 and list.tournaments[1].checkin == true and list.tournaments[1].starts_at == nil, "list")
v = ok("alice", "start", { id = id })
check(v.state == "running", "start")
`)
}

// IKEMEN_TOURNAMENT_PER_ORGANISER (10 by default) counts scheduled and
// running tournaments alike.
func TestTournamentSchedulePerOrganiser(t *testing.T) {
	h := tournamentScheduleHarness(t)
	h.run(t, `
local r = ok("alice", "create", { name = "Now", entrants = { { name = "A" }, { name = "B" } } }).id
local v = ok("alice", "start", { id = r })
for i = 1, 9 do
    ok("alice", "create", { name = "Week " .. i, starts_in = i * 7 * 86400 })
end
denied(8, "You have 10 tournaments scheduled or running", "alice", "create", { name = "Eleventh", starts_in = 600 })
ok("alice", "report", { id = r, set = v.sets[1].id, winner = "a" })
ok("alice", "create", { name = "Eleventh", starts_in = 600 })
`)
}
