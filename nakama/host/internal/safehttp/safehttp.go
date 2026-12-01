// Package safehttp is the HTTP client for every request to a host named by an invite, a list or
// a reply (spec §2.4.4, §6.2 2(e)). It refuses non-https URLs, odd ports, redirects, proxies and
// oversized responses, and checks the address it actually connects to on every dial, after DNS
// resolution, so DNS rebinding and a host re-pointed at a private address are refused.
package safehttp

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// DefaultMaxBody caps response bodies when Options.MaxBody is zero.
const DefaultMaxBody = 1 << 20

var (
	// ErrBlockedAddress is returned (wrapped) when a connection would reach a loopback, private,
	// link-local, shared (100.64/10), multicast, unspecified or reserved address.
	ErrBlockedAddress = errors.New("safehttp: address not allowed")
	// ErrRedirect is returned when a server answers with a redirect.
	ErrRedirect = errors.New("safehttp: redirects are not followed")
	// ErrTooLarge is returned while reading a response body larger than the limit.
	ErrTooLarge = errors.New("safehttp: response too large")
	// ErrBadURL is returned (wrapped) by CheckURL and by requests to URLs it refuses.
	ErrBadURL = errors.New("safehttp: URL not allowed")
)

// Options configures NewClient.
type Options struct {
	AllowPrivate bool           // test mode: also allow loopback addresses (127/8, ::1), nothing else
	RootCAs      *x509.CertPool // nil: the system roots (tests pass their test CA)
	MaxBody      int64          // response cap in bytes; 0 means DefaultMaxBody
	Timeout      time.Duration  // whole request; 0 means 30 s

	// Lookup resolves a host name (default net.DefaultResolver.LookupNetIP). Tests use it to
	// simulate DNS rebinding.
	Lookup func(ctx context.Context, host string) ([]netip.Addr, error)
	// dial replaces the final TCP dial in tests; the address check runs before it.
	dial func(ctx context.Context, network, addr string) (net.Conn, error)
}

// Client returns a client for hosts named by codes, lists and replies. allowPrivate is only for
// test mode (IKEMEN_HOST_TEST=1, local test servers): it lets loopback addresses through, while
// LAN, link-local and the other blocked ranges stay blocked (spec §6.2 2(e)).
func Client(allowPrivate bool) *http.Client {
	return NewClient(Options{AllowPrivate: allowPrivate})
}

// NewClient returns a client with the given options.
func NewClient(o Options) *http.Client {
	if o.MaxBody <= 0 {
		o.MaxBody = DefaultMaxBody
	}
	if o.Timeout <= 0 {
		o.Timeout = 30 * time.Second
	}
	if o.Lookup == nil {
		o.Lookup = func(ctx context.Context, host string) ([]netip.Addr, error) {
			return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		}
	}
	d := &dialer{o: o, net: &net.Dialer{
		Timeout:   10 * time.Second,
		KeepAlive: 30 * time.Second,
		Control:   controlFunc(o.AllowPrivate),
	}}
	tr := &http.Transport{
		Proxy:                  nil, // a proxy would connect on our behalf, past the address check
		DialContext:            d.dialContext,
		TLSClientConfig:        &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: o.RootCAs},
		ForceAttemptHTTP2:      true,
		MaxIdleConns:           16,
		IdleConnTimeout:        60 * time.Second,
		TLSHandshakeTimeout:    10 * time.Second,
		ResponseHeaderTimeout:  15 * time.Second,
		MaxResponseHeaderBytes: 64 << 10,
	}
	return &http.Client{
		Transport: &transport{base: tr, o: o},
		Timeout:   o.Timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return ErrRedirect
		},
	}
}

// transport checks every request's URL and caps every response body.
type transport struct {
	base http.RoundTripper
	o    Options
}

func (t *transport) RoundTrip(req *http.Request) (*http.Response, error) {
	if _, err := checkURL(req.URL, t.o.AllowPrivate); err != nil {
		if req.Body != nil {
			req.Body.Close()
		}
		return nil, err
	}
	resp, err := t.base.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	if resp.ContentLength > t.o.MaxBody {
		resp.Body.Close()
		return nil, fmt.Errorf("%w (%d bytes)", ErrTooLarge, resp.ContentLength)
	}
	resp.Body = &limitedBody{rc: resp.Body, left: t.o.MaxBody}
	return resp, nil
}

type limitedBody struct {
	rc   io.ReadCloser
	left int64
}

func (b *limitedBody) Read(p []byte) (int, error) {
	if b.left <= 0 {
		// At the limit: anything more is an oversized response.
		var one [1]byte
		n, err := b.rc.Read(one[:])
		if n > 0 {
			return 0, ErrTooLarge
		}
		return 0, err
	}
	if int64(len(p)) > b.left {
		p = p[:b.left]
	}
	n, err := b.rc.Read(p)
	b.left -= int64(n)
	return n, err
}

func (b *limitedBody) Close() error { return b.rc.Close() }

type dialer struct {
	o   Options
	net *net.Dialer
}

// dialContext resolves the host itself, checks each address, and dials the address (not the
// name), so the address checked is the address used. Control checks it once more at connect.
func (d *dialer) dialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	var addrs []netip.Addr
	if ip, err := netip.ParseAddr(host); err == nil {
		addrs = []netip.Addr{ip}
	} else {
		addrs, err = d.o.Lookup(ctx, host)
		if err != nil {
			return nil, err
		}
		if len(addrs) == 0 {
			return nil, fmt.Errorf("safehttp: %s has no addresses", host)
		}
	}
	dial := d.net.DialContext
	if d.o.dial != nil {
		dial = d.o.dial
	}
	var firstErr error
	for _, ip := range addrs {
		if err := checkAddr(ip, d.o.AllowPrivate); err != nil {
			if firstErr == nil {
				firstErr = fmt.Errorf("safehttp: %s: %w", host, err)
			}
			continue
		}
		c, err := dial(ctx, network, net.JoinHostPort(ip.Unmap().String(), port))
		if err == nil {
			return c, nil
		}
		if firstErr == nil {
			firstErr = err
		}
	}
	return nil, firstErr
}

func controlFunc(allowPrivate bool) func(network, address string, c syscall.RawConn) error {
	return func(network, address string, _ syscall.RawConn) error {
		ap, err := netip.ParseAddrPort(address)
		if err != nil {
			return fmt.Errorf("%w: %s", ErrBlockedAddress, address)
		}
		return checkAddr(ap.Addr(), allowPrivate)
	}
}

var blockedPrefixes = func() []netip.Prefix {
	var out []netip.Prefix
	for _, s := range []string{
		"0.0.0.0/8",      // "this network"
		"10.0.0.0/8",     // RFC 1918
		"100.64.0.0/10",  // shared address space (CGNAT)
		"127.0.0.0/8",    // loopback
		"169.254.0.0/16", // link-local
		"172.16.0.0/12",  // RFC 1918
		"192.0.0.0/24",   // IETF protocol assignments
		"192.168.0.0/16", // RFC 1918
		"198.18.0.0/15",  // benchmarking
		"224.0.0.0/4",    // multicast
		"240.0.0.0/4",    // reserved, broadcast
		"::/96",          // unspecified, loopback and the deprecated IPv4-compatible form
		"fc00::/7",       // unique local
		"fe80::/10",      // link-local
		"fec0::/10",      // site-local (deprecated)
		"ff00::/8",       // multicast
		"100::/64",       // discard
		"64:ff9b:1::/48", // local-use NAT64 (RFC 8215): reaches IPv4 through a local translator
	} {
		out = append(out, netip.MustParsePrefix(s))
	}
	return out
}()

var (
	nat64Prefix = netip.MustParsePrefix("64:ff9b::/96")
	sixToFour   = netip.MustParsePrefix("2002::/16")
	// testModeAllowed is what AllowPrivate lets through: loopback only (spec §6.2 2(e)), so a
	// test run can never reach the LAN or the router.
	testModeAllowed = []netip.Prefix{
		netip.MustParsePrefix("127.0.0.0/8"), netip.MustParsePrefix("::1/128"),
	}
)

// checkAddr refuses addresses that are not public unicast. IPv4-mapped, NAT64 and 6to4 forms
// are checked by the IPv4 address they carry. With allowPrivate, loopback addresses pass (test
// mode); RFC 1918, ULA and the rest stay blocked.
func checkAddr(ip netip.Addr, allowPrivate bool) error {
	ip = ip.Unmap().WithZone("")
	if !ip.IsValid() {
		return ErrBlockedAddress
	}
	if ip.Is6() {
		b := ip.As16()
		switch {
		case nat64Prefix.Contains(ip):
			return checkAddr(netip.AddrFrom4([4]byte{b[12], b[13], b[14], b[15]}), allowPrivate)
		case sixToFour.Contains(ip):
			return checkAddr(netip.AddrFrom4([4]byte{b[2], b[3], b[4], b[5]}), allowPrivate)
		}
	}
	if allowPrivate {
		for _, p := range testModeAllowed {
			if p.Contains(ip) {
				return nil
			}
		}
	}
	for _, p := range blockedPrefixes {
		if p.Contains(ip) {
			return fmt.Errorf("%w: %s", ErrBlockedAddress, ip)
		}
	}
	return nil
}

// CheckURL checks a URL named by an invite, a list or a reply: https, no user info, a host
// name (or a public IP literal), and port 443 or 1024-65535. A port other than 443 is allowed
// with a warning for the creator's report.
func CheckURL(u string) (warn string, err error) {
	if len(u) > 2048 {
		return "", fmt.Errorf("%w: longer than 2048 characters", ErrBadURL)
	}
	p, err := url.Parse(u)
	if err != nil {
		return "", fmt.Errorf("%w: %s", ErrBadURL, RedactURL(err))
	}
	return checkURL(p, false)
}

func checkURL(p *url.URL, allowPrivate bool) (warn string, err error) {
	bad := func(why string) (string, error) { return "", fmt.Errorf("%w: %s", ErrBadURL, why) }
	if p.Scheme != "https" {
		return bad("only https is allowed")
	}
	if p.User != nil {
		return bad("user names and passwords in URLs are not allowed")
	}
	if p.Opaque != "" {
		return bad("malformed URL")
	}
	host := p.Hostname()
	if host == "" {
		return bad("no host")
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		if err := checkAddr(ip, allowPrivate); err != nil {
			return bad(err.Error())
		}
	} else {
		lh := strings.ToLower(strings.TrimSuffix(host, "."))
		if !allowPrivate && (lh == "localhost" || strings.HasSuffix(lh, ".localhost")) {
			return bad("local host names are not allowed")
		}
		if !validHostName(lh) {
			return bad("malformed host name")
		}
	}
	if ps := p.Port(); ps != "" {
		port, err := strconv.Atoi(ps)
		if err != nil || port < 1 || port > 65535 {
			return bad("malformed port")
		}
		if port != 443 {
			if port < 1024 {
				return bad(fmt.Sprintf("port %d is not allowed (use 443 or 1024-65535)", port))
			}
			return fmt.Sprintf("unusual port %d (not 443)", port), nil
		}
	}
	return "", nil
}

var hostLabelRE = regexp.MustCompile(`^[a-z0-9_]([a-z0-9_-]{0,61}[a-z0-9_])?$`)

func validHostName(h string) bool {
	if len(h) == 0 || len(h) > 253 {
		return false
	}
	for _, l := range strings.Split(h, ".") {
		if !hostLabelRE.MatchString(l) {
			return false
		}
	}
	return true
}

var urlQueryRE = regexp.MustCompile(`([a-zA-Z][a-zA-Z0-9+.-]*://[^\s?#"'<>]*)[?#][^\s"'<>]*`)

// StripQueries removes the query string and fragment from every URL in s, and the user info
// before a host. The DuckDNS token travels in a query, so logs and errors pass through this.
func StripQueries(s string) string {
	s = urlQueryRE.ReplaceAllString(s, "$1")
	return userInfoRE.ReplaceAllString(s, "$1")
}

var userInfoRE = regexp.MustCompile(`([a-zA-Z][a-zA-Z0-9+.-]*://)[^\s/@"'<>]*@`)

// RedactURL returns err with the query, fragment and user info removed from any URL in its
// message, so a *url.Error never prints a token. nil stays nil.
func RedactURL(err error) error {
	if err == nil {
		return nil
	}
	var ue *url.Error
	if errors.As(err, &ue) && ue == err {
		inner := ue.Err
		if inner != nil && StripQueries(inner.Error()) != inner.Error() {
			inner = redactedError{inner}
		}
		return &url.Error{Op: ue.Op, URL: StripQueries(ue.URL), Err: inner}
	}
	msg := err.Error()
	if clean := StripQueries(msg); clean != msg {
		return redactedError{err}
	}
	return err
}

// redactedError prints the wrapped error without URL queries; errors.Is/As still see it.
type redactedError struct{ err error }

func (e redactedError) Error() string {
	if e.err == nil {
		return ""
	}
	return StripQueries(e.err.Error())
}
func (e redactedError) Unwrap() error { return e.err }
