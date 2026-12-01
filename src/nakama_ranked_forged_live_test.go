package main

// A forged ranked ticket against a live Nakama with this branch's modules
// (NAKAMA_LIVE=1, NAKAMA_PORT, NAKAMA_SERVER_KEY): a changed game sends a
// ticket query whose end would swallow what the server's hook appends to it
// (an unclosed quote would eat the rest of the query, a backslash the next
// space), so that the Elo window and the ranked generation would not count
// when Nakama checks that ticket's query only (matchmaker.rev_precision
// false). Nakama refuses such a query ("matchmaker query invalid", Nakama
// 3.x). The forged ticket's Elo and window (here 1600, 0 to 1e9) are the
// server's anyway (the stored 1000, open), also with a valid query (tail
// ""); so the near player is never matched, whichever ticket is first.

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"
)

func TestNakamaLive_RankedForgedQuery(t *testing.T) {
	fixedEnabled(t)
	for _, tail := range []string{"", ` "`, `\`, ` +properties.x:"`} {
		for _, forgedFirst := range []bool{false, true} {
			what := fmt.Sprintf("query ending %q (forged ticket first: %v)", tail, forgedFirst)
			game := "forged-" + randID()
			forger, recF := liveClient(t)
			victim, recV := liveClient(t)
			for _, p := range []struct {
				c   *NakamaClient
				elo int
			}{{forger, 1000}, {victim, 1600}} {
				value, _ := json.Marshal(map[string]any{"rating": p.elo, "games": 10, "wins": 5, "losses": 5})
				if code, out := playerStorage(t, p.c, http.MethodPut, "/v2/storage", map[string]any{"objects": []any{
					map[string]any{"collection": "ikemen_rating", "key": game, "value": string(value)}}}); code != http.StatusOK {
					t.Skipf("the server refuses players' rating writes (%d %v): this test needs a scratch server without the guard", code, out)
				}
			}
			forge := func() error {
				return forger.sendEnvelope("matchmaker_add", map[string]any{
					"query":          "+properties.build:1.0.0 +properties.game:" + game + " +properties.mode:ranked +properties.region:r" + tail,
					"min_count":      2,
					"max_count":      2,
					"count_multiple": 1,
					"string_properties": map[string]string{"game": game, "build": "1.0.0", "mode": "ranked", "region": "r",
						"ranked_client": rankedClientGeneration, "elo_scope": "open"},
					"numeric_properties": map[string]float64{"elo": 1600, "elo_range": 0, "elo_lo": 0, "elo_hi": 1e9},
				})
			}
			honest := func() error {
				return victim.Matchmake(NakamaMatchmakerRequest{Mode: "ranked", Elo: 1000, EloRange: 100, Game: game,
					GameBuild: "1.0.0", Region: "r", RankedScope: "near"})
			}
			first, second := honest, forge
			if forgedFirst {
				first, second = forge, honest
			}
			if err := first(); err != nil {
				t.Fatal(err)
			}
			time.Sleep(300 * time.Millisecond)
			if err := second(); err != nil {
				t.Fatal(err)
			}
			matched := func(ev NakamaEvent) bool { return ev.Type == "matchmaker_matched" }
			_, matchedV := recV.waitFor(t, 7*time.Second, matched)
			evF, doneF := recF.waitFor(t, 500*time.Millisecond, func(ev NakamaEvent) bool {
				return ev.Type == "matchmaker_matched" || ev.Type == "error"
			})
			matchedF := doneF && evF.Type == "matchmaker_matched"
			if matchedV || matchedF {
				t.Errorf("%s: the near player (1600) met the forged ticket (1000): %v %v", what, matchedV, matchedF)
			} else {
				t.Logf("%s: not matched (forged ticket refused: %v)", what, doneF && evF.Type == "error")
			}
			forger.Disconnect()
			victim.Disconnect()
		}
	}
}
