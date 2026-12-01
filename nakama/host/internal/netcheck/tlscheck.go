package netcheck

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
	"time"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/store"
)

// TLSOptions adjusts LocalTLS and Hairpin.
type TLSOptions struct {
	// RootCAs verifies the certificate instead of the system roots (tests: their own CA).
	RootCAs *x509.CertPool
	// Verify makes a certificate that does not verify for the host an error (stage "verify").
	// Hairpin sets it once the certificate was obtained (spec §5.4 step 2).
	Verify bool
	// Timeout bounds the whole check. Default 10 s.
	Timeout time.Duration
}

// TLSResult is what a TLS check saw.
type TLSResult struct {
	Status int `json:"status"` // HTTP status of /healthcheck
	// CertVerified reports whether the certificate chain verified for the host name; CertError
	// says why not.
	CertVerified bool      `json:"cert_verified"`
	CertError    string    `json:"cert_error,omitempty"`
	Issuer       string    `json:"issuer,omitempty"`
	NotAfter     time.Time `json:"not_after,omitzero"`
}

// CheckError says at which stage a TLS check failed: "connect" (refused, timed out,
// unreachable), "tls" (handshake), "verify" (certificate, only with TLSOptions.Verify) or
// "http" (no answer or a status other than 200).
type CheckError struct {
	Stage string
	Err   error
}

func (e *CheckError) Error() string { return "netcheck: " + e.Stage + ": " + e.Err.Error() }
func (e *CheckError) Unwrap() error { return e.Err }

// LocalTLS checks the local chain (spec §5.4 step 1): it connects to 127.0.0.1:httpsPort (Caddy)
// with SNI = host and asks for /healthcheck, which Caddy passes to Nakama. The certificate is not
// required to verify (it may not be issued yet); the result says whether it does.
func LocalTLS(ctx context.Context, host string, httpsPort int, opt TLSOptions) (TLSResult, error) {
	return tlsCheck(ctx, netip.AddrPortFrom(netip.AddrFrom4([4]byte{127, 0, 0, 1}), uint16(httpsPort)), httpsPort, host, opt)
}

// Hairpin checks whether this network reaches the public address (spec §5.4 step 2): it
// connects from this computer to publicIP:externalPort with SNI = host and asks for
// /healthcheck. A failure while the certificate was obtained means the router has no NAT
// loopback: players outside are fine, and the UI offers the local profile.
func Hairpin(ctx context.Context, publicIP net.IP, host string, externalPort int, opt TLSOptions) (TLSResult, error) {
	a, ok := netip.AddrFromSlice(publicIP)
	if !ok {
		return TLSResult{}, &CheckError{Stage: "connect", Err: errors.New("no public address")}
	}
	a = a.Unmap()
	if store.TestMode() && !a.IsLoopback() {
		return TLSResult{}, &CheckError{Stage: "connect", Err: fmt.Errorf("test mode (IKEMEN_HOST_TEST=1) dials loopback addresses only, not %s", a)}
	}
	return tlsCheck(ctx, netip.AddrPortFrom(a, uint16(externalPort)), externalPort, host, opt)
}

func tlsCheck(ctx context.Context, target netip.AddrPort, port int, host string, opt TLSOptions) (TLSResult, error) {
	if port < 1 || port > 65535 {
		return TLSResult{}, &CheckError{Stage: "connect", Err: fmt.Errorf("invalid port %d", port)}
	}
	if err := store.CheckPort(port); err != nil {
		return TLSResult{}, &CheckError{Stage: "connect", Err: err}
	}
	if host == "" {
		return TLSResult{}, &CheckError{Stage: "tls", Err: errors.New("no host name")}
	}
	timeout := opt.Timeout
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	dialer := &net.Dialer{Timeout: timeout}
	raw, err := dialer.DialContext(ctx, "tcp", target.String())
	if err != nil {
		return TLSResult{}, &CheckError{Stage: "connect", Err: err}
	}
	// The chain is verified by hand below, so that an unverified certificate still lets the
	// check go on (before issuance Caddy serves none that verifies).
	conn := tls.Client(raw, &tls.Config{ServerName: host, InsecureSkipVerify: true, MinVersion: tls.VersionTLS12})
	if err := conn.HandshakeContext(ctx); err != nil {
		raw.Close()
		return TLSResult{}, &CheckError{Stage: "tls", Err: err}
	}
	var res TLSResult
	state := conn.ConnectionState()
	if len(state.PeerCertificates) > 0 {
		leaf := state.PeerCertificates[0]
		res.Issuer, res.NotAfter = leaf.Issuer.String(), leaf.NotAfter
		inter := x509.NewCertPool()
		for _, c := range state.PeerCertificates[1:] {
			inter.AddCert(c)
		}
		_, verr := leaf.Verify(x509.VerifyOptions{DNSName: host, Roots: opt.RootCAs, Intermediates: inter})
		res.CertVerified = verr == nil
		if verr != nil {
			res.CertError = verr.Error()
		}
	} else {
		res.CertError = "no certificate"
	}
	if opt.Verify && !res.CertVerified {
		conn.Close()
		return res, &CheckError{Stage: "verify", Err: errors.New(res.CertError)}
	}

	// One request on this connection; no proxy, no redirects.
	used := false
	tr := &http.Transport{
		Proxy: nil,
		DialTLSContext: func(context.Context, string, string) (net.Conn, error) {
			if used {
				return nil, errors.New("one connection only")
			}
			used = true
			return conn, nil
		},
		DisableKeepAlives: true,
	}
	defer tr.CloseIdleConnections()
	client := &http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	// The connection is made already; the URL only sets the Host header, which Caddy matches
	// without a port.
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://"+host+"/healthcheck", nil)
	if err != nil {
		conn.Close()
		return res, &CheckError{Stage: "http", Err: err}
	}
	resp, err := client.Do(req)
	if err != nil {
		conn.Close()
		return res, &CheckError{Stage: "http", Err: err}
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	resp.Body.Close()
	res.Status = resp.StatusCode
	if resp.StatusCode != http.StatusOK {
		return res, &CheckError{Stage: "http", Err: fmt.Errorf("/healthcheck answered HTTP %d", resp.StatusCode)}
	}
	return res, nil
}
