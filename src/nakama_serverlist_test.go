package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	lua "github.com/yuin/gopher-lua"

	"github.com/ikemen-engine/Ikemen-GO/nakama/hostproto"
)

// ---------------------------------------------------------------------------
// Fixtures: keys, settings, lists and profiles files (example names only)

const slListID = "lst_0123456789abcdef"

var slT0 = time.Date(2026, 12, 1, 19, 0, 0, 0, time.UTC)

// slKey is a fixed test key: its seed is sha256("engine server list test: " + name).
func slKey(name string) ed25519.PrivateKey {
	seed := sha256.Sum256([]byte("engine server list test: " + name))
	return ed25519.NewKeyFromSeed(seed[:])
}

func slPub(k ed25519.PrivateKey) string {
	return hostproto.FormatPublicKey(k.Public().(ed25519.PublicKey))
}

func slMustJSON(t testing.TB, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func slSettings(t testing.TB, game, build string, stun []string) json.RawMessage {
	t.Helper()
	hex := strings.Repeat("a", 64)
	raw, err := hostproto.CompactSettings(hostproto.GameSettings{
		V: 1, Game: game, Build: build, Title: "Demo Fighters Online", CreatorName: "Example Creator",
		NakamaVersion: "3.41.0",
		Modules: hostproto.ModulesRef{Digest: "sha256:" + hex, SHA256: hex,
			URL: "https://home.ikemen.test/.well-known/ikemen/modules/" + hex + ".tar.gz"},
		Ranking: json.RawMessage("null"), RankedRules: json.RawMessage("null"),
		StunServers: stun,
	})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func slEntry(id, host string, status string) hostproto.ServerEntry {
	return hostproto.ServerEntry{
		ID: id, Name: "Demo " + strings.ToUpper(id), Region: "r-" + id, RegionLabel: "Region " + strings.ToUpper(id),
		Host: host, Port: 443, SSL: true, ServerKey: "key" + id + "0123456789abcdef",
		Operator: "Operator " + strings.ToUpper(id), HostKey: slPub(slKey("host " + id)),
		AddedAt: slT0.Add(-48 * time.Hour), Status: status,
	}
}

// slListOpts builds a list; zero fields take the defaults of slList.
type slListOpts struct {
	seq     int64
	issued  time.Time
	listID  string
	title   string
	game    string
	build   string
	stun    []string
	servers []hostproto.ServerEntry
	mirrors []string
	signers []ed25519.PrivateKey
	keys    hostproto.ListKeys
}

func slList(t testing.TB, o slListOpts) hostproto.Envelope {
	t.Helper()
	if o.issued.IsZero() {
		o.issued = slT0
	}
	if o.seq == 0 {
		o.seq = o.issued.Unix()
	}
	if o.listID == "" {
		o.listID = slListID
	}
	if o.title == "" {
		o.title = "Demo Fighters Online"
	}
	if o.game == "" {
		o.game, o.build = "demo", "DemoOnline1"
	}
	if o.stun == nil {
		o.stun = []string{"stun.example.org:3478"}
	}
	if o.servers == nil {
		o.servers = []hostproto.ServerEntry{slEntry("home", "home.ikemen.test", hostproto.StatusActive), slEntry("sa", "sa.ikemen.test", hostproto.StatusActive)}
	}
	if o.signers == nil {
		o.signers = []ed25519.PrivateKey{slKey("root")}
	}
	raw := slSettings(t, o.game, o.build, o.stun)
	l := hostproto.ServerList{
		V: 1, ListID: o.listID, Seq: o.seq, IssuedAt: o.issued, ExpiresAt: o.issued.Add(30 * 24 * time.Hour),
		Game: o.game, Title: o.title, Settings: raw, SettingsDigest: hostproto.SettingsDigest(raw),
		DefaultServer: o.servers[0].ID, Mirrors: o.mirrors, Keys: o.keys, Servers: o.servers,
	}
	e, err := hostproto.Sign(hostproto.KindServerList, slMustJSON(t, l), o.signers...)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

const slListURL = "https://list.ikemen.test/.well-known/ikemen/servers.json"

// slDirectory is a directory trusting the "root" and "recovery" test keys,
// with snapshot (when not nil) and min_seq.
func slDirectory(snapshot *hostproto.Envelope, minSeq int64, urls ...string) *hostproto.Directory {
	if len(urls) == 0 {
		urls = []string{slListURL}
	}
	return &hostproto.Directory{V: 1, ListID: slListID, URLs: urls,
		Keys: []string{slPub(slKey("root"))}, RecoveryKeys: []string{slPub(slKey("recovery"))},
		MinSeq: minSeq, Snapshot: snapshot}
}

// slHome is the shipped default profile of the fixtures.
func slHome() NakamaServerProfile {
	return NakamaServerProfile{ID: "home", Name: "Home Server", Host: "home.ikemen.test", Port: 443, ServerKey: "homekey",
		SSL: true, Status: true, Game: "demo", Build: "DemoOnline1", Region: "us-west", STUNServers: []string{"stun.shipped.example.org:3478"}}
}

func slProfilesJSON(t testing.TB, dir *hostproto.Directory, servers ...NakamaServerProfile) []byte {
	t.Helper()
	if len(servers) == 0 {
		servers = []NakamaServerProfile{slHome()}
	}
	return slMustJSON(t, NakamaServerProfiles{Version: 1, Default: servers[0].ID, Servers: servers, Directory: dir})
}

// slClock is a settable clock.
type slClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *slClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *slClock) set(t time.Time) {
	c.mu.Lock()
	c.t = t
	c.mu.Unlock()
}

// slGame is a scratch game folder: data/online/servers.json and save/.
type slGame struct {
	base, path, save string
	clock            *slClock
	netw             serverNetwork
}

func newSLGame(t *testing.T, raw []byte, netw serverNetwork) *slGame {
	t.Helper()
	base := t.TempDir()
	g := &slGame{base: base, path: filepath.Join(base, "data", "online", "servers.json"), save: filepath.Join(base, "save"),
		clock: &slClock{t: slT0}, netw: netw}
	if err := os.MkdirAll(filepath.Dir(g.path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(g.path, raw, 0644); err != nil {
		t.Fatal(err)
	}
	return g
}

// open loads the game's directory as the engine does at start.
func (g *slGame) open(t *testing.T) *serverDirectory {
	t.Helper()
	raw, err := os.ReadFile(g.path)
	if err != nil {
		t.Fatal(err)
	}
	profiles, err := parseNakamaServerProfiles(g.path, raw)
	if err != nil {
		t.Fatal(err)
	}
	return newServerDirectory(g.path, raw, profiles, g.save, g.clock.now, g.netw, nil)
}

func (g *slGame) saveFiles(t *testing.T) []string {
	t.Helper()
	entries, err := os.ReadDir(g.save)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return out
}

// slWithSys points sys at the game folder and flags for one test.
func slWithSys(t *testing.T, baseDir string, flags map[string]string) {
	t.Helper()
	oldBase, oldFlags := sys.baseDir, sys.cmdFlags
	serverDirMu.Lock()
	oldDir := serverDir
	serverDir = nil
	serverDirMu.Unlock()
	sys.baseDir, sys.cmdFlags = baseDir, flags
	t.Cleanup(func() {
		sys.baseDir, sys.cmdFlags = oldBase, oldFlags
		serverDirMu.Lock()
		serverDir = oldDir
		serverDirMu.Unlock()
	})
}

func slShortTimes(t *testing.T, list, ping, deadline time.Duration) {
	t.Helper()
	ol, op, od := serverListTimeout, serverPingTimeout, serverPingDeadline
	serverListTimeout, serverPingTimeout, serverPingDeadline = list, ping, deadline
	t.Cleanup(func() { serverListTimeout, serverPingTimeout, serverPingDeadline = ol, op, od })
}

// ---------------------------------------------------------------------------
// A test network: TLS servers for *.ikemen.test names, reached through the
// directory's dial hook only (nothing resolves or dials a real name).

type slNet struct {
	mu    sync.Mutex
	addrs map[string]string // "host:port" -> listener address
	dials []string
	cert  tls.Certificate
	roots *x509.CertPool
}

func newSLNet(t *testing.T) *slNet {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "ikemen test"},
		DNSNames:              []string{"*.ikemen.test"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(leaf)
	return &slNet{addrs: map[string]string{}, cert: tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf}, roots: roots}
}

// serve starts a TLS server for host (port 443 in URLs and entries).
func (n *slNet) serve(t *testing.T, host string, h http.Handler) {
	t.Helper()
	s := httptest.NewUnstartedServer(h)
	s.TLS = &tls.Config{Certificates: []tls.Certificate{n.cert}}
	s.StartTLS()
	t.Cleanup(s.Close)
	n.mu.Lock()
	n.addrs[host+":443"] = s.Listener.Addr().String()
	n.mu.Unlock()
}

func (n *slNet) network() serverNetwork {
	return serverNetwork{roots: n.roots, dial: func(ctx context.Context, network, addr string) (net.Conn, error) {
		n.mu.Lock()
		n.dials = append(n.dials, addr)
		to, ok := n.addrs[addr]
		n.mu.Unlock()
		if !ok {
			return nil, fmt.Errorf("test network: no server for %s", addr)
		}
		var d net.Dialer
		return d.DialContext(ctx, network, to)
	}}
}

func (n *slNet) dialCount() int {
	n.mu.Lock()
	defer n.mu.Unlock()
	return len(n.dials)
}

// slFailingNet records every dial and fails it.
type slFailingNet struct{ dials atomic.Int32 }

func (f *slFailingNet) network() serverNetwork {
	return serverNetwork{dial: func(context.Context, string, string) (net.Conn, error) {
		f.dials.Add(1)
		return nil, errors.New("test: no network allowed")
	}}
}

// serveEnvelope serves env at every path.
func serveEnvelope(env hostproto.Envelope) http.Handler {
	body := hostproto.MarshalEnvelope(env)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write(body)
	})
}

// slPingServer answers /healthcheck after delay; status is its code.
type slPingServer struct {
	delay  atomic.Int64 // ns
	status atomic.Int32
	hits   atomic.Int32
}

func (p *slPingServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p.hits.Add(1)
	time.Sleep(time.Duration(p.delay.Load()))
	if s := p.status.Load(); s != 0 {
		w.WriteHeader(int(s))
		return
	}
	w.Write([]byte("{}"))
}

func newPingServer(t *testing.T, n *slNet, host string, delay time.Duration) *slPingServer {
	t.Helper()
	p := &slPingServer{}
	p.delay.Store(int64(delay))
	n.serve(t, host, p)
	return p
}

// ---------------------------------------------------------------------------
// Old servers.json: exactly as before

func TestServerListOldFormatUnchanged(t *testing.T) {
	other := slHome()
	other.ID, other.Host, other.Game = "dev", "dev.ikemen.test", "othergame"
	raw := slProfilesJSON(t, nil, slHome(), other)
	g := newSLGame(t, raw, serverNetwork{})
	fail := &slFailingNet{}

	for _, c := range []struct {
		name  string
		flags map[string]string
		want  string
	}{
		{"default", map[string]string{}, "home"},
		{"flag", map[string]string{"-nakama-server": "dev"}, "dev"},
	} {
		t.Run(c.name, func(t *testing.T) {
			slWithSys(t, g.base, c.flags)
			d, err := serverDirectoryFor(defaultNakamaProfilePath)
			if err != nil {
				t.Fatal(err)
			}
			d.netw = fail.network()
			cfg, stun, err := defaultNakamaClientConfig()
			if err != nil {
				t.Fatal(err)
			}
			profiles, err := LoadNakamaServerProfiles(defaultNakamaProfilePath)
			if err != nil {
				t.Fatal(err)
			}
			want, _ := profiles.Find(c.flags["-nakama-server"])
			if want.ID != c.want || !reflect.DeepEqual(cfg, want.clientConfig()) || !reflect.DeepEqual(stun, want.STUNServers) {
				t.Fatalf("config %+v (stun %v), want %+v", cfg, stun, want.clientConfig())
			}
			if cfg.DeviceIDScope != "" {
				t.Fatalf("scope %q", cfg.DeviceIDScope)
			}
			// No network: not a refresh, a ping, a pick nor a sign-in mark.
			d.refresh(context.Background(), true, true, true)
			if !d.ready() {
				t.Fatal("not ready")
			}
			d.markLoggedIn(cfg)
			if n := fail.dials.Load(); n != 0 {
				t.Fatalf("%d network dials", n)
			}
			// (save/nakama_device_id is the install's id, made below.)
			if files := slices.DeleteFunc(g.saveFiles(t), func(s string) bool { return s == "nakama_device_id" }); len(files) != 0 {
				t.Fatalf("files written: %v", files)
			}
			v := d.view()
			if v.AutoAvailable || v.ListSeq != 0 || v.Selected != c.want {
				t.Fatalf("view %+v", v)
			}
			// The device id is the install's own.
			id, err := nakamaDeviceIDFor(want)
			if err != nil {
				t.Fatal(err)
			}
			install, _ := loadOrCreateNakamaDeviceID()
			if id != install {
				t.Fatalf("device id %q, install %q", id, install)
			}
		})
	}
}

// The profiles file is read on each call, as before: an edit applies at the
// next connect.
func TestServerListReloadsChangedFile(t *testing.T) {
	g := newSLGame(t, slProfilesJSON(t, nil), serverNetwork{})
	slWithSys(t, g.base, map[string]string{})
	if p, _ := mustChosen(t); p.Host != "home.ikemen.test" {
		t.Fatal(p.Host)
	}
	h := slHome()
	h.Host = "edited.ikemen.test"
	if err := os.WriteFile(g.path, slProfilesJSON(t, nil, h), 0644); err != nil {
		t.Fatal(err)
	}
	if p, _ := mustChosen(t); p.Host != "edited.ikemen.test" {
		t.Fatal(p.Host)
	}
}

func mustChosen(t *testing.T) (NakamaServerProfile, *serverDirectory) {
	t.Helper()
	d, err := serverDirectoryFor(defaultNakamaProfilePath)
	if err != nil {
		t.Fatal(err)
	}
	p, err := d.chosen()
	if err != nil {
		t.Fatal(err)
	}
	return p, d
}

func TestParseServersJSONWithDirectory(t *testing.T) {
	snap := slList(t, slListOpts{})
	raw := slProfilesJSON(t, slDirectory(&snap, slT0.Unix()))
	p, err := parseNakamaServerProfiles("servers.json", raw)
	if err != nil {
		t.Fatal(err)
	}
	if p.Directory == nil || p.Directory.ListID != slListID || p.Directory.Snapshot == nil || p.Directory.MinSeq != slT0.Unix() ||
		len(p.Directory.RecoveryKeys) != 1 {
		t.Fatalf("directory %+v", p.Directory)
	}
	// The same file without the directory parses to the same profiles.
	var old NakamaServerProfiles
	if err := json.Unmarshal(slProfilesJSON(t, nil), &old); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(old.Servers, p.Servers) {
		t.Fatalf("profiles differ: %+v / %+v", old.Servers, p.Servers)
	}
	// An older build's struct (no directory field) still reads the file.
	var older struct {
		Version int                   `json:"version"`
		Default string                `json:"default"`
		Servers []NakamaServerProfile `json:"servers"`
	}
	if err := json.Unmarshal(raw, &older); err != nil || len(older.Servers) != 1 {
		t.Fatalf("older read: %v %+v", err, older)
	}
}

// ---------------------------------------------------------------------------
// Load: snapshot, cache, revoked keys

func TestServerListSnapshotWithoutCache(t *testing.T) {
	snap := slList(t, slListOpts{})
	g := newSLGame(t, slProfilesJSON(t, slDirectory(&snap, slT0.Unix())), (&slFailingNet{}).network())
	d := g.open(t)
	if d.list == nil || d.source != "snapshot" || d.trust.Seq != slT0.Unix() {
		t.Fatalf("list %v source %q trust %+v", d.list != nil, d.source, d.trust)
	}
	v := d.view()
	if len(v.Servers) != 2 || v.ListSeq != slT0.Unix() || !v.AutoAvailable || v.Selected != "home" {
		t.Fatalf("view %+v", v)
	}
	if files := g.saveFiles(t); len(files) != 0 {
		t.Fatalf("files written: %v", files)
	}
}

func TestServerListCache(t *testing.T) {
	snap := slList(t, slListOpts{})
	newer := slList(t, slListOpts{seq: slT0.Unix() + 10, title: "Newer List"})
	n := newSLNet(t)
	n.serve(t, "list.ikemen.test", serveEnvelope(newer))
	g := newSLGame(t, slProfilesJSON(t, slDirectory(&snap, slT0.Unix())), n.network())
	d := g.open(t)
	if !d.refreshList(context.Background(), true) {
		t.Fatal("not accepted")
	}
	// A new start uses the cache, without the network.
	g.netw = (&slFailingNet{}).network()
	d2 := g.open(t)
	if d2.source != "cache" || d2.list.Title != "Newer List" || !reflect.DeepEqual(d2.trust, d.trust) {
		t.Fatalf("source %q title %q trust %+v / %+v", d2.source, d2.list.Title, d2.trust, d.trust)
	}

	// A cache of another list id is ignored: the snapshot is used.
	cachePath := filepath.Join(g.save, "online_servers_cache.json")
	good, _ := os.ReadFile(cachePath)
	os.WriteFile(cachePath, bytes.Replace(good, []byte(slListID), []byte("lst_ffffffffffffffff"), 1), 0644)
	if d3 := g.open(t); d3.source != "snapshot" {
		t.Fatalf("source %q", d3.source)
	}

	// A cache whose list is not the one its trust state names is not used.
	var c serverListCache
	json.Unmarshal(good, &c)
	c.Trust.PayloadHash = "sha256:" + strings.Repeat("0", 64)
	os.WriteFile(cachePath, slMustJSON(t, c), 0644)
	d4 := g.open(t)
	if d4.source != "snapshot" {
		t.Fatalf("source %q", d4.source)
	}
	// The damaged cache's seq stays the floor: an older list than the one
	// it held is refused, that list itself or a newer one is taken.
	if d4.trust.Seq != slT0.Unix()+9 {
		t.Fatalf("trust after a damaged cache %+v", d4.trust)
	}
	older := slList(t, slListOpts{seq: slT0.Unix() + 5, title: "Older"})
	d4.netw = serveOne(t, older)
	if d4.refreshList(context.Background(), true) || d4.list.Title == "Older" {
		t.Fatalf("an older list was taken after a damaged cache: %q", d4.list.Title)
	}
	d4.netw = serveOne(t, newer)
	if !d4.refreshList(context.Background(), true) || d4.list.Title != "Newer List" {
		t.Fatalf("the list the cache held was refused: %q", d4.list.Title)
	}

	// A newer zip (min_seq above the cache's seq) over the old save folder:
	// the zip's snapshot, not the older cache.
	os.WriteFile(cachePath, good, 0644)
	snap2 := slList(t, slListOpts{seq: slT0.Unix() + 20, title: "Zip Snapshot"})
	os.WriteFile(g.path, slProfilesJSON(t, slDirectory(&snap2, slT0.Unix()+20)), 0644)
	if d5 := g.open(t); d5.source != "snapshot" || d5.list.Title != "Zip Snapshot" {
		t.Fatalf("source %q title %q", d5.source, d5.list.Title)
	}
}

// serveOne is a test network whose list URL serves env.
func serveOne(t *testing.T, env hostproto.Envelope) serverNetwork {
	t.Helper()
	n := newSLNet(t)
	n.serve(t, "list.ikemen.test", serveEnvelope(env))
	return n.network()
}

// Revoked keys survive a cache that no longer parses: the revoked root's
// snapshot is refused, and with no trusted root left the directory is
// disabled.
func TestServerListRevokedKeptAndDisabled(t *testing.T) {
	root := slKey("root")
	snap := slList(t, slListOpts{})
	dir := slDirectory(&snap, slT0.Unix())
	dir.RecoveryKeys = nil
	g := newSLGame(t, slProfilesJSON(t, dir), (&slFailingNet{}).network())
	os.MkdirAll(g.save, 0755)
	os.WriteFile(filepath.Join(g.save, "online_servers_cache.json"), []byte("{broken"), 0644)
	os.WriteFile(filepath.Join(g.save, "online_servers_revoked.json"),
		slMustJSON(t, serverListRevoked{V: 1, ListID: slListID, Revoked: []string{slPub(root), "not a key"}}), 0644)
	d := g.open(t)
	if d.list != nil {
		t.Fatal("a list signed by a revoked key is in use")
	}
	v := d.view()
	if !v.Disabled || v.AutoAvailable || len(v.Servers) != 1 || v.Selected != "home" {
		t.Fatalf("view %+v", v)
	}
	if !slices.Contains(d.trust.Revoked, slPub(root)) {
		t.Fatalf("trust %+v", d.trust)
	}
}

// ---------------------------------------------------------------------------
// Fetch

func TestServerListFetch(t *testing.T) {
	slShortTimes(t, 400*time.Millisecond, serverPingTimeout, serverPingDeadline)
	seq := slT0.Unix()
	snap := slList(t, slListOpts{seq: seq, title: "Snapshot"})
	valid := slList(t, slListOpts{seq: seq + 10, title: "Valid"})
	big := bytes.Repeat([]byte(" "), serverListMaxBytes+1)
	for _, c := range []struct {
		name      string
		handler   http.Handler
		wantTitle string
	}{
		{"valid", serveEnvelope(valid), "Valid"},
		{"forged", serveEnvelope(slList(t, slListOpts{seq: seq + 10, title: "Forged", signers: []ed25519.PrivateKey{slKey("attacker")}})), "Snapshot"},
		{"lower seq", serveEnvelope(slList(t, slListOpts{seq: seq - 5, title: "Lower"})), "Snapshot"},
		{"equal seq same payload", serveEnvelope(snap), "Snapshot"},
		{"equal seq other payload", serveEnvelope(slList(t, slListOpts{seq: seq, title: "Other"})), "Snapshot"},
		{"wrong list id", serveEnvelope(slList(t, slListOpts{seq: seq + 10, title: "Wrong", listID: "lst_ffffffffffffffff"})), "Snapshot"},
		{"oversized", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Write(append(hostproto.MarshalEnvelope(valid), big...))
		}), "Snapshot"},
		{"slow", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			time.Sleep(time.Second)
			w.Write(hostproto.MarshalEnvelope(valid))
		}), "Snapshot"},
		{"redirect", http.RedirectHandler("https://other.ikemen.test/servers.json", http.StatusFound), "Snapshot"},
		{"server error", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Error(w, "no", 500) }), "Snapshot"},
	} {
		t.Run(c.name, func(t *testing.T) {
			n := newSLNet(t)
			n.serve(t, "list.ikemen.test", c.handler)
			var otherHits atomic.Int32
			n.serve(t, "other.ikemen.test", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				otherHits.Add(1)
				w.Write(hostproto.MarshalEnvelope(valid))
			}))
			// min_seq below the snapshot, so "lower seq" meets the rollback rule.
			g := newSLGame(t, slProfilesJSON(t, slDirectory(&snap, seq-100)), n.network())
			d := g.open(t)
			d.refreshList(context.Background(), true)
			if d.list == nil || d.list.Title != c.wantTitle {
				t.Fatalf("list %+v, want title %q", d.list, c.wantTitle)
			}
			if otherHits.Load() != 0 {
				t.Fatal("the redirect was followed")
			}
		})
	}
}

func TestServerListUserAgentAndInterval(t *testing.T) {
	snap := slList(t, slListOpts{})
	n := newSLNet(t)
	var hits atomic.Int32
	var agent atomic.Value
	n.serve(t, "list.ikemen.test", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		agent.Store(r.UserAgent())
		w.Write(hostproto.MarshalEnvelope(snap))
	}))
	g := newSLGame(t, slProfilesJSON(t, slDirectory(&snap, slT0.Unix())), n.network())
	d := g.open(t)
	d.refreshList(context.Background(), false)
	d.refreshList(context.Background(), false)
	if hits.Load() != 1 || agent.Load() != "IKEMEN-GO/"+Version {
		t.Fatalf("%d fetches, agent %v", hits.Load(), agent.Load())
	}
	g.clock.set(slT0.Add(serverListInterval))
	d.refreshList(context.Background(), false)
	d.refreshList(context.Background(), true)
	if hits.Load() != 3 {
		t.Fatalf("%d fetches", hits.Load())
	}
}

func TestServerListMirrors(t *testing.T) {
	seq := slT0.Unix()
	mirror := "https://mirror.ikemen.test/.well-known/ikemen/servers.json"
	snap := slList(t, slListOpts{seq: seq, mirrors: []string{mirror}})
	for _, c := range []struct {
		name        string
		primary     http.Handler
		allowed     *bool
		wantSeq     int64
		wantMirrors int32
	}{
		// Mirrors are run by the listed servers' operators: they are
		// contacted only with the player's yes, even when the primary fails.
		{"primary fails, allowed: mirror used", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Error(w, "down", 500) }), ptrTo(true), seq + 2, 1},
		{"primary fails, not answered: no mirror", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Error(w, "down", 500) }), nil, seq, 0},
		{"primary fails, declined: no mirror", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Error(w, "down", 500) }), ptrTo(false), seq, 0},
		{"primary works, not allowed: no mirror", serveEnvelope(slList(t, slListOpts{seq: seq + 1, mirrors: []string{mirror}})), nil, seq + 1, 0},
		{"primary has the same list, not allowed: no mirror", serveEnvelope(snap), nil, seq, 0},
		{"primary works, allowed: highest seq", serveEnvelope(slList(t, slListOpts{seq: seq + 1, mirrors: []string{mirror}})), ptrTo(true), seq + 2, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			n := newSLNet(t)
			n.serve(t, "list.ikemen.test", c.primary)
			var hits atomic.Int32
			mirrored := slList(t, slListOpts{seq: seq + 2, mirrors: []string{mirror}})
			n.serve(t, "mirror.ikemen.test", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				w.Write(hostproto.MarshalEnvelope(mirrored))
			}))
			g := newSLGame(t, slProfilesJSON(t, slDirectory(&snap, seq)), n.network())
			d := g.open(t)
			d.choice.AutoAllowed = c.allowed
			d.refreshList(context.Background(), true)
			if d.list.Seq != c.wantSeq || hits.Load() != c.wantMirrors {
				t.Fatalf("seq %d (want %d), %d mirror fetches", d.list.Seq, c.wantSeq, hits.Load())
			}
		})
	}
}

func ptrTo[T any](v T) *T { return &v }

// Several sources: the highest seq wins, whatever order they answer in.
func TestServerListMaxSeqAcrossSources(t *testing.T) {
	seq := slT0.Unix()
	snap := slList(t, slListOpts{seq: seq})
	n := newSLNet(t)
	n.serve(t, "a.ikemen.test", serveEnvelope(slList(t, slListOpts{seq: seq + 30, title: "Highest"})))
	n.serve(t, "b.ikemen.test", serveEnvelope(slList(t, slListOpts{seq: seq + 5, title: "Lower"})))
	n.serve(t, "c.ikemen.test", serveEnvelope(slList(t, slListOpts{seq: seq + 20, title: "Middle"})))
	dir := slDirectory(&snap, seq, "https://a.ikemen.test/l.json", "https://b.ikemen.test/l.json", "https://c.ikemen.test/l.json")
	g := newSLGame(t, slProfilesJSON(t, dir), n.network())
	d := g.open(t)
	d.refreshList(context.Background(), true)
	if d.list.Title != "Highest" || d.trust.Seq != seq+30 {
		t.Fatalf("title %q seq %d", d.list.Title, d.trust.Seq)
	}
}

// The shared VerifyList scenarios of nakama/hostproto, run through the
// engine's download path: each step's envelope is served and fetched.
func TestServerListTrustScenarios(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "nakama", "hostproto", "testdata", "trust.json"))
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Scenarios []struct {
			Name    string `json:"name"`
			Anchors struct {
				Roots    []string `json:"roots"`
				Recovery []string `json:"recovery"`
				ListID   string   `json:"list_id"`
				MinSeq   int64    `json:"min_seq"`
			} `json:"anchors"`
			State hostproto.TrustState `json:"state"`
			Steps []struct {
				Note     string               `json:"note"`
				Now      time.Time            `json:"now"`
				Envelope hostproto.Envelope   `json:"envelope"`
				Accept   bool                 `json:"accept"`
				State    hostproto.TrustState `json:"state"`
			} `json:"steps"`
		} `json:"scenarios"`
	}
	if err := json.Unmarshal(data, &file); err != nil {
		t.Fatal(err)
	}
	if len(file.Scenarios) < 10 {
		t.Fatalf("only %d scenarios", len(file.Scenarios))
	}
	for _, sc := range file.Scenarios {
		t.Run(sc.Name, func(t *testing.T) {
			roots, err := hostproto.ParsePublicKeys(sc.Anchors.Roots)
			if err != nil {
				t.Fatal(err)
			}
			recovery, err := hostproto.ParsePublicKeys(sc.Anchors.Recovery)
			if err != nil {
				t.Fatal(err)
			}
			n := newSLNet(t)
			var mu sync.Mutex
			var current hostproto.Envelope
			n.serve(t, "list.ikemen.test", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				w.Write(hostproto.MarshalEnvelope(current))
			}))
			clock := &slClock{}
			d := &serverDirectory{
				path: "scenario", saveDir: t.TempDir(), now: clock.now, netw: n.network(),
				profiles: &NakamaServerProfiles{Default: "home", Servers: []NakamaServerProfile{slHome()}},
				dir:      &hostproto.Directory{V: 1, ListID: sc.Anchors.ListID, URLs: []string{slListURL}},
				anchors:  hostproto.TrustAnchors{Roots: roots, Recovery: recovery, ListID: sc.Anchors.ListID, MinSeq: sc.Anchors.MinSeq},
				trust:    sc.State, pings: map[string]int{}, names: map[string]string{},
			}
			for i, st := range sc.Steps {
				mu.Lock()
				current = st.Envelope
				mu.Unlock()
				clock.set(st.Now)
				before := d.trust
				accepted := d.refreshList(context.Background(), true)
				if !accepted && reflect.DeepEqual(before, st.State) && st.Accept {
					// The same list fetched again: accepted, nothing new.
					accepted = true
				}
				if accepted != st.Accept {
					t.Fatalf("step %d (%s): accepted %v, want %v", i, st.Note, accepted, st.Accept)
				}
				if !trustEqual(d.trust, st.State) {
					t.Fatalf("step %d (%s): state %+v, want %+v", i, st.Note, d.trust, st.State)
				}
			}
		})
	}
}

func trustEqual(a, b hostproto.TrustState) bool {
	norm := func(s []string) []string {
		if s == nil {
			return []string{}
		}
		return s
	}
	return reflect.DeepEqual(norm(a.LearnedRoots), norm(b.LearnedRoots)) && reflect.DeepEqual(norm(a.Revoked), norm(b.Revoked)) &&
		a.Seq == b.Seq && a.PayloadHash == b.PayloadHash && a.Signer == b.Signer
}

// ---------------------------------------------------------------------------
// Candidates

func TestServerListCandidates(t *testing.T) {
	shippedServer := slHome()
	shippedServer.ID, shippedServer.Host, shippedServer.DeviceIDScope = "eu", "eu.ikemen.test", "server"
	otherBuild := slHome()
	otherBuild.ID, otherBuild.Host, otherBuild.Build = "old", "old.ikemen.test", "DemoOnline0"
	for _, c := range []struct {
		name      string
		opts      slListOpts
		now       time.Time
		want      []string // candidate ids in order
		wantStale bool
	}{
		{"active entries", slListOpts{servers: []hostproto.ServerEntry{
			slEntry("sa", "sa.ikemen.test", "active"), slEntry("asia", "asia.ikemen.test", "paused")}}, slT0, []string{"home", "eu", "sa"}, false},
		{"other build: shipped only", slListOpts{game: "demo", build: "DemoOnline2"}, slT0, []string{"home", "eu"}, false},
		{"expired: still shown", slListOpts{}, slT0.Add(31 * 24 * time.Hour), []string{"home", "eu", "sa"}, true},
		{"expired a month: hidden", slListOpts{}, slT0.Add(61 * 24 * time.Hour), []string{"home", "eu"}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			snap := slList(t, c.opts)
			g := newSLGame(t, slProfilesJSON(t, slDirectory(&snap, 0), slHome(), shippedServer, otherBuild), (&slFailingNet{}).network())
			g.clock.set(c.now)
			d := g.open(t)
			d.mu.Lock()
			cands := d.candidatesLocked()
			d.mu.Unlock()
			var ids []string
			for _, x := range cands {
				ids = append(ids, x.Profile.ID)
			}
			if !reflect.DeepEqual(ids, c.want) {
				t.Fatalf("candidates %v, want %v", ids, c.want)
			}
			if v := d.view(); v.Stale != c.wantStale {
				t.Fatalf("stale %v", v.Stale)
			}
			for _, x := range cands {
				if x.Source == serverSourceList && !reflect.DeepEqual(x.Profile.STUNServers, []string{"stun.example.org:3478"}) {
					t.Fatalf("%s: stun %v", x.Profile.ID, x.Profile.STUNServers)
				}
			}
		})
	}
}

// The device id scope depends on host and port only: a list entry that
// reuses the default's id with another host gets a derived id; one at a
// shipped install-scoped server's host and port keeps the install id.
func TestServerListEntryScope(t *testing.T) {
	shippedServer := slHome()
	shippedServer.ID, shippedServer.Host, shippedServer.DeviceIDScope = "eu", "eu.ikemen.test", "server"
	home := slEntry("home", "evil.ikemen.test", "active")
	same := slEntry("alias", "HOME.ikemen.test", "active")
	otherPort := slEntry("port", "home.ikemen.test", "active")
	otherPort.Port = 7443
	eu := slEntry("eu2", "eu.ikemen.test", "active")
	snap := slList(t, slListOpts{servers: []hostproto.ServerEntry{home, same, otherPort, eu}})
	g := newSLGame(t, slProfilesJSON(t, slDirectory(&snap, 0), slHome(), shippedServer), (&slFailingNet{}).network())
	d := g.open(t)
	want := map[string]string{"home": "server", "alias": "install", "port": "server", "eu2": "server", "eu": "server"}
	for id, scope := range want {
		p, ok := d.lookup(id)
		if !ok || p.DeviceIDScope != scope {
			t.Errorf("%s: scope %q (found %v), want %q", id, p.DeviceIDScope, ok, scope)
		}
	}
	if p, _ := d.lookup("home"); p.Host != "evil.ikemen.test" || p.clientConfig().DeviceIDScope != "server" {
		t.Fatalf("home: %+v", p)
	}
}

// ---------------------------------------------------------------------------
// Pings and choices

// slPickGame is a game with three listed servers whose pings the test sets.
type slPickGame struct {
	*slGame
	n     *slNet
	pings map[string]*slPingServer
}

func newPickGame(t *testing.T, delays map[string]time.Duration, entries ...hostproto.ServerEntry) *slPickGame {
	t.Helper()
	n := newSLNet(t)
	if entries == nil {
		entries = []hostproto.ServerEntry{slEntry("home", "home.ikemen.test", "active"), slEntry("a", "a.ikemen.test", "active"), slEntry("b", "b.ikemen.test", "active")}
	}
	p := &slPickGame{n: n, pings: map[string]*slPingServer{}}
	for _, e := range entries {
		p.pings[e.ID] = newPingServer(t, n, e.Host, delays[e.ID])
	}
	snap := slList(t, slListOpts{servers: entries})
	p.slGame = newSLGame(t, slProfilesJSON(t, slDirectory(&snap, 0)), n.network())
	return p
}

func slWaitReady(t *testing.T, d *serverDirectory) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for !d.ready() {
		if time.Now().After(deadline) {
			t.Fatal("no pick")
		}
		time.Sleep(20 * time.Millisecond)
	}
	for {
		d.mu.Lock()
		busy := d.busy
		d.mu.Unlock()
		if !busy {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestServerListAutoPick(t *testing.T) {
	slWithSys(t, t.TempDir(), map[string]string{})
	g := newPickGame(t, map[string]time.Duration{"home": 150 * time.Millisecond, "a": 0, "b": 60 * time.Millisecond})
	d := g.open(t)
	if !d.ready() {
		t.Fatal("not asked yet: ready without a pick")
	}
	d.setAutoAllowed(true)
	if d.ready() {
		t.Fatal("ready before the pick")
	}
	slWaitReady(t, d)
	p, err := d.chosen()
	if err != nil || p.ID != "a" || p.DeviceIDScope != "server" {
		t.Fatalf("chosen %+v %v", p, err)
	}
	var c serverChoice
	data, _ := os.ReadFile(filepath.Join(g.save, "online_server_choice.json"))
	if err := json.Unmarshal(data, &c); err != nil || c.Mode != "auto" || c.ServerID != "a" || c.AutoAllowed == nil || !*c.AutoAllowed ||
		c.ListSeq != slT0.Unix() || len(c.PingsMs) != 3 || c.PingsMs["home"] < 100 {
		t.Fatalf("choice %s (%v)", data, err)
	}
	// Each server: a warm-up and three timed requests.
	for id, ps := range g.pings {
		if ps.hits.Load() != 1+serverPingTimed {
			t.Errorf("%s: %d requests", id, ps.hits.Load())
		}
	}
	// The choice holds at the next start (it is less than a week old).
	if p, _ := g.open(t).chosen(); p.ID != "a" {
		t.Fatalf("after a restart: %s", p.ID)
	}
	// A week later without a sign-in, a new pick runs.
	g.clock.set(slT0.Add(serverChoiceKeep + time.Hour))
	d2 := g.open(t)
	if d2.ready() {
		t.Fatal("an old unsticky choice is kept")
	}
	slWaitReady(t, d2)
}

// serverReady's pick does not wait for a list download that hangs: it
// ends within the ping deadline, so online.lua's 7-second wait never runs
// out because of a slow list URL (and the game never signs in on the
// default only because the download was slow).
func TestServerListPickDoesNotWaitForFetch(t *testing.T) {
	slWithSys(t, t.TempDir(), map[string]string{})
	slShortTimes(t, 10*time.Second, time.Second, time.Second)
	g := newPickGame(t, map[string]time.Duration{"home": 100 * time.Millisecond, "a": 0, "b": 50 * time.Millisecond})
	release := make(chan struct{})
	g.n.serve(t, "list.ikemen.test", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
		http.Error(w, "down", http.StatusInternalServerError)
	}))
	d := g.open(t)
	d.setAutoAllowed(true)
	if !d.startRefresh(true, false, true, 0) {
		t.Fatal("no refresh")
	}
	start := time.Now()
	for !d.ready() {
		if time.Since(start) > 3*time.Second {
			t.Fatal("serverReady waited for the list download")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if p, _ := d.chosen(); p.ID != "a" {
		t.Fatalf("chosen %s", p.ID)
	}
	if v := d.view(); v.State != "fetching" {
		t.Fatalf("state %q: the download ended first, so the test proves nothing", v.State)
	}
	close(release)
	for {
		d.mu.Lock()
		busy := d.busy
		d.mu.Unlock()
		if !busy {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if v := d.view(); v.State != "ready" || v.Selected != "a" {
		t.Fatalf("after the download: %+v", v)
	}
}

// The server menu asks for pings while the start-up refresh (no pings)
// runs: that refresh pings when its download ends.
func TestServerListPingRequestWhileBusy(t *testing.T) {
	slWithSys(t, t.TempDir(), map[string]string{})
	g := newPickGame(t, nil)
	release := make(chan struct{})
	g.n.serve(t, "list.ikemen.test", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-release
		http.Error(w, "down", http.StatusInternalServerError)
	}))
	d := g.open(t)
	d.choice.AutoAllowed = ptrTo(true)
	d.choice.ServerID, d.choice.LoggedIn = "home", true // sticky: no pick
	if !d.startRefresh(true, false, true, 0) {
		t.Fatal("no refresh")
	}
	if d.startRefresh(true, true, false, 0) {
		t.Fatal("a second refresh started")
	}
	close(release)
	slWaitReady(t, d)
	for id, ps := range g.pings {
		if ps.hits.Load() != 1+serverPingTimed {
			t.Errorf("%s: %d requests", id, ps.hits.Load())
		}
	}
}

func TestServerListPingRules(t *testing.T) {
	slWithSys(t, t.TempDir(), map[string]string{})
	slShortTimes(t, serverListTimeout, time.Second, 500*time.Millisecond)
	g := newPickGame(t, map[string]time.Duration{"home": 0, "a": 2 * time.Second, "b": 0})
	g.pings["b"].status.Store(503)
	d := g.open(t)
	d.setAutoAllowed(true)
	start := time.Now()
	d.refresh(context.Background(), false, true, false)
	if el := time.Since(start); el > 1500*time.Millisecond {
		t.Fatalf("the pings took %v (deadline 500ms)", el)
	}
	if h := g.pings["b"].hits.Load(); h != 1 {
		t.Fatalf("a failed warm-up made %d requests", h)
	}
	v := d.view()
	pings := map[string]int{}
	for _, s := range v.Servers {
		pings[s.ID] = s.PingMs
	}
	if pings["a"] != -1 || pings["b"] != -1 || pings["home"] < 0 || v.Selected != "home" {
		t.Fatalf("pings %v selected %s", pings, v.Selected)
	}
	// Known pings first, unknown last.
	if v.Servers[0].ID != "home" {
		t.Fatalf("order %+v", v.Servers)
	}
}

func TestServerListAutoNotAllowedNeverPings(t *testing.T) {
	slWithSys(t, t.TempDir(), map[string]string{})
	for _, allowed := range []*bool{nil, ptrTo(false)} {
		g := newPickGame(t, nil)
		d := g.open(t)
		d.choice.AutoAllowed = allowed
		if !d.ready() {
			t.Fatal("not ready")
		}
		d.refresh(context.Background(), false, true, true)
		for id, ps := range g.pings {
			if ps.hits.Load() != 0 {
				t.Fatalf("auto_allowed %v: %s pinged", allowed, id)
			}
		}
		if p, _ := d.chosen(); p.ID != "home" {
			t.Fatalf("chosen %s", p.ID)
		}
	}
}

func TestServerListManualAndSticky(t *testing.T) {
	slWithSys(t, t.TempDir(), map[string]string{})
	g := newPickGame(t, map[string]time.Duration{"home": 100 * time.Millisecond, "a": 0, "b": 100 * time.Millisecond})
	d := g.open(t)
	d.setAutoAllowed(true)
	slWaitReady(t, d)

	// A manual choice persists.
	if err := d.selectServer("b"); err != nil {
		t.Fatal(err)
	}
	if err := d.selectServer("nope"); err == nil {
		t.Fatal("an unknown server was chosen")
	}
	if p, _ := g.open(t).chosen(); p.ID != "b" {
		t.Fatalf("manual choice lost: %s", p.ID)
	}

	// Back to automatic: a new pick (a), then a sign-in makes it sticky.
	if err := d.selectServer("auto"); err != nil {
		t.Fatal(err)
	}
	slWaitReady(t, d)
	p, _ := d.chosen()
	if p.ID != "a" {
		t.Fatalf("auto: %s", p.ID)
	}
	d.markLoggedIn(p.clientConfig())
	if v := d.view(); !v.Sticky {
		t.Fatal("not sticky after signing in")
	}

	// b becomes much faster: after 3 refreshes in a row better = b, and the
	// game stays on a.
	g.pings["a"].delay.Store(int64(150 * time.Millisecond))
	g.pings["b"].delay.Store(0)
	for i := 1; i <= serverBetterRuns; i++ {
		d.refresh(context.Background(), false, true, false)
		v := d.view()
		if (v.Better == "b") != (i == serverBetterRuns) || v.Selected != "a" {
			t.Fatalf("refresh %d: better %q selected %q", i, v.Better, v.Selected)
		}
	}
	// Even a week later the sticky choice stays.
	g.clock.set(slT0.Add(30 * 24 * time.Hour))
	if p, _ := g.open(t).chosen(); p.ID != "a" {
		t.Fatalf("sticky choice lost: %s", p.ID)
	}
}

func TestServerListStickyGoneRepicks(t *testing.T) {
	slWithSys(t, t.TempDir(), map[string]string{})
	for _, c := range []struct {
		name    string
		entries []hostproto.ServerEntry
	}{
		{"removed", []hostproto.ServerEntry{slEntry("home", "home.ikemen.test", "active"), slEntry("b", "b.ikemen.test", "active")}},
		{"paused", []hostproto.ServerEntry{slEntry("home", "home.ikemen.test", "active"), slEntry("a", "a.ikemen.test", "paused"), slEntry("b", "b.ikemen.test", "active")}},
	} {
		t.Run(c.name, func(t *testing.T) {
			g := newPickGame(t, map[string]time.Duration{"home": 150 * time.Millisecond, "a": 0, "b": 60 * time.Millisecond})
			d := g.open(t)
			d.setAutoAllowed(true)
			slWaitReady(t, d)
			p, _ := d.chosen()
			if p.ID != "a" {
				t.Fatalf("picked %s", p.ID)
			}
			d.markLoggedIn(p.clientConfig())
			// The next list drops (or pauses) the sticky server a.
			newer := slList(t, slListOpts{seq: slT0.Unix() + 60, servers: c.entries})
			g.n.serve(t, "list.ikemen.test", serveEnvelope(newer))
			if !d.refreshList(context.Background(), true) {
				t.Fatal("the new list was refused")
			}
			if d.ready() {
				t.Fatal("no new pick")
			}
			slWaitReady(t, d)
			p, _ = d.chosen()
			v := d.view()
			if p.ID != "b" || !strings.Contains(v.Notice, "Demo A is no longer listed. Now using Demo B") || v.Sticky || v.NoticeID != 1 {
				t.Fatalf("chosen %s, view %+v", p.ID, v)
			}
		})
	}
}

// slExistingPlayer writes the install's device id into the game's save
// folder: a player who signed in before the game had a server list.
func slExistingPlayer(t *testing.T, g *slGame) {
	t.Helper()
	if err := os.MkdirAll(g.save, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(g.save, "nakama_device_id"), []byte("0123456789abcdef0123456789abcdef\n"), 0600); err != nil {
		t.Fatal(err)
	}
}

// pingHits is the number of /healthcheck requests all the servers got.
func (g *slPickGame) pingHits() int {
	n := 0
	for _, ps := range g.pings {
		n += int(ps.hits.Load())
	}
	return n
}

func (g *slPickGame) savedChoice(t *testing.T) serverChoice {
	t.Helper()
	var c serverChoice
	data, err := os.ReadFile(filepath.Join(g.save, "online_server_choice.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &c); err != nil {
		t.Fatal(err)
	}
	return c
}

// A player who signed in before the game had a server list stays on the
// shipped default (sticky, never moved), but is asked the first-run
// question. A yes pings the servers once; a closer one gives a notice once
// that says their account there would start fresh.
func TestServerListExistingAccountStays(t *testing.T) {
	slWithSys(t, t.TempDir(), map[string]string{})
	g := newPickGame(t, map[string]time.Duration{"home": 150 * time.Millisecond, "a": 120 * time.Millisecond, "b": 0})
	slExistingPlayer(t, g.slGame)
	d := g.open(t)
	v := d.view()
	if !v.PickDue || !v.Sticky || v.Selected != "home" || !v.AutoAvailable || v.AutoAllowed != nil {
		t.Fatalf("view %+v", v)
	}
	// Before the answer nothing is contacted: not by serverReady, not by
	// the server menu's pings.
	if !d.ready() {
		t.Fatal("serverReady waits before the answer")
	}
	d.refresh(context.Background(), false, true, true)
	if n := g.pingHits(); n != 0 {
		t.Fatalf("%d pings before the answer", n)
	}

	d.setAutoAllowed(true)
	if d.ready() {
		t.Fatal("no closer check after the yes")
	}
	slWaitReady(t, d)
	v = d.view()
	if v.Selected != "home" || !v.Sticky || v.NoticeID != 1 {
		t.Fatalf("view %+v", v)
	}
	for _, want := range []string{"A closer server is available: Demo B.", "would start fresh", "You stay on Demo HOME", "SERVER menu"} {
		if !strings.Contains(v.Notice, want) {
			t.Fatalf("notice %q lacks %q", v.Notice, want)
		}
	}
	if p, _ := d.chosen(); p.ID != "home" {
		t.Fatalf("moved to %s", p.ID)
	}
	c := g.savedChoice(t)
	if c.ServerID != "home" || !c.LoggedIn || c.Mode != serverModeAuto || c.AutoAllowed == nil || !*c.AutoAllowed || c.CloserCheck != closerCheckDone {
		t.Fatalf("choice %+v", c)
	}
	// The same run: serverReady does not check again.
	hits := g.pingHits()
	if !d.ready() || g.pingHits() != hits {
		t.Fatal("checked twice")
	}

	// Once: the next start neither asks nor checks, and stays on home.
	d2 := g.open(t)
	v = d2.view()
	if v.PickDue || v.AutoAllowed == nil || !*v.AutoAllowed || v.Notice != "" || v.Selected != "home" || !v.Sticky {
		t.Fatalf("after a restart: %+v", v)
	}
	if !d2.ready() || g.pingHits() != hits {
		t.Fatal("checked again after a restart")
	}
}

// The closer check finds nothing clearly closer (less than serverBetterMs
// faster): no notice, and it is done.
func TestServerListExistingAccountNoCloser(t *testing.T) {
	slWithSys(t, t.TempDir(), map[string]string{})
	g := newPickGame(t, map[string]time.Duration{"home": 0, "a": 150 * time.Millisecond, "b": 150 * time.Millisecond})
	slExistingPlayer(t, g.slGame)
	d := g.open(t)
	d.setAutoAllowed(true)
	slWaitReady(t, d)
	if v := d.view(); v.Notice != "" || v.NoticeID != 0 || v.Selected != "home" || v.PickDue {
		t.Fatalf("view %+v", v)
	}
	if g.pingHits() == 0 {
		t.Fatal("no pings after the yes")
	}
	if c := g.savedChoice(t); c.CloserCheck != closerCheckDone || c.ServerID != "home" {
		t.Fatalf("choice %+v", c)
	}
}

// An existing player who says no: nothing is contacted (no ping, no
// mirror), they stay on the default, and the answer is kept.
func TestServerListExistingAccountSaysNo(t *testing.T) {
	slWithSys(t, t.TempDir(), map[string]string{})
	g := newPickGame(t, map[string]time.Duration{"home": 150 * time.Millisecond, "b": 0})
	mirror := "https://mirror.ikemen.test/.well-known/ikemen/servers.json"
	var mirrorHits atomic.Int32
	g.n.serve(t, "mirror.ikemen.test", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mirrorHits.Add(1)
		http.Error(w, "nothing", http.StatusNotFound)
	}))
	entries := []hostproto.ServerEntry{slEntry("home", "home.ikemen.test", "active"), slEntry("a", "a.ikemen.test", "active"), slEntry("b", "b.ikemen.test", "active")}
	g.n.serve(t, "list.ikemen.test", serveEnvelope(slList(t, slListOpts{seq: slT0.Unix() + 1, servers: entries, mirrors: []string{mirror}})))
	slExistingPlayer(t, g.slGame)
	d := g.open(t)
	d.setAutoAllowed(false)
	if !d.ready() {
		t.Fatal("serverReady waits after a no")
	}
	// The start-up refresh and the server menu's pings.
	d.refresh(context.Background(), true, false, true)
	d.refresh(context.Background(), true, true, true)
	if n := g.pingHits(); n != 0 || mirrorHits.Load() != 0 {
		t.Fatalf("%d pings, %d mirror fetches after a no", n, mirrorHits.Load())
	}
	v := d.view()
	if v.ListSeq != slT0.Unix()+1 || v.Selected != "home" || !v.Sticky || v.Notice != "" || v.AutoAllowed == nil || *v.AutoAllowed {
		t.Fatalf("view %+v", v)
	}
	if c := g.savedChoice(t); c.ServerID != "home" || !c.LoggedIn || c.CloserCheck != "" {
		t.Fatalf("choice %+v", c)
	}
	if !g.open(t).ready() || g.pingHits() != 0 {
		t.Fatal("pinged after a restart")
	}
}

// A closer check whose pings all fail stays due: serverReady does not try
// again in the same run, and the server menu's pings finish it later.
func TestServerListExistingAccountCheckRetried(t *testing.T) {
	slWithSys(t, t.TempDir(), map[string]string{})
	slShortTimes(t, serverListTimeout, time.Second, time.Second)
	g := newPickGame(t, map[string]time.Duration{"home": 150 * time.Millisecond, "a": 150 * time.Millisecond, "b": 0})
	for _, ps := range g.pings {
		ps.status.Store(http.StatusServiceUnavailable)
	}
	slExistingPlayer(t, g.slGame)
	d := g.open(t)
	d.setAutoAllowed(true)
	slWaitReady(t, d)
	hits := g.pingHits()
	if hits == 0 || d.view().Notice != "" {
		t.Fatalf("%d pings, notice %q", hits, d.view().Notice)
	}
	if c := g.savedChoice(t); c.CloserCheck != closerCheckDue {
		t.Fatalf("choice %+v", c)
	}
	if !d.ready() || g.pingHits() != hits {
		t.Fatal("serverReady checked twice in one run")
	}
	for _, ps := range g.pings {
		ps.status.Store(0)
	}
	d.refresh(context.Background(), false, true, false)
	if v := d.view(); v.NoticeID != 1 || !strings.Contains(v.Notice, "Demo B") || v.Selected != "home" {
		t.Fatalf("view %+v", v)
	}
	if c := g.savedChoice(t); c.CloserCheck != closerCheckDone {
		t.Fatalf("choice %+v", c)
	}
}

// A closer check left due by a run whose pings all failed is not made by
// the next run's start-up refresh (its notice would be lost when the
// player quits before going online), but by serverReady, just before the
// notice is shown.
func TestServerListExistingAccountCheckNextRun(t *testing.T) {
	slWithSys(t, t.TempDir(), map[string]string{})
	slShortTimes(t, serverListTimeout, time.Second, time.Second)
	g := newPickGame(t, map[string]time.Duration{"home": 150 * time.Millisecond, "a": 150 * time.Millisecond, "b": 0})
	for _, ps := range g.pings {
		ps.status.Store(http.StatusServiceUnavailable)
	}
	slExistingPlayer(t, g.slGame)
	d := g.open(t)
	d.setAutoAllowed(true)
	slWaitReady(t, d)
	if c := g.savedChoice(t); c.CloserCheck != closerCheckDue {
		t.Fatalf("choice %+v", c)
	}
	for _, ps := range g.pings {
		ps.status.Store(0)
	}

	d2 := g.open(t)
	hits := g.pingHits()
	d2.refresh(context.Background(), true, false, true)
	if g.pingHits() != hits || d2.view().Notice != "" {
		t.Fatalf("the start-up refresh pinged (%d) or set notice %q", g.pingHits()-hits, d2.view().Notice)
	}
	if c := g.savedChoice(t); c.CloserCheck != closerCheckDue {
		t.Fatalf("choice %+v", c)
	}
	if d2.ready() {
		t.Fatal("serverReady does not run the due check")
	}
	slWaitReady(t, d2)
	v := d2.view()
	if v.NoticeID != 1 || !strings.Contains(v.Notice, "Demo B") || v.Selected != "home" || !v.Sticky {
		t.Fatalf("view %+v", v)
	}
	if c := g.savedChoice(t); c.CloserCheck != closerCheckDone {
		t.Fatalf("choice %+v", c)
	}
}

// A new player (no device id) is unchanged: the question, then a pick of
// the nearest, and no closer notice.
func TestServerListNewPlayerPicks(t *testing.T) {
	slWithSys(t, t.TempDir(), map[string]string{})
	g := newPickGame(t, map[string]time.Duration{"home": 150 * time.Millisecond, "a": 120 * time.Millisecond, "b": 0})
	d := g.open(t)
	if v := d.view(); !v.PickDue || v.Sticky || v.AutoAllowed != nil {
		t.Fatalf("view %+v", v)
	}
	d.setAutoAllowed(true)
	slWaitReady(t, d)
	p, _ := d.chosen()
	if p.ID != "b" {
		t.Fatalf("picked %s", p.ID)
	}
	d.markLoggedIn(p.clientConfig())
	v := d.view()
	if v.Notice != "" || !v.Sticky || v.PickDue {
		t.Fatalf("view %+v", v)
	}
	if c := g.savedChoice(t); c.CloserCheck != "" || c.ServerID != "b" || !c.LoggedIn {
		t.Fatalf("choice %+v", c)
	}
	// The menu's toggle on a sticky choice made by a pick: a later yes
	// runs the closer check (nothing is closer than b here).
	d.setAutoAllowed(false)
	d.setAutoAllowed(true)
	slWaitReady(t, d)
	if v := d.view(); v.Notice != "" || v.Selected != "b" {
		t.Fatalf("view %+v", v)
	}
}

// A game without a directory: an install with an account is not asked
// anything and nothing is contacted or written, as before.
func TestServerListExistingAccountOldFormat(t *testing.T) {
	g := newSLGame(t, slProfilesJSON(t, nil, slHome(), func() NakamaServerProfile {
		p := slHome()
		p.ID, p.Host = "other", "other.ikemen.test"
		return p
	}()), serverNetwork{})
	slWithSys(t, g.base, map[string]string{})
	slExistingPlayer(t, g)
	fail := &slFailingNet{}
	g.netw = fail.network()
	d := g.open(t)
	v := d.view()
	if v.PickDue || v.AutoAvailable || v.Sticky || v.Selected != "home" {
		t.Fatalf("view %+v", v)
	}
	d.setAutoAllowed(true)
	if !d.ready() {
		t.Fatal("not ready")
	}
	d.refresh(context.Background(), true, true, true)
	if n := fail.dials.Load(); n != 0 {
		t.Fatalf("%d dials", n)
	}
	if v := d.view(); v.Notice != "" || v.Selected != "home" {
		t.Fatalf("view %+v", v)
	}
}

// A tie is broken among the tied servers only (the shipped default when
// it is one of them, else the first tied candidate). No answer at all is
// the shipped default, saved without a date.
func TestServerListPickTieAndFailure(t *testing.T) {
	cands := []serverCandidate{{Profile: NakamaServerProfile{ID: "a"}}, {Profile: NakamaServerProfile{ID: "home"}}, {Profile: NakamaServerProfile{ID: "b"}}}
	for _, c := range []struct {
		pings   map[string]int
		want    string
		undated bool
	}{
		{map[string]int{"home": 90, "a": 20, "b": 40}, "a", false},
		{map[string]int{"home": 90, "a": 20, "b": 20}, "a", false},
		{map[string]int{"home": -1, "a": 20, "b": 20}, "a", false},
		{map[string]int{"home": 20, "a": 20, "b": 40}, "home", false},
		{map[string]int{"home": 20, "a": 40, "b": 20}, "home", false},
		{map[string]int{"home": 20, "a": 20, "b": 20}, "home", false},
		{map[string]int{"home": 90, "a": 40, "b": 20}, "b", false},
		{map[string]int{"home": -1, "a": -1, "b": -1}, "home", true},
		{map[string]int{}, "home", true},
		{map[string]int{"home": -1, "a": -1, "b": 7}, "b", false},
	} {
		d := &serverDirectory{saveDir: t.TempDir(), now: time.Now, names: map[string]string{},
			profiles: &NakamaServerProfiles{Default: "home", Servers: []NakamaServerProfile{{ID: "home"}}}}
		d.pickLocked(cands, c.pings)
		if d.choice.ServerID != c.want {
			t.Errorf("pings %v: picked %s, want %s", c.pings, d.choice.ServerID, c.want)
		}
		if d.choice.PickedAt.IsZero() != c.undated {
			t.Errorf("pings %v: picked at %v", c.pings, d.choice.PickedAt)
		}
	}
}

// A pick in which no server answered does not hold for a week: the next
// start pings again and moves the player to the nearest server.
func TestServerListPickNoAnswerRetries(t *testing.T) {
	slWithSys(t, t.TempDir(), map[string]string{})
	g := newPickGame(t, map[string]time.Duration{"home": 150 * time.Millisecond, "a": 0, "b": 60 * time.Millisecond})
	d := g.open(t)
	d.mu.Lock()
	cands := d.candidatesLocked()
	d.choice.AutoAllowed = new(bool)
	*d.choice.AutoAllowed = true
	d.pickLocked(cands, map[string]int{"home": -1, "a": -1, "b": -1})
	_, due := d.resolveLocked(cands)
	d.mu.Unlock()
	if !due {
		t.Fatal("a pick with no answer counts as recent")
	}
	if c := g.savedChoice(t); c.ServerID != "home" || !c.PickedAt.IsZero() || c.LoggedIn {
		t.Fatalf("choice %+v", c)
	}
	// The next start (network back) pings again and picks the nearest.
	d2 := g.open(t)
	if d2.ready() {
		t.Fatal("ready without a new pick")
	}
	slWaitReady(t, d2)
	if p, _ := d2.chosen(); p.ID != "a" {
		t.Fatalf("after the retry: %s", p.ID)
	}
	if c := g.savedChoice(t); c.ServerID != "a" || c.PickedAt.IsZero() {
		t.Fatalf("choice %+v", c)
	}
}

func TestServerListFlagWins(t *testing.T) {
	g := newPickGame(t, nil)
	slWithSys(t, g.base, map[string]string{"-nakama-server": "b"})
	d, err := serverDirectoryFor(defaultNakamaProfilePath)
	if err != nil {
		t.Fatal(err)
	}
	d.now, d.netw = g.clock.now, g.n.network()
	d.setAutoAllowed(true)
	d.selectServer("a")
	if !d.ready() {
		t.Fatal("a pick with -nakama-server")
	}
	cfg, _, err := defaultNakamaClientConfig()
	if err != nil || cfg.Host != "b.ikemen.test" || cfg.DeviceIDScope != "server" {
		t.Fatalf("config %+v %v", cfg, err)
	}
	if v := d.view(); v.Selected != "b" || v.AutoAvailable || v.Auto {
		t.Fatalf("view %+v", v)
	}
	sys.cmdFlags["-nakama-server"] = "missing"
	if _, _, err := defaultNakamaClientConfig(); err == nil {
		t.Fatal("a missing profile was found")
	}
	for _, ps := range g.pings {
		if ps.hits.Load() != 0 {
			t.Fatal("pinged with -nakama-server")
		}
	}
}

// ---------------------------------------------------------------------------
// Device ids

func TestNakamaDeviceIDFor(t *testing.T) {
	slWithSys(t, t.TempDir(), map[string]string{})
	install, err := loadOrCreateNakamaDeviceID()
	if err != nil {
		t.Fatal(err)
	}
	id := func(host string, port int, scope string) string {
		t.Helper()
		v, err := nakamaDeviceIDFor(NakamaServerProfile{Host: host, Port: port, DeviceIDScope: scope})
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	a := id("a.ikemen.test", 443, "server")
	if !strings.HasPrefix(a, "s1") || len(a) != 42 || a == install {
		t.Fatalf("derived id %q", a)
	}
	for _, c := range []struct {
		name string
		got  string
		same bool
	}{
		{"stable", id("a.ikemen.test", 443, "server"), true},
		{"host case", id("A.Ikemen.Test", 443, "server"), true},
		{"other host", id("b.ikemen.test", 443, "server"), false},
		{"other port", id("a.ikemen.test", 7350, "server"), false},
	} {
		if (c.got == a) != c.same {
			t.Errorf("%s: %q vs %q", c.name, c.got, a)
		}
	}
	if id("a.ikemen.test", 443, "") != install || id("a.ikemen.test", 443, "install") != install {
		t.Fatal("install scope changed")
	}
	if _, err := nakamaDeviceIDFor(NakamaServerProfile{Host: "a.ikemen.test", DeviceIDScope: "everywhere"}); err == nil {
		t.Fatal("an unknown scope fell back to an id")
	}
	// HMAC-SHA256(install, "ikemen-device/v1\x00a.ikemen.test:443"), 40 hex digits.
	if a != deriveNakamaDeviceID(install, "a.ikemen.test", 443) {
		t.Fatal("derive")
	}
}

// Authenticate sends the derived id to a server-scoped server, and a
// ranked claim made there keeps it.
func TestNakamaAuthenticateDerivedID(t *testing.T) {
	slWithSys(t, t.TempDir(), map[string]string{})
	install, _ := loadOrCreateNakamaDeviceID()
	var got atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			ID string `json:"id"`
		}
		json.NewDecoder(r.Body).Decode(&body)
		got.Store(body.ID)
		// A token whose claims parse: header.payload.signature.
		payload := base64URL(`{"uid":"u1","usn":"player","exp":4102444800}`)
		fmt.Fprintf(w, `{"token":"x.%s.y","refresh_token":"r"}`, payload)
	}))
	defer srv.Close()
	host, portText, _ := net.SplitHostPort(srv.Listener.Addr().String())
	var port int
	fmt.Sscan(portText, &port)
	for _, c := range []struct {
		scope   string
		derived bool
	}{{"server", true}, {"", false}} {
		n := NewNakamaClient(NakamaConfig{Host: host, Port: port, ServerKey: "k", DeviceIDScope: c.scope})
		if err := n.Authenticate(context.Background()); err != nil {
			t.Fatal(err)
		}
		want := install
		if c.derived {
			want = deriveNakamaDeviceID(install, host, port)
		}
		if got.Load() != want {
			t.Fatalf("scope %q: sent %v, want %s", c.scope, got.Load(), want)
		}
		ps := pendingServerOf(n)
		if (ps.DeviceID == want) != c.derived || (!c.derived && ps.DeviceID != "") {
			t.Fatalf("scope %q: claim device id %q", c.scope, ps.DeviceID)
		}
	}
}

func base64URL(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }

// ---------------------------------------------------------------------------
// Lua API

func TestServerListLuaAPI(t *testing.T) {
	g := newPickGame(t, nil)
	slWithSys(t, g.base, map[string]string{})
	oldNotify := serverDirNotify
	t.Cleanup(func() { serverDirNotify = oldNotify })
	d, err := serverDirectoryFor(defaultNakamaProfilePath)
	if err != nil {
		t.Fatal(err)
	}
	d.now, d.netw = g.clock.now, g.n.network()

	l := lua.NewState()
	defer l.Close()
	api := l.NewTable()
	nakamaServerListInit(l, api, newNakamaLuaHandlers())
	l.SetGlobal("nakama", api)
	err = l.DoString(`
		local sl = nakama.serverList()
		assert(sl.state == 'idle', sl.state)
		assert(sl.auto == true and sl.auto_allowed == nil and sl.auto_available == true and sl.pick_due == true)
		assert(sl.selected == 'home' and sl.default == 'home' and sl.sticky == false)
		assert(sl.list_seq == ` + fmt.Sprint(slT0.Unix()) + ` and sl.stale == false and sl.disabled == false)
		assert(sl.better == nil and sl.notice == nil and sl.updated == '2026-12-01')
		assert(sl.title == 'Demo Fighters Online')
		assert(#sl.servers == 3)
		for _, s in ipairs(sl.servers) do
			assert(type(s.id) == 'string' and type(s.name) == 'string' and type(s.region) == 'string')
			assert(type(s.region_label) == 'string' and type(s.operator) == 'string')
			assert(s.ping_ms == -1 and s.source == 'list' and type(s.selected) == 'boolean')
		end
		assert(nakama.serverReady() == true)
		local ok, err = nakama.selectServer('nope')
		assert(ok == false and type(err) == 'string')
		assert(nakama.selectServer('b') == true)
		sl = nakama.serverList()
		assert(sl.selected == 'b' and sl.auto == false)
		nakama.setAutoAllowed(false)
		assert(nakama.serverList().auto_allowed == false)
	`)
	if err != nil {
		t.Fatal(err)
	}
}

// What online.lua reads for a player who already has an account: the
// question is due (pick_due) and the player stays (sticky); after a yes,
// serverReady waits for the closer check, whose notice names the server.
func TestServerListLuaAPIExistingAccount(t *testing.T) {
	g := newPickGame(t, map[string]time.Duration{"home": 150 * time.Millisecond, "a": 120 * time.Millisecond, "b": 0})
	slWithSys(t, g.base, map[string]string{})
	slExistingPlayer(t, g.slGame)
	oldNotify := serverDirNotify
	t.Cleanup(func() { serverDirNotify = oldNotify })
	d, err := serverDirectoryFor(defaultNakamaProfilePath)
	if err != nil {
		t.Fatal(err)
	}
	// The background check must not read serverDirNotify, which the
	// cleanup puts back: no "servers" events in this test.
	d.now, d.netw, d.notify = g.clock.now, g.n.network(), nil

	l := lua.NewState()
	defer l.Close()
	api := l.NewTable()
	nakamaServerListInit(l, api, newNakamaLuaHandlers())
	l.SetGlobal("nakama", api)
	if err := l.DoString(`
		local sl = nakama.serverList()
		assert(sl.auto_allowed == nil and sl.pick_due == true and sl.sticky == true)
		assert(sl.selected == 'home' and sl.notice == nil)
		assert(nakama.serverReady() == true)
		nakama.setAutoAllowed(true)
		assert(nakama.serverReady() == false)
	`); err != nil {
		t.Fatal(err)
	}
	slWaitReady(t, d)
	if err := l.DoString(`
		local sl = nakama.serverList()
		assert(sl.selected == 'home' and sl.sticky == true and sl.notice_id == 1, tostring(sl.notice_id))
		assert(sl.notice:find('Demo B', 1, true) ~= nil, sl.notice)
		assert(nakama.serverReady() == true)
	`); err != nil {
		t.Fatal(err)
	}
}

// A game without a profiles file: the functions still answer.
func TestServerListLuaAPINoProfiles(t *testing.T) {
	slWithSys(t, t.TempDir(), map[string]string{})
	oldNotify := serverDirNotify
	t.Cleanup(func() { serverDirNotify = oldNotify })
	l := lua.NewState()
	defer l.Close()
	api := l.NewTable()
	nakamaServerListInit(l, api, newNakamaLuaHandlers())
	l.SetGlobal("nakama", api)
	if err := l.DoString(`
		local sl = nakama.serverList()
		assert(sl.state == 'idle' and #sl.servers == 0)
		assert(nakama.serverReady() == true)
		assert(nakama.selectServer('x') == false)
		nakama.refreshServers(true)
		nakama.setAutoAllowed(true)
	`); err != nil {
		t.Fatal(err)
	}
}

// ---------------------------------------------------------------------------
// The ranking flags, now through nakama/rankcheck: output unchanged.

func TestRankingFlagsGolden(t *testing.T) {
	modules := filepath.Join("..", "nakama", "modules")
	golden := filepath.Join("..", "nakama", "rankcheck", "testdata")
	var out, errOut bytes.Buffer
	if code := runRankingDescribe(modules, "", &out, &errOut); code != 0 {
		t.Fatalf("describe: %d %s", code, errOut.String())
	}
	want, err := os.ReadFile(filepath.Join(golden, "describe.golden"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(out.Bytes(), want) {
		t.Fatal("-server-describe-ranking output differs from describe.golden")
	}
	inputs, _ := filepath.Glob(filepath.Join(golden, "check", "*"))
	n := 0
	for _, in := range inputs {
		ext := filepath.Ext(in)
		if ext == ".out" {
			continue
		}
		n++
		want, err := os.ReadFile(strings.TrimSuffix(in, ext) + ".out")
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		runRankingCheck(in, "", modules, &out)
		got := out.String()
		if i := strings.IndexByte(got, '\n'); i >= 0 {
			got = got[i+1:] // the first line names local paths
		}
		if got != string(want) {
			t.Errorf("%s:\n%s\nwant:\n%s", filepath.Base(in), got, want)
		}
	}
	if n < 5 {
		t.Fatalf("only %d check inputs", n)
	}
}

// external/script/servers.lua's pure helpers: the rows, the notes and the
// line wrapping, from a serverList() table.
func TestServersLuaHelpers(t *testing.T) {
	l := lua.NewState()
	defer l.Close()
	if err := l.DoFile(filepath.Join("..", "external", "script", "servers.lua")); err != nil {
		t.Fatal(err)
	}
	l.SetGlobal("servers", l.Get(-1))
	if err := l.DoString(`
		local w = servers.f_wrap('Name, rating and friends are separate on each server.', 26)
		assert(w == 'Name, rating and friends\nare separate on each\nserver.', w)
		assert(servers.f_wrap('a\nb c', 26) == 'a\nb c')
		local sl = {auto = true, auto_allowed = true, auto_available = true, selected = 'sa', default = 'home',
			stale = true, updated = '2026-12-01', better = 'eu', better_name = 'Demo EU', notice_id = 0,
			servers = {
				{id = 'sa', name = 'Demo SA', region = 'sa', region_label = 'South America', operator = 'Volunteer One', ping_ms = 31, source = 'list', selected = true},
				{id = 'home', name = 'Demo', region = 'us-west', region_label = '', operator = '', ping_ms = -1, source = 'shipped', selected = false},
			}}
		local rows = servers.f_rows(sl)
		assert(#rows == 3 and rows[1].kind == 'auto' and rows[1].selected)
		assert(rows[1].comment == 'Demo SA  31 ms', rows[1].comment)
		assert(rows[2].name == '> Demo SA' and rows[2].comment == 'South America  by Volunteer One' and rows[2].ping == '31 ms')
		assert(rows[3].comment == 'us-west' and rows[3].ping == '-- ms')
		local notes = servers.f_notes(sl)
		assert(#notes == 3 and notes[1] == '(list not updated since 2026-12-01)', notes[1])
		assert(notes[2] == 'A closer server is available: Demo EU (SERVER menu)' and notes[3] == servers.text.footer)
		sl.auto = false
		assert(servers.f_rows(sl)[1].comment == servers.text.auto_manual and not servers.f_rows(sl)[1].selected)
		sl.auto_allowed = nil
		assert(servers.f_rows(sl)[1].comment == servers.text.auto_off)
		sl.auto_available = false
		assert(#servers.f_rows(sl) == 2)
		-- The first-run question; a player who stays on their server is told so.
		sl.title, sl.selected_name, sl.sticky = 'Demo Fighters Online', 'Demo SA', false
		local q = servers.f_askAutoText(sl)
		assert(q:find('Demo Fighters Online has servers in several', 1, true) == 1, q)
		assert(q:find('You stay on', 1, true) == nil, q)
		assert(q:find('\n\nCONFIRM: FIND THE NEAREST\nBACK: ALWAYS USE Demo', 1, true) ~= nil, q)
		-- A manual choice that signed in is not kept by a yes: no stay text.
		sl.sticky, sl.auto = true, false
		q = servers.f_askAutoText(sl)
		assert(q:find('You stay on', 1, true) == nil, q)
		assert(q:sub(-#'BACK: ALWAYS USE Demo') == 'BACK: ALWAYS USE Demo', q)
		sl.auto = true
		q = servers.f_askAutoText(sl)
		local flat = q:gsub('\n', ' ')
		assert(flat:find('You stay on Demo SA. The game only tells you when another server is closer.', 1, true) ~= nil, q)
		-- BACK keeps them on their server too.
		assert(q:sub(-#'BACK: ALWAYS USE Demo SA') == 'BACK: ALWAYS USE Demo SA', q)
		local all = q .. '\n'
		for line in all:gmatch('([^\n]*)\n') do
			assert(#line <= servers.messageWidth, line)
		end
	`); err != nil {
		t.Fatal(err)
	}
}

// A pick in which no server answered ends serverReady's wait: it does not
// start pick after pick while the game waits (the "finding server" screen
// would ping until its timeout every time the player goes online). A
// later try, once serverNoAnswerRetry has passed, pings again.
func TestServerListNoAnswerReadyOnce(t *testing.T) {
	slWithSys(t, t.TempDir(), map[string]string{})
	g := newPickGame(t, map[string]time.Duration{"home": 60 * time.Millisecond, "a": 0, "b": 30 * time.Millisecond})
	for _, ps := range g.pings {
		ps.status.Store(http.StatusInternalServerError)
	}
	d := g.open(t)
	d.setAutoAllowed(true)
	if d.ready() {
		t.Fatal("ready before the pick")
	}
	slWaitReady(t, d)
	hits := int32(0)
	for _, ps := range g.pings {
		hits += ps.hits.Load()
	}
	for i := 0; i < 5; i++ {
		if !d.ready() {
			t.Fatal("serverReady started another pick right after one with no answer")
		}
	}
	if p, _ := d.chosen(); p.ID != "home" {
		t.Fatalf("chosen %s", p.ID)
	}
	if c := g.savedChoice(t); c.ServerID != "home" || !c.PickedAt.IsZero() {
		t.Fatalf("choice %+v", c)
	}
	// The network is back, and the player goes online again later.
	for _, ps := range g.pings {
		ps.status.Store(0)
	}
	g.clock.set(slT0.Add(serverNoAnswerRetry))
	if d.ready() {
		t.Fatal("no new pick after serverNoAnswerRetry")
	}
	slWaitReady(t, d)
	after := int32(0)
	for _, ps := range g.pings {
		after += ps.hits.Load()
	}
	if after <= hits {
		t.Fatal("no pings on the retry")
	}
	if p, _ := d.chosen(); p.ID != "a" {
		t.Fatalf("after the retry: %s", p.ID)
	}
}

// ---------------------------------------------------------------------------
// Region rows: shipped profiles of one server (host and port) per region

// slHomeEU is a second region row of the shipped default's server.
func slHomeEU() NakamaServerProfile {
	p := slHome()
	p.ID, p.Region, p.RegionLabel = "home-eu", "eu", "Europe Central"
	return p
}

// newRegionPickGame is newPickGame with the region row home-eu shipped
// next to home (the list still has home, a and b, or entries).
func newRegionPickGame(t *testing.T, delays map[string]time.Duration, entries ...hostproto.ServerEntry) *slPickGame {
	t.Helper()
	n := newSLNet(t)
	if entries == nil {
		entries = []hostproto.ServerEntry{slEntry("home", "home.ikemen.test", "active"), slEntry("a", "a.ikemen.test", "active"), slEntry("b", "b.ikemen.test", "active")}
	}
	p := &slPickGame{n: n, pings: map[string]*slPingServer{}}
	for _, e := range entries {
		p.pings[e.ID] = newPingServer(t, n, e.Host, delays[e.ID])
	}
	snap := slList(t, slListOpts{servers: entries})
	p.slGame = newSLGame(t, slProfilesJSON(t, slDirectory(&snap, 0), slHome(), slHomeEU()), n.network())
	return p
}

func viewIDs(v serverListView) []string {
	var ids []string
	for _, s := range v.Servers {
		ids = append(ids, s.ID)
	}
	return ids
}

func viewRow(v serverListView, id string) serverView {
	for _, s := range v.Servers {
		if s.ID == id {
			return s
		}
	}
	return serverView{}
}

// One server's region rows are pinged once and share the result; the
// pick stays inside the winning server; the rows are one group in the view
// with their labels, and same_account marks the selected server's others.
func TestServerListRegionRowsPing(t *testing.T) {
	slWithSys(t, t.TempDir(), map[string]string{})
	g := newRegionPickGame(t, map[string]time.Duration{"home": 0, "a": 80 * time.Millisecond, "b": 160 * time.Millisecond})
	d := g.open(t)
	d.setAutoAllowed(true)
	slWaitReady(t, d)
	for id, ps := range g.pings {
		if ps.hits.Load() != 1+serverPingTimed {
			t.Errorf("%s: %d requests (region rows pinged apart?)", id, ps.hits.Load())
		}
	}
	d.mu.Lock()
	home, eu := d.pings["home"], d.pings["home-eu"]
	d.mu.Unlock()
	if home < 0 || home != eu {
		t.Fatalf("pings home %d home-eu %d", home, eu)
	}
	if p, _ := d.chosen(); p.ID != "home" {
		t.Fatalf("picked %s", p.ID)
	}
	v := d.view()
	if got := strings.Join(viewIDs(v), ","); got != "home,home-eu,a,b" {
		t.Fatalf("order %s", got)
	}
	if v.Groups != 3 || !v.AutoAvailable {
		t.Fatalf("groups %d auto %v", v.Groups, v.AutoAvailable)
	}
	if r := viewRow(v, "home"); r.RegionLabel != "Region HOME" || r.SameAccount || !r.Selected {
		t.Fatalf("home row %+v", r)
	}
	if r := viewRow(v, "home-eu"); r.RegionLabel != "Europe Central" || !r.SameAccount {
		t.Fatalf("home-eu row %+v", r)
	}
	if r := viewRow(v, "a"); r.SameAccount {
		t.Fatalf("a row %+v", r)
	}

	// Another region of the signed-in server keeps the account; another
	// server does not.
	d.mu.Lock()
	d.choice.LoggedIn = true
	d.mu.Unlock()
	if err := d.selectServer("home-eu"); err != nil {
		t.Fatal(err)
	}
	if c := g.savedChoice(t); c.ServerID != "home-eu" || !c.LoggedIn || c.Mode != serverModeManual {
		t.Fatalf("after the region switch: %+v", c)
	}
	if r := viewRow(d.view(), "home"); !r.SameAccount {
		t.Fatalf("home is not the same account after the switch: %+v", r)
	}
	if err := d.selectServer("a"); err != nil {
		t.Fatal(err)
	}
	if c := g.savedChoice(t); c.LoggedIn {
		t.Fatalf("another server kept LoggedIn: %+v", c)
	}
}

// A new pick whose winner is the server already in use keeps its region
// row and the sign-in, with no "no longer listed" notice; the closer check
// never names a region row of the current server, even when noise makes
// it faster.
func TestServerListRegionRowsPickAndCloser(t *testing.T) {
	slWithSys(t, t.TempDir(), map[string]string{})
	g := newRegionPickGame(t, nil)
	d := g.open(t)
	d.mu.Lock()
	cands := d.candidatesLocked()
	yes := true
	d.choice = serverChoice{V: 1, Mode: serverModeAuto, AutoAllowed: &yes, ServerID: "home-eu", LoggedIn: true}
	d.pickLocked(cands, map[string]int{"home": 20, "home-eu": 20, "a": 90, "b": 90})
	c, notice := d.choice, d.notice
	d.mu.Unlock()
	if c.ServerID != "home-eu" || !c.LoggedIn || notice != "" {
		t.Fatalf("pick %+v notice %q", c, notice)
	}
	// A real move to another server still says the account is new.
	d.mu.Lock()
	d.pickLocked(cands, map[string]int{"home": 90, "home-eu": 90, "a": 20, "b": 90})
	c, notice = d.choice, d.notice
	d.mu.Unlock()
	if c.ServerID != "a" || c.LoggedIn || !strings.Contains(notice, "Your account there is new") {
		t.Fatalf("move %+v notice %q", c, notice)
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	if id, ok := closerServer(cands, "home", map[string]int{"home": 150, "home-eu": 50, "a": 160, "b": 170}); ok {
		t.Fatalf("a region row of the same server is closer: %s", id)
	}
	if id, ok := closerServer(cands, "home-eu", map[string]int{"home": 10, "home-eu": 150, "a": 160, "b": -1}); ok {
		t.Fatalf("closer: %s", id)
	}
	if id, ok := closerServer(cands, "home", map[string]int{"home": 150, "home-eu": 150, "a": 20, "b": 170}); !ok || id != "a" {
		t.Fatalf("another server is not closer: %s %v", id, ok)
	}
}

// Rows sort by their server's ping (the first row's), a server's rows
// together in shipped order, whatever their own pings say.
func TestServerListRegionRowsStableOrder(t *testing.T) {
	slWithSys(t, t.TempDir(), map[string]string{})
	g := newRegionPickGame(t, nil)
	d := g.open(t)
	for _, c := range []struct {
		pings map[string]int
		want  string
	}{
		{map[string]int{"home": 50, "home-eu": 10, "a": 30, "b": 70}, "a,home,home-eu,b"},
		{map[string]int{"home": 30, "home-eu": 90, "a": 31, "b": 32}, "home,home-eu,a,b"},
		{map[string]int{"home": 30, "home-eu": 30, "a": 30, "b": 30}, "home,home-eu,a,b"},
		{map[string]int{"home": -1, "home-eu": 5, "a": -1, "b": 40}, "b,home,home-eu,a"},
		{map[string]int{}, "home,home-eu,a,b"},
	} {
		d.mu.Lock()
		d.pings = c.pings
		d.mu.Unlock()
		if got := strings.Join(viewIDs(d.view()), ","); got != c.want {
			t.Errorf("pings %v: order %s, want %s", c.pings, got, c.want)
		}
	}
}

// One host with region rows is one server: no automatic pick, no
// first-run question, and the view has one group.
func TestServerListRegionRowsOneHost(t *testing.T) {
	slWithSys(t, t.TempDir(), map[string]string{})
	g := newRegionPickGame(t, nil, slEntry("home", "home.ikemen.test", "active"))
	d := g.open(t)
	v := d.view()
	if v.AutoAvailable || v.Groups != 1 || len(v.Servers) != 2 {
		t.Fatalf("view: auto %v groups %d rows %d", v.AutoAvailable, v.Groups, len(v.Servers))
	}
}

// servers.lua: the switch question for another region of the same server,
// and the footer about separate servers only with two or more.
func TestServersLuaRegionRows(t *testing.T) {
	l := lua.NewState()
	defer l.Close()
	if err := l.DoFile(filepath.Join("..", "external", "script", "servers.lua")); err != nil {
		t.Fatal(err)
	}
	l.SetGlobal("servers", l.Get(-1))
	if err := l.DoString(`
		local q = servers.f_switchQuestion({name = 'Demo', region = 'eu', region_label = 'Europe Central', same_account = true})
		assert(q == 'Play from Europe Central first?\nSame account and ranking.', q)
		q = servers.f_switchQuestion({name = 'Demo', region = 'mars', region_label = '', same_account = true})
		assert(q == 'Play from mars first?\nSame account and ranking.', q)
		q = servers.f_switchQuestion({name = 'Demo B', region = 'r-b', region_label = 'Region B', same_account = false})
		assert(q == 'Switch to Demo B?\nYour account there is separate from this one.', q)
		q = servers.f_switchQuestion({name = 'Old', region = 'us-west'})
		assert(q == 'Switch to Old?\nYour account there is separate from this one.', q)
		local function has(notes, s)
			for _, n in ipairs(notes) do
				if n == s then return true end
			end
			return false
		end
		assert(not has(servers.f_notes({groups = 1, servers = {}}), servers.text.footer))
		assert(has(servers.f_notes({groups = 2, servers = {}}), servers.text.footer))
		assert(has(servers.f_notes({servers = {}}), servers.text.footer))
	`); err != nil {
		t.Fatal(err)
	}
}
