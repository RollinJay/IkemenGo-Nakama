package publicinfo

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/store"
	"github.com/ikemen-engine/Ikemen-GO/nakama/hostproto"
)

func writeModules(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for n, c := range files {
		if err := os.WriteFile(filepath.Join(dir, n), []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestBuildModulesBundleDeterministic(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	files := map[string]string{"main.lua": "require('x')\n", "x.lua": "return {}\n", "notes.txt": "ignored"}
	writeModules(t, filepath.Join(a, "m"), files)
	writeModules(t, filepath.Join(b, "m"), files)
	// Different file times must not change the bundle.
	old := time.Now().Add(-48 * time.Hour)
	os.Chtimes(filepath.Join(b, "m", "x.lua"), old, old)
	s1, d1, err := BuildModulesBundle(filepath.Join(a, "m"), filepath.Join(a, "out"))
	if err != nil {
		t.Fatal(err)
	}
	s2, d2, err := BuildModulesBundle(filepath.Join(b, "m"), filepath.Join(b, "out"))
	if err != nil {
		t.Fatal(err)
	}
	if s1 != s2 || d1 != d2 {
		t.Fatalf("bundles differ: %s %s / %s %s", s1, d1, s2, d2)
	}
	data, err := os.ReadFile(filepath.Join(a, "out", s1+".tar.gz"))
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != s1 {
		t.Fatal("file name is not its sha256")
	}
	gz, _ := gzip.NewReader(bytes.NewReader(data))
	if !gz.Header.ModTime.IsZero() && gz.Header.ModTime.Unix() != 0 {
		t.Fatalf("gzip mtime %v", gz.Header.ModTime)
	}
	tr := tar.NewReader(gz)
	var names []string
	for {
		h, err := tr.Next()
		if err != nil {
			break
		}
		if h.Mode != 0o644 || h.Uid != 0 || h.Gid != 0 || h.ModTime.Unix() != 0 || h.Typeflag != tar.TypeReg {
			t.Fatalf("header %+v", h)
		}
		names = append(names, h.Name)
	}
	if strings.Join(names, ",") != "main.lua,x.lua" {
		t.Fatalf("entries %v", names)
	}
	// Round trip.
	dest := filepath.Join(a, "deployed")
	if err := ExtractBundle(filepath.Join(a, "out", s1+".tar.gz"), s1, d1, dest); err != nil {
		t.Fatal(err)
	}
	if got, _ := hostproto.ModulesDigest(os.DirFS(dest)); got != d1 {
		t.Fatal("digest after extraction differs")
	}
}

func tarGz(t *testing.T, entries []tar.Header, content string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, h := range entries {
		h := h
		if h.Typeflag == tar.TypeReg {
			h.Size = int64(len(content))
		}
		if err := tw.WriteHeader(&h); err != nil {
			t.Fatal(err)
		}
		if h.Typeflag == tar.TypeReg {
			tw.Write([]byte(content))
		}
	}
	tw.Close()
	gz.Close()
	return buf.Bytes()
}

func TestExtractBundleRefusals(t *testing.T) {
	reg := func(name string) tar.Header { return tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0o644} }
	many := make([]tar.Header, hostproto.MaxModuleFiles+1)
	for i := range many {
		many[i] = reg("m" + strings.Repeat("x", i) + ".lua")
	}
	tests := []struct {
		name    string
		entries []tar.Header
	}{
		{"path traversal", []tar.Header{reg("../evil.lua")}},
		{"subfolder", []tar.Header{reg("sub/a.lua")}},
		{"folder entry", []tar.Header{{Name: "dir/", Typeflag: tar.TypeDir}}},
		{"symlink", []tar.Header{{Name: "a.lua", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd"}}},
		{"not lua", []tar.Header{reg("a.sh")}},
		{"twice", []tar.Header{reg("a.lua"), reg("a.lua")}},
		{"too many", many},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			p := filepath.Join(dir, "b.tar.gz")
			os.WriteFile(p, tarGz(t, tc.entries, "return 1\n"), 0o644)
			err := ExtractBundle(p, "", "", filepath.Join(dir, "out"))
			if !errors.Is(err, ErrBadBundle) {
				t.Fatalf("err %v", err)
			}
			if _, err := os.Stat(filepath.Join(dir, "out")); err == nil {
				t.Fatal("output left behind")
			}
			if _, err := os.Stat(filepath.Join(filepath.Dir(dir), "evil.lua")); err == nil {
				t.Fatal("wrote outside")
			}
		})
	}
	// sha256 and digest mismatches.
	dir := t.TempDir()
	writeModules(t, filepath.Join(dir, "m"), map[string]string{"a.lua": "x"})
	sum, digest, err := BuildModulesBundle(filepath.Join(dir, "m"), dir)
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, sum+".tar.gz")
	if err := ExtractBundle(p, strings.Repeat("0", 64), digest, filepath.Join(dir, "o1")); !errors.Is(err, ErrBadBundle) {
		t.Fatalf("sha mismatch: %v", err)
	}
	if err := ExtractBundle(p, sum, "sha256:"+strings.Repeat("0", 64), filepath.Join(dir, "o2")); !errors.Is(err, ErrBadBundle) {
		t.Fatalf("digest mismatch: %v", err)
	}
}

// openStore opens a scratch data folder in test mode.
func openStore(t *testing.T) *store.Store {
	t.Helper()
	t.Setenv("IKEMEN_HOST_TEST", "1")
	st, err := store.Open(filepath.Join(t.TempDir(), "data"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func testSettings(t *testing.T, st *store.Store, id string, ref hostproto.ModulesRef) []byte {
	t.Helper()
	gs := hostproto.GameSettings{V: 1, Game: "demo", Build: "DemoOnline1", Title: "Demo Online", CreatorName: "DemoMaker",
		NakamaVersion: "3.41.0", Modules: ref, StunServers: []string{"stun.ikemen.test:3478"}}
	raw, err := hostproto.CompactSettings(gs)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveSettings(id, raw); err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestWriteInfoAndJob(t *testing.T) {
	st := openStore(t)
	cfg := store.ServerConfig{ID: "demo-main", Role: store.RoleCreator, Title: "Demo Online", Region: "eu", RegionLabel: "Europe",
		PublicHost: "creator.ikemen.test", PublicPort: 18443, ServerKey: "0123456789abcdef01234567", ModulesSource: "embedded"}
	if err := st.SaveServer(cfg); err != nil {
		t.Fatal(err)
	}
	mods := st.Path("servers", cfg.ID, "modules")
	writeModules(t, mods, map[string]string{"main.lua": "return 1\n"})
	ref, err := PublishModules(st, cfg.ID, mods)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(ref.URL, "https://creator.ikemen.test:18443/.well-known/ikemen/modules/") {
		t.Fatalf("url %s", ref.URL)
	}
	raw := testSettings(t, st, cfg.ID, ref)
	os.WriteFile(st.Path("creator", "list.json"), []byte(`{"v":1,"list_id":"lst_0123456789abcdef","seq":42}`), 0o600)

	j := InfoJob(st, cfg.ID).(*infoJob)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := j.Run(ctx); err != nil { // one tick, then ctx is done
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(PublicDir(st, cfg.ID), "info.json"))
	if err != nil {
		t.Fatal(err)
	}
	key, _ := st.HostKey()
	env, _ := hostproto.UnmarshalEnvelope(b)
	info, err := hostproto.OpenServerInfo(env, key.Public().(ed25519.PublicKey))
	if err != nil {
		t.Fatal(err)
	}
	if info.ListSeq != 42 || info.SettingsDigest != hostproto.SettingsDigest(raw) || info.ModulesDigest != ref.Digest || info.Host != cfg.PublicHost {
		t.Fatalf("info %+v", info)
	}
	if _, err := os.Stat(filepath.Join(PublicDir(st, cfg.ID), "modules", ref.SHA256+".tar.gz")); err != nil {
		t.Fatal("bundle not served:", err)
	}
	// Unchanged inputs: no rewrite; a new seq: rewritten at the next tick.
	first := j.last
	j.tick()
	if j.last != first {
		t.Fatal("rewritten without a change")
	}
	os.WriteFile(st.Path("creator", "list.json"), []byte(`{"v":1,"list_id":"lst_0123456789abcdef","seq":43}`), 0o600)
	j.tick()
	if j.last == first {
		t.Fatal("not rewritten after the seq changed")
	}
	b, _ = os.ReadFile(filepath.Join(PublicDir(st, cfg.ID), "info.json"))
	var payload struct {
		ListSeq int64 `json:"list_seq"`
	}
	env, _ = hostproto.UnmarshalEnvelope(b)
	p, _ := env.PayloadBytes()
	json.Unmarshal(p, &payload)
	if payload.ListSeq != 43 {
		t.Fatalf("list_seq %d", payload.ListSeq)
	}
}

func TestKnownSecrets(t *testing.T) {
	st := openStore(t)
	cfg := store.ServerConfig{ID: "demo-main", Role: store.RoleCreator, Title: "Demo Online", Region: "eu", RegionLabel: "Europe",
		PublicHost: "creator.ikemen.test", PublicPort: 443, ServerKey: "0123456789abcdef01234567", ModulesSource: "embedded"}
	if err := st.SaveServer(cfg); err != nil {
		t.Fatal(err)
	}
	secrets, err := KnownSecrets(st)
	if err != nil {
		t.Fatal(err)
	}
	x, _ := st.Secrets(cfg.ID)
	relay, _ := st.RelaySecret()
	host, _ := st.HostKey()
	for _, want := range append(x.All(), relay, hex.EncodeToString(host.Seed())) {
		found := false
		for _, s := range secrets {
			found = found || s == want
		}
		if !found {
			t.Fatalf("a secret is missing from KnownSecrets")
		}
	}
}

// TestPublishModulesTooBig: a bundle larger than volunteers' capped downloads is refused when
// the creator builds it, not on every volunteer's machine later.
func TestPublishModulesTooBig(t *testing.T) {
	st := openStore(t)
	cfg := store.ServerConfig{ID: "demo-main", Role: store.RoleCreator, Title: "Demo Online", Region: "eu", RegionLabel: "Europe",
		PublicHost: "creator.ikemen.test", PublicPort: 443, ServerKey: "0123456789abcdef01234567", ModulesSource: "embedded"}
	if err := st.SaveServer(cfg); err != nil {
		t.Fatal(err)
	}
	mods := st.Path("servers", cfg.ID, "modules")
	// 3 MiB of incompressible text (hex of random bytes) stays under the 4 MiB module limit.
	noise := make([]byte, 3<<19)
	if _, err := rand.Read(noise); err != nil {
		t.Fatal(err)
	}
	writeModules(t, mods, map[string]string{"main.lua": "-- " + hex.EncodeToString(noise) + "\nreturn 1\n"})
	if _, err := PublishModules(st, cfg.ID, mods); !errors.Is(err, ErrBadBundle) {
		t.Fatalf("a bundle volunteers cannot download was published: %v", err)
	}
}
