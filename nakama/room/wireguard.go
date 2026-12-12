package room

import (
	"crypto/ecdh"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/tailscale/wireguard-go/conn"
	"github.com/tailscale/wireguard-go/device"
)

// The room's VPN is WireGuard (wireguard-go), run inside this program: its
// network ends in a TCP/IP stack of the program's own (gVisor's netstack),
// not in a network adapter. So it needs no administrator rights, nothing
// else on the computer can use it, and nobody in it can reach anything but
// the host's game server, which only answers on one port of it.

const (
	tunnelMTU  = 1280
	serverPort = 80 // of hostIP: the host's game server
	pulsePort  = 1  // of hostIP: the guests show that they are there
)

var hostIP = netip.AddrFrom4([4]byte{10, 77, 0, 1})

// The host has the number hostNumber (hostIP), guests those from firstGuest
// to lastGuest.
const (
	hostNumber = 1
	firstGuest = 2
	lastGuest  = 65000
)

func guestIP(n int) netip.Addr { return netip.AddrFrom4([4]byte{10, 77, byte(n >> 8), byte(n)}) }

// wgBind gives WireGuard the room's UDP socket, which it shares with the
// hellos and STUN.
type wgBind struct {
	e    *endpoint
	t    *tunnel
	in   chan wgPacket
	mu   sync.Mutex
	done chan struct{}
}

type wgPacket struct {
	b    []byte
	from *net.UDPAddr
}

type wgAddr struct {
	*net.UDPAddr
	t *tunnel // that a packet from there came to
}

// FromPeer: WireGuard has found that the packet is a computer's.
func (a wgAddr) FromPeer(pub [32]byte) {
	if a.t != nil {
		a.t.heardFrom(string(pub[:]), a.UDPAddr)
	}
}

func (a wgAddr) ClearSrc()           {}
func (a wgAddr) SrcToString() string { return "" }
func (a wgAddr) SrcIP() netip.Addr   { return netip.Addr{} }
func (a wgAddr) DstToString() string { return a.UDPAddr.String() }
func (a wgAddr) DstIP() netip.Addr   { return a.AddrPort().Addr().Unmap() }
func (a wgAddr) DstToBytes() []byte {
	b, _ := a.AddrPort().MarshalBinary()
	return b
}

func (b *wgBind) Open(uint16) ([]conn.ReceiveFunc, uint16, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.done != nil {
		return nil, 0, conn.ErrBindAlreadyOpen
	}
	done := make(chan struct{})
	b.done = done
	return []conn.ReceiveFunc{func(slab []byte, packets []conn.ReceivedPacket) (int, error) {
		for {
			select {
			case <-done:
				return 0, net.ErrClosed
			case p := <-b.in:
				if len(p.b) > len(slab) {
					continue
				}
				packets[0] = conn.ReceivedPacket{Size: copy(slab, p.b), Endpoint: wgAddr{p.from, b.t}}
				return 1, nil
			}
		}
	}}, 0, nil
}

func (b *wgBind) Close() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.done != nil {
		close(b.done)
		b.done = nil
	}
	return nil
}

func (b *wgBind) SetMark(uint32) error { return nil }
func (b *wgBind) BatchSize() int       { return 1 }

func (b *wgBind) Send(bufs [][]byte, to conn.Endpoint, offset int) error {
	a, ok := to.(wgAddr)
	if !ok {
		return conn.ErrWrongEndpointType
	}
	for _, buf := range bufs {
		if err := b.e.write(buf[offset:], a.UDPAddr); err != nil {
			return err
		}
	}
	return nil
}

func (b *wgBind) ParseEndpoint(s string) (conn.Endpoint, error) {
	a, err := netip.ParseAddrPort(s)
	if err != nil {
		return nil, err
	}
	return wgAddr{net.UDPAddrFromAddrPort(a), nil}, nil
}

// take hands a packet to WireGuard, when there is a WireGuard.
func (b *wgBind) take(pkt []byte, from *net.UDPAddr) {
	select {
	case b.in <- wgPacket{append([]byte(nil), pkt...), from}:
	default: // too many: it sends again what matters
	}
}

// isWireGuard tells whether a packet looks like WireGuard's: a type from 1
// to 4 and three zero bytes.
func isWireGuard(pkt []byte) bool {
	return len(pkt) >= 32 && pkt[0] >= 1 && pkt[0] <= 4 && pkt[1]|pkt[2]|pkt[3] == 0
}

func isClosed(err error) bool { return errors.Is(err, net.ErrClosed) || errors.Is(err, io.EOF) }

func newKey() (*ecdh.PrivateKey, error) { return ecdh.X25519().GenerateKey(rand.Reader) }

// tunnel is one WireGuard network.
type tunnel struct {
	e    *endpoint
	dev  *device.Device
	net  *netstack
	bind *wgBind
	once sync.Once

	mu    sync.Mutex
	roads map[string]*road // by the computer's key
}

// road is how packets go to a computer.
type road struct {
	at     *net.UDPAddr
	heard  time.Time // from there
	faster bool      // a relay, taken since it is quicker than a direct way
}

// directQuiet is how long nothing has to come by a better way before packets
// go by a worse one again.
const directQuiet = 3 * time.Second

func newTunnel(e *endpoint, key *ecdh.PrivateKey, ip netip.Addr) (*tunnel, error) {
	stack, err := newNetstack(ip)
	if err != nil {
		return nil, err
	}
	t := &tunnel{e: e, net: stack, bind: &wgBind{e: e, in: make(chan wgPacket, 1024)}, roads: map[string]*road{}}
	t.bind.t = t
	t.dev = device.NewDevice(stack, t.bind, device.NewLogger(device.LogLevelSilent, ""))
	if err = t.dev.IpcSet("private_key=" + hex.EncodeToString(key.Bytes()) + "\n"); err == nil {
		err = t.dev.Up()
	}
	if err != nil {
		t.close()
		return nil, err
	}
	e.wg.Store(t.bind)
	return t, nil
}

func (t *tunnel) close() {
	t.once.Do(func() {
		t.e.wg.CompareAndSwap(t.bind, nil)
		t.dev.Close()
	})
}

// add lets a computer in, under an address of its own: WireGuard drops what
// comes from it under another one.
//
// One of the two begins, and the other waits: when both begin at once,
// each takes the other's beginning for the one that counts, and they only
// try again after 5 seconds.
func (t *tunnel) add(pub []byte, ip netip.Addr, at *net.UDPAddr, begin bool) error {
	keepalive := 0
	if begin {
		keepalive = 10 // the first goes out at once
	}
	t.mu.Lock()
	t.roads[string(pub)] = &road{at: at}
	t.mu.Unlock()
	return t.dev.IpcSet(fmt.Sprintf("public_key=%x\npreshared_key=%x\nendpoint=%s\npersistent_keepalive_interval=%d\nreplace_allowed_ips=true\nallowed_ip=%s/32\n",
		pub, t.e.keys.psk, at, keepalive, ip))
}

// aim has packets to a computer go to another address. faster: a relay
// that is quicker than a direct way that works.
func (t *tunnel) aim(pub []byte, at *net.UDPAddr, faster bool) {
	t.mu.Lock()
	r := t.roads[string(pub)]
	if r != nil {
		r.at, r.heard, r.faster = at, time.Now(), faster
	}
	t.mu.Unlock()
	if r != nil {
		_ = t.dev.IpcSet(fmt.Sprintf("public_key=%x\nupdate_only=true\nendpoint=%s\n", pub, at))
	}
}

// heardFrom hears that a computer's packet came from an address. Packets to
// it go there from then on: the other computer chose the way (probe.go).
// A way that this computer chose, and that answers its probes, stays. A
// better kind of way (direct, rather than by a relay) is taken at once;
// another not while the way that packets take works: what comes by it may
// have been on its way before the other changed.
func (t *tunnel) heardFrom(pub string, from *net.UDPAddr) {
	t.mu.Lock()
	defer t.mu.Unlock()
	r := t.roads[pub]
	switch {
	case r == nil:
	case r.at.Port == from.Port && r.at.IP.Equal(from.IP):
		r.heard = time.Now()
	case t.e.worksLately(r.at):
	case way(from) < way(r.at) || time.Since(r.heard) > directQuiet:
		r.at, r.heard, r.faster = from, time.Now(), false
		go t.aim([]byte(pub), from, false) // not in WireGuard's own goroutine
	}
}

// relayed tells whether packets to a computer go by a relay.
func (t *tunnel) relayed(pub []byte) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	r := t.roads[string(pub)]
	return r != nil && isRelayed(r.at) && !r.faster
}

func (t *tunnel) remove(pub []byte) {
	t.mu.Lock()
	delete(t.roads, string(pub))
	t.mu.Unlock()
	_ = t.dev.IpcSet(fmt.Sprintf("public_key=%x\nremove=true\n", pub))
}

// carry passes data both ways between two connections until both directions
// have ended, or one has for a while, and closes them.
func carry(a, b net.Conn) {
	var wg sync.WaitGroup
	one := func(to, from net.Conn) {
		defer wg.Done()
		_, err := io.Copy(to, from)
		if h, ok := to.(interface{ CloseWrite() error }); ok && err == nil {
			_ = h.CloseWrite()
			_ = to.SetReadDeadline(time.Now().Add(30 * time.Second))
			return
		}
		_ = to.Close()
		_ = from.Close()
	}
	wg.Add(2)
	go one(a, b)
	one(b, a)
	wg.Wait()
	_ = a.Close()
	_ = b.Close()
}

// pulse sends a guest's signs of life, and returns a channel that closes
// when the host has not answered for a while or said that it is leaving.
// The first answer calls up. say gives what to say, hear gets the reason that
// the host has for not being connected to directly.
func (t *tunnel) pulse(stop <-chan struct{}, say func() string, hear func(string), up, bye func()) (<-chan struct{}, error) {
	c, err := t.net.dialUDP(netip.AddrPortFrom(hostIP, pulsePort))
	if err != nil {
		return nil, err
	}
	gone := make(chan struct{})
	heard := make(chan string, 1)
	go func() {
		buf := make([]byte, 64)
		for {
			n, err := c.Read(buf)
			if err != nil {
				if errors.Is(err, net.ErrClosed) || errors.Is(err, io.EOF) {
					return
				}
				time.Sleep(50 * time.Millisecond)
				select {
				case <-gone:
					return
				default:
					continue
				}
			}
			select {
			case heard <- string(buf[:n]):
			case <-gone:
				return
			}
		}
	}()
	go func() {
		defer c.Close()
		defer close(gone)
		last, isUp := time.Now(), false
		tick := time.NewTicker(time.Second)
		defer tick.Stop()
		_, _ = c.Write([]byte(pulseHere))
		for {
			select {
			case <-stop:
				for range 2 {
					_, _ = c.Write([]byte(pulseBye))
				}
				time.Sleep(50 * time.Millisecond) // it goes out in the background
				return
			case text := <-heard:
				if text == pulseBye {
					bye()
					return
				}
				last = time.Now()
				if !isUp {
					isUp = true
					up()
				}
				if theirs, ok := strings.CutPrefix(text, pulseSlow); ok {
					hear(theirs)
				}
			case <-tick.C:
				if time.Since(last) > silence {
					return
				}
				_, _ = c.Write([]byte(say()))
			}
		}
	}()
	return gone, nil
}
