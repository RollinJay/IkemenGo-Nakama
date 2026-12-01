//go:build nakamatest

package main

// Test builds only (go build -tags nakamatest): local test servers stand in
// for the public host names of a server list.
//
//	IKEMEN_NAKAMA_TEST_RESOLVE=creator.ikemen.test=127.0.0.1:18443,volunteer.ikemen.test:443=127.0.0.1:18444
//	    maps a host (any port) or a host:port to a local address, for the
//	    server list, the pings and the Nakama client;
//	IKEMEN_NAKAMA_TEST_CA=<file>
//	    adds the PEM certificates in file to the trusted roots.
//
// Release builds never read these variables.

import (
	"crypto/tls"
	"crypto/x509"
	"log"
	"net/http"
	"os"
	"strings"
)

func init() {
	t := nakamaTestNetworkFromEnv(os.Getenv("IKEMEN_NAKAMA_TEST_RESOLVE"), os.Getenv("IKEMEN_NAKAMA_TEST_CA"))
	if t == nil {
		return
	}
	nakamaTestNet = t
	if tr, ok := http.DefaultTransport.(*http.Transport); ok {
		tr.DialContext = t.dialContext
		tr.TLSClientConfig = &tls.Config{RootCAs: t.roots, MinVersion: tls.VersionTLS12}
	}
	log.Printf("Nakama test network: %d host mappings", len(t.resolve))
}

// nakamaTestNetworkFromEnv parses the two variables; nil when both are
// empty.
func nakamaTestNetworkFromEnv(resolve, caFile string) *nakamaTestNetwork {
	if strings.TrimSpace(resolve) == "" && strings.TrimSpace(caFile) == "" {
		return nil
	}
	t := &nakamaTestNetwork{resolve: map[string]string{}}
	for _, item := range strings.Split(resolve, ",") {
		from, to, ok := strings.Cut(strings.TrimSpace(item), "=")
		if ok && from != "" && to != "" {
			t.resolve[strings.ToLower(from)] = to
		}
	}
	if caFile != "" {
		pool, err := x509.SystemCertPool()
		if err != nil || pool == nil {
			pool = x509.NewCertPool()
		}
		if pem, err := os.ReadFile(caFile); err != nil || !pool.AppendCertsFromPEM(pem) {
			log.Printf("Nakama test network: no certificate read from %s: %v", caFile, err)
		}
		t.roots = pool
	}
	return t
}
