package creator_test

// The §7.2 steps 2-4c flows, driven through the Go functions with HTTPS test servers standing
// in for Caddy and Nakama and a recording restarter standing in for the supervisor. At the
// end every code, list, info.json, export file, bundle and zip made on the way is searched for
// every secret the three machines hold.

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/creator"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/creator/creatortest"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/gamefolder"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/probe"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/probe/probetest"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/publicinfo"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/regional"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/store"
	"github.com/ikemen-engine/Ikemen-GO/nakama/hostproto"
)

// outputs collects everything the flows produced that leaves a machine.
type outputs struct {
	blobs map[string][]byte
}

func (o *outputs) add(name string, b []byte) {
	if o.blobs == nil {
		o.blobs = map[string][]byte{}
	}
	o.blobs[name] = append([]byte(nil), b...)
	// Envelopes also hide their payload in base64: add it decoded.
	if env, err := hostproto.UnmarshalEnvelope(b); err == nil {
		o.addEnvelope(name, env)
	}
}

func (o *outputs) addEnvelope(name string, env hostproto.Envelope) {
	if p, err := env.PayloadBytes(); err == nil {
		o.blobs[name+"#payload"] = p
	}
	if env.Delegation != nil {
		if p, err := env.Delegation.PayloadBytes(); err == nil {
			o.blobs[name+"#delegation"] = p
		}
	}
}

func (o *outputs) addCode(t *testing.T, name, code string) {
	t.Helper()
	o.add(name, []byte(code))
	env, err := hostproto.DecodeCode(code)
	if err != nil {
		t.Fatal(err)
	}
	o.add(name+"#json", hostproto.MarshalEnvelope(env))
}

// addTree adds every file under dir; tar.gz bundles and zips are opened.
func (o *outputs) addTree(t *testing.T, dir string) {
	t.Helper()
	filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		switch {
		case strings.HasSuffix(p, ".tar.gz"):
			gz, err := gzip.NewReader(bytes.NewReader(b))
			if err != nil {
				t.Fatal(err)
			}
			tr := tar.NewReader(gz)
			for {
				h, err := tr.Next()
				if err != nil {
					break
				}
				c, _ := io.ReadAll(tr)
				o.add(p+"!"+h.Name, c)
			}
		case strings.HasSuffix(p, ".zip"):
			o.addZip(t, p)
		default:
			o.add(p, b)
		}
		return nil
	})
}

func (o *outputs) addZip(t *testing.T, p string) {
	t.Helper()
	zr, err := zip.OpenReader(p)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		c, _ := io.ReadAll(rc)
		rc.Close()
		o.add(p+"!"+f.Name, c)
	}
}

// hits lists the outputs holding a secret (by the secret's index, never its value).
func (o *outputs) hits(secrets []string) []string {
	var out []string
	for name, b := range o.blobs {
		for i, s := range secrets {
			if len(s) >= 8 && bytes.Contains(b, []byte(s)) {
				out = append(out, fmt.Sprintf("secret %d of %d in %s", i+1, len(secrets), name))
			}
		}
	}
	return out
}

// grep fails the test when any secret occurs in any output, after checking that the search
// does find a planted one.
func (o *outputs) grep(t *testing.T, secrets []string) {
	t.Helper()
	if len(o.blobs) < 20 || len(secrets) < 20 {
		t.Fatalf("only %d outputs and %d secrets collected", len(o.blobs), len(secrets))
	}
	canary := outputs{}
	canary.add("canary", []byte("x"+secrets[len(secrets)/2]+"x"))
	if len(canary.hits(secrets)) == 0 {
		t.Fatal("the secret search misses a planted secret")
	}
	for _, h := range o.hits(secrets) {
		t.Error(h)
	}
}

func secretsOf(t *testing.T, sts ...*store.Store) []string {
	t.Helper()
	var out []string
	for _, st := range sts {
		s, err := publicinfo.KnownSecrets(st)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, s...)
	}
	return out
}

func readList(t *testing.T, path string) (hostproto.Envelope, hostproto.ServerList) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	env, err := hostproto.UnmarshalEnvelope(b)
	if err != nil {
		t.Fatal(err)
	}
	p, _ := env.PayloadBytes()
	var l hostproto.ServerList
	if err := json.Unmarshal(p, &l); err != nil {
		t.Fatal(err)
	}
	return env, l
}

func setupRegional(t *testing.T, env *probetest.Env) {
	t.Helper()
	oldHTTP, oldEmb := regional.HTTPClient, regional.EmbeddedModules
	regional.HTTPClient = env.Client
	regional.EmbeddedModules = os.DirFS(creatortest.ModulesDir())
	t.Cleanup(func() { regional.HTTPClient, regional.EmbeddedModules = oldHTTP, oldEmb })
}

func TestFlow(t *testing.T) {
	env := probetest.New(t)
	setupRegional(t, env)
	ctx := context.Background()
	var out outputs
	prober := probe.NewProber(env.Client())

	// ---- Step 2: the creator instance. ----
	c := creatortest.NewCreator(t, env, "creator.ikemen.test")
	if err := c.St.SetDuckDNSToken("duckdns-test-token-0001"); err != nil {
		t.Fatal(err)
	}
	if _, err := publicinfo.WriteInfo(c.St, c.ID); err != nil {
		t.Fatal(err)
	}
	roots, recovery, _ := c.St.CreatorPublic()
	listID := mustList(t, c.St).ListID
	anchors := hostproto.TrustAnchors{Roots: roots, Recovery: recovery, ListID: listID}
	served := filepath.Join(publicinfo.PublicDir(c.St, c.ID), "servers.json")
	lenv, first := readList(t, served)
	if _, _, err := hostproto.VerifyList(lenv, anchors, hostproto.TrustState{}, time.Now()); err != nil {
		t.Fatalf("published list: %v", err)
	}
	if lenv.Delegation == nil || len(first.Servers) != 1 || first.DefaultServer != c.ID {
		t.Fatalf("first list %+v", first)
	}
	hk, _ := c.St.HostKey()
	res, err := prober.Check(ctx, c.Host.Name, c.Host.Port, mustCfg(t, c.St, c.ID).ServerKey, hk.Public().(ed25519.PublicKey))
	if err != nil || !res.OK() {
		t.Fatalf("creator info.json / healthcheck / key: %v %+v", err, res)
	}

	// ---- Step 3: invite, volunteer setup, reply, approval. ----
	code, inv, err := creator.NewInvite(c.St, c.ID, hostproto.InviteRegion{ID: "sa", Label: "South America", Locked: true}, "met at the local tournament", 0)
	if err != nil {
		t.Fatal(err)
	}
	out.addCode(t, "invite", code)
	if strings.Contains(code, c.Fingerprint(t)) || strings.Contains(string(mustDecode(t, code)), "met at the local") {
		t.Fatal("the invite carries the fingerprint or the private note")
	}
	v := creatortest.NewVolunteer(t, env, "volunteer.ikemen.test")
	if err := v.St.SetDuckDNSToken("duckdns-test-token-0002"); err != nil {
		t.Fatal(err)
	}
	fp := c.Fingerprint(t)
	sum, err := regional.ParseInvite(ctx, env.Client(), code, fp[:14])
	if err != nil {
		t.Fatal(err)
	}
	if !sum.Official || sum.List == nil || sum.Review != nil || len(sum.RankingLines) == 0 {
		t.Fatalf("summary: official %v list %v review %v lines %d warn %q modules %q", sum.Official, sum.List != nil, sum.Review, len(sum.RankingLines), sum.ListWarning, sum.ModulesError)
	}
	vcfg, err := regional.SetupFromInvite(ctx, v.St, code, strings.ReplaceAll(fp, "-", "")[:12], regional.JoinAnswers{
		Operator: "Volunteer", PublicHost: v.Host.Name, PublicPort: v.Host.Port, PublishConsent: true})
	if err != nil {
		t.Fatal(err)
	}
	if vcfg.ID != "demo-sa" || vcfg.Creator.ListID != inv.ListID || !vcfg.AutoApplySettings {
		t.Fatalf("volunteer config %+v", vcfg)
	}
	v.Serve(t, vcfg.ID)
	reply, err := regional.Reply(v.St, vcfg.ID)
	if err != nil {
		t.Fatal(err)
	}
	out.addCode(t, "reply", reply)
	rep, err := creator.CheckReply(ctx, c.St, reply, prober)
	if err != nil {
		t.Fatal(err)
	}
	if !rep.OK {
		t.Fatalf("report: %+v", rep.Lines)
	}
	list, err := creator.AcceptReply(ctx, c.St, reply, prober, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(list.Servers) != 2 || list.Mirrors[0] != publicinfo.WellKnownURL(v.Host.Name, v.Host.Port, "servers.json") {
		t.Fatalf("list after approval %+v", list)
	}
	if invs, _ := creator.ListInvites(c.St); invs[0].Status != creator.InviteUsed || invs[0].UsedBy != "demo-sa" {
		t.Fatalf("invite %+v", invs[0])
	}
	sv := &creatortest.Restarter{}
	mr, err := regional.MirrorOnce(ctx, v.St, vcfg.ID, sv)
	if err != nil {
		t.Fatal(err)
	}
	if !mr.Listed || mr.Seq != list.Seq || !mr.Wrote || sv.Count() != 0 {
		t.Fatalf("mirror %+v", mr)
	}
	vinfo, err := publicinfo.WriteInfo(v.St, vcfg.ID)
	if err != nil {
		t.Fatal(err)
	}
	if vinfo.CreatorSeenAt.IsZero() || vinfo.ListSeq != list.Seq {
		t.Fatalf("volunteer info %+v", vinfo)
	}
	polls, err := creator.PollHosts(ctx, c.St, prober)
	if err != nil || len(polls) != 1 || !polls[0].Healthy || !polls[0].InfoOK || !polls[0].DigestMatch || polls[0].MirroredSeq != list.Seq {
		t.Fatalf("poll %v %+v", err, polls)
	}

	// ---- Step 4: a ranking change follows; a modules change waits for the OK. ----
	mods := c.St.Path("servers", c.ID, "modules")
	newRaw := c.SetSettings(t, mods, json.RawMessage(`{"default":{"preset":"glicko2"}}`))
	if _, err := creator.Publish(c.St); err != nil {
		t.Fatal(err)
	}
	mr, err = regional.MirrorOnce(ctx, v.St, vcfg.ID, sv)
	if err != nil {
		t.Fatal(err)
	}
	vraw, _, _ := v.St.Settings(vcfg.ID)
	if !mr.AutoApplied || sv.Count() != 1 || !bytes.Equal(vraw, newRaw) || !slices.Equal(mr.Changed, []string{"ranking"}) {
		t.Fatalf("ranking change: %+v restarts %d", mr, sv.Count())
	}
	f, _ := os.OpenFile(filepath.Join(mods, "ikemen_ranking.lua"), os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString("\n-- a creator's comment\n")
	f.Close()
	modsRaw := c.SetSettings(t, mods, json.RawMessage(`{"default":{"preset":"glicko2"}}`))
	if _, err := creator.Publish(c.St); err != nil {
		t.Fatal(err)
	}
	mr, err = regional.MirrorOnce(ctx, v.St, vcfg.ID, sv)
	if err != nil {
		t.Fatal(err)
	}
	vcfg = mustCfg(t, v.St, vcfg.ID)
	if !mr.Pending || mr.AutoApplied || sv.Count() != 1 || vcfg.PendingSettings != hostproto.SettingsDigest(modsRaw) {
		t.Fatalf("modules change: %+v pending %q", mr, vcfg.PendingSettings)
	}
	pend, err := regional.ReviewPending(ctx, v.St, vcfg.ID)
	if err != nil {
		t.Fatal(err)
	}
	if pend.Official || pend.Review == nil || !slices.Equal(pend.Review.Changed, []string{"ikemen_ranking.lua"}) || !slices.Contains(pend.Changed, "modules") {
		t.Fatalf("review %+v", pend)
	}
	// Custom modules: the OK names the reviewed update and accepts the custom code.
	if err := regional.ApplyPending(ctx, v.St, vcfg.ID, pend.Digest, false, sv); !errors.Is(err, regional.ErrCustomModules) {
		t.Fatalf("custom modules applied without the accept: %v", err)
	}
	if err := regional.ApplyPending(ctx, v.St, vcfg.ID, "sha256:"+strings.Repeat("0", 64), true, sv); !errors.Is(err, regional.ErrPendingChanged) {
		t.Fatalf("another update applied: %v", err)
	}
	if sv.Count() != 1 || mustCfg(t, v.St, vcfg.ID).PendingSettings == "" {
		t.Fatal("a refused OK changed something")
	}
	if err := regional.ApplyPending(ctx, v.St, vcfg.ID, pend.Digest, true, sv); err != nil {
		t.Fatal(err)
	}
	vcfg = mustCfg(t, v.St, vcfg.ID)
	vraw, _, _ = v.St.Settings(vcfg.ID)
	if sv.Count() != 2 || vcfg.PendingSettings != "" || !bytes.Equal(vraw, modsRaw) || !strings.HasPrefix(vcfg.ModulesSource, "bundle:") {
		t.Fatalf("after ApplyPending: %+v", vcfg)
	}
	v.Serve(t, vcfg.ID)

	// ---- Step 4b: key operations. ----
	root := c.Root(t)
	if err := creator.Delegate(c.St, root, 90); err != nil {
		t.Fatal(err)
	}
	mustMirror(t, v, vcfg.ID, sv)
	// A thief with the publishing key pushes seq a day ahead.
	thiefPriv, thiefDeleg, err := c.St.PublishingKey()
	if err != nil {
		t.Fatal(err)
	}
	thiefKey := hostproto.FormatPublicKey(thiefPriv.Public().(ed25519.PublicKey))
	now := time.Now().UTC().Truncate(time.Second)
	_, cur := readList(t, served)
	stolen := cur
	stolen.Seq, stolen.IssuedAt, stolen.ExpiresAt = now.Unix()+86400, now, now.Add(30*24*time.Hour)
	stolen.Servers = stolen.Servers[:1] // drops the regional host
	writeSigned(t, served, stolen, thiefPriv, thiefDeleg)
	if mr := mustMirror(t, v, vcfg.ID, sv); mr.Seq != stolen.Seq || mr.Listed {
		t.Fatalf("the stolen list should be accepted by the volunteer: %+v", mr)
	}
	if err := creator.RevokePublishing(c.St, root); err != nil {
		t.Fatal(err)
	}
	// The revocation list stays served: a new delegation alone is no reason to replace it.
	if need, err := creator.NeedsPublish(c.St, time.Now()); err != nil || need {
		t.Fatalf("the publisher would replace the revocation list at once: %v %v", need, err)
	}
	mr = mustMirror(t, v, vcfg.ID, sv)
	trust, _ := regional.LoadTrust(v.St, vcfg.ID)
	if mr.Seq >= stolen.Seq || !slices.Contains(trust.Revoked, thiefKey) || !mr.Listed {
		t.Fatalf("revocation not followed: %+v trust %+v", mr, trust)
	}
	stolen.Seq, stolen.IssuedAt = stolen.Seq+1, now.Add(time.Second)
	writeSigned(t, served, stolen, thiefPriv, thiefDeleg)
	if _, err := regional.MirrorOnce(ctx, v.St, vcfg.ID, sv); err == nil {
		t.Fatal("a list by the revoked key was accepted")
	}
	if _, err := creator.Publish(c.St); err != nil { // the creator's server is serving its own list again
		t.Fatal(err)
	}
	mustMirror(t, v, vcfg.ID, sv)

	// Recovery: revoke the root, add a new one; the volunteer and a new player with an old
	// zip both follow.
	oldRoot := hostproto.FormatPublicKey(root.Pub)
	rec := c.Recovery(t)
	newRootFile, err := creator.Recover(c.St, rec, []string{oldRoot}, true, "test-new-root-passphrase")
	if err != nil {
		t.Fatal(err)
	}
	ls := mustList(t, c.St)
	recEnv, recList := readList(t, served)
	if !slices.Contains(recList.Keys.Revoked, oldRoot) || len(recList.Keys.Next) != 1 {
		t.Fatalf("recovery list keys %+v", recList.Keys)
	}
	// A player who sees the recovery list learns the new root and drops the old one.
	vtrust, _ := regional.LoadTrust(v.St, vcfg.ID)
	_, st2, err := hostproto.VerifyList(recEnv, anchors, vtrust, time.Now())
	if err != nil || !slices.Contains(st2.Revoked, oldRoot) || !slices.Contains(st2.LearnedRoots, recList.Keys.Next[0]) {
		t.Fatalf("recovery list: %v %+v", err, st2)
	}
	mr = mustMirror(t, v, vcfg.ID, sv)
	if !mr.Listed || mr.Seq != ls.Seq {
		t.Fatalf("after recovery: %+v", mr)
	}
	// The recovery list stays served until the list changes, so players who fetch later
	// still learn the revocation; a player with the first zip accepts it directly.
	if need, err := creator.NeedsPublish(c.St, time.Now()); err != nil || need {
		t.Fatalf("the publisher would replace the recovery list at once: %v %v", need, err)
	}
	if _, _, err := hostproto.VerifyList(recEnv, anchors, hostproto.TrustState{}, time.Now()); err != nil {
		t.Fatalf("an old zip refuses the recovery list: %v", err)
	}
	// The next ordinary list (here forced, as after a change): a new player with the first
	// zip (old root only) who never saw the recovery list follows thanks to the recovery
	// key's co-signature on the new delegation.
	if _, err := creator.Publish(c.St); err != nil {
		t.Fatal(err)
	}
	mustMirror(t, v, vcfg.ID, sv)
	latest, _ := readList(t, served)
	if _, _, err := hostproto.VerifyList(latest, anchors, hostproto.TrustState{}, time.Now()); err != nil {
		t.Fatalf("an old zip refuses the list after recovery: %v", err)
	}
	newRoot, err := store.OpenKeyFile(newRootFile, "test-new-root-passphrase")
	if err != nil {
		t.Fatal(err)
	}
	defer newRoot.Close()
	if err := creator.Delegate(c.St, newRoot, 0); !errors.Is(err, creator.ErrRecoveryCosign) {
		t.Fatalf("renewal by the new root alone: %v", err)
	}
	if err := creator.Delegate(c.St, newRoot, 0, rec); err != nil {
		t.Fatal(err)
	}
	latest, _ = readList(t, served)
	if _, _, err := hostproto.VerifyList(latest, anchors, hostproto.TrustState{}, time.Now()); err != nil {
		t.Fatalf("an old zip refuses the renewed list: %v", err)
	}
	mustMirror(t, v, vcfg.ID, sv)
	if fp2, _ := creator.Fingerprint(c.St); fp2 == fp {
		t.Fatal("the fingerprint did not move to the new root")
	}

	// The creator's game folder and zip.
	game := makeGame(t)
	own, err := creator.OwnProfile(c.St, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	d, err := creator.Directory(c.St)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := gamefolder.WriteServersJSON(game, []hostproto.ClientProfile{own}, d); err != nil {
		t.Fatal(err)
	}
	dist := filepath.Join(t.TempDir(), "dist")
	zips, err := gamefolder.PackageZip(game, gamefolder.ZipOptions{OutDir: dist, Store: c.St})
	if err != nil {
		t.Fatal(err)
	}
	if len(zips) != 1 || !strings.HasSuffix(zips[0], "DemoOnline1-linux.zip") {
		t.Fatalf("zips %v", zips)
	}

	// ---- Step 4c: a list-only creator for an existing server, and a fresh volunteer. ----
	ext := creatortest.OpenStore(t, "external")
	exportHost := creatortest.NewHost(t, env, "existing.ikemen.test")
	exportDir := filepath.Join(t.TempDir(), "export")
	exportHost.Dir.Store(exportDir)
	exportHost.Key.Store("existingserverkey0001")
	yml := filepath.Join(t.TempDir(), "nakama.yml")
	relaySecret := "existing-relay-secret-not-for-lists"
	os.WriteFile(yml, []byte("name: existing\nruntime:\n  path: \""+filepath.ToSlash(mods)+"\"\n  http_key: \"existing-http-key-secret\"\n  env:\n"+
		"    - \"IKEMEN_RANKING={\\\"default\\\":{\\\"preset\\\":\\\"elo\\\"}}\"\n"+
		"    - \"IKEMEN_RANKED_CLAIM_MINUTES=20\"\n"+
		"    - \"IKEMEN_UDP_RELAY_SECRET="+relaySecret+"\"\n"+
		"console:\n  password: \"existing-console-password\"\n"), 0o600)
	err = creator.SetupExternal(ext, creator.ExternalAnswers{
		ServerID: "demo-existing", Title: "Demo Existing", Region: "eu", RegionLabel: "Europe",
		PublicHost: exportHost.Name, PublicPort: exportHost.Port, ServerKey: "existingserverkey0001",
		Game: "demo", Build: "DemoOnline1", CreatorName: "DemoMaker", NakamaVersion: "3.41.0",
		NakamaYAML: yml, StunServers: []string{"stun.ikemen.test:3478"}, ExportDir: exportDir,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, egs, _ := ext.Settings("demo-existing")
	if string(egs.Ranking) != `{"default":{"preset":"elo"}}` || egs.RankedEnv["IKEMEN_RANKED_CLAIM_MINUTES"] != "20" {
		t.Fatalf("imported settings %+v", egs)
	}
	if _, _, err := creator.SetupKeys(ext, creatortest.RootPass, "", false); err != nil {
		t.Fatal(err)
	}
	if ext.HasLocalRoot() {
		t.Fatal("the root key was kept although keepRoot was false")
	}
	if _, err := creator.Publish(ext); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"servers.json", "info.json", "modules/" + egs.Modules.SHA256 + ".tar.gz"} {
		if _, err := os.Stat(filepath.Join(exportDir, filepath.FromSlash(f))); err != nil {
			t.Fatalf("export folder: %v", err)
		}
	}
	snippet, _ := creator.CaddySnippet(exportDir)
	if !strings.Contains(snippet, "handle_path /.well-known/ikemen/*") {
		t.Fatalf("snippet %q", snippet)
	}
	for _, p := range []string{"pg", "nakama.yml", "database.yml"} {
		if _, err := os.Stat(ext.Path("servers", "demo-existing", p)); err == nil {
			t.Fatalf("list-only mode made %s", p)
		}
	}
	if ecfg := mustCfg(t, ext, "demo-existing"); ecfg.Enabled || ecfg.Role != store.RoleCreatorExternal {
		t.Fatalf("list-only server %+v", ecfg)
	}
	code2, _, err := creator.NewInvite(ext, "demo-existing", hostproto.InviteRegion{ID: "oce", Label: "Oceania"}, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	out.addCode(t, "invite2", code2)
	efp, _ := creator.Fingerprint(ext)
	v2 := creatortest.NewVolunteer(t, env, "second.ikemen.test")
	v2cfg, err := regional.SetupFromInvite(ctx, v2.St, code2, efp, regional.JoinAnswers{
		Operator: "Second", PublicHost: v2.Host.Name, PublicPort: v2.Host.Port, PublishConsent: true,
		AcceptCustomModules: true}) // the existing server runs the edited modules
	if err != nil {
		t.Fatal(err)
	}
	v2.Serve(t, v2cfg.ID)
	reply2, err := regional.Reply(v2.St, v2cfg.ID)
	if err != nil {
		t.Fatal(err)
	}
	out.addCode(t, "reply2", reply2)
	if _, err := creator.AcceptReply(ctx, ext, reply2, prober, false); err != nil {
		t.Fatal(err)
	}
	if mr := mustMirror(t, v2, v2cfg.ID, sv); !mr.Listed {
		t.Fatalf("second volunteer %+v", mr)
	}

	// ---- No secret in anything that left a machine. ----
	for _, st := range []*store.Store{c.St, v.St, ext, v2.St} {
		out.addTree(t, st.Path("public"))
		out.addTree(t, st.Path("creator", "published"))
	}
	out.addTree(t, exportDir)
	out.addTree(t, dist)
	secrets := secretsOf(t, c.St, v.St, ext, v2.St)
	secrets = append(secrets, creatortest.RootPass, creatortest.RecoveryPass, "test-new-root-passphrase",
		relaySecret, "existing-http-key-secret", "existing-console-password")
	out.grep(t, secrets)
}

func mustDecode(t *testing.T, code string) []byte {
	t.Helper()
	env, err := hostproto.DecodeCode(code)
	if err != nil {
		t.Fatal(err)
	}
	p, _ := env.PayloadBytes()
	return p
}

func mustCfg(t *testing.T, st *store.Store, id string) store.ServerConfig {
	t.Helper()
	cfg, err := st.LoadServer(id)
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func mustList(t *testing.T, st *store.Store) creator.ListState {
	t.Helper()
	ls, err := creator.LoadListState(st)
	if err != nil {
		t.Fatal(err)
	}
	return ls
}

func mustMirror(t *testing.T, v *creatortest.Volunteer, id string, sv *creatortest.Restarter) regional.MirrorResult {
	t.Helper()
	mr, err := regional.MirrorOnce(context.Background(), v.St, id, sv)
	if err != nil {
		t.Fatal(err)
	}
	return mr
}

// writeSigned signs l with a publishing key and its delegation and writes it to path.
func writeSigned(t *testing.T, path string, l hostproto.ServerList, priv ed25519.PrivateKey, deleg *hostproto.Envelope) {
	t.Helper()
	p, err := json.Marshal(l)
	if err != nil {
		t.Fatal(err)
	}
	env, err := hostproto.Sign(hostproto.KindServerList, p, priv)
	if err != nil {
		t.Fatal(err)
	}
	env.Delegation = deleg
	if err := os.WriteFile(path, hostproto.MarshalEnvelope(env), 0o644); err != nil {
		t.Fatal(err)
	}
}

// makeGame is a small fork game folder: a Linux program, the online scripts and the default
// screenpack.
func makeGame(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "Demo")
	files := map[string]string{
		"Ikemen_GO_Linux":            "\x7fELF fake program",
		"external/script/online.lua": "nakama.connect()\n",
		"data/system.def":            "[Title Info]\nmenu.itemname.exit = EXIT\n",
		"chars/kfm/kfm.def":          "[Info]\nname = \"Kung Fu Man\"\n",
		"save/config.ini":            "[Config]\nMotif = data/system.def\n",
		"save/nakama_device_id":      "this-pc-device-id",
	}
	for n, c := range files {
		p := filepath.Join(dir, filepath.FromSlash(n))
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}
