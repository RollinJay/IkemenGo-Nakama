package room

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func init() {
	defaultTurn = "" // no test uses the real one
	cloudflareTurn = "198.51.100.9:3478"
}

// The long-term credentials' example of RFC 5769.
func TestTurnSignature(t *testing.T) {
	want, _ := hex.DecodeString("000100602112a44278ad3433c6ad72c029da412e00060012e3839ee38388e383aae38383e382afe382b900000015001c662f2f3439396b39353464364f4c33346f4c394653547679363473410014000b6578616d706c652e6f72670000080014f67024656dd64a3e02b8e0712e85c9a28ca89666")
	got := turnPacket(1, [12]byte(want[8:20]), []turnAttr{{turnUser, []byte("マトリックス")}, {turnNonce, []byte("f//499k954d6OL34oL9FSTvy64sA")}, {turnRealm, []byte("example.org")}}, turnKey("マトリックス", "example.org", "TheMatrIX"))
	if !bytes.Equal(got, want) {
		t.Errorf("got  %x\nwant %x", got, want)
	}
}

// fakeTurn is a TURN server on a network in memory, which is as strict as
// the RFC has it, and the service that gives passwords for it.
type fakeTurn struct {
	t    *testing.T
	net  *fakeNet
	at   *net.UDPAddr
	url  string
	lent atomic.Int32 // addresses
	dead atomic.Bool  // the server
	shut atomic.Bool  // the service

	mu    sync.Mutex
	of    map[string]*fakeLoan // by the computer it is lent to
	next  int
	users map[string]string // whose password each IP used
}

type fakeLoan struct {
	to       *net.UDPAddr
	at       *net.UDPAddr
	allowed  map[string]bool // IPs
	channels map[uint16]*net.UDPAddr
}

func startTurn(t *testing.T, f *fakeNet) *fakeTurn {
	x := &fakeTurn{t: t, net: f, at: &net.UDPAddr{IP: net.IPv4(198, 51, 100, 9).To4(), Port: 3478}, of: map[string]*fakeLoan{}, next: 50000, users: map[string]string{}}
	x.url = x.service("a user", &x.shut)
	f.mu.Lock()
	f.at[x.at.String()] = x.hear
	f.mu.Unlock()
	return x
}

// service is one that gives passwords of a user for the server: another
// community's account.
func (x *fakeTurn) service(user string, shut *atomic.Bool) string {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if shut.Load() || r.Method != http.MethodPost {
			w.WriteHeader(http.StatusServiceUnavailable)
			fmt.Fprint(w, `{"error":"this month's limit"}`)
			return
		}
		w.WriteHeader(http.StatusCreated)
		fmt.Fprintf(w, `{"iceServers":[{"urls":["stun:stun.example:3478"]},{"urls":["turn:%s?transport=tcp","turns:%s?transport=tcp","turn:%s?transport=udp"],"username":%q,"credential":"a word"}]}`, x.at, x.at, x.at, user)
	}))
	x.t.Cleanup(srv.Close)
	return srv.URL
}

func (x *fakeTurn) used(ip string) string {
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.users[ip]
}

func (x *fakeTurn) hear(pkt []byte, from *net.UDPAddr) {
	if x.dead.Load() {
		return
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	l := x.of[from.String()]
	say := func(b []byte) { go x.net.deliver(b, x.at, from) }
	if pkt[0]&0xC0 == 0x40 {
		if l == nil {
			return
		}
		to := l.channels[binary.BigEndian.Uint16(pkt)]
		size := int(binary.BigEndian.Uint16(pkt[2:]))
		if to == nil || size > len(pkt)-4 || !l.allowed[to.IP.String()] {
			x.t.Errorf("a packet for nobody")
			return
		}
		go x.net.deliver(pkt[4:4+size], l.at, to)
		return
	}
	m, tx, ok := turnMessageOf(pkt)
	if !ok {
		x.t.Errorf("not a message: %x", pkt)
		return
	}
	refuse := func(code int) {
		say(turnPacket(m.kind|0x110, tx, []turnAttr{{turnError, []byte{0, 0, byte(code / 100), byte(code % 100)}}, {turnRealm, []byte("realm")}, {turnNonce, []byte("nonce")}}, nil))
	}
	sign := len(pkt) - 24
	if m.get(turnIntegrity) == nil {
		refuse(401)
		return
	}
	user := string(m.get(turnUser))
	key := turnKey(user, "realm", "a word")
	var plain []turnAttr
	for _, a := range m.attrs {
		if a.kind != turnIntegrity {
			plain = append(plain, a)
		}
	}
	if string(m.get(turnNonce)) != "nonce" || !bytes.Equal(turnPacket(m.kind, tx, plain, key)[sign:], pkt[sign:]) {
		x.t.Errorf("badly signed: %x", pkt)
		refuse(438)
		return
	}
	var answer []turnAttr
	switch {
	case m.kind == turnAllocate && l == nil:
		x.next++
		l = &fakeLoan{to: from, at: &net.UDPAddr{IP: x.at.IP, Port: x.next}, allowed: map[string]bool{}, channels: map[uint16]*net.UDPAddr{}}
		x.of[from.String()] = l
		x.users[from.IP.String()] = user
		x.lent.Add(1)
		x.net.mu.Lock()
		x.net.at[l.at.String()] = func(b []byte, src *net.UDPAddr) { x.pass(l, b, src) }
		x.net.mu.Unlock()
		fallthrough
	case m.kind == turnAllocate:
		if b := m.get(turnTransport); len(b) != 4 || b[0] != 17 {
			x.t.Errorf("transport %x", b)
		}
		answer = []turnAttr{{turnRelayed, turnAddress(l.at)}, {turnLifetime, []byte{0, 0, 2, 88}}}
	case l == nil:
		refuse(437)
		return
	case m.kind == turnRefresh:
		if b := m.get(turnLifetime); len(b) == 4 && binary.BigEndian.Uint32(b) == 0 {
			delete(x.of, from.String())
		}
	case m.kind == turnBind:
		ch, to := m.get(turnChannel), m.address(turnPeerAddr)
		if len(ch) != 4 || to == nil || ch[0]&0xF0 != 0x40 {
			x.t.Errorf("channel %x to %v", ch, to)
			return
		}
		l.channels[binary.BigEndian.Uint16(ch)] = to
		l.allowed[to.IP.String()] = true
	default:
		x.t.Errorf("message %x", m.kind)
	}
	say(turnPacket(m.kind|turnSuccess, tx, answer, key))
}

// pass takes what comes to an address that is lent.
func (x *fakeTurn) pass(l *fakeLoan, b []byte, from *net.UDPAddr) {
	if x.dead.Load() {
		return
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	if !l.allowed[from.IP.String()] {
		return
	}
	for ch, at := range l.channels {
		if at.String() == from.String() {
			pkt := binary.BigEndian.AppendUint16(binary.BigEndian.AppendUint16(nil, ch), uint16(len(b)))
			go x.net.deliver(append(pkt, b...), x.at, l.to)
			return
		}
	}
	go x.net.deliver(turnPacket(turnDataInd, [12]byte{1}, []turnAttr{{turnPeerAddr, turnAddress(from)}, {turnData, b}}, nil), x.at, l.to)
}

// fakeStream is a connection to the TURN server.
type fakeStream struct {
	*fakeConn
	to *net.UDPAddr
}

func (c fakeStream) Read(b []byte) (int, error)  { n, _, err := c.ReadFrom(b); return n, err }
func (c fakeStream) Write(b []byte) (int, error) { return c.WriteTo(b, c.to) }
func (c fakeStream) RemoteAddr() net.Addr        { return c.to }

// dial is how a computer behind a router comes to the server.
func (x *fakeTurn) dial(r *fakeRouter) func(context.Context, string) (net.Conn, error) {
	var n atomic.Int32
	return func(_ context.Context, server string) (net.Conn, error) {
		if server != x.at.String() {
			x.t.Errorf("not the server: %s", server)
		}
		return fakeStream{x.net.conn("192.168.1.2", 30000+int(n.Add(1)), r), x.at}, nil
	}
}

// Who hides, or cannot be connected to, comes by the TURN server, and only
// when that fails by Yggdrasil.
func TestTurnBeforeYggdrasil(t *testing.T) {
	for _, tc := range []struct {
		name                  string
		strict                bool
		hostHides, guestHides bool
		shut, dead, noNode    bool
		by                    string // "": directly
	}{
		{name: "both hide", hostHides: true, guestHides: true, by: "turn"},
		{name: "both hide, strict routers", strict: true, hostHides: true, guestHides: true, by: "turn"},
		{name: "both hide, no Yggdrasil", hostHides: true, guestHides: true, noNode: true, by: "turn"},
		{name: "the host hides", hostHides: true, by: "turn"},
		{name: "the guest hides", guestHides: true, by: "turn"},
		{name: "the guest hides, strict routers", strict: true, guestHides: true, by: "turn"},
		{name: "strict routers", strict: true, by: "turn"},
		{name: "home routers"},
		{name: "both hide, no service", hostHides: true, guestHides: true, shut: true, by: "yggdrasil"},
		{name: "both hide, no server", hostHides: true, guestHides: true, dead: true, by: "yggdrasil"},
		{name: "strict routers, no service", strict: true, shut: true, by: "yggdrasil"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFakeNet()
			node, stun, turn := startNode(t), fakeSTUN(f), startTurn(t, f)
			turn.shut.Store(tc.shut)
			turn.dead.Store(tc.dead)
			nodes := []string{node}
			if tc.noNode {
				nodes = []string{}
			}
			relays := []string{startRelay(t).url}
			key, code, _ := NewRoom()
			config := func(ip string, hide bool) Config {
				r := f.router(ip, tc.strict)
				return Config{Relays: relays, STUN: stun, YggdrasilPeers: nodes, NoLAN: true, Hide: hide, Match: testMatch(t),
					Conn: f.conn("192.168.1.2", 47650, r), Turn: turn.url, turn: turn.dial(r)}
			}
			hc, gc := config("60.0.0.1", tc.hostHides), config("70.0.0.1", tc.guestHides)
			host := start(t, func(ctx context.Context, c Config) error { return Host(ctx, key, forward(startServer(t)), c) }, hc)
			host.wait(t, "found", 20*time.Second)
			began := time.Now()
			guest := start(t, func(ctx context.Context, c Config) error { return Join(ctx, code, c) }, gc)
			ready := guest.wait(t, "ready", 60*time.Second)
			t.Logf("connected in %v", time.Since(began).Round(time.Millisecond))
			way := "relayed"
			if tc.by == "" {
				way = "direct"
			}
			if e := guest.wait(t, way, time.Second); e.By != tc.by {
				t.Errorf("by %q", e.By)
			}
			host.wait(t, "guest", 10*time.Second)
			exchange(t, ready.Address, 50000)
			h, g := newGame(t, hc.Match), newGame(t, gc.Match)
			g.send(h.at, "inputs")
			h.expect(g.at, "inputs")
			h.send(g.at, "inputs too")
			g.expect(h.at, "inputs too")
			// A player who hides goes to the TURN server alone.
			f.mu.Lock()
			defer f.mu.Unlock()
			for at := range f.pairs {
				for _, hides := range []struct {
					ip string
					is bool
				}{{"60.0.0.1", tc.hostHides}, {"70.0.0.1", tc.guestHides}} {
					if hides.is && (at[0] == hides.ip && at[1] != "198.51.100.9" || at[1] == hides.ip && at[0] != "198.51.100.9") {
						t.Errorf("a packet went from %s to %s", at[0], at[1])
					}
				}
			}
			if tc.by == "" && turn.lent.Load() > 0 {
				t.Error("it took an address that it did not need")
			}
		})
	}
}

// Guests who hide meet by the TURN server, rather than by the host.
func TestHiddenGuestsMeetByTurn(t *testing.T) {
	for _, both := range []bool{true, false} {
		t.Run(fmt.Sprint("both hide ", both), func(t *testing.T) {
			t.Parallel()
			f := newFakeNet()
			stun, turn := fakeSTUN(f), startTurn(t, f)
			relays, node := []string{startRelay(t).url}, startNode(t)
			key, code, _ := NewRoom()
			config := func(ip string, hide bool) Config {
				r := f.router(ip, false)
				return Config{Relays: relays, STUN: stun, YggdrasilPeers: []string{node}, NoLAN: true, Hide: hide, Match: testMatch(t),
					Conn: f.conn("192.168.1.2", 50000, r), Turn: turn.url, turn: turn.dial(r)}
			}
			host := start(t, func(ctx context.Context, c Config) error { return Host(ctx, key, forward(startServer(t)), c) }, config("60.0.0.1", both))
			host.wait(t, "found", 20*time.Second)
			var games []*game
			var players []*Match
			for i, ip := range []string{"70.0.0.1", "80.0.0.1"} {
				c := config(ip, both || i == 0)
				start(t, func(ctx context.Context, c Config) error { return Join(ctx, code, c) }, c).wait(t, "ready", 40*time.Second)
				host.wait(t, "guest", 5*time.Second)
				games, players = append(games, newGame(t, c.Match)), append(players, c.Match)
			}
			a, b := games[0], games[1]
			play(t, a, b, 8*time.Second)
			for _, m := range players {
				if n := m.direct.Load(); n < 50 {
					t.Errorf("%d packets did not go by the host", n)
				}
			}
			f.mu.Lock()
			defer f.mu.Unlock()
			for at := range f.pairs {
				if s := strings.Join(at[:], " "); strings.Contains(s, "70.0.0.1") && !strings.Contains(s, "198.51.100.9") {
					t.Errorf("a packet between %s", s)
				}
			}
		})
	}
}

// The TURN server goes away in the middle, and comes back.
func TestTurnGoes(t *testing.T) {
	t.Parallel()
	f := newFakeNet()
	turn := startTurn(t, f)
	relays, node := []string{startRelay(t).url}, startNode(t)
	key, code, _ := NewRoom()
	config := func(ip string) Config {
		r := f.router(ip, false)
		return Config{Relays: relays, STUN: []string{}, YggdrasilPeers: []string{node}, NoLAN: true, Hide: true,
			Conn: f.conn("192.168.1.2", 50000, r), Turn: turn.url, turn: turn.dial(r)}
	}
	host := start(t, func(ctx context.Context, c Config) error { return Host(ctx, key, forward(startServer(t)), c) }, config("60.0.0.1"))
	host.wait(t, "found", 20*time.Second)
	guest := start(t, func(ctx context.Context, c Config) error { return Join(ctx, code, c) }, config("70.0.0.1"))
	guest.wait(t, "ready", 20*time.Second)
	if e := guest.wait(t, "relayed", time.Second); e.By != "turn" {
		t.Errorf("%+v", e)
	}
	turn.dead.Store(true)
	guest.wait(t, "lost", 30*time.Second)
	ready := guest.wait(t, "ready", 60*time.Second)
	if e := guest.wait(t, "relayed", time.Second); e.By != "yggdrasil" {
		t.Errorf("%+v", e)
	}
	exchange(t, ready.Address, 20000)
	turn.dead.Store(false)
	if e := guest.wait(t, "relayed", directFor); e.By != "turn" {
		t.Errorf("%+v", e)
	}
	exchange(t, ready.Address, 20000)
}

// What comes to the address that we are lent from somebody without the
// room's code goes nowhere.
func TestStrangersByTurn(t *testing.T) {
	keys, err := deriveKeys("0123456789ABCDEF")
	if err != nil {
		t.Fatal(err)
	}
	e, _ := newEndpoint(newFakeNet().conn("60.0.0.1", 1, nil), keys)
	heard := 0
	e.onHello = func(heardHello) { heard++ }
	from := &net.UDPAddr{IP: net.IPv4(198, 51, 100, 9), Port: 50001}
	for _, pkt := range [][]byte{nil, {1}, append([]byte{1, 0, 0, 0}, make([]byte, 100)...), append([]byte{pktHello}, make([]byte, 100)...)} {
		e.takeTurn(pkt, from)
	}
	if heard != 0 || len(e.detours.list) != 0 {
		t.Errorf("heard %d, %d detours", heard, len(e.detours.list))
	}
}

// Passwords come from a safe place only.
func TestTurnPass(t *testing.T) {
	for _, from := range []string{"http://example.com/", "ftp://127.0.0.1/", "http://8.8.8.8/", "::"} {
		if _, err := turnPassFrom(context.Background(), from); err == nil {
			t.Error(from)
		}
	}
	for body, ok := range map[string]bool{
		``: false, `{}`: false, `[]`: false, `{"iceServers":[{"urls":["turn:a:1?transport=tcp"],"username":"u","credential":"c"}]}`: false,
		`{"iceServers":[{"urls":["turn:a:1?transport=udp"]}]}`:                                 false,
		`{"iceServers":[{"urls":["turn:a:1?transport=udp"],"username":"u","credential":"c"}]}`: true,
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(body)) }))
		p, err := turnPassFrom(context.Background(), srv.URL)
		if (err == nil) != ok || ok && p != (turnPass{"a:1", "u", "c"}) {
			t.Errorf("%s: %+v %v", body, p, err)
		}
		srv.Close()
	}
}

func FuzzTurn(f *testing.F) {
	f.Add(turnPacket(turnDataInd, [12]byte{}, []turnAttr{{turnPeerAddr, turnAddress(&net.UDPAddr{IP: net.IPv4(1, 2, 3, 4), Port: 5})}, {turnData, []byte("x")}}, nil))
	f.Add([]byte{0x40, 0, 0, 1, 0})
	f.Fuzz(func(t *testing.T, pkt []byte) {
		if m, _, ok := turnMessageOf(pkt); ok {
			m.address(turnPeerAddr)
			m.failure()
		}
	})
}

// A community's room goes by the community's account: its host gets each
// guest a password there. A guest of another room waits for none, and one
// with a service of its own uses that.
func TestCommunityRelay(t *testing.T) {
	f := newFakeNet()
	turn := startTurn(t, f)
	var open atomic.Bool
	community := turn.service("community", &open)
	usual := turn.url
	defaultTurn = usual
	defer func() { defaultTurn = "" }()
	relays, node := []string{startRelay(t).url}, startNode(t)
	for _, tc := range []struct {
		name, host, guest string // their -turn
		want              string
		quick             bool
	}{
		{name: "community room", host: community, want: "community"},
		{name: "usual room", host: "", want: "a user", quick: true},
		{name: "a guest's own", host: community, guest: turn.service("own", &open), want: "own"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hostIP, guestIP := fmt.Sprintf("60.0.0.%d", len(tc.name)), fmt.Sprintf("70.0.0.%d", len(tc.name))
			config := func(ip, from string) Config {
				r := f.router(ip, false)
				return Config{Relays: relays, STUN: []string{}, YggdrasilPeers: []string{node}, NoLAN: true, Hide: true,
					Conn: f.conn("192.168.1.2", 50000, r), Turn: from, turn: turn.dial(r)}
			}
			key, code, _ := NewRoom()
			host := start(t, func(ctx context.Context, c Config) error { return Host(ctx, key, forward(startServer(t)), c) }, config(hostIP, tc.host))
			host.wait(t, "found", 20*time.Second)
			began := time.Now()
			guest := start(t, func(ctx context.Context, c Config) error { return Join(ctx, code, c) }, config(guestIP, tc.guest))
			ready := guest.wait(t, "ready", 30*time.Second)
			took := time.Since(began)
			if e := guest.wait(t, "relayed", time.Second); e.By != "turn" {
				t.Errorf("%+v", e)
			}
			exchange(t, ready.Address, 20000)
			if got := turn.used(guestIP); got != tc.want {
				t.Errorf("the guest used %q's password", got)
			}
			if got, want := turn.used(hostIP), map[bool]string{true: "community", false: "a user"}[tc.host == community]; got != want {
				t.Errorf("the host used %q's password", got)
			}
			if tc.quick && took > turnOfferWait {
				t.Errorf("it took %v", took)
			}
			t.Logf("in %v", took.Round(time.Millisecond))
		})
	}
}

// When the usual service has given all that it may, the players hear of it.
func TestRelayFull(t *testing.T) {
	f := newFakeNet()
	turn := startTurn(t, f)
	turn.shut.Store(true)
	defaultTurn = turn.url
	defer func() { defaultTurn = "" }()
	key, _, _ := NewRoom()
	r := f.router("60.0.0.1", false)
	host := start(t, func(ctx context.Context, c Config) error { return Host(ctx, key, forward(startServer(t)), c) },
		Config{Relays: []string{startRelay(t).url}, STUN: []string{}, YggdrasilPeers: []string{}, NoLAN: true, Hide: true, Conn: f.conn("192.168.1.2", 50000, r), turn: turn.dial(r)})
	if e := host.wait(t, "relay", 10*time.Second); e.Cause != "full" {
		t.Errorf("%+v", e)
	}
}

// A password from a host is for Cloudflare's server, whatever the host says.
func TestOfferedPass(t *testing.T) {
	x := newTurn("https://example.com/", nil, nil)
	x.offer("u", "w")
	if x.offered.Load() != nil {
		t.Error("a host's room took a password")
	}
	x.offers = true
	x.offer("u", "w")
	if p := x.offered.Load(); p == nil || *p != (turnPass{cloudflareTurn, "u", "w"}) {
		t.Errorf("%+v", p)
	}
	select {
	case <-x.heard:
	default:
		t.Error("still waits")
	}
}
