package room

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// A network in memory, with routers that translate addresses as home ones
// do, and a STUN server on its "public" side. (The relays are real
// WebSockets, on this computer.)

type fakeNet struct {
	mu    sync.Mutex
	at    map[string]func(pkt []byte, from *net.UDPAddr)
	lossy int // drops one packet in this many
	n     int

	blocked bool // nothing gets through but to and from the STUN server
	pairs   map[[2]string]int
	// legs: how long a packet takes between two IPs (either way), as the
	// distance between them; others arrive at once.
	legs      map[[2]string]time.Duration
	wireguard bool // the last packet was
}

func (f *fakeNet) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.n
}

// between counts the packets between two addresses.
func (f *fakeNet) between(a, b string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.pairs[[2]string{a, b}] + f.pairs[[2]string{b, a}]
}

// sealed tells whether the last packet was WireGuard's.
func (f *fakeNet) sealed() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.wireguard
}

func (f *fakeNet) deliver(b []byte, from, to *net.UDPAddr) {
	f.mu.Lock()
	h := f.at[to.String()]
	f.n++
	f.wireguard = isWireGuard(b)
	f.pairs[[2]string{from.IP.String(), to.IP.String()}]++
	if f.blocked && from.Port != 3478 && to.Port != 3478 {
		h = nil
	}
	drop := f.lossy > 0 && f.n%f.lossy == 0 && isWireGuard(b)
	d := f.legs[[2]string{from.IP.String(), to.IP.String()}] + f.legs[[2]string{to.IP.String(), from.IP.String()}]
	f.mu.Unlock()
	if h != nil && !drop {
		b = append([]byte(nil), b...)
		if d > 0 {
			time.AfterFunc(d, func() { h(b, from) })
		} else {
			h(b, from)
		}
	}
}

type fakeConn struct {
	net    *fakeNet
	addr   *net.UDPAddr
	router *fakeRouter
	in     chan fakePacket
	done   chan struct{}
	once   sync.Once
}

type fakePacket struct {
	b    []byte
	from *net.UDPAddr
}

// fakeRouter lets a packet in only from an address this side has sent to.
type fakeRouter struct {
	net       *fakeNet
	ip        net.IP
	symmetric bool // another port for each destination
	mu        sync.Mutex
	next      int
	ports     map[string]*net.UDPAddr
	sent      map[string]map[string]bool
}

func (f *fakeNet) router(ip string, symmetric bool) *fakeRouter {
	return &fakeRouter{net: f, ip: net.ParseIP(ip).To4(), symmetric: symmetric, next: 40000, ports: map[string]*net.UDPAddr{}, sent: map[string]map[string]bool{}}
}

func (f *fakeNet) conn(ip string, port int, r *fakeRouter) *fakeConn {
	c := &fakeConn{net: f, addr: &net.UDPAddr{IP: net.ParseIP(ip).To4(), Port: port}, router: r, in: make(chan fakePacket, 4096), done: make(chan struct{})}
	if r == nil {
		f.mu.Lock()
		f.at[c.addr.String()] = c.push
		f.mu.Unlock()
	}
	return c
}

func (c *fakeConn) push(b []byte, from *net.UDPAddr) {
	select {
	case c.in <- fakePacket{b, from}:
	default:
	}
}

func (c *fakeConn) WriteTo(b []byte, a net.Addr) (int, error) {
	select {
	case <-c.done:
		return 0, net.ErrClosed
	default:
	}
	to := a.(*net.UDPAddr)
	from := c.addr
	if r := c.router; r != nil {
		key := c.addr.String()
		if r.symmetric {
			key += ">" + to.String()
		}
		r.mu.Lock()
		from = r.ports[key]
		if from == nil {
			r.next++
			from = &net.UDPAddr{IP: r.ip, Port: r.next}
			r.ports[key] = from
			allowed := map[string]bool{}
			r.sent[from.String()] = allowed
			r.net.mu.Lock()
			r.net.at[from.String()] = func(b []byte, src *net.UDPAddr) {
				r.mu.Lock()
				ok := allowed[src.String()]
				r.mu.Unlock()
				if ok {
					c.push(b, src)
				}
			}
			r.net.mu.Unlock()
		}
		r.sent[from.String()][to.String()] = true
		r.mu.Unlock()
	}
	c.net.deliver(b, from, to)
	return len(b), nil
}

func (c *fakeConn) ReadFrom(b []byte) (int, net.Addr, error) {
	select {
	case p := <-c.in:
		return copy(b, p.b), p.from, nil
	case <-c.done:
		return 0, nil, net.ErrClosed
	}
}
func (c *fakeConn) Close() error                     { c.once.Do(func() { close(c.done) }); return nil }
func (c *fakeConn) LocalAddr() net.Addr              { return c.addr }
func (c *fakeConn) SetDeadline(time.Time) error      { return nil }
func (c *fakeConn) SetReadDeadline(time.Time) error  { return nil }
func (c *fakeConn) SetWriteDeadline(time.Time) error { return nil }

func newFakeNet() *fakeNet {
	return &fakeNet{at: map[string]func([]byte, *net.UDPAddr){}, pairs: map[[2]string]int{}}
}

func startServer(t *testing.T) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(w, r.Body)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// forward serves a room's guests with a server of this computer.
func forward(srv *httptest.Server) func(net.Conn) {
	return func(c net.Conn) {
		to, err := net.Dial("tcp", srv.Listener.Addr().String())
		if err != nil {
			_ = c.Close()
			return
		}
		carry(c, to)
	}
}

type side struct {
	events chan Event
	stop   context.CancelFunc
	ended  chan error
}

func start(t *testing.T, run func(context.Context, Config) error, c Config) *side {
	ctx, cancel := context.WithCancel(context.Background())
	s := &side{events: make(chan Event, 100), stop: cancel, ended: make(chan error, 1)}
	c.OnEvent = func(e Event) { s.events <- e }
	go func() { s.ended <- run(ctx, c) }()
	t.Cleanup(cancel)
	return s
}

func (s *side) wait(t *testing.T, kind string, d time.Duration) Event {
	t.Helper()
	deadline := time.After(d)
	for {
		select {
		case e := <-s.events:
			if e.Event == kind {
				return e
			}
		case err := <-s.ended:
			t.Fatalf("ended while waiting for %q: %v", kind, err)
		case <-deadline:
			t.Fatalf("no %q event", kind)
		}
	}
}

func exchange(t *testing.T, addr string, size int) {
	t.Helper()
	body := make([]byte, size)
	_, _ = rand.Read(body)
	client := &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
	res, err := client.Post("http://"+addr+"/", "application/octet-stream", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(res.Body)
	res.Body.Close()
	if err != nil || !bytes.Equal(got, body) {
		t.Fatalf("got %d bytes of %d: %v", len(got), size, err)
	}
}

func TestRoomAcrossRouters(t *testing.T) {
	for _, tc := range []struct {
		name              string
		hostSym, guestSym bool
		hostPublic, works bool
		lossy             int
	}{
		{name: "home routers", works: true},
		{name: "packet loss", works: true, lossy: 25},
		{name: "host on a public address, guest symmetric", hostPublic: true, guestSym: true, works: true},
		{name: "both symmetric", hostSym: true, guestSym: true, works: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFakeNet()
			relays, stun := []string{startRelay(t).url}, fakeSTUN(f)
			f.lossy = tc.lossy
			srv := startServer(t)
			key, code, _ := NewRoom()
			hc, gc := Config{Relays: relays, YggdrasilPeers: []string{}, STUN: stun, NoLAN: true, Info: json.RawMessage(`{"name":"test"}`)}, Config{Relays: relays, YggdrasilPeers: []string{}, STUN: stun, NoLAN: true}
			if tc.hostPublic {
				hc.Conn = f.conn("60.0.0.1", 47650, nil)
			} else {
				hc.Conn = f.conn("192.168.1.2", 47650, f.router("60.0.0.1", tc.hostSym))
			}
			gc.Conn = f.conn("192.168.1.2", 50000, f.router("70.0.0.1", tc.guestSym))
			host := start(t, func(ctx context.Context, c Config) error {
				return Host(ctx, key, forward(srv), c)
			}, hc)
			host.wait(t, "found", 30*time.Second)
			began := time.Now()
			guest := start(t, func(ctx context.Context, c Config) error { return Join(ctx, strings.ToLower(code), c) }, gc)
			if !tc.works {
				select {
				case e := <-guest.events:
					t.Fatalf("unexpected %+v", e)
				case <-time.After(12 * time.Second):
					return
				}
			}
			ready := guest.wait(t, "ready", 40*time.Second)
			t.Logf("connected in %v", time.Since(began).Round(time.Millisecond))
			if string(ready.Info) != `{"name":"test"}` {
				t.Errorf("info %s", ready.Info)
			}
			host.wait(t, "guest", 5*time.Second)
			exchange(t, ready.Address, 100)
			exchange(t, ready.Address, 3<<20)
			var wg sync.WaitGroup
			for range 20 {
				wg.Add(1)
				go func() { defer wg.Done(); exchange(t, ready.Address, 20000) }()
			}
			wg.Wait()
			guest.stop()
			host.wait(t, "left", 5*time.Second)
		})
	}
}

// The host's program restarts: the guest finds it again, on the same port.
func TestRoomReconnects(t *testing.T) {
	t.Parallel()
	f := newFakeNet()
	srv := startServer(t)
	key, code, _ := NewRoom()
	run := func(ctx context.Context, c Config) error { return Host(ctx, key, forward(srv), c) }
	hostConfig := func() Config {
		return Config{Relays: []string{}, YggdrasilPeers: []string{}, NoLAN: true, Conn: f.conn("60.0.0.1", 47650, nil)}
	}
	hc := hostConfig()
	host := start(t, run, hc)
	guest := start(t, func(ctx context.Context, c Config) error { return Join(ctx, code+"@60.0.0.1", c) },
		Config{Relays: []string{}, YggdrasilPeers: []string{}, NoLAN: true, Conn: f.conn("192.168.1.2", 50000, f.router("70.0.0.1", false))})
	first := guest.wait(t, "ready", 10*time.Second)
	exchange(t, first.Address, 1000)
	_ = hc.Conn.Close() // its goodbye goes nowhere, as when it crashed
	host.stop()
	<-host.ended
	guest.wait(t, "lost", silence+5*time.Second)
	start(t, run, hostConfig())
	second := guest.wait(t, "ready", 10*time.Second)
	if second.Address != first.Address {
		t.Errorf("address changed from %s to %s", first.Address, second.Address)
	}
	exchange(t, second.Address, 1000)
}

// The host closes the room: the guests hear it, and do not look for it.
func TestHostClosesTheRoom(t *testing.T) {
	t.Parallel()
	f := newFakeNet()
	srv := startServer(t)
	key, code, _ := NewRoom()
	host := start(t, func(ctx context.Context, c Config) error { return Host(ctx, key, forward(srv), c) },
		Config{Relays: []string{}, YggdrasilPeers: []string{}, NoLAN: true, Conn: f.conn("60.0.0.1", 47650, nil)})
	ended := make(chan error, 1)
	guest := start(t, func(ctx context.Context, c Config) error {
		err := Join(ctx, code+"@60.0.0.1", c)
		ended <- err
		return err
	}, Config{Relays: []string{}, YggdrasilPeers: []string{}, NoLAN: true, Conn: f.conn("192.168.1.2", 50000, f.router("70.0.0.1", false))})
	guest.wait(t, "ready", 10*time.Second)
	host.stop()
	select {
	case err := <-ended:
		if err != ErrClosed {
			t.Errorf("the guest's room ended with: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Error("the guest did not hear that the room was closed")
	}
}

func TestWrongCodeGetsNothing(t *testing.T) {
	t.Parallel()
	f := newFakeNet()
	srv := startServer(t)
	key, _, _ := NewRoom()
	_, other, _ := NewRoom()
	host := start(t, func(ctx context.Context, c Config) error { return Host(ctx, key, forward(srv), c) },
		Config{Relays: []string{}, YggdrasilPeers: []string{}, NoLAN: true, Conn: f.conn("60.0.0.1", 47650, nil)})
	guest := start(t, func(ctx context.Context, c Config) error { return Join(ctx, other+"@60.0.0.1", c) },
		Config{Relays: []string{}, YggdrasilPeers: []string{}, NoLAN: true, Conn: f.conn("60.0.0.2", 50000, nil)})
	select {
	case e := <-host.events:
		t.Fatalf("host: %+v", e)
	case e := <-guest.events:
		t.Fatalf("guest: %+v", e)
	case <-time.After(4 * time.Second):
	}
}

func TestCodes(t *testing.T) {
	_, code, err := NewRoom()
	if err != nil {
		t.Fatal(err)
	}
	plain, addr, err := ParseCode("  " + strings.ToLower(code) + "@10.0.0.1:5 ")
	if err != nil || addr != "10.0.0.1:5" || plain != strings.ReplaceAll(code, "-", "") {
		t.Errorf("%q %q %v", plain, addr, err)
	}
	if a, _, _ := ParseCode("OIL0-0000-0000-0000"); a != "0110000000000000" {
		t.Errorf("look-alikes: %q", a)
	}
	for _, bad := range []string{"", "ABCD", code + "A", "ABCD-EFGH-JKMN-PQR!", "ABCDEFGHJKMNPQRÉ"} {
		if _, _, err := ParseCode(bad); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
}
