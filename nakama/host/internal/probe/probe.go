// Package probe runs the creator's remote checks on a regional host (spec §1.4 step 1, §2.4.3
// PollJob): the healthcheck over TLS, the signed /.well-known/ikemen/info.json, the server key
// check and the round-trip time. Every request goes through the client given to NewProber,
// which in the program is a safehttp client: https only, the address checked on every dial (so
// a host re-pointed at a private address is refused), no redirects, capped responses.
package probe

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/safehttp"
	"github.com/ikemen-engine/Ikemen-GO/nakama/hostproto"
)

// Paths probed on a host.
const (
	HealthPath = "/healthcheck"
	InfoPath   = "/.well-known/ikemen/info.json"
	AuthPath   = "/v2/account/authenticate/device?create=false"
)

// ErrBadTarget is returned (wrapped) by Check when the host or port may not be probed at all.
var ErrBadTarget = errors.New("probe: host or port not allowed")

// Prober runs the remote checks on one host (spec §8 T4).
type Prober interface {
	Check(ctx context.Context, host string, port int, serverKey string, hostKey ed25519.PublicKey) (ProbeResult, error)
}

// Key check outcomes.
const (
	KeyUnknown = "unknown" // the check could not run or the answer was unexpected
	KeyOK      = "ok"      // Nakama answered "not found" for a random device: the key is right
	KeyWrong   = "wrong"   // Nakama answered 401: the key is wrong
)

// ProbeResult is what one Check found. Each part fails on its own; the error strings never hold
// a URL query.
type ProbeResult struct {
	Host string `json:"host"`
	Port int    `json:"port"`
	// PortWarning is set for a port other than 443 (allowed, flagged yellow).
	PortWarning string `json:"port_warning,omitempty"`

	HealthOK     bool   `json:"health_ok"`
	HealthStatus int    `json:"health_status,omitempty"`
	HealthError  string `json:"health_error,omitempty"`

	// Info is the host's self-reported ServerInfo, verified with the host key; nil when the
	// fetch or the verification failed (InfoError says why).
	Info      *hostproto.ServerInfo `json:"info,omitempty"`
	InfoError string                `json:"info_error,omitempty"`

	Key       string `json:"key"` // KeyOK, KeyWrong or KeyUnknown
	KeyStatus int    `json:"key_status,omitempty"`
	KeyError  string `json:"key_error,omitempty"`

	// RTT is the fastest healthcheck round trip (for information only).
	RTT time.Duration `json:"rtt_ns"`
}

// OK tells whether the healthcheck, info.json and server key checks all passed. The caller
// still compares the info's values with what it expects.
func (r ProbeResult) OK() bool { return r.HealthOK && r.Info != nil && r.Key == KeyOK }

type prober struct{ c *http.Client }

// NewProber returns a Prober that sends its requests through c (in the program
// safehttp.Client(store.TestMode())). c nil means safehttp.Client(false).
func NewProber(c *http.Client) Prober {
	if c == nil {
		c = safehttp.Client(false)
	}
	return &prober{c: c}
}

// BaseURL is the https URL of host:port with no path (the port is left out when 443).
func BaseURL(host string, port int) string {
	if port == 443 {
		return "https://" + host
	}
	return "https://" + net.JoinHostPort(host, strconv.Itoa(port))
}

// CheckTarget applies the static rules to a host and port before any request: a DNS name
// (hostproto.ValidHost) and port 443 or 1024-65535; the warning flags a port other than 443.
func CheckTarget(host string, port int) (warn string, err error) {
	if !hostproto.ValidHost(host) {
		return "", fmt.Errorf("%w: %q is not a DNS name", ErrBadTarget, host)
	}
	if port != 443 && (port < 1024 || port > 65535) {
		return "", fmt.Errorf("%w: port %d (use 443 or 1024-65535)", ErrBadTarget, port)
	}
	w, err := safehttp.CheckURL(BaseURL(host, port) + HealthPath)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrBadTarget, err)
	}
	return w, nil
}

// Check probes host:port. It returns an error only when the target may not be probed at all
// (ErrBadTarget) or ctx ends; failed checks are reported in the result.
func (p *prober) Check(ctx context.Context, host string, port int, serverKey string, hostKey ed25519.PublicKey) (ProbeResult, error) {
	res := ProbeResult{Host: host, Port: port, Key: KeyUnknown}
	warn, err := CheckTarget(host, port)
	if err != nil {
		return res, err
	}
	res.PortWarning = warn
	base := BaseURL(host, port)

	// 1. Healthcheck, twice: the first sets up the connection, the faster one is the RTT.
	for i := 0; i < 2; i++ {
		start := time.Now()
		status, _, err := p.get(ctx, base+HealthPath, 4<<10)
		rtt := time.Since(start)
		if err != nil {
			if i == 0 {
				res.HealthError = err.Error()
			}
			break
		}
		if i == 0 {
			res.HealthStatus = status
			res.HealthOK = status == http.StatusOK
			if !res.HealthOK {
				res.HealthError = fmt.Sprintf("answered %d, not 200", status)
				break
			}
		}
		if res.RTT == 0 || rtt < res.RTT {
			res.RTT = rtt
		}
	}
	if err := ctx.Err(); err != nil {
		return res, err
	}

	// 2. info.json, verified with the host key.
	status, body, err := p.get(ctx, base+InfoPath, 64<<10)
	switch {
	case err != nil:
		res.InfoError = err.Error()
	case status != http.StatusOK:
		res.InfoError = fmt.Sprintf("answered %d, not 200", status)
	default:
		info, err := OpenInfo(body, hostKey)
		if err != nil {
			res.InfoError = err.Error()
		} else {
			res.Info = &info
		}
	}

	// 3. Server key: authenticate a random device without creating it. Nakama answers 404
	// (not found) for a right key and 401 for a wrong one. No account is ever created.
	res.Key, res.KeyStatus, res.KeyError = p.checkKey(ctx, base, serverKey)
	return res, ctx.Err()
}

// OpenInfo parses an info.json body and verifies it with hostKey.
func OpenInfo(body []byte, hostKey ed25519.PublicKey) (hostproto.ServerInfo, error) {
	env, err := hostproto.UnmarshalEnvelope(body)
	if err != nil {
		return hostproto.ServerInfo{}, err
	}
	return hostproto.OpenServerInfo(env, hostKey)
}

func (p *prober) get(ctx context.Context, u string, limit int64) (int, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return 0, nil, safehttp.RedactURL(err)
	}
	req.Header.Set("User-Agent", "ikemen-host-probe")
	resp, err := p.c.Do(req)
	if err != nil {
		return 0, nil, safehttp.RedactURL(err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return resp.StatusCode, nil, safehttp.RedactURL(err)
	}
	if int64(len(b)) > limit {
		return resp.StatusCode, nil, fmt.Errorf("probe: answer larger than %d bytes", limit)
	}
	return resp.StatusCode, b, nil
}

func (p *prober) checkKey(ctx context.Context, base, serverKey string) (key string, status int, msg string) {
	nonce := make([]byte, 8)
	if _, err := rand.Read(nonce); err != nil {
		return KeyUnknown, 0, err.Error()
	}
	body := []byte(`{"id":"ikemen-host-probe-` + hex.EncodeToString(nonce) + `"}`)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+AuthPath, bytes.NewReader(body))
	if err != nil {
		return KeyUnknown, 0, safehttp.RedactURL(err).Error()
	}
	req.SetBasicAuth(serverKey, "")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "ikemen-host-probe")
	resp, err := p.c.Do(req)
	if err != nil {
		return KeyUnknown, 0, safehttp.RedactURL(err).Error()
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
	switch {
	case resp.StatusCode == http.StatusUnauthorized:
		return KeyWrong, resp.StatusCode, "the server key is wrong (401)"
	case resp.StatusCode == http.StatusNotFound ||
		(resp.StatusCode >= 400 && strings.Contains(strings.ToLower(string(b)), "not found")):
		return KeyOK, resp.StatusCode, ""
	}
	return KeyUnknown, resp.StatusCode, fmt.Sprintf("unexpected answer %d", resp.StatusCode)
}
