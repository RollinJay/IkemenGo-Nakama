package server

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/websocket"
)

// player is a game's side of the protocol.
type player struct {
	t     *testing.T
	base  string
	key   string
	token string
	uid   string
	name  string
	ws    *websocket.Conn
	cid   int
	in    chan obj
}

func serve(t *testing.T) string {
	t.Helper()
	s, err := New(Options{Key: "secret", Title: "Test", Logf: t.Logf})
	if err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = s.Serve(l) }()
	t.Cleanup(s.Close)
	return l.Addr().String()
}

func (p *player) request(verb, path string, body any, basic bool) (int, obj) {
	p.t.Helper()
	b, _ := json.Marshal(body)
	r, _ := http.NewRequest(verb, "http://"+p.base+path, bytes.NewReader(b))
	if basic {
		r.SetBasicAuth(p.key, "")
	} else {
		r.Header.Set("Authorization", "Bearer "+p.token)
	}
	res, err := http.DefaultClient.Do(r)
	if err != nil {
		p.t.Fatal(err)
	}
	defer res.Body.Close()
	data, _ := io.ReadAll(res.Body)
	var out obj
	_ = json.Unmarshal(data, &out)
	return res.StatusCode, out
}

func join(t *testing.T, addr, name string) *player {
	t.Helper()
	p := &player{t: t, base: addr, key: "secret", in: make(chan obj, 100)}
	status, out := p.request("POST", "/v2/account/authenticate/device?create=true&username="+name, obj{"id": "device-of-" + name}, true)
	if status != 200 {
		t.Fatalf("sign-in: %d %v", status, out)
	}
	p.token = out["token"].(string)
	payload, _ := base64.RawURLEncoding.DecodeString(strings.Split(p.token, ".")[1])
	var claims obj
	_ = json.Unmarshal(payload, &claims)
	p.uid, p.name = claims["uid"].(string), claims["usn"].(string)
	ws, err := websocket.Dial("ws://"+addr+"/ws?format=json&token="+p.token, "", "http://localhost")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ws.Close() })
	p.ws = ws
	go func() {
		defer close(p.in)
		for {
			var m obj
			if websocket.JSON.Receive(ws, &m) != nil {
				return
			}
			p.in <- m
		}
	}()
	return p
}

func (p *player) send(name string, body any) {
	p.cid++
	_ = websocket.JSON.Send(p.ws, obj{"cid": fmt.Sprint(p.cid), name: body})
}

func (p *player) wait(name string) obj {
	p.t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case m, ok := <-p.in:
			if !ok {
				p.t.Fatalf("%s: the connection ended while waiting for %s", p.name, name)
			}
			if v, ok := m[name].(obj); ok {
				return v
			}
			if e, ok := m["error"]; ok && name != "error" {
				p.t.Fatalf("%s: %v while waiting for %s", p.name, e, name)
			}
		case <-deadline:
			p.t.Fatalf("%s: no %s", p.name, name)
		}
	}
}

func (p *player) rpc(id string, body any) obj {
	p.t.Helper()
	status, out := p.request("POST", "/v2/rpc/"+id+"?unwrap", body, false)
	if status != 200 {
		p.t.Fatalf("%s: %d %v", id, status, out)
	}
	return out
}

func TestSignIn(t *testing.T) {
	addr := serve(t)
	a := join(t, addr, "Ryu")
	if a.name != "Ryu" {
		t.Errorf("name %q", a.name)
	}
	wrong := &player{t: t, base: addr, key: "other"}
	if status, _ := wrong.request("POST", "/v2/account/authenticate/device?create=true", obj{"id": "0123456789ab"}, true); status != 401 {
		t.Errorf("a wrong key: %d", status)
	}
	if status, _ := a.request("POST", "/v2/account/authenticate/device?create=true&username=ryu", obj{"id": "0123456789ab"}, true); status != 200 {
		t.Errorf("a taken name: %d", status)
	}
	if status, out := a.request("PUT", "/v2/account", obj{"username": "Ken"}, false); status != 200 {
		t.Errorf("renaming: %d %v", status, out)
	}
	if _, out := a.request("GET", "/v2/account", nil, false); out["user"].(obj)["username"] != "Ken" {
		t.Errorf("account %v", out)
	}
	parts := strings.Split(a.token, ".")
	forged := &player{t: t, base: addr, token: parts[0] + "." + parts[1] + "." + base64.RawURLEncoding.EncodeToString(make([]byte, 32))}
	if status, _ := forged.request("GET", "/v2/account", nil, false); status != 401 {
		t.Errorf("a forged token: %d", status)
	}
	a.rpc("ikemen_account_name", obj{"name": "Ken M"})
	if _, out := a.request("GET", "/v2/account", nil, false); out["user"].(obj)["display_name"] != "Ken M" {
		t.Errorf("account %v", out)
	}
	if info := a.rpc("community_info", obj{}); info["title"] != "Test" {
		t.Errorf("community_info %v", info)
	}
	if info := a.rpc("ikemen_region_info", obj{}); info["own_seconds"] != 0.0 {
		t.Errorf("ikemen_region_info %v", info)
	}
}

func search(players, region string) obj {
	q := "+properties.game:g +properties.players:" + players + " +properties.region:" + region + " -properties.region_lock:<3"
	n := 2
	if players == "3" {
		n = 3
	}
	return obj{"query": q, "min_count": n, "max_count": n, "count_multiple": 1,
		"string_properties": obj{"game": "g", "players": players, "region": region}, "numeric_properties": obj{"region_lock": 1}}
}

// The emulators' quick match: two players from different regions, and three.
func TestQuickMatch(t *testing.T) {
	addr := serve(t)
	var all []*player
	for i := range 5 {
		all = append(all, join(t, addr, fmt.Sprint("p", i)))
	}
	for i, p := range all {
		if i < 2 {
			p.send("matchmaker_add", search("2", fmt.Sprint("r", i)))
		} else {
			p.send("matchmaker_add", search("3", "eu"))
		}
	}
	for _, group := range [][]*player{all[:2], all[2:]} {
		var order string
		for _, p := range group {
			m := p.wait("matchmaker_matched")
			users, _ := json.Marshal(m["users"])
			if order == "" {
				order = string(users)
			} else if order != string(users) {
				t.Error("the players are in another order")
			}
			if self := m["self"].(obj)["presence"].(obj)["user_id"]; self != p.uid {
				t.Errorf("self is %v", self)
			}
			join := obj{}
			if m["match_id"] != nil {
				join["match_id"] = m["match_id"]
			} else {
				join["token"] = m["token"]
			}
			p.send("match_join", join)
			id := p.wait("match")["match_id"]
			p.in <- obj{"id": obj{"id": id}}
		}
		time.Sleep(300 * time.Millisecond)
		id := group[0].wait("id")["id"]
		data := base64.StdEncoding.EncodeToString([]byte(`{"hi":1}`))
		group[0].send("match_data_send", obj{"match_id": id, "op_code": 0x4E504845, "data": data})
		for _, p := range group[1:] {
			m := p.wait("match_data")
			if m["data"] != data || m["op_code"] != "1313884229" || m["presence"].(obj)["user_id"] != group[0].uid {
				t.Errorf("got %v", m)
			}
		}
	}
}

func TestTicketsThatDoNotFit(t *testing.T) {
	addr := serve(t)
	a, b := join(t, addr, "a"), join(t, addr, "b")
	other := search("2", "eu")
	other["query"] = "+properties.game:h"
	a.send("matchmaker_add", search("2", "eu"))
	ticket := a.wait("matchmaker_ticket")["ticket"]
	b.send("matchmaker_add", other)
	time.Sleep(1500 * time.Millisecond)
	a.send("matchmaker_remove", obj{"ticket": ticket})
	a.send("ping", obj{})
	a.wait("pong")
	b.send("ping", obj{})
	b.wait("pong")
}

func TestChat(t *testing.T) {
	addr := serve(t)
	a, b := join(t, addr, "a"), join(t, addr, "b")
	room := obj{"target": "mgba.1", "type": 1, "persistence": true, "hidden": false}
	a.send("channel_join", room)
	id := a.wait("channel")["id"]
	b.send("channel_join", room)
	if n := len(b.wait("channel")["presences"].([]any)); n != 2 {
		t.Errorf("%d in the room", n)
	}
	a.wait("channel_presence_event")
	b.send("channel_message_send", obj{"channel_id": id, "content": `{"text":"hello"}`})
	if m := a.wait("channel_message"); m["content"] != `{"text":"hello"}` || m["username"] != "b" {
		t.Errorf("got %v", m)
	}
	b.ws.Close()
	if e := a.wait("channel_presence_event"); e["leaves"] == nil {
		t.Errorf("got %v", e)
	}
}

// IKEMEN GO's lobbies: the module creates, lists, finds and runs one.
func TestIkemenLobby(t *testing.T) {
	addr := serve(t)
	a, b := join(t, addr, "a"), join(t, addr, "b")
	made := a.rpc("ikemen_lobby_create", obj{"game": "g", "build": "1", "settings": obj{"name": "Friends", "size": 4}})
	id, _ := made["match_id"].(string)
	if id == "" {
		t.Fatalf("made %v", made)
	}
	a.send("match_join", obj{"match_id": id, "metadata": obj{"game": "g", "build": "1"}})
	a.wait("match")
	if found := b.rpc("ikemen_lobby_find", obj{"code": made["code"]}); found["match_id"] != id {
		t.Errorf("found %v", found)
	}
	_, list := b.request("GET", "/v2/match?authoritative=true&limit=20&query="+url.QueryEscape("+label.kind:ikemen-lobby"), nil, false)
	if n := len(list["matches"].([]any)); n != 1 {
		t.Errorf("%d lobbies: %v", n, list)
	}
	b.send("match_join", obj{"match_id": id, "metadata": obj{"game": "other", "build": "1"}})
	if e := b.wait("error"); !strings.Contains(e["message"].(string), "identity") {
		t.Errorf("another game: %v", e)
	}
	b.send("match_join", obj{"match_id": id, "metadata": obj{"game": "g", "build": "1"}})
	if m := b.wait("match"); len(m["presences"].([]any)) != 1 {
		t.Errorf("match %v", m)
	}
	for range 10 {
		text, _ := base64.StdEncoding.DecodeString(b.wait("match_data")["data"].(string))
		if strings.Contains(string(text), a.uid) && strings.Contains(string(text), b.uid) {
			return
		}
	}
	t.Error("the members do not see each other")
}

// melonDS's channels: two players of a game see each other in one.
func TestMelonDSChannel(t *testing.T) {
	addr := serve(t)
	a, b := join(t, addr, "a"), join(t, addr, "b")
	game := strings.Repeat("ab", 16)
	first := a.rpc("melonds_channel_join", obj{"game": game, "title": "Game"})
	id := first["match_id"]
	a.send("match_join", obj{"match_id": id})
	a.wait("match")
	if second := b.rpc("melonds_channel_join", obj{"game": game, "title": "Game"}); second["match_id"] != id {
		t.Errorf("%v and %v", first, second)
	}
	b.send("match_join", obj{"match_id": id})
	b.wait("match")
	for range 10 {
		m := a.wait("match_data")
		text, _ := base64.StdEncoding.DecodeString(m["data"].(string))
		if strings.Contains(string(text), a.uid) && strings.Contains(string(text), b.uid) {
			return
		}
	}
	t.Error("the players do not see each other")
}

func TestQueries(t *testing.T) {
	fields := obj{"properties.game": "a b", "properties.n": 3.0, "label.open": true}
	for text, want := range map[string]bool{
		"*": true, "": true,
		`+properties.game:"a b"`: true, `+properties.game:a\ b`: true, "+properties.game:a": false, "+properties.game:a*": true,
		"+properties.n:3": true, "+properties.n:>=3": true, "+properties.n:>3": false, "+properties.n:<4": true,
		"-properties.n:<4": false, "-properties.missing:1": true, "+properties.missing:1": false,
		"properties.n:1 properties.n:3": true, "properties.n:1 properties.n:2": false,
		"+label.open:T": true, "+label.open:true": true, "+label.open:F": false,
		"+properties.game:/a.b/": false, "+properties.n:3^5": true,
	} {
		if got := parseQuery(text).matches(fields); got != want {
			t.Errorf("%q: %v", text, got)
		}
	}
}

// IKEMEN GO's tournaments, start to finish: anyone makes one, the players
// sign up, the server calls each set, makes its session and takes both
// players' word for the result.
func TestTournament(t *testing.T) {
	addr := serve(t)
	host := join(t, addr, "Host")
	players := map[string]*player{"Host": host}
	for _, name := range []string{"Ryu", "Ken", "Chun"} {
		players[name] = join(t, addr, name)
	}
	made := host.rpc("ikemen_tournament_create", obj{"name": "Friday Cup", "format": "single", "game": "g",
		"options": obj{"best_of": 3, "signup": "open"}, "venue": obj{"online_calls": "all"}})
	id, _ := made["id"].(string)
	if id == "" {
		t.Fatalf("made %v", made)
	}
	if list := players["Ryu"].rpc("ikemen_tournament_list", obj{"game": "g"}); !strings.Contains(fmt.Sprint(list), "Friday Cup") {
		t.Fatalf("the list: %v", list)
	}
	for name, p := range players {
		if r := p.rpc("ikemen_tournament_join", obj{"id": id}); r["result"] != "joined" {
			t.Fatalf("%s signs up: %v", name, r)
		}
	}
	// Only its organiser runs it.
	if status, out := players["Ken"].request("POST", "/v2/rpc/ikemen_tournament_start?unwrap", obj{"id": id}, false); status == 200 {
		t.Fatalf("a player started it: %v", out)
	}
	host.rpc("ikemen_tournament_start", obj{"id": id})
	got := players["Chun"].wait("notifications")["notifications"].([]any)[0].(obj)
	if got["code"] != float64(4111) {
		t.Errorf("the first notification: %v", got)
	}

	sets := 0
	for round := 0; round < 20; round++ {
		view := host.rpc("ikemen_tournament_get", obj{"id": id})
		if view["state"] == "finished" {
			break
		}
		calls := map[string][]*player{}
		info := map[string]obj{}
		for _, p := range players {
			if c, ok := p.rpc("ikemen_tournament_floor", obj{"id": id, "as": "player"})["call"].(obj); ok && c["online"] == true {
				set := c["set"].(string)
				calls[set], info[set] = append(calls[set], p), c
			}
		}
		if len(calls) == 0 {
			t.Fatalf("nothing to play: %v", view)
		}
		for set, pair := range calls {
			if len(pair) != 2 {
				t.Fatalf("set %s has %d players", set, len(pair))
			}
			gen := info[set]["gen"]
			var c obj
			for _, p := range pair {
				c, _ = p.rpc("ikemen_tournament_ready", obj{"id": id, "set": set, "gen": gen, "here": true})["call"].(obj)
			}
			session, _ := c["session"].(string)
			if session == "" {
				t.Fatalf("no session for set %s: %v", set, c)
			}
			for _, p := range pair {
				p.send("match_join", obj{"match_id": session, "metadata": obj{"game": "g", "build": "1"}})
				p.wait("match")
			}
			// Nobody else gets into it.
			for _, p := range players {
				if p != pair[0] && p != pair[1] {
					p.send("match_join", obj{"match_id": session, "metadata": obj{"game": "g", "build": "1"}})
					p.wait("error")
					break
				}
			}
			var last obj
			for _, p := range pair {
				last = p.rpc("ikemen_tournament_claim", obj{"id": id, "set": set, "gen": gen, "winner": "a", "scores": []int{2, 1}})
			}
			if last["result"] != "recorded" {
				t.Fatalf("set %s: %v", set, last)
			}
			for _, p := range pair {
				p.send("match_leave", obj{"match_id": session})
			}
			sets++
		}
	}
	view := host.rpc("ikemen_tournament_get", obj{"id": id})
	if view["state"] != "finished" || sets != 3 {
		t.Errorf("after %d sets: %v", sets, view["state"])
	}
}
