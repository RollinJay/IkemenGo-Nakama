package room

import (
	"bytes"
	"context"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net"
	"net/netip"
	"slices"
	"sync"
	"time"

	"golang.org/x/crypto/chacha20poly1305"
)

// How the players of a room learn each other's addresses: by notes, which
// the public relays of Nostr pass on (relay.go) and do not keep.
//
// Nobody else learns an address from them. A note is sealed with a key made
// from the room's code, so a relay sees noise of always the same length
// under a number that means nothing; and the addresses in it are sealed once
// more, to the one it is for, so that not even another guest can read a
// guest's. Like any web site, a relay sees the address that connects to it.
//
//	guest   its key for this visit
//	host    its key, which fits the code; sealed: its addresses
//	guest   its key; sealed: its addresses
//
// A host sends nothing until someone who has the code asks, and a guest
// hangs up once it is in the room.

// Open to anyone, for any application, and run by different people. The
// host's and the guests' programs need one in common.
var defaultRelays = []string{
	"wss://relay.damus.io",
	"wss://relay.primal.net",
	"wss://relay.snort.social",
	"wss://relay.nostr.net",
	"wss://offchain.pub",
	"wss://bucket.coracle.social",
	"wss://relay.ditto.pub",
}

const (
	meetAt       = 4 // relays at once
	meetLabel    = "nakama-room meet/1"
	meetPatience = 12 * time.Second // without any relay
	noteSize     = 512              // of every note, before it is sealed
	noteMost     = 4096             // of a note as it comes in
	noteAddrs    = 4
	noteEvery    = time.Second // the host answers a guest once in this
	noteBusy     = 8           // answers in the making
)

type note struct {
	Key []byte `json:"k"`
	To  []byte `json:"t,omitempty"` // from the host: the guest's key
	Box []byte `json:"b,omitempty"` // addresses
	// Turn: from a guest, that it has found no direct way, and wants to
	// come by the TURN server.
	Turn bool `json:"c,omitempty"`
	// Relay: from a guest, that it wants to meet at a node of Yggdrasil;
	// from the host, which one it is at.
	Relay string `json:"r,omitempty"`
	// Pass: from the host, a password for Cloudflare's TURN server, sealed
	// like the addresses (turn.go). It comes in a note of its own.
	Pass []byte `json:"p,omitempty"`
	// Shares: from the host, that a Pass follows.
	Shares bool `json:"s,omitempty"`
}

type meeting struct {
	relays     []string
	post, hear string // topics
	seal       cipher.AEAD
	key        *nostrKey
	got        func(note)
	joined     chan struct{} // a relay came up

	mu     sync.Mutex
	up     map[*relayConn]bool
	places map[string]*relayPlace
}

type relayPlace struct {
	busy  bool
	fails int
	again time.Time
}

func newMeeting(relays []string, keys *roomKeys, host bool, got func(note)) (*meeting, error) {
	seal, err := chacha20poly1305.NewX(keys.meet)
	if err != nil {
		return nil, err
	}
	key, err := newNostrKey()
	if err != nil {
		return nil, err
	}
	if relays == nil {
		relays = defaultRelays
	}
	m := &meeting{
		relays: slices.Clone(relays), post: keys.guest, hear: keys.host, seal: seal, key: key, got: got,
		joined: make(chan struct{}, 1), up: map[*relayConn]bool{}, places: map[string]*relayPlace{},
	}
	if host {
		m.post, m.hear = m.hear, m.post
	}
	// Each room goes through the relays in an order of its own, the same for
	// all its players.
	order := func(url string) []byte {
		sum := sha256.Sum256([]byte(keys.host + url))
		return sum[:]
	}
	slices.SortFunc(m.relays, func(a, b string) int { return bytes.Compare(order(a), order(b)) })
	for _, url := range m.relays {
		m.places[url] = &relayPlace{}
	}
	return m, nil
}

// run keeps up the connections to the relays until ctx ends.
func (m *meeting) run(ctx context.Context) {
	var wg sync.WaitGroup
	for range min(meetAt, len(m.relays)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for ctx.Err() == nil {
				url := m.free()
				if url == "" {
					sleep(ctx, time.Second)
					continue
				}
				began := time.Now()
				err := m.visit(ctx, url)
				m.leave(url, time.Since(began), err)
			}
		}()
	}
	wg.Wait()
}

func (m *meeting) free() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, url := range m.relays {
		if p := m.places[url]; !p.busy && time.Now().After(p.again) {
			p.busy = true
			return url
		}
	}
	return ""
}

func (m *meeting) leave(url string, stayed time.Duration, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p := m.places[url]
	p.busy = false
	if stayed > time.Minute {
		p.fails = 0
	}
	wait := min(5*time.Second<<min(p.fails, 10), 2*time.Minute)
	if errors.Is(err, errRefused) {
		wait = 10 * time.Minute
	}
	p.fails++
	p.again = time.Now().Add(wait)
}

func (m *meeting) visit(ctx context.Context, url string) error {
	var here *relayConn
	defer func() {
		m.mu.Lock()
		delete(m.up, here)
		m.mu.Unlock()
	}()
	return visitRelay(ctx, url, m.hear, func(r *relayConn) {
		here = r
		m.mu.Lock()
		m.up[r] = true
		m.mu.Unlock()
		select {
		case m.joined <- struct{}{}:
		default:
		}
	}, func(content string) {
		if n, ok := m.open(content); ok {
			m.got(n)
		}
	})
}

func (m *meeting) count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.up)
}

func (m *meeting) open(content string) (n note, ok bool) {
	if len(content) > noteMost {
		return n, false
	}
	b, err := base64.StdEncoding.DecodeString(content)
	if err != nil || len(b) < chacha20poly1305.NonceSizeX {
		return n, false
	}
	b, err = m.seal.Open(nil, b[:chacha20poly1305.NonceSizeX], b[chacha20poly1305.NonceSizeX:], []byte(meetLabel+m.hear))
	return n, err == nil && json.Unmarshal(b, &n) == nil
}

// send gives a note to all relays.
func (m *meeting) send(n note) {
	b, err := json.Marshal(n)
	if err != nil || len(b) > noteSize {
		return
	}
	b = append(b, bytes.Repeat([]byte(" "), noteSize-len(b))...)
	content := base64.StdEncoding.EncodeToString(sealed(m.seal, b, meetLabel+m.post))
	m.mu.Lock()
	var to []*relayConn
	for r := range m.up {
		to = append(to, r)
	}
	m.mu.Unlock()
	for _, r := range to {
		if e, err := m.key.event(m.post, content, r.now()); err == nil {
			r.send(1, []byte(e))
		}
	}
}

func sealed(a cipher.AEAD, b []byte, label string) []byte {
	nonce := make([]byte, a.NonceSize(), a.NonceSize()+len(b)+a.Overhead())
	_, _ = rand.Read(nonce)
	return a.Seal(nonce, nonce, b, []byte(label))
}

// addrBox seals addresses from a guest to the host, or back: only the two
// of them can make and open it.
func addrBox(mine *ecdh.PrivateKey, theirs *ecdh.PublicKey, guest, host []byte, toHost bool) (cipher.AEAD, string, error) {
	shared, err := mine.ECDH(theirs)
	if err != nil {
		return nil, "", err
	}
	label := meetLabel + " to guest"
	if toHost {
		label = meetLabel + " to host"
	}
	key, err := hkdf.Key(sha256.New, shared, slices.Concat(guest, host), label, 32)
	if err != nil {
		return nil, "", err
	}
	a, err := chacha20poly1305.NewX(key)
	return a, label, err
}

func sealAddrs(a cipher.AEAD, label string, places []string) []byte {
	b, _ := json.Marshal(append([]string{}, places[:min(len(places), noteAddrs)]...))
	return sealed(a, b, label)
}

func openAddrs(a cipher.AEAD, label string, b []byte) (places []string, ok bool) {
	if len(b) < a.NonceSize() {
		return nil, false
	}
	b, err := a.Open(nil, b[:a.NonceSize()], b[a.NonceSize():], []byte(label))
	var list []string
	if err != nil || json.Unmarshal(b, &list) != nil {
		return nil, false
	}
	return list[:min(len(list), noteAddrs)], true
}

func sealPass(a cipher.AEAD, label string, p turnPass) []byte {
	b, _ := json.Marshal([]string{p.user, p.word})
	return sealed(a, b, label+" pass")
}

func openPass(a cipher.AEAD, label string, b []byte) (user, word string, ok bool) {
	if len(b) < a.NonceSize() {
		return "", "", false
	}
	b, err := a.Open(nil, b[:a.NonceSize()], b[a.NonceSize():], []byte(label+" pass"))
	var p []string
	if err != nil || json.Unmarshal(b, &p) != nil || len(p) != 2 {
		return "", "", false
	}
	return p[0], p[1], true
}

// usable tells whether packets may be sent to an address that another
// player named.
func (c *Config) usable(a *net.UDPAddr) bool {
	ip := a.IP.To4()
	if ip == nil || a.Port == 0 || ip.IsUnspecified() || ip.IsMulticast() || ip[0] >= 240 || ip[0] == 0 {
		return false
	}
	return c.Private || (a.Port >= 1024 && ip.IsGlobalUnicast() && !ip.IsPrivate() && !ip.IsLoopback())
}

// hostMeet answers the guests that look for the room.
func hostMeet(ctx context.Context, e *endpoint, c *Config, key *ecdh.PrivateKey, guests *targets, mapped func() netip.AddrPort) {
	public := key.PublicKey().Bytes()
	var mu sync.Mutex
	answered, busy := map[string]time.Time{}, 0
	passes := map[string]turnPass{} // that guests were given
	var m *meeting
	m, err := newMeeting(c.Relays, e.keys, true, func(n note) {
		guest, err := ecdh.X25519().NewPublicKey(n.Key)
		if err != nil {
			return
		}
		if n.Relay != "" && e.relay != nil {
			e.relay.begin()
		}
		if n.Turn {
			e.turn.begin()
		}
		if n.Box != nil {
			if box, label, err := addrBox(key, guest, n.Key, public, true); err == nil {
				places, _ := openAddrs(box, label, n.Box)
				for _, p := range places {
					for _, a := range e.ways(c, p, n.Turn) {
						guests.add(a, false)
					}
				}
			}
		}
		mu.Lock()
		defer mu.Unlock()
		for k, at := range answered {
			if time.Since(at) > noteEvery {
				delete(answered, k)
			}
		}
		if _, lately := answered[string(n.Key)]; lately || busy >= noteBusy || len(answered) >= maxGuests {
			return
		}
		answered[string(n.Key)] = time.Now()
		busy++
		go func() {
			defer func() { mu.Lock(); busy--; mu.Unlock() }()
			box, label, err := addrBox(key, guest, n.Key, public, false)
			if err != nil {
				return
			}
			answer := note{Key: public, To: n.Key, Shares: e.turn != nil && e.turn.shares}
			answer.Box = sealAddrs(box, label, e.places(ctx, mapped()))
			if e.relay != nil {
				answer.Relay = e.relay.where()
			}
			m.send(answer)
			if e.turn != nil && e.turn.shares {
				mu.Lock()
				p, ok := passes[string(n.Key)]
				mu.Unlock()
				if !ok {
					var err error
					if p, err = turnPassFrom(ctx, e.turn.url); err != nil || p.server != cloudflareTurn {
						return
					}
					mu.Lock()
					if len(passes) >= 4*maxGuests {
						clear(passes)
					}
					passes[string(n.Key)] = p
					mu.Unlock()
				}
				m.send(note{Key: public, To: n.Key, Pass: sealPass(box, label, p)})
			}
		}()
	})
	if err != nil {
		return
	}
	go m.run(ctx)
	said, last := "", time.Now()
	for sleep(ctx, 250*time.Millisecond) {
		state := said
		if m.count() > 0 {
			state, last = "found", time.Now()
		} else if time.Since(last) > meetPatience {
			state = "unfound"
			if e.relay != nil { // guests may come that way
				e.relay.begin()
			}
		}
		if state != said {
			said = state
			c.event(Event{Event: state})
		}
	}
}

// hostAddrs are where guests may find the host: the port its router opened,
// and where its packets come from.
func hostAddrs(seen *net.UDPAddr, mapped netip.AddrPort) (out []*net.UDPAddr) {
	if mapped.Port() != 0 {
		a := &net.UDPAddr{Port: int(mapped.Port())}
		if mapped.Addr().IsValid() {
			a.IP = mapped.Addr().AsSlice()
		} else if seen != nil {
			a.IP = seen.IP
		}
		if a.IP != nil {
			out = append(out, a)
		}
	}
	if seen != nil && (len(out) == 0 || out[0].String() != seen.String()) {
		out = append(out, seen)
	}
	return out
}

// seeking is how the host is being sought: at all; also by the TURN server;
// also by Yggdrasil.
type seeking struct{ on, turn, yggdrasil bool }

// guestMeet looks for the host while it is being sought.
func guestMeet(ctx context.Context, e *endpoint, c *Config, code string, hosts *targets, now func() seeking) {
	warned := false
	for ctx.Err() == nil {
		if !now().on {
			sleep(ctx, time.Second)
			continue
		}
		visit, hangUp := context.WithCancel(ctx)
		var wg sync.WaitGroup
		guestVisit(visit, e, c, code, hosts, now, &warned, &wg)
		hangUp()
		wg.Wait()
	}
}

func guestVisit(ctx context.Context, e *endpoint, c *Config, code string, hosts *targets, sought func() seeking, warned *bool, wg *sync.WaitGroup) {
	key, err := newKey()
	if err != nil {
		sleep(ctx, time.Second)
		return
	}
	public := key.PublicKey().Bytes()
	hostKey := make(chan *ecdh.PublicKey, 1)
	m, err := newMeeting(c.Relays, e.keys, false, func(n note) {
		if !bytes.Equal(n.To, public) || codeOf(n.Key) != code {
			return
		}
		host, err := ecdh.X25519().NewPublicKey(n.Key)
		if err != nil {
			return
		}
		box, label, err := addrBox(key, host, public, n.Key, false)
		if err != nil {
			return
		}
		if n.Pass != nil {
			if user, word, ok := openPass(box, label, n.Pass); ok {
				e.turn.offer(user, word)
			}
			return
		}
		places, ok := openAddrs(box, label, n.Box)
		if !ok {
			return // not the host's
		}
		if !n.Shares {
			e.turn.settle()
		}
		how := sought()
		for _, p := range places {
			for _, a := range e.ways(c, p, how.turn) {
				hosts.add(a, false)
			}
		}
		if n.Relay != "" && e.relay != nil {
			e.relay.goTo(n.Relay)
			if how.yggdrasil {
				e.relay.begin()
			}
		}
		select {
		case hostKey <- host:
		default:
		}
	})
	if err != nil {
		sleep(ctx, time.Second)
		return
	}
	wg.Add(1)
	go func() { defer wg.Done(); m.run(ctx) }()

	var host *ecdh.PublicKey
	began, last := time.Now(), time.Now()
	look := time.NewTicker(500 * time.Millisecond)
	defer look.Stop()
	var sent time.Time
	var before seeking
	lent := false
	for ctx.Err() == nil {
		how := sought()
		if !how.on {
			return
		}
		if how.turn {
			e.turn.begin()
		}
		now := how != before
		before = how
		if has := e.turn.address() != nil; has != lent {
			now, lent = true, has
		}
		select {
		case <-ctx.Done():
			return
		case h := <-hostKey:
			now = now || host == nil
			host = h
		case <-m.joined:
			now = true
		case <-look.C:
		}
		if m.count() > 0 {
			last = time.Now()
		} else {
			if !*warned && time.Since(last) > meetPatience {
				*warned = true
				c.event(Event{Event: "unfound"})
			}
			continue
		}
		every := 3 * time.Second
		if time.Since(began) > time.Minute {
			every = 8 * time.Second
		}
		if !now && time.Since(sent) < every {
			continue
		}
		sent = time.Now()
		n := note{Key: public}
		if host != nil {
			if places := e.places(ctx, netip.AddrPort{}); len(places) > 0 {
				if box, label, err := addrBox(key, host, public, host.Bytes(), true); err == nil {
					n.Box = sealAddrs(box, label, places)
				}
			}
		}
		n.Turn = how.turn
		if how.yggdrasil {
			n.Relay = "?"
		}
		m.send(n)
	}
}
