package cli

import (
	"context"
	"crypto/x509"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strings"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/safehttp"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/store"
)

// Test-mode settings of the safe client (spec §7): they are read only when IKEMEN_HOST_TEST=1,
// map *.ikemen.test names to loopback addresses and trust test CAs (Caddy's local CA), so two
// instances on one computer reach each other without any real DNS or ACME.
const (
	// TestResolveEnv is "name=addr,name=addr" for names under .ikemen.test and loopback
	// addresses only.
	TestResolveEnv = "IKEMEN_HOST_TEST_RESOLVE"
	// TestCAEnv lists PEM files of CAs to trust (separated like PATH); missing files are skipped,
	// so a CA that appears later is picked up by the next client.
	TestCAEnv = "IKEMEN_HOST_TEST_CA"
)

// SafeClient returns the client for every request to a host that a code, a list or a reply
// names: safehttp's (https only, the address checked at every dial, no redirects, capped
// answers). In test mode it also allows loopback addresses and honours the test settings.
func SafeClient() *http.Client {
	if !store.TestMode() {
		return safehttp.Client(false)
	}
	opt := safehttp.Options{AllowPrivate: true, RootCAs: testRoots()}
	if m := testResolve(); len(m) > 0 {
		opt.Lookup = func(ctx context.Context, host string) ([]netip.Addr, error) {
			if a, ok := m[strings.ToLower(strings.TrimSuffix(host, "."))]; ok {
				return []netip.Addr{a}, nil
			}
			if strings.HasSuffix(strings.ToLower(host), ".ikemen.test") {
				return nil, fmt.Errorf("test mode: %s is not in %s", host, TestResolveEnv)
			}
			return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		}
	}
	return safehttp.NewClient(opt)
}

func testResolve() map[string]netip.Addr {
	m := map[string]netip.Addr{}
	for _, kv := range strings.Split(os.Getenv(TestResolveEnv), ",") {
		name, addr, ok := strings.Cut(strings.TrimSpace(kv), "=")
		if !ok {
			continue
		}
		name = strings.ToLower(name)
		ip, err := netip.ParseAddr(addr)
		if err != nil || !ip.IsLoopback() || !strings.HasSuffix(name, ".ikemen.test") {
			continue
		}
		m[name] = ip
	}
	return m
}

// testRoots is the system roots plus the test CAs (nil when none is named).
func testRoots() *x509.CertPool {
	var files []string
	for _, f := range filepath.SplitList(os.Getenv(TestCAEnv)) {
		if f != "" {
			files = append(files, f)
		}
	}
	if len(files) == 0 {
		return nil
	}
	pool, err := x509.SystemCertPool()
	if err != nil || pool == nil {
		pool = x509.NewCertPool()
	}
	for _, f := range files {
		if b, err := os.ReadFile(f); err == nil {
			pool.AppendCertsFromPEM(b)
		}
	}
	return pool
}
