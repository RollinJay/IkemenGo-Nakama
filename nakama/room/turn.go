package room

import (
	"context"
	"crypto/hmac"
	"crypto/md5"
	"crypto/rand"
	"crypto/sha1"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// A TURN server (RFC 8656) lends a computer an address on the internet:
// what is sent there comes to that computer, and what the computer sends
// by the server comes from there. So the others in a room can reach a
// player who hides, or whose router is strict, and never see where the
// player is. The server sees sealed packets only.
//
// The rooms use Cloudflare's, which has one near almost everybody, so that
// the detour is short; and it carries the packets over UDP, so that a lost
// one holds up nothing. A computer needs a password for it, which it gets
// from a small service of our own (nakama/room/cloudflare), where the key
// is that Cloudflare gave us. When there is no such service, or it or
// Cloudflare does not answer, the rooms use Yggdrasil (yggdrasil.go).

// defaultTurn is where the passwords come from; "": the rooms have no TURN.
// It is the address of the service that nakama/room/cloudflare sets up, on
// this fork's Cloudflare account, which stops before it would cost anything.
// Who gives out programs of their own sets up a service of their own and
// puts its address here (or starts nakama-room with -turn).
var defaultTurn = "https://nakama-room-turn.rollinjay821.workers.dev/"

// A community may have a service and a Cloudflare account of its own
// (cloudflare/README.md, and SetUpRelay). Its rooms' hosts then get a
// password for each guest there, and send it to the guest, sealed: the
// rooms then use the community's account. A guest uses such a password with
// Cloudflare's server only, which the host does not run, and still asks
// nobody but Cloudflare; Cloudflare tells the owner of an account how much
// each password was used, and at which of its places, but not by whom.

// cloudflareTurn is the server that a password from a room's host is for.
var cloudflareTurn = "turn.cloudflare.com:3478"

// errTurnFull: the service has given all the passwords that it may.
var errTurnFull = errors.New("no passwords now")

const (
	turnOfferWait = 3 * time.Second // that a guest waits for the host's password
	turnPatience  = 6 * time.Second // before Yggdrasil is tried too
	turnAlive     = 20 * time.Second
	turnLife      = 10 * time.Minute // of the address, and of a channel
	turnRebind    = 4 * time.Minute  // permissions end after 5
	turnIdle      = time.Minute      // who is not sent to for this long is forgotten
	turnPeers     = 512
)

// turnPass is what a computer needs to use the server.
type turnPass struct {
	server, user, word string
}

// turnClient is this program's use of the TURN server.
type turnClient struct {
	url   string
	dial  func(ctx context.Context, server string) (net.Conn, error)
	take  func(pkt []byte, from *net.UDPAddr) // from where others sent it
	start chan struct{}
	once  sync.Once
	now   atomic.Pointer[turnSession]
	fails atomic.Int32

	shares  bool // a host that gets passwords for its guests
	offers  bool // a guest that takes them
	offered atomic.Pointer[turnPass]
	heard   chan struct{} // closed when one is offered
	heardIt sync.Once
	full    func() // the service has given all the passwords that it may
}

func newTurn(url string, dial func(context.Context, string) (net.Conn, error), take func([]byte, *net.UDPAddr)) *turnClient {
	if dial == nil {
		dial = func(ctx context.Context, server string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "udp4", server)
		}
	}
	return &turnClient{url: url, dial: dial, take: take, start: make(chan struct{}), heard: make(chan struct{})}
}

// offer has a guest use a password that the host got for it.
func (x *turnClient) offer(user, word string) {
	if x == nil || !x.offers || user == "" || len(user) > 508 || len(word) > 508 {
		return
	}
	if p := x.offered.Load(); p == nil || p.user != user {
		x.offered.Store(&turnPass{cloudflareTurn, user, word})
	}
	x.settle()
}

// settle: the host gives no password, or has given one.
func (x *turnClient) settle() {
	if x != nil {
		x.heardIt.Do(func() { close(x.heard) })
	}
}

// begin has it get an address.
func (x *turnClient) begin() {
	if x != nil {
		x.once.Do(func() { close(x.start) })
	}
}

// address is the one that the server lends us, nil when there is none.
func (x *turnClient) address() *net.UDPAddr {
	if x == nil {
		return nil
	}
	if s := x.now.Load(); s != nil {
		return s.at
	}
	return nil
}

// down tells whether there is no such server, or it did not answer.
func (x *turnClient) down() bool {
	return x == nil || x.now.Load() == nil && x.fails.Load() > 0
}

func (x *turnClient) write(b []byte, to *net.UDPAddr) {
	if x == nil {
		return
	}
	if s := x.now.Load(); s != nil {
		s.write(b, to)
	}
}

func (x *turnClient) run(ctx context.Context) {
	select {
	case <-ctx.Done():
		return
	case <-x.start:
	}
	if x.offers {
		select {
		case <-ctx.Done():
		case <-x.heard:
		case <-time.After(turnOfferWait):
		}
	}
	for ctx.Err() == nil {
		s, err := x.open(ctx)
		if err != nil {
			sleep(ctx, min(5*time.Second<<min(x.fails.Add(1)-1, 10), 2*time.Minute))
			continue
		}
		x.fails.Store(0)
		x.now.Store(s)
		s.live(ctx)
		x.now.Store(nil)
	}
}

func (x *turnClient) open(ctx context.Context) (*turnSession, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	offered := x.offered.Load()
	var pass turnPass
	var err error
	if offered != nil {
		pass = *offered
	} else if pass, err = turnPassFrom(ctx, x.url); err != nil {
		if errors.Is(err, errTurnFull) && x.full != nil {
			x.full()
		}
		return nil, err
	}
	conn, err := x.dial(ctx, pass.server)
	if err != nil {
		return nil, err
	}
	s := &turnSession{conn: conn, pass: pass, take: x.take, done: make(chan struct{}),
		asked: map[[12]byte]chan turnMessage{}, peers: map[string]*turnPeer{}, channels: map[uint16]*turnPeer{}}
	go s.read()
	// The server first tells what the password is to be used with.
	m, err := s.ask(ctx, turnAllocate, turnAttr{turnTransport, []byte{17, 0, 0, 0}})
	if err == nil {
		if s.at = m.address(turnRelayed); s.at == nil {
			err = errors.New("no address")
		}
	}
	if err != nil {
		s.close()
		if offered != nil {
			x.offered.CompareAndSwap(offered, nil) // ours, next time
		}
		return nil, err
	}
	return s, nil
}

// turnPassFrom gets a password from our service, in the form that Cloudflare
// gives it: a list of servers, as web browsers want it.
func turnPassFrom(ctx context.Context, from string) (p turnPass, err error) {
	u, err := url.Parse(from)
	if err != nil {
		return p, err
	}
	if ip := net.ParseIP(u.Hostname()); u.Scheme != "https" && (ip == nil || !ip.IsLoopback() && !ip.IsPrivate()) {
		return p, errors.New("not a safe address")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, from, nil)
	if err != nil {
		return p, err
	}
	req.Header.Set("User-Agent", "nakama-room")
	client := http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		return p, err
	}
	defer res.Body.Close()
	if res.StatusCode/100 != 2 {
		var why struct {
			Error string `json:"error"`
		}
		if res.StatusCode == http.StatusServiceUnavailable && json.NewDecoder(io.LimitReader(res.Body, 1024)).Decode(&why) == nil &&
			(why.Error == "this month's limit" || why.Error == "too many today") {
			return p, errTurnFull
		}
		return p, fmt.Errorf("status %d", res.StatusCode)
	}
	var list struct {
		Servers []struct {
			URLs       []string `json:"urls"`
			Username   string   `json:"username"`
			Credential string   `json:"credential"`
		} `json:"iceServers"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 16<<10)).Decode(&list); err != nil {
		return p, err
	}
	for _, s := range list.Servers {
		for _, u := range s.URLs {
			server, ok := strings.CutPrefix(u, "turn:")
			server, how, _ := strings.Cut(server, "?")
			if ok && (how == "" || how == "transport=udp") && s.Username != "" && len(s.Username) <= 508 {
				return turnPass{server, s.Username, s.Credential}, nil
			}
		}
	}
	return p, errors.New("no server")
}

// What a computer and the server say to each other.
const (
	turnAllocate = 0x003
	turnRefresh  = 0x004
	turnBind     = 0x009
	turnDataInd  = 0x017 // an indication: 0x007 | 0x010
	turnSuccess  = 0x100

	turnUser      = 0x0006
	turnIntegrity = 0x0008
	turnError     = 0x0009
	turnChannel   = 0x000C
	turnLifetime  = 0x000D
	turnPeerAddr  = 0x0012
	turnData      = 0x0013
	turnRealm     = 0x0014
	turnNonce     = 0x0015
	turnRelayed   = 0x0016
	turnTransport = 0x0019

	turnFirstChannel = 0x4000
)

type turnAttr struct {
	kind uint16
	b    []byte
}

type turnMessage struct {
	kind  uint16
	attrs []turnAttr
}

// turnMessageOf parses a message; its parts are pieces of pkt.
func turnMessageOf(pkt []byte) (m turnMessage, tx [12]byte, ok bool) {
	if len(pkt) < 20 || pkt[0] >= 0x40 || binary.BigEndian.Uint32(pkt[4:]) != stunCookie || int(binary.BigEndian.Uint16(pkt[2:])) != len(pkt)-20 {
		return m, tx, false
	}
	m.kind, tx = binary.BigEndian.Uint16(pkt), [12]byte(pkt[8:20])
	for b := pkt[20:]; len(b) >= 4; {
		kind, n := binary.BigEndian.Uint16(b), int(binary.BigEndian.Uint16(b[2:]))
		b = b[4:]
		if n > len(b) {
			return m, tx, false
		}
		m.attrs = append(m.attrs, turnAttr{kind, b[:n]})
		b = b[min(len(b), (n+3)&^3):]
	}
	return m, tx, true
}

func (m turnMessage) get(kind uint16) []byte {
	for _, a := range m.attrs {
		if a.kind == kind {
			return a.b
		}
	}
	return nil
}

func (m turnMessage) address(kind uint16) *net.UDPAddr {
	b := m.get(kind)
	if len(b) != 8 || b[1] != 1 { // IPv4
		return nil
	}
	ip := make(net.IP, 4)
	binary.BigEndian.PutUint32(ip, binary.BigEndian.Uint32(b[4:])^stunCookie)
	return &net.UDPAddr{IP: ip, Port: int(binary.BigEndian.Uint16(b[2:]) ^ stunCookie>>16)}
}

func (m turnMessage) failure() int {
	if b := m.get(turnError); len(b) >= 4 {
		return int(b[2]&7)*100 + int(b[3])
	}
	return 0
}

func turnAddress(a *net.UDPAddr) []byte {
	b := binary.BigEndian.AppendUint16([]byte{0, 1}, uint16(a.Port)^stunCookie>>16)
	return binary.BigEndian.AppendUint32(b, binary.BigEndian.Uint32(a.IP.To4())^stunCookie)
}

// turnPacket makes a message; with a key, it is signed with it.
func turnPacket(kind uint16, tx [12]byte, attrs []turnAttr, key []byte) []byte {
	b := binary.BigEndian.AppendUint32([]byte{byte(kind >> 8), byte(kind), 0, 0}, stunCookie)
	b = append(b, tx[:]...)
	add := func(a turnAttr) {
		b = binary.BigEndian.AppendUint16(b, a.kind)
		b = binary.BigEndian.AppendUint16(b, uint16(len(a.b)))
		b = append(b, a.b...)
		for len(b)%4 != 0 {
			b = append(b, 0)
		}
	}
	for _, a := range attrs {
		add(a)
	}
	size := len(b) - 20
	if key != nil {
		size += 24
	}
	binary.BigEndian.PutUint16(b[2:], uint16(size))
	if key != nil {
		mac := hmac.New(sha1.New, key)
		mac.Write(b)
		add(turnAttr{turnIntegrity, mac.Sum(nil)})
	}
	return b
}

func turnKey(user, realm, word string) []byte {
	sum := md5.Sum([]byte(user + ":" + realm + ":" + word)) // as the RFC has it
	return sum[:]
}

// turnSession is an address that the server lends us, for as long as it
// does.
type turnSession struct {
	conn net.Conn
	pass turnPass
	at   *net.UDPAddr
	take func([]byte, *net.UDPAddr)
	done chan struct{}
	once sync.Once

	mu           sync.Mutex
	realm, nonce string
	asked        map[[12]byte]chan turnMessage
	peers        map[string]*turnPeer
	channels     map[uint16]*turnPeer
	next         uint16 // channel
}

// turnPeer is somebody we send to: by a channel, which the server also
// takes as our permission for what comes from there.
type turnPeer struct {
	at      *net.UDPAddr
	channel uint16
	bound   time.Time
	tried   time.Time
	used    time.Time
}

func (s *turnSession) close() {
	s.once.Do(func() {
		close(s.done)
		_ = s.conn.Close()
	})
}

// live keeps the address until ctx ends, or the server no longer knows us.
func (s *turnSession) live(ctx context.Context) {
	defer s.close()
	tick := time.NewTicker(turnAlive)
	defer tick.Stop()
	for missed := 0; missed < 2; {
		select {
		case <-ctx.Done():
			// Give it back.
			ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
			defer cancel()
			_, _ = s.ask(ctx, turnRefresh, turnAttr{turnLifetime, make([]byte, 4)})
			return
		case <-s.done:
			return
		case <-tick.C:
		}
		// This also keeps our router from closing the way to the server.
		_, err := s.ask(ctx, turnRefresh, turnAttr{turnLifetime, binary.BigEndian.AppendUint32(nil, uint32(turnLife/time.Second))})
		var no turnRefusal
		switch {
		case err == nil:
			missed = 0
		case errors.As(err, &no):
			return
		default:
			missed++
		}
		s.mu.Lock()
		var again []*turnPeer
		for k, p := range s.peers {
			switch {
			case time.Since(p.used) < turnIdle:
				if !p.bound.IsZero() && time.Since(p.bound) > turnRebind {
					again = append(again, p)
				}
			case time.Since(p.used) > turnLife+6*time.Minute: // the channel is free again
				delete(s.peers, k)
				delete(s.channels, p.channel)
			}
		}
		s.mu.Unlock()
		for _, p := range again {
			go s.bind(p)
		}
	}
}

type turnRefusal int

func (r turnRefusal) Error() string { return fmt.Sprintf("refused: %d", int(r)) }

// ask sends a request until it is answered.
func (s *turnSession) ask(ctx context.Context, kind uint16, attrs ...turnAttr) (turnMessage, error) {
	wait, tries := 300*time.Millisecond, 0
	for renewed := 0; ctx.Err() == nil; {
		var tx [12]byte
		_, _ = rand.Read(tx[:])
		ch := make(chan turnMessage, 1)
		s.mu.Lock()
		all, key := attrs, []byte(nil)
		if s.nonce != "" {
			all = append(append([]turnAttr(nil), attrs...), turnAttr{turnUser, []byte(s.pass.user)}, turnAttr{turnRealm, []byte(s.realm)}, turnAttr{turnNonce, []byte(s.nonce)})
			key = turnKey(s.pass.user, s.realm, s.pass.word)
		}
		s.asked[tx] = ch
		s.mu.Unlock()
		forget := func() {
			s.mu.Lock()
			delete(s.asked, tx)
			s.mu.Unlock()
		}
		_, _ = s.conn.Write(turnPacket(kind, tx, all, key))
		t := time.NewTimer(wait)
		select {
		case m := <-ch:
			t.Stop()
			forget()
			if m.kind == kind|turnSuccess {
				return m, nil
			}
			why := m.failure()
			if nonce := m.get(turnNonce); (why == 401 || why == 438) && len(nonce) > 0 && renewed < 3 {
				renewed++
				s.mu.Lock()
				s.nonce = string(nonce)
				if realm := m.get(turnRealm); len(realm) > 0 {
					s.realm = string(realm)
				}
				s.mu.Unlock()
				continue
			}
			return m, turnRefusal(why)
		case <-t.C:
		case <-ctx.Done():
		case <-s.done:
			t.Stop()
			forget()
			return turnMessage{}, net.ErrClosed
		}
		t.Stop()
		forget()
		if tries++; tries == 5 {
			break
		}
		wait = min(2*wait, 1500*time.Millisecond)
	}
	return turnMessage{}, errors.New("no answer")
}

// write sends a packet to somebody, from the address that we are lent.
func (s *turnSession) write(b []byte, to *net.UDPAddr) {
	if to.IP.To4() == nil || len(b) > 60000 {
		return
	}
	key := to.String()
	s.mu.Lock()
	p := s.peers[key]
	if p == nil {
		if len(s.peers) >= turnPeers {
			s.mu.Unlock()
			return
		}
		for s.channels[turnFirstChannel+s.next] != nil {
			s.next = (s.next + 1) % 4096
		}
		p = &turnPeer{at: to, channel: turnFirstChannel + s.next}
		s.peers[key], s.channels[p.channel] = p, p
	}
	p.used = time.Now()
	bound := time.Since(p.bound) < turnRebind+50*time.Second
	ask := !bound && time.Since(p.tried) > 3*time.Second
	if ask {
		p.tried = time.Now()
	}
	s.mu.Unlock()
	if ask {
		go s.bind(p)
	}
	if !bound {
		return // as lost on the way: what matters is sent again
	}
	pkt := binary.BigEndian.AppendUint16(nil, p.channel)
	pkt = binary.BigEndian.AppendUint16(pkt, uint16(len(b)))
	_, _ = s.conn.Write(append(pkt, b...))
}

func (s *turnSession) bind(p *turnPeer) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := s.ask(ctx, turnBind, turnAttr{turnChannel, binary.BigEndian.AppendUint16(nil, p.channel)}.wide(), turnAttr{turnPeerAddr, turnAddress(p.at)}); err == nil {
		s.mu.Lock()
		p.bound = time.Now()
		s.mu.Unlock()
	}
}

// wide: a channel's number comes with two bytes of nothing.
func (a turnAttr) wide() turnAttr {
	a.b = append(a.b, 0, 0)
	return a
}

func (s *turnSession) read() {
	defer s.close()
	buf := make([]byte, 65536)
	for {
		n, err := s.conn.Read(buf)
		if err != nil {
			select {
			case <-s.done:
				return
			default:
			}
			if isClosed(err) {
				return
			}
			// Such as an earlier packet that found nobody.
			time.Sleep(5 * time.Millisecond)
			continue
		}
		pkt := buf[:n]
		if n >= 4 && pkt[0]&0xC0 == 0x40 {
			s.mu.Lock()
			p := s.channels[binary.BigEndian.Uint16(pkt)]
			s.mu.Unlock()
			if size := int(binary.BigEndian.Uint16(pkt[2:])); p != nil && size <= n-4 {
				s.take(pkt[4:4+size], p.at)
			}
			continue
		}
		m, tx, ok := turnMessageOf(pkt)
		if !ok {
			continue
		}
		if m.kind == turnDataInd {
			if from, b := m.address(turnPeerAddr), m.get(turnData); from != nil && b != nil {
				s.take(b, from)
			}
			continue
		}
		// Only the server knows the number of what we asked it.
		s.mu.Lock()
		ch := s.asked[tx]
		delete(s.asked, tx)
		s.mu.Unlock()
		if ch != nil {
			for i, a := range m.attrs {
				m.attrs[i].b = append([]byte(nil), a.b...)
			}
			ch <- m
		}
	}
}
