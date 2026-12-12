package room

import (
	"context"
	"crypto/cipher"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/crypto/chacha20poly1305"
)

// The room's UDP socket carries three kinds of packets, told apart by how
// they begin: WireGuard's (wireguard.go), STUN's (stun.go) and the hellos
// with which the host and a guest find each other and exchange their
// WireGuard keys:
//
//	0xC1 nonce[24] sealed     sealed with the code's key
//
// A guest sends h1 (its key) to every address the host may have. The host
// answers with h0, whose cookie shows that the guest is at the address it
// writes from; to an h1 with the cookie it answers h2 (the host's key and
// the guest's address in the network). The host sends "p" (punch) packets to the guests' addresses, so
// that its router lets their hellos in.
const (
	pktHello   = 0xC1
	helloHead  = 1 + chacha20poly1305.NonceSizeX
	helloLabel = "nakama-room/1"
	maxInfo    = 800
)

type hello struct {
	T    string          `json:"t"`
	Key  []byte          `json:"k,omitempty"`
	To   []byte          `json:"to,omitempty"` // h0, h2: the guest's key
	IP   int             `json:"n,omitempty"`  // h2: the guest's address (guestIP)
	C    []byte          `json:"c,omitempty"`  // h0, and h1 in answer: the cookie
	Info json.RawMessage `json:"i,omitempty"`  // h2: what the room is
	// Lent: it comes from an address that a TURN server lends.
	Lent bool `json:"l,omitempty"`
}

type heardHello struct {
	hello
	from *net.UDPAddr
}

type endpoint struct {
	conn    net.PacketConn
	seal    cipher.AEAD
	keys    *roomKeys
	stun    *stunClient
	relay   *yggdrasil  // nil: none
	turn    *turnClient // nil: none
	detours detours
	hide    bool        // nothing goes or comes but by the relay or the local network
	open    atomic.Bool // the router lets everything in
	faults  fault
	probes  probes
	wg      atomic.Pointer[wgBind]
	onHello func(heardHello)
	closed  chan struct{}
	once    sync.Once
}

func newEndpoint(conn net.PacketConn, keys *roomKeys) (*endpoint, error) {
	seal, err := chacha20poly1305.NewX(keys.hello)
	if err != nil {
		return nil, err
	}
	e := &endpoint{conn: conn, seal: seal, keys: keys, closed: make(chan struct{})}
	e.stun = newSTUN([]string{}, e.write)
	return e, nil
}

func (e *endpoint) close() {
	e.once.Do(func() {
		close(e.closed)
		_ = e.conn.Close()
	})
}

func (e *endpoint) write(b []byte, to *net.UDPAddr) error {
	if isYggdrasil(to) {
		if e.relay == nil {
			return nil
		}
		return e.relay.write(b, to)
	}
	if isRelayed(to) {
		d := e.detours.what(to)
		if d == nil {
			return nil
		}
		if d.ours {
			e.turn.write(b, d.at)
			return nil
		}
		to = d.at
	}
	if e.hide && !local(to.IP) {
		return nil
	}
	_, err := e.conn.WriteTo(b, to)
	return err
}

func (e *endpoint) sendHello(h hello, to *net.UDPAddr) {
	if way(to) == wayTurn {
		d := e.detours.what(to)
		h.Lent = d != nil && d.ours
	}
	b, err := json.Marshal(h)
	if err != nil {
		return
	}
	pkt := make([]byte, helloHead, helloHead+len(b)+16)
	pkt[0] = pktHello
	_, _ = rand.Read(pkt[1:])
	_ = e.write(e.seal.Seal(pkt, pkt[1:helloHead], b, []byte(helloLabel)), to)
}

// local tells whether an address is of the local network, or all of it: who
// is in it cannot learn this computer's address on the internet from it.
func local(ip net.IP) bool {
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.Equal(net.IPv4bcast)
}

// places are where this computer can be reached on the internet, for the
// others in the room to know.
func (e *endpoint) places(ctx context.Context, mapped netip.AddrPort) (out []string) {
	if !e.hide {
		for _, a := range hostAddrs(e.stun.address(ctx), mapped) {
			out = append(out, a.String())
		}
	}
	if a := e.turn.address(); a != nil {
		out = append(out, turnPrefix+a.String())
	}
	return out
}

// run reads the socket until the endpoint closes.
func (e *endpoint) run() {
	buf := make([]byte, 65536)
	for {
		n, addr, err := e.conn.ReadFrom(buf)
		if err != nil {
			select {
			case <-e.closed:
				return
			default:
			}
			if errors.Is(err, net.ErrClosed) {
				return
			}
			// Such as Windows telling that an earlier packet found nobody.
			time.Sleep(5 * time.Millisecond)
			continue
		}
		from, ok := addr.(*net.UDPAddr)
		if !ok || n < 2 {
			continue
		}
		if ip := from.IP.To4(); ip != nil {
			from = &net.UDPAddr{IP: ip, Port: from.Port}
		}
		if e.hide && !local(from.IP) || isRelayed(from) {
			continue
		}
		if a := e.detours.known(from, false); a != nil {
			from = a
		}
		e.take(buf[:n], from)
	}
}

// takeTurn takes a packet that came to our address at the TURN server. Of
// somebody new there it only takes a hello, which shows that they have the
// room's code.
func (e *endpoint) takeTurn(pkt []byte, from *net.UDPAddr) {
	a := e.detours.known(from, true)
	if a == nil {
		if len(pkt) < helloHead+16 || pkt[0] != pktHello {
			return
		}
		if _, err := e.seal.Open(nil, pkt[1:helloHead], pkt[helloHead:], []byte(helloLabel)); err != nil {
			return
		}
		if a = e.detours.add(from, true); a == nil {
			return
		}
	}
	e.take(pkt, a)
}

// take takes a packet, of the socket or (from an address that isRelayed)
// by a relay.
func (e *endpoint) take(pkt []byte, from *net.UDPAddr) {
	n := len(pkt)
	if n < 2 {
		return
	}
	switch {
	case isSTUN(pkt):
		e.stun.handle(pkt, from)
	case isWireGuard(pkt):
		if b := e.wg.Load(); b != nil {
			b.take(pkt, from)
		}
	case pkt[0] == pktHello && n >= helloHead+16:
		b, err := e.seal.Open(nil, pkt[1:helloHead], pkt[helloHead:], []byte(helloLabel))
		var h hello
		if err == nil && json.Unmarshal(b, &h) == nil && len(h.Info) <= maxInfo {
			if h.Lent && !isRelayed(from) {
				if from = e.detours.add(from, false); from == nil {
					return
				}
			}
			switch h.T {
			case "q": // probe.go
				if len(h.C) == 8 && e.probes.mayAnswer() {
					e.sendHello(hello{T: "r", C: h.C}, from)
				}
			case "r":
				e.probes.answer(h.C)
			default:
				e.onHello(heardHello{h, from})
			}
		}
	}
}
