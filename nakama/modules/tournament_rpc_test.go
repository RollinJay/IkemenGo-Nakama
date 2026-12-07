package ikemenmodules

// The tournament server's RPCs (ikemen_tournament.lua) over the stand-in
// Nakama (luaharness_test.go): roles and the server switch, the caps,
// check-in, players' claims and organisers' overrides, the retries of a
// change another writer got in before, and that nothing is written outside
// the ikemen_tournament collections.

import "testing"

const tournamentRPCPrelude = `
-- Nakama's storage_list over the stand-in store: the system-owned objects
-- of a collection, in key order, a page at a time.
nk.storage_list = function(user_id, collection, limit, cursor)
    local keys = {}
    for k in pairs(store) do
        local c, key, u = k:match("^([^/]*)/(.*)/([^/]*)$")
        if c == collection and u == "" then keys[#keys + 1] = key end
    end
    table.sort(keys)
    local start = tonumber(cursor) or 0
    local out = {}
    for i = start + 1, math.min(#keys, start + limit) do
        local o = store[collection .. "/" .. keys[i] .. "/"]
        out[#out + 1] = { collection = collection, key = keys[i], value = o.value, version = o.version }
    end
    local next_cursor = ""
    if start + limit < #keys then next_cursor = tostring(start + limit) end
    return out, next_cursor
end

-- Reads give copies, as Nakama's (decoded from the database) do: a change
-- that is refused must not reach the store.
local read_store = nk.storage_read
nk.storage_read = function(reads)
    local out = read_store(reads)
    for _, o in ipairs(out) do o.value = nk.json_decode(nk.json_encode(o.value)) end
    return out
end

-- Every collection written or deleted in.
written = {}
local write = nk.storage_write
nk.storage_write = function(writes)
    for _, w in ipairs(writes) do written[w.collection] = true end
    return write(writes)
end
local delete = nk.storage_delete
nk.storage_delete = function(ids)
    for _, r in ipairs(ids) do written[r.collection] = true end
    return delete(ids)
end

-- Notifications sent: {user, subject, content, code, persistent}.
sent_notes = {}
nk.notification_send = function(user, subject, content, code, sender, persistent)
    sent_notes[#sent_notes + 1] = { user = user, subject = subject, content = content, code = code, persistent = persistent }
end

tournament = require("ikemen_tournament")
ENV = { IKEMEN_TOURNAMENT_PER_MINUTE = "0", IKEMEN_TOURNAMENT_READS_PER_MINUTE = "0" }

-- call runs an RPC as user ("" for the http_key): the decoded answer, or
-- nil, the message and the code.
function call(user, id, payload)
    local fn = rpcs["ikemen_tournament_" .. id]
    check(fn ~= nil, "no RPC %s", id)
    local text = type(payload) == "string" and payload or nk.json_encode(payload or {})
    local out, msg, code = try(fn, { user_id = user, env = ENV }, text)
    if out == nil then return nil, msg, code end
    return nk.json_decode(out)
end

function ok(user, id, payload)
    local v, msg, code = call(user, id, payload)
    if v == nil then error(string.format("%s: %s (%s)", id, tostring(msg), tostring(code)), 2) end
    return v
end

-- denied checks that a call failed with code and a message holding text.
function denied(code, text, user, id, payload)
    local v, msg, got = call(user, id, payload)
    if v ~= nil then error(id .. " was not refused", 2) end
    if got ~= code or not tostring(msg):find(text, 1, true) then
        error(string.format("%s: %q (%s), want %q (%d)", id, tostring(msg), tostring(got), text, code), 2)
    end
end

function entrant_of(v, name)
    for _, e in ipairs(v.entrants) do if e.name == name then return e end end
end

function ready_set(v, a, b)
    for _, s in ipairs(v.sets) do
        if s.status == "ready" and ((s.a == a and s.b == b) or (s.a == b and s.b == a)) then return s end
    end
end
`

func tournamentRPCHarness(t *testing.T) *luaHarness {
	h := newLuaHarness(t)
	h.run(t, tournamentRPCPrelude)
	return h
}

// A tournament from creation to export: organisers, players, check-in,
// claims, disputes, overrides and the view each gets.
func TestTournamentRPCFlow(t *testing.T) {
	h := tournamentRPCHarness(t)
	h.run(t, `
local v = ok("alice", "create", { name = "Friday Cup", game = "mygame", format = "single", admins = { "adam" },
    rules_text = "Best of 3.\nFinals best of 5." })
local id = v.id
check(v.organiser and v.state == "open" and #v.admins == 1, "create view")
v = ok("alice", "update", { id = id, add = {
    { name = "Bob", user_id = "bob", tag = "BB" }, { name = "Carol", user_id = "carol" },
    { name = "Dan", user_id = "dan" }, { name = "Eve", user_id = "eve" } } })
check(#v.entrants == 4 and v.draft and #v.draft.slots == 4, "entrants %d", #v.entrants)

-- A player's view: no linked user ids, their own entrant named.
local pv = ok("bob", "get", { id = id })
check(not pv.organiser and pv.you == entrant_of(pv, "Bob").id, "player view you %s", tostring(pv.you))
for _, e in ipairs(pv.entrants) do check(e.user_id == nil and e.linked, "a player sees user ids") end
check(entrant_of(v, "Bob").user_id == "bob", "organisers see user ids")

-- Check-in: closed until an organiser opens it; the profile tag does not
-- beat the organiser's.
denied(9, "Check-in is not open", "bob", "checkin", { id = id })
denied(5, "No entrant of this tournament is linked", "zed", "checkin", { id = id })
ok("adam", "update", { id = id, checkin = "open" })
pv = ok("bob", "checkin", { id = id, tag = "PROFILE", team = "Crew" })
check(entrant_of(pv, "Bob").checked_in and entrant_of(pv, "Bob").tag == "BB" and entrant_of(pv, "Bob").team == "Crew",
    "bob's check-in")
ok("carol", "checkin", { id = id })
ok("dan", "checkin", { id = id })
-- An organiser checking Bob in again keeps the team he gave.
v = ok("alice", "checkin", { id = id, entrant = entrant_of(pv, "Bob").id })
check(entrant_of(v, "Bob").team == "Crew", "organiser check-in lost bob's team")
-- A player cannot check in someone else; an organiser can.
denied(7, "organisers", "dan", "checkin", { id = id, entrant = entrant_of(pv, "Eve").id })
denied(7, "organisers", "bob", "start", { id = id })
v = ok("alice", "start", { id = id })
check(v.state == "running" and #v.notes == 1 and v.notes[1]:find("did not check in", 1, true), "start notes")
check(entrant_of(v, "Eve").dropped, "eve, who did not check in, is out")
denied(9, "before the tournament starts", "alice", "update", { id = id, add = { { name = "Late" } } })

-- Claims: one claim waits, the other agrees: recorded.
local bob, carol, dan = entrant_of(v, "Bob").id, entrant_of(v, "Carol").id, entrant_of(v, "Dan").id
local s = ready_set(v, bob, dan) or ready_set(v, carol, dan) or ready_set(v, bob, carol)
check(s ~= nil, "a ready set")
local p1 = (s.a == bob or s.b == bob) and "bob" or "carol"
local p2 = (s.a == dan or s.b == dan) and "dan" or "carol"
denied(7, "only the set's players", "eve", "report", { id = id, set = s.id, winner = s.a })
local r = ok(p1, "report", { id = id, set = s.id, winner = s.a, scores = { 2, 1 } })
check(r.result == "waiting", "first claim %s", r.result)
-- The other player sees that a claim is in, not what it says.
local other = ok(p2, "get", { id = id })
for _, x in ipairs(other.sets) do if x.id == s.id then check(x.claims == nil and x.claim_count == 1, "claims shown") end end
denied(7, "only organisers", p2, "report", { id = id, set = s.id, winner = s.a, override = true })
r = ok(p2, "report", { id = id, set = s.id, winner = s.a, scores = { 2, 1 } })
check(r.result == "recorded", "agreeing claims %s", r.result)

-- The final: claims that disagree go to the organisers, who override.
local final
for _, x in ipairs(r.sets) do if x.status == "ready" then final = x end end
if final == nil then
    -- The other first-round set (with a bye or not yet played).
    for _, x in ipairs(r.sets) do if x.status == "ready" then final = x end end
end
check(final ~= nil, "no next set")
local fa = final.a == bob and "bob" or (final.a == carol and "carol" or "dan")
local fb = final.b == bob and "bob" or (final.b == carol and "carol" or "dan")
ok(fa, "report", { id = id, set = final.id, winner = final.a })
r = ok(fb, "report", { id = id, set = final.id, winner = final.b })
check(r.result == "disputed", "disagreeing claims %s", r.result)
denied(9, "disagree", "alice", "report", { id = id, set = final.id, confirm = true })
r = ok("adam", "report", { id = id, set = final.id, winner = final.b, scores = { 1, 2 } })
check(r.result == "recorded", "organiser's result %s", r.result)
-- An override replaces it, an undo takes it back.
r = ok("alice", "report", { id = id, set = final.id, winner = final.a, scores = { 2, 0 }, override = true })
r = ok("alice", "report", { id = id, set = final.id, undo = true })
check(r.result == "undone", "undo %s", r.result)
while r.state == "running" do
    local x
    for _, y in ipairs(r.sets) do if y.status == "ready" then x = y end end
    r = ok("", "report", { id = id, set = x.id, winner = x.a })
end
check(r.state == "finished" and r.finished ~= nil and r.standings[1].placement == 1, "finished")

-- The export: JSON with stable ids and no user ids; CSV texts.
local x = ok("zed", "export", { id = id })
check(x.json.id == id and #x.json.entrants == 4 and #x.json.sets >= 3, "json export")
for _, e in ipairs(x.json.entrants) do check(e.user_id == nil, "user id exported") end
local csv = ok("zed", "export", { id = id, format = "csv" })
check(csv.entrants:find("^id,name,tag") and csv.sets:find("round_signed", 1, true), "csv export")

-- The list, and deleting.
local l = ok("zed", "list", { state = "finished" })
check(#l.tournaments == 1 and l.tournaments[1].id == id and not l.tournaments[1].organiser, "list finished")
check(#ok("zed", "list", { state = "open" }).tournaments == 0, "list open")
check(#ok("adam", "list", { organiser = true }).tournaments == 1, "list mine")
denied(7, "creator", "adam", "delete", { id = id })
ok("alice", "delete", { id = id })
denied(5, "No such tournament", "zed", "get", { id = id })

-- Nothing was written outside the tournament collections.
for c in pairs(written) do check(c:sub(1, #"ikemen_tournament") == "ikemen_tournament", "wrote %s", c) end
`)
}

// Roles and the server switch: organisers, admins, the http_key, list mode
// and off.
func TestTournamentRPCPermissions(t *testing.T) {
	h := tournamentRPCHarness(t)
	h.run(t, `
local id = ok("alice", "create", { name = "Cup" }).id
denied(7, "Only the tournament's organisers", "mallory", "update", { id = id, name = "Mine" })
denied(7, "Only the tournament's organisers", "mallory", "dq", { id = id, entrant = "e1" })
denied(7, "Only the tournament's organisers", "mallory", "redraw", { id = id })
ok("alice", "update", { id = id, admins = { "adam" } })
-- An admin runs the event but cannot change its admins.
ok("adam", "update", { id = id, name = "Adam's Cup", add = { { name = "A" }, { name = "B" } } })
denied(7, "creator", "adam", "update", { id = id, admins = {} })
-- The http_key is an organiser of every tournament.
ok("", "update", { id = id, admins = { "adam", "ada" } })
check(#ok("", "get", { id = id }).admins == 2, "admins")
denied(3, "unknown field", "alice", "update", { id = id, bogus = 1 })
-- Organisers place the bracket again, and disqualify.
check(ok("adam", "redraw", { id = id }).redrawn[1] == "placed", "redraw before the start")
local b = entrant_of(ok("adam", "get", { id = id }), "B").id
check(entrant_of(ok("adam", "dq", { id = id, entrant = b }), "B").dropped, "dq")
denied(9, "out already", "adam", "dq", { id = id, entrant = b })

-- list mode: only the listed organisers (and the http_key) create.
ENV.IKEMEN_TOURNAMENT = "list"
ENV.IKEMEN_TOURNAMENT_ORGANISERS = " alice , olga "
denied(7, "Only the server's organisers", "mallory", "create", { name = "Cup" })
ok("olga", "create", { name = "Olga's" })
ok("", "create", { name = "Server's" })
-- Players still read and organisers of an event still run it.
ok("mallory", "get", { id = id })
ok("adam", "update", { id = id, name = "Still Adam's" })
-- off refuses everything; a typo is off.
ENV.IKEMEN_TOURNAMENT = "off"
denied(9, "Tournaments are off", "alice", "get", { id = id })
denied(9, "Tournaments are off", "", "list", {})
-- Phase 2's RPCs too: the floor's polls, setups, calls, reports and sign-up.
denied(9, "Tournaments are off", "alice", "floor", { id = id })
denied(9, "Tournaments are off", "", "floor", { id = id, as = "board" })
denied(9, "Tournaments are off", "mallory", "setup", { id = id, action = "join" })
denied(9, "Tournaments are off", "alice", "call", { id = id, action = "run" })
denied(9, "Tournaments are off", "mallory", "ready", { id = id, set = "W1-1", gen = 1, a_here = true })
denied(9, "Tournaments are off", "mallory", "claim", { id = id, set = "W1-1", gen = 1, winner = "a" })
denied(9, "Tournaments are off", "mallory", "join", { id = id })
denied(9, "Tournaments are off", "mallory", "leave", { id = id })
ENV.IKEMEN_TOURNAMENT = "of"
denied(9, "Tournaments are off", "alice", "get", { id = id })
ENV.IKEMEN_TOURNAMENT = nil
ok("mallory", "create", { name = "Anyone's" })
`)
}

// The caps: open tournaments per organiser and on the server, entrants,
// request size and the rate limit.
func TestTournamentRPCCaps(t *testing.T) {
	h := tournamentRPCHarness(t)
	h.run(t, `
-- 3, not the default 10 (tournament_running_test.go checks that).
ENV.IKEMEN_TOURNAMENT_PER_ORGANISER = "3"
local ids = {}
for i = 1, 3 do ids[i] = ok("alice", "create", { name = "Cup " .. i }).id end
denied(8, "You have 3 tournaments scheduled or running", "alice", "create", { name = "Cup 4" })
-- Deleting one (or finishing it) makes room.
ok("alice", "delete", { id = ids[1] })
ok("alice", "create", { name = "Cup 4" })
ok("", "update", { id = ids[2], add = { { name = "A" }, { name = "B" } } })
ok("alice", "start", { id = ids[2] })
local v = ok("alice", "get", { id = ids[2] })
ok("alice", "report", { id = ids[2], set = v.sets[1].id, winner = "a" })
check(ok("alice", "get", { id = ids[2] }).state == "finished", "finished")
ok("alice", "create", { name = "Cup 5" })
-- The http_key has no organiser cap; the server cap counts everyone.
ENV.IKEMEN_TOURNAMENT_MAX = "4"
ok("bob", "create", { name = "Bob's" })
denied(8, "this server has 4 tournaments", "", "create", { name = "One more" })
ENV.IKEMEN_TOURNAMENT_MAX = nil
ENV.IKEMEN_TOURNAMENT_PER_ORGANISER = "0"
ok("alice", "create", { name = "No cap" })

-- Entrants per tournament.
ENV.IKEMEN_TOURNAMENT_ENTRANTS = "3"
local small = ok("carol", "create", { name = "Small", entrants = { { name = "A" }, { name = "B" } } }).id
denied(3, "at most 3 entrants", "carol", "update", { id = small, add = { { name = "C" }, { name = "D" } } })
check(#ok("carol", "get", { id = small }).entrants == 2, "a refused update changed nothing")
denied(3, "at most 3 entrants", "carol", "update", { id = small, import = { csv = "name\nC\nD\n" } })
ok("carol", "update", { id = small, import = { csv = "name,team\nC,Crew\n" } })
ENV.IKEMEN_TOURNAMENT_ENTRANTS = nil

-- The request size.
ENV.IKEMEN_TOURNAMENT_REQUEST_BYTES = "1024"
denied(3, "larger than this server takes", "carol", "update", { id = small, rules_text = string.rep("x", 2000) })
ENV.IKEMEN_TOURNAMENT_REQUEST_BYTES = nil
denied(3, "the payload must be a JSON object", "carol", "get", "[1")

-- The rate limit of changes (reads have their own).
ENV.IKEMEN_TOURNAMENT_PER_MINUTE = "2"
ok("dave", "create", { name = "D1" })
call("dave", "update", { id = small, name = "x" }) -- refused as not organiser, but counted
denied(8, "Too many requests", "dave", "create", { name = "D2" })
ok("dave", "get", { id = small })
now_ms = now_ms + 120000
ok("dave", "create", { name = "D2" })
`)
}

// A change that another writer got in before starts again from the stored
// record, so neither change is lost; one that keeps losing gives up.
func TestTournamentRPCConcurrency(t *testing.T) {
	h := tournamentRPCHarness(t)
	h.run(t, `
local id = ok("alice", "create", { name = "Cup" }).id
local key = "ikemen_tournament/" .. id .. "/"
-- The next read of the tournament is followed by another writer's change.
-- (A global: gopher-lua can lose a main chunk local changed after a
-- closure captured it.)
interfere = 1
local read = nk.storage_read
nk.storage_read = function(reads)
    local out = read(reads)
    if interfere > 0 and reads[1].collection == "ikemen_tournament" then
        interfere = interfere - 1
        local other = nk.json_decode(nk.json_encode(store[key].value))
        other.rules_text = "set by the other writer"
        nk.storage_write({ { collection = "ikemen_tournament", key = id, value = other } })
    end
    return out
end
local v = ok("alice", "update", { id = id, name = "Renamed" })
check(v.name == "Renamed" and v.rules_text == "set by the other writer", "both changes kept: %s / %s", v.name, v.rules_text)
interfere = 100
denied(10, "kept changing", "alice", "update", { id = id, name = "Again" })
interfere = 0
check(ok("alice", "get", { id = id }).name == "Renamed", "the dropped change was not written")
`)
}

// Seeding from ranked ratings reads the players' ratings and writes none.
func TestTournamentRPCRatings(t *testing.T) {
	h := tournamentRPCHarness(t)
	h.run(t, `
store["ikemen_rating/mygame/bob"] = { value = { rating = 1712.4 }, version = "1" }
store["ikemen_rating/mygame/carol"] = { value = { rating = 1900 }, version = "1" }
local id = ok("alice", "create", { name = "Cup", game = "mygame", entrants = {
    { name = "Bob", user_id = "bob" }, { name = "Carol", user_id = "carol" }, { name = "Dan", seed = 1 },
    { name = "Eve", user_id = "eve" } } }).id
local v = ok("alice", "update", { id = id, use_ratings = true })
check(v.notes[1] == "2 rating(s) used as points", "note %s", tostring(v.notes[1]))
check(entrant_of(v, "Bob").points == 1712 and entrant_of(v, "Carol").points == 1900, "points")
-- The organiser's seed first, then the ratings, then entry order.
local names = {}
for i, row in ipairs(v.standings) do names[i] = row.name end
check(table.concat(names, ",") == "Dan,Carol,Bob,Eve", "order %s", table.concat(names, ","))
check(store["ikemen_rating/mygame/bob"].version == "1", "a rating was written")
for c in pairs(written) do check(c:sub(1, #"ikemen_tournament") == "ikemen_tournament", "wrote %s", c) end
local nogame = ok("alice", "create", { name = "No game" }).id
denied(3, "no game", "alice", "update", { id = nogame, use_ratings = true })
`)
}

// The event's match rules: the lobby's match fields, clamped; set fields
// and unknown fields refused; changed in any state.
func TestTournamentRPCRules(t *testing.T) {
	h := tournamentRPCHarness(t)
	h.run(t, `
local v = ok("alice", "create", { name = "Cup", rules = { rounds = 3, time = 60 } })
local id = v.id
check(v.rules.rounds == 3 and v.rules.time == 60 and v.rules.v == 1, "create rules %s", nk.json_encode(v.rules))
v = ok("alice", "update", { id = id, rules = { rounds = 50, time = 5, life = 100, dizzy = true, red_life = "false" } })
check(v.rules.rounds == 10 and v.rules.time == 10 and v.rules.dizzy == true and v.rules.red_life == false, "clamped %s",
    nk.json_encode(v.rules))
denied(3, "best_of is an option", "alice", "update", { id = id, rules = { best_of = 3 } })
-- The set rules (phase 3) are kept with the match rules.
v = ok("alice", "update", { id = id, rules = { rounds = 10, switch_sides = true, winner_keeps_selection = false } })
check(v.rules.switch_sides == true and v.rules.winner_keeps_selection == false and v.rules.rounds == 10, "set rules %s",
    nk.json_encode(v.rules))
denied(3, "rules.switch_sides must be true or false", "alice", "update", { id = id, rules = { switch_sides = "yes" } })
denied(3, "unknown rule stage", "alice", "update", { id = id, rules = { stage = "x" } })
denied(3, "rules.rounds is not a value", "alice", "update", { id = id, rules = { rounds = "many" } })
denied(3, "rules must be an object", "alice", "update", { id = id, rules = "fast" })
check(ok("alice", "create", { name = "Cup 2", rules = { switch_sides = true } }).rules.switch_sides == true, "create set rules")
denied(7, "Only the tournament's organisers", "bob", "update", { id = id, rules = { rounds = 1 } })
-- Players see them; an empty object clears them; they change while running.
check(ok("bob", "get", { id = id }).rules.rounds == 10, "players see the rules")
v = ok("alice", "update", { id = id, rules = {} })
check(next(v.rules) == nil, "cleared %s", nk.json_encode(v.rules))
ok("alice", "update", { id = id, add = { { name = "A" }, { name = "B" } } })
ok("alice", "start", { id = id })
v = ok("alice", "update", { id = id, rules = { rounds = 1 } })
check(v.state == "running" and v.rules.rounds == 1, "rules while running")
`)
}

// Self sign-up: closed, request and open modes, name collisions, the caps,
// leaving, and the organisers' answers to requests.
func TestTournamentRPCSignup(t *testing.T) {
	h := tournamentRPCHarness(t)
	h.run(t, `
local id = ok("alice", "create", { name = "Cup", entrants = { { name = "Bob", user_id = "bob" }, { name = "Taken" } } }).id
denied(9, "Sign-up is closed", "carol", "join", { id = id, name = "Carol" })
denied(3, "http_key", "", "join", { id = id, name = "Server" })
denied(3, "unknown field", "carol", "join", { id = id, name = "Carol", seed = 1 })

-- Open mode: joined at once, and checked in while check-in is open.
ok("alice", "update", { id = id, options = { signup = "open" }, checkin = "open" })
local r = ok("carol", "join", { id = id, name = "Carol", tag = "CC", team = "Crew" })
check(r.result == "joined" and r.you ~= nil, "join %s", nk.json_encode(r))
local v = ok("alice", "get", { id = id })
local carol = entrant_of(v, "Carol")
check(carol.checked_in and carol.user_id == "carol" and carol.tag == "CC" and carol.team == "Crew", "carol %s",
    nk.json_encode(carol))
check(ok("carol", "join", { id = id, name = "Carol" }).result == "already", "already")
check(ok("bob", "join", { id = id }).result == "already", "an organiser's entrant is already in")
-- No name and no account name: refused; an account's display name is used.
denied(3, "name is missing", "dan", "join", { id = id })
nk.users_get_id = function(ids) return { { id = ids[1], username = "dan_user", display_name = "Dan D" } } end
check(ok("dan", "join", { id = id }).result == "joined", "dan joins")
check(entrant_of(ok("alice", "get", { id = id }), "Dan D") ~= nil, "display name used")
nk.users_get_id = function(ids) return { { id = ids[1], username = "erin_user", display_name = "" } } end
ok("erin", "join", { id = id })
check(entrant_of(ok("alice", "get", { id = id }), "erin_user") ~= nil, "username used")
nk.users_get_id = function() return {} end
-- A name an entrant has: a request, naming that entrant (never a takeover).
r = ok("frank", "join", { id = id, name = "taken" })
check(r.result == "requested", "collision %s", r.result)
v = ok("alice", "get", { id = id })
check(#v.requests == 1 and v.requests[1].user_id == "frank" and v.requests[1].entrant == entrant_of(v, "Taken").id,
    "request %s", nk.json_encode(v.requests))
check(entrant_of(v, "Taken").user_id == "", "taken over")
-- Only organisers see the requests; the player sees their own as requested.
local fv = ok("frank", "get", { id = id })
check(fv.requests == nil and fv.requested == true, "frank's view")
check(ok("zed", "get", { id = id }).requests == nil and ok("zed", "get", { id = id }).requested == nil, "others' view")

-- Request mode: requests queue; organisers add, link or refuse them.
ok("alice", "update", { id = id, options = { signup = "request" } })
check(ok("gina", "join", { id = id, name = "Gina", tag = "GG" }).result == "requested", "gina requested")
check(ok("hank", "join", { id = id, name = "Hank" }).result == "requested", "hank requested")
-- A second join updates the request.
ok("hank", "join", { id = id, name = "Hank H" })
v = ok("alice", "get", { id = id })
check(#v.requests == 3, "requests %d", #v.requests)
denied(7, "Only the tournament's organisers", "gina", "update", { id = id, requests = { { user_id = "gina", action = "add" } } })
denied(5, "no request", "alice", "update", { id = id, requests = { { user_id = "nobody", action = "add" } } })
denied(3, "action must be", "alice", "update", { id = id, requests = { { user_id = "gina", action = "maybe" } } })
denied(3, "link needs", "alice", "update", { id = id, requests = { { user_id = "gina", action = "link" } } })
v = ok("alice", "update", { id = id, requests = {
    { user_id = "gina", action = "add" },
    { user_id = "frank", action = "link" },
    { user_id = "hank", action = "refuse" } } })
check(#v.requests == 0, "requests left %d", #v.requests)
local gina = entrant_of(v, "Gina")
check(gina and gina.user_id == "gina" and gina.tag == "GG" and gina.checked_in, "gina %s", nk.json_encode(gina))
check(entrant_of(v, "Taken").user_id == "frank" and entrant_of(v, "Taken").checked_in, "frank linked")
check(entrant_of(v, "Hank H") == nil, "hank refused")

-- Leaving: own sign-ups only, while open; a request is withdrawn.
check(ok("carol", "leave", { id = id }).result == "left", "carol leaves")
check(entrant_of(ok("alice", "get", { id = id }), "Carol") == nil, "carol gone")
check(ok("gina", "leave", { id = id }).result == "left", "gina (added from her request) leaves")
denied(7, "ask an organiser", "bob", "leave", { id = id })
denied(7, "ask an organiser", "frank", "leave", { id = id })
check(ok("ivy", "join", { id = id, name = "Ivy" }).result == "requested", "ivy")
check(ok("ivy", "leave", { id = id }).result == "withdrawn", "ivy withdraws")
denied(5, "not in this tournament", "ivy", "leave", { id = id })

-- The caps: the request list, and a full tournament.
ENV.IKEMEN_TOURNAMENT_REQUESTS = "1"
ok("jo", "join", { id = id, name = "Jo" })
denied(8, "sign-up list is full", "kim", "join", { id = id, name = "Kim" })
ENV.IKEMEN_TOURNAMENT_REQUESTS = nil
ENV.IKEMEN_TOURNAMENT_ENTRANTS = "2"
local small = ok("alice", "create", { name = "Small", options = { signup = "open" } }).id
ok("p1", "join", { id = small, name = "P1" })
ok("p2", "join", { id = small, name = "P2" })
denied(8, "full", "p3", "join", { id = small, name = "P3" })
ok("alice", "update", { id = small, options = { signup = "request" } })
denied(8, "full", "p3", "join", { id = small, name = "P3" })
ENV.IKEMEN_TOURNAMENT_ENTRANTS = nil

-- Once started: no sign-up, no leaving, no requests.
ok("alice", "update", { id = id, checkin = "off" })
ok("alice", "start", { id = id })
denied(9, "has started", "lou", "join", { id = id, name = "Lou" })
denied(9, "has started", "dan", "leave", { id = id })
denied(9, "only before", "alice", "update", { id = id, requests = { { user_id = "jo", action = "refuse" } } })
`)
}

// My tournaments (list mine, with you), the index's members never shown,
// and get since.
func TestTournamentRPCMineAndSince(t *testing.T) {
	h := tournamentRPCHarness(t)
	h.run(t, `
local a = ok("alice", "create", { name = "Alice's", entrants = { { name = "Bob", user_id = "bob" } } }).id
local b = ok("carol", "create", { name = "Carol's", admins = { "bob" } }).id
local c = ok("dan", "create", { name = "Dan's" }).id
local function ids(l)
    local out = {}
    for _, row in ipairs(l.tournaments) do out[row.id] = row.you or "-" end
    return out
end
local mine = ids(ok("bob", "list", { mine = true }))
check(mine[a] == "entrant" and mine[b] == "organiser" and mine[c] == nil, "bob's %s", nk.json_encode(mine))
local all = ids(ok("bob", "list", {}))
check(all[a] == "entrant" and all[b] == "organiser" and all[c] == "-", "bob's list %s", nk.json_encode(all))
check(next(ids(ok("zed", "list", { mine = true }))) == nil, "zed has none")
for _, user in ipairs({ "bob", "zed", "" }) do
    local l = ok(user, "list", { state = "all" })
    for _, row in ipairs(l.tournaments) do check(row.members == nil, "members shown to %s", user) end
end
-- The index row keeps the members.
check(store["ikemen_tournament_index/" .. a .. "/"].value.members[1] == "bob", "index members")

-- get since: unchanged while the stored version is the same.
local v = ok("zed", "get", { id = a })
check(type(v.since) == "string", "since %s", tostring(v.since))
local u = ok("zed", "get", { id = a, since = v.since })
check(u.unchanged == true and u.since == v.since and u.entrants == nil, "unchanged %s", nk.json_encode(u))
ok("alice", "update", { id = a, name = "Alice's Cup" })
u = ok("zed", "get", { id = a, since = v.since })
check(u.unchanged == nil and u.name == "Alice's Cup" and u.since ~= v.since, "changed")
`)
}

// Answers turn the empty lists Nakama encodes as {} into [] in one pass
// over the text, not one pass per list name (a big view is long), and
// leave empty objects that are not lists alone.
func TestTournamentRPCEncode(t *testing.T) {
	h := tournamentRPCHarness(t)
	h.run(t, `
local id = ok("alice", "create", { name = "Cup", format = "single" }).id
local passes = 0
local gsub = string.gsub
string.gsub = function(text, pattern, ...)
    if type(pattern) == "string" and pattern:find(":{}", 1, true) then passes = passes + 1 end
    return gsub(text, pattern, ...)
end
local fn = rpcs.ikemen_tournament_get
local text = fn({ user_id = "alice", env = ENV }, nk.json_encode({ id = id }))
string.gsub = gsub
check(passes == 1, "%d passes over the answer", passes)
check(text:find('"entrants":[]', 1, true) and text:find('"sets":[]', 1, true) and text:find('"admins":[]', 1, true),
    "empty lists: %s", text)
check(not text:find('"entrants":{}', 1, true), "an empty list left as {}")
-- An empty object that is not a list stays one.
check(text:find('"rules":{}', 1, true), "rules: %s", text)
`)
}

// A sign-up an organiser links to another account is no longer that
// account's own: the new player cannot remove it (an edit, or a request's
// link onto it).
func TestTournamentRPCRelinkedSignup(t *testing.T) {
	h := tournamentRPCHarness(t)
	h.run(t, `
local id = ok("alice", "create", { name = "Cup", options = { signup = "open" } }).id
local ann = ok("ann", "join", { id = id, name = "Ann" }).you
ok("alice", "update", { id = id, edit = { { id = ann, user_id = "bob" } } })
denied(7, "ask an organiser", "bob", "leave", { id = id })
check(entrant_of(ok("alice", "get", { id = id }), "Ann") ~= nil, "the entrant was removed")
-- Linked again to the same account it keeps nothing it did not have.
ok("alice", "update", { id = id, edit = { { id = ann, user_id = "bob" } } })
denied(7, "ask an organiser", "bob", "leave", { id = id })

-- A request's link onto someone's own sign-up.
local cy = ok("cy", "join", { id = id, name = "Cy" }).you
ok("alice", "update", { id = id, options = { signup = "request" } })
ok("alice", "update", { id = id, edit = { { id = cy, user_id = false } } })
check(ok("dee", "join", { id = id, name = "Dee" }).result == "requested", "dee requested")
ok("alice", "update", { id = id, requests = { { user_id = "dee", action = "link", entrant = cy } } })
denied(7, "ask an organiser", "dee", "leave", { id = id })
-- A player's own sign-up stays theirs.
ok("alice", "update", { id = id, options = { signup = "open" } })
ok("eve", "join", { id = id, name = "Eve" })
check(ok("eve", "leave", { id = id }).result == "left", "eve leaves")
`)
}
