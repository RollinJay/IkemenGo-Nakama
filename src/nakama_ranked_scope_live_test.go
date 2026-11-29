package main

// Ranked matching scope against a live Nakama with this branch's modules
// (NAKAMA_LIVE=1, NAKAMA_PORT, NAKAMA_SERVER_KEY): two players meet only when
// each one's Elo is inside the other's window (near: the server's
// elo_range, 200 by default; open: any; no scope, an older game: its own
// elo_range, 100 here), whichever of the two searches first and so whichever
// ticket Nakama checks. Nakama accepts the mutual window's query (no error).
// It passes with matchmaker.rev_precision false and true.
//
// The ratings are the players' own storage objects, which a scratch server
// without a guard on players' storage writes lets them write (see
// TestNakamaLive_RankedStorageIsTheServers); the matchmaker reads them.

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"
)

func TestNakamaLive_RankedScope(t *testing.T) {
	fixedEnabled(t)
	type side struct {
		elo   int
		scope string // "near", "open", or "" (an older game)
	}
	for _, c := range []struct {
		a, b side
		meet bool
	}{
		{side{1600, "near"}, side{1000, "near"}, false},
		{side{1600, "open"}, side{1000, "open"}, true},
		{side{1600, "open"}, side{1000, "near"}, false},
		{side{1600, "near"}, side{1000, "open"}, false},
		{side{1600, ""}, side{1000, "open"}, false},
		{side{1150, "open"}, side{1000, "near"}, true},
		{side{1150, "near"}, side{1000, "near"}, true},
		{side{1250, "near"}, side{1000, "near"}, false},
		{side{1150, ""}, side{1000, "near"}, false}, // the older game's 100
		{side{1080, ""}, side{1000, "near"}, true},
	} {
		for _, bFirst := range []bool{false, true} {
			what := fmt.Sprintf("%d %q and %d %q (second searches first: %v)", c.a.elo, c.a.scope, c.b.elo, c.b.scope, bFirst)
			game := "scope-" + randID()
			a, recA := liveClient(t)
			b, recB := liveClient(t)
			for _, p := range []struct {
				c   *NakamaClient
				elo int
			}{{a, c.a.elo}, {b, c.b.elo}} {
				value, _ := json.Marshal(map[string]any{"rating": p.elo, "games": 10, "wins": 5, "losses": 5})
				if code, out := playerStorage(t, p.c, http.MethodPut, "/v2/storage", map[string]any{"objects": []any{
					map[string]any{"collection": "ikemen_rating", "key": game, "value": string(value)}}}); code != http.StatusOK {
					t.Skipf("the server refuses players' rating writes (%d %v): this test needs a scratch server without the guard", code, out)
				}
			}
			req := NakamaMatchmakerRequest{Mode: "ranked", Elo: 1000, EloRange: 100, Game: game, GameBuild: "1.0.0", Region: "r"}
			ra, rb := req, req
			ra.RankedScope, rb.RankedScope = c.a.scope, c.b.scope
			first, second := func() error { return a.Matchmake(ra) }, func() error { return b.Matchmake(rb) }
			if bFirst {
				first, second = second, first
			}
			if err := first(); err != nil {
				t.Fatal(err)
			}
			time.Sleep(300 * time.Millisecond)
			if err := second(); err != nil {
				t.Fatal(err)
			}
			done := func(ev NakamaEvent) bool { return ev.Type == "matchmaker_matched" || ev.Type == "error" }
			evA, matchedA := recA.waitFor(t, 7*time.Second, done)
			evB, matchedB := recB.waitFor(t, 1500*time.Millisecond, done)
			if (matchedA && evA.Type == "error") || (matchedB && evB.Type == "error") {
				t.Fatalf("%s: the server refused a ticket: %+v %+v", what, evA, evB)
			}
			switch {
			case matchedA != matchedB:
				t.Errorf("%s: only one of them was matched (%v, %v)", what, matchedA, matchedB)
			case matchedA != c.meet:
				t.Errorf("%s: matched %v, want %v", what, matchedA, c.meet)
			default:
				t.Logf("%s: matched %v", what, matchedA)
			}
			a.Disconnect()
			b.Disconnect()
		}
	}
}
