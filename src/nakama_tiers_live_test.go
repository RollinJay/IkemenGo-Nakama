package main

// Live tests of tiers and placement (IKEMEN_RANKING's tiers, placement,
// min_tier titles, show_tier_as_title), ikemen_ranking_info and the rank_*
// ticket properties, on a Nakama with this branch's modules. Enable with
// NAKAMA_LIVE=1 (see nakama_live_test.go) and say which settings the
// server runs with NAKAMA_RANKING (nakama_ranking_live_test.go):
//
//   tiers   liveRankingTiers: the metals tiers with an apex tier (Legend,
//           the top 1 from Master's floor) and announcements, 2 placement
//           sets, show_tier_as_title and a min_tier title.
//   saiyan  HDBZ's setup (spec §4.2) with the optional Saiyan tiers, by
//           Power level.
//   classic (also) no ranking settings: no tiers anywhere, and
//           ikemen_ranking_info answers with none.
//
// Ratings are seeded with the players' own storage writes, which a scratch
// server without the storage guard allows (as TestNakamaLive_RankedForgedQuery).

import (
	"encoding/json"
	"net/http"
	"os"
	"strconv"
	"testing"
	"time"
)

const liveRankingTiers = `{"default":{"tiers":{"preset":"metals","list":[{"key":"bronze","name":"Bronze"},{"key":"silver","name":"Silver","min":1000},{"key":"gold","name":"Gold","min":1100,"announce":"Welcome to {tier}!"},{"key":"platinum","name":"Platinum","min":1200},{"key":"diamond","name":"Diamond","min":1325},{"key":"master","name":"Master","min":1475},{"key":"legend","name":"Legend","min":1475,"top":1,"announce":"You are a {tier}!"}]},"placement":{"sets":2},"show_tier_as_title":true,"titles":[{"name":"Golden","min_tier":"gold"},{"name":"Starter","min_wins":2}]}}`

const liveRankingSaiyan = `{"default":{"preset":"elo_upset_rule","levels":{"label":"Power level","start":9001,"top":1000000000},"titles":[{"name":"God of Destruction","top":10,"min_wins":100}],"tiers":{"by":"level","demotion_buffer":25,"promotion_protect_sets":2,"list":[{"key":"earthling","name":"Earthling"},{"key":"saiyan","name":"Saiyan","min":9001},{"key":"elite","name":"Saiyan Elite","min":100000},{"key":"ssj","name":"Super Saiyan","min":1000000,"announce":"You transformed into {tier}!"},{"key":"ssj2","name":"Super Saiyan 2","min":10000000},{"key":"ssj3","name":"Super Saiyan 3","min":100000000},{"key":"ssjg","name":"Super Saiyan God","min":1000000000}]}}}`

// seedRating writes a player's rating record for a game they have not
// played (their own storage write: a scratch server only).
func seedRating(t *testing.T, c *NakamaClient, game string, rating float64, wins, losses int) {
	t.Helper()
	value, _ := json.Marshal(map[string]any{"rating": rating, "wins": wins, "losses": losses, "games": wins + losses})
	if code, out := playerStorage(t, c, http.MethodPut, "/v2/storage", map[string]any{"objects": []any{
		map[string]any{"collection": "ikemen_rating", "key": game, "value": string(value)}}}); code != http.StatusOK {
		t.Skipf("the server refuses players' rating writes (%d %v): this test needs a scratch server without the guard", code, out)
	}
}

func rankingInfoOf(t *testing.T, c *NakamaClient, game string) map[string]any {
	t.Helper()
	body, err := c.GetRankingInfo(t.Context(), game)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	_ = json.Unmarshal(body, &out)
	return out
}

func listOf(v any) []any {
	l, _ := v.([]any)
	return l
}

func mapOf(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

// Placement, then tiers: two placement sets with no tier, no title and no
// leaderboard entry; placed on the second; a promotion with the tier's
// announcement and a min_tier title; an apex tier for the top 1; the
// demotion buffer; the tier as the title of a player with none; the kept
// tier fields of the set's record; ikemen_ranking_info.
func TestNakamaLive_TiersFlow(t *testing.T) {
	rankingModeOnly(t, "tiers")
	game := "tr-" + randID()
	a, recA := liveClient(t)
	b, recB := liveClient(t)
	if r := ratingOf(t, a, game); r["tier"] != nil || r["rank"] != nil || num(mapOf(r["placement"])["needed"]) != 2 {
		t.Fatalf("a new player: %v", r)
	}
	info := rankingInfoOf(t, a, game)
	tiers, titles := listOf(info["tiers"]), listOf(info["titles"])
	if len(tiers) != 7 || mapOf(tiers[6])["name"] != "Legend" || num(mapOf(tiers[6])["top"]) != 1 || mapOf(tiers[1])["min_level_text"] != "1,000" ||
		len(listOf(mapOf(tiers[1])["divisions"])) != 3 || len(titles) != 2 || mapOf(titles[0])["text"] != "Gold or higher" ||
		num(mapOf(info["placement"])["sets"]) != 2 || mapOf(info["matching"])["near_range"] == nil {
		t.Fatalf("ranking info: %v", info)
	}
	_, na, nb := liveSet(t, a, b, recA, recB, game, true)
	if num(mapOf(na["placement"])["played"]) != 1 || na["tier"] != nil || na["title"] != nil || nb["tier"] != nil {
		t.Fatalf("placement set 1: %v / %v", na, nb)
	}
	board := leaderboardOf(t, a, map[string]any{"game": game})
	if len(listOf(board["records"])) != 0 || board["mine"] != nil || num(mapOf(board["placement"])["played"]) != 1 || board["tiers"] != true {
		t.Fatalf("leaderboard while placing: %v", board)
	}
	out, na, nb := liveSet(t, a, b, recA, recB, game, true)
	if na["placed"] != true || na["tier"] != "Silver III" || na["title"] != "Starter" || na["placement"] != nil || na["tier_key"] != "silver" {
		t.Fatalf("A placed: %v", na)
	}
	if nb["placed"] != true || nb["tier"] != "Bronze" || nb["title"] != "Bronze" || nb["next_tier"] != "Silver III" {
		t.Fatalf("B placed: %v", nb)
	}
	if res := mapOf(out["result"]); res["placed"] != true || res["tier"] != "Bronze" {
		t.Fatalf("B's answer: %v", out)
	}
	board = leaderboardOf(t, b, map[string]any{"game": game})
	records := listOf(board["records"])
	mine := mapOf(board["mine"])
	if len(records) != 2 || mapOf(records[0])["tier"] != "Silver III" || mapOf(records[1])["title"] != "Bronze" ||
		mine["next_tier"] != "Silver III" || mine["next_tier_level_text"] != "1,000" || board["placement"] != nil {
		t.Fatalf("leaderboard after placement: %v", board)
	}
	if r := ratingOf(t, a, game); r["tier"] != "Silver III" || num(r["rank"]) != 1 || r["tier_progress"] == nil {
		t.Fatalf("A's rating: %v", r)
	}

	// A promotion into Gold, with its announcement and the min_tier title.
	game2 := "tr-" + randID()
	c, recC := liveClient(t)
	d, recD := liveClient(t)
	seedRating(t, c, game2, 1095, 5, 0)
	seedRating(t, d, game2, 1095, 5, 0)
	_, nc, nd := liveSet(t, c, d, recC, recD, game2, true)
	if nc["promoted"] != true || nc["tier_before"] != "Silver I" || nc["tier"] != "Gold III" || nc["tier_announce"] != "Welcome to Gold III!" ||
		nc["title"] != "Golden" || nc["title_before"] != "Starter" {
		t.Fatalf("C promoted: %v", nc)
	}
	if nd["tier"] != "Silver I" || nd["demoted"] != nil || nd["tier_at_risk"] != nil {
		t.Fatalf("D: %v", nd)
	}
	set := rankedSet(t, nc["match_id"].(string))
	var kept map[string]any
	for _, p := range listOf(set["players"]) {
		if mapOf(p)["user_id"] == c.Session().UserID {
			kept = mapOf(mapOf(p)["result"])
		}
	}
	if kept["promoted"] != true || kept["tier"] != "Gold III" || kept["tier_before"] != "Silver I" {
		t.Fatalf("kept result: %v", set["players"])
	}

	// The apex tier: the top 1 from Master's floor is Legend; the
	// demotion buffer keeps the loser in Master.
	game3 := "tr-" + randID()
	e, recE := liveClient(t)
	f, recF := liveClient(t)
	seedRating(t, e, game3, 1480, 10, 0)
	seedRating(t, f, game3, 1480, 10, 0)
	_, ne, nf := liveSet(t, e, f, recE, recF, game3, true)
	if ne["tier"] != "Legend" || ne["promoted"] != true || ne["tier_announce"] != "You are a Legend!" || ne["tier_before"] != "Master" {
		t.Fatalf("E: %v", ne)
	}
	if nf["tier"] != "Master" || nf["demoted"] != nil || nf["tier_at_risk"] != true {
		t.Fatalf("F: %v", nf)
	}
	if r := ratingOf(t, f, game3); r["tier"] != "Master" || num(r["rank"]) != 2 {
		t.Fatalf("F's rating: %v", r)
	}
	t.Logf("placed A %v / B %v; C %v -> %v (%v); E %v (%v), F %v", na["tier"], nb["tier"], nc["tier_before"], nc["tier"], nc["tier_announce"], ne["tier"], ne["tier_announce"], nf["tier"])
	rankingLogHas(t, `ikemen ranking: default: classic Elo (start 1000, K 32, scale 400); levels: the ratings, labelled "Rating"; tiers by score: Bronze, Silver 1,000, Gold 1,100, Platinum 1,200, Diamond 1,325, Master 1,475, Legend 1,475 (top 1); 3 divisions, demotion buffer 25, 2 sets kept after a promotion; placement: 2 sets (not on the leaderboard meanwhile); titles: "Golden" (Gold or higher), "Starter" (2 wins); the tier is the title of players with none`)
}

// The server writes what the found screen shows into ranked tickets, over
// a game's own rank_* properties, and keeps it out of the query.
func TestNakamaLive_TiersTicketRank(t *testing.T) {
	rankingModeOnly(t, "tiers")
	game := "tt-" + randID()
	a, recA := liveClient(t)
	b, recB := liveClient(t)
	seedRating(t, a, game, 1040, 3, 0)
	seedRating(t, b, game, 1000, 0, 2)
	nameA := onlineNameOf(t, a)
	if err := a.sendEnvelope("matchmaker_add", map[string]any{
		"query":              "+properties.build:1.0.0 +properties.game:" + game + " +properties.mode:ranked +properties.region:r",
		"min_count":          2,
		"max_count":          2,
		"count_multiple":     1,
		"string_properties":  map[string]string{"game": game, "build": "1.0.0", "mode": "ranked", "region": "r", "ranked_client": rankedClientGeneration, "elo_scope": "near", "rank_tier": "God", "rank_name": "Forged", "rank_extra": "x"},
		"numeric_properties": map[string]float64{"elo": 1000, "elo_range": 200, "rank_step": 99},
	}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	if err := b.Matchmake(NakamaMatchmakerRequest{Mode: "ranked", Elo: 1000, EloRange: 100, Game: game, GameBuild: "1.0.0", Region: "r", RankedScope: "near"}); err != nil {
		t.Fatal(err)
	}
	evB, ok := recB.waitFor(t, 30*time.Second, func(ev NakamaEvent) bool { return ev.Type == "matchmaker_matched" })
	if !ok {
		t.Fatal("no matchmaker_matched")
	}
	if _, ok := recA.waitFor(t, 10*time.Second, func(ev NakamaEvent) bool { return ev.Type == "matchmaker_matched" }); !ok {
		t.Fatal("A: no matchmaker_matched")
	}
	props := map[string]map[string]any{}
	for _, u := range evB.Matchmaker.Users {
		props[u.Presence.UserID] = u.Properties
	}
	pa, pb := props[a.Session().UserID], props[b.Session().UserID]
	if pa["rank_tier"] != "Silver II" || pa["rank_step"] != float64(2) || pa["rank_name"] != nameA || pa["rank_level"] != "1,040" ||
		pa["rank_label"] != "Rating" || pa["rank_title"] != "Starter" || pa["rank_extra"] != nil {
		t.Fatalf("A's ticket: %v", pa)
	}
	if pb["rank_tier"] != "Silver III" || pb["rank_step"] != float64(1) || pb["rank_title"] != "Silver III" {
		t.Fatalf("B's ticket: %v", pb)
	}
	// The pairing hands B's game A's rank (status().peer_rank), once it is
	// in the session's match (the game joins at once).
	join(t, b, recB, evB.Matchmaker.MatchID)
	st := b.Status()
	if st.Pairing == nil || st.Pairing.PeerRank["rank_tier"] != "Silver II" || st.Pairing.PeerRank["rank_name"] != nameA {
		t.Fatalf("B's pairing: %+v", st.Pairing)
	}
	t.Logf("A's ticket: %v; B's: tier %v step %v title %v", pa, pb["rank_tier"], pb["rank_step"], pb["rank_title"])
}

// HDBZ's setup with the Saiyan tiers: two players at 1400 (Saiyan Elite);
// the winner reaches a Power level of 1,000,000 and more and transforms.
func TestNakamaLive_TiersSaiyan(t *testing.T) {
	rankingModeOnly(t, "saiyan")
	game := "ts-" + randID()
	a, recA := liveClient(t)
	b, recB := liveClient(t)
	if r := ratingOf(t, a, game); r["tier"] != "Saiyan" || r["level_text"] != "9,001" {
		t.Fatalf("a new player: %v", r)
	}
	seedRating(t, a, game, 1400, 5, 0)
	seedRating(t, b, game, 1400, 5, 0)
	_, na, nb := liveSet(t, a, b, recA, recB, game, true)
	if na["tier"] != "Super Saiyan" || na["tier_before"] != "Saiyan Elite" || na["tier_announce"] != "You transformed into Super Saiyan!" || na["promoted"] != true {
		t.Fatalf("A: %v", na)
	}
	if nb["tier"] != "Saiyan Elite" || nb["demoted"] != nil || na["title"] != nil {
		t.Fatalf("B: %v", nb)
	}
	info := rankingInfoOf(t, a, game)
	if tiers := listOf(info["tiers"]); len(tiers) != 7 || mapOf(tiers[3])["min_level_text"] != "1,000,000" || info["label"] != "Power level" ||
		mapOf(info["levels"])["top_text"] != "1,000,000,000" {
		t.Fatalf("info: %v", info)
	}
	t.Logf("A %v -> %v (%v, %v); B %v", na["level_before_text"], na["level_text"], na["tier"], na["tier_announce"], nb["tier"])
}

// Without settings: no tier in any answer, and ikemen_ranking_info says
// classic Elo with no tiers or titles.
func TestNakamaLive_TiersNone(t *testing.T) {
	rankingModeOnly(t, "classic")
	game := "tn-" + randID()
	a, _ := liveClient(t)
	info := rankingInfoOf(t, a, game)
	if info["system_name"] != "classic Elo" || len(listOf(info["tiers"])) != 0 || listOf(info["tiers"]) == nil || len(listOf(info["titles"])) != 0 ||
		num(mapOf(info["placement"])["sets"]) != 0 {
		t.Fatalf("info: %v", info)
	}
	if r := ratingOf(t, a, game); r["tier"] != nil || r["placement"] != nil {
		t.Fatalf("rating: %v", r)
	}
}

// TestNakamaLive_TiersScreen helps look at the screens with tiers (the
// RANKINGS screen, the searching, found and result texts) on a scratch
// server: NAKAMA_SCREEN_GAME names the game and NAKAMA_SCREEN_STEP what to
// do. "seed" gives the game players in several tiers; "client" plays one
// ranked set, won, as the account of the device NAKAMA_SCREEN_DEVICE (a
// game's save/nakama_device_id), named NAKAMA_SCREEN_NAME, both players
// seeded at the rating NAKAMA_SCREEN_SEED when it is set, against the
// device NAKAMA_SCREEN_OPPONENT_DEVICE when it is set (a repeat
// opponent), with NAKAMA_SCREEN_POINTS ladder points when it is set (both
// at rating 1000), lost instead with NAKAMA_SCREEN_LOSE; "seedpoints" gives a ladder game (ladder_points)
// players in several tiers by points; "opponent"
// queues a seeded player for NAKAMA_SCREEN_HOLD seconds so that the
// game's ranked search finds them. Skipped without NAKAMA_SCREEN_GAME.
func TestNakamaLive_TiersScreen(t *testing.T) {
	fixedEnabled(t)
	game := os.Getenv("NAKAMA_SCREEN_GAME")
	if game == "" {
		t.Skip("NAKAMA_SCREEN_GAME not set")
	}
	build := os.Getenv("NAKAMA_SCREEN_BUILD")
	named := func(device, name string) (*NakamaClient, *evRecorder) {
		if device == "" {
			device = randID()
		}
		c := NewNakamaClient(NakamaConfig{Host: "127.0.0.1", Port: livePort(), ServerKey: liveServerKey(), DeviceID: device, Game: game, GameBuild: build, RequestTTL: 5 * time.Second})
		rec := newRecorder()
		c.SetEventHandler(rec.fn)
		if err := c.Connect(t.Context()); err != nil {
			t.Fatalf("connect: %v", err)
		}
		t.Cleanup(c.Disconnect)
		if name != "" {
			if _, err := c.SetAccountName(t.Context(), name); err != nil {
				t.Fatal(err)
			}
		}
		return c, rec
	}
	var lastLoss map[string]any
	play := func(w, l *NakamaClient, rw, rl *evRecorder) map[string]any {
		req := NakamaMatchmakerRequest{Mode: "ranked", Elo: 1000, EloRange: 100, Game: game, GameBuild: build, RankedScope: "open"}
		if err := w.Matchmake(req); err != nil {
			t.Fatal(err)
		}
		if err := l.Matchmake(req); err != nil {
			t.Fatal(err)
		}
		var matchID string
		for _, rec := range []*evRecorder{rw, rl} {
			ev, ok := rec.waitFor(t, 30*time.Second, func(ev NakamaEvent) bool { return ev.Type == "matchmaker_matched" })
			if !ok {
				t.Fatal("no matchmaker_matched")
			}
			matchID = ev.Matchmaker.MatchID
		}
		winner := w.Session().UserID
		if out, err := claim(w, matchID, 1, winner); err != nil || out["status"] != "open" {
			t.Fatalf("first claim: %v %v", out, err)
		}
		if out, err := claim(l, matchID, 1, winner); err != nil || out["status"] != "settled" {
			t.Fatalf("second claim: %v %v", out, err)
		}
		lastLoss = waitNotification(t, rl, "ikemen_ranked_settled", matchID)
		return waitNotification(t, rw, "ikemen_ranked_settled", matchID)
	}
	switch os.Getenv("NAKAMA_SCREEN_STEP") {
	case "seed":
		for _, s := range []struct {
			w, l   string
			rw, rl float64
		}{{"Kai", "Lin", 1490, 1470}, {"Mo", "Ny", 1250, 1200}, {"Ox", "Pi", 1110, 1100}, {"Qu", "Ra", 1010, 990}} {
			w, rw := named("", s.w)
			l, rl := named("", s.l)
			seedRating(t, w, game, s.rw, 10, 2)
			seedRating(t, l, game, s.rl, 8, 4)
			n := play(w, l, rw, rl)
			t.Logf("%s beat %s: %v (%v)", s.w, s.l, n["tier"], n["tier_announce"])
		}
	case "seedpoints":
		for _, s := range []struct {
			w, l   string
			pw, pl float64
		}{{"Kai", "Lin", 1000, 640}, {"Mo", "Ny", 600, 330}, {"Ox", "Pi", 290, 150}, {"Qu", "Ra", 90, 40}} {
			w, rw := named("", s.w)
			l, rl := named("", s.l)
			seedValue(t, w, game, map[string]any{"rating": 1000, "points": s.pw, "wins": 10, "losses": 2, "games": 12})
			seedValue(t, l, game, map[string]any{"rating": 1000, "points": s.pl, "wins": 8, "losses": 4, "games": 12})
			n := play(w, l, rw, rl)
			t.Logf("%s beat %s: %v points, %v", s.w, s.l, n["points"], n["tier"])
		}
	case "client":
		c, rc := named(os.Getenv("NAKAMA_SCREEN_DEVICE"), os.Getenv("NAKAMA_SCREEN_NAME"))
		// NAKAMA_SCREEN_OPPONENT_DEVICE: the same opponent every time (a
		// repeat opponent); a new one without it.
		o, ro := named(os.Getenv("NAKAMA_SCREEN_OPPONENT_DEVICE"), "Rookie")
		if seed, err := strconv.ParseFloat(os.Getenv("NAKAMA_SCREEN_SEED"), 64); err == nil {
			seedRating(t, c, game, seed, 5, 0)
			seedRating(t, o, game, seed, 5, 0)
		}
		if pts, err := strconv.ParseFloat(os.Getenv("NAKAMA_SCREEN_POINTS"), 64); err == nil {
			seedValue(t, c, game, map[string]any{"rating": 1000, "points": pts, "wins": 5, "losses": 0, "games": 5})
			seedValue(t, o, game, map[string]any{"rating": 1000, "points": pts, "wins": 5, "losses": 0, "games": 5})
		}
		var n map[string]any
		if os.Getenv("NAKAMA_SCREEN_LOSE") != "" {
			// NAKAMA_SCREEN_LOSE: the device's account loses the set.
			play(o, c, ro, rc)
			n = lastLoss
		} else {
			n = play(c, o, rc, ro)
		}
		t.Logf("client: %v %v %v %v", n["level_text"], n["tier"], n["placement"], n["points"])
	case "opponent":
		o, ro := named("", "Ox Two")
		seedRating(t, o, game, 1105, 6, 3)
		if err := o.Matchmake(NakamaMatchmakerRequest{Mode: "ranked", Elo: 1000, EloRange: 100, Game: game, GameBuild: build, RankedScope: "open"}); err != nil {
			t.Fatal(err)
		}
		if _, ok := ro.waitFor(t, 60*time.Second, func(ev NakamaEvent) bool { return ev.Type == "matchmaker_matched" }); !ok {
			t.Fatal("no match")
		}
		hold, _ := strconv.Atoi(os.Getenv("NAKAMA_SCREEN_HOLD"))
		time.Sleep(time.Duration(hold) * time.Second)
	}
}
