package hostproto

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// update rewrites testdata/vectors.json and testdata/trust.json from the
// generators: go test ./nakama/hostproto -run 'Vectors|TrustFile' -update
var update = flag.Bool("update", false, "rewrite the testdata files")

// testKey is a fixed test key: its seed is sha256("ikemen-host test key: " + name).
func testKey(name string) ed25519.PrivateKey {
	seed := sha256.Sum256([]byte("ikemen-host test key: " + name))
	return ed25519.NewKeyFromSeed(seed[:])
}

func pubOf(k ed25519.PrivateKey) ed25519.PublicKey { return k.Public().(ed25519.PublicKey) }

func keyText(k ed25519.PrivateKey) string { return FormatPublicKey(pubOf(k)) }

// t0 is the fixed "now" of the fixtures.
var t0 = time.Date(2026, 12, 1, 19, 0, 0, 0, time.UTC)

const testListID = "lst_8e1d3c5b7a9f0246"

func hex64(c byte) string { return string(bytes.Repeat([]byte{c}, 64)) }

// exampleSettings are valid settings with example names only.
func exampleSettings() GameSettings {
	return GameSettings{
		V:             1,
		Game:          "demo",
		Build:         "DemoOnline1",
		Title:         "Demo Fighters Online",
		CreatorName:   "Example Creator",
		NakamaVersion: "3.41.0",
		Modules: ModulesRef{
			Digest:  "sha256:" + hex64('1'),
			URL:     "https://creator.example.org/.well-known/ikemen/modules/" + hex64('9') + ".tar.gz",
			SHA256:  hex64('9'),
			Release: "v0.99.1",
		},
		Ranking: json.RawMessage(`{"default": {"preset": "elo_upset_rule",
			"levels": {"label": "Power level", "start": 9001, "top": 1000000000},
			"titles": [{"name": "Champion", "top": 10, "min_wins": 100}]}}`),
		RankedRules:      json.RawMessage(`{"default":{"best_of":3,"rounds":2,"time":99}}`),
		RankedEnv:        map[string]string{"IKEMEN_RANKED_CLAIM_MINUTES": "15", "IKEMEN_RANKED_REPLAY_DAYS": "30"},
		StunServers:      []string{"stun.example.org:3478", "stun2.example.net:19302"},
		RelayRecommended: true,
	}
}

func mustJSON(t testing.TB, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func exampleSettingsRaw(t testing.TB) []byte {
	t.Helper()
	raw, err := CompactSettings(exampleSettings())
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func mustSign(t testing.TB, kind Kind, payload []byte, keys ...ed25519.PrivateKey) Envelope {
	t.Helper()
	e, err := Sign(kind, payload, keys...)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

// delegationEnv is a delegation of pub, signed by signer.
func delegationEnv(t testing.TB, signer, pub ed25519.PrivateKey, listID string, issued, expires time.Time, scope ...string) *Envelope {
	t.Helper()
	d := Delegation{V: 1, ListID: listID, Key: keyText(pub), IssuedAt: issued, ExpiresAt: expires, Scope: scope}
	e := mustSign(t, KindDelegation, mustJSON(t, d), signer)
	return &e
}

// exampleEntry is a valid list entry.
func exampleEntry(id, host string, hostKey ed25519.PrivateKey) ServerEntry {
	return ServerEntry{
		ID: id, Name: "Demo Fighters Online", Region: "us-west", RegionLabel: "US West",
		Host: host, Port: 443, SSL: true, ServerKey: "4f1e8c2a9b7d3e6f0a1c5b8d",
		Operator: "Example Creator", HostKey: keyText(hostKey), AddedAt: t0.Add(-48 * time.Hour), Status: StatusActive,
	}
}

// listPayload builds a valid list payload issued at issued with seq.
func listPayload(t testing.TB, listID string, seq int64, issued time.Time, next, revoked []string) []byte {
	t.Helper()
	raw := exampleSettingsRaw(t)
	l := ServerList{
		V: 1, ListID: listID, Seq: seq, IssuedAt: issued, ExpiresAt: issued.Add(30 * 24 * time.Hour),
		Game: "demo", Title: "Demo Fighters Online", Settings: raw, SettingsDigest: SettingsDigest(raw),
		DefaultServer: "demo-us-west",
		Mirrors:       []string{"https://volunteer.example.net/.well-known/ikemen/servers.json"},
		Keys:          ListKeys{Next: next, Revoked: revoked},
		Servers:       []ServerEntry{exampleEntry("demo-us-west", "creator.example.org", testKey("host-creator"))},
	}
	return mustJSON(t, l)
}

// writeOrCompare writes data to testdata/name with -update, else fails
// when the file differs.
func writeOrCompare(t *testing.T, name string, data []byte) {
	t.Helper()
	path := filepath.Join("testdata", name)
	if *update {
		if err := os.WriteFile(path, data, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	have, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (run with -update to create it)", err)
	}
	if !bytes.Equal(have, data) {
		t.Fatalf("testdata/%s is out of date with its generator (run with -update and review the diff)", name)
	}
}
