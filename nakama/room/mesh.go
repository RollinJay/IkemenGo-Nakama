package room

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"net"
	"net/netip"
	"strings"
	"sync"
	"time"
)

// Two guests who play each other connect directly, as rollback wants (or by
// the TURN server or Yggdrasil, if one hides): until they do, and if they
// cannot, their packets go by the host.
//
// A guest whose game sends to another guest asks the host for it; the host
// gives each the other's key and addresses; and each says hello to the
// other (g1) until it has an answer (g2), which shows that the way between
// them works both ways. Then they are in one WireGuard network, and go on
// saying hi in it, as long as they play: when one no longer hears the
// other, its packets go by the host again.

const (
	meshUsed  = 30 * time.Second // a match is over after this long without packets
	meshAlive = 2 * time.Second  // a way works if the other said hi this lately
	meshMost  = maxGuests
)

// meshNote goes between a guest and the host about another guest, on the
// matches' port, after matchHead zero bytes.
type meshNote struct {
	T   string `json:"t"` // "want": a guest to the host; "meet": the host to that guest; "hi"
	N   int    `json:"n"`
	Key []byte `json:"k,omitempty"`
	// Slow: the guest's game has had to take a detour to the other's for a
	// while, for this reason on its side ("": none that it knows of).
	Slow  *string  `json:"w,omitempty"`
	Addrs []string `json:"a,omitempty"` // as endpoint.places has them; at home; the name in Yggdrasil
}

func (m meshNote) packet() []byte {
	b, _ := json.Marshal(m)
	return append(make([]byte, matchHead), b...)
}

func meshNoteOf(p []byte) (m meshNote, ok bool) {
	if len(p) <= matchHead || binary.BigEndian.Uint16(p) != 0 || json.Unmarshal(p[matchHead:], &m) != nil {
		return m, false
	}
	return m, len(m.Addrs) <= 8
}

type mesh struct {
	c    *Config
	e    *endpoint
	slow *slowness
	t    *tunnel
	me   int
	key  []byte // ours
	host net.Addr
	conn net.PacketConn // the matches' port

	mu     sync.Mutex
	guests map[int]*meshGuest
	byKey  map[string]int
	mine   []string // our addresses
	relay  bool     // another guest is met in Yggdrasil
}

type meshGuest struct {
	used  time.Time // our game sent it something
	asked time.Time
	key   []byte
	to    *targets
	added bool         // to the WireGuard network,
	at    *net.UDPAddr // at this address,
	moved time.Time    // since
	heard time.Time    // it said hi there

	detour time.Time // since when packets do not go directly
	theirs *string   // why, on its side (meshNote.Slow)

	quiet     time.Time    // since when it has not said hi; zero: it does
	turn      bool         // it has an address at the TURN server
	yggdrasil *net.UDPAddr // where it is there, if it said

	// The one that begins chooses the way, by round trips (probe.go).
	works  wayList   // the ways that answered
	began  time.Time // it was added
	probed time.Time
}

func newMesh(c *Config, e *endpoint, slow *slowness, t *tunnel, me int, key []byte, conn net.PacketConn) *mesh {
	return &mesh{
		c: c, e: e, slow: slow, t: t, me: me, key: key, conn: conn, host: net.UDPAddrFromAddrPort(netip.AddrPortFrom(hostIP, matchPort)),
		guests: map[int]*meshGuest{}, byKey: map[string]int{},
	}
}

func (x *mesh) guest(n int) *meshGuest {
	g := x.guests[n]
	if g == nil && len(x.guests) < meshMost {
		g = &meshGuest{to: newTargets()}
		x.guests[n] = g
	}
	return g
}

// send gives a packet of our game to another player (matchHead and all).
func (x *mesh) send(to int, p []byte) {
	if to != hostNumber {
		x.mu.Lock()
		g := x.guest(to)
		direct := false
		if g != nil {
			g.used = time.Now()
			direct = time.Since(g.heard) < meshAlive
		}
		x.mu.Unlock()
		if direct {
			x.c.Match.direct.Add(1)
			binary.BigEndian.PutUint16(p, uint16(x.me)) // as the host would
			_, _ = x.conn.WriteTo(p, net.UDPAddrFromAddrPort(netip.AddrPortFrom(guestIP(to), matchPort)))
			return
		}
	}
	_, _ = x.conn.WriteTo(p, x.host)
}

// read takes what comes to the matches' port, for our game or for us.
func (x *mesh) read(ctx context.Context) {
	buf := make([]byte, matchHead+matchMost+1)
	for ctx.Err() == nil {
		n, from, err := x.conn.ReadFrom(buf)
		if err != nil {
			if isClosed(err) {
				return
			}
			time.Sleep(time.Millisecond)
			continue
		}
		a, ok := from.(*net.UDPAddr)
		if !ok || a.Port != matchPort || n < matchHead {
			continue
		}
		ip, _ := netip.AddrFromSlice(a.IP)
		p, sender := buf[:n], guestNumber(ip.Unmap())
		switch {
		case sender == hostNumber:
			if m, ok := meshNoteOf(p); ok {
				x.meet(m)
				continue
			}
		case sender == 0:
			continue
		case int(binary.BigEndian.Uint16(p)) != sender:
			if m, ok := meshNoteOf(p); ok && m.T == "hi" {
				x.hi(sender)
			}
			continue // or it says that it is somebody else
		}
		x.c.Match.take(p)
	}
}

// meet hears from the host about another guest.
func (x *mesh) meet(m meshNote) {
	if m.T != "meet" || len(m.Key) != 32 || m.N < firstGuest || m.N > lastGuest || m.N == x.me {
		return
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	g := x.guest(m.N)
	if g == nil {
		return
	}
	if g.key != nil && string(g.key) != string(m.Key) {
		delete(x.byKey, string(g.key))
		*g = meshGuest{used: g.used, to: newTargets()}
	}
	if m.Slow != nil {
		g.theirs = m.Slow
	}
	g.key = m.Key
	x.byKey[string(m.Key)] = m.N
	g.turn = false
	for i, s := range m.Addrs {
		switch {
		case strings.HasPrefix(s, relayPrefix):
			g.yggdrasil, x.relay = x.e.relay.named(s), true
			continue
		case strings.HasPrefix(s, turnPrefix):
			g.turn = true
		}
		for _, a := range x.e.ways(x.c, s, x.e.turn.address() != nil) {
			g.to.add(a, false)
		}
		// An address of a home's network only means something in that home.
		if i > 0 && !x.c.Hide && len(x.mine) > 0 && hostOf(x.mine[0]) == hostOf(m.Addrs[0]) {
			for _, a := range addresses([]string{s}) {
				if a.IP.IsPrivate() {
					g.to.add(a, false)
				}
			}
		}
	}
}

// late tells whether a guest is to be met in Yggdrasil: not while there is
// hope of the TURN server; x.mu is held.
func (x *mesh) late(g *meshGuest) bool {
	hope := g.turn || x.c.Hide && !x.e.turn.down()
	return !g.quiet.IsZero() && (!hope || time.Since(g.quiet) > turnPatience)
}

func hostOf(addr string) string {
	h, _, _ := net.SplitHostPort(addr)
	return h
}

// addresses parses a list of addresses: "ip:port", IPv4.
func addresses(list []string) (out []*net.UDPAddr) {
	for _, s := range list {
		p, err := netip.ParseAddrPort(s)
		if err != nil || !p.Addr().Is4() {
			return out
		}
		a := net.UDPAddrFromAddrPort(p)
		a.IP = a.IP.To4()
		out = append(out, a)
	}
	return out
}

// byRelay tells whether some guests are met in Yggdrasil.
func (x *mesh) byRelay() bool {
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.relay || x.c.Hide
}

// hello hears another guest say hello.
func (x *mesh) hello(m heardHello) {
	if string(m.To) != string(x.key) || isYggdrasil(m.from) && !x.byRelay() {
		return
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	n := x.byKey[string(m.Key)]
	g := x.guests[n]
	if g == nil || time.Since(g.used) > meshUsed {
		return
	}
	if isYggdrasil(m.from) && !g.quiet.IsZero() && !x.late(g) {
		return
	}
	if m.T == "g1" {
		g.to.add(m.from, false) // its router let it out from here
		x.e.sendHello(hello{T: "g2", Key: x.key, To: g.key}, m.from)
	}
	// After g2, we know that the way works; after g1, the one that begins
	// will soon.
	if m.T == "g2" || x.me > n {
		switch {
		case !g.added:
			g.added = x.t.add(g.key, guestIP(n), m.from, x.me < n) == nil
			g.at, g.began = m.from, time.Now()
		case time.Since(g.heard) > meshAlive && time.Since(g.moved) > meshAlive && g.at.String() != m.from.String():
			x.t.aim(g.key, m.from, false)
			g.at, g.moved = m.from, time.Now()
		}
		if g.added && x.me < n && m.T == "g2" {
			if g.works == nil {
				g.works = wayList{}
			}
			if g.works[m.from.String()] == nil {
				g.works.add(m.from) // its round trip decides
				go x.e.probe(m.from)
			}
		}
	}
}

// hi hears from another guest by the direct way.
func (x *mesh) hi(n int) {
	x.mu.Lock()
	g := x.guests[n]
	if g != nil {
		g.heard = time.Now()
	}
	x.mu.Unlock()
	if g != nil && x.me > n {
		x.sayHi(n) // the answer
	}
}

func (x *mesh) sayHi(n int) {
	_, _ = x.conn.WriteTo(meshNote{T: "hi"}.packet(), net.UDPAddrFromAddrPort(netip.AddrPortFrom(guestIP(n), matchPort)))
}

func (x *mesh) run(ctx context.Context) {
	for sleep(ctx, punchEvery) {
		type say struct {
			n     int
			key   []byte
			at    []*net.UDPAddr
			ask   bool
			hi    bool
			slow  *string
			probe []*net.UDPAddr
		}
		var all []say
		x.mu.Lock()
		for n, g := range x.guests {
			if time.Since(g.used) > meshUsed {
				g.detour, g.theirs = time.Time{}, nil
				x.slow.set(n, "")
				if time.Since(g.used) > 2*meshUsed {
					if g.added {
						x.t.remove(g.key)
					}
					delete(x.byKey, string(g.key))
					delete(x.guests, n)
				}
				continue
			}
			s := say{n: n, key: g.key}
			alive := time.Since(g.heard) < meshAlive
			if alive {
				g.quiet = time.Time{}
			} else if g.quiet.IsZero() {
				g.quiet = time.Now()
			}
			if x.e.relay != nil && (x.c.Hide || g.yggdrasil != nil) && x.late(g) {
				x.e.relay.begin()
				if g.yggdrasil != nil {
					g.to.add(g.yggdrasil, true)
				}
			}
			every := 2 * time.Second
			s.slow = x.slowTo(n, g, alive)
			if alive && (s.slow == nil || g.theirs != nil) {
				every = 20 * time.Second
			}
			if time.Since(g.asked) > every {
				g.asked, s.ask = time.Now(), true
			}
			chooses := g.added && x.me < n
			if g.key != nil && !alive {
				s.at = g.to.next()
			} else if chooses && time.Since(g.began) < directFor {
				for _, a := range g.to.next() { // more ways
					if g.works[a.String()] == nil {
						s.at = append(s.at, a)
					}
				}
			}
			if chooses && alive {
				s.probe = x.tune(g)
			}
			// The one that begins asks, the other answers.
			s.hi = g.added && x.me < n
			all = append(all, s)
		}
		x.mu.Unlock()
		for _, s := range all {
			for _, a := range s.at {
				x.e.sendHello(hello{T: "g1", Key: x.key, To: s.key}, a)
			}
			if s.hi {
				x.sayHi(s.n)
			}
			for _, a := range s.probe {
				x.e.probe(a)
			}
			if s.ask {
				_, _ = x.conn.WriteTo(meshNote{T: "want", N: s.n, Slow: s.slow, Addrs: x.addrs(ctx)}.packet(), x.host)
			}
		}
	}
}

// tune has the packets to another guest take the way with the shortest
// round trip, and returns the ways to probe now; x.mu is held.
func (x *mesh) tune(g *meshGuest) []*net.UDPAddr {
	every := probeEvery
	if time.Since(g.began) > directFor {
		every = probeLater
	}
	if time.Since(g.probed) < every {
		return nil
	}
	g.probed = time.Now()
	if g.works == nil {
		g.works = wayList{}
	}
	g.works.add(g.at)
	if a, faster := x.e.fastest(g.at, g.works.list()); a.String() != g.at.String() {
		x.t.aim(g.key, a, faster)
		g.at, g.moved = a, time.Now()
	}
	if d, ok := x.e.roundTrip(g.at, probeFresh); ok && !x.c.Hide && way(g.at) == wayDirect && d > relayWorth {
		x.e.turn.begin() // a relay may be quicker
	}
	return g.works.list()
}

// slowTo tells our player when it is the reason that the packets to another
// guest take a detour, and returns the reason, once there is something to
// tell that guest; x.mu is held.
func (x *mesh) slowTo(n int, g *meshGuest, alive bool) *string {
	if alive && !x.t.relayed(g.key) {
		g.detour, g.theirs = time.Time{}, nil
		x.slow.set(n, "")
		return nil
	}
	if g.detour.IsZero() {
		g.detour = time.Now()
	}
	mine, known := x.e.fault()
	if !known || mine != slowHide && time.Since(g.detour) < slowPatience {
		return nil
	}
	if mine != "" {
		x.slow.set(n, mine)
	} else if g.theirs != nil {
		x.slow.set(n, blame(mine, *g.theirs))
	}
	return &mine
}

// addrs are ours: on the internet, and at home; and in Yggdrasil.
func (x *mesh) addrs(ctx context.Context) []string {
	out := x.e.places(ctx, netip.AddrPort{})
	if !x.c.Hide && len(out) > 0 && !strings.HasPrefix(out[0], turnPrefix) {
		x.mu.Lock()
		x.mine = out[:1:1]
		x.mu.Unlock()
		if l, ok := x.e.conn.LocalAddr().(*net.UDPAddr); ok {
			list, _ := net.InterfaceAddrs()
			for _, i := range list {
				if n, ok := i.(*net.IPNet); ok && n.IP.IsPrivate() && n.IP.To4() != nil && len(out) < 4 {
					out = append(out, (&net.UDPAddr{IP: n.IP, Port: l.Port}).String())
				}
			}
		}
	}
	if x.byRelay() {
		if name := x.e.relay.name(); name != "" {
			out = append(out, name)
		}
	}
	return out
}

// introduce is the host's part: guest n wants to meet another.
func (x *matches) introduce(n int, m meshNote) {
	if m.T != "want" || m.N == n {
		return
	}
	var key []byte
	x.h.mu.Lock()
	there := false
	for _, g := range x.h.guests {
		switch g.n {
		case n:
			key = g.key
			if g.seen != nil && len(m.Addrs) > 0 && !strings.HasPrefix(m.Addrs[0], relayPrefix) && !strings.HasPrefix(m.Addrs[0], turnPrefix) && m.Addrs[0] != g.seen.String() {
				m.Addrs = append(m.Addrs, g.seen.String())
			}
		case m.N:
			there = g.up
		}
	}
	x.h.mu.Unlock()
	if key != nil && there {
		_, _ = x.conn.WriteTo(meshNote{T: "meet", N: n, Key: key, Slow: m.Slow, Addrs: m.Addrs}.packet(), net.UDPAddrFromAddrPort(netip.AddrPortFrom(guestIP(m.N), matchPort)))
	}
}
