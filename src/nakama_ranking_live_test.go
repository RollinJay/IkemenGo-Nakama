package main

// Live tests of the ranking settings (nakama/modules/ikemen_ranking.lua,
// IKEMEN_RANKING) on a Nakama with this branch's modules. Enable with
// NAKAMA_LIVE=1 (see nakama_live_test.go for the server flags), and say
// which settings the server runs with NAKAMA_RANKING:
//
//   classic  no IKEMEN_RANKING (and no IKEMEN_LEVELS): today's answers.
//   hdbz     liveRankingHDBZ: HDBZ's setup in IKEMEN_RANKING alone, with a
//            title the first set earns its winner (top 10, 1 win).
//   staged   hdbz2's staged settings: its IKEMEN_LEVELS (Power level, God
//            of Destruction for the top ten with 100 wins) and
//            IKEMEN_RANKING {"default":{"preset":"elo_upset_rule"}}.
//   tuned    liveRankingTuned: a tuned Elo with kept and hidden titles.
//   bad      liveRankingBad: values that are not valid, an entry field at
//            the top, and an IKEMEN_RATING (no longer read) in another
//            settings file.
//
// With NAKAMA_LOG naming the server's log file, they also check the lines
// the server logs about the settings when it starts.

import (
	"context"
	"math"
	"os"
	"sort"
	"strings"
	"sync"
	"testing"
)

const liveRankingHDBZ = `{"default":{"preset":"elo_upset_rule","levels":{"label":"Power level","start":9001,"top":1000000000},"titles":[{"name":"God of Destruction","top":10,"min_wins":1}]}}`

const liveRankingTuned = `{"default":{"rating":{"initial_rating":1500,"k_factor":40,"provisional_sets":2,"provisional_k_factor":60,"floor":1480,"max_change":50},"levels":{"label":"Score"},"upset_margin":10,"titles":[{"name":"Champion","top":1,"min_sets":1},{"name":"First Blood","min_wins":1,"keep":true},{"name":"Giant Slayer","min_best_upset":1,"keep":true},{"name":"Met someone","min_opponents":1,"hidden":true}]}}`

const liveRankingBad = `{"preset":"elo_upset_rule","default":{"ratng":{},"rating":{"k_factor":500,"upset_loss":"maybe"},"titles":[{"name":"Kept top","top":3,"keep":true}]},"games":{"g":5,"t":{"titles":{"name":"x"}}}}`

func rankingModeOnly(t *testing.T, mode string) {
	t.Helper()
	fixedEnabled(t)
	if os.Getenv("NAKAMA_RANKING") != mode {
		t.Skipf("needs a server whose ranking settings are NAKAMA_RANKING=%s's (see nakama_ranking_live_test.go)", mode)
	}
}

// rankingLogHas checks that the server's log (NAKAMA_LOG) has each line
// once, as a message.
func rankingLogHas(t *testing.T, lines ...string) {
	t.Helper()
	path := os.Getenv("NAKAMA_LOG")
	if path == "" {
		t.Logf("NAKAMA_LOG not set: the server's log lines are not checked")
		return
	}
	log, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range lines {
		quoted := strings.ReplaceAll(line, `"`, `\"`)
		if n := strings.Count(string(log), `"msg":"`+quoted+`"`); n != 1 {
			t.Errorf("the log has %d lines %s", n, line)
		} else {
			t.Logf("logged once: %s", line)
		}
	}
}

func keysOf(m map[string]any) string {
	var keys []string
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return strings.Join(keys, ",")
}

// liveSet plays one ranked set of game between a and b, the winner by both
// claims (the winner's first): the second claim's answer and both players'
// notifications.
func liveSet(t *testing.T, a, b *NakamaClient, recA, recB *evRecorder, game string, aWins bool) (answer, noteA, noteB map[string]any) {
	t.Helper()
	p := rankedPairOf(t, a, b, recA, recB, game, 1)
	winner, first, second := a.Session().UserID, a, b
	if !aWins {
		winner, first, second = b.Session().UserID, b, a
	}
	if out, err := claim(first, p.matchID, 1, winner); err != nil || out["status"] != "open" {
		t.Fatalf("first claim: %v %v", out, err)
	}
	out, err := claim(second, p.matchID, 1, winner)
	if err != nil || out["status"] != "settled" {
		t.Fatalf("second claim: %v %v", out, err)
	}
	return out, waitNotification(t, recA, "ikemen_ranked_settled", p.matchID), waitNotification(t, recB, "ikemen_ranked_settled", p.matchID)
}

func near2(a, b float64) bool { return math.Abs(a-b) < 0.005 }

// Without settings the answers are today's: ±16 for a first set, and the
// notification, the claim's answer and the leaderboard records have exactly
// the keys they had; ikemen_get_rating adds stats, system, rank_by and rank.
func TestNakamaLive_RankingClassic(t *testing.T) {
	rankingModeOnly(t, "classic")
	game := "rk-" + randID()
	a, recA := liveClient(t)
	b, recB := liveClient(t)
	out, na, nb := liveSet(t, a, b, recA, recB, game, true)
	if num(na["rating"]) != 1016 || num(nb["rating"]) != 984 || na["level_text"] != "1,016" || na["label"] != "Rating" {
		t.Fatalf("first set: %v / %v", na, nb)
	}
	const noteKeys = "change,change_text,game,label,level,level_before,level_before_text,level_text,losses,match_id,rating,rating_before,session,set,settled_by,wins,won"
	if keysOf(na) != noteKeys || keysOf(nb) != noteKeys {
		t.Fatalf("notification keys: %s / %s", keysOf(na), keysOf(nb))
	}
	if keysOf(out) != "accepted,label,level,level_text,match_id,opponent_level,opponent_level_text,opponent_rating,rating,result,settled,status" {
		t.Fatalf("answer keys: %s", keysOf(out))
	}
	r := ratingOf(t, a, game)
	if keysOf(r) != "games,label,level,level_text,losses,rank,rank_by,rating,stats,system,wins" || r["system"] != "elo" || r["rank_by"] != "rating" {
		t.Fatalf("get_rating: %v", r)
	}
	stats, _ := r["stats"].(map[string]any)
	if num(stats["streak"]) != 1 || num(stats["best_streak"]) != 1 || num(stats["opponents"]) != 1 || num(stats["peak_level"]) != 1016 ||
		num(stats["upset_wins"]) != 0 || stats["last_set"] == nil {
		t.Fatalf("stats: %v", stats)
	}
	if sb, _ := ratingOf(t, b, game)["stats"].(map[string]any); num(sb["streak"]) != -1 || num(sb["peak_level"]) != 1000 || num(sb["opponents"]) != 1 {
		t.Fatalf("B's stats: %v", sb)
	}
	board := leaderboardOf(t, b, map[string]any{"game": game})
	records, _ := board["records"].([]any)
	if len(records) != 2 || keysOf(board) != "cursor,label,mine,records" {
		t.Fatalf("leaderboard %v", board)
	}
	for _, rec := range append(records, board["mine"]) {
		if k := keysOf(rec.(map[string]any)); k != "level,level_text,losses,name,rank,user_id,wins" {
			t.Fatalf("leaderboard record keys: %s", k)
		}
	}
	// A second set against the same opponent: still one opponent; B's win
	// ends A's streak.
	liveSet(t, a, b, recA, recB, game, false)
	if s, _ := ratingOf(t, a, game)["stats"].(map[string]any); num(s["opponents"]) != 1 || num(s["streak"]) != -1 || num(s["best_streak"]) != 1 {
		t.Fatalf("A after the second set: %v", s)
	}
	rankingLogHas(t, `ikemen ranking: default: classic Elo (start 1000, K 32, scale 400); levels: the ratings, labelled "Rating"; no titles (IKEMEN_RANKING is not set)`)
}

// HDBZ's setup in IKEMEN_RANKING alone: Power level 9,001 to 10,840 and
// 7,474; an upset costs the favourite 16; the winner of the first set holds
// the test title.
func TestNakamaLive_RankingHDBZ(t *testing.T) {
	rankingModeOnly(t, "hdbz")
	game := "rk-" + randID()
	a, recA := liveClient(t)
	b, recB := liveClient(t)
	if r := ratingOf(t, a, game); r["level_text"] != "9,001" || r["label"] != "Power level" || r["title"] != nil {
		t.Fatalf("a new player: %v", r)
	}
	out, na, nb := liveSet(t, a, b, recA, recB, game, true)
	if na["level_text"] != "10,840" || nb["level_text"] != "7,474" || na["change_text"] != "+1,839" || nb["change_text"] != "-1,527" {
		t.Fatalf("levels: %v / %v", na, nb)
	}
	if na["title"] != "God of Destruction" || na["title_before"] != nil || nb["title"] != nil || out["title"] != nil {
		t.Fatalf("titles: %v / %v / %v", na, nb, out)
	}
	if r := ratingOf(t, a, game); r["title"] != "God of Destruction" || keysOf(r) != "games,label,level,level_text,losses,rank,rank_by,rating,stats,system,title,titles_held,wins" {
		t.Fatalf("A's rating: %v", r)
	} else if held, _ := r["titles_held"].([]any); len(held) != 1 || held[0] != "God of Destruction" {
		t.Fatalf("titles_held %v", r["titles_held"])
	}
	if held, _ := ratingOf(t, b, game)["titles_held"].([]any); held == nil || len(held) != 0 {
		t.Fatalf("B's titles_held: %v", held)
	}
	// B (984) beats A (1016): an upset; A loses 16, B gains the Elo amount.
	_, na2, nb2 := liveSet(t, a, b, recA, recB, game, false)
	gain := 32 * (1 - 1/(1+math.Pow(10, 32.0/400)))
	if num(na2["rating"]) != 1000 || !near2(num(nb2["rating"]), 984+gain) {
		t.Fatalf("upset: A %v, B %v (want 1000, %.4f)", na2["rating"], nb2["rating"], 984+gain)
	}
	t.Logf("upset: A 1016 -> %v, B 984 -> %v; titles A %v>%v, B %v>%v", na2["rating"], nb2["rating"], na2["title_before"], na2["title"], nb2["title_before"], nb2["title"])
	rankingLogHas(t, `ikemen ranking: default: Elo with the upset rule (the favourite loses at most K / 2; start 1000, K 32, scale 400); levels: Power level 9,001 at rating 1000 to 1,000,000,000 at 2000; titles: "God of Destruction" (top 10 and 1 win)`)
}

// hdbz2's staged settings: the same numbers, God of Destruction out of
// reach (100 wins).
func TestNakamaLive_RankingStaged(t *testing.T) {
	rankingModeOnly(t, "staged")
	game := "rk-" + randID()
	a, recA := liveClient(t)
	b, recB := liveClient(t)
	_, na, nb := liveSet(t, a, b, recA, recB, game, true)
	if na["level_text"] != "10,840" || nb["level_text"] != "7,474" || na["label"] != "Power level" || na["title"] != nil {
		t.Fatalf("first set: %v / %v", na, nb)
	}
	_, na2, nb2 := liveSet(t, a, b, recA, recB, game, false)
	if num(na2["rating"]) != 1000 || !(num(nb2["rating"]) > 1001) {
		t.Fatalf("upset: %v / %v", na2["rating"], nb2["rating"])
	}
	if r := ratingOf(t, a, game); r["title"] != nil {
		t.Fatalf("A holds a title: %v", r)
	} else if held, _ := r["titles_held"].([]any); held == nil || len(held) != 0 {
		t.Fatalf("titles_held %v", r["titles_held"])
	}
	rankingLogHas(t,
		`ikemen levels: levels are start 9001, top 1000000000, labelled "Power level", titles "God of Destruction" (top 10, 100 wins)`,
		`ikemen ranking: default: Elo with the upset rule (the favourite loses at most K / 2; start 1000, K 32, scale 400); levels: Power level 9,001 at rating 1000 to 1,000,000,000 at 2000; titles: "God of Destruction" (top 10 and 100 wins)`)
}

// A tuned Elo: initial 1500, provisional K 60 for two sets, a floor at
// 1480; kept titles earned in a set, shown in the notification, the claims'
// result and get_rating; a hidden title held as any other.
func TestNakamaLive_RankingTuned(t *testing.T) {
	rankingModeOnly(t, "tuned")
	game := "rk-" + randID()
	a, recA := liveClient(t)
	b, recB := liveClient(t)
	if r := ratingOf(t, a, game); num(r["rating"]) != 1500 || r["level_text"] != "1,000" || r["label"] != "Score" {
		t.Fatalf("a new player: %v", r)
	}
	// Equal new players, provisional K 60: A +30, B -30 but the floor holds
	// it at 1480.
	out, na, nb := liveSet(t, a, b, recA, recB, game, true)
	if num(na["rating"]) != 1530 || num(nb["rating"]) != 1480 || na["level_text"] != "1,030" || nb["level_text"] != "980" {
		t.Fatalf("first set: %v / %v", na, nb)
	}
	earned, _ := na["titles_earned"].([]any)
	if len(earned) != 1 || earned[0] != "First Blood" || na["title"] != "Champion" || nb["titles_earned"] != nil || nb["title"] != "Met someone" {
		t.Fatalf("titles: %v / %v", na, nb)
	}
	if res, _ := out["result"].(map[string]any); res == nil || res["titles_earned"] != nil {
		t.Fatalf("B's answer: %v", out)
	}
	// B (1480) beats A (1530), an upset of 50 (past the margin of 10), both
	// still provisional (one set each): B +60 * (1 - expected), capped at
	// 50; A loses the same, capped, then the floor.
	expected := 1 / (1 + math.Pow(10, 50.0/400))
	change := math.Min(60*(1-expected), 50)
	out2, na2, nb2 := liveSet(t, a, b, recA, recB, game, false)
	if !near2(num(nb2["rating"]), 1480+change) || !near2(num(na2["rating"]), math.Max(1480, 1530-change)) {
		t.Fatalf("second set: A %v, B %v (change %.4f)", na2["rating"], nb2["rating"], change)
	}
	earnedB, _ := nb2["titles_earned"].([]any)
	if len(earnedB) != 2 || earnedB[0] != "First Blood" || earnedB[1] != "Giant Slayer" {
		t.Fatalf("B's titles earned: %v", nb2)
	}
	if res, _ := out2["result"].(map[string]any); res == nil {
		t.Fatalf("A's answer: %v", out2)
	}
	rb := ratingOf(t, b, game)
	held, _ := rb["titles_held"].([]any)
	stats, _ := rb["stats"].(map[string]any)
	if len(held) != 4 || held[0] != "Champion" || held[1] != "First Blood" || held[2] != "Giant Slayer" || held[3] != "Met someone" ||
		num(stats["upset_wins"]) != 1 || num(stats["best_upset"]) != 50 || num(stats["streak"]) != 1 || num(stats["opponents"]) != 1 {
		t.Fatalf("B: %v", rb)
	}
	// A keeps First Blood (kept), though no longer first.
	if ra := ratingOf(t, a, game); ra["title"] != "First Blood" {
		t.Fatalf("A: %v", ra)
	}
	t.Logf("B: %v %v; stats %v", rb["level_text"], held, stats)
	rankingLogHas(t, `ikemen ranking: default: classic Elo (start 1500, K 40, scale 400, K 60 for a player's first 2 sets, floor 1480, at most 50 a set); levels: the ratings, labelled "Score"; titles: "Champion" (top 1 and 1 set), "First Blood" (1 win, kept), "Giant Slayer" (an upset of 1, kept), "Met someone" (1 opponent, hidden); upset wins from 10 apart`)
}

// Values that are not valid: the server starts, logs each problem with
// what it uses instead, and plays by the fallbacks (K 32).
func TestNakamaLive_RankingBad(t *testing.T) {
	rankingModeOnly(t, "bad")
	game := "rk-" + randID()
	a, recA := liveClient(t)
	b, recB := liveClient(t)
	_, na, nb := liveSet(t, a, b, recA, recB, game, true)
	if num(na["rating"]) != 1016 || num(nb["rating"]) != 984 || na["title"] != nil {
		t.Fatalf("first set: %v / %v", na, nb)
	}
	rankingLogHas(t,
		`ikemen ranking: IKEMEN_RANKING: default.ratng: unknown field (did you mean rating?); left out`,
		`ikemen ranking: IKEMEN_RANKING: default.rating.k_factor: 500 is more than 200; using 32 (from the preset classic_elo)`,
		`ikemen ranking: IKEMEN_RANKING: default.rating.upset_loss: "maybe" is not one of elo, regular; using "elo" (from the preset classic_elo)`,
		`ikemen ranking: IKEMEN_RANKING: default.titles[1] ("Kept top"): a kept title cannot use top, which can stop holding; that title is left out`,
		`ikemen ranking: IKEMEN_RANKING: games["g"]: 5 is not an object; left out`,
		`ikemen ranking: IKEMEN_RANKING: preset: this is a field of an entry: put it under "default" ({"default": {...}}); left out`,
		`ikemen ranking: IKEMEN_RANKING: games["t"].titles: must be a list; left out (no titles, from IKEMEN_RANKING's default)`,
		`ikemen ranking: IKEMEN_RATING is no longer read: set the upset rule in IKEMEN_RANKING ({"default":{"preset":"elo_upset_rule"}})`,
		`ikemen ranking: default: classic Elo (start 1000, K 32, scale 400); levels: the ratings, labelled "Rating"; no titles`)
}

// Many players at once, on games the server has not seen: every answer
// comes, and the server keeps running (Nakama shares the modules' tables
// between the Lua runtimes it runs at the same time; a table written by two
// of them at once stops it). Any mode.
func TestNakamaLive_RankingConcurrent(t *testing.T) {
	fixedEnabled(t)
	const players, games = 24, 6
	ids := make([]string, games)
	for i := range ids {
		ids[i] = "rc-" + randID()
	}
	clients := make([]*NakamaClient, players)
	for i := range clients {
		clients[i], _ = liveClient(t)
	}
	var wg sync.WaitGroup
	errs := make(chan error, players*games*2)
	for _, c := range clients {
		wg.Add(1)
		go func(c *NakamaClient) {
			defer wg.Done()
			for _, g := range ids {
				if _, err := c.GetRating(context.Background(), g); err != nil {
					errs <- err
				}
				if _, err := c.CallRPC(context.Background(), "ikemen_leaderboard", map[string]any{"game": g}); err != nil {
					errs <- err
				}
			}
		}(c)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Errorf("an answer failed: %v", err)
	}
	// The server still answers, and two players still settle a set.
	game := ids[0]
	a, recA := liveClient(t)
	b, recB := liveClient(t)
	_, na, _ := liveSet(t, a, b, recA, recB, game, true)
	if na["won"] != true {
		t.Fatalf("set: %v", na)
	}
	t.Logf("%d players x %d games answered at once; a set settled after", players, games)
}

// TestNakamaLive_RankingScreenSeed plays a few sets on the game
// NAKAMA_RANKING_SEED_GAME between four named players, for a look at the
// RANKINGS screen of a game whose titles use the stats: Kai wins twice,
// Lin wins an upset, Mo plays two sets, Ny one. Skipped without it.
func TestNakamaLive_RankingScreenSeed(t *testing.T) {
	fixedEnabled(t)
	game := os.Getenv("NAKAMA_RANKING_SEED_GAME")
	if game == "" {
		t.Skip("NAKAMA_RANKING_SEED_GAME not set")
	}
	type player struct {
		c   *NakamaClient
		rec *evRecorder
	}
	var ps []player
	for _, name := range []string{"Kai", "Lin", "Mo", "Ny"} {
		c, rec := liveClient(t)
		if _, err := c.SetAccountName(context.Background(), name+" "+randID()[7:10]); err != nil {
			t.Fatal(err)
		}
		ps = append(ps, player{c, rec})
	}
	for _, s := range [][2]int{{0, 1}, {1, 0}, {0, 2}, {3, 2}} {
		w, l := ps[s[0]], ps[s[1]]
		liveSet(t, w.c, l.c, w.rec, l.rec, game, true)
	}
	board := leaderboardOf(t, ps[0].c, map[string]any{"game": game})
	t.Logf("leaderboard %v", board["records"])
}
