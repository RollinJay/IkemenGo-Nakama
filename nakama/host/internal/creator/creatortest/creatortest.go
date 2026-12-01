// Package creatortest builds the test worlds of the host flows (spec §7.1 T4, §7.2 steps 2-4c
// driven through the Go functions): a creator, volunteers and list-only creators, each with
// its own scratch data folder and an HTTPS test server for its *.ikemen.test host that serves
// its public files, /healthcheck and Nakama's device-auth answer, as Caddy and Nakama would.
// Nothing runs PostgreSQL, Nakama or Caddy; the supervisor's part (deploying modules,
// restarting) is played by the helpers here.
package creatortest

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/creator"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/probe/probetest"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/publicinfo"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/store"
	"github.com/ikemen-engine/Ikemen-GO/nakama/hostproto"
)

// Passphrases of the test creator keys (test values only).
const (
	RootPass     = "test-root-passphrase-1"
	RecoveryPass = "test-recovery-passphrase-2"
)

// ModulesDir is the fork's nakama/modules folder in this repository.
func ModulesDir() string {
	_, file, _, _ := runtime.Caller(0)
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", "..", "..", "..", "modules"))
}

// CopyModules copies the *.lua files of src into dst (the supervisor's deploy step).
func CopyModules(t testing.TB, src, dst string) {
	t.Helper()
	if err := os.MkdirAll(dst, 0o755); err != nil {
		t.Fatal(err)
	}
	ents, err := os.ReadDir(src)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range ents {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".lua") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(src, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dst, e.Name()), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// OpenStore opens a fresh data folder in test mode (IKEMEN_HOST_TEST=1).
func OpenStore(t testing.TB, name string) *store.Store {
	t.Helper()
	t.Setenv("IKEMEN_HOST_TEST", "1")
	st, err := store.Open(filepath.Join(t.TempDir(), name))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

// Host is a test HTTPS server standing in for Caddy and Nakama on one *.ikemen.test name: it
// serves Dir under /.well-known/ikemen/, /healthcheck, and the device-auth answer (404 for the
// right server key, 401 for a wrong one).
type Host struct {
	Name string
	Port int
	Dir  atomic.Value // string: the folder served under /.well-known/ikemen/
	Key  atomic.Value // string: the server key

	mu       sync.Mutex
	Override map[string]func(http.ResponseWriter, *http.Request) // by path, for failure tests
	Requests atomic.Int32
}

func (h *Host) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.Requests.Add(1)
	h.mu.Lock()
	f := h.Override[r.URL.Path]
	h.mu.Unlock()
	if f != nil {
		f(w, r)
		return
	}
	switch {
	case r.URL.Path == "/healthcheck":
		io.WriteString(w, "{}")
	case strings.HasPrefix(r.URL.Path, publicinfo.WellKnownPrefix):
		dir, _ := h.Dir.Load().(string)
		rel := strings.TrimPrefix(r.URL.Path, publicinfo.WellKnownPrefix)
		if dir == "" || strings.Contains(rel, "..") {
			http.NotFound(w, r)
			return
		}
		http.ServeFile(w, r, filepath.Join(dir, filepath.FromSlash(rel)))
	case r.URL.Path == "/v2/account/authenticate/device" && r.Method == http.MethodPost:
		key, _ := h.Key.Load().(string)
		user, _, _ := r.BasicAuth()
		if key == "" || user != key {
			http.Error(w, `{"error":"Server key invalid","code":16}`, http.StatusUnauthorized)
			return
		}
		http.Error(w, `{"error":"User account not found.","code":5}`, http.StatusNotFound)
	default:
		http.NotFound(w, r)
	}
}

// SetOverride replaces the answer for one path (nil restores it).
func (h *Host) SetOverride(path string, f func(http.ResponseWriter, *http.Request)) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.Override == nil {
		h.Override = map[string]func(http.ResponseWriter, *http.Request){}
	}
	if f == nil {
		delete(h.Override, path)
		return
	}
	h.Override[path] = f
}

// NewHost starts a Host for name (e.g. "creator.ikemen.test").
func NewHost(t testing.TB, env *probetest.Env, name string) *Host {
	t.Helper()
	h := &Host{Name: name}
	_, h.Port = env.Server(t, h)
	return h
}

// RandomKey is a fresh 24-hex-character server key.
func RandomKey() string {
	b := make([]byte, 12)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// Creator is a creator instance.
type Creator struct {
	St       *store.Store
	ID       string
	Host     *Host
	RootFile []byte
	RecFile  []byte
}

// DefaultRanking is the ranking the test creator starts with.
const DefaultRanking = `{"default":{"preset":"elo_upset_rule","levels":{"label":"Power level","start":9001,"top":1000000000}}}`

// NewCreator sets up a creator (§7.2 step 2): a server config, deployed fork modules and their
// bundle, settings, the default server, the creator keys and the first published list.
func NewCreator(t testing.TB, env *probetest.Env, name string) *Creator {
	t.Helper()
	return NewCreatorForList(t, env, name, "")
}

// NewCreatorForList is NewCreator with a chosen list id (another creator claiming a game's
// list, for the replace-creator tests); "" means a new one.
func NewCreatorForList(t testing.TB, env *probetest.Env, name, listID string) *Creator {
	t.Helper()
	st := OpenStore(t, "creator")
	if listID != "" {
		b, _ := json.Marshal(map[string]any{"v": 1, "list_id": listID})
		if err := os.WriteFile(st.Path("creator", "list.json"), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	h := NewHost(t, env, name)
	c := &Creator{St: st, ID: "demo-main", Host: h}
	cfg := store.ServerConfig{ID: c.ID, Role: store.RoleCreator, Enabled: true, Title: "Demo Fighters Online",
		Region: "us-west", RegionLabel: "US West", PublicHost: name, PublicPort: h.Port,
		ServerKey: RandomKey(), ModulesSource: "embedded"}
	if err := st.SaveServer(cfg); err != nil {
		t.Fatal(err)
	}
	h.Dir.Store(publicinfo.PublicDir(st, c.ID))
	h.Key.Store(cfg.ServerKey)
	mods := st.Path("servers", c.ID, "modules")
	CopyModules(t, ModulesDir(), mods)
	c.SetSettings(t, mods, json.RawMessage(DefaultRanking))
	if err := creator.SetDefaultServer(st, c.ID, nil); err != nil {
		t.Fatal(err)
	}
	var err error
	if c.RootFile, c.RecFile, err = creator.SetupKeys(st, RootPass, RecoveryPass, true); err != nil {
		t.Fatal(err)
	}
	if _, err := creator.Publish(st); err != nil {
		t.Fatal(err)
	}
	return c
}

// SetSettings publishes the modules of mods as the bundle and stores the settings with ranking.
func (c *Creator) SetSettings(t testing.TB, mods string, ranking json.RawMessage) []byte {
	t.Helper()
	ref, err := publicinfo.PublishModules(c.St, c.ID, mods)
	if err != nil {
		t.Fatal(err)
	}
	gs := hostproto.GameSettings{
		V: 1, Game: "demo", Build: "DemoOnline1", Title: "Demo Fighters Online", CreatorName: "DemoMaker",
		NakamaVersion: "3.41.0", Modules: ref, Ranking: ranking,
		RankedRules:      json.RawMessage(`{"default":{"best_of":3,"rounds":2,"time":99}}`),
		RankedEnv:        map[string]string{"IKEMEN_RANKED_CLAIM_MINUTES": "15"},
		StunServers:      []string{"stun.ikemen.test:3478"},
		RelayRecommended: true,
	}
	raw, err := creator.CompactValidSettings(gs)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.St.SaveSettings(c.ID, raw); err != nil {
		t.Fatal(err)
	}
	return raw
}

// Root opens the root key backup.
func (c *Creator) Root(t testing.TB) *store.Unlocked {
	t.Helper()
	u, err := store.OpenKeyFile(c.RootFile, RootPass)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(u.Close)
	return u
}

// Recovery opens the recovery key file.
func (c *Creator) Recovery(t testing.TB) *store.Unlocked {
	t.Helper()
	u, err := store.OpenKeyFile(c.RecFile, RecoveryPass)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(u.Close)
	return u
}

// Fingerprint is the creator's fingerprint.
func (c *Creator) Fingerprint(t testing.TB) string {
	t.Helper()
	fp, err := creator.Fingerprint(c.St)
	if err != nil {
		t.Fatal(err)
	}
	return fp
}

// Volunteer is a regional host's machine.
type Volunteer struct {
	St   *store.Store
	Host *Host
}

// NewVolunteer opens a volunteer data folder with a test host for name; its served folder and
// key are set by Serve once the server exists.
func NewVolunteer(t testing.TB, env *probetest.Env, name string) *Volunteer {
	t.Helper()
	return &Volunteer{St: OpenStore(t, "volunteer"), Host: NewHost(t, env, name)}
}

// Serve points the test host at server id's public folder and key, and deploys its modules
// bundle into servers/<id>/modules (the supervisor's start steps), then writes info.json.
func (v *Volunteer) Serve(t testing.TB, id string) {
	t.Helper()
	cfg, err := v.St.LoadServer(id)
	if err != nil {
		t.Fatal(err)
	}
	v.Host.Dir.Store(publicinfo.PublicDir(v.St, id))
	v.Host.Key.Store(cfg.ServerKey)
	Deploy(t, v.St, id)
	if _, err := publicinfo.WriteInfo(v.St, id); err != nil {
		t.Fatal(err)
	}
}

// Deploy unpacks a regional server's bundle (ModulesSource "bundle:<hex>") into its modules
// folder, replacing what was there.
func Deploy(t testing.TB, st *store.Store, id string) {
	t.Helper()
	cfg, err := st.LoadServer(id)
	if err != nil {
		t.Fatal(err)
	}
	_, gs, err := st.Settings(id)
	if err != nil {
		t.Fatal(err)
	}
	hexSum, ok := strings.CutPrefix(cfg.ModulesSource, "bundle:")
	if !ok {
		t.Fatalf("modules source %q", cfg.ModulesSource)
	}
	dst := st.Path("servers", id, "modules")
	os.RemoveAll(dst)
	if err := publicinfo.ExtractBundle(publicinfo.BundlePath(st, hexSum), hexSum, gs.Modules.Digest, dst); err != nil {
		t.Fatal(err)
	}
}

// Restarter records RestartServer calls (the supervisor).
type Restarter struct {
	mu    sync.Mutex
	Calls []string
}

// RestartServer records the call.
func (r *Restarter) RestartServer(_ context.Context, id string) error { return r.restart(id) }

func (r *Restarter) restart(id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.Calls = append(r.Calls, id)
	return nil
}

// Count is the number of restarts.
func (r *Restarter) Count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.Calls)
}
