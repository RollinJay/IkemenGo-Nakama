package room

import (
	"context"
	"crypto/ed25519"
	"fmt"
	"net"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/yggdrasil-network/yggdrasil-go/src/core"
)

// startNode runs a public node of Yggdrasil on this computer.
func startNode(t *testing.T) string {
	t.Helper()
	_, key, _ := ed25519.GenerateKey(nil)
	cert, err := relayCert(key)
	if err != nil {
		t.Fatal(err)
	}
	node, err := core.New(cert, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(node.Stop)
	u, _ := url.Parse("tls://127.0.0.1:0")
	l, err := node.Listen(u, "")
	if err != nil {
		t.Fatal(err)
	}
	return "tls://" + l.Addr().String()
}

// Both routers are strict: the room works by the relay, and only then.
func TestRelayIsTheLastChoice(t *testing.T) {
	for _, tc := range []struct {
		name                string
		strict, hide, notes bool
	}{
		{"strict routers", true, false, true},
		{"strict routers, and no notes", true, false, false},
		{"home routers", false, false, true},
		{"hidden", false, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFakeNet()
			node, stun := startNode(t), fakeSTUN(f)
			relays := []string{"ws://127.0.0.1:1"}
			if tc.notes {
				relays = []string{startRelay(t).url}
			}
			key, code, _ := NewRoom()
			config := func(ip string, port int) Config {
				return Config{Relays: relays, STUN: stun, YggdrasilPeers: []string{node}, NoLAN: true, Hide: tc.hide, Match: testMatch(t),
					Conn: f.conn("192.168.1.2", port, f.router(ip, tc.strict))}
			}
			hc, gc := config("60.0.0.1", 47650), config("70.0.0.1", 50000)
			host := start(t, func(ctx context.Context, c Config) error { return Host(ctx, key, forward(startServer(t)), c) }, hc)
			if tc.notes {
				host.wait(t, "found", 20*time.Second)
			}
			began := time.Now()
			guest := start(t, func(ctx context.Context, c Config) error { return Join(ctx, code, c) }, gc)
			ready := guest.wait(t, "ready", 60*time.Second)
			t.Logf("connected in %v", time.Since(began).Round(time.Millisecond))
			way := "relayed"
			if !tc.strict && !tc.hide {
				way = "direct"
			}
			guest.wait(t, way, time.Second)
			host.wait(t, "guest", 10*time.Second)
			exchange(t, ready.Address, 50000)
			h, g := newGame(t, hc.Match), newGame(t, gc.Match)
			g.send(h.at, "inputs")
			h.expect(g.at, "inputs")
			h.send(g.at, "inputs too")
			g.expect(h.at, "inputs too")
		})
	}
}

// Two players who met by the relay play directly once they can.
func TestFromRelayToDirect(t *testing.T) {
	t.Parallel()
	f := newFakeNet()
	node, stun := startNode(t), fakeSTUN(f)
	relay := startRelay(t)
	key, code, _ := NewRoom()
	hostConn, guestConn := f.conn("192.168.1.2", 47650, f.router("60.0.0.1", false)), f.conn("192.168.1.2", 50000, f.router("70.0.0.1", false))
	config := func(c *fakeConn) Config {
		return Config{Relays: []string{relay.url}, STUN: stun, YggdrasilPeers: []string{node}, NoLAN: true, Conn: c}
	}
	// For a while nothing comes through between the two.
	f.mu.Lock()
	f.blocked = true
	f.mu.Unlock()
	start(t, func(ctx context.Context, c Config) error { return Host(ctx, key, forward(startServer(t)), c) }, config(hostConn)).wait(t, "found", 10*time.Second)
	guest := start(t, func(ctx context.Context, c Config) error { return Join(ctx, code, c) }, config(guestConn))
	ready := guest.wait(t, "ready", 40*time.Second)
	guest.wait(t, "relayed", time.Second)
	exchange(t, ready.Address, 20000)
	f.mu.Lock()
	f.blocked = false
	f.mu.Unlock()
	guest.wait(t, "direct", 2*time.Minute)
	n := f.count()
	exchange(t, ready.Address, 300000)
	if m := f.count() - n; m < 400 {
		t.Errorf("only %d packets went directly", m)
	}
}

// Two guests play each other directly, and by the host when that fails.
func TestGuestsPlayDirectly(t *testing.T) {
	for _, strict := range []bool{false, true} {
		t.Run(fmt.Sprint("strict ", strict), func(t *testing.T) {
			t.Parallel()
			f := newFakeNet()
			stun := fakeSTUN(f)
			key, code, _ := NewRoom()
			host := start(t, func(ctx context.Context, c Config) error { return Host(ctx, key, forward(startServer(t)), c) },
				Config{Relays: []string{}, YggdrasilPeers: []string{}, NoLAN: true, Match: testMatch(t), Conn: f.conn("60.0.0.1", 47650, nil)})
			var games []*game
			for _, ip := range []string{"70.0.0.1", "80.0.0.1"} {
				m := testMatch(t)
				start(t, func(ctx context.Context, c Config) error { return Join(ctx, code+"@60.0.0.1", c) },
					Config{Relays: []string{}, YggdrasilPeers: []string{}, STUN: stun, NoLAN: true, Match: m, Conn: f.conn("192.168.1.2", 50000, f.router(ip, strict))}).wait(t, "ready", 10*time.Second)
				host.wait(t, "guest", 5*time.Second)
				games = append(games, newGame(t, m))
			}
			a, b := games[0], games[1]
			deadline, direct := time.Now().Add(12*time.Second), false
			for n := 0; time.Now().Before(deadline); n++ {
				text := fmt.Sprint("frame ", n)
				before := f.between("70.0.0.1", "80.0.0.1")
				a.send(b.at, text)
				b.expect(a.at, text)
				b.send(a.at, text)
				a.expect(b.at, text)
				if t.Failed() {
					return
				}
				direct = f.between("70.0.0.1", "80.0.0.1") >= before+1 && f.sealed()
				time.Sleep(50 * time.Millisecond)
			}
			if direct == strict {
				t.Errorf("directly: %v", direct)
			}
		})
	}
}

// A node that is down is left for the next one.
func TestRelayNodesFail(t *testing.T) {
	t.Parallel()
	dead, _ := net.Listen("tcp", "127.0.0.1:0")
	dead.Close()
	peers := []string{"tls://" + dead.Addr().String(), startNode(t)}
	got := make(chan string, 10)
	var all []*yggdrasil
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	_, host, _ := ed25519.GenerateKey(nil)
	for _, key := range []ed25519.PrivateKey{nil, host} {
		y := newYggdrasil(key, peers, "", func(b []byte, from *net.UDPAddr) {
			if !isRelayed(from) {
				t.Errorf("from %v", from)
			}
			got <- string(b)
		})
		y.begin()
		go y.run(ctx)
		all = append(all, y)
	}
	to := all[0].address(all[1].key.Public().(ed25519.PublicKey))
	for range 60 {
		_ = all[0].write([]byte("hello"), to)
		select {
		case s := <-got:
			if s != "hello" || all[0].where() != strings.TrimPrefix(peers[1], "tls://") {
				t.Errorf("%q by %s", s, all[0].where())
			}
			all[0].goTo("evil.example:1")
			if all[0].wish != "" {
				t.Error("it would go to a node it does not know")
			}
			return
		case <-time.After(500 * time.Millisecond):
		}
	}
	t.Error("nothing came through")
}

func TestNearRelays(t *testing.T) {
	for _, tc := range []struct {
		hours float64
		want  string
	}{{-8, "leo. ygg-wa."}, {-5, "ygg-pa. marisa. ygg4. us.laerad"}, {1, "ygg2. mkg20001 nl1. 51.15 uk-lon1 waw01 dc.txlyre"}, {9, "133.18 yg-tyo asia. syd. sirsegv"}, {11, "syd. sirsegv 133.18 yg-tyo"}} {
		first := nearRelays(tc.hours*15, "room")[0]
		ok := false
		for _, w := range strings.Fields(tc.want) {
			ok = ok || strings.Contains(first, w)
		}
		if !ok {
			t.Errorf("%v hours from Greenwich: %s", tc.hours, first)
		}
	}
}

// Guests who hide their addresses meet in Yggdrasil, rather than go there
// and back twice by the host.
func TestHiddenGuestsMeet(t *testing.T) {
	for _, both := range []bool{true, false} {
		t.Run(fmt.Sprint("both hide ", both), func(t *testing.T) {
			t.Parallel()
			f := newFakeNet()
			node, stun := startNode(t), fakeSTUN(f)
			relays := []string{startRelay(t).url}
			key, code, _ := NewRoom()
			config := func(ip string, hide bool) Config {
				return Config{Relays: relays, STUN: stun, YggdrasilPeers: []string{node}, NoLAN: true, Hide: hide, Match: testMatch(t), Conn: f.conn("192.168.1.2", 50000, f.router(ip, false))}
			}
			hc := config("60.0.0.1", both)
			host := start(t, func(ctx context.Context, c Config) error { return Host(ctx, key, forward(startServer(t)), c) }, hc)
			host.wait(t, "found", 20*time.Second)
			ac, bc := config("70.0.0.1", true), config("80.0.0.1", both)
			var games []*game
			var players []*Match
			for _, c := range []Config{ac, bc} {
				start(t, func(ctx context.Context, c Config) error { return Join(ctx, code, c) }, c).wait(t, "ready", 40*time.Second)
				host.wait(t, "guest", 5*time.Second)
				games = append(games, newGame(t, c.Match))
				players = append(players, c.Match)
			}
			a, b := games[0], games[1]
			play(t, a, b, 12*time.Second)
			if f.between("70.0.0.1", "80.0.0.1") > 0 {
				t.Error("they found each other's addresses")
			}
			for _, m := range players {
				if n := m.direct.Load(); n < 50 {
					t.Errorf("%d packets did not go by the host", n)
				}
			}
			for at := range f.pairs {
				if both && at[0] != "203.0.113.1" && at[1] != "203.0.113.1" {
					t.Errorf("a packet went from %s to %s", at[0], at[1])
				}
			}
		})
	}
}
