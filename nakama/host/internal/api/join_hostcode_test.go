package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/creator"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/creator/creatortest"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/inbox"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/probe/probetest"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/regional"
	"github.com/ikemen-engine/Ikemen-GO/nakama/hostproto"
)

// hostCodeWorld is a creator with a host code and its join service behind its test site, and a
// host's API with the creator's game folder.
type hostCodeWorld struct {
	*testEnv
	c    *creatortest.Creator
	v    *creatortest.Volunteer
	rec  creator.HostCodeRecord
	game string
	join http.Handler
}

func newHostCodeWorld(t *testing.T) *hostCodeWorld {
	t.Helper()
	t.Setenv("IKEMEN_HOST_TEST", "1")
	env := probetest.New(t)
	oldHTTP, oldEmb := regional.HTTPClient, regional.EmbeddedModules
	regional.HTTPClient = env.Client
	regional.EmbeddedModules = os.DirFS(creatortest.ModulesDir())
	t.Cleanup(func() { regional.HTTPClient, regional.EmbeddedModules = oldHTTP, oldEmb })

	w := &hostCodeWorld{}
	w.c = creatortest.NewCreator(t, env, "creator.ikemen.test")
	var err error
	w.rec, err = creator.NewHostCode(w.c.St, creator.HostCodeOptions{Regions: []hostproto.InviteRegion{
		{ID: "sa", Label: "South America"}, {ID: "us-east", Label: "US East"}}})
	if err != nil {
		t.Fatal(err)
	}
	w.join = inbox.NewHandler(w.c.St, inbox.Options{Logf: t.Logf})
	w.c.Host.SetOverride(inbox.PathInvite, w.join.ServeHTTP)
	w.c.Host.SetOverride(inbox.PathReq, w.join.ServeHTTP)

	d, err := creator.Directory(w.c.St)
	if err != nil {
		t.Fatal(err)
	}
	w.game = filepath.Join(t.TempDir(), "game")
	os.MkdirAll(filepath.Join(w.game, "data", "online"), 0o755)
	b, _ := json.Marshal(hostproto.ClientProfilesFile{Version: 1, Default: "demo-main", Servers: []hostproto.ClientProfile{}, Directory: &d})
	os.WriteFile(filepath.Join(w.game, "data", "online", "servers.json"), b, 0o644)

	w.v = creatortest.NewVolunteer(t, env, "volunteer.ikemen.test")
	e := &testEnv{t: t, st: w.v.St, sup: &fakeSup{startErr: errors.New("not started in tests")}, os: &fakeOS{}}
	e.srv = New(Config{Store: w.v.St, Sup: e.sup, Live: true, Version: "test", OS: e.os.os(w.v.St.Root), SafeClient: env.Client})
	e.h = e.srv.LocalHandler()
	w.testEnv = e
	return w
}

// followStatus puts the request's status path behind the creator's site (the id is the
// host's; the dashboard never shows it).
func (w *hostCodeWorld) followStatus(t *testing.T, id string) {
	t.Helper()
	b, _ := os.ReadFile(w.v.St.Path("servers", id, "join.json"))
	var j struct {
		RequestID string `json:"request_id"`
	}
	json.Unmarshal(b, &j)
	if j.RequestID == "" {
		t.Fatalf("no request id: %s", b)
	}
	w.c.Host.SetOverride(inbox.PathStatus+j.RequestID, w.join.ServeHTTP)
}

func failed(r StepResult, id string) bool {
	return slices.ContainsFunc(r.Checks, func(c Check) bool { return c.ID == id && !c.OK })
}

// TestHostCodeJoinWizard runs "Host for a game" through the wizard API: game folder + host
// code, the server limited to the code's regions, Send my request (a failure offers the reply
// code), and the dashboard state for a declined request with its reason.
func TestHostCodeJoinWizard(t *testing.T) {
	w := newHostCodeWorld(t)
	typed := strings.ToLower(w.rec.Code)

	// The parse route, as the invite page's Check this code.
	if code, m := w.do("POST", "/api/join/parse", map[string]any{"game_folder": w.game, "host_code": typed}); code != 200 || m["host_code"] == nil {
		t.Fatalf("parse: %d %v", code, m)
	}
	if code, m := w.do("POST", "/api/join/parse", map[string]any{"game_folder": t.TempDir(), "host_code": typed}); code != 400 || m["error"] != "game_folder" {
		t.Fatalf("parse without servers.json: %d %v", code, m)
	}

	// An invite-code setup started first is dropped when the host code mode starts.
	w.step("invite", map[string]any{"flow": "join", "join_mode": "", "invite": "IKH1-INV-x", "fingerprint": "AAAA-BBBB-CCCC"})
	r := w.step("invite", map[string]any{"flow": "join", "join_mode": "host_code", "game_folder": w.game, "host_code": typed})
	mustOK(t, "invite", r)
	ws, _ := w.srv.loadWizard()
	if ws.Answers.FingerprintPrefix != "" || !strings.HasPrefix(ws.Answers.Invite, "IKH1-INV-") || ws.Join == nil || ws.Join.HostCode == nil ||
		ws.Join.HostCode.CodeID != w.rec.ID || len(ws.Join.HostCode.Regions) != 2 {
		t.Fatalf("wizard %+v %+v", ws.Answers, ws.Join)
	}

	// Your server: only the code's regions.
	srv := map[string]any{"region": "eu", "region_label": "", "server_id": "demo-sa", "server_name": "Demo SA", "operator": "Volunteer"}
	if r := w.step("server", srv); r.OK || !failed(r, "region") {
		t.Fatalf("eu accepted: %+v", r.Checks)
	}
	srv["region"] = "sa"
	mustOK(t, "server", w.step("server", srv))
	if ws, _ = w.srv.loadWizard(); ws.Answers.RegionLabel != "South America" {
		t.Fatalf("label %q", ws.Answers.RegionLabel)
	}

	// Start: the server is set up from the host code (the fake start then fails).
	w.step("start", map[string]any{"public": map[string]any{"kind": "test", "host": w.v.Host.Name, "port": w.v.Host.Port}})
	ws, _ = w.srv.loadWizard()
	if ws.ServerID != "demo-sa" {
		t.Fatalf("server %q", ws.ServerID)
	}
	cfg, err := w.st.LoadServer("demo-sa")
	if err != nil || cfg.Creator == nil || cfg.Creator.InviteID != w.rec.ID || cfg.Region != "sa" {
		t.Fatalf("config %+v %v", cfg, err)
	}
	w.v.Serve(t, "demo-sa")

	// Send my request: consent first; a failure offers the reply code.
	if r := w.step("reply", map[string]any{}); r.OK || !failed(r, "consent") {
		t.Fatalf("no consent: %+v", r.Checks)
	}
	w.c.Host.SetOverride(inbox.PathReq, func(rw http.ResponseWriter, _ *http.Request) {
		rw.Header().Set("Content-Type", "application/json")
		rw.WriteHeader(http.StatusServiceUnavailable)
		rw.Write([]byte(`{"error":"The creator's server is busy. Please try again in a minute."}`))
	})
	r = w.step("reply", map[string]any{"publish_consent": true})
	if r.OK || !failed(r, "request") || !strings.Contains(r.Checks[0].Detail, "busy") {
		t.Fatalf("failed send: %+v", r.Checks)
	}
	if d, _ := r.Data.(map[string]any); d == nil || d["send_failed"] != true {
		t.Fatalf("data %+v", r.Data)
	}
	if code, m := w.do("GET", "/api/join/reply?server=demo-sa", nil); code != 200 || !strings.HasPrefix(m["code"].(string), "IKH1-REP-") {
		t.Fatalf("the reply code fallback: %d %v", code, m)
	}
	w.c.Host.SetOverride(inbox.PathReq, w.join.ServeHTTP)
	r = w.step("reply", map[string]any{"publish_consent": true})
	mustOK(t, "reply", r)
	w.followStatus(t, "demo-sa")

	state := func() map[string]any {
		t.Helper()
		_, m := w.do("GET", "/api/state", nil)
		for _, s := range m["servers"].([]any) {
			sv := s.(map[string]any)
			if sv["config"].(map[string]any)["id"] == "demo-sa" {
				req, _ := sv["request"].(map[string]any)
				return req
			}
		}
		t.Fatal("no server in the state")
		return nil
	}
	if req := state(); req == nil || req["status"] != "pending" || req["sent"] != true || req["request_id"] != nil {
		t.Fatalf("state request %v", req)
	}

	// The creator declines; the host sees it with the reason.
	reqs, _ := creator.ListRequests(w.c.St)
	if len(reqs) != 1 {
		t.Fatalf("requests %+v", reqs)
	}
	if err := creator.DeclineRequest(w.c.St, reqs[0].RequestID, "Please use the newest build."); err != nil {
		t.Fatal(err)
	}
	if code, m := w.do("GET", "/api/join/request?server=demo-sa&check=1", nil); code != 200 || m["status"] != "declined" || m["reason"] != "Please use the newest build." {
		t.Fatalf("request check: %d %v", code, m)
	}
	if req := state(); req["status"] != "declined" || req["reason"] != "Please use the newest build." {
		t.Fatalf("state %v", req)
	}

	// Sending again from the dashboard.
	if code, m := w.do("POST", "/api/join/send", map[string]any{"server": "demo-sa"}); code != 200 || m["status"] != "pending" {
		t.Fatalf("send again: %d %v", code, m)
	}
}

// An invite-code server has no request to send.
func TestJoinSendNeedsHostCode(t *testing.T) {
	j := newJoinedEnv(t)
	if code, m := j.do("POST", "/api/join/send", map[string]any{"server": j.id, "consent": true}); code != http.StatusConflict {
		t.Fatalf("%d %v", code, m)
	}
	if code, _ := j.do("GET", "/api/join/request?server="+j.id, nil); code != http.StatusConflict {
		t.Fatalf("request: %d", code)
	}
}
