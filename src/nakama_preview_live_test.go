package main

// Live test of ikemen_ranking_preview on a Nakama with this branch's
// modules (NAKAMA_LIVE=1, see nakama_live_test.go; the http_key in
// NAKAMA_HTTP_KEY). It works whatever settings the server runs
// (NAKAMA_RANKING any mode): the board "before" must be the leaderboard's.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"strings"
	"testing"
)

// previewRPC calls ikemen_ranking_preview with the http_key; errors never
// show the URL (it has the key).
func previewRPC(t *testing.T, payload any) (map[string]any, error) {
	t.Helper()
	body, _ := json.Marshal(payload)
	url := fmt.Sprintf("http://127.0.0.1:%d/v2/rpc/ikemen_ranking_preview?http_key=%s&unwrap", livePort(), liveHTTPKey())
	resp, err := http.Post(url, "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("ikemen_ranking_preview: the server does not answer on port %d", livePort())
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return nil, newNakamaRPCError("ikemen_ranking_preview", resp.StatusCode, data)
	}
	var out map[string]any
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatalf("decode %q: %v", data, err)
	}
	return out, nil
}

func TestNakamaLive_RankingPreview(t *testing.T) {
	fixedEnabled(t)
	game := "pv-" + randID()
	a, recA := liveClient(t)
	b, recB := liveClient(t)
	c, recC := liveClient(t)
	d, recD := liveClient(t)
	// Two pairs of new players: every set is between players of the same
	// rating, so they meet whatever the matching windows.
	liveSet(t, a, b, recA, recB, game, true)
	liveSet(t, c, d, recC, recD, game, true)
	players := []*NakamaClient{a, b, c, d}

	// A player's session is refused; so is a payload without ranking.
	if _, err := a.CallRPC(context.Background(), "ikemen_ranking_preview", map[string]any{"game": game, "ranking": ""}); err == nil {
		t.Fatal("a player's session previewed")
	} else {
		wantRPCError(t, "preview with a player's session", err, 7, "http_key")
	}
	if _, err := previewRPC(t, map[string]any{"game": game}); err == nil {
		t.Fatal("a preview without ranking")
	} else {
		wantRPCError(t, "preview without ranking", err, 3, "ranking is required")
	}

	ratingsBefore := map[string]float64{}
	for _, p := range players {
		ratingsBefore[p.Session().UserID] = num(ratingOf(t, p, game)["rating"])
	}
	board := leaderboardOf(t, a, map[string]any{"game": game})
	records, _ := board["records"].([]any)

	out, err := previewRPC(t, map[string]any{"game": game, "ranking": `{"preset":"glicko2","placement":{"sets":0},"tiers":{"preset":"metals"}}`})
	if err != nil {
		t.Fatalf("preview: %v", err)
	}
	t.Logf("preview: scanned %v, warnings %v, problems %v", out["scanned"], out["warnings"], out["problems"])
	if num(out["scanned"]) != 4 || out["more"] != false || out["game"] != game {
		t.Fatalf("scanned %v more %v", out["scanned"], out["more"])
	}
	before, _ := out["before"].([]any)
	after, _ := out["after"].([]any)
	if len(before) != len(records) || len(after) != 4 {
		t.Fatalf("before %d rows (leaderboard %d), after %d", len(before), len(records), len(after))
	}
	// Before is the leaderboard: the same order, names, levels and titles.
	for i, r := range records {
		rec, row := r.(map[string]any), before[i].(map[string]any)
		if row["user_id"] != rec["user_id"] || row["name"] != rec["name"] || row["level_text"] != rec["level_text"] ||
			num(row["rank"]) != num(rec["rank"]) || fmt.Sprint(row["title"]) != fmt.Sprint(rec["title"]) {
			t.Fatalf("row %d: %v, leaderboard %v", i+1, row, rec)
		}
	}
	// After: Glicko-2 reads the stored ratings as they are; metal tiers by
	// score (Silver from 1000, Gold from 1100, ...).
	tiers, _ := out["tiers_after"].(map[string]any)
	wantTiers := map[string]float64{}
	for _, r := range after {
		row := r.(map[string]any)
		want := "bronze"
		for _, tier := range []struct {
			key string
			min float64
		}{{"silver", 1000}, {"gold", 1100}, {"platinum", 1200}, {"diamond", 1325}, {"master", 1475}} {
			if ratingsBefore[row["user_id"].(string)] >= tier.min {
				want = tier.key
			}
		}
		if row["tier_key"] != want || math.Abs(num(row["score"])-ratingsBefore[row["user_id"].(string)]) > 1e-5 {
			t.Fatalf("after row %v: want %s, rating %v", row, want, ratingsBefore[row["user_id"].(string)])
		}
		wantTiers[want]++
	}
	for k, n := range wantTiers {
		if num(tiers[k]) != n {
			t.Fatalf("tiers after %v, want %v", tiers, wantTiers)
		}
	}
	summary, _ := out["summary"].([]any)
	if len(summary) == 0 || !strings.Contains(fmt.Sprint(summary[0]), "default: Glicko-2") {
		t.Fatalf("summary %v", summary)
	}
	warnings, _ := out["warnings"].([]any)
	if os.Getenv("NAKAMA_RANKING") != "glicko2" && (len(warnings) != 1 || !strings.Contains(fmt.Sprint(warnings[0]), "the rating system changes (elo to glicko2)")) {
		t.Fatalf("warnings %v", warnings)
	}

	// Placement without tiers: the glicko2 preset's 5 hidden placement
	// sets hide all four players (one set each) and counts them placing.
	pl, err := previewRPC(t, map[string]any{"game": game, "ranking": `{"preset":"glicko2"}`})
	if err != nil {
		t.Fatalf("placement preview: %v", err)
	}
	if plAfter, _ := pl["after"].([]any); len(plAfter) != 0 || num(pl["listed_after"]) != 0 || num(pl["placing_after"]) != 4 {
		t.Fatalf("placement without tiers: %d rows, listed %v, placing %v", len(plAfter), pl["listed_after"], pl["placing_after"])
	}

	// A problem in the proposed value is the check's.
	bad, err := previewRPC(t, map[string]any{"game": game, "ranking": `{"default":{"ratng":{}}}`})
	if err != nil {
		t.Fatalf("bad preview: %v", err)
	}
	if problems, _ := bad["problems"].([]any); len(problems) == 0 || !strings.Contains(fmt.Sprint(problems), "did you mean rating?") {
		t.Fatalf("problems %v", bad["problems"])
	}

	// Nothing changed: the ratings and the leaderboard are as they were.
	for _, p := range players {
		if r := num(ratingOf(t, p, game)["rating"]); r != ratingsBefore[p.Session().UserID] {
			t.Fatalf("a rating changed: %v, was %v", r, ratingsBefore[p.Session().UserID])
		}
	}
	again := leaderboardOf(t, a, map[string]any{"game": game})
	if fmt.Sprint(again["records"]) != fmt.Sprint(board["records"]) {
		t.Fatalf("the leaderboard changed: %v, was %v", again["records"], board["records"])
	}
	if path := os.Getenv("NAKAMA_LOG"); path != "" {
		log, _ := os.ReadFile(path)
		if !strings.Contains(string(log), "ikemen ranking: preview for "+game+": 4 rating records read") {
			t.Errorf("the log has no preview line for %s", game)
		}
	}
}
