package room

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/tailscale/wireguard-go/device"
	"github.com/tailscale/wireguard-go/tun"
)

// What a hostile guest may try. They have the room's code and write their
// own packets.

type rawTun struct {
	out, in chan []byte
	events  chan tun.Event
	done    chan struct{}
}

func (r *rawTun) File() *os.File { return nil }
func (r *rawTun) Read(slab []byte, p []tun.ReadPacket) (int, error) {
	select {
	case b := <-r.out:
		p[0].Size, p[0].Offset = copy(slab[tun.ReadPacketSpacing:], b), tun.ReadPacketSpacing
		return 1, nil
	case <-r.done:
		return 0, os.ErrClosed
	}
}
func (r *rawTun) Write(bufs [][]byte, off int) (int, error) {
	for _, b := range bufs {
		select {
		case r.in <- append([]byte(nil), b[off:]...):
		default:
		}
	}
	return len(bufs), nil
}
func (r *rawTun) MTU() (int, error)        { return tunnelMTU, nil }
func (r *rawTun) Name() (string, error)    { return "raw", nil }
func (r *rawTun) Events() <-chan tun.Event { return r.events }
func (r *rawTun) Close() error             { close(r.done); close(r.events); return nil }
func (r *rawTun) BatchSize() int           { return 1 }

func checksum(b []byte, s uint32) uint16 {
	for i := 0; i+1 < len(b); i += 2 {
		s += uint32(b[i])<<8 | uint32(b[i+1])
	}
	if len(b)%2 == 1 {
		s += uint32(b[len(b)-1]) << 8
	}
	for s>>16 != 0 {
		s = s&0xffff + s>>16
	}
	return ^uint16(s)
}

// ipPacket is a packet whose own checksum is at the offset sum.
func ipPacket(src, dst netip.Addr, proto byte, data []byte, sum int) []byte {
	a, b := src.As4(), dst.As4()
	pseudo := append(append(a[:], b[:]...), 0, proto, byte(len(data)>>8), byte(len(data)))
	var s uint32
	for i := 0; i < 12; i += 2 {
		s += uint32(pseudo[i])<<8 | uint32(pseudo[i+1])
	}
	binary.BigEndian.PutUint16(data[sum:], checksum(data, s))
	h := make([]byte, 20, 20+len(data))
	h[0], h[8], h[9] = 0x45, 64, proto
	binary.BigEndian.PutUint16(h[2:], uint16(20+len(data)))
	copy(h[12:], pseudo[:8])
	binary.BigEndian.PutUint16(h[10:], checksum(h, 0))
	return append(h, data...)
}

const (
	fSYN = 2
	fRST = 4
	fPSH = 8
	fACK = 16
)

func (r *rawGuest) sendTCP(port uint16, seq, ack uint32, flags byte, data string) {
	h := make([]byte, 20, 20+len(data))
	binary.BigEndian.PutUint16(h, port)
	binary.BigEndian.PutUint16(h[2:], serverPort)
	binary.BigEndian.PutUint32(h[4:], seq)
	binary.BigEndian.PutUint32(h[8:], ack)
	h[12], h[13] = 5<<4, flags
	binary.BigEndian.PutUint16(h[14:], 65535)
	r.out <- ipPacket(r.ip, hostIP, 6, append(h, data...), 16)
}

func (r *rawGuest) sendPulse(text string) {
	h := make([]byte, 8, 8+len(text))
	binary.BigEndian.PutUint16(h, 999)
	binary.BigEndian.PutUint16(h[2:], pulsePort)
	binary.BigEndian.PutUint16(h[4:], uint16(8+len(text)))
	r.out <- ipPacket(r.ip, hostIP, 17, append(h, text...), 6)
}

// tcp is the next TCP packet to come, to a port or (0) any.
func (r *rawGuest) tcp(port uint16, d time.Duration) (seq uint32, flags byte, ok bool) {
	end := time.After(d)
	for {
		select {
		case p := <-r.in:
			if len(p) < 40 || p[9] != 6 || port != 0 && binary.BigEndian.Uint16(p[22:]) != port {
				continue
			}
			return binary.BigEndian.Uint32(p[24:]), p[33], true
		case <-end:
			return 0, 0, false
		}
	}
}

func (r *rawGuest) open(t *testing.T, port uint16) (seq, ack uint32) {
	t.Helper()
	for range 5 {
		r.sendTCP(port, 100, 0, fSYN, "")
		if s, flags, ok := r.tcp(port, time.Second); ok && flags&(fSYN|fACK) == fSYN|fACK {
			r.sendTCP(port, 101, s+1, fACK, "")
			return 101, s + 1
		}
	}
	t.Fatal("no connection")
	return 0, 0
}

type rawGuest struct {
	*rawTun
	ip   netip.Addr
	stop func() // silence, without a goodbye
}

var fakeHost = &net.UDPAddr{IP: net.IPv4(60, 0, 0, 1).To4(), Port: 47650}

// knock opens an endpoint of who has the code.
func knock(t *testing.T, code string, conn net.PacketConn) (*endpoint, chan heardHello) {
	t.Helper()
	plain, _, _ := ParseCode(code)
	keys, _ := deriveKeys(plain)
	e, err := newEndpoint(conn, keys)
	if err != nil {
		t.Fatal(err)
	}
	heard := make(chan heardHello, 64)
	e.onHello = func(h heardHello) {
		select {
		case heard <- h:
		default:
		}
	}
	go e.run()
	t.Cleanup(e.close)
	return e, heard
}

func newRawGuest(t *testing.T, code string, conn net.PacketConn) *rawGuest {
	t.Helper()
	e, heard := knock(t, code, conn)
	key, _ := newKey()
	pub := key.PublicKey().Bytes()
	tick := time.NewTicker(200 * time.Millisecond)
	defer tick.Stop()
	for range 100 {
		select {
		case <-tick.C:
			e.sendHello(hello{T: "h1", Key: pub}, fakeHost)
		case h := <-heard:
			if h.T == "h0" {
				e.sendHello(hello{T: "h1", Key: pub, C: h.C}, fakeHost)
			}
			if h.T != "h2" {
				continue
			}
			r := &rawGuest{rawTun: &rawTun{make(chan []byte, 1024), make(chan []byte, 8192), make(chan tun.Event, 4), make(chan struct{})}, ip: guestIP(h.IP)}
			r.events <- tun.EventUp
			b := &wgBind{e: e, in: make(chan wgPacket, 1024)}
			dev := device.NewDevice(r.rawTun, b, device.NewLogger(device.LogLevelSilent, ""))
			_ = dev.IpcSet("private_key=" + hex.EncodeToString(key.Bytes()) + "\n")
			_ = dev.Up()
			e.wg.Store(b)
			if err := dev.IpcSet(fmt.Sprintf("public_key=%x\npreshared_key=%x\nendpoint=%s\nallowed_ip=0.0.0.0/0\n", h.Key, e.keys.psk, h.from)); err != nil {
				t.Fatal(err)
			}
			go func() {
				for {
					select {
					case <-r.done:
						return
					case <-time.After(time.Second):
						select {
						case <-r.done:
							return
						default:
							r.sendPulse("here")
						}
					}
				}
			}()
			r.stop = func() { dev.Close(); e.close() }
			r.sendPulse("here")
			return r
		}
	}
	t.Fatal("no answer")
	return nil
}

func startFakeHost(t *testing.T, f *fakeNet, serve func(net.Conn)) (string, *side) {
	key, code, err := NewRoom()
	if err != nil {
		t.Fatal(err)
	}
	return code, start(t, func(ctx context.Context, c Config) error { return Host(ctx, key, serve, c) },
		Config{Relays: []string{}, YggdrasilPeers: []string{}, NoLAN: true, Conn: f.conn("60.0.0.1", 47650, nil)})
}

func joinFake(t *testing.T, f *fakeNet, code, ip string, d time.Duration) string {
	t.Helper()
	g := start(t, func(ctx context.Context, c Config) error { return Join(ctx, code+"@60.0.0.1", c) },
		Config{Relays: []string{}, YggdrasilPeers: []string{}, NoLAN: true, Conn: f.conn(ip, 50000, nil)})
	return g.wait(t, "ready", d).Address
}

// Connections that end while they begin.
func TestResetsDoNotEndTheRoom(t *testing.T) {
	t.Parallel()
	f := newFakeNet()
	code, _ := startFakeHost(t, f, forward(startServer(t)))
	r := newRawGuest(t, code, f.conn("60.0.0.2", 50000, nil))
	for port := uint16(2000); port < 2500; port++ {
		seq, ack := r.open(t, port)
		r.sendTCP(port, seq, ack, fRST|fACK, "")
	}
	exchange(t, joinFake(t, f, code, "60.0.0.3", 15*time.Second), 1000)
}

// A guest that went leaves nothing to the next: neither its connections nor
// its address.
func TestNobodyGetsAnothersConnection(t *testing.T) {
	t.Parallel()
	f := newFakeNet()
	conns, ended, heard := make(chan net.Conn, 4), make(chan error, 4), make(chan string, 16)
	code, host := startFakeHost(t, f, func(c net.Conn) {
		conns <- c
		b := make([]byte, 100)
		for {
			n, err := c.Read(b)
			if err != nil {
				ended <- err
				return
			}
			heard <- string(b[:n])
		}
	})
	victim := newRawGuest(t, code, f.conn("60.0.0.2", 50000, nil))
	host.wait(t, "guest", 5*time.Second)
	seq, ack := victim.open(t, 5555)
	victim.sendTCP(5555, seq, ack, fPSH|fACK, "hello")
	if s := <-heard; s != "hello" {
		t.Fatal(s)
	}
	c := <-conns
	if ip := c.RemoteAddr().(*net.TCPAddr).IP; !ip.Equal(net.IPv4(60, 0, 0, 2)) {
		t.Errorf("the guest's address: %v", ip)
	}
	victim.stop()
	host.wait(t, "left", silence+5*time.Second)
	select {
	case <-ended:
	case <-time.After(2 * time.Second):
		t.Error("the connection of the guest that left is still open")
	}
	_, _ = c.Write([]byte("secret"))
	next := newRawGuest(t, code, f.conn("60.0.0.3", 50000, nil))
	if next.ip == victim.ip {
		t.Error("the next guest has the address of the one that left")
	}
	if _, _, ok := next.tcp(5555, 4*time.Second); ok {
		t.Error("the next guest got something of the connection")
	}
}

// Many keys from one address, or from addresses that are not the sender's,
// do not keep friends out.
func TestHelloFloods(t *testing.T) {
	t.Parallel()
	f := newFakeNet()
	code, _ := startFakeHost(t, f, forward(startServer(t)))
	e, heard := knock(t, code, f.conn("60.0.0.2", 50000, nil))
	stop := make(chan struct{})
	defer close(stop)
	h2 := make(chan bool, 1000)
	go func() {
		for {
			select {
			case <-stop:
				return
			case h := <-heard:
				if h.T == "h0" {
					e.sendHello(hello{T: "h1", Key: h.To, C: h.C}, fakeHost)
				} else if h.T == "h2" {
					h2 <- true
				}
			case <-time.After(5 * time.Millisecond):
				k, _ := newKey()
				e.sendHello(hello{T: "h1", Key: k.PublicKey().Bytes()}, fakeHost)
			}
		}
	}()
	for range 50 {
		<-h2
	}
	began := time.Now()
	exchange(t, joinFake(t, f, code, "60.0.0.3", 15*time.Second), 1000)
	t.Logf("joined in %v", time.Since(began))
}

// Without a cookie that went to the address it comes from, an h1 gets no
// more than the cookie.
func TestHelloNeedsItsCookie(t *testing.T) {
	t.Parallel()
	f := newFakeNet()
	code, _ := startFakeHost(t, f, forward(startServer(t)))
	a, heardA := knock(t, code, f.conn("60.0.0.2", 50000, nil))
	b, heardB := knock(t, code, f.conn("60.0.0.3", 50000, nil))
	k, _ := newKey()
	pub := k.PublicKey().Bytes()
	h := hello{T: "h1", Key: pub}
	var cookie []byte
	for cookie == nil {
		a.sendHello(h, fakeHost)
		select {
		case m := <-heardA:
			cookie = m.C
		case <-time.After(100 * time.Millisecond):
		}
	}
	h.C = cookie
	b.sendHello(h, fakeHost)
	if m := <-heardB; m.T != "h0" || len(m.C) == 0 {
		t.Errorf("another's cookie got %+v", m.hello)
	}
	a.sendHello(h, fakeHost)
	for m := range heardA {
		if m.T == "h2" {
			break
		}
	}
}

// Another guest, who has the code, answers as the host would.
func TestNobodyPosesAsTheHost(t *testing.T) {
	t.Parallel()
	f := newFakeNet()
	_, code, _ := NewRoom()
	e, heard := knock(t, code, f.conn("60.0.0.1", 47650, nil))
	k, _ := newKey()
	tn, err := newTunnel(e, k, hostIP)
	if err != nil {
		t.Fatal(err)
	}
	defer tn.close()
	met := make(chan bool, 100)
	go func() {
		for m := range heard {
			if m.T == "h1" {
				_ = tn.add(m.Key, guestIP(2), m.from, false)
				e.sendHello(hello{T: "h2", Key: k.PublicKey().Bytes(), To: m.Key, IP: 2}, m.from)
				met <- true
			}
		}
	}()
	pulse, err := tn.net.listenUDP(netip.AddrPortFrom(hostIP, pulsePort))
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		b := make([]byte, 64)
		for {
			_, from, err := pulse.ReadFrom(b)
			if err != nil {
				return
			}
			_, _ = pulse.WriteTo([]byte("here"), from)
		}
	}()
	g := start(t, func(ctx context.Context, c Config) error { return Join(ctx, code+"@60.0.0.1", c) },
		Config{Relays: []string{}, YggdrasilPeers: []string{}, NoLAN: true, Conn: f.conn("60.0.0.2", 50000, nil)})
	<-met
	select {
	case ev := <-g.events:
		t.Errorf("%+v", ev)
	case <-time.After(3 * time.Second):
	}
}

// Addresses from the DHT do not aim the room at somebody.
func TestTargetsAreFew(t *testing.T) {
	g, n := newTargets(), 0
	for tick := range 2250 { // 15 minutes
		if tick%10 == 0 {
			for p := range 64 {
				g.add(&net.UDPAddr{IP: net.IPv4(198, 51, 100, 7).To4(), Port: 2000 + p}, false)
			}
		}
		n += len(g.next())
	}
	if n > targetsPerIP*punchesEach*10 {
		t.Errorf("%d packets to one address", n)
	}
}

// A guest's port on their computer is for the game, not for web pages.
func TestBrowsersAreRefused(t *testing.T) {
	t.Parallel()
	f := newFakeNet()
	code, _ := startFakeHost(t, f, forward(startServer(t)))
	addr := joinFake(t, f, code, "60.0.0.3", 15*time.Second)
	ask := func(header string) error {
		c, err := net.Dial("tcp", addr)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		_, _ = io.WriteString(c, "GET / HTTP/1.1\r\nHost: "+addr+"\r\n"+header+"\r\n")
		_ = c.SetReadDeadline(time.Now().Add(10 * time.Second))
		res, err := http.ReadResponse(bufio.NewReader(c), nil)
		if err == nil {
			res.Body.Close()
		}
		return err
	}
	if err := ask("Origin: http://localhost\r\n"); err != nil {
		t.Errorf("a game: %v", err)
	}
	for _, h := range []string{"Sec-Fetch-Mode: navigate\r\n", "cookie: a=b\r\n"} {
		if ask(h) == nil {
			t.Errorf("%s was let through", strings.TrimSpace(h))
		}
	}
}
