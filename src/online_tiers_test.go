package main

// The client's side of tiers and placement: the result, searching and
// found texts (online.lua), the RANKINGS rows and the HOW RANKING WORKS
// lines (lobby.lua), the screenpack's new keys, the found screen's rank
// properties (status().peer_rank) and nakama.getRankingInfo.

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	lua "github.com/yuin/gopher-lua"
)

func TestOnlineSettledTextTiers(t *testing.T) {
	l := loadOnlineLua(t)
	base := `{won = true, label = "Rating", level_before_text = "1,090", level_text = "1,106", change_text = "+16"`
	head := "You won the ranked set.\nRating 1,090 -> 1,106 (+16)"
	for _, c := range []struct {
		fields, want string
	}{
		{`, tier = "Gold III", tier_before = "Silver I", promoted = true`, head + "\nPromoted to Gold III!"},
		{`, tier = "Gold III", promoted = true, tier_announce = "Welcome to Gold III!"`, head + "\nWelcome to Gold III!"},
		{`, tier = "Silver II", tier_before = "Silver I", demoted = true`, head + "\nDemoted to Silver II"},
		{`, tier = "Silver II", placed = true`, head + "\nPlaced in Silver II!"},
		{`, placement = {label = "Placement", played = 2, needed = 5}`, head + "\nPlacement set 2 of 5"},
		{`, tier = "Silver II", tier_before = "Silver II"`, head},
		// The title line after the tier line; a streak only with room.
		{`, tier = "Gold III", promoted = true, title = "Golden"`, head + "\nPromoted to Gold III!\nNew title: Golden!"},
		{`, tier = "Gold III", promoted = true, title = "Golden", title_before = "Golden", streak = 5`, head + "\nPromoted to Gold III!\nGolden"},
		{`, tier = "Gold III", promoted = true, streak = 5`, head + "\nPromoted to Gold III!\n5 wins in a row!"},
		{`, streak = 2`, head},
		{`, streak = 3, weight = 0.5`, head + "\n3 wins in a row!"},
		{`, weight = 0.5`, head + "\nRepeat opponent: smaller change"},
		// show_tier_as_title: a title that only repeats the tier.
		{`, tier = "Silver I", tier_before = "Silver I", title = "Silver I", title_before = "Silver I"`, head},
		{`, tier = "Gold III", tier_before = "Silver I", promoted = true, title = "Gold III", title_before = "Silver I"`, head + "\nPromoted to Gold III!"},
		// A kept title earned.
		{`, titles_earned = {"Giant Slayer"}, title = "Champion", title_before = "Champion"`, head + "\nTitle earned: Giant Slayer!"},
	} {
		if err := l.DoString("got = online.f_settledText(" + base + c.fields + "})"); err != nil {
			t.Fatal(err)
		}
		if got := l.GetGlobal("got").String(); got != c.want {
			t.Errorf("%s: %q, want %q", c.fields, got, c.want)
		}
		if n := strings.Count(l.GetGlobal("got").String(), "\n") + 1; n > 4 {
			t.Errorf("%s: %d lines", c.fields, n)
		}
	}
}

func TestOnlineSearchAndFoundText(t *testing.T) {
	l := loadOnlineLua(t)
	if err := l.DoString(`
		local s = 'Searching for an opponent...'
		old = online.f_searchText(s, {label = "Power level", level_text = "9,001", title = "God of Destruction"}, nil)
		old_last = online.f_searchText(s, {label = "Power level", level_text = "9,001", title = "God of Destruction"}, "Last ranked set: x")
		tier = online.f_searchText(s, {label = "Rating", level_text = "1,040", tier = "Silver II", title = "Golden"}, nil)
		tier_last = online.f_searchText(s, {label = "Rating", level_text = "1,040", tier = "Silver II", title = "Golden"}, "Last ranked set: x\ny\nz")
		tier_long = online.f_searchText(s, {label = "Rating", level_text = "1,040", tier = "Silver II", title = "Golden"}, "Last ranked set: x\ny\nz\nw")
		old_long = online.f_searchText(s, {label = "Power level", level_text = "9,001", title = "God of Destruction"}, "Last ranked set: x\ny\nz")
		placing = online.f_searchText(s, {label = "Rating", level_text = "1,000", placement = {label = "Placement", played = 1, needed = 5}}, nil)
		same = online.f_searchText(s, {label = "Rating", level_text = "1,040", tier = "Silver II", title = "Silver II"}, nil)
		none = online.f_searchText(s, nil, nil)
		found = online.f_foundText({rank_name = "KAI", rank_label = "Power level", rank_level = "10,840", rank_tier = "Saiyan", rank_step = 1}, false)
		found_plain = online.f_foundText({rank_name = "KAI", rank_label = "Rating", rank_level = "1,016"}, true)
		found_old = online.f_foundText(nil, false)
		found_none = online.f_foundText({rank_tier = "x"}, false)
		first3 = online.f_firstLines("a\nb\nc\nd", 3)
		first_short = online.f_firstLines("a\nb", 3)
	`); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ name, want string }{
		{"old", "Searching for an opponent...\nPower level 9,001\nGod of Destruction"},
		{"old_last", "Searching for an opponent...\nPower level 9,001\nGod of Destruction\nLast ranked set: x"},
		{"tier", "Searching for an opponent...\nRating 1,040\nSilver II\nGolden"},
		{"tier_last", "Searching for an opponent...\nRating 1,040\nSilver II\nLast ranked set: x\ny\nz"},
		{"tier_long", "Searching for an opponent...\nRating 1,040\nLast ranked set: x\ny\nz\nw"},
		{"old_long", "Searching for an opponent...\nPower level 9,001\nGod of Destruction\nLast ranked set: x\ny\nz"},
		{"placing", "Searching for an opponent...\nRating 1,000\nPlacement 1/5"},
		{"same", "Searching for an opponent...\nRating 1,040\nSilver II"},
		{"none", "Searching for an opponent..."},
		{"found", "Opponent found: KAI\nPower level 10,840 Saiyan"},
		{"found_plain", "Opponent found: KAI\nRating 1,016\nTrying another way to connect..."},
		{"first3", "a\nb\nc"},
		{"first_short", "a\nb"},
	} {
		if got := l.GetGlobal(c.name).String(); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
	if l.GetGlobal("found_old") != lua.LNil || l.GetGlobal("found_none") != lua.LNil {
		t.Errorf("found without the server's rank: %v %v", l.GetGlobal("found_old"), l.GetGlobal("found_none"))
	}
}

// The RANKINGS rows with tiers and placement, and the lines of HOW
// RANKING WORKS.
func TestLobbyRankingTiers(t *testing.T) {
	runLobbyLua(t, `
local d = lobby.f_rankingRows({label = "Rating", tiers = true, records = {
	{rank = 1, user_id = "u1", name = "KAI", level_text = "1,500", wins = 12, tier = "Legend", tier_key = "legend", tier_index = 7, division = 0, title = "Champion"},
	{rank = 2, user_id = "u2", name = "Bo", level_text = "1,040", wins = 3, tier = "Silver II", tier_key = "silver", tier_index = 2, title = "Silver II"},
	{rank = 3, user_id = "u3", name = "Cy", level_text = "1,000", wins = 0, placement = {label = "Placement", played = 1, needed = 3}},
}, mine = {rank = 2, user_id = "u2", name = "Bo", level_text = "1,040", wins = 3, tier = "Silver II", tier_key = "silver",
	next_tier = "Silver I", next_tier_level_text = "1,067", tier_progress = 20}}, "u2")
check(d.tiers == true and d.rows[1].tier == "Legend" and d.rows[1].tier_key == "legend" and d.rows[1].title == "Champion", "row 1")
check(d.rows[2].title == "" and d.rows[2].tier == "Silver II", "a title that repeats the tier: %s", d.rows[2].title)
check(d.rows[3].tier == "Placement 1/3", "placing row: %s", d.rows[3].tier)
check(d.mine.next_tier == "Silver I" and d.mine.next_tier_level_text == "1,067" and d.mine.tier_progress == 20, "mine")
local p = lobby.f_rankingRows({label = "Rating", tiers = true, records = {}, placement = {label = "Placement", played = 1, needed = 3}}, "me")
check(p.placement.played == 1 and p.placement.needed == 3 and p.mine == nil, "placing caller")
local old = lobby.f_rankingRows({label = "Rating", records = {{rank = 1, user_id = "u", name = "A", level_text = "1,016", wins = 1}}}, "me")
check(old.tiers == false and old.rows[1].tier == "" and old.placement == nil, "an older server")

local lines = lobby.f_rankingInfoLines({placement = {sets = 3, label = "Placement"},
	tiers = {{key = "bronze", name = "Bronze", index = 1, divisions = {}}, {key = "silver", name = "Silver", min_level_text = "1,000"},
	         {key = "legend", name = "Legend", min_level_text = "1,475", top = 10}},
	titles = {{key = "god", name = "God of Destruction", text = "Top 10 and 100 wins"}}})
local kinds = {}
for _, x in ipairs(lines) do kinds[#kinds + 1] = x.kind end
check(table.concat(kinds, ",") == "placement,tiersheader,floor,tier,apex,titlesheader,titleitem", "kinds %s", table.concat(kinds, ","))
check(lines[5].args[1] == "Legend" and lines[5].args[2] == "1,475" and lines[5].args[3] == 10 and lines[7].args[2] == "Top 10 and 100 wins", "args")
check(#lobby.f_rankingInfoLines({placement = {sets = 0}, tiers = {}, titles = {}}) == 0 and #lobby.f_rankingInfoLines(nil) == 0, "nothing")
check(#lobby.f_rankingInfoLines({system = "elo", system_name = "classic Elo", rank_by = "rating", placement = {sets = 0}, tiers = {}, titles = {}}) == 0, "classic: nothing")
-- Glicko-2: the system, the conservative score and repeat opponents.
local g = lobby.f_rankingInfoLines({system = "glicko2", system_name = "Glicko-2", rank_by = "conservative", ["repeat"] = {free_sets = 3, window_hours = 24},
	placement = {sets = 5, label = "Placement"}, tiers = {}, titles = {}})
kinds = {}
for _, x in ipairs(g) do kinds[#kinds + 1] = x.kind end
check(table.concat(kinds, ",") == "system,conservative,repeat,placement" and g[1].args[1] == "Glicko-2" and g[3].args[1] == 3 and g[3].args[2] == "24", "glicko2 %s", table.concat(kinds, ","))
local r = lobby.f_rankingInfoLines({system = "elo", system_name = "classic Elo", rank_by = "rating", ["repeat"] = {free_sets = 2, window_hours = 12.5}})
check(#r == 1 and r[1].kind == "repeat" and r[1].args[2] == "12.5", "an Elo game with a repeat limit")
-- Ladder points: the points and bonus lines in place of the system line,
-- and the kept line after the tiers.
local lp = lobby.f_rankingInfoLines({system = "elo", system_name = "ladder points", rank_by = "points", tier_floor = true,
	points = {start = 0, win = 25, loss = 12, upset_bonus_per_100 = 2, upset_bonus_max = 10, floor = 0}, ["repeat"] = {free_sets = 3, window_hours = 24},
	placement = {sets = 3, label = "Placement"}, tiers = {{name = "Bronze"}, {name = "Silver", min_level_text = "100"}}, titles = {}})
kinds = {}
for _, x in ipairs(lp) do kinds[#kinds + 1] = x.kind end
check(table.concat(kinds, ",") == "points,bonus,repeat,placement,tiersheader,floor,tier,kept" and lp[1].args[1] == 25 and lp[1].args[2] == 12 and lp[2].args[1] == 10, "ladder %s", table.concat(kinds, ","))
local nobonus = lobby.f_rankingInfoLines({system = "elo", rank_by = "points", points = {win = 20, loss = 10, upset_bonus_per_100 = 0, upset_bonus_max = 10}})
check(#nobonus == 1 and nobonus[1].kind == "points", "no bonus")
`)
}

// The default screenpack's tier keys: the column under the level, the
// next tier and placement in the player's row, and HOW RANKING WORKS.
func TestDefaultMotifRankingTiers(t *testing.T) {
	r := defaultLobbyInfo(t).Rankings
	if r.List.Tier.Text != "%s" || r.List.Tier.Offset != [2]float32{262, 7} || r.List.Header.Tier.Text != "%s / TIER" {
		t.Errorf("tier column %+v / %+v", r.List.Tier.TextProperties, r.List.Header.Tier.TextProperties)
	}
	if r.Mine.Next.Text != "NEXT: %s AT %s" || r.Mine.Progress.Text == "" || r.Mine.Placement.Text != "%s %d/%d" {
		t.Errorf("mine %+v %+v %+v", r.Mine.Next, r.Mine.Progress, r.Mine.Placement)
	}
	// The next tier and the way there sit above the list's box (screen
	// coordinates), clear of its last row.
	if top := r.List.Pos[1] + float32(r.List.Box.Coords[1]); r.Mine.Next.Offset[1] >= top || r.Mine.Progress.Offset[1] >= top {
		t.Errorf("next at y=%v, progress at y=%v; the list's box starts at %v", r.Mine.Next.Offset[1], r.Mine.Progress.Offset[1], top)
	}
	i := r.Info
	if len(i.Key) != 1 || i.Key[0] != "s" || i.Title.Text != "HOW RANKING WORKS" || i.Tier.Text != "%s  FROM %s" || i.TitleItem.Text != "%s: %s" ||
		i.VisibleItems != 16 || i.Panel["a"] == nil || !i.Panel["a"].Visible || i.Hint.Text == "" {
		t.Errorf("info %+v", i)
	}
	if i.System.Text != "RATING: %s" || i.Conservative.Text == "" || i.Repeat.Text != "SAME OPPONENT: %d SETS IN %s HOURS COUNT FULLY" {
		t.Errorf("system %+v, conservative %+v, repeat %+v", i.System, i.Conservative, i.Repeat)
	}
	if i.Points.Text != "LADDER POINTS: A WIN +%d, A LOSS -%d" || i.Bonus.Text != "BEAT A HIGHER RATING: UP TO +%d MORE" || i.Kept.Text != "A TIER REACHED IS KEPT" {
		t.Errorf("points %+v, bonus %+v, kept %+v", i.Points, i.Bonus, i.Kept)
	}
	// The panel's lines fit above the player's row.
	if bottom := i.Pos[1] + float32(i.VisibleItems-1)*i.Spacing[1]; bottom > r.Mine.Pos[1]-12 {
		t.Errorf("info lines end at y=%v, the player's row is at %v", bottom, r.Mine.Pos[1])
	}
}

// The rank_* properties of the other player's ticket reach the pairing
// (status().peer_rank); an unranked pairing has none.
func TestMatchmakerPairingPeerRank(t *testing.T) {
	m := &NakamaMatchmakerMatched{MatchID: "m"}
	m.Users = make([]NakamaMatchUser, 2)
	m.Users[0].Presence.SessionID, m.Users[0].Presence.UserID = "s1", "u1"
	m.Users[1].Presence.SessionID, m.Users[1].Presence.UserID = "s2", "u2"
	m.Users[0].StringProperties = map[string]string{"mode": "ranked", "rank_name": "KAI", "rank_tier": "Gold II"}
	m.Users[0].NumericProperties = map[string]float64{"rank_step": 5, "elo": 1100}
	m.Users[1].StringProperties = map[string]string{"mode": "ranked"}
	for i := range m.Users {
		m.Users[i].mergeProperties()
	}
	m.Self = m.Users[1]
	p := matchmakerPairing(m)
	if p == nil || p.PeerUserID != "u1" || p.PeerRank["rank_name"] != "KAI" || p.PeerRank["rank_step"] != float64(5) || p.PeerRank["elo"] != nil || len(p.PeerRank) != 3 {
		t.Fatalf("pairing %+v", p)
	}
	m.Self = m.Users[0]
	if p := matchmakerPairing(m); p == nil || p.PeerRank != nil {
		t.Fatalf("the other side: %+v", p)
	}
}

// GetRankingInfo sends ikemen_ranking_info the game (the profile's when
// none is given).
func TestNakamaGetRankingInfo(t *testing.T) {
	var bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if strings.HasPrefix(r.URL.Path, "/v2/account/authenticate") {
			_, _ = w.Write([]byte(fmt.Sprintf(`{"token":%q,"refresh_token":"r"}`, testSessionToken("me", "Me"))))
			return
		}
		if r.URL.Path != "/v2/rpc/ikemen_ranking_info" {
			t.Errorf("path %s", r.URL.Path)
		}
		bodies = append(bodies, string(body))
		_, _ = w.Write([]byte(`{"system":"elo","label":"Rating","tiers":[{"key":"bronze","name":"Bronze","index":1}],"titles":[]}`))
	}))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	port, _ := strconv.Atoi(u.Port())
	n := NewNakamaClient(NakamaConfig{Host: u.Hostname(), Port: port, ServerKey: "k", DeviceID: "device-1234567890", Game: "hdbz", RequestTTL: time.Second})
	if err := n.Authenticate(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ game, want string }{{"", `{"game":"hdbz"}`}, {"other", `{"game":"other"}`}} {
		bodies = nil
		body, err := n.GetRankingInfo(context.Background(), c.game)
		if err != nil {
			t.Fatal(err)
		}
		if len(bodies) != 1 || bodies[0] != c.want {
			t.Fatalf("request %v, want %s", bodies, c.want)
		}
		answer, _ := rpcAnswer(body).(map[string]any)
		if tiers, _ := answer["tiers"].([]any); len(tiers) != 1 {
			t.Fatalf("answer %v", answer)
		}
	}
}
