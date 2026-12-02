package store

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/privfile"
)

func openTemp(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "data"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestOpenCreatesPrivateFoldersAndLocks(t *testing.T) {
	root := filepath.Join(t.TempDir(), "data")
	s, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range append(append([]string{}, privateDirs...), plainDirs...) {
		fi, err := os.Stat(s.Path(d))
		if err != nil || !fi.IsDir() {
			t.Fatalf("%s not created: %v", d, err)
		}
	}
	for _, d := range privateDirs {
		if err := privfile.Verify(s.Path(d)); err != nil {
			t.Fatalf("%s: %v", d, err)
		}
	}
	// A new data folder is itself private, so on Windows bin/, programs/, servers/ and
	// backups/ inherit only the user, SYSTEM and Administrators wherever the folder is.
	if err := privfile.Verify(root); err != nil {
		t.Fatalf("data folder: %v", err)
	}
	for _, d := range plainDirs {
		if err := privfile.VerifyClosed(s.Path(d)); err != nil {
			t.Fatalf("%s: %v", d, err)
		}
	}
	if _, err := Open(root); !errors.Is(err, ErrLocked) {
		t.Fatalf("second Open = %v, want ErrLocked", err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	if err := s.SaveHost(DefaultHostConfig()); !errors.Is(err, ErrClosed) {
		t.Fatalf("SaveHost after Close = %v, want ErrClosed", err)
	}
	s2, err := Open(root)
	if err != nil {
		t.Fatalf("Open after Close: %v", err)
	}
	s2.Close()
}

func TestDefaultRoot(t *testing.T) {
	r, err := DefaultRoot()
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(r) != "ikemen-host" || !filepath.IsAbs(r) {
		t.Fatalf("DefaultRoot = %q", r)
	}
	if runtime.GOOS == "linux" {
		t.Setenv("XDG_DATA_HOME", "/srv/xdg")
		if r, _ := DefaultRoot(); r != "/srv/xdg/ikemen-host" {
			t.Fatalf("with XDG_DATA_HOME: %q", r)
		}
		t.Setenv("XDG_DATA_HOME", "relative/ignored")
		if r, _ := DefaultRoot(); !filepath.IsAbs(r) || filepath.Dir(r) == "relative/ignored" {
			t.Fatalf("relative XDG_DATA_HOME used: %q", r)
		}
	}
}

func TestHostConfigDefaultsAndRoundTrip(t *testing.T) {
	t.Setenv("IKEMEN_HOST_TEST", "") // checks the production defaults
	s := openTemp(t)
	c, err := s.LoadHost()
	if err != nil {
		t.Fatal(err)
	}
	if c.Version != 1 || c.UIPort != 7380 || c.Caddy.HTTPSPort != 8443 || c.Caddy.HTTPPort != 8080 ||
		c.Caddy.ACME != "tls-alpn" || !c.Relay.Enabled || c.Relay.Port != 17360 || c.UpdateCheck || c.Programs == nil || !c.WakeLock {
		t.Fatalf("defaults: %+v", c)
	}
	c.UIPort = 7390
	c.Programs["nakama"] = ProgramRef{Version: "3.41.0", Path: s.Path("programs", "nakama", "nakama"), Source: "download"}
	c.DuckDNS.Names = []string{"example-game"}
	if err := s.SaveHost(c); err != nil {
		t.Fatal(err)
	}
	if err := privfile.Verify(s.Path("host.json")); err != nil {
		t.Fatal(err)
	}
	got, err := s.LoadHost()
	if err != nil {
		t.Fatal(err)
	}
	if got.UIPort != 7390 || got.Programs["nakama"].Version != "3.41.0" || got.DuckDNS.Names[0] != "example-game" {
		t.Fatalf("round trip: %+v", got)
	}
	c.Caddy.ACME = "http-01"
	if err := s.SaveHost(c); err == nil {
		t.Fatal("unknown acme accepted")
	}
	// A partial file keeps defaults for the missing fields.
	if err := os.WriteFile(s.Path("host.json"), []byte(`{"version":1,"upnp":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err = s.LoadHost()
	if err != nil || !got.UPnP || got.UIPort != 7380 || !got.WakeLock {
		t.Fatalf("partial file: %+v %v", got, err)
	}
	// The wake lock setting round-trips when turned off.
	got.WakeLock = false
	if err := s.SaveHost(got); err != nil {
		t.Fatal(err)
	}
	if got, err = s.LoadHost(); err != nil || got.WakeLock {
		t.Fatalf("wake_lock off: %+v %v", got, err)
	}
	os.WriteFile(s.Path("host.json"), []byte(`{"version":2}`), 0o600)
	if _, err := s.LoadHost(); err == nil {
		t.Fatal("newer version accepted")
	}
}

func TestTestModeDefaultsAndPorts(t *testing.T) {
	t.Setenv("IKEMEN_HOST_TEST", "1")
	c := DefaultHostConfig()
	if c.UIPort != 17380 || c.Caddy.HTTPSPort != 18443 || c.Caddy.HTTPPort != 18080 || c.Relay.Port != 17363 {
		t.Fatalf("test defaults: %+v", c)
	}
	for _, p := range []int{80, 443, 7348, 7350, 7351, 7360, 7362, 8080, 8443, 0, 70000} {
		if CheckPort(p) == nil {
			t.Errorf("CheckPort(%d) accepted in test mode", p)
		}
	}
	for _, p := range []int{17350, 18443, 54399, 7347, 7363} {
		if err := CheckPort(p); err != nil {
			t.Errorf("CheckPort(%d): %v", p, err)
		}
	}
	ps := defaultPortSearch()
	if ps.apiStart != 17350 || ps.pgStart != 54399 || ps.caddyFirst != 18443 {
		t.Fatalf("test port search %+v", ps)
	}
	s := openTemp(t)
	c.Caddy.HTTPSPort = 8443
	if err := s.SaveHost(c); err == nil {
		t.Fatal("SaveHost with 8443 accepted in test mode")
	}
	t.Setenv("IKEMEN_HOST_TEST", "")
	if CheckPort(7350) != nil {
		t.Fatal("CheckPort refused outside test mode")
	}
}

func TestServersSaveLoadDelete(t *testing.T) {
	s := openTemp(t)
	mk := func(id, role string) ServerConfig {
		c := ServerConfig{ID: id, Role: role, Enabled: true, Title: "Example", PublicHost: id + ".example.org", PublicPort: 443}
		c.Ports.NakamaAPI, c.Ports.NakamaConsole, c.Ports.Postgres = 17350, 17351, 54399
		if role == RoleRegional {
			c.Creator = &CreatorLink{ListID: "lst_0123456789abcdef", CreatorKeys: []string{}, RecoveryKeys: []string{}}
		}
		return c
	}
	for _, c := range []ServerConfig{mk("zeta", RoleCreator), mk("alpha-sa", RoleRegional)} {
		if err := s.SaveServer(c); err != nil {
			t.Fatal(err)
		}
	}
	bad := []ServerConfig{mk("Bad_ID", RoleCreator), mk("ok", "boss"), mk("../x", RoleCreator)}
	r := mk("reg", RoleRegional)
	r.Creator = nil
	bad = append(bad, r)
	for _, c := range bad {
		if err := s.SaveServer(c); err == nil {
			t.Errorf("SaveServer(%q, %q) accepted", c.ID, c.Role)
		}
	}
	list, err := s.Servers()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].ID != "alpha-sa" || list[1].ID != "zeta" || list[0].Version != 1 {
		t.Fatalf("Servers = %+v", list)
	}
	if _, err := s.LoadServer("missing"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("LoadServer(missing) = %v", err)
	}
	if _, err := s.Secrets("zeta"); err != nil {
		t.Fatal(err)
	}
	// Without data: only server.json goes.
	if err := s.DeleteServer("zeta", false); err != nil {
		t.Fatal(err)
	}
	if list, _ := s.Servers(); len(list) != 1 {
		t.Fatalf("after delete: %+v", list)
	}
	if _, err := os.Stat(s.Path("secrets", "zeta.json")); err != nil {
		t.Fatal("secrets removed without deleteData")
	}
	os.MkdirAll(s.Path("public", "zeta"), 0o700)
	if err := s.DeleteServer("zeta", true); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{s.Path("servers", "zeta"), s.Path("public", "zeta"), s.Path("secrets", "zeta.json")} {
		if _, err := os.Stat(p); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s still exists", p)
		}
	}
}

func TestSettingsStoredVerbatim(t *testing.T) {
	s := openTemp(t)
	// A complete §3.2 example, so the test keeps passing against T1's full Validate.
	raw := []byte(`{"v":1,"game":"example_game","build":"Build1","title":"Example Game Online","creator_name":"Someone",` +
		`"nakama_version":"3.41.0","modules":{"digest":"sha256:` + strings.Repeat("1f", 32) + `",` +
		`"url":"https://game.example.org/.well-known/ikemen/modules/` + strings.Repeat("9a", 32) + `.tar.gz",` +
		`"sha256":"` + strings.Repeat("9a", 32) + `","release":"v1.0.0"},` +
		`"ranking":null,"ranked_rules":null,"ranked_env":{"IKEMEN_RANKED_CLAIM_MINUTES":"15"},` +
		`"stun_servers":["stun.example.org:3478"],"relay_recommended":true}`)
	if err := s.SaveSettings("example", raw); err != nil {
		t.Fatal(err)
	}
	got, gs, err := s.Settings("example")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, raw) || gs.Game != "example_game" || gs.Build != "Build1" {
		t.Fatalf("Settings = %s %+v", got, gs)
	}
	for _, bad := range []string{`{`, `{"v":1,"game":"Bad Game","build":"b"}`,
		`{"v":1,"game":"g","build":"b","ranked_env":{"IKEMEN_UDP_RELAY_SECRET":"1"}}`} {
		if err := s.SaveSettings("example", []byte(bad)); err == nil {
			t.Errorf("SaveSettings(%s) accepted", bad)
		}
	}
	if _, _, err := s.Settings("other"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("missing settings: %v", err)
	}
}

var hex32 = regexp.MustCompile(`^[0-9a-f]{32}$`)

func TestSecretsGeneratedOncePrivate(t *testing.T) {
	s := openTemp(t)
	x, err := s.Secrets("example")
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, v := range x.All() {
		if !hex32.MatchString(v) || seen[v] {
			t.Fatalf("secret %q malformed or repeated", v)
		}
		seen[v] = true
	}
	y, err := s.Secrets("example")
	if err != nil || y != x {
		t.Fatalf("second call changed secrets: %v", err)
	}
	if err := privfile.Verify(s.Path("secrets", "example.json")); err != nil {
		t.Fatal(err)
	}
	// A file missing a field gets it filled and keeps the others.
	os.Remove(s.Path("secrets", "example.json"))
	b, _ := json.Marshal(map[string]string{"http_key": x.HTTPKey})
	if err := privfile.Write(s.Path("secrets", "example.json"), b); err != nil {
		t.Fatal(err)
	}
	z, err := s.Secrets("example")
	if err != nil || z.HTTPKey != x.HTTPKey || z.DBPassword == "" || z.DBPassword == x.DBPassword {
		t.Fatalf("fill: %v", err)
	}

	rs, err := s.RelaySecret()
	if err != nil || len(rs) != 64 {
		t.Fatalf("RelaySecret: %d %v", len(rs), err)
	}
	if rs2, _ := s.RelaySecret(); rs2 != rs {
		t.Fatal("relay secret changed")
	}

	if _, err := s.DuckDNSToken(); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("DuckDNSToken unset = %v", err)
	}
	tok := "0a1b2c3d-0000-4000-8000-123456789abc"
	if err := s.SetDuckDNSToken(tok); err != nil {
		t.Fatal(err)
	}
	if got, err := s.DuckDNSToken(); err != nil || got != tok {
		t.Fatalf("DuckDNSToken = %q %v", got, err)
	}
	if err := s.SetDuckDNSToken("bad\ntoken"); err == nil {
		t.Fatal("token with a newline accepted")
	}
	if err := s.SetDuckDNSToken(""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DuckDNSToken(); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("token not deleted")
	}
}

func TestHostKeyStable(t *testing.T) {
	s := openTemp(t)
	k1, err := s.HostKey()
	if err != nil {
		t.Fatal(err)
	}
	k2, err := s.HostKey()
	if err != nil || !bytes.Equal(k1, k2) {
		t.Fatalf("HostKey changed: %v", err)
	}
	b, err := os.ReadFile(s.Path("keys", "host_ed25519.json"))
	if err != nil {
		t.Fatal(err)
	}
	var f plainKeyFile
	if err := json.Unmarshal(b, &f); err != nil || f.V != 1 || f.Seed != hex.EncodeToString(k1.Seed()) || f.CreatedAt.IsZero() {
		t.Fatalf("key file %s: %v", b, err)
	}
	if err := privfile.Verify(s.Path("keys", "host_ed25519.json")); err != nil {
		t.Fatal(err)
	}
}
