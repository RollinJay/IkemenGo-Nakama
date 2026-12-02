package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/firewall"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/netcheck"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/programs"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/store"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/supervisor"
	"github.com/ikemen-engine/Ikemen-GO/nakama/hostproto"
)

// fakeSup records what the API asks of the supervisor.
type fakeSup struct {
	mu        sync.Mutex
	calls     []string
	jobs      []string
	status    []supervisor.ServerStatus
	startErr  error
	subscribe chan supervisor.Event
}

func (f *fakeSup) rec(s string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, s)
}

func (f *fakeSup) AddJob(j supervisor.Job) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.jobs = append(f.jobs, j.Name())
}
func (f *fakeSup) StartServer(ctx context.Context, id string) error {
	f.rec("start " + id)
	return f.startErr
}
func (f *fakeSup) StopServer(id string) error { f.rec("stop " + id); return nil }
func (f *fakeSup) RestartServer(ctx context.Context, id string) error {
	f.rec("restart " + id)
	return nil
}
func (f *fakeSup) Status() []supervisor.ServerStatus { return f.status }
func (f *fakeSup) MachineStatus() (map[supervisor.Component]supervisor.State, map[supervisor.Component]string) {
	return map[supervisor.Component]supervisor.State{supervisor.Caddy: supervisor.Stopped}, nil
}
func (f *fakeSup) LogTail(id string, c supervisor.Component, n int) []string {
	f.rec("logs " + id + " " + string(c))
	return []string{"line"}
}
func (f *fakeSup) Subscribe() (<-chan supervisor.Event, func()) {
	if f.subscribe == nil {
		f.subscribe = make(chan supervisor.Event, 8)
	}
	return f.subscribe, func() {}
}
func (f *fakeSup) Backup(ctx context.Context, id string) (string, error) {
	f.rec("backup " + id)
	return "/backups/" + id + ".zip", nil
}
func (f *fakeSup) ResetRanked(ctx context.Context, id, game string) error {
	f.rec("reset " + id + " " + game)
	return nil
}
func (f *fakeSup) ReloadCaddy() error     { return nil }
func (f *fakeSup) SetWakeLock(on bool)    { f.rec("wakelock") }
func (f *fakeSup) Redact(s string) string { return s }

// fakeOS never touches the computer.
type fakeOS struct {
	autostartOn bool
	enabledWith []string
}

func (o *fakeOS) os(root string) OS {
	return OS{
		AutostartEnable: func(exe string, args []string) error {
			o.autostartOn, o.enabledWith = true, append([]string{exe}, args...)
			return nil
		},
		AutostartDisable: func() error { o.autostartOn = false; return nil },
		AutostartStatus: func() (bool, string, error) {
			if o.autostartOn {
				return true, "systemd", nil
			}
			return false, "", nil
		},
		EnableLinger:    func() error { return errors.New("polkit refused") },
		LingerEnabled:   func() (bool, error) { return false, nil },
		Firewall:        func(context.Context, firewall.Params) (firewall.Report, error) { return firewall.Report{}, nil },
		SmartAppControl: func() (firewall.SACState, error) { return firewall.SACOff, nil },
		QuickWAN: func(context.Context, netcheck.WANOptions) (netcheck.WANReport, error) {
			return netcheck.WANReport{State: netcheck.WANUnknown, Source: "none"}, nil
		},
		LANAddresses: func() ([]netcheck.LANAddress, error) {
			return []netcheck.LANAddress{{Interface: "eth0", IP: netip.MustParseAddr("192.0.2.10")}}, nil
		},
		DiskFree: func(string) (uint64, error) { return 50 << 30, nil },
		IsAdmin:  func() bool { return false },
		CopySelf: func(r string) (string, error) { return filepath.Join(r, "bin", "ikemen-host"), nil },
	}
}

type testEnv struct {
	t   *testing.T
	st  *store.Store
	sup *fakeSup
	os  *fakeOS
	srv *Server
	h   http.Handler
}

func newEnv(t *testing.T, live bool) *testEnv {
	t.Helper()
	t.Setenv("IKEMEN_HOST_TEST", "1")
	st, err := store.Open(filepath.Join(t.TempDir(), "data"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	e := &testEnv{t: t, st: st, sup: &fakeSup{}, os: &fakeOS{}}
	e.srv = New(Config{Store: st, Sup: e.sup, Live: live, Version: "test", OS: e.os.os(st.Root),
		SafeClient: func() *http.Client { return &http.Client{Transport: failing{}} }})
	e.h = e.srv.LocalHandler()
	return e
}

// failing refuses every request: no test reaches the network.
type failing struct{}

func (failing) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("no network in tests")
}

func (e *testEnv) do(method, path string, body any) (int, map[string]any) {
	e.t.Helper()
	var r io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		r = bytes.NewReader(b)
	}
	req := httptest.NewRequest(method, "http://127.0.0.1"+path, r)
	w := httptest.NewRecorder()
	e.h.ServeHTTP(w, req)
	var m map[string]any
	if strings.HasPrefix(w.Header().Get("Content-Type"), "application/json") {
		if err := json.Unmarshal(w.Body.Bytes(), &m); err != nil {
			var arr []any
			if json.Unmarshal(w.Body.Bytes(), &arr) == nil {
				return w.Code, map[string]any{"list": arr}
			}
			e.t.Fatalf("%s %s: not JSON: %s", method, path, w.Body.String())
		}
	}
	return w.Code, m
}

func (e *testEnv) step(name string, body map[string]any) StepResult {
	e.t.Helper()
	code, m := e.do("POST", "/api/wizard/"+name, body)
	if code != 200 {
		e.t.Fatalf("step %s: %d %v", name, code, m)
	}
	var r StepResult
	b, _ := json.Marshal(m)
	json.Unmarshal(b, &r)
	return r
}

func mustOK(t *testing.T, name string, r StepResult) {
	t.Helper()
	if !r.OK {
		t.Fatalf("step %s failed: %+v", name, r.Checks)
	}
}

// creatorSetup runs the creator wizard (without programs, which would download) in a data
// folder whose host.json names fake programs.
func creatorSetup(t *testing.T, e *testEnv) (gameDir string, rootFile []byte) {
	t.Helper()
	host, _ := e.st.LoadHost()
	host.Programs["nakama"] = store.ProgramRef{Version: "3.41.0", Path: "/nonexistent/nakama", Source: "existing"}
	if err := e.st.SaveHost(host); err != nil {
		t.Fatal(err)
	}
	gameDir = filepath.Join(t.TempDir(), "game")
	os.MkdirAll(filepath.Join(gameDir, "data", "online"), 0o755)
	os.MkdirAll(filepath.Join(gameDir, "external", "script"), 0o755)
	os.WriteFile(filepath.Join(gameDir, "external", "script", "online.lua"), []byte("nakama.connect()\n"), 0o644)
	answers := map[string]any{"flow": "creator", "game_dir": gameDir, "game": "demo", "build": "DemoOnline1",
		"title": "Demo Fighters Online", "creator_name": "Demo Maker", "region": "us-west",
		"public":  map[string]any{"kind": "test", "host": "creator.ikemen.test", "port": 18443},
		"ports":   map[string]any{"nakama_api": 17350, "postgres": 54399, "caddy_https": 18443},
		"ranking": map[string]any{"default": map[string]any{"preset": "elo_upset_rule"}}}
	mustOK(t, "computer", e.step("computer", answers))
	mustOK(t, "game", e.step("game", answers))
	r := e.step("identity", answers)
	mustOK(t, "identity", r)
	mustOK(t, "ranking", e.step("ranking", answers))
	mustOK(t, "public", e.step("public", answers))
	mustOK(t, "ports", e.step("ports", answers))
	r = e.step("start", answers)
	if !e.srv.cfg.Live {
		mustOK(t, "start", r)
	} else if r.Checks[0].ID != "server" || !r.Checks[0].OK {
		// With the fake supervisor nothing runs, so only the setup itself must pass.
		t.Fatalf("start: %+v", r.Checks)
	}
	keys := map[string]any{"root_passphrase": "creator-test-pass-1", "recovery_passphrase": "creator-test-pass-2",
		"recovery_key": map[string]any{"saved": true}}
	r = e.step("keys", keys)
	mustOK(t, "keys", r)
	var d struct {
		Fingerprint  string `json:"fingerprint"`
		RootFile     []byte `json:"root_file"`
		RecoveryFile []byte `json:"recovery_file"`
	}
	b, _ := json.Marshal(r.Data)
	json.Unmarshal(b, &d)
	if len(d.Fingerprint) != 19 || len(d.RootFile) == 0 || len(d.RecoveryFile) == 0 {
		t.Fatalf("keys data: %+v", d)
	}
	for _, s := range []string{"creator-test-pass-1", "creator-test-pass-2"} {
		if wb, _ := os.ReadFile(e.st.Path("wizard.json")); bytes.Contains(wb, []byte(s)) {
			t.Fatal("wizard.json holds a passphrase")
		}
	}
	mustOK(t, "profile", e.step("profile", map[string]any{"write_game_profile": true}))
	return gameDir, d.RootFile
}

func TestCreatorWizardAndEndpoints(t *testing.T) {
	e := newEnv(t, false)
	gameDir, rootFile := creatorSetup(t, e)
	if _, err := os.Stat(filepath.Join(gameDir, "data", "online", "servers.json")); err != nil {
		t.Fatalf("servers.json: %v", err)
	}
	cfg, err := e.st.LoadServer("demo-us-west")
	if err != nil || cfg.Role != store.RoleCreator || cfg.Ports.NakamaAPI != 17350 || cfg.PublicPort != 18443 || !cfg.Enabled {
		t.Fatalf("server: %+v %v", cfg, err)
	}

	// State: no secrets, the creator view.
	code, m := e.do("GET", "/api/state", nil)
	if code != 200 || m["creator"] == nil || m["servers"] == nil {
		t.Fatalf("state: %d %v", code, m)
	}
	secrets, _ := e.st.Secrets("demo-us-west")
	sb, _ := json.Marshal(m)
	for _, s := range secrets.All() {
		if bytes.Contains(sb, []byte(s)) {
			t.Fatal("/api/state holds a server secret")
		}
	}

	// Local mode: start only marks the server enabled; restart needs the supervisor.
	if code, m := e.do("POST", "/api/servers/demo-us-west/stop", nil); code != 200 {
		t.Fatalf("stop: %d %v", code, m)
	}
	if c, _ := e.st.LoadServer("demo-us-west"); c.Enabled {
		t.Fatal("stop left the server enabled")
	}
	if code, m := e.do("POST", "/api/servers/demo-us-west/start", nil); code != 200 || m["note"] == nil {
		t.Fatalf("start: %d %v", code, m)
	}
	if code, _ := e.do("POST", "/api/servers/demo-us-west/restart", nil); code != http.StatusConflict {
		t.Fatalf("restart without supervisor: %d", code)
	}
	if code, m := e.do("POST", "/api/servers/demo-us-west/backup", nil); code != 200 || m["path"] == nil {
		t.Fatalf("backup: %d %v", code, m)
	}
	if code, m := e.do("POST", "/api/servers/demo-us-west/console-password", nil); code != 200 || m["password"] != secrets.ConsolePassword {
		t.Fatalf("console password: %d", code)
	}
	if code, _ := e.do("POST", "/api/servers/nope/start", nil); code != 404 {
		t.Fatalf("unknown server: %d", code)
	}
	if code, _ := e.do("GET", "/api/servers/demo-us-west/logs?component=nakama&n=10", nil); code != 200 {
		t.Fatalf("logs: %d", code)
	}
	if code, _ := e.do("GET", "/api/servers/demo-us-west/logs?component=../x", nil); code != 400 {
		t.Fatalf("bad component: %d", code)
	}

	// Invites.
	code, m = e.do("POST", "/api/invites", map[string]any{"region": "sa", "note": "a friend", "days": 7})
	if code != 200 || !strings.HasPrefix(m["code"].(string), hostproto.PrefixInvite) || m["fingerprint"] == "" {
		t.Fatalf("invite: %d %v", code, m)
	}
	if strings.Contains(m["message"].(string), m["fingerprint"].(string)) {
		t.Fatal("the paste message holds the fingerprint")
	}
	inv := m["invite"].(map[string]any)
	if code, _ := e.do("POST", "/api/invites", map[string]any{"region": "sa", "days": 61}); code != 400 {
		t.Fatalf("61 days: %d", code)
	}
	code, m = e.do("GET", "/api/invites", nil)
	if code != 200 || len(m["list"].([]any)) != 1 {
		t.Fatalf("invites: %d %v", code, m)
	}
	if code, _ := e.do("DELETE", "/api/invites/"+inv["invite_id"].(string), nil); code != 200 {
		t.Fatalf("revoke: %d", code)
	}
	if code, _ := e.do("DELETE", "/api/invites/inv_nope", nil); code != 404 {
		t.Fatalf("revoke unknown: %d", code)
	}

	// Approval of a broken code: a report, no host contacted.
	code, m = e.do("POST", "/api/approve/check", map[string]any{"code": "IKH1-REP-garbage"})
	if code != 200 || m["ok"] != false {
		t.Fatalf("approve check: %d %v", code, m)
	}
	if code, _ := e.do("POST", "/api/approve/accept", map[string]any{"code": "IKH1-REP-garbage"}); code == 200 {
		t.Fatal("a broken reply was accepted")
	}

	// Hosts and publishing.
	code, m = e.do("GET", "/api/hosts", nil)
	if code != 200 || len(m["list"].([]any)) != 1 {
		t.Fatalf("hosts: %d %v", code, m)
	}
	export := filepath.Join(t.TempDir(), "export")
	code, m = e.do("POST", "/api/publish", map[string]any{"export_dir": export})
	if code != 200 || m["seq"] == nil {
		t.Fatalf("publish: %d %v", code, m)
	}
	for _, f := range []string{"servers.json", "info.json"} {
		if _, err := os.Stat(filepath.Join(export, f)); err != nil {
			t.Errorf("export %s: %v", f, err)
		}
	}
	if code, _ := e.do("POST", "/api/hosts/nope/pause", nil); code == 200 {
		t.Fatal("pausing an unknown host passed")
	}

	// Ranking.
	if code, _ := e.do("GET", "/api/ranking/describe", nil); code != 200 {
		t.Fatalf("describe: %d", code)
	}
	code, m = e.do("POST", "/api/ranking/check", map[string]any{"ranking": map[string]any{"default": map[string]any{"preset": "no_such_preset"}}})
	if code != 200 || m["ok"] != false {
		t.Fatalf("check of a bad preset: %d %v", code, m)
	}
	code, m = e.do("POST", "/api/ranking/save", map[string]any{"server": "demo-us-west",
		"ranking": map[string]any{"default": map[string]any{"preset": "glicko2"}}, "publish": true})
	if code != 200 || m["changed"] != true || m["seq"] == nil {
		t.Fatalf("save: %d %v", code, m)
	}
	if code, _ := e.do("POST", "/api/ranking/preview", map[string]any{"server": "demo-us-west", "game": "demo"}); code != http.StatusConflict {
		t.Fatalf("preview without supervisor: %d", code)
	}
	if code, _ := e.do("POST", "/api/ranked-reset", map[string]any{"server": "demo-us-west", "game": "demo", "confirm": "RESET other"}); code != 400 {
		t.Fatalf("ranked reset with a wrong confirm: %d", code)
	}

	// Keys: the root backup needs the passphrase; delegate renews.
	if code, _ := e.do("POST", "/api/key/root", map[string]any{"passphrase": "wrong passphrase!!"}); code != 400 {
		t.Fatalf("root with a wrong passphrase: %d", code)
	}
	req := httptest.NewRequest("POST", "http://127.0.0.1/api/key/root", strings.NewReader(`{"passphrase":"creator-test-pass-1"}`))
	w := httptest.NewRecorder()
	e.h.ServeHTTP(w, req)
	if w.Code != 200 || !strings.Contains(w.Header().Get("Content-Disposition"), "root.ikkey") || !bytes.Equal(w.Body.Bytes(), rootFile) {
		t.Fatalf("root download: %d %v", w.Code, w.Header())
	}
	if code, m := e.do("POST", "/api/key/delegate", map[string]any{"passphrase": "creator-test-pass-1", "days": 60}); code != 200 || m["delegation"] == nil {
		t.Fatalf("delegate: %d %v", code, m)
	}
	if code, _ := e.do("POST", "/api/key/recovery", map[string]any{"passphrase": "another-pass-123"}); code != http.StatusConflict {
		t.Fatalf("a second recovery key: %d", code)
	}
	// Import through a multipart form.
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, _ := mw.CreateFormFile("file", "root.ikkey")
	fw.Write(rootFile)
	mw.WriteField("passphrase", "creator-test-pass-1")
	mw.Close()
	req = httptest.NewRequest("POST", "http://127.0.0.1/api/key/import", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	w = httptest.NewRecorder()
	e.h.ServeHTTP(w, req)
	if w.Code != 200 {
		t.Fatalf("import: %d %s", w.Code, w.Body.String())
	}
	if code, m := e.do("GET", "/api/key", nil); code != 200 || m["keys"] != true {
		t.Fatalf("key info: %d %v", code, m)
	}

	// Game folder actions.
	if code, m := e.do("POST", "/api/game/inspect", map[string]any{"dir": gameDir}); code != 200 || m["report"] == nil {
		t.Fatalf("inspect: %d %v", code, m)
	}
	if code, _ := e.do("POST", "/api/game/write-profile", map[string]any{"dir": "relative"}); code != 400 {
		t.Fatalf("relative dir: %d", code)
	}
	if code, _ := e.do("POST", "/api/game/explode", map[string]any{"dir": gameDir}); code != 404 {
		t.Fatalf("unknown game action: %d", code)
	}

	// Programs, ports, autostart, settings.
	if code, m := e.do("GET", "/api/programs", nil); code != 200 || len(m["list"].([]any)) != 3 {
		t.Fatalf("programs: %d %v", code, m)
	}
	if code, _ := e.do("POST", "/api/programs/install", map[string]any{"program": "doom"}); code != 400 {
		t.Fatalf("unknown program: %d", code)
	}
	if code, m := e.do("GET", "/api/ports?server=demo-us-west", nil); code != 200 || m["data"] == nil {
		t.Fatalf("ports: %d %v", code, m)
	}
	if code, _ := e.do("POST", "/api/ports/upnp", map[string]any{"enable": true}); code != 200 {
		t.Fatalf("upnp: %d", code)
	}
	if h, _ := e.st.LoadHost(); !h.UPnP {
		t.Fatal("upnp not saved")
	}
	code, m = e.do("POST", "/api/autostart", map[string]any{"enable": true})
	if code != 200 || m["ok"] != true || !e.os.autostartOn {
		t.Fatalf("autostart: %d %v", code, m)
	}
	want := []string{filepath.Join(e.st.Root, "bin", "ikemen-host"), "--data", e.st.Root, "run", "--no-browser"}
	if strings.Join(e.os.enabledWith, " ") != strings.Join(want, " ") {
		t.Fatalf("autostart args: %v", e.os.enabledWith)
	}
	if code, _ := e.do("POST", "/api/settings/host", map[string]any{"wake_lock": false}); code != 200 {
		t.Fatalf("settings: %d", code)
	}
	if h, _ := e.st.LoadHost(); h.WakeLock {
		t.Fatal("wake lock setting not saved")
	}

	// The folder picker lists folders only.
	os.WriteFile(filepath.Join(gameDir, "secret.txt"), []byte("x"), 0o600)
	code, m = e.do("GET", "/api/fs/list?path="+gameDir, nil)
	if code != 200 {
		t.Fatalf("fs list: %d", code)
	}
	for _, d := range m["dirs"].([]any) {
		if d == "secret.txt" {
			t.Fatal("the folder picker listed a file")
		}
	}
	if code, _ := e.do("GET", "/api/fs/list?path=relative", nil); code != 400 {
		t.Fatalf("relative path: %d", code)
	}

	// Unknown endpoints and steps.
	if code, _ := e.do("GET", "/api/nope", nil); code != 404 {
		t.Fatalf("unknown endpoint: %d", code)
	}
	if code, _ := e.do("POST", "/api/wizard/nope", map[string]any{}); code != 404 {
		t.Fatalf("unknown step: %d", code)
	}
}

func TestWizardFlowRules(t *testing.T) {
	e := newEnv(t, false)
	if code, _ := e.do("POST", "/api/wizard/computer", map[string]any{}); code != 400 {
		t.Fatalf("no flow: %d", code)
	}
	if code, _ := e.do("POST", "/api/wizard/computer", map[string]any{"flow": "pirate"}); code != 400 {
		t.Fatalf("unknown flow: %d", code)
	}
	if code, _ := e.do("POST", "/api/wizard/existing", map[string]any{"flow": "creator"}); code != 400 {
		t.Fatalf("a step of another flow: %d", code)
	}
	r := e.step("identity", map[string]any{"flow": "creator", "game": "Bad Id", "build": "x y", "title": "", "region": "us-west"})
	if r.OK {
		t.Fatal("bad identity passed")
	}
	r = e.step("public", map[string]any{"public": map[string]any{"kind": "domain", "host": "1.2.3.4"}})
	if r.OK {
		t.Fatal("an IP address passed as public name")
	}
	r = e.step("keys", map[string]any{"root_passphrase": "short"})
	if r.OK {
		t.Fatal("keys without a server passed")
	}
	// A join step before the invite.
	r = e.step("server", map[string]any{"flow": "join"})
	if r.OK {
		t.Fatal("server step without an invite passed")
	}
	// The invite step refuses a wrong fingerprint before any request (the client fails all).
	r = e.step("invite", map[string]any{"invite": "IKH1-INV-garbage", "fingerprint": "AAAA-AAAA-AAAA"})
	if r.OK {
		t.Fatal("garbage invite passed")
	}
	code, m := e.do("GET", "/api/wizard", nil)
	if code != 200 || m["state"] == nil {
		t.Fatalf("wizard state: %d %v", code, m)
	}
	if code, _ := e.do("DELETE", "/api/wizard", nil); code != 200 {
		t.Fatalf("reset: %d", code)
	}
}

func TestLiveStartAndJobs(t *testing.T) {
	e := newEnv(t, true)
	creatorSetup(t, e)
	e.sup.mu.Lock()
	calls, jobs := append([]string(nil), e.sup.calls...), append([]string(nil), e.sup.jobs...)
	e.sup.mu.Unlock()
	if !contains(calls, "start demo-us-west") {
		t.Fatalf("the start step did not start the server: %v", calls)
	}
	for _, j := range []string{"info:demo-us-west", "publisher", "poll-hosts", "upnp"} {
		if !contains(jobs, j) {
			t.Errorf("job %s not added: %v", j, jobs)
		}
	}
	n := len(jobs)
	e.srv.EnsureJobs()
	if len(e.sup.jobs) != n {
		t.Fatal("EnsureJobs added jobs twice")
	}
	if code, _ := e.do("POST", "/api/servers/demo-us-west/restart", nil); code != 200 {
		t.Fatalf("restart: %d", code)
	}
	if code, _ := e.do("POST", "/api/ranked-reset", map[string]any{"server": "demo-us-west", "game": "demo", "confirm": "RESET demo"}); code != 200 {
		t.Fatalf("ranked reset: %d", code)
	}
	if !contains(e.sup.calls, "reset demo-us-west demo") {
		t.Fatalf("reset not called: %v", e.sup.calls)
	}
	// A stopped server stays stopped when the creator saves new ranking settings.
	if code, _ := e.do("POST", "/api/servers/demo-us-west/stop", nil); code != 200 {
		t.Fatalf("stop: %d", code)
	}
	e.sup.mu.Lock()
	e.sup.calls = nil
	e.sup.mu.Unlock()
	code, m := e.do("POST", "/api/ranking/save", map[string]any{"server": "demo-us-west",
		"ranking": map[string]any{"default": map[string]any{"preset": "glicko2"}}})
	if code != 200 || m["changed"] != true || m["restarted"] != nil {
		t.Fatalf("save on a stopped server: %d %v", code, m)
	}
	if contains(e.sup.calls, "restart demo-us-west") || contains(e.sup.calls, "start demo-us-west") {
		t.Fatalf("saving settings started a stopped server: %v", e.sup.calls)
	}
	e.sup.startErr = errors.New("boom")
	if code, m := e.do("POST", "/api/servers/demo-us-west/start", nil); code != 400 || !strings.Contains(m["detail"].(string), "boom") {
		t.Fatalf("failed start: %d %v", code, m)
	}
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

func TestEventsStream(t *testing.T) {
	e := newEnv(t, true)
	ctx, cancel := context.WithCancel(context.Background())
	req := httptest.NewRequest("GET", "http://127.0.0.1/api/events", nil).WithContext(ctx)
	pr, pw := io.Pipe()
	w := &streamRecorder{hdr: http.Header{}, w: pw}
	done := make(chan struct{})
	go func() { e.h.ServeHTTP(w, req); pw.Close(); close(done) }()
	buf := make([]byte, 4096)
	pr.Read(buf) // the opening comment
	for i := 0; i < 50 && e.sup.subscribe == nil; i++ {
		time.Sleep(10 * time.Millisecond)
	}
	e.sup.subscribe <- supervisor.Event{Type: supervisor.EventLog, Line: "hello from nakama"}
	n, _ := pr.Read(buf)
	if !strings.Contains(string(buf[:n]), "hello from nakama") || w.hdr.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("event: %q", buf[:n])
	}
	cancel()
	go io.Copy(io.Discard, pr)
	<-done
}

type streamRecorder struct {
	hdr http.Header
	w   io.Writer
}

func (s *streamRecorder) Header() http.Header         { return s.hdr }
func (s *streamRecorder) WriteHeader(int)             {}
func (s *streamRecorder) Write(b []byte) (int, error) { return s.w.Write(b) }
func (s *streamRecorder) Flush()                      {}

func TestCheckAnswersFile(t *testing.T) {
	for _, bad := range []string{
		`{"public":{"kind":"duckdns","token":"abc"}}`,
		`{"root_key":{"passphrase":"x"}}`,
		`{"recovery_key":{"passphrase":"x"}}`,
		`{"existing":{"db_password":"x"}}`,
		`{"unknown_field":1}`,
		`not json`,
	} {
		if _, err := CheckAnswersFile([]byte(bad)); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
	a, err := CheckAnswersFile([]byte(`{"game":"demo","public":{"kind":"duckdns","name":"x","token_file":"/t"},
		"root_key":{"passphrase_file":"/p","backup_out":"/o","keep_on_disk":true},"recovery_key":{"passphrase_file":"/q","out":"/r"}}`))
	if err != nil || a.Public.TokenFile != "/t" || a.RootKey.PassphraseFile != "/p" {
		t.Fatalf("good file: %+v %v", a, err)
	}
}

func TestSyncBundle(t *testing.T) {
	e := newEnv(t, false)
	hex := strings.Repeat("ab", 32)
	cfg := store.ServerConfig{ID: "demo-sa", Role: store.RoleRegional, ModulesSource: "bundle:" + hex,
		Creator: &store.CreatorLink{ListID: "lst_x"}}
	if err := e.st.SaveServer(cfg); err != nil {
		t.Fatal(err)
	}
	if err := SyncBundle(e.st, "demo-sa"); err == nil {
		t.Fatal("a missing bundle passed")
	}
	os.MkdirAll(e.st.Path("bundles"), 0o700)
	os.WriteFile(e.st.Path("bundles", hex+".tar.gz"), []byte("bundle"), 0o600)
	if err := SyncBundles(e.st); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(supervisor.ModulesBundlePath(e.st, "demo-sa", hex))
	if err != nil || string(b) != "bundle" {
		t.Fatalf("copied bundle: %q %v", b, err)
	}
}

func TestFinishPendingSwaps(t *testing.T) {
	e := newEnv(t, false)
	dir := programs.Dir(e.st, programs.Caddy)
	os.MkdirAll(dir, 0o755)
	os.WriteFile(filepath.Join(dir, "VERSION"), []byte("2.11.8\n"), 0o644)
	os.MkdirAll(dir+".new", 0o755)
	os.WriteFile(filepath.Join(dir+".new", "VERSION"), []byte("2.11.9\n"), 0o644)
	host, _ := e.st.LoadHost()
	host.Programs["caddy"] = store.ProgramRef{Version: "2.11.8", Path: programs.Path(e.st, programs.Caddy, runtime.GOOS), Source: "download"}
	e.st.SaveHost(host)
	if err := FinishPendingSwaps(e.st); err != nil {
		t.Fatal(err)
	}
	if fileExists(dir + ".new") {
		t.Fatal("the update was not put in place")
	}
	host, _ = e.st.LoadHost()
	if host.Programs["caddy"].Version != "2.11.9" {
		t.Fatalf("version: %+v", host.Programs["caddy"])
	}
}
