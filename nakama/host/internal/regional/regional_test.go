package regional_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/creator"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/creator/creatortest"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/probe"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/probe/probetest"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/publicinfo"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/regional"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/store"
	"github.com/ikemen-engine/Ikemen-GO/nakama/hostproto"
)

func setup(t *testing.T) *probetest.Env {
	t.Helper()
	env := probetest.New(t)
	oldHTTP, oldEmb := regional.HTTPClient, regional.EmbeddedModules
	regional.HTTPClient = env.Client
	regional.EmbeddedModules = os.DirFS(creatortest.ModulesDir())
	t.Cleanup(func() { regional.HTTPClient, regional.EmbeddedModules = oldHTTP, oldEmb })
	return env
}

// countingTransport fails every request and counts them.
type countingTransport struct{ n atomic.Int32 }

func (c *countingTransport) RoundTrip(*http.Request) (*http.Response, error) {
	c.n.Add(1)
	return nil, errors.New("no network in this test")
}

func TestParseInviteFingerprintFirst(t *testing.T) {
	env := setup(t)
	c := creatortest.NewCreator(t, env, "creator.ikemen.test")
	code, _, err := creator.NewInvite(c.St, c.ID, hostproto.InviteRegion{ID: "sa", Label: "South America"}, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	fp := c.Fingerprint(t)
	flat := strings.ReplaceAll(fp, "-", "")
	wrong := []byte(flat)
	wrong[3] = map[bool]byte{true: 'A', false: 'B'}[wrong[3] != 'A']
	tests := []struct {
		name, prefix string
		ok           bool
	}{
		{"wrong character", string(wrong[:12]), false},
		{"11 characters", flat[:11], false},
		{"empty", "", false},
		{"12 characters", flat[:12], true},
		{"dashes and lower case", strings.ToLower(fp[:14]), true},
		{"whole fingerprint", fp, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tr := &countingTransport{}
			_, err := regional.ParseInvite(context.Background(), &http.Client{Transport: tr}, code, tc.prefix)
			if tc.ok {
				if err != nil {
					t.Fatal(err)
				}
				if tr.n.Load() == 0 {
					t.Fatal("no list fetch was tried")
				}
				return
			}
			if !errors.Is(err, hostproto.ErrFingerprint) {
				t.Fatalf("err %v", err)
			}
			if tr.n.Load() != 0 {
				t.Fatalf("%d network requests before the fingerprint check", tr.n.Load())
			}
		})
	}
	// Without the list the volunteer may continue (with a warning).
	sum, err := regional.ParseInvite(context.Background(), &http.Client{Transport: &countingTransport{}}, code, fp)
	if err != nil || sum.List != nil || sum.ListWarning == "" || sum.ModulesError == "" {
		t.Fatalf("offline summary: %v %+v", err, sum)
	}
}

// joined is a creator and a volunteer listed by it.
type joined struct {
	env *probetest.Env
	c   *creatortest.Creator
	v   *creatortest.Volunteer
	id  string
	sv  *creatortest.Restarter
}

func join(t *testing.T) *joined {
	t.Helper()
	env := setup(t)
	j := &joined{env: env, sv: &creatortest.Restarter{}}
	j.c = creatortest.NewCreator(t, env, "creator.ikemen.test")
	code, _, err := creator.NewInvite(j.c.St, j.c.ID, hostproto.InviteRegion{ID: "eu", Label: "Europe", Locked: true}, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	j.v = creatortest.NewVolunteer(t, env, "volunteer.ikemen.test")
	if _, err := regional.SetupFromInvite(context.Background(), j.v.St, code, j.c.Fingerprint(t), regional.JoinAnswers{
		Region: "us-east", Operator: "Volunteer", PublicHost: j.v.Host.Name, PublicPort: j.v.Host.Port}); err == nil {
		t.Fatal("a locked region was changed")
	}
	cfg, err := regional.SetupFromInvite(context.Background(), j.v.St, code, j.c.Fingerprint(t), regional.JoinAnswers{
		Operator: "Volunteer", PublicHost: j.v.Host.Name, PublicPort: j.v.Host.Port})
	if err != nil {
		t.Fatal(err)
	}
	j.id = cfg.ID
	j.v.Serve(t, j.id)
	if _, err := regional.Reply(j.v.St, j.id); err == nil {
		t.Fatal("a reply was made without the publish consent")
	}
	if err := regional.SetPublishConsent(j.v.St, j.id, true); err != nil {
		t.Fatal(err)
	}
	reply, err := regional.Reply(j.v.St, j.id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := creator.AcceptReply(context.Background(), j.c.St, reply, probe.NewProber(env.Client()), false); err != nil {
		t.Fatal(err)
	}
	return j
}

func (j *joined) mirror(t *testing.T) regional.MirrorResult {
	t.Helper()
	mr, err := regional.MirrorOnce(context.Background(), j.v.St, j.id, j.sv)
	if err != nil {
		t.Fatal(err)
	}
	return mr
}

// editEntries changes the creator's regional entries and publishes.
func (j *joined) editEntries(t *testing.T, f func(e *hostproto.ServerEntry)) {
	t.Helper()
	p := j.c.St.Path("creator", "list.json")
	b, _ := os.ReadFile(p)
	var ls map[string]json.RawMessage
	json.Unmarshal(b, &ls)
	var entries []hostproto.ServerEntry
	json.Unmarshal(ls["entries"], &entries)
	for i := range entries {
		f(&entries[i])
	}
	ls["entries"], _ = json.Marshal(entries)
	b, _ = json.Marshal(ls)
	os.WriteFile(p, b, 0o600)
	if _, err := creator.Publish(j.c.St); err != nil {
		t.Fatal(err)
	}
}

func TestApprovalByHostKeyAndID(t *testing.T) {
	j := join(t)
	if mr := j.mirror(t); !mr.Listed {
		t.Fatalf("not listed: %+v", mr)
	}
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	other := hostproto.FormatPublicKey(pub)
	// Same id, another host key: not ours.
	var saved string
	j.editEntries(t, func(e *hostproto.ServerEntry) { saved, e.HostKey = e.HostKey, other })
	if mr := j.mirror(t); mr.Listed || mr.Paused {
		t.Fatalf("listed by id alone: %+v", mr)
	}
	// Our host key, another id: not this server.
	j.editEntries(t, func(e *hostproto.ServerEntry) { e.HostKey, e.ID = saved, "demo-other" })
	if mr := j.mirror(t); mr.Listed {
		t.Fatalf("listed by host key alone: %+v", mr)
	}
	j.editEntries(t, func(e *hostproto.ServerEntry) { e.ID, e.Status = j.id, hostproto.StatusPaused })
	if mr := j.mirror(t); mr.Listed || !mr.Paused {
		t.Fatalf("paused: %+v", mr)
	}
	m, _ := publicinfo.LoadMirrorState(j.v.St, j.id)
	if m.CreatorSeenAt.IsZero() || m.Source == "" {
		t.Fatalf("mirror state %+v", m)
	}
}

func TestMirrorFollowRules(t *testing.T) {
	j := join(t)
	j.mirror(t)
	mods := j.c.St.Path("servers", j.c.ID, "modules")

	// Auto-apply off: even a ranking change waits.
	cfg, _ := j.v.St.LoadServer(j.id)
	cfg.AutoApplySettings = false
	j.v.St.SaveServer(cfg)
	j.c.SetSettings(t, mods, json.RawMessage(`{"default":{"preset":"glicko2"}}`))
	creator.Publish(j.c.St)
	mr := j.mirror(t)
	if mr.AutoApplied || !mr.Pending || j.sv.Count() != 0 {
		t.Fatalf("auto-apply off: %+v", mr)
	}
	// Back on: the same pending data change now applies.
	cfg, _ = j.v.St.LoadServer(j.id)
	cfg.AutoApplySettings = true
	j.v.St.SaveServer(cfg)
	if mr := j.mirror(t); !mr.AutoApplied || j.sv.Count() != 1 {
		t.Fatalf("auto-apply on: %+v", mr)
	}
	if cfg, _ = j.v.St.LoadServer(j.id); cfg.PendingSettings != "" {
		t.Fatal("pending left after applying")
	}

	// ranked_env that keeps replays longer waits for the volunteer's OK (creator-vs-host-4);
	// one that keeps them shorter follows.
	setEnv := func(env map[string]string) {
		t.Helper()
		_, gs, _ := j.c.St.Settings(j.c.ID)
		gs.RankedEnv = env
		raw, err := creator.CompactValidSettings(gs)
		if err != nil {
			t.Fatal(err)
		}
		j.c.St.SaveSettings(j.c.ID, raw)
		creator.Publish(j.c.St)
	}
	setEnv(map[string]string{"IKEMEN_RANKED_REPLAY_DAYS": "365"})
	if mr := j.mirror(t); mr.AutoApplied || !mr.Pending || j.sv.Count() != 1 {
		t.Fatalf("longer replays applied without an OK: %+v", mr)
	}
	setEnv(map[string]string{"IKEMEN_RANKED_REPLAY_DAYS": "7", "IKEMEN_RANKED_CLAIM_MINUTES": "30"})
	if mr := j.mirror(t); !mr.AutoApplied || j.sv.Count() != 2 {
		t.Fatalf("shorter replays did not follow: %+v", mr)
	}
	j.sv.Calls = j.sv.Calls[:1] // the counts below go on from the first auto-apply

	// nakama_version: waits, and ApplyPending wants the version installed.
	raw, gs, _ := j.c.St.Settings(j.c.ID)
	gs.NakamaVersion = "3.42.0"
	raw, err := creator.CompactValidSettings(gs)
	if err != nil {
		t.Fatal(err)
	}
	j.c.St.SaveSettings(j.c.ID, raw)
	creator.Publish(j.c.St)
	mr = j.mirror(t)
	if !mr.Pending || !slices.Equal(mr.Changed, []string{"nakama_version"}) || j.sv.Count() != 1 {
		t.Fatalf("nakama version: %+v", mr)
	}
	hc, _ := j.v.St.LoadHost()
	hc.Programs["nakama"] = store.ProgramRef{Version: "3.41.0", Path: "/nonexistent", Source: "download"}
	j.v.St.SaveHost(hc)
	cfg, _ = j.v.St.LoadServer(j.id)
	digest := cfg.PendingSettings
	if err := regional.ApplyPending(context.Background(), j.v.St, j.id, digest, false, j.sv); err == nil {
		t.Fatal("applied a Nakama version that is not installed")
	}
	hc.Programs["nakama"] = store.ProgramRef{Version: "3.42.0", Path: "/nonexistent", Source: "download"}
	j.v.St.SaveHost(hc)
	// Only the update the volunteer reviewed (its digest) is applied.
	for _, d := range []string{"", "sha256:" + strings.Repeat("0", 64)} {
		if err := regional.ApplyPending(context.Background(), j.v.St, j.id, d, false, j.sv); !errors.Is(err, regional.ErrPendingChanged) {
			t.Fatalf("digest %q: %v", d, err)
		}
	}
	if err := regional.ApplyPending(context.Background(), j.v.St, j.id, digest, false, j.sv); err != nil || j.sv.Count() != 2 {
		t.Fatalf("apply: %v", err)
	}
	// Nothing waits any more: the same OK again is refused.
	if err := regional.ApplyPending(context.Background(), j.v.St, j.id, digest, false, j.sv); !errors.Is(err, regional.ErrPendingChanged) {
		t.Fatalf("apply twice: %v", err)
	}

	// The creator's list unreachable: the error is recorded, nothing changes.
	j.c.Host.SetOverride("/.well-known/ikemen/servers.json", func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "down", http.StatusInternalServerError)
	})
	if _, err := regional.MirrorOnce(context.Background(), j.v.St, j.id, j.sv); err == nil {
		t.Fatal("no error without a list")
	}
	if m, _ := publicinfo.LoadMirrorState(j.v.St, j.id); !strings.Contains(m.LastError, "500") {
		t.Fatalf("last error %q", m.LastError)
	}
}

func TestReplaceCreator(t *testing.T) {
	j := join(t)
	ls, _ := creator.LoadListState(j.c.St)
	// Another creator claims the same list id with other keys.
	b := creatortest.NewCreatorForList(t, j.env, "newcreator.ikemen.test", ls.ListID)
	code, _, err := creator.NewInvite(b.St, b.ID, hostproto.InviteRegion{ID: "eu", Label: "Europe"}, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	bfp := b.Fingerprint(t)
	// An ordinary invite for the same list with another root is refused.
	_, err = regional.SetupFromInvite(context.Background(), j.v.St, code, bfp, regional.JoinAnswers{
		ServerID: "demo-eu2", Operator: "Volunteer", PublicHost: "other.ikemen.test", PublishConsent: true})
	if !errors.Is(err, regional.ErrDifferentCreator) {
		t.Fatalf("ordinary invite with another root: %v", err)
	}
	for _, tc := range []struct{ fp, confirm string }{
		{bfp, "replace"},
		{bfp, ""},
		{strings.ReplaceAll(bfp, "-", "")[:12], regional.ReplaceConfirm},
		{j.c.Fingerprint(t), regional.ReplaceConfirm},
	} {
		if err := regional.ReplaceCreator(context.Background(), j.v.St, j.id, code, tc.fp, tc.confirm); err == nil {
			t.Fatalf("replaced with fingerprint %q and %q", tc.fp, tc.confirm)
		}
	}
	if err := regional.ReplaceCreator(context.Background(), j.v.St, j.id, code, strings.ToLower(bfp), regional.ReplaceConfirm); err != nil {
		t.Fatal(err)
	}
	cfg, _ := j.v.St.LoadServer(j.id)
	ck, _ := b.St.LoadCreatorKeys()
	if cfg.Creator.Fingerprint != bfp || !slices.Equal(cfg.Creator.CreatorKeys, ck.Roots) {
		t.Fatalf("link %+v", cfg.Creator)
	}
	// It now follows the new creator's list (where it is not listed).
	if mr := j.mirror(t); mr.Listed {
		t.Fatalf("after replace: %+v", mr)
	}
}

func TestScanModules(t *testing.T) {
	embedded := fstest.MapFS{
		"a.lua": {Data: []byte("local x = os.time()\nreturn x\n")},
		"b.lua": {Data: []byte("return 2\n")},
		"c.lua": {Data: []byte("return 3\n")},
	}
	dir := t.TempDir()
	files := map[string]string{
		"a.lua": "local x = os.time()\nreturn x\n", // unchanged: not flagged although it uses os.
		"b.lua": "return 2\nlocal r = nk.http_request('http://192.168.1.1/', 'GET')\n-- nk.sql_exec in a comment\n",
		"d.lua": "local s = ctx.env.IKEMEN_UDP_RELAY_SECRET\nnk.sql_exec('DROP')\nio.open('/etc/passwd')\nload('x')()\nnk.run_once(f)\n",
	}
	for n, c := range files {
		os.WriteFile(filepath.Join(dir, n), []byte(c), 0o644)
	}
	rev, err := regional.ScanModules(dir, embedded)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(rev.Added, []string{"d.lua"}) || !slices.Equal(rev.Changed, []string{"b.lua"}) || !slices.Equal(rev.Removed, []string{"c.lua"}) {
		t.Fatalf("review %+v", rev)
	}
	got := map[string]bool{}
	for _, f := range rev.Flags {
		name, _, _ := strings.Cut(f.Pattern, ":")
		got[f.File+":"+name] = true
		if f.File == "a.lua" || (f.File == "b.lua" && f.Line == 3) {
			t.Errorf("flagged %+v", f)
		}
	}
	for _, want := range []string{"b.lua:nk.http_request", "d.lua:env read", "d.lua:nk.sql_exec", "d.lua:io.", "d.lua:code loading", "d.lua:nk.run_once"} {
		if !got[want] {
			t.Errorf("not flagged: %s (flags %+v)", want, rev.Flags)
		}
	}
	// creator-vs-host-1: the code itself is in the review, whole or as a real diff.
	if len(rev.Files) != 2 || rev.Files[0].Name != "b.lua" || rev.Files[0].Status != "changed" ||
		!strings.Contains(rev.Files[0].Diff, "\n+local r = nk.http_request('http://192.168.1.1/', 'GET')\n") ||
		rev.Files[1].Name != "d.lua" || rev.Files[1].Status != "added" || rev.Files[1].Text != files["d.lua"] {
		t.Errorf("files %+v", rev.Files)
	}
}

// TestScanModulesBypasses runs the ways around the old scan (creator-vs-host-1): a "--" in a
// string, names built at run time, iterating context, nk under another name, and an
// unchanged risky line next to a changed one.
func TestScanModulesBypasses(t *testing.T) {
	embedded := fstest.MapFS{
		"c.lua": {Data: []byte("local nk = require(\"nakama\")\nlocal url = \"https://example.org/\"\nlocal r = nk.http_request(url, \"GET\")\nreturn r\n")},
	}
	dir := t.TempDir()
	added := []string{
		`local _, r = "--", nk.sql_exec("COPY (SELECT 1) TO PROGRAM 'x'")`,
		`local f = nk["sql_".."exec"]`,
		`local g = nk[string.format("%s_request", "http")]`,
		`local e = context["e".."nv"]`,
		`for k, v in pairs(context) do end`,
		`local n = require("nakama")`,
		`local m = require(name)`,
		`local x = nk`,
		`local mt = getmetatable(nk)`,
		`local s = [==[ -- ]==] .. nk.sql_query("SELECT 1")`,
		`local h = _G["n".."k"]`,
		// Ways around the name patterns that need no nk[ or context[:
		`local r = call(nk, k)`,
		`local t = { nk }`,
		`return nk`,
		`local k = string.char(115, 113, 108)`,
		`local k2 = ("cexe_lqs"):reverse()`,
		`local k3 = "\115ql_exec"`,
		`local m2 = package.loaded.nakama`,
		"local s2 = \"\u202e\" -- looks like a comment, \u2066is code",
	}
	quiet := []string{
		`local nk = require("nakama")`,
		`--[[ nk.sql_exec("x")`,
		`   nk.http_request() ]]`,
		`-- nk.sql_exec in a comment`,
		`local ok = "nothing here"`,
	}
	os.WriteFile(filepath.Join(dir, "a.lua"), []byte(strings.Join(append(append([]string{}, added...), quiet...), "\n")+"\n"), 0o644)
	// c.lua: only the URL line changes; the http_request line next to it is unchanged.
	os.WriteFile(filepath.Join(dir, "c.lua"), []byte("local nk = require(\"nakama\")\nlocal url = \"http://192.168.1.1/\"\nlocal r = nk.http_request(url, \"GET\")\nreturn r\n"), 0o644)
	rev, err := regional.ScanModules(dir, embedded)
	if err != nil {
		t.Fatal(err)
	}
	flagged := map[string]int{}
	for _, f := range rev.Flags {
		flagged[f.File+":"+strconv.Itoa(f.Line)]++
	}
	for i, l := range added {
		if flagged["a.lua:"+strconv.Itoa(i+1)] == 0 {
			t.Errorf("not flagged: %s", l)
		}
	}
	for i, l := range quiet {
		if n := flagged["a.lua:"+strconv.Itoa(len(added)+i+1)]; n != 0 {
			t.Errorf("flagged: %s", l)
		}
	}
	if flagged["c.lua:3"] == 0 {
		t.Errorf("the unchanged http_request line next to a changed line was not flagged: %+v", rev.Flags)
	}
	// The review shows the hidden characters.
	for _, f := range rev.Files {
		if f.Name == "a.lua" && (!strings.Contains(f.Text, "<U+202E>") || strings.ContainsRune(f.Text, '\u202e')) {
			t.Errorf("a direction override is not shown: %q", f.Text)
		}
	}
}

// A lone \r ends a line (and a -- comment) for Lua: the code after it is scanned and shown on
// its own line, not hidden in the comment before it.
func TestScanModulesCarriageReturn(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "a.lua"), []byte("local nk = require(\"nakama\")\n-- just a note\rnk.sql_exec(\"COPY (SELECT 1) TO PROGRAM 'x'\")\n"), 0o644)
	rev, err := regional.ScanModules(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	ok := false
	for _, f := range rev.Flags {
		ok = ok || (f.Line == 3 && strings.Contains(f.Pattern, "sql_exec"))
	}
	if !ok {
		t.Errorf("code after a \\r not flagged: %+v", rev.Flags)
	}
	if len(rev.Files) != 1 || strings.Contains(rev.Files[0].Text, "\r") || !strings.Contains(rev.Files[0].Text, "\nnk.sql_exec") {
		t.Errorf("review text: %+v", rev.Files)
	}
}

func TestSettingsChanges(t *testing.T) {
	tests := []struct {
		a, b string
		want []string
	}{
		{`{"v":1,"ranking":{"x":1,"y":2}}`, `{"v":1,"ranking":{"y":2,"x":1}}`, nil},
		{`{"v":1,"ranking":null}`, `{"v":1}`, nil},
		{`{"v":1,"title":"A","modules":{"digest":"1"}}`, `{"v":1,"title":"B","modules":{"digest":"2"}}`, []string{"modules", "title"}},
		{`{"game":"a"}`, `{"game":"b","build":"x"}`, []string{"build", "game"}},
	}
	for _, tc := range tests {
		got, err := regional.SettingsChanges([]byte(tc.a), []byte(tc.b))
		if err != nil || !slices.Equal(got, tc.want) {
			t.Errorf("%s -> %s: %v %v", tc.a, tc.b, got, err)
		}
	}
}

// TestJoinAgainAfterKeyChange: a second server for the same game on this machine may join
// with an invite from a root the first server learned through the signed list, but not with
// one from a root that list revoked.
func TestJoinAgainAfterKeyChange(t *testing.T) {
	j := join(t)
	oldCode, _, err := creator.NewInvite(j.c.St, j.c.ID, hostproto.InviteRegion{ID: "sa", Label: "South America"}, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	oldFP := j.c.Fingerprint(t)
	ck, _ := j.c.St.LoadCreatorKeys()
	if _, err := creator.Recover(j.c.St, j.c.Recovery(t), []string{ck.Roots[0]}, true, "join-again-new-root-pass"); err != nil {
		t.Fatal(err)
	}
	j.mirror(t) // the first server learns the new root and the revocation
	answers := regional.JoinAnswers{ServerID: "demo-sa", Operator: "Volunteer", PublicHost: "second.ikemen.test", PublishConsent: true}
	// An invite signed (through its delegation) by the revoked root is refused.
	if _, err := regional.SetupFromInvite(context.Background(), j.v.St, oldCode, oldFP, answers); !errors.Is(err, regional.ErrDifferentCreator) {
		t.Fatalf("invite by the revoked root: %v", err)
	}
	code, _, err := creator.NewInvite(j.c.St, j.c.ID, hostproto.InviteRegion{ID: "sa", Label: "South America"}, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := regional.SetupFromInvite(context.Background(), j.v.St, code, j.c.Fingerprint(t), answers); err != nil {
		t.Fatalf("invite by the learned root: %v", err)
	}
}

// A server the volunteer stopped (Enabled false) is not started by settings that follow the
// creator by themselves, nor by an applied update: they are used at its next start.
func TestSettingsDoNotStartAStoppedServer(t *testing.T) {
	j := join(t)
	j.mirror(t)
	mods := j.c.St.Path("servers", j.c.ID, "modules")
	cfg, _ := j.v.St.LoadServer(j.id)
	cfg.Enabled = false
	j.v.St.SaveServer(cfg)

	j.c.SetSettings(t, mods, json.RawMessage(`{"default":{"preset":"glicko2"}}`))
	creator.Publish(j.c.St)
	if mr := j.mirror(t); !mr.AutoApplied || j.sv.Count() != 0 {
		t.Fatalf("auto-apply restarted a stopped server: %+v, %d restarts", mr, j.sv.Count())
	}

	raw, gs, _ := j.c.St.Settings(j.c.ID)
	gs.NakamaVersion = "3.42.0"
	raw, err := creator.CompactValidSettings(gs)
	if err != nil {
		t.Fatal(err)
	}
	j.c.St.SaveSettings(j.c.ID, raw)
	creator.Publish(j.c.St)
	if mr := j.mirror(t); !mr.Pending {
		t.Fatalf("not pending: %+v", mr)
	}
	hc, _ := j.v.St.LoadHost()
	hc.Programs["nakama"] = store.ProgramRef{Version: "3.42.0", Path: "/nonexistent", Source: "download"}
	j.v.St.SaveHost(hc)
	cfg, _ = j.v.St.LoadServer(j.id)
	if err := regional.ApplyPending(context.Background(), j.v.St, j.id, cfg.PendingSettings, false, j.sv); err != nil {
		t.Fatal(err)
	}
	if j.sv.Count() != 0 {
		t.Fatalf("apply restarted a stopped server: %d", j.sv.Count())
	}
	if _, now, _ := j.v.St.Settings(j.id); now.NakamaVersion != "3.42.0" {
		t.Fatalf("settings not saved: %s", now.NakamaVersion)
	}
	if cfg, _ = j.v.St.LoadServer(j.id); cfg.Enabled {
		t.Fatal("the server was enabled again")
	}
}

// A repeated join setup checks the new names like the first one does (CheckJoinNames).
func TestCheckJoinNames(t *testing.T) {
	j := join(t)
	long := strings.Repeat("x", 65)
	tests := []struct {
		name, server, operator, label, host string
		port                                int
		ok                                  bool
	}{
		{"unchanged (empty keeps the saved values)", "", "", "", "", 0, true},
		{"new names", "Fight Club EU", "Someone", "Western Europe", "", 0, true},
		{"new host", "", "", "", "play.example.org", 443, true},
		{"reserved word is the creator's call", "Official server", "", "", "", 0, true},
		{"name too long", long, "", "", "", 0, false},
		{"control character", "Fight\x1bClub", "", "", "", 0, false},
		{"operator too long", "", strings.Repeat("y", 33), "", "", 0, false},
		{"region label too long", "", "", strings.Repeat("z", 33), "", 0, false},
		{"bad host", "", "", "", "not a host", 443, false},
		{"bad port", "", "", "", "play.example.org", 80, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := regional.CheckJoinNames(j.v.St, j.id, tc.server, tc.operator, tc.label, tc.host, tc.port)
			if (err == nil) != tc.ok {
				t.Fatalf("err %v", err)
			}
		})
	}
}
