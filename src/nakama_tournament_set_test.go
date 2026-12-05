package main

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	lua "github.com/yuin/gopher-lua"
)

// A tournament set keeps a and b as the server names them, starts with the
// host on side 1, claims "a" or "b" with the games in a/b order, and has
// no score after a forfeit before its last game. It is one set: no next
// set. Reset and a ranked Begin clear the kind.
func TestRankedSetTournamentKind(t *testing.T) {
	var r RankedSet
	ts := RankedSetTournament{ID: "t1", Set: "W1-1", Gen: 2}
	r.BeginTournament([2]string{"ua", "ub"}, RankedSetRules{BestOf: 3, SwitchSides: true}, ts, true, false)
	if !r.IsTournament() || r.Kind() != "tournament" || r.Tournament() != ts || r.Local() {
		t.Fatalf("kind %q tournament %+v local %v", r.Kind(), r.Tournament(), r.Local())
	}
	if r.PlayerForSide(1) != "ub" || r.PlayerForSide(2) != "ua" {
		t.Fatalf("host b: side 1 %q side 2 %q", r.PlayerForSide(1), r.PlayerForSide(2))
	}
	if _, ok := r.Claim(); ok {
		t.Fatal("a set not decided was claimed")
	}
	r.RecordMatch(1) // b wins on side 1, then the sides switch
	if r.PlayerForSide(1) != "ua" {
		t.Fatalf("after the switch side 1 is %q", r.PlayerForSide(1))
	}
	r.RecordMatch(1) // a wins on side 1, then the sides switch back
	if !r.RecordMatch(1) {
		t.Fatal("b's second win did not decide the set")
	}
	winner, scores, ok := r.ClaimTournament()
	if !ok || winner != "b" || len(scores) != 2 || scores[0] != 1 || scores[1] != 2 {
		t.Fatalf("claim %q %v %v, want b 1-2", winner, scores, ok)
	}
	if _, _, ok := r.ClaimTournament(); ok {
		t.Fatal("claimed twice")
	}
	if r.StartNextSet() {
		t.Fatal("a tournament set started a next set")
	}
	if tournamentSetID(ts) != "t:t1:W1-1:2" {
		t.Fatalf("set id %q", tournamentSetID(ts))
	}

	// A forfeit at 1-0: a wins, with no score (the server would refuse
	// 1-0 for a best of 3).
	r.BeginTournament([2]string{"ua", "ub"}, RankedSetRules{BestOf: 3}, ts, false, false)
	if r.PlayerForSide(1) != "ua" {
		t.Fatalf("host a: side 1 %q", r.PlayerForSide(1))
	}
	r.RecordMatch(2) // b leads 0-1
	r.Forfeit(1)     // b forfeits
	winner, scores, ok = r.ClaimTournament()
	if !ok || winner != "a" || scores != nil {
		t.Fatalf("forfeit claim %q %v %v, want a with no score", winner, scores, ok)
	}

	// A local set (a setup) is never claimed.
	r.BeginTournament([2]string{"e1", "e2"}, RankedSetRules{BestOf: 1}, ts, false, true)
	r.RecordMatch(1)
	if _, _, ok := r.ClaimTournament(); ok || !r.Local() {
		t.Fatal("a local set was claimed")
	}

	// A ranked set is not a tournament set, and is not claimed as one.
	r.Begin([2]string{"ua", "ub"}, RankedSetRules{BestOf: 1})
	if r.IsTournament() || r.Kind() != "" || r.Tournament() != (RankedSetTournament{}) || r.Local() {
		t.Fatalf("ranked Begin kept the tournament: %q %+v", r.Kind(), r.Tournament())
	}
	r.RecordMatch(1)
	if _, _, ok := r.ClaimTournament(); ok {
		t.Fatal("a ranked set was claimed as a tournament set")
	}
	r.BeginTournament([2]string{"ua", "ub"}, RankedSetRules{}, ts, true, true)
	r.Reset()
	if r.IsTournament() || r.Kind() != "" || r.Local() || r.Tournament() != (RankedSetTournament{}) {
		t.Fatal("Reset kept the tournament")
	}
}

// tournamentScriptState is a Lua state with the nakama API and a client
// signed in as user, in match (no socket: beginSet needs only the session
// and the match). The tournament queue is a fresh one whose sends go to
// the returned channel and are answered with answer.
func tournamentScriptState(t *testing.T, user, match string) (*lua.LState, chan nakamaTournamentClaim) {
	t.Helper()
	prevNakama, prevSet, prevFlag := sys.nakama, sys.rankedSet, sys.testAIFlag
	prevPath := rankedClaims.path
	prevQueue := tournamentClaims
	dir := t.TempDir()
	rankedClaims.path = filepath.Join(dir, "ranked_pending.json")
	sent := make(chan nakamaTournamentClaim, 8)
	tournamentClaims = &rankedClaimQueue{
		kind: prevQueue.kind, name: prevQueue.name, call: prevQueue.call, classify: prevQueue.classify,
		path: filepath.Join(dir, "tournament_claims.json"),
		send: func(c *rankedQueued) ([]byte, error) {
			sent <- c.tournamentClaim()
			return []byte(`{"result":"recorded","set":"x","gen":1}`), nil
		},
	}
	t.Cleanup(func() {
		sys.nakama, sys.rankedSet, sys.testAIFlag = prevNakama, prevSet, prevFlag
		rankedClaims.path = prevPath
		rankedClaims.setListener(nil)
		tournamentClaims = prevQueue
	})
	sys.nakama = nil
	if user != "" {
		sys.nakama = &NakamaClient{session: &NakamaSession{UserID: user, Token: "x"}, matchID: match}
	}
	sys.rankedSet.Reset()
	sys.testAIFlag = testAIFlag{}
	l := lua.NewState()
	t.Cleanup(l.Close)
	nakamaScriptInit(l)
	return l, sent
}

// nakama.beginSet begins a tournament set in the session the game joined:
// the kind, the tournament, the frozen rules (from the server), the
// session's match id; rankedSet() shows them. It refuses without a
// session, outside a match, for an account that does not play the set,
// and for anything but a tournament set. A local set needs no session.
func TestNakamaBeginSet(t *testing.T) {
	l, _ := tournamentScriptState(t, "ub", "m1.nk")
	if err := l.DoString(`
		local ok, msg = nakama.beginSet{kind = 'tournament', id = 't1', set = 'W1-1', gen = 3,
			players = {'ua', 'ub'}, host = 'b', best_of = 5, switch_sides = true, winner_keeps = true,
			rules = {rounds = 3, time = 60}}
		assert(ok == true, 'beginSet: ' .. tostring(msg))
		local rs = nakama.rankedSet()
		assert(rs.active and rs.kind == 'tournament', 'kind ' .. tostring(rs.kind))
		assert(rs.tournament.id == 't1' and rs.tournament.set == 'W1-1' and rs.tournament.gen == 3, 'tournament')
		assert(rs['local'] == false, 'local')
		assert(rs.best_of == 5 and rs.switch_sides and rs.winner_keeps_selection, 'set rules')
		assert(rs.server_rules == true and rs.rules.rounds == 3 and rs.rules.time == 60, 'frozen rules')
		assert(rs.match_id == 'm1.nk', 'match id ' .. rs.match_id)
		assert(rs.p1_id == 'ua' and rs.p2_id == 'ub' and rs.p1_side == 2 and rs.p2_side == 1, 'sides')
	`); err != nil {
		t.Fatal(err)
	}
	if !sys.rankedSet.Rules().FromServer || sys.rankedSet.MatchID() != "m1.nk" {
		t.Fatalf("rules %+v match %q", sys.rankedSet.Rules(), sys.rankedSet.MatchID())
	}

	for _, c := range []struct{ name, code, want string }{
		{"ranked kind", `{kind = 'ranked', id = 't1', set = 'W1-1', gen = 1, players = {'ua', 'ub'}}`, "tournament sets only"},
		{"no id", `{kind = 'tournament', set = 'W1-1', gen = 1, players = {'ua', 'ub'}}`, "tournament id"},
		{"no gen", `{kind = 'tournament', id = 't1', set = 'W1-1', players = {'ua', 'ub'}}`, "gen"},
		{"half gen", `{kind = 'tournament', id = 't1', set = 'W1-1', gen = 1.5, players = {'ua', 'ub'}}`, "gen"},
		{"one player", `{kind = 'tournament', id = 't1', set = 'W1-1', gen = 1, players = {'ua'}}`, "two players"},
		{"same player", `{kind = 'tournament', id = 't1', set = 'W1-1', gen = 1, players = {'ua', 'ua'}}`, "two players"},
		{"bad host", `{kind = 'tournament', id = 't1', set = 'W1-1', gen = 1, players = {'ua', 'ub'}, host = 'c'}`, "host"},
		{"not my set", `{kind = 'tournament', id = 't1', set = 'W1-1', gen = 1, players = {'ua', 'uc'}}`, "does not play"},
	} {
		l.SetGlobal("args", lua.LNil)
		if err := l.DoString(`args = ` + c.code); err != nil {
			t.Fatal(err)
		}
		if err := l.DoString(`ok, msg = nakama.beginSet(args)`); err != nil {
			t.Fatal(err)
		}
		if lua.LVAsBool(l.GetGlobal("ok")) || !strings.Contains(l.GetGlobal("msg").String(), c.want) {
			t.Errorf("%s: %v %q, want a refusal with %q", c.name, l.GetGlobal("ok"), l.GetGlobal("msg"), c.want)
		}
	}

	// Outside a match, and signed out.
	sys.nakama.matchID = ""
	if err := l.DoString(`
		local ok, msg = nakama.beginSet{kind = 'tournament', id = 't1', set = 'W1-1', gen = 1, players = {'ua', 'ub'}}
		assert(ok == false and msg:find('session') ~= nil, 'no match: ' .. tostring(msg))
	`); err != nil {
		t.Fatal(err)
	}
	sys.nakama = nil
	if err := l.DoString(`
		local ok, msg = nakama.beginSet{kind = 'tournament', id = 't1', set = 'W1-1', gen = 1, players = {'ua', 'ub'}}
		assert(ok == false and msg:find('not connected') ~= nil, 'signed out: ' .. tostring(msg))
		-- A local set (a setup) needs no session.
		ok, msg = nakama.beginSet{kind = 'tournament', ['local'] = true, id = 't1', set = 'W1-2', gen = 1,
			players = {'e1', 'e2'}, best_of = 3, switch_sides = true}
		assert(ok == true, 'local: ' .. tostring(msg))
		local rs = nakama.rankedSet()
		assert(rs.kind == 'tournament' and rs['local'] == true and rs.match_id == '' and rs.server_rules == false, 'local set')
		assert(nakama.submitRankedSet() == false, 'a local set is not claimed')
	`); err != nil {
		t.Fatal(err)
	}
}

// With test AI in the session, rankedSetRecordMatch records a tournament
// set's games (the server allowed test AI at READY) and still never a
// ranked set's.
func TestRankedSetRecordMatchTestAIByKind(t *testing.T) {
	l, _ := tournamentScriptState(t, "ua", "m1.nk")
	sys.testAIFlag = testAIFlag{on: true, level: 4}
	if err := l.DoString(`
		assert(nakama.beginSet{kind = 'tournament', id = 't1', set = 'W1-1', gen = 1, players = {'ua', 'ub'}, best_of = 3})
		assert(nakama.rankedSetRecordMatch(1) == false, 'first game')
		assert(nakama.rankedSet().matches == 1, 'the tournament game was not recorded')
	`); err != nil {
		t.Fatal(err)
	}
	sys.rankedSet.Begin([2]string{"ua", "ub"}, RankedSetRules{BestOf: 3})
	if err := l.DoString(`
		assert(nakama.rankedSetRecordMatch(1) == false, 'ranked game')
		assert(nakama.rankedSet().matches == 0, 'a ranked game was recorded with test AI')
	`); err != nil {
		t.Fatal(err)
	}
}

// submitRankedSet claims a decided tournament set with the tournament
// queue, with test AI on, and never as a ranked set: no
// NakamaRankedClaim, nothing in the ranked queue. Once only.
func TestSubmitRankedSetTournament(t *testing.T) {
	l, sent := tournamentScriptState(t, "ua", "m1.nk")
	sys.testAIFlag = testAIFlag{on: true, level: 4}
	before := len(rankedClaims.pending())
	if err := l.DoString(`
		assert(nakama.beginSet{kind = 'tournament', id = 't1', set = 'W1-1', gen = 2, players = {'ua', 'ub'},
			host = 'b', best_of = 3})
		assert(nakama.submitRankedSet() == false, 'a set not decided was claimed')
		assert(nakama.rankedSetRecordMatch(2) == false)
		assert(nakama.rankedSetRecordMatch(2) == true, 'a won on side 2 twice')
		local ok, id = nakama.submitRankedSet()
		assert(ok == true and id == 't:t1:W1-1:2', 'claim: ' .. tostring(ok) .. ' ' .. tostring(id))
		assert(nakama.submitRankedSet() == false, 'claimed twice')
	`); err != nil {
		t.Fatal(err)
	}
	select {
	case c := <-sent:
		if c.ID != "t1" || c.Set != "W1-1" || c.Gen != 2 || c.Winner != "a" || len(c.Scores) != 2 || c.Scores[0] != 2 || c.Scores[1] != 0 {
			t.Fatalf("sent %+v, want t1 W1-1 gen 2, a 2-0", c)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the tournament claim was not sent")
	}
	for _, c := range rankedClaims.pending() {
		if strings.HasPrefix(c.SetID, "t:") || c.MatchID == "m1.nk" || c.MatchID == "t1" {
			t.Fatalf("a tournament set is in the ranked queue: %+v", c)
		}
	}
	if len(rankedClaims.pending()) != before {
		t.Fatal("the ranked queue changed")
	}
}

// A tournament set's host plays by the call's frozen rules and the guest
// checks them, as in a ranked session; a host that does not apply them is
// refused, naming the tournament's rules.
func TestTournamentSetSessionRules(t *testing.T) {
	frozen := RankedSetRules{BestOf: 3, FromServer: true,
		Match: rulesFromMap(map[string]string{"rounds": "2", "time": "99", "life": "100", "guard_break": "false"})}
	ts := RankedSetTournament{ID: "t1", Set: "W1-1", Gen: 1}
	host := rulesTestSystem(5, 30, 300, true)
	guest := rulesTestSystem(4, 45, 50, false)
	host.rankedSet.BeginTournament([2]string{"ua", "ub"}, frozen, ts, false, false)
	guest.rankedSet.BeginTournament([2]string{"ua", "ub"}, frozen, ts, false, false)
	rules, source, expect := host.sessionMatchRules(&NetConnection{online: true})
	if !expect || source != "tournament (server)" || rules.String() != frozen.Match.String() {
		t.Fatalf("sessionMatchRules: %s %q %v", rules, source, expect)
	}
	herr, gerr := syncPair(t, host, guest, true)
	if herr != nil || gerr != nil {
		t.Fatalf("sync: host %v, guest %v", herr, gerr)
	}
	for name, s := range map[string]*System{"host": host, "guest": guest} {
		if o := s.cfg.Options; o.Match.Wins != 2 || o.Time != 99 || o.Life != 100 || o.GuardBreak {
			t.Errorf("%s plays rounds %d time %d life %v guard break %v, want the frozen 2 99 100 false",
				name, o.Match.Wins, o.Time, o.Life, o.GuardBreak)
		}
	}
	endSessions(t, host, guest)

	// Only the guest has the set: the host sends its own options.
	host2 := rulesTestSystem(5, 30, 300, true)
	guest2 := rulesTestSystem(2, 99, 100, false)
	guest2.rankedSet.BeginTournament([2]string{"ua", "ub"}, frozen, ts, false, false)
	herr, gerr = syncPair(t, host2, guest2, true)
	if herr != nil {
		t.Fatalf("host: %v", herr)
	}
	if gerr == nil || !strings.Contains(gerr.Error(), "tournament's rules") {
		t.Fatalf("guest: %v, want a refusal for the tournament's rules", gerr)
	}
	endSessions(t, host2)
}
