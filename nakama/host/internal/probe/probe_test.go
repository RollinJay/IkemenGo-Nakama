package probe_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/probe"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/probe/probetest"
	"github.com/ikemen-engine/Ikemen-GO/nakama/hostproto"
)

const testKey = "0123456789abcdef01234567"

func signedInfo(t *testing.T, key ed25519.PrivateKey, signedAt time.Time) []byte {
	t.Helper()
	info := hostproto.ServerInfo{
		V: 1, ServerID: "demo-sa", Host: "volunteer.ikemen.test", Game: "demo", Build: "DemoOnline1",
		Region: "sa", SettingsDigest: "sha256:" + strings.Repeat("a", 64), ModulesDigest: "sha256:" + strings.Repeat("b", 64),
		NakamaVersion: "3.41.0", AppVersion: "dev", ListID: "lst_0123456789abcdef", ListSeq: 5, SignedAt: signedAt,
	}
	b, err := json.Marshal(info)
	if err != nil {
		t.Fatal(err)
	}
	env, err := hostproto.Sign(hostproto.KindServerInfo, b, key)
	if err != nil {
		t.Fatal(err)
	}
	return hostproto.MarshalEnvelope(env)
}

// fakeHost is a regional host: healthcheck, info.json and Nakama's device auth answer.
type fakeHost struct {
	info       []byte
	key        string
	redirect   bool
	authCalls  atomic.Int32
	createSeen atomic.Bool
}

func (f *fakeHost) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case probe.HealthPath:
		if f.redirect {
			http.Redirect(w, r, "https://elsewhere.ikemen.test/", http.StatusFound)
			return
		}
		w.Write([]byte("{}"))
	case probe.InfoPath:
		w.Write(f.info)
	case "/v2/account/authenticate/device":
		f.authCalls.Add(1)
		if r.URL.Query().Get("create") != "false" {
			f.createSeen.Store(true)
		}
		user, _, _ := r.BasicAuth()
		if user != f.key {
			http.Error(w, `{"error":"Server key invalid","code":16}`, http.StatusUnauthorized)
			return
		}
		http.Error(w, `{"error":"User account not found.","code":5}`, http.StatusNotFound)
	default:
		http.NotFound(w, r)
	}
}

func TestCheck(t *testing.T) {
	env := probetest.New(t)
	_, hostKey, _ := ed25519.GenerateKey(rand.Reader)
	_, otherKey, _ := ed25519.GenerateKey(rand.Reader)
	pub := hostKey.Public().(ed25519.PublicKey)

	tests := []struct {
		name      string
		host      *fakeHost
		serverKey string
		point     string // resolve the host to this address
		check     func(t *testing.T, r probe.ProbeResult)
	}{
		{
			name: "all good", host: &fakeHost{info: signedInfo(t, hostKey, time.Now()), key: testKey}, serverKey: testKey,
			check: func(t *testing.T, r probe.ProbeResult) {
				if !r.OK() || r.RTT < 0 || r.PortWarning == "" { // RTT can measure 0 on loopback (Windows timer)
					t.Fatalf("result %+v", r)
				}
				if r.Info.ServerID != "demo-sa" {
					t.Fatalf("info %+v", r.Info)
				}
			},
		},
		{
			name: "wrong server key", host: &fakeHost{info: signedInfo(t, hostKey, time.Now()), key: testKey}, serverKey: "ffffffffffffffffffffffff",
			check: func(t *testing.T, r probe.ProbeResult) {
				if r.Key != probe.KeyWrong || r.OK() {
					t.Fatalf("key %q, result %+v", r.Key, r)
				}
			},
		},
		{
			name: "info signed by another key", host: &fakeHost{info: signedInfo(t, otherKey, time.Now()), key: testKey}, serverKey: testKey,
			check: func(t *testing.T, r probe.ProbeResult) {
				if r.Info != nil || r.InfoError == "" {
					t.Fatalf("info accepted: %+v", r)
				}
			},
		},
		{
			name: "redirect refused", host: &fakeHost{info: signedInfo(t, hostKey, time.Now()), key: testKey, redirect: true}, serverKey: testKey,
			check: func(t *testing.T, r probe.ProbeResult) {
				if r.HealthOK || !strings.Contains(r.HealthError, "redirect") {
					t.Fatalf("redirect followed: %+v", r)
				}
			},
		},
		{
			name: "private address refused at dial", host: &fakeHost{key: testKey}, serverKey: testKey, point: "192.168.1.20",
			check: func(t *testing.T, r probe.ProbeResult) {
				if r.HealthOK || r.Info != nil || r.Key == probe.KeyOK || !strings.Contains(r.HealthError, "not allowed") {
					t.Fatalf("private address reached: %+v", r)
				}
			},
		},
	}
	for i, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			host := "volunteer" + string(rune('a'+i)) + ".ikemen.test"
			fh := tc.host
			_, port := env.Server(t, fh)
			if tc.point != "" {
				env.Point(host, tc.point)
			}
			r, err := probe.NewProber(env.Client()).Check(context.Background(), host, port, tc.serverKey, pub)
			if err != nil {
				t.Fatal(err)
			}
			tc.check(t, r)
			if fh.createSeen.Load() {
				t.Fatal("the key check asked to create an account")
			}
			if tc.point != "" && fh.authCalls.Load() != 0 {
				t.Fatal("a request reached the server through a private address")
			}
		})
	}
}

func TestCheckTarget(t *testing.T) {
	tests := []struct {
		host    string
		port    int
		bad     bool
		unusual bool
	}{
		{"play.ikemen.test", 443, false, false},
		{"play.ikemen.test", 8443, false, true},
		{"play.ikemen.test", 22, true, false},
		{"play.ikemen.test", 80, true, false},
		{"play.ikemen.test", 70000, true, false},
		{"192.168.1.1", 443, true, false},
		{"localhost", 443, true, false},
		{"no-dot", 443, true, false},
	}
	for _, tc := range tests {
		warn, err := probe.CheckTarget(tc.host, tc.port)
		if (err != nil) != tc.bad {
			t.Errorf("%s:%d: err %v", tc.host, tc.port, err)
		}
		if err != nil && !errors.Is(err, probe.ErrBadTarget) {
			t.Errorf("%s:%d: %v does not wrap ErrBadTarget", tc.host, tc.port, err)
		}
		if (warn != "") != tc.unusual {
			t.Errorf("%s:%d: warning %q", tc.host, tc.port, warn)
		}
	}
	// Check refuses before any request.
	_, err := probe.NewProber(nil).Check(context.Background(), "play.ikemen.test", 22, testKey, nil)
	if !errors.Is(err, probe.ErrBadTarget) {
		t.Fatalf("port 22: %v", err)
	}
}
