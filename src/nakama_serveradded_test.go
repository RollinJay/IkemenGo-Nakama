package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	lua "github.com/yuin/gopher-lua"

	"github.com/ikemen-engine/Ikemen-GO/nakama/hostproto"
)

// Servers the player adds (nakama_serveradded.go). Example names only.

func slBool(b bool) *bool { return &b }

func TestAddedServerAddressValidation(t *testing.T) {
	for _, c := range []struct {
		in   string
		host string
		port int
		bad  bool
	}{
		{in: "play.example.org", host: "play.example.org", port: 7350},
		{in: "Play.Example.ORG:443", host: "play.example.org", port: 443},
		{in: "  lan-pc  ", host: "lan-pc", port: 7350},
		{in: "192.168.1.20:7350", host: "192.168.1.20", port: 7350},
		{in: "[2001:db8::1]", host: "2001:db8::1", port: 7350},
		{in: "[2001:DB8::1]:8000", host: "2001:db8::1", port: 8000},
		{in: "a.example.org:1", host: "a.example.org", port: 1},
		{in: "a.example.org:65535", host: "a.example.org", port: 65535},
		{in: "", bad: true},
		{in: "https://play.example.org", bad: true},
		{in: "play.example.org/path", bad: true},
		{in: "user@play.example.org", bad: true},
		{in: "play.example.org:0", bad: true},
		{in: "play.example.org:65536", bad: true},
		{in: "play.example.org:", bad: true},
		{in: "play.example.org:+80", bad: true},
		{in: "play.example.org:80x", bad: true},
		{in: "2001:db8::1", bad: true},
		{in: "[2001:db8::1", bad: true},
		{in: "[2001:db8::1]8000", bad: true},
		{in: "[192.168.1.20]", bad: true},
		{in: "[fe80::1%eth0]", bad: true},
		{in: "1.2.3", bad: true},
		{in: "999.1.1.1", bad: true},
		{in: "-bad.example.org", bad: true},
		{in: "bad-.example.org", bad: true},
		{in: "under_score.example.org", bad: true},
		{in: "two..dots.example.org", bad: true},
		{in: "play.example.org.", bad: true},
		{in: "play example.org", bad: true},
		{in: strings.Repeat("a", 64) + ".example.org", bad: true},
		{in: strings.Repeat(strings.Repeat("a", 60)+".", 4) + "example.org", bad: true}, // 255 characters
		{in: strings.Repeat(strings.Repeat("a", 60)+".", 4) + "org", host: strings.Repeat(strings.Repeat("a", 60)+".", 4) + "org", port: 7350},
	} {
		host, port, err := parseServerAddress(c.in)
		if c.bad {
			if err == nil {
				t.Errorf("%q: accepted as %s:%d", c.in, host, port)
			}
			continue
		}
		if err != nil || host != c.host || port != c.port {
			t.Errorf("%q: %q %d %v, want %q %d", c.in, host, port, err, c.host, c.port)
		}
	}

	g := newSLGame(t, slProfilesJSON(t, nil), (&slFailingNet{}).network())
	d := g.open(t)
	for _, c := range []struct {
		name, key string
		bad       bool
	}{
		{"", "abc", false},
		{"My Tournament", "k", false},
		{strings.Repeat("n", 32), strings.Repeat("k", 128), false},
		{strings.Repeat("n", 33), "k", true},
		{"Café", "k", true},
		{"tab\there", "k", true},
		{"ok", "", true},
		{"ok", "has space", true},
		{"ok", strings.Repeat("k", 129), true},
		{"ok", "café", true},
	} {
		_, err := d.addServer(c.name, "valid.example.org", nil, c.key)
		if (err != nil) != c.bad {
			t.Errorf("name %q key %q: %v", c.name, c.key, err)
		}
	}

	// An IPv4 address written as IPv6 (::ffff:a.b.c.d) is refused in a
	// saved or imported entry too, as when typed, and compares as the
	// IPv4 address it is: such an entry cannot pass for another server
	// than the official one at that address.
	for _, host := range []string{"::ffff:203.0.113.5", "[::ffff:203.0.113.5]", "::FFFF:CB00:7105"} {
		if e, err := normalizeAddedEntry(serverAddedEntry{Host: host, ServerKey: "k"}); err == nil {
			t.Errorf("%q: accepted as %q", host, e.Host)
		}
	}
	if a, b := hostPortKey("::ffff:203.0.113.5", 7350), hostPortKey("203.0.113.5", 0); a != b {
		t.Errorf("mapped address key %q, IPv4 key %q", a, b)
	}
}

// The file round trip, the TLS default and the name default.
func TestAddedServerPersistence(t *testing.T) {
	g := newSLGame(t, slProfilesJSON(t, nil), (&slFailingNet{}).network())
	d := g.open(t)
	a, err := d.addServer("", "tourney.example.org:443", nil, "tourneykey")
	if err != nil {
		t.Fatal(err)
	}
	b, err := d.addServer("LAN", "192.168.1.20", nil, "lankey")
	if err != nil {
		t.Fatal(err)
	}
	c, err := d.addServer("Plain 443", "plain.example.org:443", slBool(false), "k")
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(g.save, "online_servers_added.json"))
	if err != nil {
		t.Fatal(err)
	}
	var f serverAddedFile
	if err := json.Unmarshal(data, &f); err != nil || f.V != 1 || len(f.Servers) != 3 {
		t.Fatalf("file %s (%v)", data, err)
	}
	if _, err := os.Stat(filepath.Join(g.save, "online_servers_added.json.tmp")); !os.IsNotExist(err) {
		t.Fatal("temporary file left")
	}
	want := map[string]serverAddedEntry{
		a: {ID: a, Name: "tourney.example.org", Host: "tourney.example.org", Port: 443, SSL: true, ServerKey: "tourneykey"},
		b: {ID: b, Name: "LAN", Host: "192.168.1.20", Port: 7350, SSL: false, ServerKey: "lankey"},
		c: {ID: c, Name: "Plain 443", Host: "plain.example.org", Port: 443, SSL: false, ServerKey: "k"},
	}
	for _, e := range f.Servers {
		w := want[e.ID]
		if !e.AddedAt.Equal(slT0) {
			t.Errorf("%s: added_at %v", e.ID, e.AddedAt)
		}
		e.AddedAt = time.Time{}
		if !reflect.DeepEqual(e, w) {
			t.Errorf("saved %+v, want %+v", e, w)
		}
	}
	// Read again at the next start.
	d2 := g.open(t)
	d2.mu.Lock()
	cands := d2.candidatesLocked()
	d2.mu.Unlock()
	if len(cands) != 4 || cands[0].Profile.ID != "home" {
		t.Fatalf("candidates %+v", cands)
	}
	for _, x := range cands[1:] {
		w := want[x.Profile.ID]
		p := x.Profile
		if x.Source != serverSourceAdded || p.Host != w.Host || p.Port != w.Port || p.SSL != w.SSL || p.ServerKey != w.ServerKey ||
			p.Name != w.Name || p.Game != "demo" || p.Build != "DemoOnline1" || p.DeviceIDScope != "server" ||
			!reflect.DeepEqual(p.STUNServers, slHome().STUNServers) {
			t.Errorf("after a restart: %+v", x)
		}
	}
	// A damaged file is left alone and not used.
	if err := os.WriteFile(filepath.Join(g.save, "online_servers_added.json"), []byte("{"), 0644); err != nil {
		t.Fatal(err)
	}
	if d3 := g.open(t); len(d3.added) != 0 {
		t.Fatalf("damaged file used: %+v", d3.added)
	}
}

// The id is a hash of the address: the same address again updates the
// entry (case and the default port do not matter), another one adds one.
func TestAddedServerIDStableAndUpdate(t *testing.T) {
	g := newSLGame(t, slProfilesJSON(t, nil), (&slFailingNet{}).network())
	d := g.open(t)
	id, err := d.addServer("First", "tourney.example.org", nil, "key1")
	if err != nil {
		t.Fatal(err)
	}
	if id != addedServerID("tourney.example.org", 7350) || !strings.HasPrefix(id, "added-") || len(id) != 16 || !hostproto.ValidServerID(id) {
		t.Fatalf("id %q", id)
	}
	g.clock.set(slT0.Add(time.Hour))
	id2, err := d.addServer("Renamed", "TOURNEY.example.org:7350", slBool(true), "key2")
	if err != nil || id2 != id {
		t.Fatalf("again: %q %v", id2, err)
	}
	if len(d.added) != 1 {
		t.Fatalf("%d entries", len(d.added))
	}
	e := d.added[0]
	if e.Name != "Renamed" || e.ServerKey != "key2" || !e.SSL || !e.AddedAt.Equal(slT0) {
		t.Fatalf("updated entry %+v", e)
	}
	other, _ := d.addServer("", "tourney.example.org:7351", nil, "k")
	if other == id || len(d.added) != 2 {
		t.Fatalf("other port: %q", other)
	}
	// The same id in every run and on every computer.
	if addedServerID("tourney.example.org", 7350) != id {
		t.Fatal("not stable")
	}
}

func writeImport(t *testing.T, g *slGame, name string, p NakamaServerProfiles) {
	t.Helper()
	dir := filepath.Join(g.save, "online_servers")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), slMustJSON(t, p), 0644); err != nil {
		t.Fatal(err)
	}
}

// A profiles file in save/online_servers/: its servers are offered as added
// ones, with the derived device id whatever the file says, and cannot be
// removed or overwritten in the game.
func TestAddedServerImportFolder(t *testing.T) {
	g := newSLGame(t, slProfilesJSON(t, nil), (&slFailingNet{}).network())
	writeImport(t, g, "tourney.json", NakamaServerProfiles{Version: 1, Servers: []NakamaServerProfile{
		{ID: "home", Name: "Tourney", Host: "tourney.example.org", Port: 7350, ServerKey: "tk", DeviceID: "stolen-install-id",
			DeviceIDScope: "install", Username: "someone", Game: "other", Build: "other"},
		{ID: "bad", Name: "Bad", Host: "https://x.example.org", ServerKey: "k"},
	}})
	if err := os.WriteFile(filepath.Join(g.save, "online_servers", "notes.txt"), []byte("not json"), 0644); err != nil {
		t.Fatal(err)
	}
	d := g.open(t)
	d.mu.Lock()
	cands := d.candidatesLocked()
	d.mu.Unlock()
	if len(cands) != 2 {
		t.Fatalf("candidates %+v", cands)
	}
	c := cands[1]
	p := c.Profile
	if c.Source != serverSourceAdded || p.ID != addedServerID("tourney.example.org", 7350) || p.Name != "Tourney" ||
		p.DeviceID != "" || p.Username != "" || p.DeviceIDScope != "server" || p.Game != "demo" || p.Build != "DemoOnline1" {
		t.Fatalf("imported %+v", c)
	}
	if _, err := d.removeServer(p.ID); err == nil || !strings.Contains(err.Error(), "save/online_servers/tourney.json") {
		t.Fatalf("remove: %v", err)
	}
	if _, err := d.addServer("Mine", "tourney.example.org", nil, "k"); err == nil {
		t.Fatal("an imported server was overwritten")
	}
	if _, err := os.Stat(filepath.Join(g.save, "online_servers_added.json")); !os.IsNotExist(err) {
		t.Fatal("the imported server was written to the player's file")
	}
	// The player's own servers are saved without the imported ones.
	if _, err := d.addServer("Mine", "mine.example.org", nil, "k"); err != nil {
		t.Fatal(err)
	}
	var f serverAddedFile
	data, _ := os.ReadFile(filepath.Join(g.save, "online_servers_added.json"))
	if json.Unmarshal(data, &f); len(f.Servers) != 1 || f.Servers[0].Host != "mine.example.org" {
		t.Fatalf("file %s", data)
	}
}

// Added servers never count for the automatic choice: not for
// auto_available, not for a pick, not for the closer-server rule, and an
// automatic choice naming one is not used.
func TestAddedServerNeverAuto(t *testing.T) {
	slWithSys(t, t.TempDir(), map[string]string{})
	// One official server and one added: no automatic choice.
	snap := slList(t, slListOpts{servers: []hostproto.ServerEntry{slEntry("home", "home.ikemen.test", "active")}})
	g := newSLGame(t, slProfilesJSON(t, slDirectory(&snap, 0)), (&slFailingNet{}).network())
	d := g.open(t)
	added, err := d.addServer("Fast", "fast.ikemen.test", nil, "k")
	if err != nil {
		t.Fatal(err)
	}
	d.setAutoAllowed(true)
	if v := d.view(); v.AutoAvailable || v.PickDue || len(v.Servers) != 2 {
		t.Fatalf("view %+v", v)
	}
	if !d.ready() {
		t.Fatal("a pick started for one official server")
	}

	// Two official servers and a faster added one.
	cands := []serverCandidate{
		{Profile: NakamaServerProfile{ID: "home"}, Source: serverSourceShipped},
		{Profile: NakamaServerProfile{ID: "sa"}, Source: serverSourceList},
		{Profile: NakamaServerProfile{ID: added}, Source: serverSourceAdded},
	}
	pings := map[string]int{"home": 200, "sa": 120, added: 5}
	if best, ok := closerServer(cands, "home", pings); !ok || best != "sa" {
		t.Fatalf("closer %q %v", best, ok)
	}
	if best, ok := closerServer(cands, "sa", map[string]int{"home": 150, "sa": 120, added: 1}); ok {
		t.Fatalf("an added server is closer: %q", best)
	}
	d.mu.Lock()
	d.pickLocked(cands, pings)
	picked := d.choice.ServerID
	d.mu.Unlock()
	if picked != "sa" {
		t.Fatalf("picked %q", picked)
	}

	// An automatic choice naming an added server (a hand-edited file) is
	// not used; a manual one is.
	g2 := newPickGame(t, nil)
	d2 := g2.open(t)
	id, err := d2.addServer("Mine", "mine.ikemen.test", nil, "k")
	if err != nil {
		t.Fatal(err)
	}
	d2.mu.Lock()
	d2.choice = serverChoice{V: 1, Mode: serverModeAuto, ServerID: id, LoggedIn: true, PickedAt: slT0}
	cands2 := d2.candidatesLocked()
	sel, _ := d2.resolveDueLocked(cands2)
	sticky := d2.stickyAutoLocked(cands2)
	d2.mu.Unlock()
	if sel.Profile.ID != "home" || sticky {
		t.Fatalf("auto choice of an added server: %s sticky %v", sel.Profile.ID, sticky)
	}
	if err := d2.selectServer(id); err != nil {
		t.Fatal(err)
	}
	if p, err := d2.chosen(); err != nil || p.ID != id || p.DeviceIDScope != "server" {
		t.Fatalf("manual choice %+v %v", p, err)
	}
	if v := d2.view(); !v.AutoAvailable || v.Better != "" {
		t.Fatalf("view %+v", v)
	}
	// The pick of a player who allowed it pings the official servers only.
	d2.selectServer("auto")
	d2.setAutoAllowed(true)
	slWaitReady(t, d2)
	g2.n.mu.Lock()
	dials := append([]string(nil), g2.n.dials...)
	g2.n.mu.Unlock()
	for _, dial := range dials {
		if strings.HasPrefix(dial, "mine.ikemen.test") {
			t.Fatal("the pick pinged an added server")
		}
	}
	if p, _ := d2.chosen(); isAddedServerID(p.ID) {
		t.Fatal("an added server was picked")
	}
}

// An added server signs in with the id derived for its host and port, never
// the install's, also at the host of a shipped install-scoped profile; the
// address of an official server cannot be added at all.
func TestAddedServerDeviceIDScope(t *testing.T) {
	slWithSys(t, t.TempDir(), map[string]string{})
	install, err := loadOrCreateNakamaDeviceID()
	if err != nil {
		t.Fatal(err)
	}
	listed := slEntry("sa", "sa.ikemen.test", "active")
	snap := slList(t, slListOpts{servers: []hostproto.ServerEntry{slEntry("home", "home.ikemen.test", "active"), listed}})
	g := newSLGame(t, slProfilesJSON(t, slDirectory(&snap, 0)), (&slFailingNet{}).network())
	writeImport(t, g, "same.json", NakamaServerProfiles{Servers: []NakamaServerProfile{
		{Name: "Same as home", Host: "HOME.ikemen.test", Port: 443, ServerKey: "k", DeviceIDScope: "install"}}})
	d := g.open(t)

	for _, addr := range []string{"home.ikemen.test:443", "Home.Ikemen.Test:443", "sa.ikemen.test:443"} {
		if _, err := d.addServer("", addr, nil, "k"); err == nil || !strings.Contains(err.Error(), "already one of the game's own servers") {
			t.Errorf("%s: %v", addr, err)
		}
	}
	// An IP address is compared in its usual form.
	if hostPortKey("[2001:DB8:0::1]", 0) != hostPortKey("2001:db8::1", 7350) {
		t.Fatal("IPv6 forms differ")
	}
	// The import at home's address is not offered: home is.
	d.mu.Lock()
	cands := d.candidatesLocked()
	d.mu.Unlock()
	for _, c := range cands {
		if c.Source == serverSourceAdded {
			t.Fatalf("an added server at an official address: %+v", c)
		}
	}

	// The same host on another port is another server: derived id.
	id, err := d.addServer("", "home.ikemen.test:7350", nil, "k")
	if err != nil {
		t.Fatal(err)
	}
	p, ok := d.lookup(id)
	if !ok || p.DeviceIDScope != "server" || p.DeviceID != "" || p.Username != "" {
		t.Fatalf("lookup %+v %v", p, ok)
	}
	cfg := p.clientConfig()
	if cfg.DeviceIDScope != "server" || cfg.DeviceID != "" {
		t.Fatalf("client config %+v", cfg)
	}
	got, err := nakamaDeviceIDFor(NakamaServerProfile{Host: cfg.Host, Port: cfg.Port, DeviceIDScope: cfg.DeviceIDScope})
	if err != nil || got == install || got != deriveNakamaDeviceID(install, "home.ikemen.test", 7350) {
		t.Fatalf("device id %q (install %q) %v", got, install, err)
	}
	// Even a profile made for an added server at a shipped host and port
	// (as an import of one would be) has the server scope.
	a := addedServer{serverAddedEntry: serverAddedEntry{ID: addedServerID("home.ikemen.test", 443), Name: "x", Host: "home.ikemen.test", Port: 443, ServerKey: "k"}}
	ap := d.addedProfile(a)
	if ap.DeviceIDScope != "server" || ap.DeviceID != "" {
		t.Fatalf("added profile %+v", ap)
	}
	if id, _ := nakamaDeviceIDFor(ap); id == install {
		t.Fatal("the install id for an added server")
	}
}

// Removing the chosen server goes back to the default.
func TestAddedServerRemoveSelected(t *testing.T) {
	slWithSys(t, t.TempDir(), map[string]string{})
	g := newSLGame(t, slProfilesJSON(t, nil), (&slFailingNet{}).network())
	d := g.open(t)
	id, err := d.addServer("Mine", "mine.example.org", nil, "k")
	if err != nil {
		t.Fatal(err)
	}
	if err := d.selectServer(id); err != nil {
		t.Fatal(err)
	}
	d.markLoggedIn(NakamaConfig{Host: "mine.example.org", Port: 7350})
	if p, _ := d.chosen(); p.ID != id {
		t.Fatalf("chosen %s", p.ID)
	}
	if _, err := d.removeServer("home"); err == nil {
		t.Fatal("an official server was removed")
	}
	if _, err := d.removeServer(id); err != nil {
		t.Fatal(err)
	}
	if p, _ := d.chosen(); p.ID != "home" {
		t.Fatalf("after removal: %s", p.ID)
	}
	var c serverChoice
	data, _ := os.ReadFile(filepath.Join(g.save, "online_server_choice.json"))
	if err := json.Unmarshal(data, &c); err != nil {
		t.Fatal(err)
	}
	if c.ServerID != "" || c.Mode != serverModeAuto || c.LoggedIn {
		t.Fatalf("choice %+v", c)
	}
	if d2 := g.open(t); len(d2.added) != 0 {
		t.Fatal("removed server read again")
	}
	if _, err := d.removeServer(id); err == nil {
		t.Fatal("removed twice")
	}
}

func TestAddedServerLimit(t *testing.T) {
	g := newSLGame(t, slProfilesJSON(t, nil), (&slFailingNet{}).network())
	d := g.open(t)
	for i := 0; i < serverAddedMax; i++ {
		if _, err := d.addServer("", fmt.Sprintf("s%d.example.org", i), nil, "k"); err != nil {
			t.Fatalf("server %d: %v", i, err)
		}
	}
	if _, err := d.addServer("", "one-more.example.org", nil, "k"); err == nil {
		t.Fatal("33 servers")
	}
	// Changing one of them still works.
	if _, err := d.addServer("Renamed", "s3.example.org", nil, "k2"); err != nil {
		t.Fatal(err)
	}
	// Imports count too: at most 32 are read.
	writeImport(t, g, "more.json", NakamaServerProfiles{Servers: []NakamaServerProfile{{Name: "More", Host: "more.example.org", ServerKey: "k"}}})
	if d2 := g.open(t); len(d2.added) != serverAddedMax {
		t.Fatalf("%d read", len(d2.added))
	}
}

// The Lua API: addServer, removeServer, and serverList's official, host,
// port and order (official first, then added by name).
func TestAddedServerLuaAPI(t *testing.T) {
	g := newPickGame(t, nil)
	slWithSys(t, g.base, map[string]string{})
	oldNotify := serverDirNotify
	t.Cleanup(func() { serverDirNotify = oldNotify })
	d, err := serverDirectoryFor(defaultNakamaProfilePath)
	if err != nil {
		t.Fatal(err)
	}
	d.now, d.netw, d.notify = g.clock.now, g.n.network(), nil

	l := lua.NewState()
	defer l.Close()
	api := l.NewTable()
	nakamaServerListInit(l, api, newNakamaLuaHandlers())
	l.SetGlobal("nakama", api)
	if err := l.DoString(`
		local id, err = nakama.addServer({name = 'Zeta Cup', address = 'zeta.example.org:443', server_key = 'zk'})
		assert(type(id) == 'string' and id:sub(1, 6) == 'added-' and err == nil, tostring(err))
		local id2 = assert(nakama.addServer({name = 'alpha lan', address = '[2001:db8::7]', server_key = 'ak', ssl = true}))
		local bad, why = nakama.addServer({address = 'https://x.example.org', server_key = 'k'})
		assert(bad == nil and type(why) == 'string' and why:find('https', 1, true), tostring(why))
		bad, why = nakama.addServer({address = 'home.ikemen.test:443', server_key = 'k'})
		assert(bad == nil and why:find("game's own servers", 1, true), tostring(why))
		bad, why = nakama.addServer('x')
		assert(bad == nil and type(why) == 'string')
		local sl = nakama.serverList()
		assert(#sl.servers == 5, #sl.servers)
		assert(sl.flag_server == nil)
		for i = 1, 3 do
			local s = sl.servers[i]
			assert(s.official == true and s.source == 'list' and s.host == nil and s.port == nil, s.id)
		end
		local a, z = sl.servers[4], sl.servers[5]
		assert(a.id == id2 and a.name == 'alpha lan' and a.official == false and a.source == 'added', a.id)
		assert(a.host == '2001:db8::7' and a.port == 7350, tostring(a.host))
		assert(z.id == id and z.host == 'zeta.example.org' and z.port == 443 and z.official == false)
		assert(nakama.selectServer(id) == true)
		assert(nakama.serverList().selected == id)
		local ok, rerr = nakama.removeServer('home')
		assert(ok == nil and type(rerr) == 'string')
		assert(nakama.removeServer(id) == true)
		sl = nakama.serverList()
		assert(#sl.servers == 4 and sl.selected == 'home', sl.selected)
	`); err != nil {
		t.Fatal(err)
	}
}

// The client's URLs put an IPv6 address in brackets.
func TestNakamaEndpointIPv6(t *testing.T) {
	for host, want := range map[string]string{
		"2001:db8::7":      "http://[2001:db8::7]:7350",
		"play.example.org": "http://play.example.org:7350",
		"192.168.1.20":     "http://192.168.1.20:7350",
	} {
		n := &NakamaClient{cfg: NakamaConfig{Host: host, Port: 7350}}
		if got := n.endpoint("http"); got != want {
			t.Errorf("%s: %s, want %s", host, got, want)
		}
	}
}
