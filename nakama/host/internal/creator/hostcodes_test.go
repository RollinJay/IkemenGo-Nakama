package creator_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/creator"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/creator/creatortest"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/probe"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/probe/probetest"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/regional"
	"github.com/ikemen-engine/Ikemen-GO/nakama/hostproto"
)

// hostCodeWorld is a creator with a host code and a volunteer set up from the code's invite.
type hostCodeWorld struct {
	env    *probetest.Env
	c      *creatortest.Creator
	v      *creatortest.Volunteer
	rec    creator.HostCodeRecord
	id     string // the volunteer's server id
	reply  string
	base   hostproto.Reply
	prober probe.Prober
}

func newHostCodeWorld(t *testing.T, o creator.HostCodeOptions) *hostCodeWorld {
	t.Helper()
	env := probetest.New(t)
	setupRegional(t, env)
	w := &hostCodeWorld{env: env, prober: probe.NewProber(env.Client())}
	w.c = creatortest.NewCreator(t, env, "creator.ikemen.test")
	rec, err := creator.NewHostCode(w.c.St, o)
	if err != nil {
		t.Fatal(err)
	}
	w.rec = rec
	inv, _, err := creator.HostInvite(w.c.St, rec.Code)
	if err != nil {
		t.Fatal(err)
	}
	w.v = creatortest.NewVolunteer(t, env, "volunteer.ikemen.test")
	region, label := "sa", "South America"
	if len(o.Regions) > 0 {
		region, label = o.Regions[0].ID, o.Regions[0].Label
	}
	// The host side of the join flow is built elsewhere; the invite code a host code gives
	// opens with the creator's fingerprint like any other.
	cfg, err := regional.SetupFromInvite(context.Background(), w.v.St, inv, w.c.Fingerprint(t), regional.JoinAnswers{
		Region: region, RegionLabel: label, Operator: "Volunteer", PublicHost: w.v.Host.Name,
		PublicPort: w.v.Host.Port, PublishConsent: true})
	if err != nil {
		t.Fatal(err)
	}
	w.id = cfg.ID
	w.v.Serve(t, w.id)
	if w.reply, err = regional.Reply(w.v.St, w.id); err != nil {
		t.Fatal(err)
	}
	e, _ := hostproto.DecodeCode(w.reply)
	p, _ := e.PayloadBytes()
	json.Unmarshal(p, &w.base)
	return w
}

// other signs a reply from another host (a fresh key) after mut changed it.
func (w *hostCodeWorld) other(t *testing.T, mut func(*hostproto.Reply)) string {
	t.Helper()
	_, key, _ := ed25519.GenerateKey(rand.Reader)
	r := w.base
	r.HostKey = hostproto.FormatPublicKey(key.Public().(ed25519.PublicKey))
	if mut != nil {
		mut(&r)
	}
	b, _ := json.Marshal(r)
	e, err := hostproto.Sign(hostproto.KindReply, b, key)
	if err != nil {
		t.Fatal(err)
	}
	c, err := hostproto.EncodeCode(e)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func editHostCodes(t *testing.T, w *hostCodeWorld, f func([]creator.HostCodeRecord)) {
	t.Helper()
	p := w.c.St.Path("creator", "host-codes.json")
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	var recs []creator.HostCodeRecord
	json.Unmarshal(b, &recs)
	f(recs)
	b, _ = json.Marshal(recs)
	if err := os.WriteFile(p, b, 0o600); err != nil {
		t.Fatal(err)
	}
}

func editRequests(t *testing.T, w *hostCodeWorld, f func([]creator.HostRequest) []creator.HostRequest) {
	t.Helper()
	p := w.c.St.Path("creator", "host-requests.json")
	var reqs []creator.HostRequest
	if b, err := os.ReadFile(p); err == nil {
		json.Unmarshal(b, &reqs)
	}
	b, _ := json.Marshal(f(reqs))
	if err := os.WriteFile(p, b, 0o600); err != nil {
		t.Fatal(err)
	}
}

var requestIDRe = regexp.MustCompile(`^[0-9a-f]{32}$`)

func TestHostCodeLifecycle(t *testing.T) {
	w := newHostCodeWorld(t, creator.HostCodeOptions{Note: "for Toni"})
	ctx := context.Background()
	st := w.c.St

	// Defaults: 10 uses, 30 days, any region, the default server.
	if w.rec.MaxUses != 10 || w.rec.ServerID != w.c.ID || len(w.rec.Regions) != 0 ||
		w.rec.ExpiresAt.Sub(w.rec.IssuedAt) != 30*24*time.Hour || !strings.HasPrefix(w.rec.ID, "hc_") {
		t.Fatalf("record %+v", w.rec)
	}
	if n, err := hostproto.NormalizeHostCode(w.rec.Code); err != nil || n != w.rec.Code {
		t.Fatalf("code %q not canonical", w.rec.Code)
	}
	if runtime.GOOS != "windows" {
		fi, err := os.Stat(st.Path("creator", "host-codes.json"))
		if err != nil || fi.Mode().Perm() != 0o600 {
			t.Fatalf("host-codes.json: %v %v", fi.Mode(), err)
		}
	}

	// The invite: typed any way, the same cached invite; it opens against the creator's keys.
	typed := strings.ToLower(strings.ReplaceAll(strings.TrimPrefix(w.rec.Code, "HOST-"), "-", " "))
	inv1, rec, err := creator.HostInvite(st, typed)
	if err != nil || rec.ID != w.rec.ID {
		t.Fatalf("HostInvite(%q): %v", typed, err)
	}
	inv2, _, _ := creator.HostInvite(st, w.rec.Code)
	if inv1 != inv2 {
		t.Fatal("the invite is not cached")
	}
	e, _ := hostproto.DecodeCode(inv1)
	roots, recovery, _ := st.CreatorPublic()
	ls, _ := creator.LoadListState(st)
	inv, err := hostproto.OpenInviteTrusted(e, hostproto.TrustAnchors{Roots: roots, Recovery: recovery, ListID: ls.ListID}, hostproto.TrustState{}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if inv.InviteID != w.rec.ID || inv.Region != (hostproto.InviteRegion{}) || len(inv.Regions) != 0 || inv.ExpiresAt.After(w.rec.ExpiresAt) {
		t.Fatalf("invite %+v", inv)
	}
	p, _ := e.PayloadBytes()
	if strings.Contains(string(p), w.rec.Code) || strings.Contains(string(p), w.rec.Note) {
		t.Fatal("the invite carries the code or the private note")
	}

	// A request: pending, not using the code up; sending it again keeps its id.
	req, err := creator.AddRequest(st, w.rec.Code, w.reply, "198.51.100.7")
	if err != nil {
		t.Fatal(err)
	}
	if !requestIDRe.MatchString(req.RequestID) || req.Status != creator.RequestPending || req.ServerID != w.id ||
		req.Operator != "Volunteer" || req.Region != "sa" || req.Host != w.v.Host.Name {
		t.Fatalf("request %+v", req)
	}
	again, err := creator.AddRequest(st, w.rec.Code, w.reply, "203.0.113.9")
	if err != nil || again.RequestID != req.RequestID {
		t.Fatalf("resent: %+v %v", again, err)
	}
	l, _ := creator.ListRequests(st)
	if len(l) != 1 || l[0].IPHash != "" {
		t.Fatalf("requests %+v", l)
	}
	if n, _ := creator.PendingRequests(st); n != 1 {
		t.Fatalf("pending %d", n)
	}
	if codes, _ := creator.ListHostCodes(st); len(codes[0].UsedBy) != 0 || codes[0].Status != creator.HostCodeOpen {
		t.Fatalf("a request used the code: %+v", codes[0])
	}
	if s, _, err := creator.RequestStatus(st, req.RequestID); err != nil || s != creator.RequestPending {
		t.Fatalf("status %q %v", s, err)
	}

	// Check and accept: the same report as a reply code, then one use and approved.
	rep, err := creator.CheckReply(ctx, st, l[0].Reply, w.prober)
	if err != nil {
		t.Fatal(err)
	}
	if !rep.OK || rep.HostCode == nil || rep.HostCode.Code != "" || rep.Invite != nil {
		t.Fatalf("report %+v", rep)
	}
	if lineState(rep, "invite") != creator.CheckOK || lineState(rep, "settings") != creator.CheckOK {
		t.Fatalf("lines %+v", rep.Lines)
	}
	b, _ := json.Marshal(rep)
	if strings.Contains(string(b), w.rec.Code) {
		t.Fatal("the report holds the host code")
	}
	list, err := creator.AcceptReply(ctx, st, l[0].Reply, w.prober, false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(fmt.Sprint(list.Servers), w.id) {
		t.Fatalf("not listed: %+v", list.Servers)
	}
	if s, _, _ := creator.RequestStatus(st, req.RequestID); s != creator.RequestApproved {
		t.Fatalf("status %q", s)
	}
	codes, _ := creator.ListHostCodes(st)
	if len(codes[0].UsedBy) != 1 || codes[0].UsedBy[0] != w.id || codes[0].Status != creator.HostCodeOpen || codes[0].UsesLeft() != 9 {
		t.Fatalf("code after accept %+v", codes[0])
	}
	// Approved requests cannot be declined; the code still serves others.
	if err := creator.DeclineRequest(st, req.RequestID, "no"); err == nil {
		t.Fatal("declined an approved request")
	}

	// Decline: another host's request, with a reason the host sees (cleaned).
	r2, err := creator.AddRequest(st, w.rec.Code, w.other(t, func(r *hostproto.Reply) {
		r.Server.ID, r.Server.Host = "demo-sa2", "other.ikemen.test"
	}), "198.51.100.8")
	if err != nil {
		t.Fatal(err)
	}
	if err := creator.DeclineRequest(st, r2.RequestID, "Sorry,\n\tno  room‮ now"); err != nil {
		t.Fatal(err)
	}
	if s, why, _ := creator.RequestStatus(st, r2.RequestID); s != creator.RequestDeclined || why != "Sorry, no room now" {
		t.Fatalf("declined: %q %q", s, why)
	}
	if err := creator.DeclineRequest(st, r2.RequestID, strings.Repeat("x", 201)); err == nil {
		t.Fatal("a 201-character reason was accepted")
	}
	for _, id := range []string{"", "nope", strings.Repeat("0", 32), r2.RequestID[:31]} {
		if _, _, err := creator.RequestStatus(st, id); !errors.Is(err, creator.ErrNoRequest) {
			t.Errorf("status %q: %v", id, err)
		}
		if err := creator.DeclineRequest(st, id, ""); !errors.Is(err, creator.ErrNoRequest) {
			t.Errorf("decline %q: %v", id, err)
		}
	}

	// Cancel: the code then gives its reason; unknown and malformed codes are all the same.
	if err := creator.CancelHostCode(st, w.rec.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := creator.HostInvite(st, w.rec.Code); !errors.Is(err, creator.ErrHostCodeCancelled) {
		t.Fatalf("cancelled: %v", err)
	}
	if _, err := creator.AddRequest(st, w.rec.Code, w.reply, "198.51.100.7"); !errors.Is(err, creator.ErrHostCodeCancelled) {
		t.Fatalf("request with a cancelled code: %v", err)
	}
	for _, c := range []string{hostproto.NewHostCode(), "HOST-1234", "", "IKH1-INV-xyz"} {
		if _, _, err := creator.HostInvite(st, c); !errors.Is(err, creator.ErrNoHostCode) {
			t.Errorf("HostInvite(%q): %v", c, err)
		}
	}
	if err := creator.CancelHostCode(st, "hc_0000"); !errors.Is(err, creator.ErrNoHostCode) {
		t.Fatalf("cancel unknown: %v", err)
	}
	if n, _ := creator.OpenHostCodes(st); n != 0 {
		t.Fatalf("open codes: %d", n)
	}
}

func TestHostCodeUsesExpiryRegions(t *testing.T) {
	w := newHostCodeWorld(t, creator.HostCodeOptions{MaxUses: 1, Regions: []hostproto.InviteRegion{
		{ID: "sa", Label: "South America", Locked: true}, {ID: "us-east", Label: "US East"}}})
	ctx := context.Background()
	st := w.c.St
	if w.rec.Regions[0].Locked {
		t.Fatal("a code's regions are never locked")
	}
	inv, _, _ := creator.HostInvite(st, w.rec.Code)
	e, _ := hostproto.DecodeCode(inv)
	p, _ := e.PayloadBytes()
	var got hostproto.Invite
	json.Unmarshal(p, &got)
	if len(got.Regions) != 2 || got.Regions[1].ID != "us-east" {
		t.Fatalf("invite regions %+v", got.Regions)
	}

	// A region the code does not allow is refused when sent and in the report.
	eu := w.other(t, func(r *hostproto.Reply) { r.Server.Region, r.Server.ID = "eu", "demo-eu" })
	if _, err := creator.AddRequest(st, w.rec.Code, eu, "198.51.100.1"); !errors.Is(err, creator.ErrRequestRefused) {
		t.Fatalf("region outside the code: %v", err)
	}
	rep, err := creator.CheckReply(ctx, st, eu, w.prober)
	if err != nil || lineState(rep, "invite_region") != creator.CheckFail || rep.OK {
		t.Fatalf("report %+v %v", rep.Lines, err)
	}
	// Other refusals: another code's reply, another list, not a reply.
	for name, reply := range map[string]string{
		"another invite": w.other(t, func(r *hostproto.Reply) { r.InviteID = "hc_0000000000000000" }),
		"another list":   w.other(t, func(r *hostproto.Reply) { r.ListID = "lst_ffffffffffffffff" }),
		"not a reply":    "IKH1-REP-garbage",
		"an invite":      inv,
	} {
		if _, err := creator.AddRequest(st, w.rec.Code, reply, "198.51.100.1"); !errors.Is(err, creator.ErrRequestRefused) {
			t.Errorf("%s: %v", name, err)
		}
	}

	// One use: after one approval the code is used up.
	if _, err := creator.AcceptReply(ctx, st, w.reply, w.prober, false); err != nil {
		t.Fatal(err)
	}
	if _, _, err := creator.HostInvite(st, w.rec.Code); !errors.Is(err, creator.ErrHostCodeUsedUp) {
		t.Fatalf("used up: %v", err)
	}
	codes, _ := creator.ListHostCodes(st)
	if codes[0].Status != creator.HostCodeUsedUp {
		t.Fatalf("status %q", codes[0].Status)
	}
	other := w.other(t, func(r *hostproto.Reply) { r.Server.ID, r.Server.Host = "demo-sa2", "other.ikemen.test" })
	rep, _ = creator.CheckReply(ctx, st, other, w.prober)
	if lineState(rep, "invite") != creator.CheckFail {
		t.Fatalf("used-up code passed: %+v", rep.Lines)
	}

	// Expiry.
	editHostCodes(t, w, func(r []creator.HostCodeRecord) { r[0].MaxUses = 5; r[0].ExpiresAt = time.Now().Add(-time.Minute) })
	if _, _, err := creator.HostInvite(st, w.rec.Code); !errors.Is(err, creator.ErrHostCodeExpired) {
		t.Fatalf("expired: %v", err)
	}
	if codes, _ := creator.ListHostCodes(st); codes[0].Status != creator.HostCodeExpired {
		t.Fatalf("status %q", codes[0].Status)
	}
	if _, err := creator.AcceptReply(ctx, st, other, w.prober, false); err == nil {
		t.Fatal("accepted a reply to an expired code")
	}
}

func TestHostCodeSettingsChange(t *testing.T) {
	w := newHostCodeWorld(t, creator.HostCodeOptions{})
	ctx := context.Background()
	st := w.c.St
	before, _, _ := creator.HostInvite(st, w.rec.Code)
	// New settings: a new invite; a reply made from the earlier one still passes, with a
	// warning (the host follows the new settings by itself).
	w.c.SetSettings(t, st.Path("servers", w.c.ID, "modules"), json.RawMessage(`{"default":{"preset":"elo_upset_rule","levels":{"label":"Power","start":1000,"top":100000}}}`))
	after, _, err := creator.HostInvite(st, w.rec.Code)
	if err != nil || after == before {
		t.Fatalf("no new invite after a settings change: %v", err)
	}
	rep, err := creator.CheckReply(ctx, st, w.reply, w.prober)
	if err != nil {
		t.Fatal(err)
	}
	if lineState(rep, "settings") != creator.CheckWarn || lineState(rep, "info") != creator.CheckOK {
		t.Fatalf("lines %+v", rep.Lines)
	}
	if bad := w.other(t, func(r *hostproto.Reply) { r.SettingsDigest = "sha256:" + strings.Repeat("0", 64) }); true {
		rep, _ := creator.CheckReply(ctx, st, bad, w.prober)
		if lineState(rep, "settings") != creator.CheckFail {
			t.Fatalf("unknown digest passed: %+v", rep.Lines)
		}
	}
}

func TestHostRequestCaps(t *testing.T) {
	w := newHostCodeWorld(t, creator.HostCodeOptions{})
	st := w.c.St
	n := 0
	next := func() string {
		n++
		return w.other(t, func(r *hostproto.Reply) {
			r.Server.ID, r.Server.Host = fmt.Sprintf("demo-x%d", n), fmt.Sprintf("x%d.ikemen.test", n)
		})
	}
	// Five per address.
	for i := 0; i < creator.MaxPendingRequestsPerIP; i++ {
		if _, err := creator.AddRequest(st, w.rec.Code, next(), "198.51.100.20"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := creator.AddRequest(st, w.rec.Code, next(), "198.51.100.20"); !errors.Is(err, creator.ErrTooManyRequests) {
		t.Fatalf("sixth from one address: %v", err)
	}
	if _, err := creator.AddRequest(st, w.rec.Code, next(), "198.51.100.21"); err != nil {
		t.Fatalf("another address: %v", err)
	}
	// Fifty per code, a hundred in all.
	fake := func(code string, k int) creator.HostRequest {
		return creator.HostRequest{RequestID: fmt.Sprintf("%032x", 1000+k), CodeID: code, ReceivedAt: time.Now().UTC(),
			IPHash: fmt.Sprintf("%064x", k), Status: creator.RequestPending, HostKey: "k", ServerID: fmt.Sprintf("f%d", k)}
	}
	editRequests(t, w, func(r []creator.HostRequest) []creator.HostRequest {
		for k := len(r); k < creator.MaxPendingRequestsPerCode; k++ {
			r = append(r, fake(w.rec.ID, k))
		}
		return r
	})
	if _, err := creator.AddRequest(st, w.rec.Code, next(), "198.51.100.30"); !errors.Is(err, creator.ErrTooManyRequests) {
		t.Fatalf("51st for one code: %v", err)
	}
	other, err := creator.NewHostCode(st, creator.HostCodeOptions{Note: "other"})
	if err != nil {
		t.Fatal(err)
	}
	editRequests(t, w, func(r []creator.HostRequest) []creator.HostRequest {
		for k := 0; k < len(r); k++ {
			r[k].CodeID = other.ID
		}
		for k := len(r); k < creator.MaxPendingRequests; k++ {
			r = append(r, fake(other.ID, 500+k))
		}
		return r
	})
	if _, err := creator.AddRequest(st, w.rec.Code, next(), "198.51.100.31"); !errors.Is(err, creator.ErrTooManyRequests) {
		t.Fatalf("101st in all: %v", err)
	}
	// A new host is refused while it is full.
	if _, err := creator.AddRequest(st, w.rec.Code, w.reply, "198.51.100.32"); !errors.Is(err, creator.ErrTooManyRequests) {
		t.Fatalf("new request while full: %v", err)
	}
	// Cancelling the code that filled it frees the room: its requests can never be added.
	if err := creator.CancelHostCode(st, other.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := creator.AddRequest(st, w.rec.Code, next(), "198.51.100.33"); err != nil {
		t.Fatalf("after cancelling the other code: %v", err)
	}
	if l, err := creator.ListRequests(st); err != nil || len(l) < creator.MaxPendingRequests {
		t.Fatalf("the cancelled code's requests stay listed: %d %v", len(l), err)
	}

	// Pending requests older than 14 days expire (and no longer count).
	editRequests(t, w, func(r []creator.HostRequest) []creator.HostRequest {
		for k := range r {
			r[k].ReceivedAt = time.Now().Add(-15 * 24 * time.Hour)
		}
		return r
	})
	first := fmt.Sprintf("%032x", 1000+creator.MaxPendingRequestsPerCode-1)
	if s, _, err := creator.RequestStatus(st, first); err != nil || s != creator.RequestExpired {
		t.Fatalf("old request: %q %v", s, err)
	}
	if _, err := creator.AddRequest(st, w.rec.Code, w.reply, "198.51.100.32"); err != nil {
		t.Fatalf("after expiry: %v", err)
	}
}

func TestNewHostCodeLimits(t *testing.T) {
	env := probetest.New(t)
	c := creatortest.NewCreator(t, env, "creator.ikemen.test")
	for name, o := range map[string]creator.HostCodeOptions{
		"101 uses":        {MaxUses: 101},
		"negative uses":   {MaxUses: -1},
		"61 days":         {TTL: 61 * 24 * time.Hour},
		"a minute":        {TTL: time.Minute},
		"long note":       {Note: strings.Repeat("n", 201)},
		"bad region":      {Regions: []hostproto.InviteRegion{{ID: "South America", Label: "x"}}},
		"no region label": {Regions: []hostproto.InviteRegion{{ID: "sa"}}},
		"not a server":    {ServerID: "nope"},
	} {
		if _, err := creator.NewHostCode(c.St, o); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	rec, err := creator.NewHostCode(c.St, creator.HostCodeOptions{MaxUses: 100, TTL: 60 * 24 * time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	// Never past the publishing key's permission (at most 120 days, but the code's 60 days
	// may be cut short by it).
	if rec.ExpiresAt.After(rec.IssuedAt.Add(60 * 24 * time.Hour)) {
		t.Fatalf("expires %v", rec.ExpiresAt)
	}
	if n, _ := creator.OpenHostCodes(c.St); n != 1 {
		t.Fatalf("open %d", n)
	}
}
