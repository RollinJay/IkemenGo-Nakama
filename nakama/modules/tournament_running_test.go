package ikemenmodules

// One running tournament per host (ikemen_tournament.lua, claim_running):
// a host (the creator) may have IKEMEN_TOURNAMENT_RUNNING events running
// (1 by default), whoever presses START, on every path into running (an
// undo that takes a finished event back registers it, and is never
// refused); admins hold no slot; the http_key's own events are exempt.
// The owners object keeps {open, running, seq}: seq moves its version on
// every claim, so that two claims that read the same version cannot both
// be written. Over the stand-in Nakama of luaharness_test.go and the
// tournament RPC prelude (tournament_rpc_test.go); the races use the
// harness's content-hash versions (content_versions), which keep the
// version of a value written unchanged, as Nakama's MD5 does.

import "testing"

const tournamentRunningPrelude = `
-- cup: an event of user's with two entrants, so that it can start.
function cup(user, name, admins)
    return ok(user, "create", { name = name, admins = admins, entrants = { { name = "P1" }, { name = "P2" } } }).id
end

-- final: the id of id's one set (a two-entrant single elimination).
function final(id)
    return ok("", "get", { id = id }).sets[1].id
end

-- finish reports id's final as the http_key: the event is finished.
function finish(id)
    ok("", "report", { id = id, set = final(id), winner = "a" })
    check(ok("", "get", { id = id }).state == "finished", "%s did not finish", id)
end

function state_of(id)
    return store["ikemen_tournament/" .. id .. "/"].value.state
end

-- owners: the stored owners object of key (and its version), or nil.
function owners(key)
    local o = store["ikemen_tournament_owners/" .. key .. "/"]
    if o == nil then return nil, nil end
    return o.value, o.version
end

function has(list, x)
    for _, y in ipairs(list or {}) do if y == x then return true end end
    return false
end
`

func tournamentRunningHarness(t *testing.T) *luaHarness {
	h := tournamentRPCHarness(t)
	h.run(t, tournamentRunningPrelude)
	return h
}

// A host's second start waits until the first event finishes; the refused
// start writes nothing.
func TestTournamentRunningSlot(t *testing.T) {
	h := tournamentRunningHarness(t)
	h.run(t, `
local a, b = cup("alice", "A"), cup("alice", "B")
ok("alice", "start", { id = a })
local key = "ikemen_tournament/" .. b .. "/"
local version = store[key].version
denied(9, "You already have a tournament running (A). Finish it before you start another", "alice", "start", { id = b })
check(store[key].version == version and state_of(b) == "open", "the refused start wrote B")
check(store["ikemen_tournament_index/" .. b .. "/"].value.state == "open", "the refused start wrote B's index row")
local rec = owners("alice")
check(has(rec.running, a) and not has(rec.running, b) and rec.seq == 3, "owners %s", nk.json_encode(rec))
finish(a)
ok("alice", "start", { id = b })
check(state_of(b) == "running", "B runs")
rec = owners("alice")
-- A finished: it leaves open and running with the next claim.
check(not has(rec.open, a) and has(rec.open, b) and #rec.running == 1 and rec.running[1] == b and rec.seq == 4,
    "owners after B %s", nk.json_encode(rec))
-- The refusal names the running event, cut to 32 characters (whole
-- UTF-8 characters).
finish(b)
local long = cup("alice", string.rep("é", 40))
ok("alice", "start", { id = long })
local c = cup("alice", "C")
denied(9, "running (" .. string.rep("é", 32) .. ").", "alice", "start", { id = c })
`)
}

// Admins help run an event but use its host's slot, not their own; the
// http_key's own events have no slot; the http_key pressing START on a
// host's event is bound by the host's.
func TestTournamentRunningAdminUsesCreatorSlot(t *testing.T) {
	h := tournamentRunningHarness(t)
	h.run(t, `
local a, b = cup("alice", "A"), cup("alice", "B", { "bob" })
ok("alice", "start", { id = a })
denied(9, "You already have a tournament running (A)", "bob", "start", { id = b })
local c = cup("bob", "C")
ok("bob", "start", { id = c })
check(owners("bob").running[1] == c and not has(owners("alice").running, c), "bob's slot")
local s1, s2 = cup("", "S1"), cup("", "S2")
ok("", "start", { id = s1 })
ok("", "start", { id = s2 })
check(owners("") == nil, "the http_key got an owners object")
denied(9, "You already have a tournament running (A)", "", "start", { id = b })
check(state_of(b) == "open", "B started")
`)
}

// IKEMEN_TOURNAMENT_RUNNING: 2 allows a second running event and refuses
// a third; 0 is no limit.
func TestTournamentRunningSetting(t *testing.T) {
	h := tournamentRunningHarness(t)
	h.run(t, `
local a, b, c, d = cup("alice", "A"), cup("alice", "B"), cup("alice", "C"), cup("alice", "D")
ENV.IKEMEN_TOURNAMENT_RUNNING = "2"
ok("alice", "start", { id = a })
ok("alice", "start", { id = b })
denied(9, "You already have a tournament running (A)", "alice", "start", { id = c })
ENV.IKEMEN_TOURNAMENT_RUNNING = "0"
ok("alice", "start", { id = c })
ok("alice", "start", { id = d })
local rec = owners("alice")
check(#rec.running == 4, "running %s", nk.json_encode(rec.running))
-- Back to the default (1): a fifth is refused.
ENV.IKEMEN_TOURNAMENT_RUNNING = nil
denied(9, "You already have a tournament running", "alice", "start", { id = cup("alice", "E") })
-- Out of range values are clamped (at most 100).
ENV.IKEMEN_TOURNAMENT_RUNNING = "100000"
check(tournament.settings({ env = ENV }).running == 100, "clamped")
`)
}

// Two starts of one host's events that read the same owners version: the
// first is written; the other's whole write fails its version check, it
// starts again, sees the first, and is refused. The owners seq moved once.
func TestTournamentRunningRace(t *testing.T) {
	h := tournamentRunningHarness(t)
	h.run(t, `
content_versions = true
local a, b = cup("alice", "A"), cup("alice", "B")
local seq = owners("alice").seq
-- B's claim reads alice's owners object, then its events' index rows
-- (A's among them, still open); right after that read, before B writes,
-- A's start commits. (Globals: gopher-lua can lose a main chunk local
-- changed after a closure captured it.)
race_id, race_armed, owner_reads = a, true, 0
local read = nk.storage_read
nk.storage_read = function(reads)
    local out = read(reads)
    for _, r in ipairs(reads) do
        if r.collection == "ikemen_tournament_owners" and r.key == "alice" then owner_reads = owner_reads + 1 end
    end
    if race_armed and reads[1].collection == "ikemen_tournament_index" then
        for _, r in ipairs(reads) do
            if r.key == race_id then
                race_armed = false
                ok("alice", "start", { id = race_id })
                break
            end
        end
    end
    return out
end
denied(9, "You already have a tournament running (A)", "alice", "start", { id = b })
check(not race_armed, "the race did not happen")
-- B's two passes read the owners object (A's start read it once).
check(owner_reads == 3, "owners reads %d", owner_reads)
check(state_of(a) == "running" and state_of(b) == "open", "states %s %s", state_of(a), state_of(b))
local rec = owners("alice")
check(rec.seq == seq + 1 and #rec.running == 1 and rec.running[1] == a, "owners %s", nk.json_encode(rec))
`)
}

// Why seq exists: with content versions (as Nakama's), a write of an
// unchanged value keeps the version, so a writer holding that version
// passes its check after another writer got in. The harness must see
// this, or the races above would prove nothing.
func TestTournamentRunningNoSeqWouldRace(t *testing.T) {
	h := tournamentRunningHarness(t)
	h.run(t, `
content_versions = true
nk.storage_write({ { collection = "c", key = "k", value = { open = { "A" }, running = { "A" } }, version = "*" } })
local stale = store["c/k/"].version
-- Another writer writes the same value over the version it read...
nk.storage_write({ { collection = "c", key = "k", value = { open = { "A" }, running = { "A" } }, version = stale } })
-- ...and the stale writer's check still passes.
local passed = pcall(nk.storage_write, { { collection = "c", key = "k", value = { open = { "A", "B" } }, version = stale } })
check(passed, "an unchanged value moved the version")
-- With seq the version moves, and the stale writer fails.
stale = store["c/k/"].version
nk.storage_write({ { collection = "c", key = "k", value = { open = { "A", "B" }, seq = 1 }, version = stale } })
check(not pcall(nk.storage_write, { { collection = "c", key = "k", value = { open = { "B" } }, version = stale } }),
    "a changed value kept the version")
-- Without content_versions every write moves the version.
content_versions = false
stale = store["c/k/"].version
nk.storage_write({ { collection = "c", key = "k", value = store["c/k/"].value, version = stale } })
check(store["c/k/"].version ~= stale, "counter versions")
`)
}

// An undo that takes a finished event back to running is never refused,
// and registers it: the host's next start is refused until it finishes
// again. An override of a finished event's final changes no state, and
// claims nothing.
func TestTournamentRunningUndo(t *testing.T) {
	h := tournamentRunningHarness(t)
	h.run(t, `
local a, b, c = cup("alice", "A"), cup("alice", "B"), cup("alice", "C")
ok("alice", "start", { id = a })
local af = final(a)
finish(a)
ok("alice", "start", { id = b })
local v = ok("alice", "report", { id = a, set = af, undo = true })
check(v.result == "undone" and v.state == "running", "undo %s %s", tostring(v.result), tostring(v.state))
local rec = owners("alice")
check(has(rec.running, a) and has(rec.running, b) and has(rec.open, a), "owners after the undo %s", nk.json_encode(rec))
denied(9, "You already have a tournament running", "alice", "start", { id = c })
-- B finishes; overriding its final keeps it finished: no claim.
local bf = final(b)
finish(b)
local seq = owners("alice").seq
v = ok("alice", "report", { id = b, set = bf, winner = "b", override = true })
check(v.state == "finished" and owners("alice").seq == seq, "override %s seq %d", v.state, owners("alice").seq)
denied(9, "You already have a tournament running (A)", "alice", "start", { id = c })
finish(a)
ok("alice", "start", { id = c })
`)
}

// The race seq is for: an undo whose claim leaves the owners lists as they
// were (A was already listed as running) commits while a start holds the
// same owners version. Without seq the value, and so the version, would
// not move, and both would run.
func TestTournamentRunningUndoRace(t *testing.T) {
	h := tournamentRunningHarness(t)
	h.run(t, `
content_versions = true
local a, b = cup("alice", "A"), cup("alice", "B")
ok("alice", "start", { id = a })
race_final = final(a)
finish(a)
local before = owners("alice")
check(has(before.running, a), "A stays listed until the next claim")
race_id, race_armed = a, true
local read = nk.storage_read
nk.storage_read = function(reads)
    local out = read(reads)
    if race_armed and reads[1].collection == "ikemen_tournament_index" then
        for _, r in ipairs(reads) do
            if r.key == race_id then
                race_armed = false
                ok("alice", "report", { id = race_id, set = race_final, undo = true })
                break
            end
        end
    end
    return out
end
denied(9, "You already have a tournament running (A)", "alice", "start", { id = b })
check(not race_armed, "the race did not happen")
check(state_of(a) == "running" and state_of(b) == "open", "states %s %s", state_of(a), state_of(b))
local rec = owners("alice")
check(rec.seq == before.seq + 1 and #rec.running == 1 and rec.running[1] == a, "owners %s", nk.json_encode(rec))
`)
}

// Owners objects stored before the running slot ({open} only) still work:
// events running from before are found through open and count.
func TestTournamentRunningMigration(t *testing.T) {
	h := tournamentRunningHarness(t)
	h.run(t, `
ENV.IKEMEN_TOURNAMENT_RUNNING = "0"
local a, b = cup("alice", "A"), cup("alice", "B")
ok("alice", "start", { id = a })
ok("alice", "start", { id = b })
ENV.IKEMEN_TOURNAMENT_RUNNING = nil
store["ikemen_tournament_owners/alice/"] = { value = { open = { a, b } }, version = "legacy" }
local c = cup("alice", "C")
local rec = owners("alice")
check(rec.running == nil and rec.seq == 1 and has(rec.open, c), "create on a legacy object %s", nk.json_encode(rec))
denied(9, "You already have a tournament running (A)", "alice", "start", { id = c })
finish(a)
denied(9, "You already have a tournament running (B)", "alice", "start", { id = c })
finish(b)
ok("alice", "start", { id = c })
rec = owners("alice")
check(#rec.open == 1 and rec.open[1] == c and #rec.running == 1 and rec.running[1] == c and rec.seq == 2,
    "owners %s", nk.json_encode(rec))
`)
}

// create writes the owners objects whole: running and seq stay, open gets
// the new event, seq moves. The pending cap is 10 by default, scheduled or
// running.
func TestTournamentRunningCreateKeepsFields(t *testing.T) {
	h := tournamentRunningHarness(t)
	h.run(t, `
local a = cup("alice", "A")
ok("alice", "start", { id = a })
local seq = owners("alice").seq
local server_seq = owners("server").seq
local d = cup("alice", "D")
local rec = owners("alice")
check(rec.running[1] == a and has(rec.open, a) and has(rec.open, d) and rec.seq == seq + 1, "owners %s",
    nk.json_encode(rec))
check(has(owners("server").open, d) and owners("server").seq == server_seq + 1, "server owners %s",
    nk.json_encode(owners("server")))
for i = 3, 10 do cup("alice", "E" .. i) end
denied(8, "You have 10 tournaments scheduled or running, the most this server allows. Finish or delete one first",
    "alice", "create", { name = "Eleventh" })
`)
}

// Deleting a running event frees its host's slot at once and takes it off
// the owners objects (the host's and the server's).
func TestTournamentRunningDeleteCleansOwners(t *testing.T) {
	h := tournamentRunningHarness(t)
	h.run(t, `
local a, b = cup("alice", "A"), cup("alice", "B")
ok("alice", "start", { id = a })
local seq = owners("alice").seq
ok("alice", "delete", { id = a })
local rec = owners("alice")
check(not has(rec.open, a) and not has(rec.running, a) and rec.seq == seq + 1, "owners %s", nk.json_encode(rec))
check(not has(owners("server").open, a), "server owners %s", nk.json_encode(owners("server")))
ok("alice", "start", { id = b })
-- An owners object that does not list the event is not written.
local c = cup("", "C")
store["ikemen_tournament_owners/server/"].value.open = {}
local version = select(2, owners("server"))
ok("", "delete", { id = c })
check(select(2, owners("server")) == version, "an owners object without the id was written")
`)
}
