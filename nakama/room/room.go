package room

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// LANPort is the UDP port a host takes when it is free, where guests on the
// same network look for it.
const LANPort = 47650

const (
	punchEvery = 400 * time.Millisecond
	directFor  = 2 * time.Minute  // a direct way is looked for, for this long
	silence    = 15 * time.Second // after this long the other side is gone
	maxGuests  = 64
	maxPerIP   = 8  // guests from one address of the internet
	maxOpen    = 64 // connections of one guest
)

// Event is something that happened in a room, for whoever shows it.
type Event struct {
	// Event is: "found" (host: friends can find the room now), "unfound"
	// (no relay answers; only the same network or an address works),
	// "guest" and "left" (host), "ready" (guest: the server is at Address),
	// "relayed" and "direct" (guest: how it is connected to the host),
	// "lost" (guest: the connection broke; it is being made again), "slow"
	// (the player's matches have more delay, since others cannot connect to
	// this computer directly: Cause is why, slowHide and so on, or "" when
	// that is over). "relayed" says By which: "turn" or "yggdrasil".
	// "relay" with Cause "full": the usual service for the TURN server has
	// given all the passwords that it may this month (or today), so the
	// rooms go by Yggdrasil, until a community sets up its own (turn.go).
	Event   string          `json:"event"`
	Code    string          `json:"code,omitempty"`
	Address string          `json:"address,omitempty"`
	Guests  int             `json:"guests,omitempty"`
	Match   string          `json:"match,omitempty"` // the matches' port (Match)
	Info    json.RawMessage `json:"info,omitempty"`
	Cause   string          `json:"cause,omitempty"`
	By      string          `json:"by,omitempty"`
	Text    string          `json:"text,omitempty"`
}

// Config adjusts a room. The zero value is what players use.
type Config struct {
	// Info describes the room to its guests (JSON, at most 800 bytes).
	Info json.RawMessage
	// OnEvent hears what happens; it must not block.
	OnEvent func(Event)
	// MapPort asks the router to forward a UDP port to this computer, and
	// returns the router's public address (if it told) and port.
	MapPort func(ctx context.Context, port int) (external netip.AddrPort, release func(), err error)
	// Match is the port for the matches of the game on this computer.
	Match *Match
	// Port is the host's UDP port (0: LANPort, or any when that is taken).
	Port int

	// Hide keeps this computer's address on the internet from the others in
	// the room, whatever it takes: everything goes by the TURN server, or by
	// Yggdrasil, which is slower, except on the local network.
	Hide bool
	// Turn is where to get a password for the TURN server (turn.go), "none":
	// nowhere; "": the usual.
	Turn string
	// YggdrasilPeers are the public nodes to use instead of the usual; empty
	// but not nil: none.
	YggdrasilPeers []string
	// Relays (meet.go) and STUN servers (stun.go) other than the usual;
	// empty but not nil: none.
	Relays []string
	STUN   []string

	// For tests: whether private addresses count, and the socket.
	Private bool
	NoLAN   bool
	Conn    net.PacketConn
	turn    func(ctx context.Context, server string) (net.Conn, error)
}

func (c *Config) event(e Event) {
	if c.OnEvent != nil {
		c.OnEvent(e)
	}
}

func (c *Config) open(code string, port int, relay ed25519.PrivateKey) (*endpoint, error) {
	keys, err := deriveKeys(code)
	if err != nil {
		return nil, err
	}
	conn := c.Conn
	if conn == nil {
		if conn, err = net.ListenUDP("udp4", &net.UDPAddr{Port: port}); err != nil && port != 0 && c.Port == 0 {
			conn, err = net.ListenUDP("udp4", &net.UDPAddr{})
		}
		if err != nil {
			return nil, err
		}
	}
	e, err := newEndpoint(conn, keys)
	if err != nil {
		return nil, err
	}
	e.stun = newSTUN(c.STUN, e.write)
	if c.YggdrasilPeers == nil || len(c.YggdrasilPeers) > 0 {
		e.relay = newYggdrasil(relay, c.YggdrasilPeers, keys.host, e.take)
	}
	e.hide = c.Hide
	from := c.Turn
	if from == "" {
		from = defaultTurn
	}
	if from != "" && from != "none" {
		e.turn = newTurn(from, c.turn, e.takeTurn)
		e.turn.shares = from != defaultTurn
		if from == defaultTurn {
			var once sync.Once
			e.turn.full = func() { once.Do(func() { c.event(Event{Event: "relay", Cause: "full"}) }) }
		}
	}
	return e, nil
}

// relayKey is the key of a room's host in Yggdrasil, which its guests know.
func relayKey(code string) (ed25519.PrivateKey, error) {
	keys, err := deriveKeys(code)
	if err != nil {
		return nil, err
	}
	return ed25519.NewKeyFromSeed(keys.relay), nil
}

// startTurn has the TURN server ready for use.
func (e *endpoint) startTurn(ctx context.Context) {
	if e.turn != nil {
		go e.turn.run(ctx)
		if e.hide {
			e.turn.begin()
		}
	}
}

// relayAfter is how long the direct way has before a relay is tried too.
const relayAfter = 3 * time.Second

func sleep(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// targets are the addresses the other side may be at.
type targets struct {
	mu   sync.Mutex
	addr map[string]*target
}

type target struct {
	addr *net.UDPAddr
	left int // packets still to send; -1: no end
	last time.Time
}

const (
	maxTargets   = 48
	targetsPerIP = 3               // nobody can have us send much to one computer
	punchesEach  = 40              // to one address, then
	punchesAgain = 2 * time.Minute // none for this long
)

func newTargets() *targets { return &targets{addr: map[string]*target{}} }

func (t *targets) add(a *net.UDPAddr, forever bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	g := t.addr[a.String()]
	if g == nil {
		same := 0
		for k, o := range t.addr {
			if o.left == 0 && time.Since(o.last) > punchesAgain {
				delete(t.addr, k)
			} else if o.addr.IP.Equal(a.IP) {
				same++
			}
		}
		if !forever && (same >= targetsPerIP || len(t.addr) >= maxTargets) {
			return
		}
		g = &target{addr: a, left: punchesEach}
		t.addr[a.String()] = g
	} else if g.left == 0 && time.Since(g.last) > punchesAgain {
		g.left = punchesEach
	}
	if forever {
		g.left = -1
	}
}

// next returns where to send this time.
func (t *targets) next() (out []*net.UDPAddr) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, g := range t.addr {
		if g.left == 0 {
			continue
		}
		if g.left > 0 {
			g.left--
		}
		g.last = time.Now()
		out = append(out, g.addr)
	}
	return out
}

// Host runs the room of a key from NewRoom until ctx ends. serve takes the
// guests' connections to the room's server; their RemoteAddr has the guest's
// address on the internet (or the local network).
func Host(ctx context.Context, key *ecdh.PrivateKey, serve func(net.Conn), c Config) error {
	if len(c.Info) > maxInfo {
		return errors.New("the room's description is too long")
	}
	port := c.Port
	if port == 0 {
		port = LANPort
	}
	public := key.PublicKey().Bytes()
	relay, err := relayKey(codeOf(public))
	if err != nil {
		return err
	}
	e, err := c.open(codeOf(public), port, relay)
	if err != nil {
		return err
	}
	defer e.close()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return err
	}
	t, err := newTunnel(e, key, hostIP)
	if err != nil {
		return err
	}
	defer t.close()
	h := &host{slow: newSlowness(&c), c: &c, e: e, t: t, key: public, secret: secret, next: firstGuest, guests: map[string]*guest{}}
	server, err := t.net.listenTCP(netip.AddrPortFrom(hostIP, serverPort))
	if err != nil {
		return err
	}
	pulse, err := t.net.listenUDP(netip.AddrPortFrom(hostIP, pulsePort))
	if err != nil {
		return err
	}
	h.pulse = pulse
	conn, err := t.net.listenUDP(netip.AddrPortFrom(hostIP, matchPort))
	if err != nil {
		return err
	}
	defer conn.Close()
	matches := &matches{h: h, conn: conn, local: c.Match, rate: map[int]*matchUse{}}
	go matches.run()
	if c.Match != nil {
		c.Match.join(hostNumber, e.keys.masks, func(_ int, p []byte) { matches.pass(hostNumber, p) })
		defer c.Match.leave()
	}
	defer h.goodbye()
	go h.serve(server, serve)
	go h.listen()
	e.onHello = h.hello
	go e.run()
	if e.relay != nil {
		go e.relay.run(ctx)
		if c.Hide {
			// Until a guest asks for it, it is only needed without a TURN
			// server.
			go func() {
				for !e.turn.down() && sleep(ctx, 250*time.Millisecond) {
				}
				if ctx.Err() == nil {
					e.relay.begin()
				}
			}()
		}
	}
	e.startTurn(ctx)

	guests := newTargets()
	var mapped atomic.Pointer[netip.AddrPort]
	if c.MapPort != nil && !c.Hide {
		if a, ok := e.conn.LocalAddr().(*net.UDPAddr); ok {
			go func() {
				p, release, err := c.MapPort(ctx, a.Port)
				if err != nil {
					return
				}
				mapped.Store(&p)
				e.open.Store(true)
				<-ctx.Done()
				release()
			}()
		}
	}
	if c.Relays == nil || len(c.Relays) > 0 {
		go hostMeet(ctx, e, &c, key, guests, func() (a netip.AddrPort) {
			if p := mapped.Load(); p != nil {
				a = *p
			}
			return a
		})
	}
	for sleep(ctx, punchEvery) {
		h.tick()
		for _, a := range guests.next() {
			e.sendHello(hello{T: "p"}, a)
		}
	}
	return nil
}

// host is the host's side of a room.
type host struct {
	c      *Config
	e      *endpoint
	t      *tunnel
	key    []byte
	secret []byte // of the cookies
	pulse  net.PacketConn
	slow   *slowness

	mu     sync.Mutex
	guests map[string]*guest // by WireGuard key
	next   int               // the number of the next guest
}

type guest struct {
	key   []byte
	n     int // its address is guestIP(n)
	ip    net.IP
	seen  *net.UDPAddr // on the internet, if it is connected directly
	began time.Time
	heard time.Time
	up    bool
	at    net.Addr // where its pulse comes from
	conns map[*guestConn]bool
}

// cookie shows that who has it gets the packets sent to this address.
func (h *host) cookie(m heardHello) []byte {
	mac := hmac.New(sha256.New, h.secret)
	mac.Write(m.Key)
	mac.Write([]byte(m.from.String()))
	return mac.Sum(nil)[:16]
}

// room makes room for one more guest from an address; h.mu is held. Who has
// not connected yet gives way, the first to come first.
func (h *host) room(ip net.IP) bool {
	most := maxPerIP
	if ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() {
		most = maxGuests
	}
	same := 0
	var all, here *guest // the ones to give way
	older := func(a, b *guest) bool { return b == nil || a.began.Before(b.began) }
	for _, g := range h.guests {
		if g.ip.Equal(ip) {
			same++
			if !g.up && older(g, here) {
				here = g
			}
		}
		if !g.up && older(g, all) {
			all = g
		}
	}
	var out *guest
	switch {
	case same >= most:
		out = here
	case len(h.guests) >= maxGuests:
		out = all
	default:
		return true
	}
	if out == nil {
		return false
	}
	h.drop(out)
	return true
}

// number is the next guest's. A guest never has the address of one that
// left not long ago: what is still on its way to that one is not for them.
func (h *host) number() int {
	taken := map[int]bool{}
	for _, g := range h.guests {
		taken[g.n] = true
	}
	for {
		n := h.next
		if h.next++; h.next > lastGuest {
			h.next = firstGuest
		}
		if !taken[n] {
			return n
		}
	}
}

// hello lets a guest in who has the code.
func (h *host) hello(m heardHello) {
	if m.T != "h1" || len(m.Key) != 32 {
		return
	}
	cookie := h.cookie(m)
	if !hmac.Equal(m.C, cookie) {
		h.e.sendHello(hello{T: "h0", To: m.Key, C: cookie}, m.from)
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	g := h.guests[string(m.Key)]
	if g == nil {
		if !h.room(m.from.IP) {
			return
		}
		g = &guest{key: m.Key, n: h.number(), ip: m.from.IP, began: time.Now(), heard: time.Now(), conns: map[*guestConn]bool{}}
		if h.t.add(g.key, guestIP(g.n), m.from, false) != nil {
			return
		}
		h.guests[string(m.Key)] = g
	}
	if !isRelayed(m.from) {
		g.seen = m.from
	}
	h.e.sendHello(hello{T: "h2", Key: h.key, To: g.key, IP: g.n, Info: h.c.Info}, m.from)
}

// has tells whether a guest is in the room.
func (h *host) has(n int) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, g := range h.guests {
		if g.n == n && g.up {
			return true
		}
	}
	return false
}

func (h *host) count() (n int) {
	for _, g := range h.guests {
		if g.up {
			n++
		}
	}
	return n
}

// drop takes a guest out; h.mu is held.
func (h *host) drop(g *guest) {
	delete(h.guests, string(g.key))
	h.t.remove(g.key)
	for c := range g.conns {
		// Its deadline wakes who reads from it.
		_ = c.Conn.SetDeadline(time.Unix(1, 0))
		_ = c.Conn.Close()
	}
	h.slow.set(g.n, "")
	if g.up {
		g.up = false
		h.c.event(Event{Event: "left", Guests: h.count()})
	}
}

// tick drops the guests that fell silent.
func (h *host) tick() {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, g := range h.guests {
		if time.Since(g.heard) > silence {
			h.drop(g)
		}
	}
}

// listen hears the guests' signs of life.
func (h *host) listen() {
	buf := make([]byte, 64)
	for {
		n, from, err := h.pulse.ReadFrom(buf)
		if err != nil {
			return
		}
		a, err := netip.ParseAddrPort(from.String())
		if err != nil {
			continue
		}
		h.mu.Lock()
		for _, g := range h.guests {
			if guestIP(g.n) != a.Addr() {
				continue
			}
			if string(buf[:n]) == pulseBye {
				h.drop(g)
				break
			}
			g.heard, g.at = time.Now(), from
			answer := pulseHere
			if theirs, ok := strings.CutPrefix(string(buf[:n]), pulseSlow); !ok {
				h.slow.set(g.n, "")
			} else if mine, known := h.e.fault(); known {
				h.slow.set(g.n, blame(mine, theirs))
				answer = pulseSlow + mine
			}
			_, _ = h.pulse.WriteTo([]byte(answer), from)
			if !g.up {
				g.up = true
				h.c.event(Event{Event: "guest", Guests: h.count()})
			}
			break
		}
		h.mu.Unlock()
	}
}

func (h *host) goodbye() {
	h.mu.Lock()
	for _, g := range h.guests {
		if g.up {
			for range 2 {
				_, _ = h.pulse.WriteTo([]byte(pulseBye), g.at)
			}
		}
	}
	h.mu.Unlock()
	time.Sleep(50 * time.Millisecond) // it goes out in the background
	_ = h.pulse.Close()
}

// guestConn is a guest's connection to the room's server.
type guestConn struct {
	net.Conn
	h      *host
	g      *guest
	remote net.Addr
}

func (c *guestConn) RemoteAddr() net.Addr { return c.remote }

func (c *guestConn) Close() error {
	c.h.mu.Lock()
	delete(c.g.conns, c)
	c.h.mu.Unlock()
	return c.Conn.Close()
}

func (c *guestConn) CloseWrite() error {
	if w, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return w.CloseWrite()
	}
	return errors.New("one direction of the connection cannot be closed")
}

// serve takes the guests' connections.
func (h *host) serve(l net.Listener, to func(net.Conn)) {
	for {
		c, err := l.Accept()
		if err != nil {
			return
		}
		// A connection that has ended already has no address.
		a, _ := c.RemoteAddr().(*net.TCPAddr)
		var conn *guestConn
		if a != nil {
			h.mu.Lock()
			for _, g := range h.guests {
				if ip := guestIP(g.n); a.IP.Equal(ip.AsSlice()) && len(g.conns) < maxOpen {
					conn = &guestConn{c, h, g, &net.TCPAddr{IP: g.ip, Port: a.Port}}
					g.conns[conn] = true
				}
			}
			h.mu.Unlock()
		}
		if conn == nil {
			_ = c.Close()
			continue
		}
		go to(conn)
	}
}

// ErrClosed ends Join when the host closed the room.
var ErrClosed = errors.New("the host closed the room")

// Join connects to the host of a room and opens a port on this computer
// through which its server answers, until ctx ends or the host closes the
// room. When the host just falls silent, it goes on looking for it.
func Join(ctx context.Context, codeText string, c Config) error {
	code, addr, err := ParseCode(codeText)
	if err != nil {
		return err
	}
	e, err := c.open(code, 0, nil)
	if err != nil {
		return err
	}
	defer e.close()
	if e.turn != nil && c.Turn == "" {
		e.turn.offers = true // a community's room goes by its own account
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	hosts := newTargets()
	if addr != "" {
		if _, _, err := net.SplitHostPort(addr); err != nil {
			addr = fmt.Sprintf("%s:%d", addr, LANPort)
		}
		a, err := net.ResolveUDPAddr("udp4", addr)
		if err != nil {
			return err
		}
		hosts.add(a, true)
	}
	hellos := make(chan heardHello, 16)
	var players atomic.Pointer[mesh]
	slow := newSlowness(&c)
	e.onHello = func(h heardHello) {
		if h.T == "g1" || h.T == "g2" {
			if x := players.Load(); x != nil {
				x.hello(h)
			}
			return
		}
		select {
		case hellos <- h:
		default:
		}
	}
	go e.run()

	var current atomic.Pointer[tunnel]
	var settled atomic.Bool // the link goes the best way, or that is no longer sought
	var slowWay atomic.Bool // the direct way is slow enough that a relay may be quicker
	var since atomic.Int64  // when the host was not linked to
	since.Store(time.Now().UnixNano())
	sought := func() time.Duration { return time.Since(time.Unix(0, since.Load())) }
	best := wayDirect
	if c.Hide {
		best = wayYggdrasil
		if e.turn != nil {
			best = wayTurn
		}
	}
	// Yggdrasil is the last choice: what has another way a moment later does
	// not take it.
	lastChoice := func() (wait time.Duration) {
		if !c.Hide {
			wait = relayAfter
		}
		if !e.turn.down() {
			wait += turnPatience
		}
		return wait
	}
	e.startTurn(ctx)
	if e.relay != nil {
		go e.relay.run(ctx)
		key, err := relayKey(code)
		if err != nil {
			return err
		}
		go func() {
			// The host's address there is known.
			for sleep(ctx, 100*time.Millisecond) {
				wait := lastChoice()
				if !c.Hide {
					wait += 5 * time.Second
				}
				if current.Load() == nil && sought() > wait {
					break
				}
			}
			if ctx.Err() == nil {
				e.relay.begin()
			}
		}()
		go func() {
			select {
			case <-e.relay.start:
				hosts.add(e.relay.address(key.Public().(ed25519.PublicKey)), true)
			case <-ctx.Done():
			}
		}()
	}
	if c.Relays == nil || len(c.Relays) > 0 {
		go guestMeet(ctx, e, &c, code, hosts, func() seeking {
			up := current.Load() != nil
			return seeking{
				on:        !up || !settled.Load(),
				turn:      e.turn != nil && !c.Hide && (!up && sought() > relayAfter || slowWay.Load()),
				yggdrasil: e.relay != nil && !up && sought() > lastChoice(),
			}
		})
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	defer listener.Close()
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			t := current.Load()
			if t == nil {
				_ = conn.Close()
				continue
			}
			go func() {
				head, ok := firstRequest(conn)
				if !ok {
					_ = conn.Close()
					return
				}
				ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
				defer cancel()
				to, err := t.net.dialTCP(ctx, netip.AddrPortFrom(hostIP, serverPort))
				if err != nil {
					_ = conn.Close()
					return
				}
				if _, err := to.Write(head); err != nil {
					_ = conn.Close()
					_ = to.Close()
					return
				}
				carry(conn, to)
			}()
		}
	}()
	for ctx.Err() == nil {
		l, err := guestConnect(ctx, e, &c, slow, code, hosts, hellos)
		if err != nil {
			return err
		}
		if l == nil {
			return nil
		}
		ready := Event{Event: "ready", Address: listener.Addr().String(), Info: l.info}
		linked, unlink := context.WithCancel(ctx)
		if c.Match != nil {
			x, err := matchLink(linked, &c, e, slow, l)
			if err != nil {
				unlink()
				return err
			}
			players.Store(x)
			ready.Match = c.Match.Server()
		}
		current.Store(l.t)
		c.event(ready)
		var upgrade sync.WaitGroup
		c.event(wayEvent(l.at))
		settled.Store(false)
		slowWay.Store(false)
		upgrade.Add(1)
		go func() {
			defer upgrade.Done()
			l.tune(linked, e, best, hosts, hellos, tuning{
				moved:   func() { c.event(wayEvent(l.at)) },
				settled: func() { settled.Store(true) },
				slow:    func(slow bool) { slowWay.Store(slow && !c.Hide) },
			})
		}()
		select {
		case <-l.gone:
		case <-ctx.Done():
			close(l.stop)
			<-l.gone
			unlink()
			upgrade.Wait()
			l.t.close()
			return nil
		}
		unlink()
		upgrade.Wait()
		players.Store(nil)
		if c.Match != nil {
			c.Match.leave()
		}
		since.Store(time.Now().UnixNano())
		settled.Store(false)
		current.Store(nil)
		slow.none()
		l.t.close()
		if l.over.Load() {
			return ErrClosed
		}
		if !isRelayed(l.at) {
			hosts.add(l.at, false) // where it was, it may be again
		}
		c.event(Event{Event: "lost"})
	}
	return nil
}

// firstRequest reads the head of the first HTTP request of a connection to
// a guest's port. A web browser's is refused: the port is for the game, and
// what the browser keeps for this computer is not for the room's host.
func firstRequest(c net.Conn) (head []byte, ok bool) {
	_ = c.SetReadDeadline(time.Now().Add(10 * time.Second))
	defer c.SetReadDeadline(time.Time{})
	buf := make([]byte, 4096)
	for len(head) < 32<<10 {
		n, err := c.Read(buf)
		head = append(head, buf[:n]...)
		if i := bytes.Index(head, []byte("\r\n\r\n")); i >= 0 {
			h := bytes.ToLower(head[:i])
			return head, !bytes.Contains(h, []byte("\r\nsec-fetch-")) && !bytes.Contains(h, []byte("\r\ncookie:"))
		}
		if err != nil {
			break
		}
	}
	return nil, false
}

// link is a guest's connection.
type link struct {
	t    *tunnel
	key  []byte // the guest's, and
	to   []byte // the host's
	at   *net.UDPAddr
	n    int // the guest's number in the room
	info json.RawMessage
	stop chan struct{} // closing it says goodbye
	gone <-chan struct{}
	over atomic.Bool // the host said goodbye
}

// guestConnect says hello to the host's addresses until it answers.
func guestConnect(ctx context.Context, e *endpoint, c *Config, slow *slowness, code string, hosts *targets, hellos <-chan heardHello) (*link, error) {
	tick := time.NewTicker(punchEvery)
	defer tick.Stop()
	var lan []*net.UDPAddr
	if !c.NoLAN {
		lan = lanAddresses()
	}
	for {
		key, err := newKey()
		if err != nil {
			return nil, err
		}
		pub := key.PublicKey().Bytes()
		h1 := hello{T: "h1", Key: pub}
		var h2 *heardHello
		for n := 0; h2 == nil; {
			select {
			case <-ctx.Done():
				return nil, nil
			case <-tick.C:
				for _, a := range hosts.next() {
					e.sendHello(h1, a)
				}
				if n%3 == 0 {
					for _, a := range lan {
						e.sendHello(h1, a)
					}
				}
				n++
			case m := <-hellos:
				switch {
				case m.T == "p":
					// Only who has the code sends this: the host's router let it
					// out from here, which may not be the address it announced.
					hosts.add(m.from, false)
					e.sendHello(h1, m.from)
				case m.T == "h0" && bytes.Equal(m.To, pub) && len(m.C) <= 32:
					e.sendHello(hello{T: "h1", Key: pub, C: m.C}, m.from)
				case m.T == "h2" && bytes.Equal(m.To, pub) && codeOf(m.Key) == code && m.IP >= firstGuest && m.IP <= lastGuest:
					h2 = &m
				}
			}
		}
		l, err := newLink(ctx, e, slow, key, h2)
		if l != nil || err != nil {
			return l, err
		}
	}
}

// wayEvent tells how a guest is connected.
func wayEvent(at *net.UDPAddr) Event {
	switch way(at) {
	case wayTurn:
		return Event{Event: "relayed", By: "turn"}
	case wayYggdrasil:
		return Event{Event: "relayed", By: "yggdrasil"}
	}
	return Event{Event: "direct"}
}

// tuning is what tune tells.
type tuning struct {
	moved   func()          // the link goes another way
	settled func()          // no more ways are looked for
	slow    func(slow bool) // the direct way is slow: a relay may be quicker
}

// tune keeps the link on the way to the host with the shortest round trip
// (probe.go): for a while (directFor) it looks for more ways, those that
// are better kinds than best first, and as long as the link lasts it
// measures the ways that work.
func (l *link) tune(ctx context.Context, e *endpoint, best int, hosts *targets, hellos <-chan heardHello, how tuning) {
	look, done := context.WithTimeout(ctx, directFor)
	defer done()
	tick := time.NewTicker(punchEvery)
	defer tick.Stop()
	works := wayList{}
	works.add(l.at)
	began, probed := time.Now(), time.Time{}
	looking := true
	stop := func() {
		if looking {
			looking = false
			how.settled()
		}
	}
	defer stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			if looking && look.Err() != nil {
				stop()
			}
			if looking {
				for _, a := range hosts.next() {
					if works[a.String()] == nil {
						e.sendHello(hello{T: "h1", Key: l.key}, a)
					}
				}
			}
			// Close enough, by the best kind of way: nothing to look for.
			if d, ok := e.roundTrip(l.at, probeFresh); ok && looking && way(l.at) <= best && d <= relayWorth {
				stop()
			}
			every := probeEvery
			if !looking || time.Since(began) > directFor {
				every = probeLater
			}
			if time.Since(probed) < every {
				continue
			}
			probed = time.Now()
			if a, faster := e.fastest(l.at, works.list()); a.String() != l.at.String() {
				l.at = a
				l.t.aim(l.to, a, faster)
				how.moved()
			}
			for _, a := range works.list() {
				e.probe(a)
			}
			if d, ok := e.roundTrip(l.at, probeFresh); ok {
				how.slow(way(l.at) == wayDirect && d > relayWorth)
			}
		case m := <-hellos:
			if works[m.from.String()] != nil {
				continue
			}
			switch {
			case m.T == "p":
				hosts.add(m.from, false)
				e.sendHello(hello{T: "h1", Key: l.key}, m.from)
			case m.T == "h0" && bytes.Equal(m.To, l.key) && len(m.C) <= 32:
				e.sendHello(hello{T: "h1", Key: l.key, C: m.C}, m.from)
			case m.T == "h2" && bytes.Equal(m.To, l.key) && bytes.Equal(m.Key, l.to) && m.IP == l.n:
				works.add(m.from) // its round trip decides
				e.probe(m.from)
			}
		}
	}
}

// newLink joins the host's WireGuard network; nil when the host does not
// answer in it.
func newLink(ctx context.Context, e *endpoint, slow *slowness, key *ecdh.PrivateKey, h2 *heardHello) (*link, error) {
	t, err := newTunnel(e, key, guestIP(h2.IP))
	if err != nil {
		return nil, err
	}
	if err := t.add(h2.Key, hostIP, h2.from, true); err != nil {
		t.close()
		return nil, nil
	}
	up := make(chan struct{})
	l := &link{t: t, key: key.PublicKey().Bytes(), to: h2.Key, at: h2.from, n: h2.IP, info: h2.Info, stop: make(chan struct{})}
	x := &linkSlow{e: e, s: slow, l: l}
	if l.gone, err = t.pulse(l.stop, x.say, x.hear, func() { close(up) }, func() { l.over.Store(true) }); err != nil {
		t.close()
		return nil, err
	}
	select {
	case <-up:
		return l, nil
	case <-l.gone:
	case <-ctx.Done():
		close(l.stop)
	}
	t.close()
	return nil, nil
}

// lanAddresses are where a host on this computer or its networks would be.
func lanAddresses() (out []*net.UDPAddr) {
	for _, ip := range []net.IP{net.IPv4(127, 0, 0, 1), net.IPv4bcast} {
		out = append(out, &net.UDPAddr{IP: ip, Port: LANPort})
	}
	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		n, ok := a.(*net.IPNet)
		if !ok || n.IP.IsLoopback() || n.IP.To4() == nil || len(out) >= 16 {
			continue
		}
		ip, mask := n.IP.To4(), net.IP(n.Mask).To4()
		if ones, _ := n.Mask.Size(); mask == nil || ones > 30 {
			continue
		}
		b := make(net.IP, 4)
		for i := range b {
			b[i] = ip[i] | ^mask[i]
		}
		out = append(out, &net.UDPAddr{IP: b, Port: LANPort})
	}
	return out
}
