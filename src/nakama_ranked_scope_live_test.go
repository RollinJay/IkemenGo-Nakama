package main

// Ranked matching scope against a live Nakama with this branch's modules
// (NAKAMA_LIVE=1, NAKAMA_PORT, NAKAMA_SERVER_KEY): a player rated 1600 and
// a new player (1000) meet only when both search open; a near search on
// either side keeps them apart, whichever ticket Nakama checks. Nakama
// accepts the mutual window's query (no error).
//
// The 1600 rating is the player's own storage object, which a scratch
// server without a guard on players' storage writes lets them write (see
// TestNakamaLive_RankedStorageIsTheServers); the matchmaker reads it.

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"
)

func TestNakamaLive_RankedScope(t *testing.T) {
	fixedEnabled(t)
	for _, c := range []struct {
		strong, fresh string
		meet          bool
	}{
		{"near", "near", false},
		{"open", "near", false},
		{"near", "open", false},
		{"open", "open", true},
		{"", "open", false}, // an older game: its own window (100)
	} {
		game := "scope-" + randID()
		a, recA := liveClient(t)
		b, recB := liveClient(t)
		value, _ := json.Marshal(map[string]any{"rating": 1600, "games": 10, "wins": 10, "losses": 0})
		if code, out := playerStorage(t, a, http.MethodPut, "/v2/storage", map[string]any{"objects": []any{
			map[string]any{"collection": "ikemen_rating", "key": game, "value": string(value)}}}); code != http.StatusOK {
			t.Skipf("the server refuses players' rating writes (%d %v): this test needs a scratch server without the guard", code, out)
		}
		req := NakamaMatchmakerRequest{Mode: "ranked", Elo: 1000, EloRange: 100, Game: game, GameBuild: "1.0.0", Region: "r"}
		ra, rb := req, req
		ra.RankedScope, rb.RankedScope = c.strong, c.fresh
		if err := a.Matchmake(ra); err != nil {
			t.Fatal(err)
		}
		if err := b.Matchmake(rb); err != nil {
			t.Fatal(err)
		}
		ev, matched := recA.waitFor(t, 8*time.Second, func(ev NakamaEvent) bool {
			return ev.Type == "matchmaker_matched" || ev.Type == "error"
		})
		if matched && ev.Type == "error" {
			t.Fatalf("1600 %q, 1000 %q: the server refused a ticket: %+v", c.strong, c.fresh, ev)
		}
		if matched != c.meet {
			t.Errorf("1600 %q and 1000 %q: matched %v, want %v", c.strong, c.fresh, matched, c.meet)
		} else {
			t.Logf("1600 %q and 1000 %q: matched %v", c.strong, c.fresh, matched)
		}
		if matched {
			p := ev.Matchmaker.Users[0].Properties
			t.Logf("ticket properties: elo_scope %v, elo %v, elo_lo %v, elo_hi %v", p["elo_scope"], p["elo"], p["elo_lo"], p["elo_hi"])
		}
		if _, ok := recB.waitFor(t, 100*time.Millisecond, func(ev NakamaEvent) bool { return ev.Type == "error" }); ok {
			t.Fatalf("1600 %q, 1000 %q: the server refused the other ticket", c.strong, c.fresh)
		}
		a.Disconnect()
		b.Disconnect()
	}
}
