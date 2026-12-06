package gamefolder

import (
	"archive/zip"
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/store"
	"github.com/ikemen-engine/Ikemen-GO/nakama/hostproto"
)

// repoPath is a path in this repository.
func repoPath(parts ...string) string {
	_, file, _, _ := runtime.Caller(0)
	return filepath.Join(append([]string{filepath.Dir(file), "..", "..", "..", ".."}, parts...)...)
}

func copyTree(t *testing.T, src, dst string) {
	t.Helper()
	err := filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		out := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(out, 0o755)
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(out, b, 0o644)
	})
	if err != nil {
		t.Fatal(err)
	}
}

func writeFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for n, c := range files {
		p := filepath.Join(dir, filepath.FromSlash(n))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// forkGame is a game folder from the fork's data/, scripts and default screenpack.
func forkGame(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "Game")
	copyTree(t, repoPath("data"), filepath.Join(dir, "data"))
	copyTree(t, repoPath("external", "script"), filepath.Join(dir, "external", "script"))
	motif, err := os.ReadFile(repoPath("src", "resources", "defaultMotif.ini"))
	if err != nil {
		t.Fatal(err)
	}
	writeFiles(t, dir, map[string]string{"data/system.def": string(motif), "Ikemen_GO_Linux": "\x7fELF"})
	return dir
}

func TestInspectAndMenuItemsDefaultMotif(t *testing.T) {
	dir := forkGame(t)
	r, err := Inspect(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !r.ForkEngine || r.Motif != "data/system.def" || r.HasMenuNetwork || r.ServersJSON == nil ||
		!slices.Equal(r.EngineBinaries, []string{"Ikemen_GO_Linux"}) {
		t.Fatalf("report %+v", r)
	}
	for _, it := range OnlineItems {
		if r.MenuItems[it] {
			t.Fatalf("%s reported present (it is commented out)", it)
		}
	}
	backup, err := AddOnlineMenuItems(dir, OnlineItems)
	if err != nil || backup == "" {
		t.Fatalf("add: %q %v", backup, err)
	}
	b, _ := os.ReadFile(filepath.Join(dir, "data", "system.def"))
	golden := "\tmenu.itemname.options = OPTIONS\n" +
		"\tmenu.itemname.onlinematch = QUICK MATCH (ONLINE)\n" +
		"\tmenu.itemname.onlineranked = RANKED MATCH (ONLINE)\n" +
		"\tmenu.itemname.onlinelobby = ONLINE LOBBIES\n" +
		"\tmenu.itemname.onlinerankings = RANKINGS\n" +
		"\tmenu.itemname.onlinetournaments = TOURNAMENTS\n" +
		"\tmenu.itemname.onlineserver = ONLINE SERVER\n" +
		"\tmenu.itemname.exit = EXIT\n"
	if !strings.Contains(string(b), golden) {
		t.Fatalf("items not before EXIT:\n%s", string(b))
	}
	orig, _ := os.ReadFile(repoPath("src", "resources", "defaultMotif.ini"))
	if bk, _ := os.ReadFile(backup); string(bk) != string(orig) {
		t.Fatal("the backup is not the original")
	}
	if len(b) != len(orig)+len(golden)-len("\tmenu.itemname.options = OPTIONS\n\tmenu.itemname.exit = EXIT\n") {
		t.Fatal("other lines changed")
	}
	if again, err := AddOnlineMenuItems(dir, OnlineItems); err != nil || again != "" {
		t.Fatalf("second run changed the file: %q %v", again, err)
	}
	r, _ = Inspect(dir)
	for _, it := range OnlineItems {
		if !r.MenuItems[it] {
			t.Fatalf("%s missing after adding", it)
		}
	}
}

// hdbzStyle is a [Title Info] laid out like a community screenpack with a menunetwork
// submenu, quoted values and CRLF line endings.
const hdbzStyle = "[Title Info]\r\n" +
	"menu.itemname.arcade = \"ARCADE MODE\"                          ;Ikemen feature\r\n" +
	"menu.itemname.menunetwork = \"Online Mode\"\r\n" +
	"menu.itemname.menunetwork.serverhost = \"HOST P2P GAME\"\r\n" +
	"menu.itemname.menunetwork.serverjoin = \"JOIN P2P GAME\"\r\n" +
	"menu.itemname.menunetwork.onlinematch = \"Nakama Quick MATCH\"\r\n" +
	"menu.itemname.menunetwork.onlinelobby = \"Nakama LOBBIES\"\r\n" +
	"menu.itemname.menunetwork.replay = \r\n" +
	"menu.itemname.menunetwork.back = \"BACK\"                      ;Ikemen feature\r\n" +
	"\r\n" +
	"menu.itemname.menunetwork.serverjoin.joinadd = \"NEW OPPONENT\" ;Ikemen feature\r\n" +
	"menu.itemname.menunetwork.serverjoin.back = \"BACK\"           ;Ikemen feature\r\n" +
	"menu.itemname.exit = \"EXIT\"\r\n" +
	"\r\n" +
	"[Option Info]\r\n" +
	"menu.itemname.menugame = \"Game Settings\"\r\n"

func TestAddOnlineMenuItemsLayouts(t *testing.T) {
	tests := []struct {
		name, text, want string
	}{
		{
			name: "after the last online item, before replay and back",
			text: hdbzStyle,
			want: "menu.itemname.menunetwork.onlinelobby = \"Nakama LOBBIES\"\r\n" +
				"menu.itemname.menunetwork.onlineranked = \"RANKED MATCH (ONLINE)\"\r\n" +
				"menu.itemname.menunetwork.onlinerankings = \"RANKINGS\"\r\n" +
				"menu.itemname.menunetwork.onlinetournaments = \"TOURNAMENTS\"\r\n" +
				"menu.itemname.menunetwork.onlineserver = \"ONLINE SERVER\"\r\n" +
				"menu.itemname.menunetwork.replay = \r\n",
		},
		{
			name: "before menunetwork.back without online items",
			text: "[Title Info]\nmenu.itemname.menunetwork = \"Net\"\nmenu.itemname.menunetwork.serverjoin = \"J\"\nmenu.itemname.menunetwork.serverjoin.back = \"B\"\nmenu.itemname.menunetwork.back = \"BACK\"\n",
			want: "menu.itemname.menunetwork.serverjoin.back = \"B\"\nmenu.itemname.menunetwork.onlinematch = \"QUICK MATCH (ONLINE)\"\nmenu.itemname.menunetwork.onlineranked = \"RANKED MATCH (ONLINE)\"\nmenu.itemname.menunetwork.onlinelobby = \"ONLINE LOBBIES\"\nmenu.itemname.menunetwork.onlinerankings = \"RANKINGS\"\nmenu.itemname.menunetwork.onlinetournaments = \"TOURNAMENTS\"\nmenu.itemname.menunetwork.onlineserver = \"ONLINE SERVER\"\nmenu.itemname.menunetwork.back = \"BACK\"\n",
		},
		{
			name: "after the last direct item, never inside a deeper submenu",
			text: "[Title Info]\n  menu.itemname.menunetwork = Net\n  menu.itemname.menunetwork.serverjoin = J\n  menu.itemname.menunetwork.serverjoin.joinadd = N\n",
			want: "  menu.itemname.menunetwork.serverjoin = J\n  menu.itemname.menunetwork.onlinematch = QUICK MATCH (ONLINE)\n",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeFiles(t, dir, map[string]string{"data/system.def": tc.text})
			if _, err := AddOnlineMenuItems(dir, OnlineItems); err != nil {
				t.Fatal(err)
			}
			b, _ := os.ReadFile(filepath.Join(dir, "data", "system.def"))
			if !strings.Contains(string(b), tc.want) {
				t.Fatalf("got:\n%s", b)
			}
			if strings.Contains(tc.text, "\r\n") && strings.Count(string(b), "\n") != strings.Count(string(b), "\r\n") {
				t.Fatal("line endings mixed")
			}
			if strings.Contains(string(b), "[Option Info]\r\nmenu.itemname.menunetwork.online") {
				t.Fatal("inserted into another section")
			}
		})
	}
	if _, err := AddOnlineMenuItems(t.TempDir(), []string{"arcade"}); err == nil {
		t.Fatal("a non-online item was accepted")
	}
}

// signedFixture is a creator's keys and a signed list with the default server and one
// regional entry.
type signedFixture struct {
	root, recovery ed25519.PrivateKey
	listID         string
	env            hostproto.Envelope
	list           hostproto.ServerList
}

func newSignedFixture(t *testing.T, host string, seq int64) signedFixture {
	t.Helper()
	_, root, _ := ed25519.GenerateKey(rand.Reader)
	_, rec, _ := ed25519.GenerateKey(rand.Reader)
	_, hostKey, _ := ed25519.GenerateKey(rand.Reader)
	f := signedFixture{root: root, recovery: rec, listID: "lst_0011223344556677"}
	gs := hostproto.GameSettings{V: 1, Game: "demo", Build: "DemoOnline1", Title: "Demo Online", CreatorName: "DemoMaker",
		NakamaVersion: "3.41.0", Modules: hostproto.ModulesRef{Digest: "sha256:" + strings.Repeat("a", 64),
			URL: "https://" + host + "/.well-known/ikemen/modules/x.tar.gz", SHA256: strings.Repeat("b", 64)}, StunServers: []string{}}
	raw, _ := hostproto.CompactSettings(gs)
	now := time.Now().UTC().Truncate(time.Second)
	hk := hostproto.FormatPublicKey(hostKey.Public().(ed25519.PublicKey))
	f.list = hostproto.ServerList{V: 1, ListID: f.listID, Seq: seq, IssuedAt: now, ExpiresAt: now.Add(30 * 24 * time.Hour),
		Game: "demo", Title: "Demo Online", Settings: raw, SettingsDigest: hostproto.SettingsDigest(raw), DefaultServer: "demo-main",
		Mirrors: []string{}, Servers: []hostproto.ServerEntry{
			{ID: "demo-main", Name: "Demo Online", Region: "eu", RegionLabel: "Europe", Host: host, Port: 443, SSL: true,
				ServerKey: "0123456789abcdef01234567", Operator: "DemoMaker", HostKey: hk, AddedAt: now, Status: "active"},
			{ID: "demo-sa", Name: "Demo Online (SA)", Region: "sa", RegionLabel: "South America", Host: "sa.ikemen.test", Port: 443, SSL: true,
				ServerKey: "fedcba9876543210fedcba98", Operator: "Volunteer", HostKey: hk, AddedAt: now, Status: "active"},
		}}
	p, _ := json.Marshal(f.list)
	var err error
	if f.env, err = hostproto.Sign(hostproto.KindServerList, p, root); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f signedFixture) directory() hostproto.Directory {
	return hostproto.Directory{V: 1, ListID: f.listID, URLs: []string{"https://play.ikemen.test/.well-known/ikemen/servers.json"},
		Keys:         []string{hostproto.FormatPublicKey(f.root.Public().(ed25519.PublicKey))},
		RecoveryKeys: []string{hostproto.FormatPublicKey(f.recovery.Public().(ed25519.PublicKey))}, Snapshot: &f.env}
}

func ownProfile(host string) hostproto.ClientProfile {
	return hostproto.ClientProfile{ID: "demo-main", Name: "Demo Online", Host: host, Port: 443, ServerKey: "0123456789abcdef01234567",
		SSL: true, Status: true, Game: "demo", Build: "DemoOnline1", Region: "eu", STUNServers: []string{"stun.ikemen.test:3478"}}
}

func TestWriteServersJSON(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{ServersJSONPath: `{"version":1,"default":"old","servers":[` +
		`{"id":"friends","name":"Friends","host":"friends.ikemen.test","port":7350,"server_key":"k","ssl":false,"status":true,"game":"demo","build":"DemoOnline1"},` +
		`{"id":"demo-main","name":"Old","host":"old.ikemen.test","port":443,"server_key":"k","ssl":true,"status":true,"game":"demo","build":"Old"}]}`})
	f := newSignedFixture(t, "play.ikemen.test", 1796000000)
	backup, err := WriteServersJSON(dir, []hostproto.ClientProfile{ownProfile("play.ikemen.test")}, f.directory())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(filepath.Base(backup), "servers.json.bak-") {
		t.Fatalf("backup %q", backup)
	}
	b, _ := os.ReadFile(filepath.Join(dir, filepath.FromSlash(ServersJSONPath)))
	var got hostproto.ClientProfilesFile
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	ids := []string{}
	for _, p := range got.Servers {
		ids = append(ids, p.ID)
	}
	if got.Default != "demo-main" || !slices.Equal(ids, []string{"demo-main", "friends"}) || got.Servers[0].DeviceIDScope != "install" || got.Servers[0].Host != "play.ikemen.test" {
		t.Fatalf("file %s", b)
	}
	if got.Directory == nil || got.Directory.MinSeq != 1796000000 || got.Directory.Snapshot == nil || slices.Contains(ids, "demo-sa") {
		t.Fatalf("directory %+v", got.Directory)
	}
	// The snapshot verifies like a download.
	a, _ := got.Directory.Anchors()
	if _, _, err := hostproto.VerifyList(*got.Directory.Snapshot, a, hostproto.TrustState{}, time.Now()); err != nil {
		t.Fatal(err)
	}
	// Written again at once: a backup made in the same second keeps the user's own file.
	orig, _ := os.ReadFile(backup)
	backup2, err := WriteServersJSON(dir, []hostproto.ClientProfile{ownProfile("play.ikemen.test")}, f.directory())
	if err != nil {
		t.Fatal(err)
	}
	if b2, _ := os.ReadFile(backup); backup2 == backup && !bytes.Equal(b2, orig) {
		t.Fatal("the second write in the same second replaced the first backup")
	}
	// Refusals: a default server outside the list, a snapshot the keys do not verify.
	other := ownProfile("play.ikemen.test")
	other.ID = "demo-other"
	if _, err := WriteServersJSON(dir, []hostproto.ClientProfile{other}, f.directory()); err == nil {
		t.Fatal("a default outside the list was written")
	}
	g := newSignedFixture(t, "play.ikemen.test", 5)
	d := f.directory()
	d.Snapshot = &g.env
	if _, err := WriteServersJSON(dir, []hostproto.ClientProfile{ownProfile("play.ikemen.test")}, d); err == nil {
		t.Fatal("a snapshot signed by another key was written")
	}
}

func TestWriteLocalProfile(t *testing.T) {
	dir := t.TempDir()
	p, err := WriteLocalProfile(dir, ownProfile("play.ikemen.test"), 17350)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(p)
	var f hostproto.ClientProfilesFile
	json.Unmarshal(b, &f)
	s := f.Servers[0]
	if filepath.ToSlash(p) != filepath.ToSlash(filepath.Join(dir, "data/online/servers-local.json")) || f.Default != "demo-main" || f.Directory != nil ||
		s.Host != "127.0.0.1" || s.Port != 17350 || s.SSL || s.DeviceIDScope != "install" || s.Game != "demo" || s.Build != "DemoOnline1" {
		t.Fatalf("local profile %s", b)
	}
}

// zipWorld is a game folder whose servers.json matches a data folder's creator keys and
// latest published list.
type zipWorld struct {
	st   *store.Store
	game string
	out  string
	fix  signedFixture
}

func newZipWorld(t *testing.T) *zipWorld {
	t.Helper()
	t.Setenv("IKEMEN_HOST_TEST", "1")
	w := &zipWorld{out: filepath.Join(t.TempDir(), "dist")}
	st, err := store.Open(filepath.Join(t.TempDir(), "data"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	w.st = st
	w.fix = newSignedFixture(t, "play.ikemen.test", 1796000000)
	d := w.fix.directory()
	if err := st.SaveCreatorKeys(store.CreatorKeys{Roots: d.Keys, Recovery: d.RecoveryKeys}); err != nil {
		t.Fatal(err)
	}
	os.MkdirAll(st.Path("creator", "published"), 0o700)
	os.WriteFile(st.Path("creator", "list.json"), []byte(`{"v":1,"list_id":"`+w.fix.listID+`","seq":1796000000}`), 0o600)
	os.WriteFile(st.Path("creator", "published", "1796000000.json"), hostproto.MarshalEnvelope(w.fix.env), 0o644)
	w.game = filepath.Join(t.TempDir(), "Demo")
	writeFiles(t, w.game, map[string]string{
		"Ikemen_GO_Linux":                     "\x7fELF linux",
		"Ikemen_GO.exe":                       "MZ windows",
		"Ikemen_GO.desktop":                   "[Desktop Entry]",
		"ikemen-go.png":                       "png",
		"lib/libSDL2.so.0":                    "so",
		"lib/SDL2.dll":                        "dll",
		"external/script/online.lua":          "nakama.connect()\n",
		"data/system.def":                     "[Title Info]\nmenu.itemname.exit = EXIT\n",
		"chars/kfm/kfm.def":                   "[Info]\n",
		"save/config.ini":                     "[Config]\nMotif = data/system.def\n[Netplay]\nIP.localhost = 127.0.0.1\n",
		"save/nakama_device_id":               "device",
		"save/stats.json":                     "{}",
		"save/ranked_pending.json":            "{}",
		"save/online_servers_cache.json":      "{}",
		"save/online_server_choice.json":      "{}",
		"save/logs/game.log":                  "log",
		"save/replays/r.replay":               "replay",
		"cache/shader.bin":                    "x",
		"nakama/modules/main.lua":             "return 1",
		"data/online/servers-local.json":      "{}",
		"data/online/servers.json.bak-1":      "{}",
		"data/system.def.bak-20261201-120000": "x",
		"Thumbs.db":                           "junk",
	})
	os.Chmod(filepath.Join(w.game, "Ikemen_GO_Linux"), 0o644) // made executable in the zip anyway
	w.writeServers(t, ownProfile("play.ikemen.test"), &d)
	return w
}

func (w *zipWorld) writeServers(t *testing.T, own hostproto.ClientProfile, d *hostproto.Directory) {
	t.Helper()
	if d != nil {
		d.MinSeq = w.fix.list.Seq
	}
	f := hostproto.ClientProfilesFile{Version: 1, Default: own.ID, Servers: []hostproto.ClientProfile{own}, Directory: d}
	b, _ := json.Marshal(f)
	writeFiles(t, w.game, map[string]string{ServersJSONPath: string(b)})
}

func zipNames(t *testing.T, p string) map[string]fs.FileMode {
	t.Helper()
	zr, err := zip.OpenReader(p)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	out := map[string]fs.FileMode{}
	for _, f := range zr.File {
		out[f.Name] = f.Mode()
	}
	return out
}

func TestPackageZip(t *testing.T) {
	w := newZipWorld(t)
	writeFiles(t, w.game, map[string]string{
		"save/Nakama_Device_ID":  "device", // the same file on Windows and macOS
		"art/src/big.psd":        "psd",    // "*.psd" matches below folders, as fnmatch does
		"stages/old/x/stage.def": "[Info]", // "stages/old*" matches below folders too
		"stages/new/stage.def":   "[Info]",
		"data/world.txt":         "rw",
		// the engine's leftover temp files from an interrupted write
		"save/ranked_pending.json.tmp":       "{}",
		"save/online_servers_cache.json.tmp": "{}",
		"save/.config.ini.tmp-0123456789ab":  "x",
	})
	os.Chmod(filepath.Join(w.game, "data", "world.txt"), 0o666)
	zips, err := PackageZip(w.game, ZipOptions{OutDir: w.out, Store: w.st, Exclude: []string{"chars/kfm/", "*.psd", "stages/old*", "# comment"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(zips) != 2 || filepath.Base(zips[0]) != "DemoOnline1-windows.zip" || filepath.Base(zips[1]) != "DemoOnline1-linux.zip" {
		t.Fatalf("zips %v", zips)
	}
	win, lin := zipNames(t, zips[0]), zipNames(t, zips[1])
	for _, n := range []string{"save/nakama_device_id", "save/stats.json", "save/ranked_pending.json", "save/online_servers_cache.json",
		"save/online_server_choice.json", "save/logs/game.log", "save/replays/r.replay", "cache/shader.bin", "nakama/modules/main.lua",
		"data/online/servers-local.json", "data/online/servers.json.bak-1", "Thumbs.db", "chars/kfm/kfm.def",
		"save/Nakama_Device_ID", "art/src/big.psd", "stages/old/x/stage.def",
		"save/ranked_pending.json.tmp", "save/online_servers_cache.json.tmp", "save/.config.ini.tmp-0123456789ab"} {
		if _, ok := lin["DemoOnline1/"+n]; ok {
			t.Errorf("%s is in the zip", n)
		}
	}
	for _, n := range []string{"save/logs/", "save/replays/", "data/online/servers.json", "save/config.ini", "external/script/online.lua"} {
		if _, ok := lin["DemoOnline1/"+n]; !ok {
			t.Errorf("%s is missing", n)
		}
	}
	if m := lin["DemoOnline1/Ikemen_GO_Linux"]; m&0o111 == 0 {
		t.Errorf("Ikemen_GO_Linux mode %v", m)
	}
	if _, ok := lin["DemoOnline1/stages/new/stage.def"]; !ok {
		t.Error("stages/new/stage.def is missing")
	}
	if m := lin["DemoOnline1/data/world.txt"]; m.Perm() != 0o644 {
		t.Errorf("data/world.txt mode %v, want 0644", m.Perm())
	}
	for n, want := range map[string][2]bool{ // name: in windows, in linux
		"Ikemen_GO.exe": {true, false}, "Ikemen_GO_Linux": {false, true}, "Ikemen_GO.desktop": {false, true},
		"lib/SDL2.dll": {true, false}, "lib/libSDL2.so.0": {false, true},
	} {
		_, inWin := win["DemoOnline1/"+n]
		_, inLin := lin["DemoOnline1/"+n]
		if inWin != want[0] || inLin != want[1] {
			t.Errorf("%s: windows %v linux %v", n, inWin, inLin)
		}
	}
}

func TestPackageZipRefusals(t *testing.T) {
	relay := func(w *zipWorld) string { s, _ := w.st.RelaySecret(); return s }
	host := func(w *zipWorld) string { k, _ := w.st.HostKey(); return strings.ToUpper(hexOf(k.Seed())) }
	tests := []struct {
		name  string
		setup func(t *testing.T, w *zipWorld) ZipOptions
	}{
		{"data folder inside the game folder", func(t *testing.T, w *zipWorld) ZipOptions {
			st, err := store.Open(filepath.Join(w.game, "hostdata"))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { st.Close() })
			st.SaveCreatorKeys(store.CreatorKeys{Roots: w.fix.directory().Keys, Recovery: w.fix.directory().RecoveryKeys})
			return ZipOptions{OutDir: w.out, Store: st}
		}},
		{"zip inside the game folder", func(t *testing.T, w *zipWorld) ZipOptions {
			return ZipOptions{OutDir: filepath.Join(w.game, "dist"), Store: w.st}
		}},
		{"an .ikkey file", func(t *testing.T, w *zipWorld) ZipOptions {
			writeFiles(t, w.game, map[string]string{"data/root.ikkey": "{}"})
			return ZipOptions{}
		}},
		{"an invite file", func(t *testing.T, w *zipWorld) ZipOptions {
			writeFiles(t, w.game, map[string]string{"demo-sa.ikinvite": "IKH1-INV-x"})
			return ZipOptions{}
		}},
		{"a host key file", func(t *testing.T, w *zipWorld) ZipOptions {
			writeFiles(t, w.game, map[string]string{"save/host_ed25519.json": "{}"})
			return ZipOptions{}
		}},
		{"a .pem file", func(t *testing.T, w *zipWorld) ZipOptions {
			writeFiles(t, w.game, map[string]string{"data/server.pem": "x"})
			return ZipOptions{}
		}},
		{"a keys folder", func(t *testing.T, w *zipWorld) ZipOptions {
			writeFiles(t, w.game, map[string]string{"data/keys/readme.txt": "x"})
			return ZipOptions{}
		}},
		{"a secrets folder", func(t *testing.T, w *zipWorld) ZipOptions {
			writeFiles(t, w.game, map[string]string{"secrets/a.txt": "x"})
			return ZipOptions{}
		}},
		{"a .lua file holding the relay secret", func(t *testing.T, w *zipWorld) ZipOptions {
			writeFiles(t, w.game, map[string]string{"external/mods/x.lua": "local s = '" + relay(w) + "'\n"})
			return ZipOptions{}
		}},
		{"a .def file holding the host key seed in upper-case hex", func(t *testing.T, w *zipWorld) ZipOptions {
			writeFiles(t, w.game, map[string]string{"data/x.def": "seed = " + host(w) + "\n"})
			return ZipOptions{}
		}},
		{"default host is a loopback address", func(t *testing.T, w *zipWorld) ZipOptions {
			d := w.fix.directory()
			w.writeServers(t, ownProfile("127.0.0.1"), &d)
			return ZipOptions{}
		}},
		{"default host is an example name", func(t *testing.T, w *zipWorld) ZipOptions {
			d := w.fix.directory()
			w.writeServers(t, ownProfile("online.example.com"), &d)
			return ZipOptions{}
		}},
		{"saved join addresses", func(t *testing.T, w *zipWorld) ZipOptions {
			writeFiles(t, w.game, map[string]string{"save/config.ini": "[Netplay]\nIP.Friend = 203.0.113.9\n"})
			return ZipOptions{}
		}},
		{"directory keys of another creator", func(t *testing.T, w *zipWorld) ZipOptions {
			d := newSignedFixture(t, "play.ikemen.test", 1796000000).directory()
			w.writeServers(t, ownProfile("play.ikemen.test"), &d)
			return ZipOptions{}
		}},
		{"snapshot not the latest list", func(t *testing.T, w *zipWorld) ZipOptions {
			os.WriteFile(w.st.Path("creator", "list.json"), []byte(`{"v":1,"seq":1796000001}`), 0o600)
			os.WriteFile(w.st.Path("creator", "published", "1796000001.json"), hostproto.MarshalEnvelope(newSignedFixture(t, "play.ikemen.test", 1796000001).env), 0o644)
			return ZipOptions{}
		}},
		{"default server not in the list", func(t *testing.T, w *zipWorld) ZipOptions {
			d := w.fix.directory()
			p := ownProfile("play.ikemen.test")
			p.ID = "demo-other"
			w.writeServers(t, p, &d)
			return ZipOptions{}
		}},
		{"no directory although this computer is the creator", func(t *testing.T, w *zipWorld) ZipOptions {
			w.writeServers(t, ownProfile("play.ikemen.test"), nil)
			return ZipOptions{}
		}},
		{"a link to a file in the data folder", func(t *testing.T, w *zipWorld) ZipOptions {
			// creator/keys.json holds no secret value, so only the link rule can catch it.
			if err := os.Symlink(w.st.Path("creator", "keys.json"), filepath.Join(w.game, "data", "keys.bin")); err != nil {
				t.Skip("no symlinks here")
			}
			return ZipOptions{}
		}},
		{"directory list_id not the signed list's", func(t *testing.T, w *zipWorld) ZipOptions {
			d := w.fix.directory()
			d.ListID = "lst_0000000000000000"
			w.writeServers(t, ownProfile("play.ikemen.test"), &d)
			return ZipOptions{}
		}},
		{"a link to a folder", func(t *testing.T, w *zipWorld) ZipOptions {
			if err := os.Symlink(filepath.Join(w.game, "data"), filepath.Join(w.game, "datalink")); err != nil {
				t.Skip("no symlinks here")
			}
			return ZipOptions{}
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			w := newZipWorld(t)
			opt := tc.setup(t, w)
			if opt.Store == nil {
				opt.Store, opt.OutDir = w.st, w.out
			}
			zips, err := PackageZip(w.game, opt)
			if !errors.Is(err, ErrRefused) {
				t.Fatalf("not refused: %v %v", zips, err)
			}
			if ents, _ := os.ReadDir(w.out); len(ents) > 0 {
				t.Fatalf("left files in the output: %v", ents)
			}
		})
	}
}

func hexOf(b []byte) string {
	const digits = "0123456789abcdef"
	out := make([]byte, 0, 2*len(b))
	for _, c := range b {
		out = append(out, digits[c>>4], digits[c&15])
	}
	return string(out)
}

// makeAPK writes an APK-like zip with the game's scripts and a libmain.so of revision rev.
func makeAPK(t *testing.T, game, rev string, changeScript bool) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "ikemen-go.apk")
	f, _ := os.Create(p)
	zw := zip.NewWriter(f)
	b, _ := os.ReadFile(filepath.Join(game, "external", "script", "online.lua"))
	if changeScript {
		b = append(b, "-- other\n"...)
	}
	w, _ := zw.Create("assets/external/script/online.lua")
	w.Write(b)
	w, _ = zw.Create("lib/arm64-v8a/libmain.so")
	io.WriteString(w, "\x7fELF ... vcs.revision="+rev+" ...")
	zw.Close()
	f.Close()
	return p
}

func TestPackageZipAndroid(t *testing.T) {
	w := newZipWorld(t)
	rev := strings.Repeat("ab", 20)
	writeFiles(t, w.game, map[string]string{"Ikemen_GO_Linux": "\x7fELF vcs.revision=" + rev + " end"})
	for _, tc := range []struct {
		name   string
		apk    string
		refuse bool
	}{
		{"script differs", makeAPK(t, w.game, rev, true), true},
		{"other engine", makeAPK(t, w.game, strings.Repeat("cd", 20), false), true},
		{"matching", makeAPK(t, w.game, rev, false), false},
	} {
		zips, err := PackageZip(w.game, ZipOptions{OutDir: w.out, Store: w.st, AndroidAPK: tc.apk, Platforms: []string{"linux"}})
		if tc.refuse {
			if !errors.Is(err, ErrRefused) {
				t.Fatalf("%s: %v", tc.name, err)
			}
			continue
		}
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		a := zipNames(t, zips[len(zips)-1])
		if filepath.Base(zips[len(zips)-1]) != "DemoOnline1-android.zip" {
			t.Fatalf("zips %v", zips)
		}
		for n, want := range map[string]bool{
			"DemoOnline1-Android/ikemen-go.apk": true, "DemoOnline1-Android/READ ME - ANDROID.txt": true,
			"DemoOnline1-Android/DemoOnline1/data/system.def": true, "DemoOnline1-Android/DemoOnline1/Ikemen_GO_Linux": false,
			"DemoOnline1-Android/DemoOnline1/lib/SDL2.dll": false, "DemoOnline1-Android/DemoOnline1/Ikemen_GO.exe": false,
		} {
			if _, ok := a[n]; ok != want {
				t.Errorf("%s in the Android zip: %v", n, ok)
			}
		}
	}
}

// TestFnmatch: zip-exclude patterns match as Python's fnmatch.fnmatch does in the script.
func TestFnmatch(t *testing.T) {
	for _, tc := range []struct {
		pat, name string
		want      bool
	}{
		{"*.psd", "a/b/c.psd", true},
		{"*.psd", "c.psd.bak", false},
		{"chars/*", "chars/kfm/kfm.def", true},
		{"chars/k?m/", "chars/kfm/", true},
		{"[!a]bc", "xbc", true},
		{"[!a]bc", "abc", false},
		{"[a-c]x", "bx", true},
		{"[]]x", "]x", true},
		{"[x", "[x", true},
		{"a.b", "aXb", false},
		{"ünï*.def", "ünïcode.def", true},
		{"(x)+", "(x)+", true},
	} {
		re := regexp.MustCompile(fnmatchRegexp(tc.pat))
		if got := re.MatchString(tc.name); got != tc.want {
			t.Errorf("fnmatch(%q, %q) = %v, want %v", tc.name, tc.pat, got, tc.want)
		}
	}
}

func TestExcludedLeftovers(t *testing.T) {
	for rel, want := range map[string]bool{
		"save/ranked_pending.json":         true,
		"save/ranked_pending.json.tmp":     true,
		"save/RANKED_PENDING.JSON.TMP":     true,
		"save/online_server_choice.json.1": true,
		"save/nakama_device_id.old":        true,
		"save/anything.tmp":                true,
		"save/.stats.json.tmp-a1b2c3":      true,
		"data/online/servers-local.json~":  false,
		"data/online/servers-local.json.x": true,
		"save/config.ini":                  false,
		"save/ranked_pending.jsonl":        false,
		"data/notes.tmp":                   false,
		"chars/kfm/kfm.def":                false,
	} {
		if got := excluded(rel, path.Base(rel), nil); got != want {
			t.Errorf("excluded(%q) = %v, want %v", rel, got, want)
		}
	}
}
