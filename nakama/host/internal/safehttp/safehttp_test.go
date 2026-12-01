package safehttp

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
)

func TestCheckAddr(t *testing.T) {
	tests := []struct {
		ip           string
		blocked      bool
		blockedTestM bool // with allowPrivate (test mode: loopback only)
	}{
		{"203.0.113.7", false, false},
		{"8.8.4.4", false, false},
		{"2606:4700::1111", false, false},
		{"127.0.0.1", true, false},
		{"127.8.9.10", true, false},
		{"10.1.2.3", true, true},
		{"172.16.0.1", true, true},
		{"172.31.255.255", true, true},
		{"172.32.0.1", false, false},
		{"192.168.1.1", true, true},
		{"169.254.169.254", true, true},
		{"100.64.0.1", true, true},
		{"100.127.255.255", true, true},
		{"100.128.0.1", false, false},
		{"0.0.0.0", true, true},
		{"224.0.0.251", true, true},
		{"255.255.255.255", true, true},
		{"::1", true, false},
		{"::", true, true},
		{"fe80::1", true, true},
		{"fd12:3456::1", true, true},
		{"ff02::1", true, true},
		{"::ffff:192.168.1.1", true, true},
		{"::ffff:127.0.0.1", true, false},
		{"::ffff:203.0.113.7", false, false},
		{"64:ff9b::a00:1", true, true},       // NAT64 form of 10.0.0.1
		{"2002:c0a8:101::1", true, true},     // 6to4 form of 192.168.1.1
		{"64:ff9b::7f00:1", true, false},     // NAT64 form of 127.0.0.1
		{"64:ff9b:1::cb00:7107", true, true}, // local-use NAT64
		{"::7f00:1", true, true},             // IPv4-compatible 127.0.0.1
		{"::cb00:7107", true, true},          // IPv4-compatible, deprecated
		{"2002:cb00:7107::1", false, false},
	}
	for _, tc := range tests {
		ip := netip.MustParseAddr(tc.ip)
		if err := checkAddr(ip, false); (err != nil) != tc.blocked {
			t.Errorf("checkAddr(%s) = %v, want blocked=%v", tc.ip, err, tc.blocked)
		} else if err != nil && !errors.Is(err, ErrBlockedAddress) {
			t.Errorf("checkAddr(%s) = %v, not ErrBlockedAddress", tc.ip, err)
		}
		if err := checkAddr(ip, true); (err != nil) != tc.blockedTestM {
			t.Errorf("checkAddr(%s, allowPrivate) = %v, want blocked=%v", tc.ip, err, tc.blockedTestM)
		}
	}
}

func TestControlChecksConnectedAddress(t *testing.T) {
	ctl := controlFunc(false)
	for _, a := range []string{"127.0.0.1:443", "[::1]:443", "192.168.0.10:8443", "[::ffff:10.0.0.1]:443", "garbage"} {
		if err := ctl("tcp", a, nil); !errors.Is(err, ErrBlockedAddress) {
			t.Errorf("Control(%s) = %v", a, err)
		}
	}
	if err := ctl("tcp", "203.0.113.7:443", nil); err != nil {
		t.Errorf("Control(public) = %v", err)
	}
}

func TestCheckURL(t *testing.T) {
	tests := []struct {
		url  string
		ok   bool
		warn bool
	}{
		{"https://game.example.org/.well-known/ikemen/servers.json", true, false},
		{"https://game.example.org:443/x", true, false},
		{"https://GAME.Example.org./x", true, false},
		{"https://game.example.org:8443/x", true, true},
		{"https://game.example.org:1024/x", true, true},
		{"https://game.example.org:65535/x", true, true},
		{"https://game.example.org:1023/x", false, false},
		{"https://game.example.org:22/x", false, false},
		{"https://game.example.org:0/x", false, false},
		{"https://game.example.org:70000/x", false, false},
		{"http://game.example.org/x", false, false},
		{"ftp://game.example.org/x", false, false},
		{"https://user:pw@game.example.org/x", false, false},
		{"https://localhost/x", false, false},
		{"https://a.localhost/x", false, false},
		{"https://127.0.0.1/x", false, false},
		{"https://[::1]/x", false, false},
		{"https://10.0.0.2/x", false, false},
		{"https://203.0.113.7/x", true, false},
		{"https:///x", false, false},
		{"https://bad_host!.example.org/x", false, false},
		{"https://" + strings.Repeat("a", 2100) + ".org/", false, false},
		{"not a url at all", false, false},
	}
	for _, tc := range tests {
		warn, err := CheckURL(tc.url)
		if (err == nil) != tc.ok || (warn != "") != tc.warn {
			t.Errorf("CheckURL(%.60s) = %q, %v; want ok=%v warn=%v", tc.url, warn, err, tc.ok, tc.warn)
		}
		if err != nil && !errors.Is(err, ErrBadURL) {
			t.Errorf("CheckURL(%.60s) error %v is not ErrBadURL", tc.url, err)
		}
	}
}

func newTLSServer(t *testing.T, h http.HandlerFunc) *httptest.Server {
	t.Helper()
	srv := httptest.NewTLSServer(h)
	t.Cleanup(srv.Close)
	return srv
}

func TestRebindingRefusedAtDial(t *testing.T) {
	srv := newTLSServer(t, func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "ok") })
	_, port, _ := net.SplitHostPort(srv.Listener.Addr().String())
	var lookups atomic.Int32
	c := NewClient(Options{
		RootCAs: srv.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs,
		Lookup: func(ctx context.Context, host string) ([]netip.Addr, error) {
			if lookups.Add(1) == 1 {
				return []netip.Addr{netip.MustParseAddr("203.0.113.7")}, nil // public first
			}
			return []netip.Addr{netip.MustParseAddr("10.0.0.5")}, nil // then rebound to the LAN
		},
		// Stand-in for the internet: the "public" address reaches the test server.
		dial: func(ctx context.Context, network, addr string) (net.Conn, error) {
			if !strings.HasPrefix(addr, "203.0.113.7:") {
				t.Errorf("dialed %s", addr)
			}
			return (&net.Dialer{}).DialContext(ctx, network, srv.Listener.Addr().String())
		},
	})
	u := "https://example.com:" + port + "/"
	req, _ := http.NewRequest("GET", u, nil)
	req.Close = true // force a new connection for the next request
	resp, err := c.Do(req)
	if err != nil {
		t.Fatalf("first request: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(body) != "ok" {
		t.Fatalf("body %q", body)
	}
	_, err = c.Get(u)
	if !errors.Is(err, ErrBlockedAddress) {
		t.Fatalf("rebound request = %v, want ErrBlockedAddress", err)
	}
}

func TestLoopbackRefusedUnlessTestMode(t *testing.T) {
	srv := newTLSServer(t, func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "ok") })
	pool := srv.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs
	_, port, _ := net.SplitHostPort(srv.Listener.Addr().String())
	// A name that resolves to loopback is refused before connecting.
	c := NewClient(Options{RootCAs: pool, Lookup: func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
	}})
	if _, err := c.Get("https://example.com:" + port + "/"); !errors.Is(err, ErrBlockedAddress) {
		t.Fatalf("loopback by name = %v", err)
	}
	// An IP literal URL is refused by the URL check.
	if _, err := c.Get(srv.URL); !errors.Is(err, ErrBadURL) {
		t.Fatalf("loopback literal = %v", err)
	}
	// Test mode reaches the local test server.
	tc := NewClient(Options{AllowPrivate: true, RootCAs: pool})
	resp, err := tc.Get(srv.URL)
	if err != nil {
		t.Fatalf("test mode: %v", err)
	}
	resp.Body.Close()
	if _, err := tc.Get(strings.Replace(srv.URL, "https:", "http:", 1)); !errors.Is(err, ErrBadURL) {
		t.Fatalf("http in test mode = %v", err)
	}
}

func TestRedirectAndSizeLimits(t *testing.T) {
	big := strings.Repeat("x", 3000)
	srv := newTLSServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/redirect":
			http.Redirect(w, r, "/small", http.StatusFound)
		case "/small":
			io.WriteString(w, "small")
		case "/exact":
			io.WriteString(w, big[:1000])
		case "/big-length":
			w.Header().Set("Content-Length", fmt.Sprint(len(big)))
			io.WriteString(w, big)
		case "/big-chunked":
			w.(http.Flusher).Flush() // no Content-Length
			io.WriteString(w, big)
		}
	})
	c := NewClient(Options{AllowPrivate: true, MaxBody: 1000,
		RootCAs: srv.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs})
	if _, err := c.Get(srv.URL + "/redirect"); !errors.Is(err, ErrRedirect) {
		t.Fatalf("redirect = %v", err)
	}
	get := func(path string) ([]byte, error) {
		resp, err := c.Get(srv.URL + path)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		return io.ReadAll(resp.Body)
	}
	if b, err := get("/exact"); err != nil || len(b) != 1000 {
		t.Fatalf("exactly at the limit: %d %v", len(b), err)
	}
	if _, err := get("/big-length"); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("big with length = %v", err)
	}
	if _, err := get("/big-chunked"); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("big chunked = %v", err)
	}
	if b, err := get("/small"); err != nil || string(b) != "small" {
		t.Fatalf("small = %q %v", b, err)
	}
}

func TestNoProxy(t *testing.T) {
	t.Setenv("HTTPS_PROXY", "http://proxy.example.org:3128")
	c := Client(false)
	if c.Transport.(*transport).base.(*http.Transport).Proxy != nil {
		t.Fatal("client uses a proxy")
	}
}

func TestRedactURL(t *testing.T) {
	const tok = "0a1b2c3d-secret-token"
	ue := &url.Error{Op: "Get", URL: "https://www.duckdns.org/update?domains=x&token=" + tok,
		Err: errors.New("dial tcp: connection refused")}
	got := RedactURL(ue)
	if strings.Contains(got.Error(), tok) || !strings.Contains(got.Error(), "https://www.duckdns.org/update") {
		t.Fatalf("RedactURL(url.Error) = %v", got)
	}
	var ue2 *url.Error
	if !errors.As(got, &ue2) {
		t.Fatal("redacted error is no longer a *url.Error")
	}
	wrapped := fmt.Errorf("update failed: %w", ue)
	got = RedactURL(wrapped)
	if strings.Contains(got.Error(), tok) || !errors.Is(got, ue) {
		t.Fatalf("RedactURL(wrapped) = %v", got)
	}
	plain := errors.New("no URL here")
	if RedactURL(plain) != plain || RedactURL(nil) != nil {
		t.Fatal("RedactURL changed an error without URLs")
	}
	for in, want := range map[string]string{
		"GET https://a.example.org/x?token=abc failed": "GET https://a.example.org/x failed",
		"see https://u:pw@a.example.org/p#frag now":    "see https://a.example.org/p now",
		`"https://a.example.org/?q=1" and http://b/?z`: `"https://a.example.org/" and http://b/`,
	} {
		if got := StripQueries(in); got != want {
			t.Errorf("StripQueries(%q) = %q, want %q", in, got, want)
		}
	}
}
