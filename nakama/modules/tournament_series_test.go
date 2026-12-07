package ikemenmodules

// Phase 4's series over the stand-in Nakama (tournament_rpc_test.go's
// harness, with tournament_running_test.go's helpers): series_save (its
// checks and caps), series_delete, series_get and series_list; linking a
// tournament only through its own create or update, by someone who
// organises both; the placement snapshot written with a linked finish;
// the standings worked out on read (and never with a user id); undo and
// delete; and that no rating or ranked record is ever written.

import "testing"

const tournamentSeriesPrelude = `
ENV.IKEMEN_TOURNAMENT_POLLS_PER_MINUTE = "0"

-- raw runs an RPC and gives its JSON text (to check how lists encode).
function raw(user, id, payload)
    local fn = rpcs["ikemen_tournament_" .. id]
    local out, msg, code = try(fn, { user_id = user, env = ENV }, nk.json_encode(payload or {}))
    check(out ~= nil, "%s: %s (%s)", id, tostring(msg), tostring(code))
    return out
end

function series_rec(sid) local o = store["ikemen_tournament_series/" .. sid .. "/"]; return o and o.value end
function places_rec(tid) local o = store["ikemen_tournament_places/" .. tid .. "/"]; return o and o.value end
function series_owner(key) local o = store["ikemen_tournament_owners/" .. key .. "/"]; return o and o.value end

-- The write batches that went through (each a list of writes).
batches = {}
local write_batch = nk.storage_write
nk.storage_write = function(writes)
    local result = write_batch(writes)
    batches[#batches + 1] = writes
    return result
end

-- The last batch with a write of collection/key, or nil.
function batch_with(collection, key)
    for i = #batches, 1, -1 do
        for _, w in ipairs(batches[i]) do
            if w.collection == collection and w.key == key then return batches[i] end
        end
    end
end

-- in_batch: the write of collection/key in batch b, or nil.
function in_batch(b, collection, key)
    for _, w in ipairs(b or {}) do
        if w.collection == collection and w.key == key then return w end
    end
end

-- play_out reports every ready set as the http_key (a wins) until id is
-- finished.
function play_out(id)
    for _ = 1, 64 do
        local v = ok("", "get", { id = id })
        if v.state == "finished" then return v end
        for _, s in ipairs(v.sets) do
            if s.status == "ready" then ok("", "report", { id = id, set = s.id, winner = "a" }) end
        end
    end
    error("did not finish " .. id)
end

-- event: user's tournament of the entrants (a list of {name, user_id}).
function event(user, name, entrants, extra)
    local data = { name = name, entrants = entrants }
    for k, x in pairs(extra or {}) do data[k] = x end
    return ok(user, "create", data).id
end

function four()
    return { { name = "Bob", user_id = "uid-bob" }, { name = "Carol", user_id = "uid-carol" },
        { name = " Dan " }, { name = "Eve", user_id = "uid-eve" } }
end

function row_named(standings, name)
    for _, r in ipairs(standings) do if r.name == name then return r end end
end
`

func tournamentSeriesHarness(t *testing.T) *luaHarness {
	h := tournamentRunningHarness(t)
	h.run(t, tournamentSeriesPrelude)
	return h
}

// series_save: create and change a series, its checks, its caps (the
// http_key has no per-account cap), list mode and unknown fields.
func TestTournamentSeriesSaveAndCaps(t *testing.T) {
	h := tournamentSeriesHarness(t)
	h.run(t, `
local text = raw("alice", "series_save", { name = "Spring Series" })
check(text:find('"events":[]', 1, true) and text:find('"standings":[]', 1, true), "empty lists %s", text)
local v = nk.json_decode(text)
local sid = v.id
check(v.name == "Spring Series" and v.organiser and v.can_delete and v.count_best == 0 and #v.admins == 0
    and v.features.series == true and v.now ~= nil and v.since ~= nil, "new series %s", text)
check(#v.points_table == 14 and v.points_table[1].place == 1 and v.points_table[1].points == 100
    and v.points_table[14].place == 97 and v.points_table[14].points == 1, "default table")
local rec = series_rec(sid)
check(rec.creator == "alice" and rec.v == 1 and rec.seq == 1 and #rec.events == 0, "record %s", nk.json_encode(rec))
check(series_owner("series:alice").ids[1] == sid and series_owner("series:alice").seq == 1, "alice's series owners")
check(series_owner("series:server").ids[1] == sid, "the server's series owners")
-- The default table is a copy: changing an answer never changes it.
check(#require("ikemen_tournament_core").SERIES_POINTS == 14, "the shared table")

-- Rename, points and count_best; seq moves on every write.
v = ok("alice", "series_save", { id = sid, name = "Summer Series",
    points_table = { { place = 1, points = 10 }, { place = 2, points = 7 }, { place = 3, points = 5 },
        { place = 5, points = 3 }, { place = 9, points = 1 } }, count_best = 2 })
check(v.name == "Summer Series" and #v.points_table == 5 and v.count_best == 2 and series_rec(sid).seq == 2, "changed")
-- Bad tables and values are refused, and nothing is written.
local before = store["ikemen_tournament_series/" .. sid .. "/"].version
denied(3, "points_table row 2 place must be after row 1 place", "alice", "series_save",
    { id = sid, points_table = { { place = 1, points = 5 }, { place = 1, points = 3 } } })
local rows33 = {}
for i = 1, 33 do rows33[i] = { place = i, points = 1 } end
denied(3, "points_table must be a list of 1 to 32 rows", "alice", "series_save", { id = sid, points_table = rows33 })
denied(3, "points_table row 1 points must be a whole number from 0 to 10000", "alice", "series_save",
    { id = sid, points_table = { { place = 1, points = -1 } } })
denied(3, "points_table row 1 points must be a whole number from 0 to 10000", "alice", "series_save",
    { id = sid, points_table = { { place = 1, points = 10001 } } })
denied(3, "count_best must be a whole number from 0 to 64", "alice", "series_save", { id = sid, count_best = 65 })
denied(3, "count_best must be a whole number from 0 to 64", "alice", "series_save", { id = sid, count_best = "2" })
denied(3, "name is empty", "alice", "series_save", { id = sid, name = "  " })
denied(3, "name has more than 32 characters", "alice", "series_save", { id = sid, name = string.rep("x", 33) })
denied(3, "unknown field region", "alice", "series_save", { id = sid, region = "eu" })
denied(3, "remove must be a list of at most 8 tournament ids", "alice", "series_save",
    { id = sid, remove = { "a", "b", "c", "d", "e", "f", "g", "h", "i" } })
check(store["ikemen_tournament_series/" .. sid .. "/"].version == before, "a refusal was written")
denied(3, "name is missing", "alice", "series_save", {})
denied(5, "No such series", "alice", "series_save", { id = "nope", name = "X" })

-- Only organisers change it; only the creator changes the admins.
denied(7, "Only the organisers of the series can do that", "bob", "series_save", { id = sid, name = "Mine" })
ok("alice", "series_save", { id = sid, admins = { "bob", "bob", "alice" } })
check(#series_rec(sid).admins == 1 and series_rec(sid).admins[1] == "bob", "admins %s",
    nk.json_encode(series_rec(sid).admins))
v = ok("bob", "series_save", { id = sid, name = "Bob Renamed" })
check(v.name == "Bob Renamed" and v.organiser and not v.can_delete and #v.admins == 1, "admin's save")
denied(7, "Only the creator of the series can change its admins", "bob", "series_save", { id = sid, admins = {} })
check(ok("carol", "series_get", { id = sid }).admins == nil, "a player sees the admins")
local admins17 = {}
for i = 1, 17 do admins17[i] = "a" .. i end
denied(3, "a series has at most 16 admins", "alice", "series_save", { id = sid, admins = admins17 })

-- The caps: per account (not for the http_key), then the server's.
ENV.IKEMEN_TOURNAMENT_SERIES_PER_ORGANISER = "1"
denied(8, "You have 1 series, the most this server allows", "alice", "series_save", { name = "Second" })
local s1 = ok("", "series_save", { name = "Server One" }).id
local s2 = ok("", "series_save", { name = "Server Two" }).id
check(series_rec(s1).creator == "" and series_owner("series:") == nil, "the http_key's series")
check(#series_owner("series:server").ids == 3, "server owners %s", nk.json_encode(series_owner("series:server")))
ENV.IKEMEN_TOURNAMENT_SERIES_PER_ORGANISER = nil
ENV.IKEMEN_TOURNAMENT_SERIES_MAX = "3"
denied(8, "This server has 3 series, the most it allows", "bob", "series_save", { name = "Bobs" })
denied(8, "This server has 3 series, the most it allows", "", "series_save", { name = "More" })
-- A deleted series frees its place.
ok("", "series_delete", { id = s2 })
local s3 = ok("bob", "series_save", { name = "Bobs" }).id
check(#series_owner("series:server").ids == 3 and not has(series_owner("series:server").ids, s2), "forgotten")
-- A series that is gone while the owners still list it (a cleanup that
-- failed) does not count either: the create prunes it.
store["ikemen_tournament_series/" .. s1 .. "/"] = nil
check(has(series_owner("series:server").ids, s1), "s1 listed")
local s4 = ok("", "series_save", { name = "After prune" }).id
check(not has(series_owner("series:server").ids, s1) and has(series_owner("series:server").ids, s4), "pruned")
denied(8, "This server has 3 series, the most it allows", "", "series_save", { name = "More" })
ENV.IKEMEN_TOURNAMENT_SERIES_MAX = "0"
ENV.IKEMEN_TOURNAMENT_SERIES_PER_ORGANISER = "0"
for i = 1, 12 do ok("alice", "series_save", { name = "Many " .. i }) end
ENV.IKEMEN_TOURNAMENT_SERIES_MAX = nil
ENV.IKEMEN_TOURNAMENT_SERIES_PER_ORGANISER = nil
-- The default per-account cap is 10.
denied(8, "You have 13 series", "alice", "series_save", { name = "Too many" })

-- list mode: only the listed organisers (and the http_key) create series.
ENV.IKEMEN_TOURNAMENT = "list"
ENV.IKEMEN_TOURNAMENT_ORGANISERS = "carol"
denied(7, "Only the server organisers can create series on this server", "dave", "series_save", { name = "D" })
ok("carol", "series_save", { name = "C" })
-- A player who organises a series still changes it in list mode.
ok("bob", "series_save", { id = s3, name = "Bobs Two" })

-- series_delete: the creator or the http_key.
ENV.IKEMEN_TOURNAMENT = nil
denied(7, "Only the creator of the series can delete it", "bob", "series_delete", { id = sid })
denied(3, "unknown field name", "alice", "series_delete", { id = sid, name = "x" })
check(ok("alice", "series_delete", { id = sid }).deleted == sid and series_rec(sid) == nil, "deleted")
check(not has(series_owner("series:alice").ids, sid) and not has(series_owner("series:server").ids, sid),
    "the owners still list the deleted series")
denied(5, "No such series", "alice", "series_get", { id = sid })
`)
}

// Linking needs both sides; leaving needs either; a move rewrites both
// series in the tournament's write; a full series refuses; create links
// in its own write.
func TestTournamentSeriesLink(t *testing.T) {
	h := tournamentSeriesHarness(t)
	h.run(t, `
local s1 = ok("alice", "series_save", { name = "Alice Series", admins = { "dave" } }).id
local s2 = ok("bob", "series_save", { name = "Bob Series" }).id
local a = event("alice", "A", nil, { admins = { "erin" } })
local b = event("bob", "B")

-- A series admin cannot link someone else's event; an event admin cannot
-- link it to someone else's series.
denied(7, "Only the tournament's organisers can do that", "dave", "update", { id = b, series = s1 })
denied(7, "Only the organisers of the series can do that", "erin", "update", { id = a, series = s2 })
denied(5, "No such series", "alice", "update", { id = a, series = "nope" })
denied(3, "series must be an id", "alice", "update", { id = a, series = "bad id!" })
denied(3, "series must be a series id", "alice", "update", { id = a, series = 5 })
check(series_rec(s1).events[1] == nil and store["ikemen_tournament/" .. a .. "/"].value.series == nil, "a refusal linked")

-- The tournament's organiser who organises the series links it.
local v = ok("erin", "update", { id = a, series = "" })
check(v.series == nil, "leaving no series")
v = ok("alice", "update", { id = a, series = s1 })
check(v.series == s1 and v.series_name == "Alice Series", "linked view %s %s", tostring(v.series), tostring(v.series_name))
check(series_rec(s1).events[1] == a and series_rec(s1).seq == 2, "series %s", nk.json_encode(series_rec(s1)))
check(store["ikemen_tournament_index/" .. a .. "/"].value.series == s1, "index row")
-- The link and the series went in one write.
local w = batch_with("ikemen_tournament", a)
check(in_batch(w, "ikemen_tournament_series", s1) ~= nil and in_batch(w, "ikemen_tournament_series", s1).version ~= nil,
    "the series write is not in the tournament's, over its version")
-- Linking again changes nothing in the series.
ok("alice", "update", { id = a, series = s1 })
check(#series_rec(s1).events == 1 and series_rec(s1).seq == 2, "linked twice")
check(ok("zed", "get", { id = a }).series_name == "Alice Series", "a player's view")

-- Leaving: the series' admin, who does not organise A, with only {id,
-- series = ""}; with any other field they need to organise A.
denied(7, "Only the tournament's organisers can do that", "dave", "update", { id = a, series = "", name = "X" })
denied(7, "Only the tournament's organisers can do that", "zed", "update", { id = a, series = "" })
v = ok("dave", "update", { id = a, series = "" })
check(v.series == nil and v.series_name == nil and #series_rec(s1).events == 0, "dave unlinked")
-- ...or the tournament's admin, who does not organise the series.
ok("alice", "update", { id = a, series = s1 })
ok("erin", "update", { id = a, series = "" })
check(#series_rec(s1).events == 0 and store["ikemen_tournament/" .. a .. "/"].value.series == nil, "erin unlinked")
-- Nobody else, and an unlinked event is no way in for anyone.
denied(7, "Only the tournament's organisers can do that", "zed", "update", { id = a, series = "" })

-- A move from S1 to S2 rewrites both series in the tournament's write.
ok("bob", "series_save", { id = s2, admins = { "alice" } })
ok("alice", "update", { id = a, series = s1 })
ok("alice", "update", { id = a, series = s2 })
w = batch_with("ikemen_tournament", a)
check(in_batch(w, "ikemen_tournament_series", s1) and in_batch(w, "ikemen_tournament_series", s2), "the move's write")
check(#series_rec(s1).events == 0 and series_rec(s2).events[1] == a, "moved")
check(ok("alice", "get", { id = a }).series_name == "Bob Series", "moved name")

-- A full series (64 events) refuses the 65th.
local full = series_rec(s1)
for i = 1, 64 do full.events[i] = "x" .. i end
denied(8, "This series has 64 events, the most it takes", "alice", "update", { id = a, series = s1 })
check(series_rec(s2).events[1] == a, "a refused move left S2")
full.events = {}

-- create {series}: linked in the create's own write.
local c = event("alice", "C", nil, { series = s1 })
check(series_rec(s1).events[1] == c and store["ikemen_tournament/" .. c .. "/"].value.series == s1, "create linked")
w = batch_with("ikemen_tournament", c)
check(in_batch(w, "ikemen_tournament_series", s1) and in_batch(w, "ikemen_tournament_owners", "alice"), "create's write")
check(event("alice", "D", nil, { series = "" }) ~= nil, "series '' is none")
local writes = #batches
denied(5, "No such series", "alice", "create", { name = "E", series = "nope" })
denied(7, "Only the organisers of the series can do that", "zed", "create", { name = "E", series = s1 })
denied(3, "series must be a series id", "alice", "create", { name = "E", series = 5 })
check(#batches == writes, "a refused create wrote")
for i = 2, 64 do series_rec(s1).events[i] = "x" .. i end
denied(8, "This series has 64 events, the most it takes", "alice", "create", { name = "E", series = s1 })

-- The list: series rows and the series filter.
local list = ok("zed", "list", { series = s2 })
check(#list.tournaments == 1 and list.tournaments[1].id == a and list.tournaments[1].series == s2
    and list.tournaments[1].series_name == "Bob Series", "series filter %s", nk.json_encode(list))
list = ok("zed", "list", {})
for _, r in ipairs(list.tournaments) do
    if r.id == b then check(r.series == nil and r.series_name == nil, "B is in no series") end
    if r.id == c then check(r.series == s1 and r.series_name == "Alice Series", "C's row") end
end
check(list.features.series == true, "features.series")
denied(3, "series must be an id", "zed", "list", { series = "bad id!" })

-- get's since follows the series' name.
local g = ok("zed", "get", { id = a })
check(ok("zed", "get", { id = a, since = g.since }).unchanged, "unchanged")
ok("bob", "series_save", { id = s2, name = "Bob Renamed" })
g = ok("zed", "get", { id = a, since = g.since })
check(not g.unchanged and g.series_name == "Bob Renamed", "since after a rename")
`)
}

// The placement snapshot: written with a linked event's finish, in the
// same write; none for an unlinked one; written when a finished event is
// linked; ties share a placement; keyed by account or name; at most 256
// rows.
func TestTournamentSeriesPlaces(t *testing.T) {
	h := tournamentSeriesHarness(t)
	h.run(t, `
ENV.IKEMEN_TOURNAMENT_RUNNING = "0"
local sid = ok("alice", "series_save", { name = "S" }).id
local a = event("alice", "A", four(), { series = sid })
local u = event("alice", "U", four())
ok("alice", "start", { id = a })
ok("alice", "start", { id = u })
play_out(a)
play_out(u)
local p = places_rec(a)
check(p ~= nil and p.id == a and p.series == sid and p.entrants == 4 and p.finished ~= nil, "snapshot %s",
    nk.json_encode(p))
local w = batch_with("ikemen_tournament_places", a)
check(in_batch(w, "ikemen_tournament", a).value.state == "finished", "the snapshot is not in the finish's write")
check(places_rec(u) == nil, "an unlinked finish wrote a snapshot")
-- Ties share a placement: two 3rds; keys by account, else by the name
-- (lower case, trimmed).
local by = {}
for _, r in ipairs(p.rows) do by[r.n] = r end
check(#p.rows == 4 and p.rows[1].p == 1 and p.rows[2].p == 2 and p.rows[3].p == 3 and p.rows[4].p == 3, "placements %s",
    nk.json_encode(p.rows))
check(by.Bob.k == "u:uid-bob" and by.Dan.k == "n:dan", "keys %s", nk.json_encode(p.rows))

-- Linking a finished event writes its snapshot in the link's write.
ok("alice", "update", { id = u, series = sid })
check(places_rec(u) ~= nil and places_rec(u).series == sid, "linking a finished event")
w = batch_with("ikemen_tournament_places", u)
check(in_batch(w, "ikemen_tournament", u) and in_batch(w, "ikemen_tournament_series", sid), "the link's write")

-- At most 256 rows: 300 entrants, played out in one change.
ENV.IKEMEN_TOURNAMENT_ENTRANTS = "512"
local many = {}
for i = 1, 300 do many[i] = { name = "P" .. i } end
local big = event("", "Big", many, { series = "" })
ok("", "update", { id = big, series = sid })
ok("", "start", { id = big })
local core = require("ikemen_tournament_core")
tournament.update(big, function(t)
    for _ = 1, 400 do
        local any = false
        for _, s in ipairs(t.sets) do
            if s.status == "ready" then
                assert(core.report(t, s.id, { winner = "a" }, "server"))
                any = true
            end
        end
        if not any then break end
    end
end)
check(state_of(big) == "finished", "big finished")
check(#places_rec(big).rows == 256 and places_rec(big).entrants == 300, "big rows %d", #places_rec(big).rows)
for _, r in ipairs(places_rec(big).rows) do check(r.p <= 256, "placement %d", r.p) end
`)
}

// Standings from the snapshots: the default table, count_best, ranks,
// the caller's row, the winner of each event, and no user id anywhere.
func TestTournamentSeriesStandings(t *testing.T) {
	h := tournamentSeriesHarness(t)
	h.run(t, `
local sid = ok("alice", "series_save", { name = "S" }).id
local eight = four()
for _, n in ipairs({ "Fay", "Gus", "Hal", "Ivy" }) do eight[#eight + 1] = { name = n } end
local e1 = event("alice", "E1", eight, { series = sid })
ok("alice", "start", { id = e1 })
local v1 = play_out(e1)
local e2 = event("alice", "E2", four(), { series = sid })
ok("alice", "start", { id = e2 })
play_out(e2)

local text = raw("uid-carol", "series_get", { id = sid })
for _, bad in ipairs({ "uid-", '"u:', '"n:', '"k"', "user_id", "alice" }) do
    check(not text:find(bad, 1, true), "the answer carries %s: %s", bad, text)
end
local g = nk.json_decode(text)
check(#g.events == 2 and g.events[1].id == e1 and g.events[2].id == e2 and g.events[1].state == "finished"
    and g.events[1].entrants == 8 and g.events[1].finished ~= nil, "events %s", nk.json_encode(g.events))
-- The placements of E1, from its own standings.
local name_of, placed = {}, {}
for _, e in ipairs(v1.entrants) do name_of[e.id] = e.name end
for _, r in ipairs(v1.standings) do placed[name_of[r.id]] = r.placement end
local winner1
for name, p in pairs(placed) do if p == 1 then winner1 = name end end
check(g.events[1].winner == winner1, "winner %s %s", tostring(g.events[1].winner), tostring(winner1))
-- Points of the default table: 1st 100, 2nd 75, 3rd 60 (two), 5th 40 (four).
local pts = { [1] = 100, [2] = 75, [3] = 60, [5] = 40 }
local ranked = { [1] = 0, [2] = 0, [3] = 0, [5] = 0 }
for _, p in pairs(placed) do ranked[p] = ranked[p] + 1 end
check(ranked[1] == 1 and ranked[2] == 1 and ranked[3] == 2 and ranked[5] == 4, "E1 placements %s", nk.json_encode(placed))
local fay = row_named(g.standings, "Fay")
check(fay.events == 1 and fay.points == pts[placed.Fay] and fay.results[1].counted, "Fay %s", nk.json_encode(fay))
-- Players in both events add up; ranks follow the points, ties share.
local total = 0
for i, r in ipairs(g.standings) do
    if i > 1 then
        local prev = g.standings[i - 1]
        check(prev.points >= r.points, "order")
        if prev.points == r.points and prev.best == r.best and prev.firsts == r.firsts and prev.events == r.events then
            check(prev.rank == r.rank, "a tie does not share a rank")
        else
            check(r.rank == i, "rank %d at %d", r.rank, i)
        end
    end
    total = total + r.points
end
local dan = row_named(g.standings, " Dan ") or row_named(g.standings, "Dan")
check(dan ~= nil and dan.events == 2 and dan.points == dan.results[1].points + dan.results[2].points, "Dan %s",
    nk.json_encode(dan))
-- you: only the caller's own row.
for _, r in ipairs(g.standings) do check(r.you == (r.name == "Carol"), "you on %s", r.name) end
local hal = ok("zed", "series_get", { id = sid })
for _, r in ipairs(hal.standings) do check(not r.you, "you for a stranger") end

-- count_best 1: each player's best event counts, the other does not.
ok("alice", "series_save", { id = sid, count_best = 1 })
g = ok("uid-bob", "series_get", { id = sid })
local bob = row_named(g.standings, "Bob")
local best = math.max(bob.results[1].points, bob.results[2].points)
check(bob.points == best and bob.events == 2, "count_best bob %s", nk.json_encode(bob))
local counted = 0
for _, r in ipairs(bob.results) do if r.counted then counted = counted + 1 end end
check(counted == 1 and bob.you, "counted %d", counted)
-- A new table scores every event again.
ok("alice", "series_save", { id = sid, count_best = 0, points_table = { { place = 1, points = 1 }, { place = 2, points = 0 } } })
g = ok("zed", "series_get", { id = sid })
local winners = 0
for _, r in ipairs(g.standings) do winners = winners + r.points end
check(winners == 2 and g.standings[1].points >= 1, "winner only %s", nk.json_encode(g.standings))
`)
}

// Undo takes an event out of the standings until it finishes again; a
// deleted tournament leaves the series and its snapshot goes; a deleted
// series unlinks its events, and a link left to a series that is gone is
// harmless.
func TestTournamentSeriesUndoAndDelete(t *testing.T) {
	h := tournamentSeriesHarness(t)
	h.run(t, `
local sid = ok("alice", "series_save", { name = "S" }).id
local a = event("alice", "A", four(), { series = sid })
ok("alice", "start", { id = a })
local v = play_out(a)
local g = ok("zed", "series_get", { id = sid })
check(#g.standings == 4 and g.events[1].winner ~= nil, "finished %s", nk.json_encode(g))
-- Undo the final: the event runs again and leaves the standings.
local gf
for _, s in ipairs(v.sets) do if s.round == 2 then gf = s end end
ok("alice", "report", { id = a, set = gf.id, undo = true })
local g2 = ok("zed", "series_get", { id = sid, since = g.since })
check(not g2.unchanged and #g2.standings == 0 and g2.events[1].state == "running" and g2.events[1].winner == nil,
    "undone %s", nk.json_encode(g2))
-- Its snapshot stays (stale) until it finishes again.
check(places_rec(a) ~= nil, "the stale snapshot went")
-- It finishes again: back in.
ok("alice", "report", { id = a, set = gf.id, winner = "b" })
g = ok("zed", "series_get", { id = sid })
check(#g.standings == 4 and g.events[1].state == "finished", "refinished")

-- A deleted tournament leaves the series' events; its snapshot goes.
local b = event("alice", "B", four(), { series = sid })
check(#series_rec(sid).events == 2, "two events")
ok("alice", "delete", { id = a })
check(#series_rec(sid).events == 1 and series_rec(sid).events[1] == b and places_rec(a) == nil, "after delete %s",
    nk.json_encode(series_rec(sid).events))
-- One whose row is gone (a cleanup that failed) is hidden.
series_rec(sid).events = { "gone", b }
g = ok("zed", "series_get", { id = sid })
check(#g.events == 1 and g.events[1].id == b, "a gone event shows")

-- series_save remove takes events off (a gone one too).
ok("alice", "series_save", { id = sid, remove = { "gone", b } })
check(#series_rec(sid).events == 0 and store["ikemen_tournament/" .. b .. "/"].value.series == nil, "removed")
ok("alice", "update", { id = b, series = sid })
denied(7, "Only the organisers of the series can do that", "zed", "series_save", { id = sid, remove = { b } })

-- series_delete unlinks its events.
ok("alice", "series_delete", { id = sid })
check(store["ikemen_tournament/" .. b .. "/"].value.series == nil, "series_delete left the link")
check(ok("alice", "get", { id = b }).series == nil, "view after series_delete")

-- A link left to a series that is gone: no series_name, update {series
-- = ""} clears it, and a finish writes no error.
local s2 = ok("alice", "series_save", { name = "S2" }).id
local c = event("alice", "C", four(), { series = s2 })
store["ikemen_tournament_series/" .. s2 .. "/"] = nil
v = ok("zed", "get", { id = c })
check(v.series == s2 and v.series_name == nil, "dangling view %s", nk.json_encode(v))
local list = ok("zed", "list", { series = s2 })
check(#list.tournaments == 1 and list.tournaments[1].series_name == nil, "dangling row")
ok("alice", "start", { id = c })
play_out(c)
check(places_rec(c) ~= nil, "a dangling finish")
v = ok("alice", "update", { id = c, series = "" })
check(v.series == nil and store["ikemen_tournament/" .. c .. "/"].value.series == nil, "cleared")
`)
}

// A whole series flow writes nothing outside the tournament collections:
// no rating, no ranked record, no submitted result.
func TestTournamentSeriesNoRatings(t *testing.T) {
	h := tournamentSeriesHarness(t)
	h.run(t, `
ENV.IKEMEN_TOURNAMENT_RUNNING = "0"
local sid = ok("alice", "series_save", { name = "S", count_best = 1 }).id
local a = event("alice", "A", four(), { series = sid })
local b = event("alice", "B", four())
ok("alice", "update", { id = b, series = sid })
ok("alice", "start", { id = a })
ok("alice", "start", { id = b })
play_out(a)
play_out(b)
ok("uid-bob", "series_get", { id = sid })
ok("uid-bob", "series_list", {})
ok("alice", "series_save", { id = sid, remove = { a } })
ok("alice", "delete", { id = b })
ok("alice", "series_delete", { id = sid })
for c in pairs(written) do
    check(c:sub(1, #"ikemen_tournament") == "ikemen_tournament", "wrote %s", c)
    check(not c:find("rating", 1, true) and not c:find("ranked", 1, true) and c ~= "ikemen_submit_result", "wrote %s", c)
end
check(written.ikemen_tournament_places and written.ikemen_tournament_series, "the series collections")
`)
}

// series_list pages and mine; series_get's since: unchanged while nothing
// changed, moved by a finish.
func TestTournamentSeriesListAndSince(t *testing.T) {
	h := tournamentSeriesHarness(t)
	h.run(t, `
local text = raw("zed", "series_list", {})
check(text:find('"series":[]', 1, true), "empty list %s", text)
local mine = {}
for i = 1, 3 do mine[ok("alice", "series_save", { name = "A" .. i }).id] = true end
local bobs = ok("bob", "series_save", { name = "B1", admins = { "alice" } }).id
mine[bobs] = true
ok("carol", "series_save", { name = "C1" })
-- Pages of 2: 5 series in 3 pages.
local seen, cursor, pages = {}, "", 0
repeat
    local page = ok("zed", "series_list", { limit = 2, cursor = cursor })
    check(#page.series <= 2 and page.features.series and page.now ~= nil, "page")
    for _, r in ipairs(page.series) do
        check(not seen[r.id] and r.events == 0 and not r.organiser and r.updated ~= nil, "row %s", nk.json_encode(r))
        seen[r.id] = true
    end
    cursor = page.cursor
    pages = pages + 1
until cursor == "" or pages > 5
local n = 0
for _ in pairs(seen) do n = n + 1 end
check(n == 5 and pages == 3, "%d series in %d pages", n, pages)
denied(3, "limit must be a whole number from 1 to 100", "zed", "series_list", { limit = 101 })
-- mine: those alice organises (her own, and bob's where she is an admin).
local list = ok("alice", "series_list", { mine = true, limit = 100 })
check(#list.series == 4, "mine %d", #list.series)
for _, r in ipairs(list.series) do check(mine[r.id] and r.organiser, "mine row %s", r.name) end

-- since: unchanged until something changes; a finish moves it.
local sid = ok("alice", "series_save", { name = "S" }).id
local a = event("alice", "A", four(), { series = sid })
local g = ok("zed", "series_get", { id = sid })
check(ok("zed", "series_get", { id = sid, since = g.since }).unchanged, "unchanged")
ok("alice", "start", { id = a })
local g2 = ok("zed", "series_get", { id = sid, since = g.since })
check(not g2.unchanged and g2.events[1].state == "running", "started")
play_out(a)
local g3 = ok("zed", "series_get", { id = sid, since = g2.since })
check(not g3.unchanged and #g3.standings == 4, "finished")
check(ok("zed", "series_get", { id = sid, since = g3.since }).unchanged, "unchanged again")
ok("alice", "series_save", { id = sid, name = "Renamed" })
check(not ok("zed", "series_get", { id = sid, since = g3.since }).unchanged, "renamed")
`)
}
