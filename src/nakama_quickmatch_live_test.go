package main

// Live test of the quick match rules against a real Nakama (see
// nakama_live_test.go for the server it needs; NAKAMA_LIVE=1). Each case
// queues two players for an unranked quick match of a game of its own and
// checks whether Nakama's matchmaker pairs them, and the rules both games
// then work out: equal values and Any meet, different values never do
// (negative values included), and a player with rules does not meet an
// older game that would ignore them.

import (
	"testing"
	"time"
)

func TestNakamaLive_QuickMatchRules(t *testing.T) {
	fixedEnabled(t)
	rules := func(m map[string]string) NetplayMatchRules { return rulesFromMap(m) }
	for _, c := range []struct {
		name  string
		a, b  NetplayMatchRules
		old   bool // b is an older game: no qm_* properties, no qm_client
		meet  bool
		rules string
	}{
		{"value and Any", rules(map[string]string{"rounds": "2"}), NetplayMatchRules{}, false, true, "rounds=2"},
		{"Any and Any", NetplayMatchRules{}, NetplayMatchRules{}, false, true, "none"},
		{"equal values", rules(map[string]string{"rounds": "3", "auto_guard": "true"}), rules(map[string]string{"rounds": "3", "life": "150"}), false, true, "rounds=3 life=150 auto_guard=true"},
		{"negative values", rules(map[string]string{"time": "-1", "game_speed": "-2"}), rules(map[string]string{"time": "-1", "game_speed": "-2"}), false, true, "time=-1 game_speed=-2"},
		{"different rounds", rules(map[string]string{"rounds": "2"}), rules(map[string]string{"rounds": "3"}), false, false, ""},
		{"no limit and a time", rules(map[string]string{"time": "-1"}), rules(map[string]string{"time": "60"}), false, false, ""},
		{"different switches", rules(map[string]string{"auto_guard": "false"}), rules(map[string]string{"auto_guard": "true"}), false, false, ""},
		{"rules and an older game", rules(map[string]string{"rounds": "2"}), NetplayMatchRules{}, true, false, ""},
		{"Any and an older game", NetplayMatchRules{}, NetplayMatchRules{}, true, true, "none"},
	} {
		t.Run(c.name, func(t *testing.T) {
			game := "qm-" + randID()
			a, recA := liveClient(t)
			b, recB := liveClient(t)
			if err := a.Matchmake(NakamaMatchmakerRequest{Mode: "unranked", Game: game, GameBuild: "1.0.0", Region: "r", QuickMatchRules: c.a}); err != nil {
				t.Fatal(err)
			}
			if c.old {
				// An older game's ticket, as it sent it.
				if err := b.sendEnvelope("matchmaker_add", map[string]any{
					"query":     "+properties.build:1.0.0 +properties.game:" + game + " +properties.mode:unranked +properties.region:r",
					"min_count": 2, "max_count": 2, "count_multiple": 1,
					"string_properties":  map[string]string{"game": game, "build": "1.0.0", "mode": "unranked", "region": "r"},
					"numeric_properties": map[string]float64{"elo": 1000, "elo_range": 100},
				}); err != nil {
					t.Fatal(err)
				}
			} else if err := b.Matchmake(NakamaMatchmakerRequest{Mode: "unranked", Game: game, GameBuild: "1.0.0", Region: "r", QuickMatchRules: c.b}); err != nil {
				t.Fatal(err)
			}
			wait := 10 * time.Second
			if !c.meet {
				wait = 8 * time.Second // four matchmaker intervals (--matchmaker.interval_sec 2)
			}
			matched := func(ev NakamaEvent) bool { return ev.Type == "matchmaker_matched" || ev.Type == "error" }
			evA, okA := recA.waitFor(t, wait, matched)
			if okA && evA.Type == "error" {
				t.Fatalf("A's ticket refused: %v", evA.Error)
			}
			if !c.meet {
				if okA {
					t.Fatalf("matched: %+v", evA.Matchmaker.Users)
				}
				return
			}
			if !okA {
				t.Fatal("not matched")
			}
			evB, okB := recB.waitFor(t, 3*time.Second, matched)
			if !okB || evB.Type == "error" {
				t.Fatalf("B: %+v", evB)
			}
			ra, rb := quickMatchRulesOf(evA.Matchmaker), quickMatchRulesOf(evB.Matchmaker)
			if ra == nil || rb == nil || ra.String() != c.rules || rb.String() != c.rules {
				t.Fatalf("rules: A %v, B %v, want %s", ra, rb, c.rules)
			}
			t.Logf("matched; both games play %s", ra)
		})
	}
}
