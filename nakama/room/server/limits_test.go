package server

import (
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"runtime"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/websocket"
)

// What one guest may do to the others.

// far is a guest's connection: to the server it comes from the internet.
type far struct {
	net.Conn
	ip string
}

func (c far) RemoteAddr() net.Addr { return &net.TCPAddr{IP: net.ParseIP(c.ip), Port: 1234} }

// serveFar is a server, and an address through which guests come from ip.
func serveFar(t *testing.T, ip string) (near, through string) {
	t.Helper()
	s, err := New(Options{Key: "secret", Title: "Test"})
	if err != nil {
		t.Fatal(err)
	}
	var addr [2]string
	for i := range addr {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { l.Close() })
		addr[i] = l.Addr().String()
		if i == 0 {
			go func() { _ = s.Serve(l) }()
			continue
		}
		go func() {
			for {
				c, err := l.Accept()
				if err != nil {
					return
				}
				go s.Take(far{c, ip})
			}
		}()
	}
	t.Cleanup(s.Close)
	return addr[0], addr[1]
}

// soon fails when the server does not answer p at once.
func soon(t *testing.T, p *player) {
	t.Helper()
	began := time.Now()
	if status, out := p.request("GET", "/v2/account", nil, false); status != 200 {
		t.Errorf("%d %v", status, out)
	}
	if d := time.Since(began); d > time.Second {
		t.Errorf("an answer took %v", d)
	}
}

func TestQueriesDoNotHoldTheServerUp(t *testing.T) {
	addr := serve(t)
	v := join(t, addr, "victim")
	for i := range 30 {
		p := join(t, addr, fmt.Sprint("p", i))
		p.rpc("melonds_channel_join", obj{"game": fmt.Sprintf("%032x", i), "title": "t"})
		for range 10 {
			p.send("matchmaker_add", obj{"query": strings.Repeat("-properties.a:/(x?x?){200}/ -properties.b:*a*a*a*b ", 30) + "+properties.no:1",
				"min_count": 2, "max_count": 2, "string_properties": obj{"a": strings.Repeat("x", 4000), "b": strings.Repeat("a", 100)}})
		}
		p.send("matchmaker_add", obj{"query": "+properties.s:" + strings.Repeat("x", 100000), "min_count": 2, "max_count": 2})
	}
	for range 5 {
		soon(t, v)
		time.Sleep(300 * time.Millisecond)
	}
	if status, _ := v.request("GET", "/v2/match?query="+url.QueryEscape(strings.Repeat("label.game:/x/ ", 1000)), nil, false); status == 200 {
		t.Error("a long query was taken")
	}
}

func TestAccountsOfOneGuest(t *testing.T) {
	near, through := serveFar(t, "60.0.0.2")
	a := &player{t: t, base: through, key: "secret"}
	full := 0
	for i := range 100 {
		if status, _ := a.request("POST", "/v2/account/authenticate/device", obj{"id": fmt.Sprintf("device-%06d", i)}, true); status != 200 {
			full++
		}
	}
	if full != 100-maxUsersAt {
		t.Errorf("%d of 100 were refused", full)
	}
	join(t, near, "Ryu")
}

func TestConnectionsOfOneGuest(t *testing.T) {
	_, through := serveFar(t, "60.0.0.2")
	p := join(t, through, "Ryu")
	refused := 0
	for range 20 {
		c, err := websocket.Dial("ws://"+through+"/ws?token="+p.token, "", "http://localhost")
		if err != nil {
			refused++
			continue
		}
		defer c.Close()
	}
	if refused != 21-maxClientsOf {
		t.Errorf("%d of 20 were refused", refused)
	}
}

func TestMatchesOfOneGuest(t *testing.T) {
	addr := serve(t)
	a, v := join(t, addr, "a"), join(t, addr, "victim")
	for range 400 {
		a.send("match_create", obj{})
	}
	made := 0
	for range 400 {
		status, _ := a.request("POST", "/v2/rpc/ikemen_lobby_create?unwrap", obj{"game": "g", "build": "1", "settings": obj{"name": "x", "size": 2}}, false)
		if status == 200 {
			made++
		}
	}
	if made > maxMatchesOf {
		t.Errorf("%d lobbies", made)
	}
	if out := v.rpc("ikemen_lobby_create", obj{"game": "g", "build": "1", "settings": obj{"name": "Friends", "size": 4}}); out["match_id"] == nil {
		t.Errorf("got %v", out)
	}
}

// Who sends much to those who do not read does not fill the memory.
func TestSlowReaders(t *testing.T) {
	addr := serve(t)
	a := join(t, addr, "a")
	a.send("match_create", obj{"name": "n"})
	id := a.wait("match")["match_id"].(string)
	var mute []*websocket.Conn
	for i := range 40 {
		p := &player{t: t, base: addr, key: "secret"}
		_, out := p.request("POST", "/v2/account/authenticate/device", obj{"id": fmt.Sprintf("device-%06d", i)}, true)
		c, err := websocket.Dial("ws://"+addr+"/ws?token="+out["token"].(string), "", "http://localhost")
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		_ = websocket.JSON.Send(c, obj{"match_join": obj{"match_id": id}})
		mute = append(mute, c)
	}
	time.Sleep(500 * time.Millisecond)
	data := strings.Repeat("A", 180000)
	for range 200 {
		a.send("match_data_send", obj{"match_id": id, "op_code": "1", "data": data})
	}
	time.Sleep(time.Second)
	var m runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&m)
	if m.HeapInuse > 300<<20 {
		t.Errorf("%d MB in use", m.HeapInuse>>20)
	}
	soon(t, a)
	_ = len(mute)
}

// The modules see every field of a message that the server does.
func TestFieldsAreSpelledOneWay(t *testing.T) {
	raw, err := exactNames([]byte(`{"query":"*","Query":"a","string_properties":{"A":"b"},"String_properties":{}}`))
	if err != nil || string(raw) != `{"query":"*","string_properties":{"A":"b"}}` {
		t.Errorf("%s %v", raw, err)
	}
}

func TestAddressesOfRequests(t *testing.T) {
	for addr, want := range map[string]string{"127.0.0.1:5": "", "192.168.1.2:5": "", "60.0.0.2:5": "60.0.0.2"} {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.RemoteAddr = addr
		if got := from(r); got != want {
			t.Errorf("%s: %q", addr, got)
		}
	}
}
