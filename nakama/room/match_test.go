package room

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"net"
	"net/netip"
	"testing"
	"time"
)

// game is a game's UDP socket, as far as a match uses it.
type game struct {
	t    *testing.T
	conn *net.UDPConn
	m    *Match
	at   netip.AddrPort // in the room
}

func newGame(t *testing.T, m *Match) *game {
	c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	g := &game{t: t, conn: c, m: m}
	q := binary.BigEndian.AppendUint32([]byte{0, 1, 0, 0}, stunCookie)
	q = append(q, "abcdefghijkl"...)
	s := newSTUN([]string{}, nil)
	ch := make(chan *net.UDPAddr, 1)
	for range 20 {
		_, _ = c.WriteToUDP(q, m.conn.LocalAddr().(*net.UDPAddr))
		if b := g.read(200 * time.Millisecond); b != nil && isSTUN(b) {
			s.pending[[12]byte(b[8:20])] = stunPending{"x", ch}
			from := &net.UDPAddr{}
			s.pending[[12]byte(b[8:20])] = stunPending{from.String(), ch}
			s.handle(b, from)
			a := <-ch
			ip, _ := netip.AddrFromSlice(a.IP)
			g.at = netip.AddrPortFrom(ip, uint16(a.Port))
			return g
		}
	}
	t.Fatal("no address in the room")
	return nil
}

func (g *game) read(d time.Duration) []byte {
	b := make([]byte, 8192)
	_ = g.conn.SetReadDeadline(time.Now().Add(d))
	n, _, err := g.conn.ReadFromUDP(b)
	if err != nil {
		return nil
	}
	return b[:n]
}

func (g *game) send(to netip.AddrPort, text string) {
	ip := to.Addr().As4()
	b := binary.BigEndian.AppendUint16(ip[:], to.Port())
	_, _ = g.conn.WriteToUDP(append(b, text...), g.m.conn.LocalAddr().(*net.UDPAddr))
}

func (g *game) expect(from netip.AddrPort, text string) {
	g.t.Helper()
	ip := from.Addr().As4()
	want := append(binary.BigEndian.AppendUint16(ip[:], from.Port()), text...)
	if b := g.read(3 * time.Second); !bytes.Equal(b, want) {
		g.t.Errorf("got %q, not %q", b, want)
	}
}

// play has two games send each other frames for a while, as rollback does:
// a frame now and then may be lost, when the way between them changes.
func play(t *testing.T, a, b *game, d time.Duration) {
	t.Helper()
	lost := 0
	trade := func(from, to *game, text string) {
		ip := from.at.Addr().As4()
		want := append(binary.BigEndian.AppendUint16(ip[:], from.at.Port()), text...)
		for try := 0; try < 3; try++ {
			from.send(to.at, text)
			for until := time.Now().Add(time.Second); time.Now().Before(until); {
				if bytes.Equal(to.read(time.Until(until)), want) {
					return
				}
			}
			lost++
		}
		t.Errorf("%q did not come through", text)
	}
	for n, until := 0, time.Now().Add(d); time.Now().Before(until) && !t.Failed(); n++ {
		trade(a, b, fmt.Sprint("frame ", n))
		trade(b, a, fmt.Sprint("frame ", n))
		time.Sleep(50 * time.Millisecond)
	}
	if lost > 3 {
		t.Errorf("%d frames were lost", lost)
	}
}

func testMatch(t *testing.T) *Match {
	m, err := NewMatch()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)
	return m
}

func TestMatches(t *testing.T) {
	t.Parallel()
	f := newFakeNet()
	key, code, _ := NewRoom()
	hm := testMatch(t)
	host := start(t, func(ctx context.Context, c Config) error { return Host(ctx, key, forward(startServer(t)), c) },
		Config{Relays: []string{}, YggdrasilPeers: []string{}, NoLAN: true, Match: hm, Conn: f.conn("60.0.0.1", 47650, nil)})
	join := func(ip string) (*side, *Match) {
		m := testMatch(t)
		s := start(t, func(ctx context.Context, c Config) error { return Join(ctx, code+"@60.0.0.1", c) },
			Config{Relays: []string{}, YggdrasilPeers: []string{}, NoLAN: true, Match: m, Conn: f.conn("192.168.1.2", 50000, f.router(ip, false))})
		if e := s.wait(t, "ready", 10*time.Second); e.Match != m.Server() {
			t.Errorf("%+v", e)
		}
		host.wait(t, "guest", 5*time.Second)
		return s, m
	}
	_, am := join("70.0.0.1")
	bs, bm := join("80.0.0.1")
	h, a, b := newGame(t, hm), newGame(t, am), newGame(t, bm)
	for _, g := range []*game{h, a, b} {
		if hm.keys.Load().whose(g.at.Addr()) == 0 || int(g.at.Port()) != g.conn.LocalAddr().(*net.UDPAddr).Port {
			t.Errorf("address %v", g.at)
		}
	}
	for _, x := range [][2]*game{{h, a}, {a, h}, {a, b}, {b, a}} {
		x[0].send(x[1].at, "inputs")
		x[1].expect(x[0].at, "inputs")
	}
	// Larger than a packet of the network.
	a.send(b.at, string(bytes.Repeat([]byte("x"), 4000)))
	b.expect(a.at, string(bytes.Repeat([]byte("x"), 4000)))
	// What is not a game of the room hears nothing.
	other, _ := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	defer other.Close()
	a.send(netip.AddrPortFrom(b.at.Addr(), uint16(other.LocalAddr().(*net.UDPAddr).Port)), "hello")
	_ = other.SetReadDeadline(time.Now().Add(700 * time.Millisecond))
	if n, _, err := other.ReadFromUDP(make([]byte, 100)); err == nil {
		t.Errorf("a program that is not in a match got %d bytes", n)
	}
	// Nor does the network outside it.
	for _, to := range []string{"127.0.0.1:53", "192.168.1.1:53", "8.8.8.8:53", "10.77.255.255:1"} {
		a.send(netip.MustParseAddrPort(to), "hello")
	}
	a.send(b.at, "still there")
	b.expect(a.at, "still there")
	// Who left gets nothing more, and the host's program goes on.
	bs.stop()
	host.wait(t, "left", 5*time.Second)
	a.send(b.at, "gone")
	a.send(h.at, "well")
	h.expect(a.at, "well")
}

// A guest cannot say that its packets are another's, nor drown the host.
func TestMatchLimits(t *testing.T) {
	m := testMatch(t)
	keys := masks("key")
	m.join(hostNumber, keys, func(int, []byte) {})
	g := newGame(t, m)
	x := &matches{h: &host{guests: map[string]*guest{}}, local: m, rate: map[int]*matchUse{}}
	p := binary.BigEndian.AppendUint16([]byte{0, hostNumber}, g.at.Port())
	x.pass(5, append(p, 0, 9, 4, 'x'))
	g.expect(netip.AddrPortFrom(keys.of(5, 4), 9), "x")
	n := 0
	for range 3 * matchRate {
		if x.allowed(7, 100) {
			n++
		}
	}
	if n > matchRate+1 {
		t.Errorf("%d packets in a second", n)
	}
	for _, p := range [][]byte{nil, {1}, {0, 1, 0, 0, 0}, {0, 0, 0, 0, 0, 0, 0}, {255, 255, 255, 255, 255, 255, 255, 255}} {
		m.take(p)
	}
}

// A player has another address in each match, which those in the room can
// tell whose it is.
func TestMasks(t *testing.T) {
	keys, others := masks("a room"), masks("another")
	seen := map[netip.Addr]bool{}
	same := 0
	for n := hostNumber; n < 300; n++ {
		for turn := range 256 {
			ip := keys.of(n, byte(turn))
			if seen[ip] || keys.whose(ip) != n || ip.As4()[0] != 10 {
				t.Fatalf("%v of %d", ip, n)
			}
			seen[ip] = true
			if others.whose(ip) == n {
				same++
			}
		}
	}
	if same > 20 {
		t.Errorf("another room knows whose %d addresses are", same)
	}
	for _, n := range []int{firstGuest, 4095, 4096, lastGuest} {
		if got := keys.whose(keys.of(n, 200)); got != n {
			t.Errorf("%d, not %d", got, n)
		}
	}
	m := testMatch(t)
	m.join(7, keys, func(int, []byte) {})
	a, b := newGame(t, m), newGame(t, m)
	if a.at.Addr() == b.at.Addr() || keys.whose(a.at.Addr()) != 7 || keys.whose(b.at.Addr()) != 7 || !seemly(a.at.Addr()) {
		t.Errorf("%v and %v", a.at, b.at)
	}
	// The next match, on the same port.
	port := int(a.at.Port())
	turn, _ := m.user(7, keys, port, true)
	m.mu.Lock()
	m.ports[port].asked = time.Now().Add(-time.Minute)
	m.mu.Unlock()
	if next, _ := m.user(7, keys, port, false); next != turn {
		t.Error("the address changed in a match")
	}
	if next, _ := m.user(7, keys, port, true); next == turn {
		t.Error("the next match has the same address")
	}
}
