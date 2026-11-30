package main

// Live tests of ladder points (phase 4 of IKEMEN_RANKING) on a Nakama with
// this branch's modules. Enable with NAKAMA_LIVE=1 (see
// nakama_live_test.go) and say which settings the server runs with
// NAKAMA_RANKING (nakama_ranking_live_test.go):
//
//   ladder  liveRankingLadder: the ladder_points preset (20 points a win,
//           10 a loss, an upset bonus, the metals_points tiers with their
//           floors, 3 listed placement sets, 3 free sets a day against
//           one opponent), matched by a hidden classic Elo; the game
//           lp-off turns points off with false. The server's Nakama
//           settings file also sets liveLadderLevels, an IKEMEN_LEVELS for
//           another game only, which must leave the LP label alone.
//
// Ratings are seeded with the players' own storage writes, which a scratch
// server without the storage guard allows (as TestNakamaLive_RankedScope).

import (
	"testing"
	"time"
)

const liveRankingLadder = `{"default":{"preset":"ladder_points"},"games":{"lp-off":{"points":false}}}`

const liveLadderLevels = `{"games":{"lp-other":{"start":100,"top":10000,"label":"Rank"}}}`

// The ladder: a first set gives the winner 20 points and the loser none
// (the floor), while the hidden rating moves ±16; placing players are
// listed, sorted by points; ikemen_get_rating, ikemen_leaderboard and
// ikemen_ranking_info say the game is ranked by points; a player who
// reaches Gold is promoted, and the Gold floor (300) holds through losses;
// an upset win adds the bonus.
func TestNakamaLive_LadderFlow(t *testing.T) {
	rankingModeOnly(t, "ladder")
	game := "lp-" + randID()
	a, recA := liveClient(t)
	b, recB := liveClient(t)
	out, na, nb := liveSet(t, a, b, recA, recB, game, true)
	if num(na["points"]) != 20 || num(na["points_before"]) != 0 || num(nb["points"]) != 0 || na["label"] != "LP" || na["level_text"] != "20" ||
		na["change_text"] != "+20" || nb["change_text"] != "+0" {
		t.Fatalf("first set: %v / %v", na, nb)
	}
	if num(na["rating"]) != 1016 || num(nb["rating"]) != 984 || num(mapOf(na["placement"])["played"]) != 1 || num(mapOf(na["placement"])["needed"]) != 3 {
		t.Fatalf("the hidden rating and placement: %v / %v", na, nb)
	}
	if result := mapOf(out["result"]); num(result["points"]) != 0 || num(result["points_before"]) != 0 || out["level_text"] != "0" || out["label"] != "LP" {
		t.Fatalf("b's answer: %v", out)
	}
	t.Logf("set 1: points %v / %v, hidden rating %v / %v", na["points"], nb["points"], na["rating"], nb["rating"])
	r := ratingOf(t, a, game)
	if num(r["points"]) != 20 || num(r["score"]) != 20 || r["rank_by"] != "points" || r["system"] != "elo" || num(r["rating"]) != 1016 || r["label"] != "LP" ||
		num(mapOf(r["placement"])["played"]) != 1 {
		t.Fatalf("get_rating: %v", r)
	}
	lb := leaderboardOf(t, b, map[string]any{"game": game})
	records := listOf(lb["records"])
	if lb["rank_by"] != "points" || lb["label"] != "LP" || len(records) != 2 || mapOf(records[0])["user_id"] != a.Session().UserID ||
		mapOf(records[0])["level_text"] != "20" || mapOf(records[1])["level_text"] != "0" || mapOf(mapOf(lb["mine"])["placement"]) == nil {
		t.Fatalf("placing players listed, by points: %v", lb)
	}
	info := rankingInfoOf(t, a, game)
	points := mapOf(info["points"])
	tiers := listOf(info["tiers"])
	if info["system_name"] != "ladder points" || info["rank_by"] != "points" || num(points["win"]) != 20 || num(points["loss"]) != 10 ||
		num(points["upset_bonus_max"]) != 10 || info["tier_floor"] != true || len(tiers) != 5 || mapOf(tiers[2])["min_level_text"] != "300" {
		t.Fatalf("ranking info: %v", info)
	}

	// Near Gold: a promotion, then the Gold floor.
	game2 := "lp-" + randID()
	p, recP := liveClient(t)
	q, recQ := liveClient(t)
	seedValue(t, p, game2, map[string]any{"rating": 1000, "points": 290, "wins": 15, "losses": 5, "games": 20})
	seedValue(t, q, game2, map[string]any{"rating": 1000, "points": 200, "wins": 10, "losses": 10, "games": 20})
	_, np, _ := liveSet(t, p, q, recP, recQ, game2, true)
	if num(np["points"]) != 310 || np["tier"] != "Gold III" || np["promoted"] != true || np["tier_before"] != "Silver I" || np["next_tier"] != "Gold II" {
		t.Fatalf("promoted: %v", np)
	}
	t.Logf("promoted: %v -> %v at %v points", np["tier_before"], np["tier"], np["points"])
	for i, want := range []float64{300, 300} {
		_, np, _ = liveSet(t, p, q, recP, recQ, game2, false)
		if num(np["points"]) != want || np["tier"] != "Gold III" || np["demoted"] != nil {
			t.Fatalf("loss %d: %v", i+1, np)
		}
	}
	t.Logf("the Gold floor held: %v points after two losses", np["points"])
	rp := ratingOf(t, p, game2)
	if num(rp["points"]) != 300 || rp["tier"] != "Gold III" || num(rp["level"]) != 300 || num(rp["rank"]) != 1 || num(mapOf(rp["stats"])["peak_level"]) != 310 {
		t.Fatalf("p's rating: %v", rp)
	}
	lb = leaderboardOf(t, q, map[string]any{"game": game2})
	if first := mapOf(listOf(lb["records"])[0]); first["user_id"] != p.Session().UserID || first["level_text"] != "300" || first["tier"] != "Gold III" {
		t.Fatalf("leaderboard: %v", lb)
	}

	// An upset: 900 beats 1300, +20 and 8 (2 per 100 below).
	game3 := "lp-" + randID()
	u, recU := liveClient(t)
	v, recV := liveClient(t)
	seedValue(t, u, game3, map[string]any{"rating": 900, "points": 50, "wins": 3, "losses": 3, "games": 6})
	seedValue(t, v, game3, map[string]any{"rating": 1300, "points": 120, "wins": 3, "losses": 3, "games": 6})
	pair := rankedPairOfOpen(t, u, v, recU, recV, game3)
	if out, err := claim(u, pair, 1, u.Session().UserID); err != nil || out["status"] != "open" {
		t.Fatalf("first claim: %v %v", out, err)
	}
	if out, err := claim(v, pair, 1, u.Session().UserID); err != nil || out["status"] != "settled" {
		t.Fatalf("second claim: %v %v", out, err)
	}
	nu := waitNotification(t, recU, "ikemen_ranked_settled", pair)
	nv := waitNotification(t, recV, "ikemen_ranked_settled", pair)
	if num(nu["points"]) != 78 || num(nv["points"]) != 110 {
		t.Fatalf("upset: %v / %v", nu, nv)
	}
	t.Logf("upset: %v -> %v points (rating %v -> %v)", nu["points_before"], nu["points"], nu["rating_before"], nu["rating"])
	list, err := serverRPC(t, "ikemen_ranked_list", map[string]any{"match_id": pair, "status": "all"})
	if err != nil {
		t.Fatal(err)
	}
	for _, pl := range listOf(mapOf(listOf(list["sets"])[0])["players"]) {
		res := mapOf(mapOf(pl)["result"])
		if mapOf(pl)["user_id"] == u.Session().UserID && (num(res["points"]) != 78 || num(res["points_before"]) != 50) {
			t.Fatalf("moderators' list: %v", pl)
		}
	}
	rankingLogHas(t, `ikemen ranking: default: ladder points (start 0, a win +20, a loss -10, an upset bonus of 2 per 100 rating points up to 10, floor 0), ranked by points; matched by classic Elo (start 1000, K 32, scale 400); levels: the points, labelled "LP"; repeat limit: 3 sets against one opponent within 24 hours count fully, then each 0.5 times the one before (at least 0.1); tiers by points: Bronze, Silver 100, Gold 300, Platinum 600, Diamond 1,000; 3 divisions, a tier reached is kept, and so are its points; placement: 3 sets (on the leaderboard); no titles`)
}

// rankedPairOfOpen finds a and b a ranked session of game with open
// searches (ratings far apart still meet): its match id.
func rankedPairOfOpen(t *testing.T, a, b *NakamaClient, recA, recB *evRecorder, game string) string {
	t.Helper()
	req := NakamaMatchmakerRequest{Mode: "ranked", Elo: 1000, EloRange: 100, Game: game, GameBuild: "1.0.0", Region: "r", RankedScope: "open"}
	if err := a.Matchmake(req); err != nil {
		t.Fatal(err)
	}
	if err := b.Matchmake(req); err != nil {
		t.Fatal(err)
	}
	id := ""
	for _, rec := range []*evRecorder{recA, recB} {
		ev, ok := rec.waitFor(t, 30*time.Second, func(ev NakamaEvent) bool { return ev.Type == "matchmaker_matched" })
		if !ok {
			t.Fatal("no matchmaker_matched")
		}
		id = ev.Matchmaker.MatchID
	}
	return id
}

// Matching uses the hidden rating, never the points: two players rated
// 1500 meet with near searches though their points are 500 apart, and
// their tickets show the points as the level.
func TestNakamaLive_LadderMatchesByRating(t *testing.T) {
	rankingModeOnly(t, "ladder")
	game := "lp-" + randID()
	a, recA := liveClient(t)
	b, recB := liveClient(t)
	seedValue(t, a, game, map[string]any{"rating": 1500, "points": 0, "wins": 5, "losses": 5, "games": 10})
	seedValue(t, b, game, map[string]any{"rating": 1500, "points": 500, "wins": 5, "losses": 5, "games": 10})
	pairing := rankedPairOf(t, a, b, recA, recB, game, 1)
	props := pairing.props
	if num(props["elo"]) != 1500 || (props["rank_level"] != "0" && props["rank_level"] != "500") || props["rank_label"] != "LP" {
		t.Fatalf("ticket properties: %v", props)
	}
	t.Logf("met at rating %v with points 0 and 500; ticket level %v %v", props["elo"], props["rank_label"], props["rank_level"])
}

// "points": false under the ladder_points default: the game lp-off is
// plain classic Elo, ranked and levelled by the rating, labelled "Rating",
// with no tiers; the log names what false left out of the preset.
func TestNakamaLive_LadderOff(t *testing.T) {
	rankingModeOnly(t, "ladder")
	game := "lp-off"
	a, recA := liveClient(t)
	b, recB := liveClient(t)
	_, na, nb := liveSet(t, a, b, recA, recB, game, true)
	if na["points"] != nil || na["label"] != "Rating" || num(na["rating"]) != 1016 || na["level_text"] != "1,016" || na["tier"] != nil ||
		num(nb["rating"]) != 984 || nb["tier"] != nil {
		t.Fatalf("set: %v / %v", na, nb)
	}
	t.Logf("set: %v %v / %v, tier %v", na["label"], na["level_text"], nb["level_text"], na["tier"])
	r := ratingOf(t, a, game)
	if r["rank_by"] != "rating" || r["label"] != "Rating" || r["points"] != nil || r["tier"] != nil {
		t.Fatalf("get_rating: %v", r)
	}
	info := rankingInfoOf(t, a, game)
	if info["rank_by"] != "rating" || info["points"] != nil || len(listOf(info["tiers"])) != 0 || info["system_name"] == "ladder points" {
		t.Fatalf("ranking info: %v", info)
	}
	rankingLogHas(t,
		`ikemen ranking: game "lp-off": points false also leaves out the ladder_points preset's rank_by "points" (ranked by rating), the label "LP" and the metals_points tiers`,
		`ikemen ranking: game "lp-off": classic Elo (start 1000, K 32, scale 400); levels: the ratings, labelled "Rating"; repeat limit: 3 sets against one opponent within 24 hours count fully, then each 0.5 times the one before (at least 0.1); placement: 3 sets (on the leaderboard); no titles`)
}
