package main

// The client's side of ranked titles: the leaderboard request
// (nakama.getLeaderboard), the titles in the server's answers and
// notifications as they reach Lua, the result texts of the screen after a
// ranked set (online.lua) and the rows of the RANKINGS screen (lobby.lua).

import (
	"context"
	"encoding/json"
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

// GetLeaderboard sends ikemen_leaderboard the game, a limit the server
// takes and the cursor, and returns the answer with its titles.
func TestNakamaGetLeaderboard(t *testing.T) {
	var bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if strings.HasPrefix(r.URL.Path, "/v2/account/authenticate") {
			_, _ = w.Write([]byte(fmt.Sprintf(`{"token":%q,"refresh_token":"r"}`, testSessionToken("me", "Me"))))
			return
		}
		if r.URL.Path != "/v2/rpc/ikemen_leaderboard" {
			t.Errorf("path %s", r.URL.Path)
		}
		bodies = append(bodies, string(body))
		_, _ = w.Write([]byte(`{"label":"Power level","cursor":"c2","records":[
			{"rank":1,"user_id":"u1","name":"KAI","level":1000000000,"level_text":"1,000,000,000","wins":120,"losses":3,"title":"God of Destruction"},
			{"rank":2,"user_id":"me","name":"Me","level":9001,"level_text":"9,001","wins":4,"losses":4}],
			"mine":{"rank":2,"user_id":"me","name":"Me","level":9001,"level_text":"9,001","wins":4,"losses":4}}`))
	}))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	port, _ := strconv.Atoi(u.Port())
	n := NewNakamaClient(NakamaConfig{Host: u.Hostname(), Port: port, ServerKey: "k", DeviceID: "device-1234567890", Game: "hdbz", RequestTTL: time.Second})
	if err := n.Authenticate(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		game   string
		limit  int
		cursor string
		want   string
	}{
		{"", 10, "", `{"game":"hdbz","limit":10}`},
		{"other", 500, "c2", `{"game":"other","limit":100,"cursor":"c2"}`},
		{"", 0, "", `{"game":"hdbz","limit":10}`},
	} {
		bodies = nil
		body, err := n.GetLeaderboard(context.Background(), c.game, c.limit, c.cursor)
		if err != nil {
			t.Fatal(err)
		}
		if len(bodies) != 1 || bodies[0] != c.want {
			t.Fatalf("request %v, want %s", bodies, c.want)
		}
		answer, _ := rpcAnswer(body).(map[string]any)
		records, _ := answer["records"].([]any)
		first, _ := records[0].(map[string]any)
		second, _ := records[1].(map[string]any)
		if len(records) != 2 || first["title"] != "God of Destruction" || first["level_text"] != "1,000,000,000" || second["title"] != nil {
			t.Fatalf("answer %v", answer)
		}
	}
}

// The titles of the settled notification and of the claim's answer reach
// Lua as the server sent them.
func TestRankedTitlesReachLua(t *testing.T) {
	raw := `{"notifications":{"notifications":[{"id":"1","subject":"ikemen_ranked_settled","code":4101,"persistent":true,
		"content":"{\"match_id\": \"m.lv\", \"won\": true, \"label\": \"Power level\", \"level_text\": \"10,840\", \"wins\": 100, \"title\": \"God of Destruction\"}"}]}}`
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &envelope); err != nil {
		t.Fatal(err)
	}
	list, err := parseNakamaNotifications(envelope["notifications"])
	if err != nil || len(list) != 1 {
		t.Fatalf("%v %v", list, err)
	}
	if list[0].Content["title"] != "God of Destruction" || list[0].Content["title_before"] != nil {
		t.Fatalf("content %v", list[0].Content)
	}
	answer := rankedAnswer{SetID: "m.lv", Status: "settled", Final: true, Body: []byte(`{"status":"settled","title":"God of Destruction",
		"result":{"won":true,"level_text":"10,840","title":"God of Destruction","title_before":"Super Elite"}}`)}
	l := lua.NewState()
	defer l.Close()
	l.SetGlobal("n", toLValue(l, list[0].luaPayload()))
	l.SetGlobal("a", toLValue(l, answer.luaPayload()))
	if err := l.DoString(`
		assert(n.content.title == "God of Destruction" and n.content.title_before == nil, "notification")
		assert(a.title == "God of Destruction" and a.set_id == "m.lv" and a.final == true, "answer")
		assert(a.result.title == "God of Destruction" and a.result.title_before == "Super Elite", "result")
	`); err != nil {
		t.Fatal(err)
	}
}

// loadOnlineLua runs online.lua with the stand-ins it needs to load.
func loadOnlineLua(t *testing.T) *lua.LState {
	t.Helper()
	l := lua.NewState()
	t.Cleanup(l.Close)
	if err := l.DoString(`
		handlers = {}
		nakama = {on = function(event, fn) handlers[event] = fn end}
		hook = {add = function() end, run = function() end}
		printed = {}
		print = function(s) printed[#printed + 1] = s end
	`); err != nil {
		t.Fatal(err)
	}
	if err := l.DoFile("../external/script/online.lua"); err != nil {
		t.Fatal(err)
	}
	l.SetGlobal("online", l.Get(-1))
	l.Pop(1)
	return l
}

func TestOnlineSettledTextTitles(t *testing.T) {
	l := loadOnlineLua(t)
	base := `{won = true, label = "Power level", level_before_text = "9,001", level_text = "10,840", change_text = "+1,839"`
	for _, c := range []struct {
		fields, want string
	}{
		{"", "You won the ranked set.\nPower level 9,001 -> 10,840 (+1,839)"},
		{`, title = "God of Destruction"`, "You won the ranked set.\nPower level 9,001 -> 10,840 (+1,839)\nNew title: God of Destruction!"},
		{`, title = "God of Destruction", title_before = "God of Destruction"`, "You won the ranked set.\nPower level 9,001 -> 10,840 (+1,839)\nGod of Destruction"},
		{`, title = "God of Destruction", title_before = "Super Elite"`, "You won the ranked set.\nPower level 9,001 -> 10,840 (+1,839)\nNew title: God of Destruction!"},
		{`, title_before = "God of Destruction"`, "You won the ranked set.\nPower level 9,001 -> 10,840 (+1,839)\nTitle lost: God of Destruction"},
		{`, title_now = "God of Destruction"`, "You won the ranked set.\nPower level 9,001 -> 10,840 (+1,839)\nGod of Destruction"},
		{`, title = ""`, "You won the ranked set.\nPower level 9,001 -> 10,840 (+1,839)"},
	} {
		if err := l.DoString("got = online.f_settledText(" + base + c.fields + "})"); err != nil {
			t.Fatal(err)
		}
		if got := l.GetGlobal("got").String(); got != c.want {
			t.Errorf("%s: %q, want %q", c.fields, got, c.want)
		}
	}
	// An answer to a claim sent again knows the title held now only.
	if err := l.DoString(`
		handlers.ranked_result(nil, {payload = {set_id = "m.lv", status = "settled", final = true, title = "God of Destruction",
			result = {won = false, label = "Power level", level_before_text = "9,001", level_text = "7,474", change_text = "-1,527"}}})
		got = online.f_rankedResultText("m.lv")
	`); err != nil {
		t.Fatal(err)
	}
	if got := l.GetGlobal("got").String(); got != "You lost the ranked set.\nPower level 9,001 -> 7,474 (-1,527)\nGod of Destruction" {
		t.Errorf("claim sent again: %q", got)
	}
	// A notification with a title newly earned.
	if err := l.DoString(`
		handlers.notification(nil, {payload = {subject = "ikemen_ranked_settled", content = {match_id = "m2.lv", won = true,
			label = "Power level", level_before_text = "1", level_text = "2", change_text = "+1", title = "God of Destruction"}}})
		got = online.f_rankedResultText("m2.lv")
	`); err != nil {
		t.Fatal(err)
	}
	if got := l.GetGlobal("got").String(); !strings.HasSuffix(got, "\nNew title: God of Destruction!") {
		t.Errorf("notification: %q", got)
	}
}

// The RANKINGS screen's rows: the server's texts, titles (empty for none), the
// player's own row marked, mine whichever page.
func TestLobbyRankingRows(t *testing.T) {
	runLobbyLua(t, `
local d = lobby.f_rankingRows({label = "Power level", cursor = "c2", records = {
	{rank = 1, user_id = "u1", name = "KAI", level = 1000000000, level_text = "1,000,000,000", wins = 120, title = "God of Destruction"},
	{rank = 2, user_id = "me", name = "Me", level = 9001, level_text = "9,001", wins = 4},
}, mine = {rank = 2, user_id = "me", name = "Me", level_text = "9,001", wins = 4}}, "me")
check(d.label == "Power level" and d.cursor == "c2" and #d.rows == 2, "answer")
check(d.rows[1].rank == 1 and d.rows[1].level == "1,000,000,000" and d.rows[1].title == "God of Destruction" and not d.rows[1].self, "row 1")
check(d.rows[2].title == "" and d.rows[2].self == true and d.rows[2].wins == 4, "row 2")
check(d.mine ~= nil and d.mine.rank == 2 and d.mine.self == true, "mine")
local e = lobby.f_rankingRows({label = "Rating", records = {}}, "me")
check(#e.rows == 0 and e.mine == nil and e.cursor == "", "empty")
local n = lobby.f_rankingRows(nil, "me")
check(#n.rows == 0 and n.label == "", "no answer")
`)
}

// The default screenpack's RANKINGS keys load: ten rows a page, the
// columns, and the item commented out in the title menu like onlineranked.
func TestDefaultMotifRankings(t *testing.T) {
	r := defaultLobbyInfo(t).Rankings
	if r.List.VisibleItems != 10 || r.Title.Text != "RANKINGS" || r.List.Rank.Text != "%d" || r.List.Title.Text != "%s" ||
		r.List.Header.Level.Text != "%s" || r.Mine.Empty.Text == "" || len(r.List.Next.Key) == 0 || len(r.List.Previous.Key) == 0 {
		t.Fatalf("rankings %+v", r)
	}
	if !strings.Contains(string(defaultMotif), "\t;menu.itemname.onlinerankings = RANKINGS\n") {
		t.Fatal("no commented onlinerankings item")
	}
}
