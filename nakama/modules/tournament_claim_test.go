package ikemenmodules

// A setup's reports and disputes (ikemen_tournament_ready and _claim) over
// the stand-in Nakama: every row of the claim table, idempotent repeats,
// stale generations, the no-show timer, the notifications and that nothing
// is written outside the tournament collections.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const tournamentClaimPrelude = `
-- The call of setup sid in the stored venue.
function call_of(id, sid)
    for _, c in ipairs(venue_record(id).calls) do if c.setup == sid then return c end end
end

function claim(user, id, c, fields)
    local p = { id = id, set = c.set, gen = c.gen }
    for k, x in pairs(fields or {}) do p[k] = x end
    return call(user, "claim", p)
end

function claim_ok(user, id, c, fields)
    local v, msg, code = claim(user, id, c, fields)
    if v == nil then error(string.format("claim: %s (%s)", tostring(msg), tostring(code)), 2) end
    check(v.set == c.set and v.gen == c.gen, "the answer names the set and gen")
    check(v.sets == nil and v.entrants == nil, "a claim answers no view")
    return v
end

-- The notifications to user with code since mark.
function notes(user, code, mark)
    local out = {}
    for i = (mark or 0) + 1, #sent_notes do
        local n = sent_notes[i]
        if n.user == user and n.code == code then out[#out + 1] = n end
    end
    return out
end
`

func tournamentClaimHarness(t *testing.T) *luaHarness {
	h := tournamentFloorHarness(t)
	h.run(t, tournamentClaimPrelude)
	return h
}

// Every row of the claim table, the ready calls and the no-show timer.
func TestTournamentClaimTable(t *testing.T) {
	h := tournamentClaimHarness(t)
	h.run(t, `
local id = event(4)
ok("alice", "update", { id = id, admins = { "adam" } })
setups(id, 2)
ok("alice", "start", { id = id })
local c1, c2 = call_of(id, "s1"), call_of(id, "s2")
check(c1 and c2 and c1.set == "W1-1" and c2.set == "W1-2", "calls %s", nk.json_encode(venue_record(id).calls))

-- Validation.
denied(3, "gen must be", "m1", "claim", { id = id, set = c1.set, gen = 0, winner = "a" })
denied(3, "gen must be", "m1", "claim", { id = id, set = c1.set, gen = tostring(c1.gen), winner = "a" })
denied(3, "winner must be a or b", "m1", "claim", { id = id, set = c1.set, gen = c1.gen, winner = "e1" })
denied(3, "scores must be", "m1", "claim", { id = id, set = c1.set, gen = c1.gen, winner = "a", scores = { 2 } })
denied(3, "disputed must be", "m1", "claim", { id = id, set = c1.set, gen = c1.gen, winner = "a", disputed = "yes" })
denied(3, "set must be a set id", "m1", "claim", { id = id, set = string.rep("x", 33), gen = 1, winner = "a" })
-- dq and no_show are not claims.
denied(3, "unknown field dq", "m1", "claim", { id = id, set = c1.set, gen = c1.gen, winner = "a", dq = true })
denied(3, "unknown field no_show", "m1", "claim", { id = id, set = c1.set, gen = c1.gen, winner = "a", no_show = true })
denied(7, "ikemen_tournament_report", "", "claim", { id = id, set = c1.set, gen = c1.gen, winner = "a" })

-- Ready: players here, then playing.
denied(7, "approved setup", "zed", "ready", { id = id, set = c1.set, gen = c1.gen, a_here = true })
local r = ok("m1", "ready", { id = id, set = c1.set, gen = c1.gen + 100, a_here = true })
check(r.result == "superseded" and r.reason == "changed", "ready on a stale gen %s", nk.json_encode(r))
r = ok("m2", "ready", { id = id, set = c1.set, gen = c1.gen, a_here = true })
check(r.result == "superseded", "ready on another setup's call")
r = ok("m1", "ready", { id = id, set = c1.set, gen = c1.gen, a_here = true })
check(r.result == "ok" and r.call.a_here == true and r.call.b_here == false and r.call.state == "called", "ready %s",
    nk.json_encode(r))
denied(9, "Both players", "m1", "ready", { id = id, set = c1.set, gen = c1.gen, playing = true })
r = ok("m1", "ready", { id = id, set = c1.set, gen = c1.gen, b_here = true, playing = true })
check(r.call.state == "playing", "playing %s", nk.json_encode(r.call))
local o = ok("alice", "floor", { id = id })
check(find(o.calls, function(c) return c.set == c1.set end).state == "playing" and o.counts.playing == 1, "desk playing")

-- Row 1: no such set.
r = ok("m1", "claim", { id = id, set = "W9-9", gen = 1, winner = "a" })
check(r.result == "superseded" and r.reason == "changed", "row 1 %s", nk.json_encode(r))
-- Row 7: the setup's report counts at once.
local mark = #sent_notes
r = claim_ok("m1", id, c1, { winner = "a", scores = { 2, 1 } })
check(r.result == "recorded" and not r.already, "row 7 %s", nk.json_encode(r))
local w11 = find(ok("alice", "get", { id = id }).sets, function(x) return x.id == "W1-1" end)
check(w11.status == "done" and w11.by == "setup" and w11.scores[1] == 2 and w11.done_gen == c1.gen, "W1-1 %s",
    nk.json_encode(w11))
check(#notes("m1", 4112, mark) == 1 and notes("m1", 4112, mark)[1].content.reason == "recorded", "4112 recorded")
check(venue_record(id).recent[1].set == "W1-1", "recent")
local logged = false
for _, l in ipairs(logs) do if l:find("set W1-1 gen " .. c1.gen .. " recorded by setup 1", 1, true) then logged = true end end
check(logged, "the report was not logged")
-- Row 2: the same claim again.
r = claim_ok("m1", id, c1, { winner = "a", scores = { 2, 1 } })
check(r.result == "recorded" and r.already == true, "row 2 %s", nk.json_encode(r))
check(claim_ok("m1", id, c1, { winner = "a" }).already == true, "row 2 without scores")
-- Row 3: a different result for a recorded gen.
r = claim_ok("m1", id, c1, { winner = "b", scores = { 1, 2 } })
check(r.result == "superseded" and r.reason == "recorded" and r.winner == "a" and r.scores[2] == 1, "row 3 %s",
    nk.json_encode(r))
-- A score the best-of refuses.
denied(3, "winner wins 2 games", "m2", "claim", { id = id, set = c2.set, gen = c2.gen, winner = "a", scores = { 3, 0 } })
-- Row 7, disputed: the setup is freed, the organisers told, the set out of the queue.
mark = #sent_notes
r = claim_ok("m2", id, c2, { winner = "b", scores = { 1, 0 }, disputed = true })
check(r.result == "disputed", "row 7 disputed %s", nk.json_encode(r))
check(call_of(id, "s2") == nil and venue_record(id).ended.s2 and venue_record(id).ended.s2.reason == "disputed", "the setup is free %s", nk.json_encode(venue_record(id)))
check(#notes("alice", 4113, mark) == 1 and #notes("adam", 4113, mark) == 1 and notes("alice", 4113, mark)[1].content.set == c2.set,
    "4113 to the organisers")
check(#notes("m2", 4112, mark) == 1 and notes("m2", 4112, mark)[1].content.reason == "disputed", "4112 disputed")
o = ok("alice", "floor", { id = id })
local d = find(o.attention, function(a) return a.kind == "disputed" end)
check(d and d.set == c2.set and d.by == "setup" and d.dispute.setup == "s2" and d.dispute.winner == "b", "attention %s",
    nk.json_encode(o.attention))
check(find(o.queue, function(q) return q.set == c2.set end) == nil, "the disputed set is queued")
local pv = ok("u1", "get", { id = id })
check(find(pv.sets, function(x) return x.id == c2.set end).dispute.setup == nil, "players see the setup")
-- Row 4: the same dispute again.
r = claim_ok("m2", id, c2, { winner = "b", disputed = true })
check(r.result == "disputed" and r.already == true, "row 4 %s", nk.json_encode(r))
-- Row 8: another setup's set (no call of its own for it).
r = claim_ok("m1", id, c2, { winner = "a" })
check(r.result == "superseded" and r.reason == "uncalled", "row 8 %s", nk.json_encode(r))
-- The organiser reports it: the final is called at once.
ok("alice", "report", { id = id, set = c2.set, winner = "a", scores = { 2, 0 } })
local f = call_of(id, "s1") or call_of(id, "s2")
check(f and f.set == "W2-1", "final called %s", nk.json_encode(venue_record(id).calls))

-- Row 5: a stale gen after an undo and a refill.
local mark_u = #sent_notes
ok("alice", "report", { id = id, set = c2.set, undo = true })
check(#venue_record(id).calls == 1 and venue_record(id).calls[1].set == c2.set, "W1-2 called again after the undo")
local who = f.setup == "s1" and "m1" or "m2"
local fe = notes(who, 4112, mark_u)
check(#fe == 1 and fe[1].content.reason == "changed" and fe[1].content.set == "W2-1", "the final's call ended: %s",
    nk.json_encode(fe))
r = claim_ok(who, id, f, { winner = "a" })
check(r.result == "superseded" and r.reason == "changed", "row 5 after the undo %s", nk.json_encode(r))
local again = venue_record(id).calls[1]
claim_ok(again.setup == "s1" and "m1" or "m2", id, again, { winner = "b", scores = { 0, 2 } })
local f2 = venue_record(id).calls[1]
check(f2 and f2.set == "W2-1" and f2.gen ~= f.gen, "the refilled final has a new gen")
r = claim_ok(who, id, f, { winner = "a" })
check(r.result == "superseded" and r.reason == "changed", "row 5 after the refill %s", nk.json_encode(r))
r = ok(who, "ready", { id = id, set = f.set, gen = f.gen, a_here = true })
check(r.result == "superseded", "ready on the old gen %s", nk.json_encode(r))

-- Row 9: the set's players (phase 3's path).
local final = find(ok("alice", "get", { id = id }).sets, function(x) return x.id == "W2-1" end)
local pa, pb = user_of(final.a), user_of(final.b)
denied(3, "organisers settle", pa, "claim", { id = id, set = "W2-1", gen = f2.gen, winner = "a", disputed = true })
r = claim_ok(pa, id, f2, { winner = "a", scores = { 2, 0 } })
check(r.result == "waiting", "row 9 %s", nk.json_encode(r))
r = claim_ok(pa, id, f2, { winner = "a", scores = { 2, 0 } })
check(r.result == "waiting" and r.already == true, "row 9 again %s", nk.json_encode(r))
-- Row 10: anyone else.
denied(7, "Only the setup holding", "zed", "claim", { id = id, set = "W2-1", gen = f2.gen, winner = "a" })
r = claim_ok(pb, id, f2, { winner = "a", scores = { 2, 0 } })
check(r.result == "recorded", "row 9 agreeing %s", nk.json_encode(r))
check(ok("alice", "get", { id = id }).state == "finished", "finished")
-- The setup's late claim of the final: recorded by the players.
r = claim_ok(f2.setup == "s1" and "m1" or "m2", id, f2, { winner = "b" })
check(r.result == "superseded" and r.reason == "recorded" and r.winner == "a", "late setup claim %s", nk.json_encode(r))

-- Row 6: a ready set of a tournament that is not running.
local id2 = event(2)
setups(id2, 1)
ok("alice", "start", { id = id2 })
local c = call_of(id2, "s1")
store["ikemen_tournament/" .. id2 .. "/"].value.state = "finished"
denied(9, "not running", "m1", "claim", { id = id2, set = c.set, gen = c.gen, winner = "a" })

-- Nothing outside the tournament collections (no ratings, no ranked sets).
for col in pairs(written) do
    check(col:sub(1, #"ikemen_tournament") == "ikemen_tournament", "wrote %s", col)
    check(col:sub(1, #"ikemen_rating") ~= "ikemen_rating" and col:sub(1, #"ikemen_ranked") ~= "ikemen_ranked", "wrote %s", col)
end
`)
}

// The no-show timer: late on the desk after noshow_seconds, nothing
// automatic; restart_timer; a no-show recorded by the organiser.
func TestTournamentClaimLate(t *testing.T) {
	h := tournamentClaimHarness(t)
	h.run(t, `
local id = event(2)
setups(id, 1)
ok("alice", "call", { id = id, action = "settings", settings = { noshow_seconds = 60 } })
ok("alice", "start", { id = id })
local c = call_of(id, "s1")
ok("m1", "ready", { id = id, set = c.set, gen = c.gen, a_here = true })
now_ms = now_ms + 59000
ok("m1", "floor", { id = id })
local o = ok("alice", "floor", { id = id })
check(find(o.attention, function(a) return a.kind == "late" end) == nil and o.calls[1].late == nil, "late early")
now_ms = now_ms + 2000
ok("m1", "floor", { id = id })
o = ok("alice", "floor", { id = id })
local late = find(o.attention, function(a) return a.kind == "late" end)
check(late and late.set == c.set and #late.missing == 1 and late.missing[1] == "b" and late.waited == 61
    and o.calls[1].late == 1, "late %s", nk.json_encode(o.attention))
-- Nothing automatic: the set is still called and ready.
check(call_of(id, "s1") ~= nil and venue_record(id).calls[1].state == "called", "the call stayed")
local f = ok("m1", "floor", { id = id })
check(f.call.waited == 61 and f.call.noshow_seconds == 60, "setup timer %s", nk.json_encode(f.call))
ok("alice", "call", { id = id, action = "restart_timer", set = c.set })
o = ok("alice", "floor", { id = id })
check(find(o.attention, function(a) return a.kind == "late" end) == nil, "restart_timer")
-- The organiser records the no-show; the setup's call ends.
ok("alice", "call", { id = id, action = "no_show", set = c.set, absent = "b" })
local v = ok("alice", "get", { id = id })
check(v.state == "finished" and v.sets[1].kind == "no_show", "no-show %s", nk.json_encode(v.sets[1]))
check(ok("m1", "floor", { id = id }).ended.reason == "organiser", "ended organiser")
`)
}

// The notifications: who gets which code, and what they carry (ids and
// names, never a user id).
func TestTournamentClaimNotifications(t *testing.T) {
	h := tournamentClaimHarness(t)
	h.run(t, `
local id = event(4)
ok("alice", "update", { id = id, admins = { "adam" } })
local mark = #sent_notes
local j = ok("m1", "setup", { id = id, action = "join" })
local n = notes("alice", 4114, mark)
check(#n == 1 and n[1].subject == "ikemen_tournament_setup" and n[1].content.setup == j.setup.id
    and n[1].content.check == j.setup.check and #notes("adam", 4114, mark) == 1, "4114 %s", nk.json_encode(sent_notes))
check(#notes("m1", 4114, mark) == 0, "the setup told of itself")
-- A repeated join tells nobody.
mark = #sent_notes
ok("m1", "setup", { id = id, action = "join" })
check(#sent_notes == mark, "a repeated join notified")
ok("alice", "setup", { id = id, action = "approve", setup = j.setup.id })
ok("m1", "floor", { id = id })
mark = #sent_notes
ok("alice", "start", { id = id })
local c = call_of(id, "s1")
local call = notes("m1", 4110, mark)
check(#call == 1 and call[1].subject == "ikemen_tournament_call" and call[1].content.set == c.set
    and call[1].content.gen == c.gen and call[1].content.id == id, "4110 %s", nk.json_encode(call))
local pa, pb = notes(user_of(c.a), 4111, mark), notes(user_of(c.b), 4111, mark)
check(#pa == 1 and #pb == 1 and pa[1].content.setup.number == 1 and pa[1].content.setup.name == "SETUP 1"
    and pa[1].content.opponent == "P" .. c.b:sub(2) and pa[1].subject == "ikemen_tournament_called", "4111 %s", nk.json_encode(pa))
-- Uncalled: 4112 to the setup.
mark = #sent_notes
ok("alice", "call", { id = id, action = "uncall", set = c.set })
local e = notes("m1", 4112, mark)
check(#e == 1 and e[1].content.reason == "uncalled" and e[1].subject == "ikemen_tournament_ended", "4112 %s", nk.json_encode(e))
-- A removed setup is told its call ended.
ok("alice", "call", { id = id, action = "hold", set = c.set, on = false })
c = call_of(id, "s1")
check(c ~= nil, "called again")
mark = #sent_notes
ok("alice", "setup", { id = id, action = "remove", setup = "s1" })
e = notes("m1", 4112, mark)
check(#e == 1 and e[1].content.reason == "removed", "removed %s", nk.json_encode(e))
-- No notification is persistent, and none carries a user id.
for _, x in ipairs(sent_notes) do
    check(x.persistent == false, "persistent %s", x.subject)
    local text = nk.json_encode(x.content)
    for _, u in ipairs({ "alice", "adam", "m1", "u1", "u2", "u3", "u4" }) do
        check(not text:find('"' .. u .. '"', 1, true), "%s carries %s: %s", x.subject, u, text)
    end
end
`)
}

// TestTournamentPhase2Documented: nakama/README.md names phase 2's RPCs,
// runtime.env values, notification subjects and codes, and the module
// header names its settings.
func TestTournamentPhase2Documented(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	readme := string(b)
	i := strings.Index(readme, "## Tournaments (phase 2)")
	if i < 0 {
		t.Fatal("README.md has no phase 2 section")
	}
	header, err := os.ReadFile("ikemen_tournament.lua")
	if err != nil {
		t.Fatal(err)
	}
	names := []string{
		"ikemen_tournament_floor", "ikemen_tournament_setup", "ikemen_tournament_call", "ikemen_tournament_ready",
		"ikemen_tournament_claim", "ikemen_tournament_join", "ikemen_tournament_leave",
		"IKEMEN_TOURNAMENT_SETUPS", "IKEMEN_TOURNAMENT_PENDING_SETUPS", "IKEMEN_TOURNAMENT_REQUESTS",
		"IKEMEN_TOURNAMENT_POLLS_PER_MINUTE", "IKEMEN_TOURNAMENT_SETUP_SEEN_SECONDS",
		"ikemen_tournament_called", "ikemen_tournament_ended", "ikemen_tournament_disputed",
		"4110", "4111", "4112", "4113", "4114", "ikemen_tournament_venue", "one Nakama node", "closed LANs only",
		"pools_best_of", "top_size", "top_best_of", "signup", "round_info",
	}
	for _, n := range names {
		if !strings.Contains(readme[i:], n) {
			t.Errorf("README.md's phase 2 section does not name %s", n)
		}
	}
	for _, n := range []string{"IKEMEN_TOURNAMENT_SETUPS", "IKEMEN_TOURNAMENT_PENDING_SETUPS", "IKEMEN_TOURNAMENT_REQUESTS",
		"IKEMEN_TOURNAMENT_POLLS_PER_MINUTE", "IKEMEN_TOURNAMENT_SETUP_SEEN_SECONDS"} {
		if !strings.Contains(readme[:i], "| `"+n+"` |") {
			t.Errorf("README.md's tournament settings table leaves out %s", n)
		}
		if !strings.Contains(string(header), n) {
			t.Errorf("ikemen_tournament.lua's header leaves out %s", n)
		}
	}
	if strings.Contains(readme, "There is no in-game organiser screen yet") || strings.Contains(string(header), "no\n-- in-game organiser screen") {
		t.Error("the docs still say there is no in-game screen")
	}
}

// A player's own setup: the organiser cannot call the player's set to it,
// and a setup whose account an organiser links to a player while it holds
// that player's call loses the call, so its report never counts alone.
func TestTournamentClaimOwnSetup(t *testing.T) {
	h := tournamentClaimHarness(t)
	h.run(t, `
local id = event(4, { best_of = 3 })
ok("alice", "call", { id = id, action = "settings", settings = { auto_call = false } })
local j = ok("u1", "setup", { id = id, action = "join" })
ok("alice", "setup", { id = id, action = "approve", setup = j.setup.id })
setups(id, 1)
ok("alice", "start", { id = id })
local view = ok("alice", "get", { id = id })
local mine = find(view.sets, function(x) return x.status == "ready" and (x.a == "e1" or x.b == "e1") end)
local other = find(view.sets, function(x) return x.status == "ready" and x.id ~= mine.id end)
denied(9, "is P1's machine", "alice", "call", { id = id, action = "call", set = mine.id, setup = j.setup.id })
-- m1's setup holds a set; then its account is linked to a player of it.
ok("alice", "call", { id = id, action = "call", set = other.id, setup = "s2" })
local c = call_of(id, "s2")
local edited = other.a
ok("alice", "update", { id = id, edit = { { id = edited, user_id = "m1" } } })
check(call_of(id, "s2") == nil, "the call survived the link")
-- Row 8: a setup without that call.
local r = claim_ok("m1", id, c, { winner = "a", scores = { 2, 0 } })
check(r.result == "superseded" and r.reason == "uncalled", "claim %s", nk.json_encode(r))
check(venue_record(id).ended.s2.reason == "changed", "ended %s", nk.json_encode(venue_record(id).ended))
check(find(ok("alice", "get", { id = id }).sets, function(x) return x.id == other.id end).status == "ready", "recorded")
`)
}

// A set lasts longer than the presence window (a game cannot poll while
// it plays): the desk does not call a playing setup offline, and its
// report gets the next call in the same write.
func TestTournamentClaimLongSet(t *testing.T) {
	h := tournamentClaimHarness(t)
	h.run(t, `
local id = event(4)
setups(id, 1)
ok("alice", "start", { id = id })
local c = call_of(id, "s1")
ok("m1", "ready", { id = id, set = c.set, gen = c.gen, a_here = true, b_here = true, playing = true })
now_ms = now_ms + 300000
local o = ok("alice", "floor", { id = id })
check(find(o.attention, function(a) return a.kind == "offline" end) == nil, "playing setup offline: %s",
    nk.json_encode(o.attention))
local r = claim_ok("m1", id, c, { winner = "a", scores = { 2, 1 } })
check(r.result == "recorded", "claim %s", nk.json_encode(r))
local next_call = call_of(id, "s1")
check(next_call ~= nil and next_call.set ~= c.set, "no next call in the claim's write: %s",
    nk.json_encode(venue_record(id).calls))
-- The same for a ready: the setup is online again before the calls go out.
now_ms = now_ms + 300000
ok("alice", "call", { id = id, action = "uncall", set = next_call.set, hold = false })
check(call_of(id, "s1") == nil, "an offline setup got a call")
r = ok("m1", "ready", { id = id, set = next_call.set, gen = next_call.gen, a_here = true })
check(r.result == "superseded" and call_of(id, "s1") ~= nil, "no call in the ready's write: %s", nk.json_encode(r))
`)
}

// A player's repeat of their claim on a set the claims disputed answers
// disputed, not waiting.
func TestTournamentClaimPlayersDisputed(t *testing.T) {
	h := tournamentClaimHarness(t)
	h.run(t, `
local id = event(2)
ok("alice", "start", { id = id })
local s = ok("alice", "get", { id = id }).sets[1]
local c = { set = s.id, gen = s.gen }
local ua, ub = user_of(s.a), user_of(s.b)
check(claim_ok(ua, id, c, { winner = "a" }).result == "waiting", "first claim")
check(claim_ok(ua, id, c, { winner = "a" }).result == "waiting", "repeat before the other claim")
check(claim_ok(ub, id, c, { winner = "b" }).result == "disputed", "second claim")
local r = claim_ok(ua, id, c, { winner = "a" })
check(r.result == "disputed" and r.already == true, "repeat %s", nk.json_encode(r))
`)
}

// One player's claim takes a ready set out of the queue until the other
// claims too: the desk's attention shows it (claimed), so a stall is seen.
func TestTournamentClaimOneClaimShown(t *testing.T) {
	h := tournamentClaimHarness(t)
	h.run(t, `
local id = event(4)
setups(id, 1)
ok("alice", "start", { id = id })
local called = call_of(id, "s1").set
local s = find(ok("alice", "get", { id = id }).sets, function(x) return x.status == "ready" and x.id ~= called end)
local c = { set = s.id, gen = s.gen }
check(claim_ok(user_of(s.b), id, c, { winner = "b", scores = { 0, 2 } }).result == "waiting", "claim")
local o = ok("alice", "floor", { id = id })
local item = find(o.attention, function(a) return a.kind == "claimed" end)
check(item and item.set == s.id and item.a.id == s.a and item.claims.b.winner == "b" and item.claims.a == nil
    and item.round.key ~= nil, "claimed %s", nk.json_encode(o.attention))
check(find(o.queue, function(q) return q.set == s.id end) == nil, "the claimed set is queued")
-- A called set's claim is the setup's business; agreeing claims record it.
local cs = call_of(id, "s1")
claim_ok(user_of(cs.a), id, cs, { winner = "a" })
o = ok("alice", "floor", { id = id })
check(find(o.attention, function(a) return a.kind == "claimed" and a.set == cs.set end) == nil, "called set shown")
claim_ok(user_of(s.a), id, c, { winner = "b", scores = { 0, 2 } })
o = ok("alice", "floor", { id = id })
check(find(o.attention, function(a) return a.kind == "claimed" end) == nil, "after the result %s", nk.json_encode(o.attention))
`)
}
