// Package uitest is a development and test double of the ikemen-host API (spec §2.4.6) for the
// web UI. It keeps everything in memory, starts no program and contacts nothing: pages can be
// tried and screenshotted without a supervisor. Its JSON shapes are the contract the UI is
// written against; the response types are the real ones of the creator, regional, netcheck,
// firewall and supervisor packages wherever those exist.
//
// It is never used by the program itself.
package uitest

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/creator"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/firewall"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/netcheck"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/regional"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/supervisor"
	"github.com/ikemen-engine/Ikemen-GO/nakama/hostproto"
	ikemenmodules "github.com/ikemen-engine/Ikemen-GO/nakama/modules"
	"github.com/ikemen-engine/Ikemen-GO/nakama/rankcheck"
)

// Scenario chooses the fake's starting state.
type Scenario string

const (
	// FirstRun: no servers yet (the Home page with the three choices).
	FirstRun Scenario = "first-run"
	// Creator: a running creator server with one approved and one paused regional host.
	Creator Scenario = "creator"
	// Volunteer: a regional server waiting for approval with an update to review.
	Volunteer Scenario = "volunteer"
)

// Server is the fake (and the contract's) shape of one entry of GET /api/state "servers": the
// store.ServerConfig fields plus "status" and, for regional servers, "mirror".
type Server struct {
	ID              string          `json:"id"`
	Role            string          `json:"role"`
	Enabled         bool            `json:"enabled"`
	Title           string          `json:"title"`
	Game            string          `json:"game"`
	Region          string          `json:"region"`
	RegionLabel     string          `json:"region_label"`
	Operator        string          `json:"operator,omitempty"`
	PublicHost      string          `json:"public_host"`
	PublicPort      int             `json:"public_port"`
	Ports           map[string]int  `json:"ports"`
	PendingSettings string          `json:"pending_settings,omitempty"`
	CreatorLink     map[string]any  `json:"creator_link,omitempty"`
	Status          Status          `json:"status"`
	Mirror          *MirrorState    `json:"mirror,omitempty"`
	Ranking         json.RawMessage `json:"-"`
	RankedRules     json.RawMessage `json:"-"`
}

// Status is supervisor.ServerStatus in snake_case.
type Status struct {
	Components    map[string]string `json:"components"`
	LastError     string            `json:"last_error,omitempty"`
	Started       time.Time         `json:"started,omitzero"`
	CertExpiry    time.Time         `json:"cert_expiry,omitzero"`
	CertObtained  bool              `json:"cert_obtained"`
	KeptAwake     bool              `json:"kept_awake"`
	WakeLockError string            `json:"wake_lock_error,omitempty"`
}

// MirrorState is publicinfo.MirrorState's JSON.
type MirrorState struct {
	Listed        bool      `json:"listed"`
	ListedSince   time.Time `json:"listed_since,omitzero"`
	Paused        bool      `json:"paused,omitempty"`
	CreatorSeenAt time.Time `json:"creator_seen_at,omitzero"`
	ListSeq       int64     `json:"list_seq"`
	LastError     string    `json:"last_error,omitempty"`
	LastTry       time.Time `json:"last_try,omitzero"`
}

// Check is one line of a wizard step result or of the start checklist.
type Check struct {
	ID     string `json:"id"`
	Label  string `json:"label"`
	OK     bool   `json:"ok"`
	State  string `json:"state,omitempty"` // "ok", "warn", "fail" or "wait" (checklists)
	Detail string `json:"detail,omitempty"`
}

// Fake is the in-memory API.
type Fake struct {
	mu       sync.Mutex
	servers  []*Server
	wizard   map[string]any
	answers  map[string]map[string]any
	invites  []creator.InviteRecord
	hosts    []creator.HostStatus
	seq      int64
	keys     map[string]any
	host     map[string]any
	subs     map[chan sse]bool
	describe []byte
	logs     map[string][]string
	now      func() time.Time
}

// New returns a fake in the given scenario.
func New(sc Scenario) (*Fake, error) {
	f := &Fake{
		wizard:  map[string]any{},
		answers: map[string]map[string]any{},
		subs:    map[chan sse]bool{},
		logs:    map[string][]string{},
		now:     time.Now,
		seq:     1796158800,
		host: map[string]any{
			"ui_port": 7380, "upnp": false, "autostart": false, "update_check": false, "wake_lock": true,
			"caddy": map[string]any{"https_port": 8443, "http_port": 8080, "acme": "tls-alpn"},
			"relay": map[string]any{"enabled": true, "port": 17360},
		},
	}
	desc, err := describeEmbedded()
	if err != nil {
		return nil, err
	}
	f.describe = desc
	for _, c := range []string{"supervisor", "postgres", "nakama", "caddy", "relay"} {
		for i := 0; i < 40; i++ {
			f.logs[c] = append(f.logs[c], fmt.Sprintf("2026-12-01T19:%02d:%02dZ %s: example line %d", i/60, i%60, c, i))
		}
	}
	now := f.now().UTC()
	switch sc {
	case Creator:
		f.servers = []*Server{{
			ID: "mygame-us-west", Role: "creator", Enabled: true, Title: "My Game Online", Game: "mygame", Region: "us-west", RegionLabel: "US West",
			PublicHost: "mygame-us-west.example.org", PublicPort: 443, Ports: map[string]int{"nakama_api": 17350, "nakama_console": 17351, "postgres": 54399},
			Status: Status{Components: map[string]string{"postgres": "running", "nakama": "running", "caddy": "running", "relay": "running"},
				Started: now.Add(-26 * time.Hour), CertExpiry: now.Add(80 * 24 * time.Hour), CertObtained: true, KeptAwake: true},
			Ranking:     json.RawMessage(`{"default":{"preset":"elo_upset_rule","levels":{"label":"Power level","start":9001,"top":1000000000},"titles":[{"name":"Champion","top":10,"min_wins":100}]}}`),
			RankedRules: json.RawMessage(`{"default":{"best_of":3,"rounds":2,"time":99}}`),
		}}
		f.keys = map[string]any{
			"has_root": true, "fingerprint": "K7QX-M2PA-9DFE-WJ3R", "recovery": true, "recovery_saved": true,
			"delegation": creator.DelegationInfo{Key: "ed25519:pub", IssuedAt: now.Add(-100 * 24 * time.Hour), ExpiresAt: now.Add(20 * 24 * time.Hour), RenewSoon: true},
			"known_keys": []map[string]any{{"kind": "root", "key": "ed25519:root1", "fingerprint": "K7QX-M2PA-9DFE-WJ3R", "current": true}, {"kind": "publishing", "key": "ed25519:pub1", "fingerprint": "PB7Q-22AA-KD9E-1Q0Z", "current": true}},
		}
		f.invites = []creator.InviteRecord{
			{InviteID: "inv_5c2f9a0d7e31b4a6", ServerID: "mygame-us-west", Note: "friend in Brazil", Region: hostproto.InviteRegion{ID: "sa", Label: "South America", Locked: true}, IssuedAt: now.Add(-48 * time.Hour), ExpiresAt: now.Add(12 * 24 * time.Hour), Status: "used", UsedBy: "mygame-sa"},
			{InviteID: "inv_77aa01b2c3d4e5f6", ServerID: "mygame-us-west", Note: "club in Europe", Region: hostproto.InviteRegion{ID: "eu", Label: "Europe", Locked: true}, IssuedAt: now.Add(-2 * time.Hour), ExpiresAt: now.Add(14 * 24 * time.Hour), Status: "open"},
		}
		f.hosts = []creator.HostStatus{
			{Own: true, Entry: hostproto.ServerEntry{ID: "mygame-us-west", Name: "My Game Online", Region: "us-west", RegionLabel: "US West", Host: "mygame-us-west.example.org", Port: 443, Operator: "Example Creator", Status: "active", AddedAt: now.Add(-30 * 24 * time.Hour)}},
			{Entry: hostproto.ServerEntry{ID: "mygame-sa", Name: "My Game Online (South America)", Region: "sa", RegionLabel: "South America", Host: "mygame-sa.example.net", Port: 443, Operator: "Volunteer One", Status: "active", AddedAt: now.Add(-40 * time.Hour)},
				Poll: &creator.PollResult{ServerID: "mygame-sa", PolledAt: now.Add(-4 * time.Minute), Healthy: true, InfoOK: true, KeyOK: true, DigestMatch: true, MirroredSeq: f.seq, CreatorSeenAt: now.Add(-3 * time.Minute), RTTMillis: 142}},
			{Entry: hostproto.ServerEntry{ID: "mygame-asia", Name: "My Game Online (Asia)", Region: "asia", RegionLabel: "Asia", Host: "mygame-asia.example.com", Port: 8443, Operator: "Volunteer Two", Status: "paused", AddedAt: now.Add(-10 * 24 * time.Hour)},
				Poll: &creator.PollResult{ServerID: "mygame-asia", PolledAt: now.Add(-9 * time.Minute), Healthy: true, InfoOK: true, KeyOK: true, DigestMatch: false, MirroredSeq: f.seq - 86400, Problem: "reports an older settings digest", RTTMillis: 210}},
		}
	case Volunteer:
		f.servers = []*Server{{
			ID: "mygame-sa", Role: "regional", Enabled: true, Title: "My Game Online", Game: "mygame", Region: "sa", RegionLabel: "South America", Operator: "Volunteer One",
			PublicHost: "mygame-sa.example.net", PublicPort: 443, Ports: map[string]int{"nakama_api": 17350, "nakama_console": 17351, "postgres": 54399},
			PendingSettings: "sha256:" + strings.Repeat("ab", 32),
			CreatorLink:     map[string]any{"creator_name": "Example Creator", "fingerprint": "K7QX-M2PA-9DFE-WJ3R"},
			Status: Status{Components: map[string]string{"postgres": "running", "nakama": "running", "caddy": "running", "relay": "stopped"},
				Started: now.Add(-3 * time.Hour), CertExpiry: now.Add(89 * 24 * time.Hour), CertObtained: true, KeptAwake: false, WakeLockError: "the system refused (no active session)"},
			Mirror: &MirrorState{CreatorSeenAt: now.Add(-6 * time.Minute), ListSeq: f.seq, LastError: "list.example.org answered 503", LastTry: now.Add(-time.Minute)},
		}}
	}
	return f, nil
}

// describeEmbedded runs rankcheck.Describe on the fork's modules, as the real API does for a
// server that does not exist yet.
func describeEmbedded() ([]byte, error) {
	dir, err := os.MkdirTemp("", "ikh-uitest-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	err = fs.WalkDir(ikemenmodules.FS, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := fs.ReadFile(ikemenmodules.FS, p)
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(dir, p), b, 0o600)
	})
	if err != nil {
		return nil, err
	}
	return rankcheck.Describe(dir)
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func apiError(w http.ResponseWriter, code int, msg, detail string) {
	writeJSON(w, code, map[string]string{"error": msg, "detail": detail})
}

func decode(r *http.Request) map[string]any {
	m := map[string]any{}
	if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/") {
		_ = r.ParseMultipartForm(1 << 20)
		if r.MultipartForm != nil {
			for k, v := range r.MultipartForm.Value {
				m[k] = strings.Join(v, ",")
			}
		}
		return m
	}
	_ = json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<20)).Decode(&m)
	return m
}

func str(m map[string]any, k string) string { s, _ := m[k].(string); return s }

// ServeHTTP implements the API. Every /api request must carry X-Ikemen-Host: 1 (as the real
// API requires), so the fake also proves the UI sends it.
func (f *Fake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("X-Ikemen-Host") != "1" {
		apiError(w, http.StatusForbidden, "missing X-Ikemen-Host header", "")
		return
	}
	p := strings.TrimPrefix(r.URL.Path, "/api/")
	parts := strings.Split(p, "/")
	if p == "events" {
		f.events(w, r)
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case p == "state" && r.Method == http.MethodGet:
		writeJSON(w, 200, f.state())
	case parts[0] == "wizard" && len(parts) == 2 && r.Method == http.MethodPost:
		f.wizardStep(w, parts[1], decode(r))
	case p == "fs/list":
		f.fsList(w, r.URL.Query().Get("path"))
	case p == "programs" && r.Method == http.MethodGet:
		writeJSON(w, 200, f.programs(r.URL.Query().Get("flow")))
	case p == "programs/install" || p == "programs/use":
		b := decode(r)
		name := str(b, "program")
		f.setInstalled(name)
		go f.fakeProgress(name)
		writeJSON(w, 200, map[string]any{"ok": true, "version": "3.41.0"})
	case parts[0] == "servers" && len(parts) >= 3:
		f.serverAction(w, r, parts[1], parts[2])
	case p == "ranking/describe":
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(f.describe)
	case p == "ranking/check":
		b := decode(r)
		raw, _ := json.Marshal(b["ranking"])
		problems, lines := []string{}, []string{"ranking: preset " + presetOf(raw), "ranked rules: best of 3, 2 rounds"}
		if strings.Contains(string(raw), `"top":0`) {
			problems = append(problems, "titles[1].top must be 1 or more")
		}
		writeJSON(w, 200, map[string]any{"problems": problems, "lines": lines})
	case p == "ranking/save":
		writeJSON(w, 200, map[string]any{"ok": true, "published": true, "game": "mygame", "reset_needed": []string{"rating system"}})
	case p == "ranked-reset":
		b := decode(r)
		if str(b, "confirm") != "RESET "+str(b, "game") {
			apiError(w, 400, "confirmation does not match", "")
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "rows": 42})
	case p == "ports":
		writeJSON(w, 200, f.ports())
	case p == "ports/upnp":
		b := decode(r)
		f.host["upnp"] = b["enable"] == true
		writeJSON(w, 200, map[string]any{"status": []netcheck.MapStatus{
			{PortRequest: netcheck.PortRequest{Protocol: "tcp", ExternalPort: 443, InternalPort: 8443}, Problem: "taken", Message: "Your router refused port 443. Please forward it by hand."},
			{PortRequest: netcheck.PortRequest{Protocol: "udp", ExternalPort: 17360, InternalPort: 17360}, Mapped: true, Method: "natpmp"},
		}})
	case p == "invites" && r.Method == http.MethodPost:
		f.newInvite(w, decode(r))
	case p == "invites" && r.Method == http.MethodGet:
		writeJSON(w, 200, map[string]any{"invites": f.invites})
	case parts[0] == "invites" && len(parts) == 2 && r.Method == http.MethodDelete:
		for i := range f.invites {
			if f.invites[i].InviteID == parts[1] {
				f.invites[i].Status = "revoked"
			}
		}
		writeJSON(w, 200, map[string]any{"ok": true})
	case p == "approve/check":
		writeJSON(w, 200, f.approvalReport(str(decode(r), "code")))
	case p == "approve/accept":
		f.seq++
		writeJSON(w, 200, map[string]any{"ok": true, "seq": f.seq})
	case p == "hosts":
		writeJSON(w, 200, map[string]any{"hosts": f.hosts, "seq": f.seq, "published_at": f.now().Add(-time.Hour)})
	case parts[0] == "hosts" && len(parts) == 3:
		f.hostAction(w, parts[1], parts[2])
	case p == "publish":
		f.seq++
		writeJSON(w, 200, map[string]any{"seq": f.seq})
	case p == "join/parse":
		b := decode(r)
		if len(strings.ReplaceAll(str(b, "fingerprint_prefix"), "-", "")) < 12 {
			apiError(w, 400, "Type at least 12 characters of the fingerprint", "")
			return
		}
		writeJSON(w, 200, inviteSummary(f.now()))
	case p == "join/setup":
		f.joinSetup(w, decode(r))
	case p == "join/reply":
		writeJSON(w, 200, map[string]any{"code": "IKH1-REP-" + strings.Repeat("eJyrVkrLz1eyUkpKLFKqBQAvRQXo", 20), "filename": "mygame-sa.ikreply", "status": "waiting"})
	case p == "join/replace-creator":
		writeJSON(w, 200, map[string]any{"ok": true})
	case p == "game/inspect":
		writeJSON(w, 200, gameReport(str(decode(r), "dir")))
	case p == "game/install-engine":
		b := decode(r)
		files := []string{"Ikemen_GO.exe", "Ikemen_GO_Linux", "external/script/main.lua", "external/script/online.lua"}
		writeJSON(w, 200, map[string]any{"files": files, "backup": filepath.Join("backups", "2026-12-01-game.zip"), "mode": str(b, "mode")})
	case p == "game/write-profile":
		writeJSON(w, 200, map[string]any{"path": "data/online/servers.json", "backup": "servers.json.bak-20261201-190000"})
	case p == "game/write-local-profile":
		writeJSON(w, 200, map[string]any{"path": "data/online/servers-local.json"})
	case p == "game/add-menu-items":
		writeJSON(w, 200, map[string]any{"backup": "data/system.def.bak-20261201-190000", "added": decode(r)["items"]})
	case p == "game/zip":
		writeJSON(w, 200, map[string]any{"out_dir": "dist", "files": []map[string]any{{"name": "MyGameOnline1-windows.zip", "size": 412000000}, {"name": "MyGameOnline1-linux.zip", "size": 398000000}}})
	case p == "key/root":
		f.keyRoot(w, decode(r))
	case p == "key/delegate" || p == "key/revoke-publishing" || p == "key/import":
		_ = decode(r)
		d := creator.DelegationInfo{Key: "ed25519:pub2", IssuedAt: f.now(), ExpiresAt: f.now().Add(120 * 24 * time.Hour)}
		if f.keys != nil {
			f.keys["delegation"] = d
			if p == "key/revoke-publishing" {
				f.keys["key_change_at"] = f.now()
			}
		}
		writeJSON(w, 200, map[string]any{"ok": true, "delegation": d})
	case p == "key/recover":
		_ = decode(r)
		if f.keys != nil {
			f.keys["key_change_at"] = f.now()
		}
		writeJSON(w, 200, map[string]any{"ok": true, "fingerprint": "Q2WE-RT5Y-7UIO-PAS9", "root_file": fileOf("root.ikkey")})
	case p == "settings/apply-pending":
		for _, s := range f.servers {
			s.PendingSettings = ""
		}
		writeJSON(w, 200, map[string]any{"ok": true})
	case p == "autostart":
		b := decode(r)
		on := b["enable"] == true
		f.host["autostart"] = on
		writeJSON(w, 200, map[string]any{"enabled": on, "mechanism": "systemd user service", "message": map[bool]string{true: "Turned on: the server starts when you log in (systemd user service).", false: "Turned off."}[on],
			"linger": map[string]any{"ok": true, "message": "The server keeps running after you log out (linger is on)."}})
	case p == "settings":
		for k, v := range decode(r) {
			f.host[k] = v
		}
		writeJSON(w, 200, map[string]any{"ok": true})
	case p == "update-check":
		writeJSON(w, 200, map[string]any{"current": "1.0.0", "latest": "1.0.0", "newer": false})
	case p == "logout":
		writeJSON(w, 200, map[string]any{"ok": true})
	default:
		apiError(w, http.StatusNotFound, "no such endpoint", r.Method+" "+r.URL.Path)
	}
}

func presetOf(raw []byte) string {
	var v struct {
		Default struct {
			Preset string `json:"preset"`
		} `json:"default"`
	}
	_ = json.Unmarshal(raw, &v)
	if v.Default.Preset == "" {
		return "(modules' default)"
	}
	return v.Default.Preset
}

func fileOf(name string) map[string]string {
	return map[string]string{"name": name, "content_b64": base64.StdEncoding.EncodeToString([]byte(`{"v":1,"kind":"example"}` + "\n"))}
}

func (f *Fake) state() map[string]any {
	st := map[string]any{
		"app":     map[string]any{"version": "1.0.0", "os": "linux", "arch": "amd64", "releases_url": "the IKEMEN GO fork's releases page", "test_mode": true},
		"host":    f.host,
		"servers": f.servers,
		"wizard":  f.wizard,
		"machine": map[string]any{"os": "linux", "arch": "amd64", "free_bytes": int64(48e9), "is_admin": false, "is_root": false,
			"default_data_dir": "/home/example/.local/share/ikemen-host", "smart_app_control": "unknown"},
		"machine_status": map[string]any{"kept_awake": len(f.servers) > 0 && f.servers[0].Status.KeptAwake, "wake_lock_error": wakeErr(f.servers)},
		"paths":          map[string]any{"root": "/home/example/.local/share/ikemen-host", "export_dir": "/home/example/.local/share/ikemen-host/public/export"},
	}
	if f.keys != nil {
		st["keys"] = f.keys
	}
	return st
}

func wakeErr(s []*Server) string {
	if len(s) == 0 {
		return ""
	}
	return s[0].Status.WakeLockError
}

func (f *Fake) wizardStep(w http.ResponseWriter, step string, b map[string]any) {
	flow := str(b, "flow")
	if f.wizard["flow"] != flow {
		f.wizard = map[string]any{"flow": flow, "answers": map[string]any{}}
		f.answers = map[string]map[string]any{}
	}
	delete(b, "flow")
	check := b["check"] == true
	delete(b, "check")
	ans := f.answers[step]
	if ans == nil {
		ans = map[string]any{}
	}
	for k, v := range b {
		if k == "duckdns_token" {
			ans["token_saved"] = true
			continue
		}
		ans[k] = v
	}
	checks := []Check{}
	data := map[string]any{}
	switch step {
	case "computer":
		checks = append(checks, Check{ID: "os", Label: "Linux amd64 is supported", OK: true}, Check{ID: "disk", Label: "48 GB free (2 GB needed)", OK: true},
			Check{ID: "user", Label: "Runs as a normal user", OK: true}, Check{ID: "dir", Label: "The data folder is usable", OK: true})
		wan := netcheck.WANReport{State: netcheck.WANUnknown, Source: "none", Detail: "the router did not answer (test mode)"}
		if ip := str(b, "router_wan"); ip != "" {
			wan = netcheck.WANReport{State: netcheck.ClassifyWAN(netip.MustParseAddr(safeIP(ip)).AsSlice(), nil), RouterWAN: ip, Source: "typed"}
		}
		ans["wan"] = wan
		data["wan"] = wan
		checks = append(checks, Check{ID: "wan", Label: "Router's internet address", OK: wan.State != netcheck.WANCGNAT && wan.State != netcheck.WANDoubleNAT, Detail: string(wan.State)})
	case "game":
		ans["dir"] = b["dir"]
		ans["report"] = gameReport(str(b, "dir"))
		checks = append(checks, Check{ID: "game", Label: "The game folder has a fork engine", OK: true})
	case "invite":
		ans["summary"] = inviteSummary(f.now())
		data["summary"] = ans["summary"]
		checks = append(checks, Check{ID: "fp", Label: "The fingerprint matches the invite", OK: true}, Check{ID: "list", Label: "The creator's list was fetched and verified", OK: true})
	case "existing":
		ans["imported"] = map[string]any{"ranking": json.RawMessage(`{"default":{"preset":"glicko2"}}`), "ranked_rules": json.RawMessage(`{"default":{"best_of":5}}`), "modules_digest": "sha256:" + strings.Repeat("1f", 32)}
		data["imported"] = ans["imported"]
	case "export":
		snip, _ := creator.CaddySnippet("/home/example/.local/share/ikemen-host/public/export")
		data = map[string]any{"snippet": snip, "url": "https://mygame.example.org/.well-known/ikemen/servers.json", "latest_seq": f.seq}
		for k, v := range data {
			ans[k] = v
		}
		checks = append(checks, Check{ID: "served", Label: "Your web server serves the latest list", OK: false, Detail: "it still serves an older list; reload Caddy"})
		if !check {
			checks[0] = Check{ID: "served", Label: "Your web server serves the latest list", OK: true}
		}
	case "start":
		checks = f.startChecks()
		if b["start"] == true {
			go f.runStart()
		}
	case "public":
		checks = append(checks, Check{ID: "dns", Label: "The name resolves", OK: true, Detail: "198.51.100.23"})
	}
	f.answers[step] = ans
	all := map[string]any{}
	for k, v := range f.answers {
		all[k] = v
	}
	f.wizard["answers"] = all
	// "step" is the last step done with Next (check false): the UI resumes after it, and the
	// setup counts as finished once it is the flow's final step.
	if !check {
		f.wizard["step"] = step
	}
	ok := true
	for _, c := range checks {
		if !c.OK && c.State != "wait" && c.State != "warn" {
			ok = false
		}
	}
	writeJSON(w, 200, map[string]any{"ok": ok, "checks": checks, "data": data})
}

func safeIP(s string) string {
	if _, err := netip.ParseAddr(s); err != nil {
		return "0.0.0.0"
	}
	return s
}

var startLabels = [][2]string{
	{"pg_init", "Database folder created and started on 127.0.0.1:54399"}, {"db", "Database \"nakama\" created"}, {"migrate", "Database prepared for Nakama"},
	{"nakama", "Nakama running; healthcheck answers"}, {"caddy", "Caddy running; a local secure request works"},
	{"internet", "The internet reached this computer (certificate obtained)"}, {"relay", "UDP relay listening"}, {"hairpin", "Players on your own network can reach it"},
}

func (f *Fake) startChecks() []Check {
	out := []Check{}
	done, _ := f.wizard["start_done"].(int)
	for i, l := range startLabels {
		c := Check{ID: l[0], Label: l[1], State: "wait"}
		if i < done {
			c.State, c.OK = "ok", true
		}
		if l[0] == "hairpin" && i < done {
			c.State, c.OK, c.Detail = "warn", false, "Your router doesn't loop the public address back."
		}
		out = append(out, c)
	}
	return out
}

func (f *Fake) runStart() {
	for i := range startLabels {
		time.Sleep(300 * time.Millisecond)
		f.mu.Lock()
		f.wizard["start_done"] = i + 1
		c := f.startChecks()[i]
		f.mu.Unlock()
		f.broadcast("check", map[string]any{"type": "check", "server": "", "check": c})
	}
}

// sse is one encoded server-sent event.
type sse struct {
	typ  string
	data []byte
}

// broadcast sends an event to every open stream. Event shapes (the contract):
//   - "check": {"type":"check","server":id,"check":Check} (start checklist lines)
//   - "progress": {"type":"progress","program":name,"done":n,"total":n} (downloads)
//   - "log", "status", "job": supervisor.Event
func (f *Fake) broadcast(typ string, v any) {
	b, _ := json.Marshal(v)
	f.mu.Lock()
	defer f.mu.Unlock()
	for ch := range f.subs {
		select {
		case ch <- sse{typ, b}:
		default:
		}
	}
}

func (f *Fake) events(w http.ResponseWriter, r *http.Request) {
	fl, ok := w.(http.Flusher)
	if !ok {
		apiError(w, 500, "no streaming", "")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	ch := make(chan sse, 64)
	f.mu.Lock()
	f.subs[ch] = true
	f.mu.Unlock()
	defer func() {
		f.mu.Lock()
		delete(f.subs, ch)
		f.mu.Unlock()
	}()
	_, _ = fmt.Fprint(w, ": hello\n\n")
	fl.Flush()
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	n := 0
	for {
		select {
		case <-r.Context().Done():
			return
		case ev := <-ch:
			_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", ev.typ, ev.data)
			fl.Flush()
		case <-tick.C:
			n++
			ev := supervisor.Event{Type: supervisor.EventLog, Time: time.Now(), Server: "mygame-us-west", Component: "nakama", Line: fmt.Sprintf("%s nakama: live line %d", time.Now().UTC().Format(time.RFC3339), n)}
			b, _ := json.Marshal(ev)
			_, _ = fmt.Fprintf(w, "event: log\ndata: %s\n\n", b)
			fl.Flush()
		}
	}
}

func (f *Fake) fakeProgress(name string) {
	for i := int64(1); i <= 4; i++ {
		f.broadcast("progress", map[string]any{"type": "progress", "program": name, "done": i * 6e6, "total": int64(24e6)})
		time.Sleep(150 * time.Millisecond)
	}
}

func (f *Fake) fsList(w http.ResponseWriter, p string) {
	if p == "" {
		p = "/home/example"
	}
	parent := filepath.Dir(p)
	writeJSON(w, 200, map[string]any{"path": p, "parent": parent, "sep": "/", "dirs": []string{"Games", "Documents", "ikemen-host-data", "My Game"}})
}

func (f *Fake) programs(flow string) map[string]any {
	inst := func(n string) bool { v, _ := f.host["installed_"+n].(bool); return v || len(f.servers) > 0 }
	rows := []map[string]any{
		{"name": "nakama", "label": "Nakama", "version": "3.41.0", "size": 24001480, "url": "github.com/heroiclabs/nakama/releases (v3.41.0, linux-amd64)", "license": "Apache-2.0", "installed": inst("nakama"), "installed_version": "3.41.0", "fixed_version": flow == "join"},
		{"name": "postgresql", "label": "PostgreSQL", "version": "17.12.0", "size": 14966948, "url": "repo1.maven.org (zonky embedded-postgres-binaries 17.12.0)", "license": "PostgreSQL", "installed": inst("postgresql"), "installed_version": "17.12.0"},
		{"name": "caddy", "label": "Caddy", "version": "2.11.9", "size": 18020988, "url": "github.com/caddyserver/caddy/releases (v2.11.9)", "license": "Apache-2.0", "installed": inst("caddy"), "installed_version": "2.11.8", "update": len(f.servers) > 0},
	}
	return map[string]any{"programs": rows}
}

func (f *Fake) setInstalled(n string) { f.host["installed_"+n] = true }

func (f *Fake) serverAction(w http.ResponseWriter, r *http.Request, id, act string) {
	var s *Server
	for _, x := range f.servers {
		if x.ID == id {
			s = x
		}
	}
	if s == nil {
		apiError(w, 404, "no such server", id)
		return
	}
	switch act {
	case "start", "restart":
		for k := range s.Status.Components {
			s.Status.Components[k] = "running"
		}
		s.Status.Started = f.now()
	case "stop":
		for k := range s.Status.Components {
			s.Status.Components[k] = "stopped"
		}
	case "logs":
		c := r.URL.Query().Get("component")
		writeJSON(w, 200, map[string]any{"lines": f.logs[c]})
		return
	case "settings":
		writeJSON(w, 200, map[string]any{"ranking": s.Ranking, "ranked_rules": s.RankedRules})
		return
	case "pending":
		writeJSON(w, 200, regional.PendingInfo{Digest: s.PendingSettings, Changed: []string{"modules", "ranking"}, Review: sampleReview()})
		return
	case "console-password":
		writeJSON(w, 200, map[string]any{"password": "example-console-password"})
		return
	case "backup":
		writeJSON(w, 200, map[string]any{"path": filepath.Join("backups", id+"-2026-12-01.zip")})
		return
	case "check":
		writeJSON(w, 200, map[string]any{"checks": []Check{{ID: "local", Label: "Local secure request works", OK: true, State: "ok"}, {ID: "hairpin", Label: "Players on your own network can reach it", State: "warn", Detail: "no NAT loopback on this router"}}})
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func sampleReview() *regional.ModulesReview {
	return &regional.ModulesReview{Changed: []string{"ikemen_ranking.lua"}, Added: []string{"custom_events.lua"},
		Flags: []regional.ModuleFlag{{File: "custom_events.lua", Line: 12, Pattern: "nk.http_request", Text: `local r = nk.http_request("https://example.org/hook", "POST", {}, body)`}}}
}

func (f *Fake) ports() map[string]any {
	lan := netcheck.LANAddress{Interface: "eth0", IP: netip.MustParseAddr("192.0.2.10"), Prefix: netip.MustParsePrefix("192.0.2.0/24"), MAC: "02:00:00:00:00:01", Gateway: netip.MustParseAddr("192.0.2.1")}
	return map[string]any{
		"lan": []netcheck.LANAddress{lan}, "gateway": "192.0.2.1", "router_url": netcheck.RouterAdminURL(lan.Gateway),
		"forwards":    netcheck.Forwards(lan.IP, 8443, 443, 17360),
		"dhcp_text":   netcheck.DHCPReservationText(lan.IP, lan.MAC),
		"brand_hints": netcheck.BrandHints,
		"firewall": firewall.Report{OS: "linux", Firewall: "ufw", Enabled: "yes", Findings: []firewall.Finding{{ID: "ufw", Severity: "warn", Text: "ufw is on: allow the server's ports."}},
			Commands: []string{"sudo ufw allow 8443/tcp", "sudo ufw allow 17360/udp"}},
		"wan":        netcheck.WANReport{State: netcheck.WANOK, RouterWAN: "198.51.100.23", Source: "upnp"},
		"caddy_port": 8443, "relay": map[string]any{"enabled": true, "port": 17360},
	}
}

func (f *Fake) newInvite(w http.ResponseWriter, b map[string]any) {
	now := f.now()
	days, _ := b["days"].(float64)
	if days < 1 || days > 60 {
		apiError(w, 400, "The validity must be 1 to 60 days", "")
		return
	}
	rec := creator.InviteRecord{InviteID: fmt.Sprintf("inv_%016x", now.UnixNano()), ServerID: str(b, "server"), Note: str(b, "note"),
		Region: hostproto.InviteRegion{ID: str(b, "region"), Label: str(b, "label"), Locked: b["lock_region"] == true}, IssuedAt: now, ExpiresAt: now.Add(time.Duration(days) * 24 * time.Hour), Status: "open"}
	f.invites = append(f.invites, rec)
	writeJSON(w, 200, map[string]any{"code": "IKH1-INV-" + strings.Repeat("eJyNVMtu2zAQ_BWC5xQgRUoU", 40), "invite": rec, "fingerprint": "K7QX-M2PA-9DFE-WJ3R", "filename": "mygame-" + rec.Region.ID + ".ikinvite"})
}

func (f *Fake) approvalReport(code string) creator.ApprovalReport {
	rep := &hostproto.Reply{V: 1, InviteID: "inv_77aa01b2c3d4e5f6", Operator: "Official Admin", AppVersion: "1.0.0", PublishConsent: true,
		Server: hostproto.ReplyServer{ID: "mygame-eu", Name: "My Game Online (Europe)", Region: "eu", RegionLabel: "Europe", Host: "mygame-eu.example.com", Port: 8443, SSL: true, ServerKey: "4f1e8c2a9b7d3e6f0a1c5b8d"}}
	inv := f.invites[len(f.invites)-1]
	r := creator.ApprovalReport{Reply: rep, Invite: &inv, RTT: 87 * time.Millisecond, NameReserved: true, NameOnly: true,
		Info: &hostproto.ServerInfo{V: 1, ServerID: "mygame-eu", Host: "mygame-eu.example.com", Game: "mygame", Build: "MyGameOnline1", Region: "eu", NakamaVersion: "3.41.0", ListSeq: f.seq, SignedAt: f.now().Add(-5 * time.Minute)},
		Lines: []creator.CheckLine{
			{ID: "decode", Label: "The reply code is valid and signed by its host", State: creator.CheckOK},
			{ID: "invite", Label: "It answers your open invite (club in Europe)", State: creator.CheckOK},
			{ID: "names", Label: "The operator name uses a reserved word (\"official\")", State: creator.CheckFail, Detail: "Allow it, or ask the host to choose another name."},
			{ID: "port", Label: "Unusual port 8443", State: creator.CheckWarn, Detail: "Their provider may block port 443."},
			{ID: "health", Label: "Their server answers over HTTPS with a trusted certificate", State: creator.CheckOK},
			{ID: "info", Label: "Its info.json matches your settings (reported by the host)", State: creator.CheckOK},
			{ID: "key", Label: "The server key is correct", State: creator.CheckOK},
		}}
	if strings.TrimSpace(code) == "" {
		r = creator.ApprovalReport{Lines: []creator.CheckLine{{ID: "decode", Label: "The reply code could not be read", State: creator.CheckFail, Detail: "Paste the whole code, starting with IKH1-REP-."}}}
	}
	return r
}

func (f *Fake) hostAction(w http.ResponseWriter, id, act string) {
	for i := range f.hosts {
		if f.hosts[i].Entry.ID != id {
			continue
		}
		switch act {
		case "pause":
			f.hosts[i].Entry.Status = "paused"
		case "resume":
			f.hosts[i].Entry.Status = "active"
		case "remove":
			f.hosts = append(f.hosts[:i], f.hosts[i+1:]...)
		}
		f.seq++
		writeJSON(w, 200, map[string]any{"ok": true, "seq": f.seq})
		return
	}
	apiError(w, 404, "no such host", id)
}

func inviteSummary(now time.Time) regional.InviteSummary {
	settings := json.RawMessage(`{"v":1,"game":"mygame","build":"MyGameOnline1","title":"My Game Online","creator_name":"Example Creator","nakama_version":"3.41.0"}`)
	return regional.InviteSummary{
		Invite: hostproto.Invite{V: 1, InviteID: "inv_77aa01b2c3d4e5f6", IssuedAt: now.Add(-time.Hour), ExpiresAt: now.Add(13 * 24 * time.Hour), CreatorName: "Example Creator",
			Region: hostproto.InviteRegion{ID: "sa", Label: "South America", Locked: true}, Settings: settings},
		Settings: hostproto.GameSettings{V: 1, Game: "mygame", Build: "MyGameOnline1", Title: "My Game Online", CreatorName: "Example Creator", NakamaVersion: "3.41.0",
			RankedRules: json.RawMessage(`{"default":{"best_of":3,"rounds":2,"time":99}}`)},
		Fingerprint:  "K7QX-M2PA-9DFE-WJ3R",
		Official:     false,
		Review:       sampleReview(),
		RankingLines: []string{"preset: Elo with the upset rule", "levels: Power level, 9001 to 1000000000", "titles: Champion (top 10, 100 wins)"},
	}
}

func (f *Fake) joinSetup(w http.ResponseWriter, b map[string]any) {
	a, _ := b["answers"].(map[string]any)
	if a == nil || str(a, "server_id") == "" {
		apiError(w, 400, "missing answers", "")
		return
	}
	f.servers = append(f.servers, &Server{ID: str(a, "server_id"), Role: "regional", Enabled: true, Title: "My Game Online", Game: "mygame", Region: str(a, "region"), RegionLabel: str(a, "region_label"),
		Operator: str(a, "operator"), PublicHost: str(a, "public_host"), PublicPort: 443, Ports: map[string]int{"nakama_api": 17350, "nakama_console": 17351},
		CreatorLink: map[string]any{"creator_name": "Example Creator", "fingerprint": "K7QX-M2PA-9DFE-WJ3R"}, Status: Status{Components: map[string]string{"postgres": "stopped", "nakama": "stopped", "caddy": "stopped"}}, Mirror: &MirrorState{}})
	writeJSON(w, 200, map[string]any{"ok": true, "server": str(a, "server_id")})
}

func gameReport(dir string) map[string]any {
	items := map[string]bool{"onlinematch": true, "onlineranked": true, "onlinelobby": true, "onlinerankings": false, "onlineserver": false}
	return map[string]any{
		"dir": dir, "engine_binaries": []string{"Ikemen_GO.exe", "Ikemen_GO_Linux"}, "fork_engine": true, "motif": "data/system.def",
		"menu_items": items, "has_menu_network": true, "problems": []string{},
		"servers_json": hostproto.ClientProfilesFile{Version: 1, Default: "mygame-us-west"},
	}
}

func (f *Fake) keyRoot(w http.ResponseWriter, b map[string]any) {
	if len(str(b, "passphrase")) < 12 {
		apiError(w, 400, "The passphrase needs at least 12 characters", "")
		return
	}
	d := creator.DelegationInfo{Key: "ed25519:pub", IssuedAt: f.now(), ExpiresAt: f.now().Add(120 * 24 * time.Hour)}
	f.keys = map[string]any{"has_root": b["keep_on_disk"] != false, "fingerprint": "K7QX-M2PA-9DFE-WJ3R", "recovery": str(b, "recovery_passphrase") != "", "delegation": d}
	out := map[string]any{"fingerprint": "K7QX-M2PA-9DFE-WJ3R", "root_file": fileOf("root.ikkey"), "delegation": d}
	if str(b, "recovery_passphrase") != "" {
		out["recovery_file"] = fileOf("mygame-recovery.ikkey")
	}
	writeJSON(w, 200, out)
}

// Handler serves the fake API under /api/ and ui files from uiHandler for everything else.
func Handler(f *Fake, uiHandler http.Handler) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/api/", f)
	mux.Handle("/", uiHandler)
	return mux
}

// Endpoints lists the routes the fake answers ("METHOD path"), for the contract report.
func Endpoints() []string {
	e := []string{
		"GET /api/state", "GET /api/events", "POST /api/wizard/{step}", "GET /api/fs/list", "GET /api/programs",
		"POST /api/programs/install", "POST /api/programs/use", "POST /api/servers/{id}/start|stop|restart|backup|console-password|check",
		"GET /api/servers/{id}/logs", "GET /api/servers/{id}/settings", "GET /api/servers/{id}/pending", "GET /api/ranking/describe",
		"POST /api/ranking/check", "POST /api/ranking/save", "POST /api/ranked-reset", "GET /api/ports", "POST /api/ports/upnp",
		"POST /api/invites", "GET /api/invites", "DELETE /api/invites/{id}", "POST /api/approve/check", "POST /api/approve/accept",
		"GET /api/hosts", "POST /api/hosts/{id}/pause|resume|remove", "POST /api/publish", "POST /api/join/parse", "POST /api/join/setup",
		"GET /api/join/reply", "POST /api/join/replace-creator", "POST /api/game/inspect|write-profile|write-local-profile|add-menu-items|install-engine|zip",
		"POST /api/key/root", "POST /api/key/delegate", "POST /api/key/revoke-publishing", "POST /api/key/import", "POST /api/key/recover",
		"POST /api/settings/apply-pending", "POST /api/autostart", "POST /api/settings", "POST /api/update-check", "POST /api/logout",
	}
	sort.Strings(e)
	return e
}
