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

const tournamentOnlinePrelude = `
-- An online event (venue {online_calls = "all"}) of n players P1..Pn
-- linked to u1..un.
function online_event(n, options, venue_settings)
    local list = {}
    for i = 1, n do list[i] = { name = "P" .. i, user_id = "u" .. i } end
    return ok("alice", "create", { name = "Online Cup", format = "single", options = options or { best_of = 3 },
        entrants = list, venue = venue_settings or { online_calls = "all" } }).id
end

-- The online call of set in the stored venue.
function online_call(id, set)
    for _, c in ipairs(venue_record(id).calls) do if c.online and (set == nil or c.set == set) then return c end end
end

function stored_set(id, set)
    for _, x in ipairs(store["ikemen_tournament/" .. id .. "/"].value.sets) do if x.id == set then return x end end
end

function ready_p(user, id, c, fields)
    local p = { id = id, set = c.set, gen = c.gen }
    for k, x in pairs(fields or {}) do p[k] = x end
    return call(user, "ready", p)
end

-- The sessions made since mark.
function sessions(mark)
    local out = {}
    for i = (mark or 0) + 1, #created do
        if created[i].module == "ikemen_session" then out[#out + 1] = created[i] end
    end
    return out
end

-- Both players of call c ready: returns the session made.
function both_ready(id, c, fields)
    local mark = #created
    ok(user_of(c.a), "ready", { id = id, set = c.set, gen = c.gen, here = true })
    ok(user_of(c.b), "ready", { id = id, set = c.set, gen = c.gen, here = true })
    local made = sessions(mark)
    check(#made == 1, "%d sessions made", #made)
    return made[1]
end

-- No notification carries a user id (u1..u9) or is persistent.
function no_user_ids()
    for _, x in ipairs(sent_notes) do
        check(x.persistent == false, "persistent %s", x.subject)
        local text = nk.json_encode(x.content)
        check(not text:find('"u%d"'), "%s carries a user id: %s", x.subject, text)
    end
end

-- Every collection written is a tournament one.
function only_tournament_writes()
    for k in pairs(written) do
        check(k:find("^ikemen_tournament") ~= nil, "written outside the tournament collections: %s", k)
    end
end
`

func tournamentOnlineHarness(t *testing.T) *luaHarness {
	h := tournamentClaimHarness(t)
	h.run(t, tournamentOnlinePrelude)
	return h
}

// Online calls from the start: both players ready make exactly one
// session with the right params; a second ready makes no other; a stale
// gen answers superseded; failed puts the call back; test AI only when
// the tournament and the server allow it; the live score.
func TestTournamentOnlineReady(t *testing.T) {
	h := tournamentOnlineHarness(t)
	h.run(t, `
written = {}
-- alice runs several of these events at once (not the subject here; see
-- tournament_running_test.go): no running slot.
ENV.IKEMEN_TOURNAMENT_RUNNING = "0"
denied(3, "venue takes online_calls and host", "alice", "create", { name = "X", venue = { auto_call = false } })
denied(3, "online_calls must be off, all or overflow", "alice", "create", { name = "X", venue = { online_calls = "web" } })
local id = online_event(4, { best_of = 5 }, { online_calls = "all", host = "b" })
ok("alice", "update", { id = id, rules = { rounds = 3, switch_sides = true } })
check(venue_record(id).settings.online_calls == "all" and venue_record(id).settings.host == "b", "create venue")
local mark = #sent_notes
ok("alice", "start", { id = id })
local c = online_call(id, "W1-1")
check(c and c.state == "called" and c.best_of == 5 and c.rules.rounds == 3 and c.sides.switch, "call %s", nk.json_encode(c))
local ua, ub = user_of(c.a), user_of(c.b)
local na = notes(ua, 4111, mark)
check(#na == 1 and na[1].content.online == true and na[1].content.setup == nil and na[1].content.set == c.set, "4111 %s",
    nk.json_encode(na))
check(#notes(ub, 4111, mark) == 1, "4111 to b")

-- Who may send what.
denied(7, "approved setup", "zed", "ready", { id = id, set = c.set, gen = c.gen, here = true })
denied(3, "unknown field a_here", ua, "ready", { id = id, set = c.set, gen = c.gen, a_here = true })
denied(3, "failed must be", ua, "ready", { id = id, set = c.set, gen = c.gen, failed = "lag" })
denied(3, "here must be true or false", ua, "ready", { id = id, set = c.set, gen = c.gen, here = 1 })
local r = ok(ua, "ready", { id = id, set = c.set, gen = c.gen + 100, here = true })
check(r.result == "superseded" and r.reason == "changed", "stale gen %s", nk.json_encode(r))
local other = online_call(id, "W1-2")
r = ok(ua, "ready", { id = id, set = other.set, gen = other.gen, here = true })
check(r.result == "superseded", "another's call %s", nk.json_encode(r))

-- One ready: no session yet.
local made = #created
r = ok(ua, "ready", { id = id, set = c.set, gen = c.gen, here = true })
check(r.result == "ok" and r.call.online and r.call.here.mine and not r.call.here.theirs and r.call.peer == ub
    and #sessions(made) == 0, "first ready %s", nk.json_encode(r))
-- The other: exactly one session.
mark = #sent_notes
r = ok(ub, "ready", { id = id, set = c.set, gen = c.gen, here = true })
local list = sessions(made)
check(#list == 1, "sessions %d", #list)
local p = list[1].params
check(p.mode == "tournament" and p.tournament.id == id and p.tournament.set == c.set and p.tournament.gen == c.gen
    and p.ranked_best_of == "5" and p.ranked_switch_sides == "true" and p.ranked_winner_keeps_selection == "false"
    and p.ranked_rules.rounds == 3 and p.ranked_rules.switch_sides == nil and p.test_ai == nil, "params %s", nk.json_encode(p))
-- The host (b) first.
check(p.expected_users[1].presence.user_id == ub and p.expected_users[2].presence.user_id == ua, "expected %s",
    nk.json_encode(p.expected_users))
c = online_call(id, "W1-1")
check(c.state == "playing" and c.session == list[1].id and r.call.session == list[1].id, "stored %s", nk.json_encode(c))
check(#notes(ua, 4115, mark) == 1 and #notes(ub, 4115, mark) == 1 and notes(ua, 4115, mark)[1].content.gen == c.gen,
    "4115 %s", nk.json_encode(sent_notes))
-- More readies make no other session.
ok(ua, "ready", { id = id, set = c.set, gen = c.gen, here = true })
ok(ub, "ready", { id = id, set = c.set, gen = c.gen, here = true })
check(#sessions(made) == 1, "a second session")

-- The live score: s.games and the call's games; the board and desk show it.
ok(ua, "ready", { id = id, set = c.set, gen = c.gen, score = { 1, 0 } })
check(stored_set(id, c.set).games[1] == 1 and online_call(id, c.set).games[1] == 1, "score")
local board = ok("zed", "floor", { id = id, as = "board" })
check(find(board.on_setups, function(x) return x.set == c.set end).games[1] == 1, "board games")
denied(3, "score must be", ua, "ready", { id = id, set = c.set, gen = c.gen, score = { 1 } })

-- failed names the session it is about.
denied(3, "failed and session go together", ua, "ready", { id = id, set = c.set, gen = c.gen, failed = "p2p" })
denied(3, "failed and session go together", ua, "ready", { id = id, set = c.set, gen = c.gen, session = c.session })
denied(3, "session must be the id", ua, "ready", { id = id, set = c.set, gen = c.gen, failed = "p2p", session = 5 })
local first = c.session
-- Another session's report changes nothing.
ok(ua, "ready", { id = id, set = c.set, gen = c.gen, failed = "p2p", session = "match-old" })
check(online_call(id, "W1-1").state == "playing" and online_call(id, "W1-1").failed == nil, "another session's failure")
-- One player alone, the session still running: the call keeps playing
-- (READY does nothing while it plays), and its session's evidence still counts.
ok(ua, "ready", { id = id, set = c.set, gen = c.gen, failed = "cancel", session = first })
ok(ua, "ready", { id = id, set = c.set, gen = c.gen, here = true })
c = online_call(id, "W1-1")
check(c.state == "playing" and c.session == first and c.attempts == 0 and c.failed.a and not c.failed.b, "one failure %s",
    nk.json_encode(c))
-- Both players: back to called, an attempt, no session; a new session after.
ok(ub, "ready", { id = id, set = c.set, gen = c.gen, failed = "p2p", session = first })
c = online_call(id, "W1-1")
check(c.state == "called" and c.attempts == 1 and c.session == nil and c.failed == nil and not c.a_here and not c.b_here,
    "failed %s", nk.json_encode(c))
both_ready(id, c)
local second = online_call(id, "W1-1").session
check(second ~= nil and second ~= first, "second session stored")
-- A late report about the first session leaves the second alone.
ok(ua, "ready", { id = id, set = c.set, gen = c.gen, failed = "p2p", session = first })
ok(ub, "ready", { id = id, set = c.set, gen = c.gen, failed = "p2p", session = first })
check(online_call(id, "W1-1").state == "playing" and online_call(id, "W1-1").session == second, "a late report %s",
    nk.json_encode(online_call(id, "W1-1")))
-- One report is enough once the session is gone.
running[second] = nil
now_ms = now_ms + 6000
ok(ub, "ready", { id = id, set = c.set, gen = c.gen, failed = "session_failed", session = second })
check(online_call(id, "W1-1").state == "called" and online_call(id, "W1-1").attempts == 2, "gone session %s",
    nk.json_encode(online_call(id, "W1-1")))
-- Three failures: the desk is asked.
both_ready(id, c)
local third = online_call(id, "W1-1").session
ok(ua, "ready", { id = id, set = c.set, gen = c.gen, failed = "p2p", session = third })
ok(ub, "ready", { id = id, set = c.set, gen = c.gen, failed = "p2p", session = third })
check(online_call(id, "W1-1").attempts == 3, "three attempts")
local o = ok("alice", "floor", { id = id })
check(find(o.attention, function(a) return a.kind == "noconnect" and a.set == c.set end), "noconnect %s",
    nk.json_encode(o.attention))
-- The organiser resets the session: attempts forgotten.
ok("alice", "call", { id = id, action = "reset_session", set = c.set })
check(online_call(id, "W1-1").attempts == 0 and online_call(id, "W1-1").state == "called", "reset")
denied(9, "has no online call", "alice", "call", { id = id, action = "reset_session", set = "W2-1" })

-- Test AI: refused unless the option and the server allow it.
c = online_call(id, "W1-2")
denied(7, "Test AI is not allowed", user_of(c.a), "ready", { id = id, set = c.set, gen = c.gen, here = true, test_ai = 4 })
local ai = online_event(2, { best_of = 3, test_ai = true })
ok("alice", "start", { id = ai })
local ac = online_call(ai)
denied(7, "Test AI is not allowed", user_of(ac.a), "ready", { id = ai, set = ac.set, gen = ac.gen, here = true, test_ai = 4 })
ENV.IKEMEN_TEST_AI = "all"
denied(3, "test_ai must be a level", user_of(ac.a), "ready", { id = ai, set = ac.set, gen = ac.gen, here = true, test_ai = 9 })
ok(user_of(ac.a), "ready", { id = ai, set = ac.set, gen = ac.gen, here = true, test_ai = 4 })
check(online_call(ai).test_ai.a == 4, "level kept %s", nk.json_encode(online_call(ai)))
local before = #created
ok(user_of(ac.b), "ready", { id = ai, set = ac.set, gen = ac.gen, here = true })
local s = sessions(before)[1]
check(s and s.params.test_ai == true and s.params.mode == "tournament", "test AI session %s", nk.json_encode(s.params))
ENV.IKEMEN_TEST_AI = nil

-- A player with no call of this event.
local plain = event(2)
r = ok("u1", "ready", { id = plain, set = "W1-1", gen = 1, here = true })
check(r.result == "superseded", "no online call %s", nk.json_encode(r))
no_user_ids()
only_tournament_writes()
`)
}

// Claims of online sets: agreement records by players; disagreement is
// disputed and ends the call disputed; one claim asks the other player
// (4116) and counts by auto after confirm_seconds only when a game was
// played; REPORT A PROBLEM; a late different claim is a conflict.
func TestTournamentOnlineClaims(t *testing.T) {
	h := tournamentOnlineHarness(t)
	h.run(t, `
written = {}
-- alice runs several of these events at once (not the subject here; see
-- tournament_running_test.go): no running slot.
ENV.IKEMEN_TOURNAMENT_RUNNING = "0"
local id = online_event(8, { best_of = 3, confirm_seconds = 60 })
ok("alice", "update", { id = id, admins = { "adam" } })
ok("alice", "start", { id = id })
local c1, c2, c3, c4 = online_call(id, "W1-1"), online_call(id, "W1-2"), online_call(id, "W1-3"), online_call(id, "W1-4")

-- Agreement: recorded by the players; the call ends recorded; 4117 to both.
local mark = #sent_notes
check(claim_ok(user_of(c1.a), id, c1, { winner = "a", scores = { 2, 1 } }).result == "waiting", "first claim")
local n = notes(user_of(c1.b), 4116, mark)
check(#n == 1 and n[1].content.set == c1.set and n[1].content.gen == c1.gen and n[1].content.confirm_in == nil,
    "4116 %s", nk.json_encode(n))
check(#notes(user_of(c1.a), 4116, mark) == 0, "4116 to the claimer")
check(claim_ok(user_of(c1.b), id, c1, { winner = "a", scores = { 2, 1 } }).result == "recorded", "agreeing claim")
local s1 = stored_set(id, c1.set)
check(s1.status == "done" and s1.by == "players" and s1.scores[1] == 2, "recorded %s", nk.json_encode(s1))
check(venue_record(id).ended["o:" .. c1.set].reason == "recorded" and online_call(id, c1.set) == nil, "ended")
local r1 = notes(user_of(c1.a), 4117, mark)
check(#r1 == 1 and r1[1].content.result == "recorded" and r1[1].content.by == "players" and
    #notes(user_of(c1.b), 4117, mark) == 1, "4117 %s", nk.json_encode(r1))

-- Disagreement: disputed by the players, the call ends disputed, 4113.
mark = #sent_notes
claim_ok(user_of(c2.a), id, c2, { winner = "a" })
check(claim_ok(user_of(c2.b), id, c2, { winner = "b" }).result == "disputed", "disagreeing claim")
local s2 = stored_set(id, c2.set)
check(s2.disputed and s2.dispute.by == "players" and s2.dispute.gen == c2.gen, "dispute %s", nk.json_encode(s2.dispute))
check(venue_record(id).ended["o:" .. c2.set].reason == "disputed", "ended %s", nk.json_encode(venue_record(id).ended))
check(#notes("alice", 4113, mark) == 1 and #notes("adam", 4113, mark) == 1, "4113")
check(notes(user_of(c2.a), 4117, mark)[1].content.result == "disputed", "4117 disputed")
local o = ok("alice", "floor", { id = id })
local dsp = find(o.attention, function(a) return a.kind == "disputed" and a.set == c2.set end)
check(dsp and dsp.by == "players", "desk dispute %s", nk.json_encode(dsp))

-- REPORT A PROBLEM: a player's dispute of an online set; repeats are kept.
claim_ok(user_of(c3.a), id, c3, { winner = "a", scores = { 2, 0 } })
mark = #sent_notes
local d = claim_ok(user_of(c3.b), id, c3, { winner = "a", scores = { 2, 0 }, disputed = true })
check(d.result == "disputed", "player dispute %s", nk.json_encode(d))
local s3 = stored_set(id, c3.set)
check(s3.dispute.by == "player" and s3.dispute.entrant == c3.b, "player dispute %s", nk.json_encode(s3.dispute))
check(#notes("alice", 4113, mark) == 1, "4113 for a player's dispute")
d = claim_ok(user_of(c3.b), id, c3, { winner = "a", scores = { 2, 0 }, disputed = true })
check(d.result == "disputed" and d.already, "repeat %s", nk.json_encode(d))

-- One claim, a game played: counts by auto after confirm_seconds; not
-- before; not without a game played.
local w4 = claim_ok(user_of(c4.b), id, c4, { winner = "b", scores = { 0, 2 } })
check(w4.result == "waiting", "c4 claim")
local pv = ok(user_of(c4.a), "floor", { id = id, as = "player" })
check(pv.claim and pv.claim.theirs.winner == "b" and pv.claim.theirs.scores[2] == 2 and pv.claim.mine == nil
    and pv.claim.confirm_in == nil, "claim panel %s", nk.json_encode(pv.claim))
now_ms = now_ms + 61000
ok("zed", "floor", { id = id, as = "board" })
check(stored_set(id, c4.set).status == "ready", "counted without a game played")
-- The session says a game was played.
local cc4 = online_call(id, c4.set)
cc4.session = "match-x"
running["match-x"] = "ikemen_session"
check(tournament.note_session({ env = ENV }, id, c4.set, c4.gen, "played", user_of(c4.a), "match-x"), "played noted")
-- The next poll (any poll) runs the timer: the claim counts.
pv = ok(user_of(c4.a), "floor", { id = id, as = "player" })
check(pv.claim == nil and pv.call == nil and pv.last.set == c4.set and pv.last.by == "auto", "after %s", nk.json_encode(pv))
local s4 = stored_set(id, c4.set)
check(s4.status == "done" and s4.by == "auto" and s4.winner == c4.b, "auto %s", nk.json_encode(s4))

-- A late claim of the other winner: a conflict for the organisers, once.
mark = #sent_notes
local late = claim_ok(user_of(c4.a), id, c4, { winner = "a", scores = { 2, 1 } })
check(late.result == "superseded" and late.reason == "recorded" and late.winner == "b", "late %s", nk.json_encode(late))
check(#venue_record(id).conflicts == 1 and venue_record(id).conflicts[1].entrant == c4.a, "conflicts %s",
    nk.json_encode(venue_record(id).conflicts))
check(#notes("alice", 4113, mark) == 1 and notes("alice", 4113, mark)[1].content.conflict == true, "conflict 4113")
claim_ok(user_of(c4.a), id, c4, { winner = "a", scores = { 2, 1 } })
check(#venue_record(id).conflicts == 1 and #notes("alice", 4113, mark) == 1, "conflict twice")
-- The same claim as the result is no conflict.
claim_ok(user_of(c4.b), id, c4, { winner = "b", scores = { 0, 2 } })
check(#venue_record(id).conflicts == 1, "an agreeing late claim")
o = ok("alice", "floor", { id = id })
check(find(o.attention, function(a) return a.kind == "conflict" and a.set == c4.set end), "conflict row")
ok("alice", "call", { id = id, action = "dismiss", conflict = c4.set })
check(#venue_record(id).conflicts == 0, "dismissed")
denied(9, "no conflict", "alice", "call", { id = id, action = "dismiss", conflict = c4.set })
-- Not before the window: a game played first, then one claim.
local w = online_event(2, { best_of = 3, confirm_seconds = 60 })
ok("alice", "start", { id = w })
local m = both_ready(w, online_call(w))
local wc = online_call(w)
check(tournament.note_session({ env = ENV }, w, wc.set, wc.gen, "played", user_of(wc.a), m.id), "played")
claim_ok(user_of(wc.a), w, wc, { winner = "a" })
check(#notes(user_of(wc.b), 4116)[1] ~= nil and notes(user_of(wc.b), 4116)[1].content.confirm_in == 60, "4116 confirm_in %s",
    nk.json_encode(notes(user_of(wc.b), 4116)))
now_ms = now_ms + 59000
ok("zed", "floor", { id = w, as = "board" })
check(stored_set(w, wc.set).status == "ready", "counted before the window")
now_ms = now_ms + 2000
ok("zed", "floor", { id = w, as = "board" })
check(stored_set(w, wc.set).status == "done" and stored_set(w, wc.set).by == "auto", "after the window")
-- REPORT A PROBLEM just too late: a conflict for the organisers too.
mark = #sent_notes
local lated = claim_ok(user_of(wc.b), w, wc, { winner = "b", disputed = true })
check(lated.result == "superseded" and lated.reason == "recorded" and lated.winner == "a", "late dispute %s",
    nk.json_encode(lated))
local wcf = venue_record(w).conflicts
check(#wcf == 1 and wcf[1].entrant == wc.b and wcf[1].winner == "b" and wcf[1].disputed == true, "late dispute row %s",
    nk.json_encode(wcf))
check(#notes("alice", 4113, mark) == 1 and notes("alice", 4113, mark)[1].content.conflict == true, "late dispute 4113")
local wrow = find(ok("alice", "floor", { id = w }).attention, function(a) return a.kind == "conflict" end)
check(wrow and wrow.disputed == true and wrow.winner == "b", "late dispute desk %s", nk.json_encode(wrow))
-- A dispute from a player without an online call is still refused.
local plain = event(2)
ok("alice", "start", { id = plain })
local ps = ok("alice", "get", { id = plain }).sets[1]
denied(3, "organisers settle disputes", user_of(ps.a), "claim", { id = plain, set = ps.id, gen = ps.gen, winner = "a",
    disputed = true })
no_user_ids()
only_tournament_writes()
`)
}

// A game counts as played when both players' games sent a live score of
// at least one game from the call's current session (a set's games go
// straight back to select, with no rematch choice): one game's score, a
// 0-0, a score without the session or from an earlier one never count.
// Played, a single claim counts by auto after confirm_seconds and a gone
// session with no claim asks the desk (noresult) rather than calling the
// set again; going back to called forgets the evidence.
func TestTournamentOnlinePlayedByScores(t *testing.T) {
	h := tournamentOnlineHarness(t)
	h.run(t, `
written = {}
local id = online_event(2, { best_of = 3, confirm_seconds = 60 })
ok("alice", "start", { id = id })
local c = online_call(id)
local ua, ub = user_of(c.a), user_of(c.b)
local m = both_ready(id, c)
local function score(user, s, session)
    return ok(user, "ready", { id = id, set = c.set, gen = c.gen, score = s, session = session })
end
denied(3, "failed and session go together", ua, "ready", { id = id, set = c.set, gen = c.gen, session = m.id })
-- Not evidence: a 0-0, a score without the session, one from another session.
score(ua, { 0, 0 }, m.id)
score(ub, { 0, 0 }, m.id)
check(not online_call(id).played, "0-0 counted")
score(ua, { 1, 0 })
score(ub, { 1, 0 }, "match-old")
check(not online_call(id).played, "a score without the session, or from another, counted %s", nk.json_encode(online_call(id)))
-- One game alone, however often: not played.
score(ua, { 1, 0 }, m.id)
score(ua, { 2, 0 }, m.id)
local cc = online_call(id)
check(not cc.played and cc.scored.a and not cc.scored.b and cc.scored.session == m.id, "one game %s", nk.json_encode(cc))
check(stored_set(id, c.set).games[1] == 2, "the live score still kept")
-- A claim now has no confirm_in: no game played.
claim_ok(ua, id, c, { winner = "a" })
local o = ok("alice", "floor", { id = id })
local cl = find(o.attention, function(a) return a.kind == "claimed" and a.set == c.set end)
check(cl and cl.confirm_in == nil, "claimed before evidence %s", nk.json_encode(cl))
-- The other game's score: played.
score(ub, { 1, 0 }, m.id)
check(online_call(id).played == true, "both games' scores %s", nk.json_encode(online_call(id)))
o = ok("alice", "floor", { id = id })
cl = find(o.attention, function(a) return a.kind == "claimed" and a.set == c.set end)
local row = find(o.calls, function(x) return x.set == c.set end)
check(cl and cl.confirm_in ~= nil and row.played == true, "claimed after evidence %s / %s", nk.json_encode(cl), nk.json_encode(row))
-- The opponent's game is gone: the one claim counts by auto after the window.
running[m.id] = nil
now_ms = now_ms + 61000
ok("zed", "floor", { id = id, as = "board" })
local s = stored_set(id, c.set)
check(s.status == "done" and s.by == "auto" and s.winner == c.a, "auto %s", nk.json_encode(s))

-- Played, then the session is gone with no claim: the desk is asked
-- (noresult), the call is not called again.
local id2 = online_event(2, { best_of = 3, confirm_seconds = 60 })
ok("alice", "start", { id = id2 })
local c2 = online_call(id2)
local m2 = both_ready(id2, c2)
ok(user_of(c2.a), "ready", { id = id2, set = c2.set, gen = c2.gen, score = { 0, 1 }, session = m2.id })
ok(user_of(c2.b), "ready", { id = id2, set = c2.set, gen = c2.gen, score = { 0, 1 }, session = m2.id })
running[m2.id] = nil
now_ms = now_ms + 6000
o = ok("alice", "floor", { id = id2 })
check(online_call(id2).state == "playing" and online_call(id2).session == m2.id, "played session called again %s",
    nk.json_encode(online_call(id2)))
check(find(o.attention, function(a) return a.kind == "noresult" and a.set == c2.set end), "noresult %s",
    nk.json_encode(o.attention))
-- The organiser resets it: the evidence goes with the session.
ok("alice", "call", { id = id2, action = "reset_session", set = c2.set })
local rc = online_call(id2)
check(rc.state == "called" and rc.played == false and rc.scored == nil, "reset %s", nk.json_encode(rc))
-- A score of the old session after the reset is no evidence for the next.
local m3 = both_ready(id2, rc)
ok(user_of(c2.a), "ready", { id = id2, set = c2.set, gen = c2.gen, score = { 0, 1 }, session = m2.id })
ok(user_of(c2.b), "ready", { id = id2, set = c2.set, gen = c2.gen, score = { 0, 1 }, session = m2.id })
check(not online_call(id2).played and online_call(id2).scored == nil, "old session's scores %s", nk.json_encode(online_call(id2)))
-- Half the evidence in one session, the other half in the next: nothing.
ok(user_of(c2.a), "ready", { id = id2, set = c2.set, gen = c2.gen, score = { 1, 0 }, session = m3.id })
ok(user_of(c2.a), "ready", { id = id2, set = c2.set, gen = c2.gen, failed = "p2p", session = m3.id })
ok(user_of(c2.b), "ready", { id = id2, set = c2.set, gen = c2.gen, failed = "p2p", session = m3.id })
check(online_call(id2).state == "called" and online_call(id2).scored == nil, "failed %s", nk.json_encode(online_call(id2)))
local m4 = both_ready(id2, online_call(id2))
ok(user_of(c2.b), "ready", { id = id2, set = c2.set, gen = c2.gen, score = { 1, 0 }, session = m4.id })
check(not online_call(id2).played, "evidence carried over a new session %s", nk.json_encode(online_call(id2)))
-- Unplayed and gone: back to called, as before.
running[m4.id] = nil
now_ms = now_ms + 6000
ok("zed", "floor", { id = id2, as = "board" })
check(online_call(id2).state == "called" and online_call(id2).session == nil, "lost %s", nk.json_encode(online_call(id2)))
-- A new call of the set starts with no evidence.
local m5 = both_ready(id2, online_call(id2))
ok(user_of(c2.a), "ready", { id = id2, set = c2.set, gen = c2.gen, score = { 1, 0 }, session = m5.id })
ok(user_of(c2.b), "ready", { id = id2, set = c2.set, gen = c2.gen, score = { 1, 0 }, session = m5.id })
check(online_call(id2).played == true, "played")
ok("alice", "call", { id = id2, action = "settings", settings = { auto_call = false } })
ok("alice", "call", { id = id2, action = "uncall", set = c2.set })
ok("alice", "call", { id = id2, action = "call", set = c2.set, online = true })
local nc = online_call(id2)
check(nc.played == false and nc.scored == nil and nc.session == nil, "new call %s", nk.json_encode(nc))
no_user_ids()
only_tournament_writes()
`)
}

// The server's timers on polls: the automatic no-show only with one side
// here (4118 auto to the absent player), the late notice without it
// (once), and a lost session's call back to called.
func TestTournamentOnlineTimers(t *testing.T) {
	h := tournamentOnlineHarness(t)
	h.run(t, `
written = {}
-- alice runs several of these events at once (not the subject here; see
-- tournament_running_test.go): no running slot.
ENV.IKEMEN_TOURNAMENT_RUNNING = "0"
-- auto_no_show: neither here is never automatic; one here is.
local id = online_event(4, { best_of = 3, auto_no_show = true })
ok("alice", "call", { id = id, action = "settings", settings = { noshow_seconds = 60 } })
ok("alice", "start", { id = id })
local c1, c2 = online_call(id, "W1-1"), online_call(id, "W1-2")
ok(user_of(c1.a), "ready", { id = id, set = c1.set, gen = c1.gen, here = true })
now_ms = now_ms + 59000
ok("zed", "floor", { id = id, as = "board" })
check(stored_set(id, c1.set).status == "ready", "no-show early")
local mark = #sent_notes
now_ms = now_ms + 2000
ok("zed", "floor", { id = id, as = "board" })
local s1 = stored_set(id, c1.set)
check(s1.status == "done" and s1.kind == "no_show" and s1.by == "auto" and s1.winner == c1.a, "auto no-show %s",
    nk.json_encode(s1))
local n = notes(user_of(c1.b), 4118, mark)
check(#n == 1 and n[1].content.auto == true and n[1].content.set == c1.set, "4118 %s", nk.json_encode(n))
check(#notes(user_of(c1.a), 4118, mark) == 0, "4118 to the player here")
check(stored_set(id, c2.set).status == "ready", "neither here: no-show")
local o = ok("alice", "floor", { id = id })
check(find(o.attention, function(a) return a.kind == "late" and a.set == c2.set and #a.missing == 2 end), "late row %s",
    nk.json_encode(o.attention))

-- Without auto_no_show: the absent player is told once.
local id2 = online_event(2, { best_of = 3 })
ok("alice", "call", { id = id2, action = "settings", settings = { noshow_seconds = 60 } })
ok("alice", "start", { id = id2 })
local c = online_call(id2)
ok(user_of(c.b), "ready", { id = id2, set = c.set, gen = c.gen, here = true })
mark = #sent_notes
now_ms = now_ms + 61000
ok(user_of(c.b), "floor", { id = id2, as = "player" })
ok(user_of(c.b), "floor", { id = id2, as = "player" })
n = notes(user_of(c.a), 4118, mark)
check(#n == 1 and n[1].content.auto == false, "late 4118 %s", nk.json_encode(n))
check(stored_set(id2, c.set).status == "ready", "nothing automatic")
-- The desk sees who is present.
o = ok("alice", "floor", { id = id2 })
local row = find(o.calls, function(x) return x.set == c.set end)
check(row.online and row.present.b and not row.present.a and row.here.b, "presence %s", nk.json_encode(row))

-- A lost session: made, never joined, gone: the call goes back to called.
local m = both_ready(id2, online_call(id2))
check(online_call(id2).state == "playing", "playing")
running[m.id] = nil
ok("zed", "floor", { id = id2, as = "board" })
check(online_call(id2).state == "playing", "lost before the cache expired")
now_ms = now_ms + 6000
ok("zed", "floor", { id = id2, as = "board" })
c = online_call(id2)
check(c.state == "called" and c.session == nil and c.attempts == 0, "lost %s", nk.json_encode(c))
-- A game played, then the session ends with no claim: the desk is asked.
m = both_ready(id2, c)
c = online_call(id2)
check(tournament.note_session({ env = ENV }, id2, c.set, c.gen, "played", user_of(c.a), m.id), "played")
running[m.id] = nil
now_ms = now_ms + 6000
o = ok("alice", "floor", { id = id2 })
check(online_call(id2).state == "playing", "noresult changed the call")
check(find(o.attention, function(a) return a.kind == "noresult" end), "noresult %s", nk.json_encode(o.attention))
no_user_ids()
only_tournament_writes()
`)
}

// The organiser's online calls and settings, the hidden draw in get and
// export, and the online call cap of the server (over all tournaments).
func TestTournamentOnlineOrganiser(t *testing.T) {
	h := tournamentOnlineHarness(t)
	h.run(t, `
written = {}
-- alice runs several of these events at once (not the subject here; see
-- tournament_running_test.go): no running slot.
ENV.IKEMEN_TOURNAMENT_RUNNING = "0"
local id = event(4)
ok("alice", "start", { id = id })
denied(3, "online_calls must be off, all or overflow", "alice", "call", { id = id, action = "settings",
    settings = { online_calls = "web" } })
denied(3, "host must be a or b", "alice", "call", { id = id, action = "settings", settings = { host = "c" } })
-- A manual online call (auto_call off keeps the rest uncalled).
ok("alice", "call", { id = id, action = "settings", settings = { auto_call = false, host = "b" } })
local mark = #sent_notes
local o = ok("alice", "call", { id = id, action = "call", set = "W1-1", online = true })
local row = find(o.calls, function(x) return x.set == "W1-1" end)
check(row and row.online and row.setup == nil and row.by == "organiser", "manual online %s", nk.json_encode(o.calls))
check(online_call(id, "W1-1").host == "b", "host")
check(#notes(user_of(online_call(id, "W1-1").a), 4111, mark) == 1, "4111")
denied(3, "an online call has no setup", "alice", "call", { id = id, action = "call", set = "W1-2", online = true, setup = "s1" })
denied(9, "called already", "alice", "call", { id = id, action = "call", set = "W1-1", online = true })
-- no_show, uncall work on online calls.
ok("alice", "call", { id = id, action = "uncall", set = "W1-1" })
check(online_call(id, "W1-1") == nil and venue_record(id).ended["o:W1-1"].reason == "uncalled", "uncall")
ok("alice", "call", { id = id, action = "call", set = "W1-2", online = true })
ok("alice", "call", { id = id, action = "no_show", set = "W1-2", absent = "a" })
check(stored_set(id, "W1-2").kind == "no_show" and venue_record(id).ended["o:W1-2"].reason == "organiser", "no_show")

-- The server's cap: IKEMEN_TOURNAMENT_ONLINE_CALLS=0 turns online sets off.
ENV.IKEMEN_TOURNAMENT_ONLINE_CALLS = "0"
local off = online_event(4)
ok("alice", "start", { id = off })
check(online_call(off) == nil, "online calls with the cap at 0")
denied(8, "at most 0 online sets", "alice", "call", { id = off, action = "call", set = "W1-1", online = true })
-- The cap is the server's, over all its tournaments.
ENV.IKEMEN_TOURNAMENT_ONLINE_CALLS = "2"
ENV.IKEMEN_TOURNAMENT_PER_ORGANISER = "0"
local function online_count(tid)
    local n = 0
    for _, x in ipairs(venue_record(tid).calls) do if x.online then n = n + 1 end end
    return n
end
local e1 = online_event(4)
ok("alice", "start", { id = e1 })
check(online_count(e1) == 2, "first event %d", online_count(e1))
local e2 = online_event(4)
ok("alice", "start", { id = e2 })
check(online_count(e2) == 0, "second event past the server's cap: %d", online_count(e2))
denied(8, "at most 2 online sets", "alice", "call", { id = e2, action = "call", set = "W1-1", online = true })
-- Room on the server: the second event's desk poll calls a held set
-- (the first event's count read from storage when the cache lost it).
ok("alice", "call", { id = e1, action = "uncall", set = "W1-1" })
cache["ikemen_tonline:" .. e1] = nil
ok("alice", "floor", { id = e2 })
check(online_count(e2) == 1 and online_count(e1) == 1, "after room: %d and %d", online_count(e2), online_count(e1))
-- A deleted event's calls no longer count.
ok("alice", "delete", { id = e1 })
ok("alice", "floor", { id = e2 })
check(online_count(e2) == 2, "after the delete: %d", online_count(e2))
ok("alice", "delete", { id = e2 })
ENV.IKEMEN_TOURNAMENT_ONLINE_CALLS = nil
ENV.IKEMEN_TOURNAMENT_PER_ORGANISER = nil

-- The hidden draw: get and export as a player.
local r = online_event(8, { best_of = 3, redraw = true, seed = "x" }, { online_calls = "off" })
ok("alice", "start", { id = r })
for _ = 1, 4 do
    local v = ok("alice", "get", { id = r })
    local s = find(v.sets, function(x) return x.status == "ready" end)
    ok("alice", "report", { id = r, set = s.id, winner = "a" })
end
local pv = ok("u1", "get", { id = r })
local hidden = find(pv.sets, function(x) return x.hidden end)
check(hidden and hidden.a == nil and hidden.b == nil, "player get %s", nk.json_encode(pv.sets))
check(type(pv.since) == "string" and pv.since:find("/", 1, true), "since %s", tostring(pv.since))
check(find(ok("alice", "get", { id = r }).sets, function(x) return x.hidden end) == nil, "organiser get hidden")
denied(7, "keeps the draw hidden", "u1", "export", { id = r })
check(ok("alice", "export", { id = r }).json ~= nil, "organiser export")
-- Once called, the set shows to the players.
ok("alice", "call", { id = r, action = "call", set = hidden.id, online = true })
local after = ok("u1", "get", { id = r, since = pv.since })
check(after.unchanged == nil, "since did not follow the call")
check(find(after.sets, function(x) return x.id == hidden.id end).hidden == nil, "called set still hidden")
no_user_ids()
only_tournament_writes()
`)
}

// TestTournamentPhase3Documented: nakama/README.md has a phase 3 section
// that names the new RPC fields, runtime.env values, notification
// subjects and codes, and the session's "tournament" mode; the module
// header names the new settings; the phase 2 section no longer calls
// online sets a later phase.
func TestTournamentPhase3Documented(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	readme := string(b)
	i := strings.Index(readme, "## Tournaments (phase 3): online sets")
	if i < 0 {
		t.Fatal("README.md has no phase 3 section")
	}
	end := strings.Index(readme[i:], "\n## Server modules")
	if end < 0 {
		t.Fatal("the phase 3 section does not end before Server modules")
	}
	section := readme[i : i+end]
	for _, n := range []string{
		"online_calls", "overflow", "host", "here", "test_ai", "failed", "score", "disputed: true", "confirm_in",
		"conflict", "reset_session", "dismiss", "online: true", "venue: {online_calls, host}", "gf_best_of",
		"hide_opponents", "confirm_seconds", "auto_no_show", "noconnect", "noresult", "unlinked", "peer",
		"present", "IKEMEN_TOURNAMENT_ONLINE_CALLS", "IKEMEN_TOURNAMENT_PLAYER_SEEN_SECONDS",
		"ikemen_tournament_session", "ikemen_tournament_claimed", "ikemen_tournament_result",
		"ikemen_tournament_late", "ikemen_tournament_site", "4115", "4116", "4117", "4118", "4119",
		"mode `tournament`", "by: \"auto\"", "The organiser keeps the draw hidden",
	} {
		if !strings.Contains(section, n) {
			t.Errorf("README.md's phase 3 section does not name %s", n)
		}
	}
	if !strings.Contains(readme, "A session's `mode` is `ranked`, `unranked` or `tournament`") {
		t.Error("the sessions section does not name the tournament mode")
	}
	if strings.Contains(readme, "are a later phase") {
		t.Error("README.md still calls online tournament sets a later phase")
	}
	if strings.Contains(readme, "4115 to 4119 are kept for phase 3") {
		t.Error("README.md still keeps 4115 to 4119 for phase 3")
	}
	header, err := os.ReadFile("ikemen_tournament.lua")
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"IKEMEN_TOURNAMENT_ONLINE_CALLS", "IKEMEN_TOURNAMENT_PLAYER_SEEN_SECONDS"} {
		if !strings.Contains(readme[:i], "| `"+n+"` |") {
			t.Errorf("README.md's tournament settings table leaves out %s", n)
		}
		if !strings.Contains(string(header), n) {
			t.Errorf("ikemen_tournament.lua's header leaves out %s", n)
		}
	}
	// The module's notification subjects are the README's.
	h := tournamentRPCHarness(t)
	h.run(t, `
for what, n in pairs(tournament.NOTIFY) do
    check(n.code >= 4110 and n.code <= 4119, "%s code %d", what, n.code)
end
check(tournament.NOTIFY.session.code == 4115 and tournament.NOTIFY.claimed.code == 4116
    and tournament.NOTIFY.result.code == 4117 and tournament.NOTIFY.late.code == 4118
    and tournament.NOTIFY.site.code == 4119, "phase 3 codes")
`)
	for _, sub := range []string{"ikemen_tournament_session", "ikemen_tournament_claimed", "ikemen_tournament_result",
		"ikemen_tournament_late", "ikemen_tournament_site"} {
		if !strings.Contains(string(header), `"`+sub+`"`) {
			t.Errorf("ikemen_tournament.lua does not send %s", sub)
		}
	}
}

// TestTournamentSeriesDocumented: nakama/README.md has a phase 4 section
// after phase 3 and before Server modules that names the series RPCs and
// the schedule's and series' fields; the tournament settings table has
// phase 4's settings (and the changed per-host cap), and the module
// header names them.
func TestTournamentSeriesDocumented(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	readme := string(b)
	p3 := strings.Index(readme, "## Tournaments (phase 3): online sets")
	i := strings.Index(readme, "## Tournaments (phase 4): schedules and series")
	if p3 < 0 || i < 0 || i < p3 {
		t.Fatal("README.md has no phase 4 section after phase 3")
	}
	end := strings.Index(readme[i:], "\n## Server modules")
	if end < 0 {
		t.Fatal("the phase 4 section does not end before Server modules")
	}
	section := readme[i : i+end]
	for _, n := range []string{
		"ikemen_tournament_series_save", "ikemen_tournament_series_delete", "ikemen_tournament_series_get",
		"ikemen_tournament_series_list", "starts_at", "starts_in", "checkin_minutes", "features", "count_best",
		"points_table", "series_name", "ikemen_tournament_places", "upcoming", "This series has 64 events, the most it takes",
		"IKEMEN_TOURNAMENT_SERIES_PER_ORGANISER", "IKEMEN_TOURNAMENT_SERIES_MAX", "IKEMEN_TOURNAMENT_SCHEDULE_DAYS",
	} {
		if !strings.Contains(section, n) {
			t.Errorf("README.md's phase 4 section does not name %s", n)
		}
	}
	header, err := os.ReadFile("ikemen_tournament.lua")
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"IKEMEN_TOURNAMENT_RUNNING", "IKEMEN_TOURNAMENT_PER_ORGANISER", "IKEMEN_TOURNAMENT_SCHEDULE_DAYS",
		"IKEMEN_TOURNAMENT_SERIES_PER_ORGANISER", "IKEMEN_TOURNAMENT_SERIES_MAX"} {
		if !strings.Contains(readme[:p3], "| `"+n+"` |") {
			t.Errorf("README.md's tournament settings table leaves out %s", n)
		}
		if !strings.Contains(string(header), n) {
			t.Errorf("ikemen_tournament.lua's header leaves out %s", n)
		}
	}
	if !strings.Contains(readme[:p3], "| `IKEMEN_TOURNAMENT_PER_ORGANISER` | 10 |") {
		t.Error("README.md's settings table does not give the per-host cap's default of 10")
	}
	// The module registers the four series RPCs.
	h := tournamentRPCHarness(t)
	h.run(t, `
for _, id in ipairs({ "series_save", "series_delete", "series_get", "series_list" }) do
    check(rpcs["ikemen_tournament_" .. id] ~= nil, "%s is not registered", id)
end
`)
}
