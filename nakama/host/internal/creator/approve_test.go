package creator_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/creator"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/creator/creatortest"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/probe"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/probe/probetest"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/publicinfo"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/regional"
	"github.com/ikemen-engine/Ikemen-GO/nakama/hostproto"
)

// approvalWorld is a creator with an open invite and a volunteer set up from it.
type approvalWorld struct {
	env    *probetest.Env
	c      *creatortest.Creator
	v      *creatortest.Volunteer
	id     string
	reply  string
	base   hostproto.Reply
	key    ed25519.PrivateKey
	prober probe.Prober
}

func newApprovalWorld(t *testing.T) *approvalWorld {
	t.Helper()
	env := probetest.New(t)
	setupRegional(t, env)
	w := &approvalWorld{env: env, prober: probe.NewProber(env.Client())}
	w.c = creatortest.NewCreator(t, env, "creator.ikemen.test")
	code, _, err := creator.NewInvite(w.c.St, w.c.ID, hostproto.InviteRegion{ID: "sa", Label: "South America"}, "first", 0)
	if err != nil {
		t.Fatal(err)
	}
	w.v = creatortest.NewVolunteer(t, env, "volunteer.ikemen.test")
	cfg, err := regional.SetupFromInvite(context.Background(), w.v.St, code, w.c.Fingerprint(t), regional.JoinAnswers{
		Operator: "Volunteer", PublicHost: w.v.Host.Name, PublicPort: w.v.Host.Port, PublishConsent: true})
	if err != nil {
		t.Fatal(err)
	}
	w.id = cfg.ID
	w.v.Serve(t, w.id)
	if w.reply, err = regional.Reply(w.v.St, w.id); err != nil {
		t.Fatal(err)
	}
	env2, _ := hostproto.DecodeCode(w.reply)
	p, _ := env2.PayloadBytes()
	json.Unmarshal(p, &w.base)
	w.key, _ = w.v.St.HostKey()
	return w
}

// craft re-signs the volunteer's reply after mut changed it.
func (w *approvalWorld) craft(t *testing.T, mut func(*hostproto.Reply)) string {
	t.Helper()
	r := w.base
	mut(&r)
	b, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	e, err := hostproto.Sign(hostproto.KindReply, b, w.key)
	if err != nil {
		t.Fatal(err)
	}
	code, err := hostproto.EncodeCode(e)
	if err != nil {
		t.Fatal(err)
	}
	return code
}

// signInfo serves an info.json signed by key at signedAt.
func (w *approvalWorld) signInfo(t *testing.T, key ed25519.PrivateKey, signedAt time.Time) []byte {
	t.Helper()
	info, err := publicinfo.BuildInfo(w.v.St, w.id, signedAt)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(info)
	e, err := hostproto.Sign(hostproto.KindServerInfo, b, key)
	if err != nil {
		t.Fatal(err)
	}
	return hostproto.MarshalEnvelope(e)
}

func lineState(rep creator.ApprovalReport, id string) string {
	for _, l := range rep.Lines {
		if l.ID == id {
			return l.State
		}
	}
	return ""
}

func editInvites(t *testing.T, w *approvalWorld, f func([]creator.InviteRecord)) func() {
	t.Helper()
	p := w.c.St.Path("creator", "invites.json")
	old, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	var recs []creator.InviteRecord
	json.Unmarshal(old, &recs)
	f(recs)
	b, _ := json.Marshal(recs)
	os.WriteFile(p, b, 0o600)
	return func() { os.WriteFile(p, old, 0o600) }
}

func TestCheckReplyFailures(t *testing.T) {
	w := newApprovalWorld(t)
	ctx := context.Background()
	_, otherKey, _ := ed25519.GenerateKey(rand.Reader)

	tests := []struct {
		name   string
		code   func(t *testing.T) string
		setup  func(t *testing.T) (undo func())
		failID string // the line that must fail
	}{
		{"expired invite", nil, func(t *testing.T) func() {
			return editInvites(t, w, func(r []creator.InviteRecord) { r[0].ExpiresAt = time.Now().Add(-time.Minute) })
		}, "invite"},
		{"revoked invite", nil, func(t *testing.T) func() {
			return editInvites(t, w, func(r []creator.InviteRecord) { r[0].Status = creator.InviteRevoked })
		}, "invite"},
		{"unknown invite", func(t *testing.T) string {
			return w.craft(t, func(r *hostproto.Reply) { r.InviteID = "inv_0000000000000000" })
		}, nil, "invite"},
		{"settings digest mismatch", func(t *testing.T) string {
			return w.craft(t, func(r *hostproto.Reply) { r.SettingsDigest = "sha256:" + strings.Repeat("0", 64) })
		}, nil, "settings"},
		{"region outside a locked invite", func(t *testing.T) string {
			return w.craft(t, func(r *hostproto.Reply) { r.Server.Region = "eu" })
		}, func(t *testing.T) func() {
			return editInvites(t, w, func(r []creator.InviteRecord) { r[0].Region.Locked = true })
		}, "invite_region"},
		{"other list", func(t *testing.T) string {
			return w.craft(t, func(r *hostproto.Reply) { r.ListID = "lst_ffffffffffffffff" })
		}, nil, "list_id"},
		{"wrong server key (401)", nil, func(t *testing.T) func() {
			w.v.Host.Key.Store("nottherightkey000")
			return func() { cfg, _ := w.v.St.LoadServer(w.id); w.v.Host.Key.Store(cfg.ServerKey) }
		}, "server_key"},
		{"stale signed_at", nil, func(t *testing.T) func() {
			b := w.signInfo(t, w.key, time.Now().Add(-3*time.Hour))
			w.v.Host.SetOverride("/.well-known/ikemen/info.json", func(rw http.ResponseWriter, _ *http.Request) { rw.Write(b) })
			return func() { w.v.Host.SetOverride("/.well-known/ikemen/info.json", nil) }
		}, "info_age"},
		{"info by another host key", nil, func(t *testing.T) func() {
			b := w.signInfo(t, otherKey, time.Now())
			w.v.Host.SetOverride("/.well-known/ikemen/info.json", func(rw http.ResponseWriter, _ *http.Request) { rw.Write(b) })
			return func() { w.v.Host.SetOverride("/.well-known/ikemen/info.json", nil) }
		}, "info"},
		{"host at a private address", nil, func(t *testing.T) func() {
			w.env.Point(w.v.Host.Name, "10.1.2.3")
			return func() { w.env.Point(w.v.Host.Name, "127.0.0.1") }
		}, "healthcheck"},
		{"redirect", nil, func(t *testing.T) func() {
			w.v.Host.SetOverride("/healthcheck", func(rw http.ResponseWriter, r *http.Request) {
				http.Redirect(rw, r, "https://elsewhere.ikemen.test/healthcheck", http.StatusFound)
			})
			return func() { w.v.Host.SetOverride("/healthcheck", nil) }
		}, "healthcheck"},
		{"port 22", func(t *testing.T) string {
			return w.craft(t, func(r *hostproto.Reply) { r.Server.Port = 22 })
		}, nil, "reply"},
		{"bidi character", func(t *testing.T) string {
			return w.craft(t, func(r *hostproto.Reply) { r.Operator = "Vol‮unteer" })
		}, nil, "reply"},
		{"no publish consent", func(t *testing.T) string {
			return w.craft(t, func(r *hostproto.Reply) { r.PublishConsent = false })
		}, nil, "reply"},
		{"signed by another key", func(t *testing.T) string {
			r := w.base
			r.HostKey = hostproto.FormatPublicKey(otherKey.Public().(ed25519.PublicKey))
			b, _ := json.Marshal(r)
			e, _ := hostproto.Sign(hostproto.KindReply, b, w.key)
			c, _ := hostproto.EncodeCode(e)
			return c
		}, nil, "reply"},
		{"not a reply", func(t *testing.T) string { return "IKH1-REP-garbage" }, nil, "decode"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			code := w.reply
			if tc.code != nil {
				code = tc.code(t)
			}
			if tc.setup != nil {
				defer tc.setup(t)()
			}
			before := w.v.Host.Requests.Load()
			// A fresh client per case: an idle connection from an earlier case would go to the
			// address checked when it was dialled, not to the one a case points the name at.
			w.prober = probe.NewProber(w.env.Client())
			rep, err := creator.CheckReply(ctx, w.c.St, code, w.prober)
			if err != nil {
				t.Fatal(err)
			}
			if rep.OK || lineState(rep, tc.failID) != creator.CheckFail {
				t.Fatalf("line %s not failed: %+v", tc.failID, rep.Lines)
			}
			if _, err := creator.AcceptReply(ctx, w.c.St, code, w.prober, true); err == nil {
				t.Fatal("accepted")
			}
			// A reply that does not answer an open invite never makes the creator's machine
			// contact the host.
			if tc.failID == "invite" || tc.failID == "reply" || tc.failID == "list_id" || tc.failID == "settings" || tc.failID == "decode" || tc.failID == "invite_region" {
				if w.v.Host.Requests.Load() != before {
					t.Fatal("the host was contacted for a reply that failed the local checks")
				}
			}
		})
	}

	// "Official" in the name: refused unless the creator allows the name.
	official := w.craft(t, func(r *hostproto.Reply) { r.Server.Name = "Official Demo Server" })
	rep, err := creator.CheckReply(ctx, w.c.St, official, w.prober)
	if err != nil || rep.OK || !rep.NameReserved || !rep.NameOnly {
		t.Fatalf("reserved name: %v %+v", err, rep)
	}
	creatorName := w.craft(t, func(r *hostproto.Reply) { r.Operator = "DemoMaker fan" })
	if rep, _ := creator.CheckReply(ctx, w.c.St, creatorName, w.prober); !rep.NameOnly {
		t.Fatalf("the creator's name: %+v", rep.Lines)
	}
	if _, err := creator.AcceptReply(ctx, w.c.St, official, w.prober, false); err == nil {
		t.Fatal("a reserved name was accepted without the override")
	}
	if _, err := creator.AcceptReply(ctx, w.c.St, official, w.prober, true); err != nil {
		t.Fatal(err)
	}

	// The used invite, and the same (host key, server id) through a new invite.
	if rep, _ := creator.CheckReply(ctx, w.c.St, w.reply, w.prober); rep.OK || lineState(rep, "invite") != creator.CheckFail {
		t.Fatalf("used invite: %+v", rep.Lines)
	}
	_, inv2, err := creator.NewInvite(w.c.St, w.c.ID, hostproto.InviteRegion{ID: "sa", Label: "South America"}, "second", 0)
	if err != nil {
		t.Fatal(err)
	}
	dup := w.craft(t, func(r *hostproto.Reply) { r.InviteID = inv2.InviteID })
	if rep, _ := creator.CheckReply(ctx, w.c.St, dup, w.prober); rep.OK || lineState(rep, "unique") != creator.CheckFail {
		t.Fatalf("duplicate pair: %+v", rep.Lines)
	}
	if err := creator.RevokeInvite(w.c.St, inv2.InviteID); err != nil {
		t.Fatal(err)
	}

	// The poll refuses a host re-pointed at a private address after it was listed.
	polls, err := creator.PollHosts(ctx, w.c.St, w.prober)
	if err != nil || len(polls) != 1 || !polls[0].Healthy || !polls[0].InfoOK {
		t.Fatalf("poll: %v %+v", err, polls)
	}
	w.env.Point(w.v.Host.Name, "192.168.0.9")
	w.prober = probe.NewProber(w.env.Client()) // the next poll dials again (10 minutes later)
	before := w.v.Host.Requests.Load()
	polls, err = creator.PollHosts(ctx, w.c.St, w.prober)
	if err != nil || polls[0].Healthy || !strings.Contains(polls[0].Problem, "not allowed") || w.v.Host.Requests.Load() != before {
		t.Fatalf("re-pointed host: %v %+v", err, polls)
	}
	hs, err := creator.HostsStatus(w.c.St)
	if err != nil || len(hs) != 2 || !hs[0].Own || hs[1].Poll == nil || hs[1].Poll.Healthy {
		t.Fatalf("hosts status: %v %+v", err, hs)
	}

	// Pause, resume, remove: each publishes.
	for _, s := range []string{creator.HostPaused, creator.HostActive, creator.HostRemoved} {
		seq := mustList(t, w.c.St).Seq
		if err := creator.SetHostStatus(w.c.St, w.id, s); err != nil {
			t.Fatal(err)
		}
		ls := mustList(t, w.c.St)
		if ls.Seq <= seq {
			t.Fatalf("%s did not publish", s)
		}
		_, l := readList(t, w.c.St.Path("public", w.c.ID, "servers.json"))
		switch s {
		case creator.HostRemoved:
			if len(l.Servers) != 1 || len(ls.Removed) != 1 {
				t.Fatalf("removed: %+v", l.Servers)
			}
		default:
			if l.Servers[1].Status != s {
				t.Fatalf("%s: %+v", s, l.Servers[1])
			}
		}
	}
	if err := creator.SetHostStatus(w.c.St, w.c.ID, creator.HostPaused); err == nil {
		t.Fatal("paused the creator's own server")
	}
}
