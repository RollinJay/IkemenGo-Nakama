package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/creator"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/creator/creatortest"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/probe/probetest"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/regional"
	"github.com/ikemen-engine/Ikemen-GO/nakama/hostproto"
)

// joinedEnv is a volunteer's API with a regional server set up from a test creator's invite.
type joinedEnv struct {
	*testEnv
	id     string
	invite string
	ws     *WizardState
}

func newJoinedEnv(t *testing.T) *joinedEnv {
	t.Helper()
	env := probetest.New(t)
	oldHTTP, oldEmb := regional.HTTPClient, regional.EmbeddedModules
	regional.HTTPClient = env.Client
	regional.EmbeddedModules = os.DirFS(creatortest.ModulesDir())
	t.Cleanup(func() { regional.HTTPClient, regional.EmbeddedModules = oldHTTP, oldEmb })

	c := creatortest.NewCreator(t, env, "creator.ikemen.test")
	code, _, err := creator.NewInvite(c.St, c.ID, hostproto.InviteRegion{ID: "eu", Label: "Europe"}, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	v := creatortest.NewVolunteer(t, env, "volunteer.ikemen.test")
	cfg, err := regional.SetupFromInvite(context.Background(), v.St, code, c.Fingerprint(t), regional.JoinAnswers{
		Operator: "Volunteer", PublicHost: v.Host.Name, PublicPort: v.Host.Port})
	if err != nil {
		t.Fatal(err)
	}
	// The fake start fails, so no test goes on to the checklist (which dials local ports).
	e := &testEnv{t: t, st: v.St, sup: &fakeSup{startErr: errors.New("not started in tests")}, os: &fakeOS{}}
	e.srv = New(Config{Store: v.St, Sup: e.sup, Live: true, Version: "test", OS: e.os.os(v.St.Root),
		SafeClient: func() *http.Client { return &http.Client{Transport: failing{}} }})
	e.h = e.srv.LocalHandler()
	ws := &WizardState{Flow: "join", ServerID: cfg.ID, Join: &JoinNote{RegionID: "eu"},
		Answers: Answers{Invite: code, ServerID: cfg.ID, Region: "eu", RegionLabel: "Europe", Operator: "Volunteer",
			ServerName: "", Public: PublicAnswers{Host: v.Host.Name, Port: v.Host.Port}}}
	return &joinedEnv{testEnv: e, id: cfg.ID, invite: code, ws: ws}
}

func (j *joinedEnv) serverName(t *testing.T) string {
	t.Helper()
	if err := regional.SetPublishConsent(j.st, j.id, true); err != nil {
		t.Fatal(err)
	}
	code, err := regional.Reply(j.st, j.id)
	if err != nil {
		t.Fatalf("reply: %v", err)
	}
	env, err := hostproto.DecodeCode(code)
	if err != nil {
		t.Fatal(err)
	}
	b, err := env.PayloadBytes()
	if err != nil {
		t.Fatal(err)
	}
	var r hostproto.Reply
	if err := json.Unmarshal(b, &r); err != nil {
		t.Fatal(err)
	}
	return r.Server.Name
}

// F1: pressing Start again after changing the answers saves them, and a running server is
// stopped first when its public address changed (the start that follows serves it).
func TestJoinStartRerunSavesChangedAnswers(t *testing.T) {
	j := newJoinedEnv(t)
	a := &j.ws.Answers
	a.ServerName, a.Operator, a.RegionLabel = "Fight Club EU", "Someone Else", "Western Europe"
	r, err := j.srv.stepJoinStart(context.Background(), j.ws, Secrets{})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(r.Checks, func(c Check) bool { return c.ID == "setup" && c.OK }) {
		t.Fatalf("checks %+v", r.Checks)
	}
	cfg, _ := j.st.LoadServer(j.id)
	if cfg.Operator != "Someone Else" || cfg.RegionLabel != "Western Europe" {
		t.Fatalf("names not saved: %+v", cfg)
	}
	if name := j.serverName(t); name != "Fight Club EU" {
		t.Fatalf("reply name %q", name)
	}
	if slices.Contains(j.sup.calls, "stop "+j.id) {
		t.Fatalf("stopped although the address did not change: %v", j.sup.calls)
	}

	// A new public address: saved, and the server is stopped before it starts again.
	j.sup.calls = nil
	a.Public.Host = "eu.volunteer.ikemen.test"
	if _, err := j.srv.stepJoinStart(context.Background(), j.ws, Secrets{}); err != nil {
		t.Fatal(err)
	}
	if cfg, _ = j.st.LoadServer(j.id); cfg.PublicHost != "eu.volunteer.ikemen.test" {
		t.Fatalf("host not saved: %s", cfg.PublicHost)
	}
	stop, start := slices.Index(j.sup.calls, "stop "+j.id), slices.Index(j.sup.calls, "start "+j.id)
	if stop < 0 || start < stop {
		t.Fatalf("calls %v", j.sup.calls)
	}

	// The server id cannot change once set up.
	a.ServerID = "another-id"
	r, _ = j.srv.stepJoinStart(context.Background(), j.ws, Secrets{})
	if r.OK || !slices.ContainsFunc(r.Checks, func(c Check) bool { return c.ID == "server_id" && !c.OK }) {
		t.Fatalf("id change: %+v", r.Checks)
	}
}

// F6: a repeated setup from the same invite checks the new values before saving anything.
func TestJoinSetupAgainValidates(t *testing.T) {
	j := newJoinedEnv(t)
	before, _ := j.st.LoadServer(j.id)
	beforeName := j.serverName(t)
	bad := []map[string]any{
		{"server_name": strings.Repeat("x", 65)},
		{"server_name": "Fight\x1bClub"},
		{"operator": strings.Repeat("y", 33)},
		{"region_label": "Europe\n"},
		{"public_host": "not a host"},
	}
	for _, extra := range bad {
		body := map[string]any{"code": j.invite, "server_id": j.id, "operator": "Volunteer",
			"public_host": before.PublicHost, "public_port": before.PublicPort}
		for k, v := range extra {
			body[k] = v
		}
		code, m := j.do("POST", "/api/join/setup", body)
		if code != http.StatusBadRequest {
			t.Fatalf("%v: %d %v", extra, code, m)
		}
	}
	after, _ := j.st.LoadServer(j.id)
	if after.Operator != before.Operator || after.RegionLabel != before.RegionLabel || after.PublicHost != before.PublicHost {
		t.Fatalf("a refused setup saved something: %+v", after)
	}
	if name := j.serverName(t); name != beforeName {
		t.Fatalf("name changed to %q", name)
	}
	// Good values still go through.
	code, m := j.do("POST", "/api/join/setup", map[string]any{"code": j.invite, "server_id": j.id, "operator": "Volunteer",
		"server_name": "Fight Club EU", "public_host": before.PublicHost, "public_port": before.PublicPort})
	if code != http.StatusOK {
		t.Fatalf("%d %v", code, m)
	}
	if name := j.serverName(t); name != "Fight Club EU" {
		t.Fatalf("name %q", name)
	}
}

// SEC-2: apply-pending needs the digest of the reviewed update.
func TestApplyPendingNeedsTheReviewedDigest(t *testing.T) {
	j := newJoinedEnv(t)
	if code, m := j.do("POST", "/api/settings/apply-pending", map[string]any{"server": j.id}); code != http.StatusBadRequest {
		t.Fatalf("no digest: %d %v", code, m)
	}
	code, m := j.do("POST", "/api/settings/apply-pending", map[string]any{"server": j.id, "digest": "sha256:" + strings.Repeat("0", 64)})
	if code != http.StatusConflict || m["error"] != "pending_changed" {
		t.Fatalf("nothing pending: %d %v", code, m)
	}
}
