package room

import (
	"context"
	"encoding/binary"
	"fmt"
	"math/rand/v2"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"
)

// The matches of a room. A game sends its players' inputs straight to the
// other players' computers, whose addresses on the internet it would learn
// and show. In a room its packets go through the room's WireGuard network:
// to the host, or to another guest (mesh.go).
//
// What a game and the others around it see of a player is a made-up address
// (masks.go), a new one for each match. The game sends each packet to a UDP
// port of its own computer (Match), with the player's address it is for in
// front, and gets the others' packets from there in the same way:
//
//	IPv4 address[4] port[2] packet
//
// and it asks that port for its own address as it asks any STUN server.
// Inside the room, between a guest and the host, or another guest:
//
//	guest[2] port[2] own port[2] turn[1] packet    to: whom it is for
//	guest[2] port[2] own port[2] turn[1] packet    from: whom it is from
//
// where turn is which of the sender's addresses it comes from.
const (
	matchPort   = 2 // of hostIP
	matchHead   = 7
	gameHead    = 6
	matchMost   = 4 << 10          // bytes of a packet
	matchIdle   = 2 * time.Minute  // after this long a game's port is closed to the others
	matchAsk    = 10 * time.Second // a game that asks for its address again in this time gets the same
	matchRate   = 3000             // a second, of one guest
	matchBytes  = 2 << 20
	matchIndent = "room:" // before Match's address in the games' list of STUN servers
)

// Match is the port of this computer that a game sends its packets to.
type Match struct {
	conn *net.UDPConn
	me   atomic.Int64 // this player's number in the room; 0: none
	out  atomic.Pointer[func(to int, packet []byte)]
	keys atomic.Pointer[masks]

	mu    sync.Mutex
	ports map[int]*matchUser // the games' ports
	turn  byte

	direct atomic.Int64 // packets that did not go by the host
}

// matchUser is a game's port.
type matchUser struct {
	seen  time.Time // it last sent something
	asked time.Time // its address
	turn  byte      // which of the player's addresses it has
}

// NewMatch opens the port.
func NewMatch() (*Match, error) {
	c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		return nil, err
	}
	_ = c.SetReadBuffer(1 << 20)
	m := &Match{conn: c, ports: map[int]*matchUser{}, turn: byte(rand.Uint32())}
	go m.run()
	return m, nil
}

// Server is what the game takes for its only STUN server.
func (m *Match) Server() string { return matchIndent + m.conn.LocalAddr().String() }

func (m *Match) Close() { _ = m.conn.Close() }

// join tells the number of this player, the room's addresses, and how packets
// get to the others.
func (m *Match) join(me int, keys masks, out func(to int, packet []byte)) {
	m.out.Store(&out)
	m.keys.Store(&keys)
	m.me.Store(int64(me))
}

func (m *Match) leave() { m.me.Store(0) }

// run takes the packets of the games on this computer.
func (m *Match) run() {
	buf := make([]byte, 64<<10)
	for {
		n, from, err := m.conn.ReadFromUDP(buf)
		if err != nil {
			if isClosed(err) {
				return
			}
			time.Sleep(time.Millisecond)
			continue
		}
		me, b := int(m.me.Load()), buf[:n]
		if me == 0 {
			continue
		}
		keys, out := *m.keys.Load(), *m.out.Load()
		ask := n == 20 && b[0] == 0 && b[1] == 1 && binary.BigEndian.Uint32(b[4:]) == stunCookie
		turn, ok := m.user(me, keys, from.Port, ask)
		if !ok {
			continue
		}
		if ask {
			_, _ = m.conn.WriteToUDP(stunAnswer(b, netip.AddrPortFrom(keys.of(me, turn), uint16(from.Port))), from)
			continue
		}
		if n < gameHead || n > gameHead+matchMost {
			continue
		}
		to := keys.whose(netip.AddrFrom4([4]byte(b)))
		if to == 0 {
			continue
		}
		p := make([]byte, 0, n+matchHead-gameHead)
		p = binary.BigEndian.AppendUint16(p, uint16(to))
		p = append(p, b[4:6]...)
		p = binary.BigEndian.AppendUint16(p, uint16(from.Port))
		out(to, append(append(p, turn), b[gameHead:]...))
	}
}

// user is which of the player's addresses a game's port has: a new one when
// it asks for it, which it does when a match begins.
func (m *Match) user(me int, keys masks, port int, ask bool) (turn byte, ok bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	u, now := m.ports[port], time.Now()
	if u == nil {
		for p, u := range m.ports {
			if now.Sub(u.seen) > matchIdle {
				delete(m.ports, p)
			}
		}
		if len(m.ports) >= 64 {
			return 0, false
		}
		u = &matchUser{}
		m.ports[port] = u
	}
	if u.seen.IsZero() || ask && now.Sub(u.asked) > matchAsk {
		for m.turn++; !seemly(keys.of(me, m.turn)); m.turn++ {
		}
		u.turn = m.turn
	}
	u.seen = now
	if ask {
		u.asked = now
	}
	return u.turn, true
}

// take gives a game a packet that came through the room. Only a port that
// itself sent something here gets any: the room's players reach no other
// program of this computer.
func (m *Match) take(p []byte) {
	keys := m.keys.Load()
	if len(p) < matchHead || len(p) > matchHead+matchMost || keys == nil {
		return
	}
	from, port := int(binary.BigEndian.Uint16(p)), int(binary.BigEndian.Uint16(p[2:]))
	m.mu.Lock()
	u := m.ports[port]
	known := u != nil && time.Since(u.seen) <= matchIdle
	m.mu.Unlock()
	if !known || from < hostNumber || from > lastGuest {
		return
	}
	ip := keys.of(from, p[6]).As4()
	b := append(append(ip[:], p[4:6]...), p[matchHead:]...)
	_, _ = m.conn.WriteToUDPAddrPort(b, netip.AddrPortFrom(netip.AddrFrom4([4]byte{127, 0, 0, 1}), uint16(port)))
}

// stunAnswer tells who asked its address.
func stunAnswer(question []byte, a netip.AddrPort) []byte {
	b := append([]byte{1, 1, 0, 12}, question[4:20]...)
	b = binary.BigEndian.AppendUint16(append(b, 0, 0x20, 0, 8, 0, 1), a.Port()^uint16(stunCookie>>16))
	ip := a.Addr().As4()
	return binary.BigEndian.AppendUint32(b, binary.BigEndian.Uint32(ip[:])^stunCookie)
}

func guestNumber(ip netip.Addr) int {
	b := ip.As4()
	n := int(b[2])<<8 | int(b[3])
	if b[0] != 10 || b[1] != 77 || n < hostNumber || n > lastGuest {
		return 0
	}
	return n
}

// matches is the host's end: it passes the packets of the matches on.
type matches struct {
	h     *host
	conn  net.PacketConn
	local *Match // of the host's own game, or nil

	mu   sync.Mutex
	rate map[int]*matchUse
}

type matchUse struct {
	since          time.Time
	packets, bytes int
}

func (x *matches) run() {
	buf := make([]byte, matchHead+matchMost+1)
	for {
		n, from, err := x.conn.ReadFrom(buf)
		if err != nil {
			if isClosed(err) {
				return
			}
			time.Sleep(time.Millisecond)
			continue
		}
		a, ok := from.(*net.UDPAddr)
		if !ok || n < matchHead || n > matchHead+matchMost || a.Port != matchPort {
			continue
		}
		ip, _ := netip.AddrFromSlice(a.IP)
		if g := guestNumber(ip.Unmap()); g >= firstGuest && x.allowed(g, n) {
			if m, ok := meshNoteOf(buf[:n]); ok {
				x.introduce(g, m)
			} else {
				x.pass(g, buf[:n])
			}
		}
	}
}

// allowed keeps one guest from using up the host's connection.
func (x *matches) allowed(g, n int) bool {
	x.mu.Lock()
	defer x.mu.Unlock()
	u := x.rate[g]
	if u == nil || time.Since(u.since) > time.Second {
		if len(x.rate) > 4*maxGuests {
			x.rate = map[int]*matchUse{}
		}
		u = &matchUse{since: time.Now()}
		x.rate[g] = u
	}
	u.packets++
	u.bytes += n
	return u.packets <= matchRate && u.bytes <= matchBytes
}

// pass gives a packet from a player (the host's own: hostNumber) to whom it
// is for.
func (x *matches) pass(from int, p []byte) {
	to := int(binary.BigEndian.Uint16(p))
	q := append([]byte(nil), p...)
	binary.BigEndian.PutUint16(q, uint16(from))
	if to == from {
		return
	}
	if to == hostNumber {
		if x.local != nil {
			x.local.take(q)
		}
		return
	}
	if x.h.has(to) {
		_, _ = x.conn.WriteTo(q, net.UDPAddrFromAddrPort(netip.AddrPortFrom(guestIP(to), matchPort)))
	}
}

// matchLink carries a guest's matches until ctx ends.
func matchLink(ctx context.Context, c *Config, e *endpoint, slow *slowness, l *link) (*mesh, error) {
	conn, err := l.t.net.listenUDP(netip.AddrPortFrom(guestIP(l.n), matchPort))
	if err != nil {
		return nil, fmt.Errorf("the matches' port: %w", err)
	}
	x := newMesh(c, e, slow, l.t, l.n, l.key, conn)
	c.Match.join(l.n, e.keys.masks, x.send)
	go x.read(ctx)
	go x.run(ctx)
	go func() {
		<-ctx.Done()
		_ = conn.Close()
	}()
	return x, nil
}
