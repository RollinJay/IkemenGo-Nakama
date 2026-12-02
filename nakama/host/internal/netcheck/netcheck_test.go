package netcheck

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/binary"
	"errors"
	"math/big"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ikemen-engine/Ikemen-GO/src/portmap"
)

func TestClassifyWAN(t *testing.T) {
	for _, c := range []struct {
		router, dns string
		want        WANState
	}{
		{"203.0.113.5", "", WANOK},
		{"203.0.113.5", "203.0.113.5", WANOK},
		{"203.0.113.5", "198.51.100.9", WANMismatch},
		{"8.8.4.4", "::ffff:8.8.4.4", WANOK},
		{"100.64.0.1", "", WANCGNAT},
		{"100.127.255.254", "203.0.113.5", WANCGNAT},
		{"100.128.0.1", "", WANOK},
		{"192.0.0.2", "", WANCGNAT}, // DS-Lite
		{"10.1.2.3", "", WANDoubleNAT},
		{"172.16.0.1", "203.0.113.5", WANDoubleNAT},
		{"172.31.255.1", "", WANDoubleNAT},
		{"172.32.0.1", "", WANOK},
		{"192.168.1.20", "", WANDoubleNAT},
		{"0.0.0.0", "", WANUnknown},
		{"127.0.0.1", "", WANUnknown},
		{"169.254.3.4", "", WANUnknown},
		{"224.0.0.1", "", WANUnknown},
		{"2001:db8::1", "", WANUnknown},
		{"", "203.0.113.5", WANUnknown},
	} {
		if got := ClassifyWAN(net.ParseIP(c.router), net.ParseIP(c.dns)); got != c.want {
			t.Errorf("ClassifyWAN(%q, %q) = %s, want %s", c.router, c.dns, got, c.want)
		}
	}
	if WANOK.Advice() != "" || !strings.Contains(WANCGNAT.Advice(), "shares one public address") {
		t.Fatal("advice texts")
	}
}

// fakeNATPMP is a router that speaks NAT-PMP only, on a loopback address.
type fakeNATPMP struct {
	conn     *net.UDPConn
	external net.IP

	mu        sync.Mutex
	grantPort uint16
	lifetimes []uint32 // of each map request (0 is a removal)
	ops       []byte   // opcode of each map request
	addrAsked int
}

func newFakeNATPMP(t *testing.T, external string) *fakeNATPMP {
	t.Helper()
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeNATPMP{conn: conn, external: net.ParseIP(external).To4()}
	t.Cleanup(func() { conn.Close() })
	go f.serve()
	return f
}

func (f *fakeNATPMP) port() int { return f.conn.LocalAddr().(*net.UDPAddr).Port }

func (f *fakeNATPMP) serve() {
	buf := make([]byte, 1100)
	for {
		n, from, err := f.conn.ReadFromUDP(buf)
		if err != nil {
			return
		}
		req := buf[:n]
		switch {
		case n >= 60 && req[0] == 2: // PCP: "unsupported version" in NAT-PMP's format
			f.conn.WriteToUDP([]byte{0, 0x80 | req[1], 0, 1, 0, 0, 0, 0}, from)
		case n == 2 && req[0] == 0 && req[1] == 0:
			f.mu.Lock()
			f.addrAsked++
			f.mu.Unlock()
			resp := make([]byte, 12)
			resp[1] = 128
			copy(resp[8:12], f.external)
			f.conn.WriteToUDP(resp, from)
		case n == 12 && req[0] == 0 && (req[1] == 1 || req[1] == 2):
			lifetime := binary.BigEndian.Uint32(req[8:12])
			f.mu.Lock()
			f.lifetimes = append(f.lifetimes, lifetime)
			f.ops = append(f.ops, req[1])
			grant := f.grantPort
			f.mu.Unlock()
			resp := make([]byte, 16)
			resp[1] = 128 + req[1]
			copy(resp[8:10], req[4:6])
			copy(resp[10:12], req[6:8])
			if grant != 0 && lifetime != 0 {
				binary.BigEndian.PutUint16(resp[10:12], grant)
			}
			binary.BigEndian.PutUint32(resp[12:16], lifetime)
			f.conn.WriteToUDP(resp, from)
		}
	}
}

func (f *fakeNATPMP) seen() (lifetimes []uint32, ops []byte, addrAsked int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]uint32(nil), f.lifetimes...), append([]byte(nil), f.ops...), f.addrAsked
}

// quietUDP is a loopback address where nothing answers (no UPnP, no NAT-PMP).
func quietUDP(t *testing.T) *net.UDPAddr {
	t.Helper()
	c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	a := c.LocalAddr().(*net.UDPAddr)
	c.Close()
	return a
}

var loopback = []netip.Addr{netip.MustParseAddr("127.0.0.1")}

// fakeRouter asks only the fake NAT-PMP router (and an SSDP address where nothing answers).
func fakeRouter(t *testing.T, pcpPort int) portmap.Options {
	return portmap.Options{Gateways: loopback, Routers: loopback, PCPPort: pcpPort, SSDPAddr: quietUDP(t).String(), Lifetime: time.Hour}
}

func TestQuickWAN(t *testing.T) {
	t.Setenv("IKEMEN_HOST_TEST", "1")
	cgnat := newFakeNATPMP(t, "100.64.20.30")
	public := newFakeNATPMP(t, "203.0.113.77")
	for _, c := range []struct {
		name      string
		opt       WANOptions
		state     WANState
		source    string
		routerWAN string
		detail    bool
	}{
		{"typed public", WANOptions{Typed: " 198.51.100.4 "}, WANOK, "typed", "198.51.100.4", false},
		{"typed cgnat", WANOptions{Typed: "100.72.1.1"}, WANCGNAT, "typed", "100.72.1.1", false},
		{"typed double nat", WANOptions{Typed: "192.168.0.10"}, WANDoubleNAT, "typed", "192.168.0.10", false},
		{"router cgnat", WANOptions{Router: fakeRouter(t, cgnat.port())}, WANCGNAT, "natpmp", "100.64.20.30", false},
		{"router public", WANOptions{Router: fakeRouter(t, public.port())}, WANOK, "natpmp", "203.0.113.77", false},
		{"no answer", WANOptions{Router: fakeRouter(t, quietUDP(t).Port), Timeout: 2 * time.Second}, WANUnknown, "none", "", true},
		{"test mode refuses the real router", WANOptions{}, WANUnknown, "none", "", true},
		{"test mode refuses a LAN gateway", WANOptions{Router: portmap.Options{Gateways: []netip.Addr{netip.MustParseAddr("192.0.2.1")}, Routers: loopback, SSDPAddr: "127.0.0.1:9"}}, WANUnknown, "none", "", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			start := time.Now()
			r, err := QuickWAN(context.Background(), c.opt)
			if err != nil {
				t.Fatal(err)
			}
			if r.State != c.state || r.Source != c.source || r.RouterWAN != c.routerWAN || (r.Detail != "") != c.detail {
				t.Fatalf("report = %+v", r)
			}
			if r.Advice != c.state.Advice() {
				t.Fatalf("advice %q", r.Advice)
			}
			if strings.HasPrefix(c.name, "test mode") && time.Since(start) > 100*time.Millisecond {
				t.Fatalf("took %v: asked a router", time.Since(start))
			}
		})
	}
	if lifetimes, _, asked := cgnat.seen(); len(lifetimes) != 0 || asked == 0 {
		t.Fatalf("the router was asked %d times and mapped %v; want only read-only queries", asked, lifetimes)
	}
	for _, typed := range []string{"router.example.org", "2001:db8::1", "300.1.1.1"} {
		if _, err := QuickWAN(context.Background(), WANOptions{Typed: typed}); !errors.Is(err, ErrBadAddress) {
			t.Errorf("QuickWAN(typed %q) err = %v", typed, err)
		}
	}
}

func TestLANAddresses(t *testing.T) {
	ipnet := func(s string) *net.IPNet {
		ip, n, err := net.ParseCIDR(s)
		if err != nil {
			t.Fatal(err)
		}
		n.IP = ip
		return n
	}
	mac, _ := net.ParseMAC("02:00:5e:10:00:01")
	up := net.FlagUp | net.FlagBroadcast
	in := []ifaceAddrs{
		{net.Interface{Name: "lo", Flags: net.FlagUp | net.FlagLoopback}, []net.Addr{ipnet("127.0.0.1/8")}},
		{net.Interface{Name: "docker0", Flags: up}, []net.Addr{ipnet("172.17.0.1/16")}},
		{net.Interface{Name: "eth0", Flags: up, HardwareAddr: mac}, []net.Addr{ipnet("192.168.50.23/24"), ipnet("fe80::1/64"), ipnet("169.254.4.4/16")}},
		{net.Interface{Name: "eth1", Flags: 0}, []net.Addr{ipnet("10.9.9.9/24")}},
		{net.Interface{Name: "tun0", Flags: up}, []net.Addr{ipnet("198.51.100.200/32")}},
	}
	got := lanAddresses(in, []netip.Addr{netip.MustParseAddr("192.168.50.1")})
	if len(got) != 3 {
		t.Fatalf("got %+v", got)
	}
	first := got[0]
	if first.Interface != "eth0" || first.IP.String() != "192.168.50.23" || first.Prefix.String() != "192.168.50.0/24" ||
		first.MAC != "02:00:5e:10:00:01" || first.Gateway.String() != "192.168.50.1" {
		t.Fatalf("first = %+v", first)
	}
	if got[1].Interface != "docker0" || got[1].Gateway.IsValid() || got[2].Interface != "tun0" {
		t.Fatalf("order = %+v", got)
	}
	// The real call works here too, whatever the machine has.
	if _, err := LANAddresses(); err != nil {
		t.Fatal(err)
	}
}

func TestRouterAdminURL(t *testing.T) {
	if got := RouterAdminURL(netip.MustParseAddr("192.168.0.1")); got != "http://192.168.0.1/" {
		t.Fatal(got)
	}
	if got := RouterAdminURL(netip.MustParseAddr("fd00::1")); got != "http://[fd00::1]/" {
		t.Fatal(got)
	}
	if RouterAdminURL(netip.Addr{}) != "" {
		t.Fatal("invalid gateway")
	}
}

// testCA makes a CA and a leaf certificate for host, as Caddy's internal CA would.
func testCA(t *testing.T, host string) (*x509.CertPool, tls.Certificate) {
	t.Helper()
	caKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	caTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Test Local CA"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	ca, _ := x509.ParseCertificate(caDER)
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	leafTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: host}, DNSNames: []string{host},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(12 * time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leafTmpl, ca, &key.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(ca)
	return pool, tls.Certificate{Certificate: [][]byte{leafDER, caDER}, PrivateKey: key}
}

// fakeCaddy serves /healthcheck over TLS on an ephemeral loopback port, answering status for
// requests whose SNI and Host are host.
func fakeCaddy(t *testing.T, host string, cert tls.Certificate, status int) int {
	t.Helper()
	ln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{cert}})
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/healthcheck" || r.Host != host || r.TLS == nil || r.TLS.ServerName != host {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(status)
		w.Write([]byte("{}"))
	})}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	return ln.Addr().(*net.TCPAddr).Port
}

func TestLocalTLSAndHairpin(t *testing.T) {
	t.Setenv("IKEMEN_HOST_TEST", "1")
	const host = "creator.ikemen.test"
	pool, cert := testCA(t, host)
	ok := fakeCaddy(t, host, cert, http.StatusOK)
	down := fakeCaddy(t, host, cert, http.StatusBadGateway)
	closed := func() int {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		p := ln.Addr().(*net.TCPAddr).Port
		ln.Close()
		return p
	}()
	lo := net.ParseIP("127.0.0.1")
	type check func() (TLSResult, error)
	for _, c := range []struct {
		name     string
		run      check
		stage    string // "" = success
		verified bool
	}{
		{"local, CA known", func() (TLSResult, error) { return LocalTLS(context.Background(), host, ok, TLSOptions{RootCAs: pool}) }, "", true},
		{"local, CA unknown, not required", func() (TLSResult, error) { return LocalTLS(context.Background(), host, ok, TLSOptions{}) }, "", false},
		{"hairpin, CA known", func() (TLSResult, error) {
			return Hairpin(context.Background(), lo, host, ok, TLSOptions{RootCAs: pool, Verify: true})
		}, "", true},
		{"hairpin, certificate required", func() (TLSResult, error) {
			return Hairpin(context.Background(), lo, host, ok, TLSOptions{Verify: true})
		}, "verify", false},
		{"hairpin, other name", func() (TLSResult, error) {
			return Hairpin(context.Background(), lo, "volunteer.ikemen.test", ok, TLSOptions{RootCAs: pool, Verify: true})
		}, "verify", false},
		{"Nakama down behind Caddy", func() (TLSResult, error) {
			return LocalTLS(context.Background(), host, down, TLSOptions{RootCAs: pool})
		}, "http", true},
		{"nothing listening (no NAT loopback)", func() (TLSResult, error) {
			return Hairpin(context.Background(), lo, host, closed, TLSOptions{})
		}, "connect", false},
		{"test mode: no public address dialled", func() (TLSResult, error) {
			return Hairpin(context.Background(), net.ParseIP("192.0.2.1"), host, ok, TLSOptions{})
		}, "connect", false},
		{"test mode: no production port", func() (TLSResult, error) {
			return LocalTLS(context.Background(), host, 8443, TLSOptions{})
		}, "connect", false},
		{"no address", func() (TLSResult, error) { return Hairpin(context.Background(), nil, host, ok, TLSOptions{}) }, "connect", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			res, err := c.run()
			var ce *CheckError
			switch {
			case c.stage == "" && err != nil:
				t.Fatalf("err = %v", err)
			case c.stage != "" && (!errors.As(err, &ce) || ce.Stage != c.stage):
				t.Fatalf("err = %v, want stage %s", err, c.stage)
			}
			if res.CertVerified != c.verified {
				t.Fatalf("verified = %v (%s)", res.CertVerified, res.CertError)
			}
			if c.stage == "" && (res.Status != 200 || res.Issuer == "" || res.NotAfter.IsZero()) {
				t.Fatalf("result = %+v", res)
			}
		})
	}
}

func TestForwardsAndTexts(t *testing.T) {
	lan := netip.MustParseAddr("192.168.0.20")
	f := Forwards(lan, 18443, 443, 17363)
	if len(f) != 2 || f[0].Protocol != "tcp" || f[0].ExternalPort != 443 || f[0].InternalPort != 18443 || !f[0].Required ||
		f[1].Protocol != "udp" || f[1].ExternalPort != 17363 || f[1].InternalPort != 17363 || f[1].Required {
		t.Fatalf("forwards = %+v", f)
	}
	if f := Forwards(lan, 18443, 18444, 0); len(f) != 1 || f[0].ExternalPort != 18444 {
		t.Fatalf("forwards without the relay = %+v", f)
	}
	text := DHCPReservationText(lan, "02:00:5e:10:00:01")
	if !strings.Contains(text, "reserve 192.168.0.20 for this computer (02:00:5e:10:00:01)") {
		t.Fatal(text)
	}
	if len(BrandHints) < 8 {
		t.Fatal("brand hints")
	}
}

func TestPortMapper(t *testing.T) {
	t.Setenv("IKEMEN_HOST_TEST", "1")
	f := newFakeNATPMP(t, "203.0.113.90")
	p := &PortMapper{
		Requests: []PortRequest{{"tcp", 40443, 18443}, {"udp", 17363, 17363}},
		Router:   fakeRouter(t, f.port()),
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- p.Run(ctx) }()
	deadline := time.Now().Add(5 * time.Second)
	for {
		st := p.Status()
		if st[0].Mapped && st[1].Mapped {
			if st[0].Method != "natpmp" || st[0].ExternalIP != "203.0.113.90" {
				t.Fatalf("status = %+v", st)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("not mapped: %+v", st)
		}
		time.Sleep(20 * time.Millisecond)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	lifetimes, ops, _ := f.seen()
	if len(lifetimes) != 4 || lifetimes[2] != 0 || lifetimes[3] != 0 || ops[0] != 2 || ops[1] != 1 {
		t.Fatalf("lifetimes %v, opcodes %v: want two mappings (TCP, UDP) and their removal", lifetimes, ops)
	}
}

func TestPortMapperReportsAnotherPort(t *testing.T) {
	t.Setenv("IKEMEN_HOST_TEST", "1")
	for _, c := range []struct {
		name string
		req  PortRequest
		want string
	}{
		{"external port named", PortRequest{"tcp", 40443, 18443}, "offered port 41000 instead of 40443"},
		// No external port: the internal one, and only that one.
		{"external port 0", PortRequest{"udp", 0, 17363}, "offered port 41000 instead of 17363"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFakeNATPMP(t, "203.0.113.91")
			f.mu.Lock()
			f.grantPort = 41000
			f.mu.Unlock()
			p := &PortMapper{Requests: []PortRequest{c.req}, Router: fakeRouter(t, f.port()), RetryEvery: time.Hour}
			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan error, 1)
			go func() { done <- p.Run(ctx) }()
			deadline := time.Now().Add(5 * time.Second)
			for p.Status()[0].Problem == "" {
				if time.Now().After(deadline) {
					t.Fatal("no result")
				}
				time.Sleep(20 * time.Millisecond)
			}
			cancel()
			<-done
			st := p.Status()[0]
			if st.Mapped || st.Problem != "other_port" || !strings.Contains(st.Message, c.want) {
				t.Fatalf("status = %+v", st)
			}
			if lifetimes, _, _ := f.seen(); len(lifetimes) != 2 || lifetimes[1] != 0 {
				t.Fatalf("lifetimes %v: want the mapping removed at once", lifetimes)
			}
		})
	}
}

func TestPortMapperRefusesTheRealRouterInTestMode(t *testing.T) {
	t.Setenv("IKEMEN_HOST_TEST", "1")
	p := &PortMapper{Requests: []PortRequest{{"tcp", 443, 18443}}}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if err := p.Run(ctx); err != nil {
		t.Fatal(err)
	}
	if st := p.Status()[0]; st.Problem != "test_mode" || st.Mapped {
		t.Fatalf("status = %+v", st)
	}
}

func TestDescribeMapError(t *testing.T) {
	r := PortRequest{"tcp", 443, 18443}
	for _, c := range []struct {
		err     error
		problem string
		text    string
	}{
		{&portmap.PortTakenError{Method: "upnp", Protocol: "tcp", ExternalPort: 443, InternalClient: "192.168.0.7", InternalPort: 443}, "taken", "Port 443 is already forwarded to 192.168.0.7:443"},
		{&portmap.PortTakenError{Method: "upnp", Protocol: "tcp", ExternalPort: 443}, "taken", "another device"},
		{&portmap.PortMismatchError{Method: "natpmp", Protocol: "tcp", Requested: 443, Granted: 1443}, "other_port", "offered port 1443 instead of 443"},
		{portmap.ErrNoRouter, "no_router", "1024 and up"},
	} {
		problem, text := describeMapError(r, errors.Join(portmap.ErrNoRouter, c.err))
		if problem != c.problem || !strings.Contains(text, c.text) {
			t.Errorf("describeMapError(%v) = %s, %q", c.err, problem, text)
		}
	}
}
