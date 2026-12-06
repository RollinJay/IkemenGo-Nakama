package main

// The Lua side of region searches: nakama.matchmake's region_search option,
// the status fields, another region of the same server chosen while
// connected (nakama.selectServer), and the searching screen's region line.

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	lua "github.com/yuin/gopher-lua"
)

// luaSearchClient is a connected client for nakama.* calls (sys.nakama),
// with fake timers and a rules RPC that answers at once.
func luaSearchClient(t *testing.T, region, rules string) *NakamaClient {
	t.Helper()
	a, b := net.Pipe()
	go func() { _, _ = io.Copy(io.Discard, b) }()
	t.Cleanup(func() { a.Close(); b.Close() })
	n := NewNakamaClient(NakamaConfig{Host: "play.example.org", Port: 7350, Region: region})
	n.conn = a
	n.writeQueue = make(chan []byte, 64)
	clock := &fakeSearchClock{now: time.Unix(1800000000, 0)}
	n.searchNow, n.searchAfter = clock.Now, clock.After
	n.searchGo = func(f func()) { f() }
	n.regionRPC = func(context.Context) ([]byte, error) { return []byte(rules), nil }
	saved := sys.nakama
	sys.nakama = n
	t.Cleanup(func() { sys.nakama = saved })
	return n
}

func luaNakama(t *testing.T) *lua.LState {
	t.Helper()
	l := lua.NewState()
	t.Cleanup(l.Close)
	nakamaScriptInit(l)
	return l
}

func takeAdd(t *testing.T, n *NakamaClient) (cid string, str map[string]string) {
	t.Helper()
	select {
	case body := <-n.writeQueue:
		var env struct {
			CID string `json:"cid"`
			Add *struct {
				Str map[string]string `json:"string_properties"`
			} `json:"matchmaker_add"`
		}
		if err := json.Unmarshal(body, &env); err != nil || env.Add == nil {
			t.Fatalf("not an add: %s (%v)", body, err)
		}
		return env.CID, env.Add.Str
	default:
		t.Fatal("no add sent")
	}
	return "", nil
}

// region_search is read for both modes; anything but 'open' is priority.
func TestLuaMatchmakeRegionSearch(t *testing.T) {
	n := luaSearchClient(t, "eu", regionRulesDefault)
	l := luaNakama(t)
	for _, c := range []struct{ call, want string }{
		{`nakama.matchmake('unranked', {region_search = 'open'})`, "open"},
		{`nakama.matchmake('ranked', {matching = 'near', region_search = ' OPEN '})`, "open"},
		{`nakama.matchmake('unranked', {rules = {rounds = 2}, region_search = 'priority'})`, "priority"},
		{`nakama.matchmake('ranked', {matching = 'open'})`, "priority"},
		{`nakama.matchmake('unranked', {region_search = 'everyone'})`, "priority"},
		{`nakama.matchmake('unranked')`, "priority"},
	} {
		_ = n.CancelMatchmaking()
		for len(n.writeQueue) > 0 {
			<-n.writeQueue
		}
		if err := l.DoString(c.call); err != nil {
			t.Fatal(err)
		}
		_, str := takeAdd(t, n)
		if str["region_search"] != c.want || str["region"] != "eu" {
			t.Errorf("%s: region_search %q region %q", c.call, str["region_search"], str["region"])
		}
	}
	// The ranked scope still arrives next to it.
	_ = n.CancelMatchmaking()
	for len(n.writeQueue) > 0 {
		<-n.writeQueue
	}
	if err := l.DoString(`nakama.matchmake('ranked', {matching = 'open', region_search = 'open'})`); err != nil {
		t.Fatal(err)
	}
	if _, str := takeAdd(t, n); str["elo_scope"] != "open" || str["region_search"] != "open" {
		t.Errorf("ranked: %v", str)
	}
}

// status() has the search's stage, the forced rule and the region's name.
func TestLuaStatusSearchFields(t *testing.T) {
	n := luaSearchClient(t, "us-west", `{"version":1,"own_seconds":20,"nearby_seconds":20,"open":"only"}`)
	l := luaNakama(t)
	if err := l.DoString(`
		local st = nakama.status()
		assert(st.region == 'us-west' and st.region_label == 'NA West', st.region_label)
		assert(st.search_stage == '' and st.search_forced == '', st.search_stage)
		nakama.matchmake('unranked')
	`); err != nil {
		t.Fatal(err)
	}
	cid, _ := takeAdd(t, n)
	n.handleJSON([]byte(`{"cid":"` + cid + `","matchmaker_ticket":{"ticket":"T1"}}`))
	if err := l.DoString(`
		local st = nakama.status()
		assert(st.matchmaking == true and st.search_stage == 'world' and st.search_forced == 'only', st.search_stage .. ' ' .. st.search_forced)
	`); err != nil {
		t.Fatal(err)
	}
	// A profile's own label wins; a custom region without one shows its id.
	n.SetRegion("mars", "")
	n.SetRegion("eu", "Europe Central")
	if st := n.Status(); st.RegionLabel != "Europe Central" {
		t.Errorf("label %q", st.RegionLabel)
	}
	n.SetRegion("mars", "")
	if st := n.Status(); st.RegionLabel != "mars" {
		t.Errorf("custom label %q", st.RegionLabel)
	}
}

// Choosing another region of the connected server keeps the connection and
// takes the new region; another server disconnects.
func TestLuaSelectServerSiblingRegion(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "data", "online"), 0o755); err != nil {
		t.Fatal(err)
	}
	profiles := `{"version":1,"default":"west","servers":[
		{"id":"west","name":"Official","host":"play.example.org","port":7350,"server_key":"k","game":"g","build":"b","region":"us-west"},
		{"id":"east","name":"Official","host":"play.example.org","port":7350,"server_key":"k","game":"g","build":"b","region":"us-east","region_label":"NA East Coast"},
		{"id":"other","name":"Other","host":"other.example.org","port":7350,"server_key":"k","game":"g","build":"b","region":"eu"}]}`
	if err := os.WriteFile(filepath.Join(dir, "data", "online", "servers.json"), []byte(profiles), 0o644); err != nil {
		t.Fatal(err)
	}
	slWithSys(t, dir, map[string]string{})
	oldNotify := serverDirNotify
	t.Cleanup(func() { serverDirNotify = oldNotify })
	n := luaSearchClient(t, "us-west", regionRulesDefault)
	l := luaNakama(t)
	if err := l.DoString(`assert(nakama.selectServer('east') == true)`); err != nil {
		t.Fatal(err)
	}
	if !n.IsConnected() {
		t.Fatal("another region of the same server disconnected")
	}
	if st := n.Status(); st.Region != "us-east" || st.RegionLabel != "NA East Coast" {
		t.Fatalf("region after the switch: %q %q", st.Region, st.RegionLabel)
	}
	if err := l.DoString(`nakama.matchmake('unranked')`); err != nil {
		t.Fatal(err)
	}
	if _, str := takeAdd(t, n); str["region"] != "us-east" {
		t.Fatalf("the next search's region: %q", str["region"])
	}
	if err := l.DoString(`assert(nakama.selectServer('other') == true)`); err != nil {
		t.Fatal(err)
	}
	if n.IsConnected() {
		t.Fatal("another server kept the connection")
	}
}

// The searching screen's region line, for each stage and the forced rule,
// and within the line budget with a ranked player's extras.
func TestOnlineSearchStageLine(t *testing.T) {
	l := loadOnlineLua(t)
	if err := l.DoString(`
		local function st(stage, forced, label, region)
			return {search_stage = stage, search_forced = forced or '', region_label = label, region = region or 'us-west'}
		end
		own = online.f_stageText(st('own', '', 'NA West'))
		near = online.f_stageText(st('near', '', 'NA West'))
		world = online.f_stageText(st('world', '', 'NA West'))
		forced = online.f_stageText(st('world', 'only', 'NA West'))
		off = online.f_stageText(st('own', 'off', 'NA West'))
		offnear = online.f_stageText(st('near', 'off', 'NA West'))
		offworld = online.f_stageText(st('world', 'off', 'NA West'))
		nolabel = online.f_stageText(st('own', '', ''))
		none = tostring(online.f_stageText(st('', '', 'NA West')))
		legacy = tostring(online.f_stageText({}))
		local s = 'Searching for an opponent...'
		local r = {label = "Rating", level_text = "1,040", tier = "Silver II", title = "Golden"}
		ranked = online.f_searchText(s, r, nil, own)
		ranked_last = online.f_searchText(s, r, "Last ranked set: x\ny\nz", own)
		unrated = online.f_searchText(s, nil, nil, world)
		nostage = online.f_searchText(s, r, nil, nil)
	`); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{
		"own":         "Players in NA West first",
		"near":        "NA West and nearby regions",
		"world":       "Players worldwide",
		"forced":      "Players worldwide (server rule)",
		"off":         "Players in NA West first (server rule)",
		"offnear":     "NA West and nearby regions (server rule)",
		"offworld":    "Players worldwide",
		"nolabel":     "Players in us-west first",
		"none":        "nil",
		"legacy":      "nil",
		"ranked":      "Searching for an opponent...\nRating 1,040\nPlayers in NA West first\nSilver II\nGolden",
		"ranked_last": "Searching for an opponent...\nRating 1,040\nPlayers in NA West first\nLast ranked set: x\ny\nz",
		"unrated":     "Searching for an opponent...\nPlayers worldwide",
		"nostage":     "Searching for an opponent...\nRating 1,040\nSilver II\nGolden",
	} {
		got := l.GetGlobal(name).String()
		if got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
		if n := strings.Count(got, "\n") + 1; n > 6 {
			t.Errorf("%s: %d lines", name, n)
		}
		if strings.Contains(got, ":") && !strings.Contains(want, "Last ranked set:") {
			t.Errorf("%s has a colon (some screenpack fonts have none): %q", name, got)
		}
	}
}
