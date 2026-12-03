package regional_test

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/creator"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/creator/creatortest"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/inbox"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/probe"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/regional"
	"github.com/ikemen-engine/Ikemen-GO/nakama/hostproto"
)

// gameFolder writes a game folder whose data/online/servers.json carries d (nil: no
// directory, as a zip made without online lists) and returns it.
func gameFolder(t *testing.T, d *hostproto.Directory) string {
	t.Helper()
	dir := t.TempDir()
	f := hostproto.ClientProfilesFile{Version: 1, Default: "demo-main", Servers: []hostproto.ClientProfile{{
		ID: "demo-main", Name: "Demo", Host: "creator.ikemen.test", Port: 443, ServerKey: "0123456789abcdef0123",
		SSL: true, Status: true, Game: "demo", Build: "DemoOnline1"}}, Directory: d}
	b, _ := json.MarshalIndent(f, "", "  ")
	if err := os.MkdirAll(filepath.Join(dir, "data", "online"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "data", "online", "servers.json"), b, 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func creatorFolder(t *testing.T, c *creatortest.Creator) string {
	t.Helper()
	d, err := creator.Directory(c.St)
	if err != nil {
		t.Fatal(err)
	}
	return gameFolder(t, &d)
}

// freeJoinPort is a free port of the test range 17381-17389 (loopback).
func freeJoinPort(t *testing.T) int {
	t.Helper()
	for p := 17381; p <= 17389; p++ {
		l, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(p)))
		if err == nil {
			l.Close()
			return p
		}
	}
	t.Skip("no free test port in 17381-17389")
	return 0
}

// runJoinService runs the creator's real join service on a test port and puts it behind the
// creator's test site the way Caddy does (a reverse proxy, which adds X-Forwarded-For). It
// returns a function that proxies one more exact path (the status paths).
func runJoinService(t *testing.T, c *creatortest.Creator) func(path string) {
	t.Helper()
	port := freeJoinPort(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- inbox.Run(ctx, c.St, inbox.Options{Addr: "127.0.0.1:" + strconv.Itoa(port), Logf: t.Logf})
	}()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	for i := 0; ; i++ {
		conn, err := net.Dial("tcp", "127.0.0.1:"+strconv.Itoa(port))
		if err == nil {
			conn.Close()
			break
		}
		if i == 200 {
			t.Fatal(err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	target, _ := url.Parse("http://127.0.0.1:" + strconv.Itoa(port))
	proxy := httputil.NewSingleHostReverseProxy(target)
	add := func(path string) { c.Host.SetOverride(path, proxy.ServeHTTP) }
	add(inbox.PathInvite)
	add(inbox.PathReq)
	return add
}

func pendingRequests(c *creatortest.Creator) ([]creator.HostRequest, error) {
	all, err := creator.ListRequests(c.St)
	var out []creator.HostRequest
	for _, r := range all {
		if r.Status == creator.RequestPending {
			out = append(out, r)
		}
	}
	return out, err
}

// requestID reads the request id the host keeps (the dashboard never shows it).
func requestID(t *testing.T, v *creatortest.Volunteer, id string) string {
	t.Helper()
	b, err := os.ReadFile(v.St.Path("servers", id, "join.json"))
	if err != nil {
		t.Fatal(err)
	}
	var j struct {
		RequestID string `json:"request_id"`
		HostCode  string `json:"host_code"`
	}
	json.Unmarshal(b, &j)
	if j.RequestID == "" || j.HostCode == "" {
		t.Fatalf("join.json: %s", b)
	}
	if fi, err := os.Stat(v.St.Path("servers", id, "join.json")); err == nil && fi.Mode().Perm()&0o077 != 0 && os.PathSeparator == '/' {
		t.Fatalf("join.json holds the host code and is readable by others: %v", fi.Mode())
	}
	return j.RequestID
}

// TestHostCodeEndToEnd: a creator makes a host code; a host joins from the game folder whose
// servers.json directory is the creator's, with the code typed loosely; the request goes
// through the creator's real join service; the creator checks and accepts it and the host
// sees approved. A second host is declined and sees the reason.
func TestHostCodeEndToEnd(t *testing.T) {
	env := setup(t)
	c := creatortest.NewCreator(t, env, "creator.ikemen.test")
	rec, err := creator.NewHostCode(c.St, creator.HostCodeOptions{Note: "for a friend", Regions: []hostproto.InviteRegion{
		{ID: "sa", Label: "South America"}, {ID: "us-east", Label: "US East"}}})
	if err != nil {
		t.Fatal(err)
	}
	addPath := runJoinService(t, c)
	game := creatorFolder(t, c)
	typed := strings.ToLower(strings.ReplaceAll(rec.Code, "-", " "))
	ctx := context.Background()

	// The summary: no fingerprint asked, the code's regions offered.
	sum, err := regional.ParseHostCode(ctx, nil, game, typed)
	if err != nil {
		t.Fatal(err)
	}
	if sum.HostCode == nil || sum.HostCode.CodeID != rec.ID || len(sum.HostCode.Regions) != 2 || sum.List == nil ||
		!strings.HasPrefix(sum.HostCode.Origin, "https://creator.ikemen.test:") || sum.InviteCode() == "" {
		t.Fatalf("summary %+v %+v", sum.HostCode, sum.ListWarning)
	}
	// The servers.json file itself works too.
	if _, err := regional.ParseHostCode(ctx, nil, filepath.Join(game, "data", "online", "servers.json"), rec.Code); err != nil {
		t.Fatal(err)
	}

	prober := probe.NewProber(env.Client())
	host := func(name, region string) (*creatortest.Volunteer, string) {
		t.Helper()
		v := creatortest.NewVolunteer(t, env, name)
		if _, err := regional.SetupFromHostCode(ctx, v.St, game, typed, regional.JoinAnswers{Region: "eu",
			Operator: "Volunteer", PublicHost: v.Host.Name, PublicPort: v.Host.Port}); err == nil {
			t.Fatal("a region the code leaves out was set up")
		}
		cfg, err := regional.SetupFromHostCode(ctx, v.St, game, typed, regional.JoinAnswers{Region: region,
			Operator: "Volunteer", PublicHost: v.Host.Name, PublicPort: v.Host.Port})
		if err != nil {
			t.Fatal(err)
		}
		if cfg.Creator.InviteID != rec.ID || cfg.RegionLabel == "" {
			t.Fatalf("config %+v", cfg.Creator)
		}
		v.Serve(t, cfg.ID)
		rs, ok, err := regional.LoadRequestState(v.St, cfg.ID)
		if err != nil || !ok || rs.Sent || rs.CodeID != rec.ID {
			t.Fatalf("request state %+v %v %v", rs, ok, err)
		}
		if _, err := regional.SendRequest(ctx, v.St, cfg.ID); err == nil {
			t.Fatal("a request was sent without the publish consent")
		}
		if err := regional.SetPublishConsent(v.St, cfg.ID, true); err != nil {
			t.Fatal(err)
		}
		rs, err = regional.SendRequest(ctx, v.St, cfg.ID)
		if err != nil || rs.Status != regional.RequestPending || !rs.Sent {
			t.Fatalf("send: %+v %v", rs, err)
		}
		addPath(inbox.PathStatus + requestID(t, v, cfg.ID))
		return v, cfg.ID
	}

	v1, id1 := host("volunteer.ikemen.test", "sa")
	reqs, err := pendingRequests(c)
	if err != nil || len(reqs) != 1 || reqs[0].ServerID != id1 {
		t.Fatalf("pending %+v %v", reqs, err)
	}
	if rs, err := regional.PollRequest(ctx, v1.St, id1); err != nil || rs.Status != regional.RequestPending {
		t.Fatalf("poll: %+v %v", rs, err)
	}
	rep, err := creator.CheckReply(ctx, c.St, reqs[0].Reply, prober)
	if err != nil || !rep.OK {
		t.Fatalf("check: %+v %v", rep.Lines, err)
	}
	if _, err := creator.AcceptReply(ctx, c.St, reqs[0].Reply, prober, false); err != nil {
		t.Fatal(err)
	}
	if rs, err := regional.PollRequest(ctx, v1.St, id1); err != nil || rs.Status != regional.RequestApproved {
		t.Fatalf("poll after accept: %+v %v", rs, err)
	}
	// Approved: the job stops asking (no request reaches the site).
	before := c.Host.Requests.Load()
	if rs, err := regional.PollRequest(ctx, v1.St, id1); err != nil || rs.Status != regional.RequestApproved || c.Host.Requests.Load() != before {
		t.Fatalf("poll after approval asked again: %+v %v", rs, err)
	}

	v2, id2 := host("volunteer2.ikemen.test", "us-east")
	reqs, _ = pendingRequests(c)
	if len(reqs) != 1 || reqs[0].ServerID != id2 {
		t.Fatalf("pending %+v", reqs)
	}
	if err := creator.DeclineRequest(c.St, reqs[0].RequestID, "We have a US East server already."); err != nil {
		t.Fatal(err)
	}
	rs, err := regional.PollRequest(ctx, v2.St, id2)
	if err != nil || rs.Status != regional.RequestDeclined || rs.Reason != "We have a US East server already." {
		t.Fatalf("poll after decline: %+v %v", rs, err)
	}
	if rs, ok, _ := regional.LoadRequestState(v2.St, id2); !ok || rs.Status != regional.RequestDeclined || rs.Reason == "" {
		t.Fatalf("declined state %+v", rs)
	}
}

func TestHostCodeRefusals(t *testing.T) {
	env := setup(t)
	c := creatortest.NewCreator(t, env, "creator.ikemen.test")
	rec, err := creator.NewHostCode(c.St, creator.HostCodeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	add := runJoinService(t, c)
	game := creatorFolder(t, c)
	ctx := context.Background()

	t.Run("folder without directory", func(t *testing.T) {
		if _, err := regional.ParseHostCode(ctx, nil, gameFolder(t, nil), rec.Code); !errors.Is(err, regional.ErrNoDirectory) {
			t.Fatalf("err %v", err)
		}
		if _, err := regional.ParseHostCode(ctx, nil, t.TempDir(), rec.Code); !errors.Is(err, regional.ErrNoServersJSON) {
			t.Fatalf("err %v", err)
		}
	})

	t.Run("malformed code stays local", func(t *testing.T) {
		before := c.Host.Requests.Load()
		_, err := regional.ParseHostCode(ctx, nil, game, "HOST-UUUU-0000-0000")
		if err == nil || !strings.Contains(err.Error(), "not right") || c.Host.Requests.Load() != before {
			t.Fatalf("err %v, %d requests", err, c.Host.Requests.Load()-before)
		}
	})

	t.Run("wrong code", func(t *testing.T) {
		_, err := regional.ParseHostCode(ctx, nil, game, hostproto.NewHostCode())
		if err == nil || !strings.Contains(err.Error(), "not right") {
			t.Fatalf("err %v", err)
		}
	})

	t.Run("invite signed by another creator", func(t *testing.T) {
		// Another creator claims the same list id and hands out an invite for it; the
		// creator's site serves it. The game's own keys do not vouch for it.
		ls, _ := creator.LoadListState(c.St)
		other := creatortest.NewCreatorForList(t, env, "other.ikemen.test", ls.ListID)
		orec, err := creator.NewHostCode(other.St, creator.HostCodeOptions{})
		if err != nil {
			t.Fatal(err)
		}
		forged, _, err := creator.HostInvite(other.St, orec.Code)
		if err != nil {
			t.Fatal(err)
		}
		c.Host.SetOverride(inbox.PathInvite, func(w http.ResponseWriter, r *http.Request) {
			json.NewEncoder(w).Encode(map[string]string{"invite": forged})
		})
		defer add(inbox.PathInvite) // the real service again
		_, err = regional.ParseHostCode(ctx, nil, game, rec.Code)
		if !errors.Is(err, hostproto.ErrUntrustedInvite) {
			t.Fatalf("err %v", err)
		}
		v := creatortest.NewVolunteer(t, env, "volunteer.ikemen.test")
		if _, err := regional.SetupFromHostCode(ctx, v.St, game, rec.Code, regional.JoinAnswers{Region: "sa",
			Operator: "Volunteer", PublicHost: v.Host.Name, PublicPort: v.Host.Port}); !errors.Is(err, hostproto.ErrUntrustedInvite) {
			t.Fatalf("setup err %v", err)
		}
		if servers, _ := v.St.Servers(); len(servers) != 0 {
			t.Fatal("a server was set up")
		}
	})

	t.Run("the code goes only where the game's list verifies", func(t *testing.T) {
		// A folder whose directory names other keys: the creator's list does not verify,
		// so the code is never sent.
		other := creatortest.NewCreator(t, env, "third.ikemen.test")
		d, err := creator.Directory(other.St)
		if err != nil {
			t.Fatal(err)
		}
		cd, _ := creator.Directory(c.St)
		d.URLs = cd.URLs
		d.ListID = cd.ListID
		d.Snapshot = nil
		var got atomic.Int32
		c.Host.SetOverride(inbox.PathInvite, func(w http.ResponseWriter, r *http.Request) {
			got.Add(1)
			http.Error(w, "{}", http.StatusTeapot)
		})
		defer add(inbox.PathInvite)
		_, err = regional.ParseHostCode(ctx, nil, gameFolder(t, &d), rec.Code)
		if err == nil || got.Load() != 0 {
			t.Fatalf("err %v, %d invite requests", err, got.Load())
		}
	})

	t.Run("no redirect", func(t *testing.T) {
		elsewhere := creatortest.NewHost(t, env, "elsewhere.ikemen.test")
		c.Host.SetOverride(inbox.PathInvite, func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "https://elsewhere.ikemen.test:"+strconv.Itoa(elsewhere.Port)+inbox.PathInvite, http.StatusFound)
		})
		defer add(inbox.PathInvite)
		if _, err := regional.ParseHostCode(ctx, nil, game, rec.Code); err == nil || elsewhere.Requests.Load() != 0 {
			t.Fatalf("err %v, %d requests elsewhere", err, elsewhere.Requests.Load())
		}
	})

	t.Run("invite code server cannot send", func(t *testing.T) {
		code, _, err := creator.NewInvite(c.St, c.ID, hostproto.InviteRegion{ID: "eu", Label: "Europe"}, "", 0)
		if err != nil {
			t.Fatal(err)
		}
		v := creatortest.NewVolunteer(t, env, "volunteer3.ikemen.test")
		cfg, err := regional.SetupFromInvite(ctx, v.St, code, c.Fingerprint(t), regional.JoinAnswers{Operator: "Volunteer",
			PublicHost: v.Host.Name, PublicPort: v.Host.Port, PublishConsent: true})
		if err != nil {
			t.Fatal(err)
		}
		if _, ok, _ := regional.LoadRequestState(v.St, cfg.ID); ok {
			t.Fatal("an invite-code server has a request state")
		}
		if _, err := regional.SendRequest(ctx, v.St, cfg.ID); !errors.Is(err, regional.ErrNotHostCodeServer) {
			t.Fatalf("err %v", err)
		}
	})
}

// The setup fetches the invite again; when the creator's settings (and so the modules the
// volunteer reviewed and accepted) changed since the check, it stops instead of installing
// what nobody reviewed.
func TestHostCodeSetupNeedsTheReviewedInvite(t *testing.T) {
	env := setup(t)
	c := creatortest.NewCreator(t, env, "creator.ikemen.test")
	rec, err := creator.NewHostCode(c.St, creator.HostCodeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	runJoinService(t, c)
	game := creatorFolder(t, c)
	ctx := context.Background()
	sum, err := regional.ParseHostCode(ctx, nil, game, rec.Code)
	if err != nil {
		t.Fatal(err)
	}
	reviewed := sum.InviteCode()
	answers := func(v *creatortest.Volunteer) regional.JoinAnswers {
		return regional.JoinAnswers{Region: "sa", RegionLabel: "South America", Operator: "Volunteer", PublicHost: v.Host.Name, PublicPort: v.Host.Port,
			AcceptCustomModules: true, ReviewedInvite: reviewed}
	}

	// Another code's invite is not the one checked.
	rec2, err := creator.NewHostCode(c.St, creator.HostCodeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	v0 := creatortest.NewVolunteer(t, env, "volunteer0.ikemen.test")
	if _, err := regional.SetupFromHostCode(ctx, v0.St, game, rec2.Code, answers(v0)); !errors.Is(err, regional.ErrInviteChanged) {
		t.Fatalf("another code: %v", err)
	}

	// The creator changes the settings after the check.
	c.SetSettings(t, c.St.Path("servers", c.ID, "modules"), json.RawMessage(`{"default":{"preset":"glicko2"}}`))
	v := creatortest.NewVolunteer(t, env, "volunteer.ikemen.test")
	if _, err := regional.SetupFromHostCode(ctx, v.St, game, rec.Code, answers(v)); !errors.Is(err, regional.ErrInviteChanged) {
		t.Fatalf("changed settings: %v", err)
	}
	if servers, _ := v.St.Servers(); len(servers) != 0 {
		t.Fatal("a server was set up")
	}
	// Checked again, it goes through.
	sum, err = regional.ParseHostCode(ctx, nil, game, rec.Code)
	if err != nil {
		t.Fatal(err)
	}
	reviewed = sum.InviteCode()
	if _, err := regional.SetupFromHostCode(ctx, v.St, game, rec.Code, answers(v)); err != nil {
		t.Fatal(err)
	}
}

// The list fetched again for the summary may not be older than the one that vouched for the
// invite: a site answering an older signed list the second time is not believed, and the
// server keeps the newer list.
func TestHostCodeListNoRollback(t *testing.T) {
	env := setup(t)
	c := creatortest.NewCreator(t, env, "creator.ikemen.test")
	rec, err := creator.NewHostCode(c.St, creator.HostCodeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	runJoinService(t, c)
	game := creatorFolder(t, c)
	d, err := creator.Directory(c.St)
	if err != nil || len(d.URLs) == 0 {
		t.Fatal(d.URLs, err)
	}
	u, _ := url.Parse(d.URLs[0])
	dir, _ := c.Host.Dir.Load().(string)
	old, err := os.ReadFile(filepath.Join(dir, "servers.json"))
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(1100 * time.Millisecond) // a later seq
	nl, err := creator.Publish(c.St)
	if err != nil {
		t.Fatal(err)
	}
	newer, err := os.ReadFile(filepath.Join(dir, "servers.json"))
	if err != nil || string(newer) == string(old) {
		t.Fatal("the list did not change", err)
	}
	var n atomic.Int32
	c.Host.SetOverride(u.Path, func(w http.ResponseWriter, r *http.Request) {
		if n.Add(1) == 1 {
			w.Write(newer)
		} else {
			w.Write(old)
		}
	})
	sum, err := regional.ParseHostCode(context.Background(), nil, game, rec.Code)
	if err != nil {
		t.Fatal(err)
	}
	if n.Load() < 2 {
		t.Fatalf("the list was fetched %d times", n.Load())
	}
	if sum.List == nil || sum.List.Seq != nl.Seq || sum.ListWarning != "" {
		t.Fatalf("kept list seq %v (want %d), warning %q", sum.List, nl.Seq, sum.ListWarning)
	}
}
