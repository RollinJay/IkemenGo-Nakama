// Package probetest is test support for the host flows (spec §7): HTTPS test servers for host
// names under .ikemen.test, signed by a throwaway test CA, and a safehttp client that maps
// those names to 127.0.0.1 and trusts that CA. Nothing here reaches a real name server, a
// real CA or any address other than loopback.
package probetest

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/safehttp"
)

// Domain is the test domain every test host name ends with.
const Domain = ".ikemen.test"

// Env is a test CA, a leaf certificate for *.ikemen.test and a host name mapping.
type Env struct {
	Pool *x509.CertPool
	cert tls.Certificate

	mu   sync.Mutex
	addr map[string]netip.Addr // host name -> address (default 127.0.0.1)
}

// New makes a test CA and a certificate for *.ikemen.test.
func New(t testing.TB) *Env {
	t.Helper()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	ca := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "ikemen-host test CA"},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(24 * time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, ca, ca, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	caCert, _ := x509.ParseCertificate(caDER)
	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	leaf := &x509.Certificate{
		SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "*" + Domain},
		DNSNames:  []string{"*" + Domain},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(24 * time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leaf, caCert, &leafKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(caCert)
	return &Env{
		Pool: pool,
		cert: tls.Certificate{Certificate: [][]byte{leafDER, caDER}, PrivateKey: leafKey},
		addr: map[string]netip.Addr{},
	}
}

// Server starts an HTTPS test server (a *.ikemen.test certificate) on 127.0.0.1 and returns
// it with its port. It is closed when the test ends.
func (e *Env) Server(t testing.TB, h http.Handler) (*httptest.Server, int) {
	t.Helper()
	srv := httptest.NewUnstartedServer(h)
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{e.cert}}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	_, p, _ := net.SplitHostPort(srv.Listener.Addr().String())
	port, _ := strconv.Atoi(p)
	return srv, port
}

// Point makes a test host name resolve to addr (default 127.0.0.1), e.g. a private address to
// check that the client refuses it at dial time.
func (e *Env) Point(host string, addr string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.addr[strings.ToLower(host)] = netip.MustParseAddr(addr)
}

// Lookup resolves *.ikemen.test names (127.0.0.1 unless Point said otherwise) and refuses any
// other name, so no test ever asks a real name server.
func (e *Env) Lookup(_ context.Context, host string) ([]netip.Addr, error) {
	h := strings.ToLower(host)
	if !strings.HasSuffix(h, Domain) {
		return nil, &net.DNSError{Err: "not a test host", Name: host, IsNotFound: true}
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if a, ok := e.addr[h]; ok {
		return []netip.Addr{a}, nil
	}
	return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
}

// Client is a safehttp client in test mode (loopback allowed, nothing else private) that
// trusts the test CA and resolves names with Lookup.
func (e *Env) Client() *http.Client {
	return safehttp.NewClient(safehttp.Options{AllowPrivate: true, RootCAs: e.Pool, Lookup: e.Lookup, Timeout: 10 * time.Second})
}
