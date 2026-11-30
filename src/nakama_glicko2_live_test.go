package main

// Live tests of Glicko-2, repeat-opponent damping, the conservative score,
// the leaderboard's time limits and their sweep, and the matching windows
// from the ranking settings (phase 3 of IKEMEN_RANKING), on a Nakama with
// this branch's modules. Enable with NAKAMA_LIVE=1 (see
// nakama_live_test.go) and say which settings the server runs with
// NAKAMA_RANKING (nakama_ranking_live_test.go):
//
//   glicko2   liveRankingGlicko2: the glicko2 preset (5 hidden placement
//             sets, the near window widened by RD, 3 free sets a day
//             against one opponent) with the metals tiers.
//   sweep     liveRankingSweep: Glicko-2 ranked by the conservative score,
//             with fast idle RD growth (a period of 8.64 seconds,
//             volatility 0.2) and leaderboard.max_rd 75.
//   matching  liveRankingMatching: classic Elo with near_range 300, open
//             searches off and older games' windows at most 150.
//
// Ratings are seeded with the players' own storage writes, which a scratch
// server without the storage guard allows (as TestNakamaLive_RankedScope).

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"testing"
	"time"
)

const liveRankingGlicko2 = `{"default":{"preset":"glicko2","tiers":{"preset":"metals"}}}`

const liveRankingSweep = `{"default":{"preset":"glicko2","rating":{"rd_initial":50,"volatility":0.2,"rating_period_days":0.0001},"rank_by":"conservative","placement":{"sets":0},"leaderboard":{"max_rd":75},"repeat":{"free_sets":0}}}`

const liveRankingMatching = `{"default":{"matching":{"near_range":300,"open":false,"max_old_range":150}}}`

// openSet plays one ranked set of game between a and b, found with open
// searches (ratings far apart still meet), the winner by both claims (the
// winner's first): the second claim's answer and both notifications.
func openSet(t *testing.T, a, b *NakamaClient, recA, recB *evRecorder, game string, aWins bool) (answer, noteA, noteB map[string]any, matchID string) {
	t.Helper()
	req := NakamaMatchmakerRequest{Mode: "ranked", Elo: 1000, EloRange: 100, Game: game, GameBuild: "1.0.0", Region: "r", RankedScope: "open"}
	if err := a.Matchmake(req); err != nil {
		t.Fatal(err)
	}
	if err := b.Matchmake(req); err != nil {
		t.Fatal(err)
	}
	for _, rec := range []*evRecorder{recA, recB} {
		ev, ok := rec.waitFor(t, 30*time.Second, func(ev NakamaEvent) bool { return ev.Type == "matchmaker_matched" })
		if !ok {
			t.Fatal("no matchmaker_matched")
		}
		matchID = ev.Matchmaker.MatchID
	}
	winner, first, second := a.Session().UserID, a, b
	if !aWins {
		winner, first, second = b.Session().UserID, b, a
	}
	if out, err := claim(first, matchID, 1, winner); err != nil || out["status"] != "open" {
		t.Fatalf("first claim: %v %v", out, err)
	}
	out, err := claim(second, matchID, 1, winner)
	if err != nil || out["status"] != "settled" {
		t.Fatalf("second claim: %v %v", out, err)
	}
	return out, waitNotification(t, recA, "ikemen_ranked_settled", matchID), waitNotification(t, recB, "ikemen_ranked_settled", matchID), matchID
}

func near01(a, b float64) bool { return math.Abs(a-b) < 0.01 }

// Glicko-2: two new players' first set gives 1162.31 and 837.69, RD 290.32
// each; placing players have rd and placement in ikemen_get_rating and no
// leaderboard entry; the 4th set of a pair within 24 hours counts half (in
// the notification, the claim's answer and the moderators' list, with the
// pair's counts); the 5th set places the player in a tier and lists them.
func TestNakamaLive_Glicko2Flow(t *testing.T) {
	rankingModeOnly(t, "glicko2")
	game := "g2-" + randID()
	a, recA := liveClient(t)
	b, recB := liveClient(t)
	c, recC := liveClient(t)
	ida := a.Session().UserID
	out, na, nb, _ := openSet(t, a, b, recA, recB, game, true)
	if !near01(num(na["rating"]), 1162.31) || !near01(num(na["rd"]), 290.32) || !near01(num(nb["rating"]), 837.69) || !near01(num(nb["rd"]), 290.32) {
		t.Fatalf("set 1: %v / %v", na, nb)
	}
	result := mapOf(out["result"])
	if result["system"] != "glicko2" || !near01(num(result["rd"]), 290.32) || num(mapOf(na["placement"])["played"]) != 1 || na["tier"] != nil {
		t.Fatalf("set 1 answer %v, notification %v", out, na)
	}
	t.Logf("set 1: %.2f / %.2f, RD %.2f", num(na["rating"]), num(nb["rating"]), num(na["rd"]))
	r := ratingOf(t, a, game)
	if r["system"] != "glicko2" || r["rank_by"] != "rating" || !near01(num(r["rd"]), 290.32) || mapOf(r["placement"])["needed"] != 5.0 || r["rank"] != nil {
		t.Fatalf("get_rating %v", r)
	}
	if lb := leaderboardOf(t, a, map[string]any{"game": game}); len(listOf(lb["records"])) != 0 || lb["system"] != "glicko2" {
		t.Fatalf("placing players are listed: %v", lb)
	}
	for i := 2; i <= 3; i++ {
		_, na, _, _ = openSet(t, a, b, recA, recB, game, true)
		if na["weight"] != nil {
			t.Fatalf("set %d counted less: %v", i, na)
		}
	}
	if num(na["streak"]) != 3 {
		t.Fatalf("3 in a row: %v", na)
	}
	peak3 := mapOf(ratingOf(t, a, game)["stats"])["peak_level"]
	out, na, nb, set4 := openSet(t, a, b, recA, recB, game, true)
	if num(na["weight"]) != 0.5 || num(nb["weight"]) != 0.5 || mapOf(out["result"])["weight"] != 0.5 || na["streak"] != nil {
		t.Fatalf("set 4: answer %v, notifications %v / %v", out, na, nb)
	}
	// The damped set raised a's rating, not their peak.
	if r := ratingOf(t, a, game); mapOf(r["stats"])["peak_level"] != peak3 || num(r["level"]) <= num(peak3) {
		t.Fatalf("peak after a damped set: %v (peak level before %v)", r, peak3)
	}
	t.Logf("set 4 counted %v: %v -> %v", na["weight"], na["rating_before"], na["rating"])
	list, err := serverRPC(t, "ikemen_ranked_list", map[string]any{"match_id": set4, "status": "all"})
	if err != nil {
		t.Fatal(err)
	}
	if len(listOf(list["sets"])) != 1 {
		t.Fatalf("moderators' list: %v", list)
	}
	set := mapOf(listOf(list["sets"])[0])
	pair := mapOf(set["pair"])
	p0 := mapOf(listOf(set["players"])[0])
	if pair["sets"] != 4.0 || pair["window_sets"] != 4.0 || mapOf(p0["result"])["weight"] != 0.5 || p0["rd"] == nil {
		t.Fatalf("moderators' list: %v", set)
	}
	t.Logf("moderators see weight %v, pair %v, RD %v", mapOf(p0["result"])["weight"], pair, p0["rd"])
	// The 5th set of a: against c, a new opponent.
	_, na, _, _ = openSet(t, a, c, recA, recC, game, true)
	if na["placed"] != true || na["tier"] == nil || na["placement"] != nil || na["weight"] != nil {
		t.Fatalf("set 5: %v", na)
	}
	lb := leaderboardOf(t, c, map[string]any{"game": game})
	records := listOf(lb["records"])
	if len(records) != 1 || mapOf(records[0])["user_id"] != ida || mapOf(records[0])["tier"] != na["tier"] {
		t.Fatalf("placed and listed: %v", lb)
	}
	t.Logf("placed in %v at %v (RD %v)", na["tier"], na["rating"], na["rd"])
	info := rankingInfoOf(t, a, game)
	if info["system_name"] != "Glicko-2" || mapOf(info["matching"])["max_near_range"] != 600.0 || mapOf(info["repeat"])["free_sets"] != 3.0 {
		t.Fatalf("ranking info %v", info)
	}
	rankingLogHas(t, `ikemen ranking: default: Glicko-2 (start 1000, scale 400, RD 350 for a new player, 30 to 350, volatility 0.06, tau 0.5, RD grows every 7 idle days); levels: the ratings, labelled "Rating"; matching: near 200, widened by RD up to 600, open on; repeat limit: 3 sets against one opponent within 24 hours count fully, then each 0.5 times the one before (at least 0.1); tiers by score: Bronze, Silver 1,000, Gold 1,100, Platinum 1,200, Diamond 1,325, Master 1,475; 3 divisions, demotion buffer 25, 2 sets kept after a promotion; placement: 5 sets (not on the leaderboard meanwhile); no titles`)
}

// The near window is widened by the player's RD: two new players (RD 350)
// 340 apart meet in near searches, 380 apart they do not; two settled
// players (RD 60) 250 apart do not (near_range 200).
func TestNakamaLive_Glicko2WidenByRD(t *testing.T) {
	rankingModeOnly(t, "glicko2")
	for _, c := range []struct {
		a, b float64
		rd   float64 // 0: none stored (rd_initial)
		meet bool
	}{
		{1000, 1340, 0, true},
		{1000, 1380, 0, false},
		{1000, 1250, 60, false},
		{1000, 1150, 60, true},
	} {
		what := fmt.Sprintf("%v and %v, RD %v", c.a, c.b, c.rd)
		meetCase(t, what, "g2w-"+randID(), c.a, c.b, c.rd, "near", "near", c.meet)
	}
}

// meetCase seeds two players' ratings (rd: their RD, 0 for none) in game,
// lets them search with the scopes ("" for an older game, whose window is
// 100), and checks whether they meet.
func meetCase(t *testing.T, what, game string, ra, rb, rd float64, scopeA, scopeB string, meet bool) {
	t.Helper()
	meetCaseRange(t, what, game, ra, rb, rd, scopeA, scopeB, 100, meet)
}

// meetCaseRange is meetCase with eloRange the window both games ask for
// (an older game's).
func meetCaseRange(t *testing.T, what, game string, ra, rb, rd float64, scopeA, scopeB string, eloRange int, meet bool) {
	t.Helper()
	a, recA := liveClient(t)
	b, recB := liveClient(t)
	for _, p := range []struct {
		c *NakamaClient
		r float64
	}{{a, ra}, {b, rb}} {
		value := map[string]any{"rating": p.r, "games": 10, "wins": 5, "losses": 5}
		if rd > 0 {
			value["rd"], value["vol"], value["last_set"] = rd, 0.06, time.Now().Unix()
		}
		seedValue(t, p.c, game, value)
	}
	req := NakamaMatchmakerRequest{Mode: "ranked", Elo: 1000, EloRange: eloRange, Game: game, GameBuild: "1.0.0", Region: "r"}
	qa, qb := req, req
	qa.RankedScope, qb.RankedScope = scopeA, scopeB
	if err := a.Matchmake(qa); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	if err := b.Matchmake(qb); err != nil {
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
	case matchedA != meet:
		t.Errorf("%s: matched %v, want %v", what, matchedA, meet)
	default:
		t.Logf("%s: matched %v", what, matchedA)
	}
	a.Disconnect()
	b.Disconnect()
}

// seedValue writes a player's rating record (their own storage write: a
// scratch server only).
func seedValue(t *testing.T, c *NakamaClient, game string, value map[string]any) {
	t.Helper()
	body, _ := json.Marshal(value)
	if code, out := playerStorage(t, c, http.MethodPut, "/v2/storage", map[string]any{"objects": []any{
		map[string]any{"collection": "ikemen_rating", "key": game, "value": string(body)}}}); code != http.StatusOK {
		t.Skipf("the server refuses players' rating writes (%d %v): this test needs a scratch server without the guard", code, out)
	}
}

// The matching windows from the settings: near_range 300, open searches
// near ones, older games at most 150.
func TestNakamaLive_RankingMatchingWindows(t *testing.T) {
	rankingModeOnly(t, "matching")
	for _, c := range []struct {
		a, b           float64
		scopeA, scopeB string
		meet           bool
	}{
		{1000, 1280, "near", "near", true},
		{1000, 1320, "near", "near", false},
		{1000, 1600, "open", "open", false},
		{1000, 1250, "open", "open", true},
		{1000, 1150, "", "near", false}, // the older game's 100
		{1000, 1080, "", "near", true},
	} {
		what := fmt.Sprintf("%v %q and %v %q", c.a, c.scopeA, c.b, c.scopeB)
		meetCase(t, what, "mw-"+randID(), c.a, c.b, 0, c.scopeA, c.scopeB, c.meet)
	}
	// Older games asking for 400 get 150.
	meetCaseRange(t, "older games' 400, clamped to 150 (200 apart)", "mw-"+randID(), 1000, 1200, 0, "", "", 400, false)
	meetCaseRange(t, "older games' 400, clamped to 150 (140 apart)", "mw-"+randID(), 1000, 1140, 0, "", "", 400, true)
	info := rankingInfoOf(t, mustLiveClient(t), "mw")
	if m := mapOf(info["matching"]); m["near_range"] != 300.0 || m["open"] != false {
		t.Fatalf("ranking info %v", info)
	}
}

func mustLiveClient(t *testing.T) *NakamaClient {
	c, _ := liveClient(t)
	return c
}

// entryScores reads the game's leaderboard records with Nakama's own API:
// each owner's score as Nakama keeps it.
func entryScores(t *testing.T, c *NakamaClient, game string) map[string]int64 {
	t.Helper()
	code, out := playerStorage(t, c, http.MethodGet, "/v2/leaderboard/ikemen_rating."+game+"?limit=100", nil)
	scores := map[string]int64{}
	if code == http.StatusNotFound {
		return scores
	}
	if code != http.StatusOK {
		t.Fatalf("leaderboard records: %d %v", code, out)
	}
	for _, r := range listOf(out["records"]) {
		m := mapOf(r)
		s, _ := strconv.ParseInt(fmt.Sprint(m["score"]), 10, 64)
		scores[fmt.Sprint(m["owner_id"])] = s
	}
	return scores
}

// The conservative score and the leaderboard's RD limit, with a period of
// 8.64 seconds: after a set both players' RD is 60 (score 890.24 and
// 869.78); one idle period later the first sweep (the first leaderboard
// read) writes their lower scores; two periods later their RD is over 75,
// and the sweep takes them off. A player's own ikemen_get_rating takes
// their entry off too.
func TestNakamaLive_RankingSweep(t *testing.T) {
	rankingModeOnly(t, "sweep")
	viewer, _ := liveClient(t)
	// Rescoring.
	g1 := "sw1-" + randID()
	a, recA := liveClient(t)
	b, recB := liveClient(t)
	_, na, _, _ := openSet(t, a, b, recA, recB, g1, true)
	if !near01(num(na["rd"]), 59.99) || !near01(num(na["rating"]), 1010.23) {
		t.Fatalf("set: %v", na)
	}
	before := entryScores(t, viewer, g1)
	ida, idb := a.Session().UserID, b.Session().UserID
	if before[ida] != int64(math.Floor((1010.231469-2*59.993787)*1000+0.5)) || before[idb] == 0 {
		t.Fatalf("entry scores %v", before)
	}
	time.Sleep(11 * time.Second)
	lb := leaderboardOf(t, viewer, map[string]any{"game": g1})
	after := entryScores(t, viewer, g1)
	if len(listOf(lb["records"])) != 2 || after[ida] >= before[ida] || after[idb] >= before[idb] || lb["rank_by"] != "conservative" || lb["label"] != "Score" {
		t.Fatalf("rescored: before %v, after %v (%v)", before, after, lb)
	}
	t.Logf("rescored after one idle period: %v -> %v; levels %v", before, after, listOf(lb["records"]))
	// Taken off by the sweep.
	g2 := "sw2-" + randID()
	c, recC := liveClient(t)
	d, recD := liveClient(t)
	openSet(t, c, d, recC, recD, g2, true)
	if n := len(entryScores(t, viewer, g2)); n != 2 {
		t.Fatalf("listed: %d", n)
	}
	time.Sleep(19 * time.Second)
	lb = leaderboardOf(t, viewer, map[string]any{"game": g2})
	if len(listOf(lb["records"])) != 0 || len(entryScores(t, viewer, g2)) != 0 {
		t.Fatalf("swept: %v", lb)
	}
	t.Logf("swept after two idle periods: no records")
	// Taken off by the player's own get_rating; the other stays until the
	// next sweep (5 minutes after this game's first).
	g3 := "sw3-" + randID()
	e, recE := liveClient(t)
	f, recF := liveClient(t)
	openSet(t, e, f, recE, recF, g3, true)
	ratingOf(t, e, g3) // the game's first sweep: nothing to do
	time.Sleep(19 * time.Second)
	r := ratingOf(t, e, g3)
	scores := entryScores(t, viewer, g3)
	if _, ok := scores[e.Session().UserID]; ok || r["rank"] != nil || len(scores) != 1 || num(r["rd"]) <= 75 {
		t.Fatalf("own entry: %v, scores %v", r, scores)
	}
	t.Logf("get_rating took the caller's own entry off (RD %v); the other stays: %v", r["rd"], scores)
	rankingLogHas(t, `ikemen ranking: default: Glicko-2 (start 1000, scale 400, RD 50 for a new player, 30 to 350, volatility 0.2, tau 0.5, RD grows every 0.0001 idle days); levels: the scores, labelled "Score"; ranked by rating less 2 RD; listed while RD is at most 75; matching: near 200, widened by RD up to 600, open on; no titles`)
}
