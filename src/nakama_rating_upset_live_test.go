package main

// The rating rule against a live Nakama with this branch's modules
// (NAKAMA_LIVE=1, NAKAMA_PORT, NAKAMA_SERVER_KEY): a 1000 player beats a
// 1600 player in a ranked set (both search OPEN), and both ratings are
// checked against ikemen_rating.lua's rule. NAKAMA_UPSET_LOSS says which
// rule the server runs (see nakama_levels_live_test.go): classic Elo gives
// +31.0 / -31.0, the upset rule +31.0 / -16. A favourite's win is plain
// Elo under both rules. A moderator's settlement of a disputed upset
// (ikemen_ranked_settle) follows the same rule. NAKAMA_UPSET_GAME names the game id to play
// (each run's players are new, so a fixed id works); by default a game of
// its own.
//
// The ratings are the players' own storage objects, which a scratch server
// without a guard on players' storage writes lets them write (as in
// TestNakamaLive_RankedScope).

import (
	"encoding/json"
	"math"
	"net/http"
	"os"
	"testing"
	"time"
)

func TestNakamaLive_RatingUpsetNumbers(t *testing.T) {
	fixedEnabled(t)
	for _, c := range []struct {
		name         string
		aElo, bElo   float64 // a wins
		wantA, wantB float64 // the classic Elo change, rounded to 0.1
		moderator    bool    // the players disagree; a moderator settles for a
	}{
		{"upset", 1000, 1600, 31.0, -31.0, false},
		{"favourite", 1600, 1000, 1.0, -1.0, false},
		{"moderator upset", 1000, 1600, 31.0, -31.0, true},
	} {
		game := "up-" + randID()
		if g := os.Getenv("NAKAMA_UPSET_GAME"); g != "" {
			game = g
		}
		a, recA := liveClient(t)
		b, recB := liveClient(t)
		for _, p := range []struct {
			c   *NakamaClient
			elo float64
		}{{a, c.aElo}, {b, c.bElo}} {
			value, _ := json.Marshal(map[string]any{"rating": p.elo, "games": 10, "wins": 5, "losses": 5})
			if code, out := playerStorage(t, p.c, http.MethodPut, "/v2/storage", map[string]any{"objects": []any{
				map[string]any{"collection": "ikemen_rating", "key": game, "value": string(value)}}}); code != http.StatusOK {
				t.Skipf("the server refuses players' rating writes (%d %v): this test needs a scratch server without the guard", code, out)
			}
		}
		req := NakamaMatchmakerRequest{Mode: "ranked", Elo: 1000, EloRange: 100, Game: game, GameBuild: "1.0.0", Region: "r", RankedBestOf: 1, RankedScope: "open"}
		if err := a.Matchmake(req); err != nil {
			t.Fatal(err)
		}
		if err := b.Matchmake(req); err != nil {
			t.Fatal(err)
		}
		var matchID string
		for _, rec := range []*evRecorder{recA, recB} {
			ev, ok := rec.waitFor(t, 30*time.Second, func(ev NakamaEvent) bool { return ev.Type == "matchmaker_matched" })
			if !ok {
				t.Fatalf("%s: no matchmaker_matched", c.name)
			}
			matchID = ev.Matchmaker.MatchID
		}
		join(t, a, recA, matchID)
		join(t, b, recB, matchID)
		ida, idb := a.Session().UserID, b.Session().UserID
		if _, err := claim(a, matchID, 1, ida); err != nil {
			t.Fatal(err)
		}
		if c.moderator {
			out, err := claim(b, matchID, 1, idb)
			if err != nil || out["status"] != "disputed" {
				t.Fatalf("%s: disagreeing claims %v %v", c.name, out, err)
			}
			res, err := serverRPC(t, "ikemen_ranked_settle", map[string]any{"match_id": matchID, "winner": ida, "note": "upset test"})
			if err != nil || res["status"] != "settled" {
				t.Fatalf("%s: settle %v %v", c.name, res, err)
			}
		} else if out, err := claim(b, matchID, 1, ida); err != nil || out["settled"] != true {
			t.Fatalf("%s: second claim %v %v", c.name, out, err)
		}
		na := waitNotification(t, recA, "ikemen_ranked_settled", matchID)
		nb := waitNotification(t, recB, "ikemen_ranked_settled", matchID)
		ra, rb := num(ratingOf(t, a, game)["rating"]), num(ratingOf(t, b, game)["rating"])
		wa, wb := eloAfter(c.aElo, c.bElo)
		da, db := ra-c.aElo, rb-c.bElo
		t.Logf("%s (rule %q): %.0f beats %.0f: %.4f -> %.4f (%+.4f), %.0f -> %.4f (%+.4f); notifications %v / %v",
			c.name, os.Getenv("NAKAMA_UPSET_LOSS"), c.aElo, c.bElo, c.aElo, ra, da, c.bElo, rb, db, na["rating"], nb["rating"])
		if math.Abs(ra-wa) > 1e-6 || math.Abs(rb-wb) > 1e-6 {
			t.Fatalf("%s: ratings %v %v, want %v %v", c.name, ra, rb, wa, wb)
		}
		if num(na["rating"]) != ra || num(nb["rating"]) != rb {
			t.Fatalf("%s: notifications %v %v, ratings %v %v", c.name, na["rating"], nb["rating"], ra, rb)
		}
		if math.Round(da*10)/10 != c.wantA {
			t.Fatalf("%s: winner's change %.4f, want %.1f", c.name, da, c.wantA)
		}
		wantB := c.wantB
		if os.Getenv("NAKAMA_UPSET_LOSS") == "regular" && c.aElo < c.bElo {
			wantB = -16
		}
		if math.Round(db*10)/10 != wantB {
			t.Fatalf("%s: loser's change %.4f, want %.1f", c.name, db, wantB)
		}
		a.Disconnect()
		b.Disconnect()
	}
}
