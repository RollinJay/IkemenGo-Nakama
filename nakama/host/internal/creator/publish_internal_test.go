package creator

import (
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/publicinfo"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/store"
	"github.com/ikemen-engine/Ikemen-GO/nakama/hostproto"
)

const (
	rootPass = "unit-root-passphrase-1"
	recPass  = "unit-recovery-passphrase-2"
)

// unitCreator is a creator without network: settings, keys and a first list.
func unitCreator(t *testing.T) (st *store.Store, id string, rootFile, recFile []byte) {
	t.Helper()
	t.Setenv("IKEMEN_HOST_TEST", "1")
	st, err := store.Open(filepath.Join(t.TempDir(), "data"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	id = "unit-main"
	cfg := store.ServerConfig{ID: id, Role: store.RoleCreator, Title: "Unit Online", Region: "eu", RegionLabel: "Europe",
		PublicHost: "creator.ikemen.test", PublicPort: 443, ServerKey: "0123456789abcdef01234567", ModulesSource: "embedded"}
	if err := st.SaveServer(cfg); err != nil {
		t.Fatal(err)
	}
	mods := st.Path("servers", id, "modules")
	os.MkdirAll(mods, 0o755)
	os.WriteFile(filepath.Join(mods, "main.lua"), []byte("return {}\n"), 0o644)
	setRanking(t, st, id, `{"default":{"preset":"elo"}}`)
	if err := SetDefaultServer(st, id, nil); err != nil {
		t.Fatal(err)
	}
	if rootFile, recFile, err = SetupKeys(st, rootPass, recPass, true); err != nil {
		t.Fatal(err)
	}
	return st, id, rootFile, recFile
}

func setRanking(t *testing.T, st *store.Store, id, ranking string) {
	t.Helper()
	ref, err := publicinfo.PublishModules(st, id, st.Path("servers", id, "modules"))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := CompactValidSettings(hostproto.GameSettings{V: 1, Game: "unit", Build: "UnitOnline1", Title: "Unit Online",
		CreatorName: "UnitMaker", NakamaVersion: "3.41.0", Modules: ref, Ranking: json.RawMessage(ranking)})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveSettings(id, raw); err != nil {
		t.Fatal(err)
	}
}

func open(t *testing.T, file []byte, pass string) *store.Unlocked {
	t.Helper()
	u, err := store.OpenKeyFile(file, pass)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(u.Close)
	return u
}

func TestPublishRules(t *testing.T) {
	st, id, rootFile, _ := unitCreator(t)
	now := time.Now()
	var prev int64
	for i := 0; i < 3; i++ {
		l, err := publish(st, listSigning{}, now) // the same second each time
		if err != nil {
			t.Fatal(err)
		}
		if l.Seq <= prev || l.Seq > l.IssuedAt.Unix()+86400 {
			t.Fatalf("seq %d after %d (issued %v)", l.Seq, prev, l.IssuedAt)
		}
		if l.ExpiresAt.Sub(l.IssuedAt) != ListLifetime {
			t.Fatalf("lifetime %v", l.ExpiresAt.Sub(l.IssuedAt))
		}
		prev = l.Seq
	}
	env, seq, err := LatestPublished(st)
	if err != nil || seq != prev || env.Delegation == nil || len(env.Sigs) != 1 {
		t.Fatalf("latest: %v %d %+v", err, seq, env)
	}

	// The publisher: nothing to do right after a publish; a change or 7 days make it publish.
	if need, err := NeedsPublish(st, time.Now()); err != nil || need {
		t.Fatalf("needs publish right after one: %v %v", need, err)
	}
	if need, _ := NeedsPublish(st, time.Now().Add(RepublishAfter)); !need {
		t.Fatal("no republish after 7 days")
	}
	setRanking(t, st, id, `{"default":{"preset":"glicko2"}}`)
	if need, _ := NeedsPublish(st, time.Now()); !need {
		t.Fatal("no publish after a settings change")
	}
	(&publisherJob{st: st}).tick(time.Now())
	if ls, _ := LoadListState(st); ls.Seq <= prev || ls.LastError != "" {
		t.Fatalf("publisher job did not publish: %+v", ls)
	}

	// Renewal reminders and the 120-day limit.
	root := open(t, rootFile, rootPass)
	if err := Delegate(st, root, 121); err == nil {
		t.Fatal("a 121-day delegation was made")
	}
	if err := Delegate(st, root, 20); err != nil {
		t.Fatal(err)
	}
	if info, err := DelegationStatus(st, time.Now()); err != nil || !info.RenewSoon || info.Expired {
		t.Fatalf("status %+v %v", info, err)
	}

	// An expired delegation stops publishing; the job records why.
	priv, _, _ := st.PublishingKey()
	ls, _ := LoadListState(st)
	past := time.Now().Add(-100 * 24 * time.Hour)
	d := hostproto.Delegation{V: 1, ListID: ls.ListID, Key: hostproto.FormatPublicKey(priv.Public().(ed25519.PublicKey)),
		IssuedAt: past, ExpiresAt: past.Add(90 * 24 * time.Hour), Scope: []string{hostproto.ScopeList, hostproto.ScopeInvite}}
	p, _ := json.Marshal(d)
	denv, err := root.Sign(hostproto.KindDelegation, p)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveDelegation(denv); err != nil {
		t.Fatal(err)
	}
	if _, err := Publish(st); !errors.Is(err, ErrDelegationExpired) {
		t.Fatalf("published with an expired delegation: %v", err)
	}
	if _, _, err := NewInvite(st, id, hostproto.InviteRegion{ID: "sa", Label: "South America"}, "", 0); !errors.Is(err, ErrDelegationExpired) {
		t.Fatalf("invite with an expired delegation: %v", err)
	}
	before, _ := LoadListState(st)
	(&publisherJob{st: st}).tick(time.Now().Add(RepublishAfter))
	after, _ := LoadListState(st)
	if after.Seq != before.Seq || !strings.Contains(after.LastError, "expired") {
		t.Fatalf("job with an expired delegation: %+v", after)
	}
	if info, _ := DelegationStatus(st, time.Now()); !info.Expired {
		t.Fatal("not reported expired")
	}
	if err := Delegate(st, root, 0); err != nil {
		t.Fatal(err)
	}
	if ls, _ := LoadListState(st); ls.Seq <= after.Seq || ls.LastError != "" {
		t.Fatalf("renewal did not publish: %+v", ls)
	}
}

func TestPublishRefusesSecrets(t *testing.T) {
	st, id, _, _ := unitCreator(t)
	x, err := st.Secrets(id)
	if err != nil {
		t.Fatal(err)
	}
	relay, _ := st.RelaySecret()
	for _, secret := range []string{x.ConsolePassword, relay} {
		setRanking(t, st, id, `{"default":{"preset":"elo","levels":{"label":"`+secret[:30]+`"}},"note":"`+secret+`"}`)
		if _, err := Publish(st); !errors.Is(err, hostproto.ErrSecretPresent) {
			t.Fatalf("published a list holding a secret: %v", err)
		}
		if _, _, err := NewInvite(st, id, hostproto.InviteRegion{ID: "sa", Label: "South America"}, "", 0); !errors.Is(err, hostproto.ErrSecretPresent) {
			t.Fatalf("made an invite holding a secret: %v", err)
		}
	}
}

func TestAddRootRotation(t *testing.T) {
	st, _, rootFile, _ := unitCreator(t)
	roots, recovery, _ := st.CreatorPublic()
	ls, _ := LoadListState(st)
	anchors := hostproto.TrustAnchors{Roots: roots, Recovery: recovery, ListID: ls.ListID}
	root := open(t, rootFile, rootPass)
	file, err := AddRoot(st, []*store.Unlocked{root}, "unit-second-root-pass")
	if err != nil {
		t.Fatal(err)
	}
	env, _, _ := LatestPublished(st)
	l, trust, err := hostproto.VerifyList(env, anchors, hostproto.TrustState{}, time.Now())
	if err != nil || len(l.Keys.Next) != 1 || !slices.Contains(trust.LearnedRoots, l.Keys.Next[0]) {
		t.Fatalf("rotation list: %v %+v", err, trust)
	}
	ck, _ := st.LoadCreatorKeys()
	if len(ck.Roots) != 2 || ck.Fingerprint != hostproto.Fingerprint(roots[0]) {
		t.Fatalf("creator keys %+v", ck)
	}
	// The new root is not in the zips yet: its delegations need the recovery co-signature.
	k2 := open(t, file, "unit-second-root-pass")
	if err := Delegate(st, k2, 0); !errors.Is(err, ErrRecoveryCosign) {
		t.Fatalf("delegation by an unshipped root: %v", err)
	}
	if err := SetShippedRoots(st, ck.Roots); err != nil {
		t.Fatal(err)
	}
	if err := Delegate(st, k2, 0); err != nil {
		t.Fatal(err)
	}
	// The next ordinary list verifies for a client that learned K2.
	env, _, _ = LatestPublished(st)
	if _, _, err := hostproto.VerifyList(env, anchors, trust, time.Now()); err != nil {
		t.Fatal(err)
	}
	// A key that is not the game's cannot sign.
	_, stranger, _ := store.NewRootKey("unit-stranger-passphrase")
	if err := Delegate(st, open(t, stranger, "unit-stranger-passphrase"), 0); err == nil {
		t.Fatal("a stranger's key delegated")
	}
}

func TestImportNakamaYAML(t *testing.T) {
	dir := t.TempDir()
	// An absolute modules path on every OS ("/srv/mods" is not absolute on Windows); forward
	// slashes keep it plain inside a double-quoted YAML string.
	mods := filepath.ToSlash(filepath.Join(dir, "srv", "mods"))
	tests := []struct {
		name, text, wantPath, wantRanking string
		env                               map[string]string
		bad                               bool
	}{
		{
			name:     "quoted, server-kit style",
			text:     "name: x\nruntime:\n  path: \"" + mods + "\"\n  http_key: \"k\"\n  env:\n    - \"IKEMEN_RANKING={\\\"default\\\":{}}\"\n    - \"IKEMEN_RANKED_REPLAY_DAYS=30\"\n    - \"IKEMEN_UDP_RELAY_SECRET=s3cret\"\nsocket:\n  path: /nope\n",
			wantPath: mods, wantRanking: `{"default":{}}`, env: map[string]string{"IKEMEN_RANKED_REPLAY_DAYS": "30"},
		},
		{
			name: "single quoted, relative path", text: "runtime:\n  path: 'modules' # comment\n  env:\n    - 'IKEMEN_RANKED_RULES={\"default\":{\"best_of\":3}}'\n",
			wantPath: filepath.Join(dir, "modules"),
		},
		{name: "ranking not an object", text: "runtime:\n  env:\n    - \"IKEMEN_RANKING=[1]\"\n", bad: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(dir, "nakama.yml")
			os.WriteFile(p, []byte(tc.text), 0o600)
			im, err := ImportNakamaYAML(p)
			if (err != nil) != tc.bad {
				t.Fatalf("err %v", err)
			}
			if tc.bad {
				return
			}
			if im.ModulesDir != filepath.Clean(tc.wantPath) || string(im.Ranking) != tc.wantRanking {
				t.Fatalf("got %+v", im)
			}
			for k, v := range tc.env {
				if im.RankedEnv[k] != v {
					t.Fatalf("env %v", im.RankedEnv)
				}
			}
			if _, ok := im.RankedEnv["IKEMEN_UDP_RELAY_SECRET"]; ok {
				t.Fatal("a secret was imported")
			}
		})
	}
}

func TestCaddySnippet(t *testing.T) {
	for _, bad := range []string{"/srv/ex{port}", "/srv/a\nb", "/srv/}"} {
		if _, err := CaddySnippet(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	// Caddy's lexer unescapes only \" inside a quoted token, so other backslashes (Windows
	// paths) stay single.
	for in, want := range map[string]string{
		`/srv/my "export"\dir`:        `root * "/srv/my \"export\"\dir"`,
		`C:\IkemenHost\public\export`: `root * "C:\IkemenHost\public\export"`,
	} {
		s, err := CaddySnippet(in)
		if err != nil || !strings.Contains(s, want) {
			t.Errorf("%q: %v %q", in, err, s)
		}
	}
}

// TestConcurrentPublishes: publishes racing in the same second (the publisher job, an approval,
// a pause) must each get their own seq; an equal seq with another payload is refused by every
// client, and a later file must never overwrite an earlier list of the same seq.
func TestConcurrentPublishes(t *testing.T) {
	st, id, _, _ := unitCreator(t)
	if _, err := Publish(st); err != nil {
		t.Fatal(err)
	}
	setRanking(t, st, id, `{"default":{"preset":"glicko2"}}`) // so the racing lists differ from the last one
	const n = 8
	seqs := make(chan int64, n)
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		go func() {
			l, err := Publish(st)
			errs <- err
			seqs <- l.Seq
		}()
	}
	seen := map[int64]bool{}
	for i := 0; i < n; i++ {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
		s := <-seqs
		if seen[s] {
			t.Fatalf("two publishes got seq %d", s)
		}
		seen[s] = true
	}
}

// TestKeyChangeListStaysServed: after a root-signed revocation (and after a recovery) the
// publisher job leaves the key-change list in place until the list itself changes.
func TestKeyChangeListStaysServed(t *testing.T) {
	st, id, rootFile, recFile := unitCreator(t)
	if _, err := Publish(st); err != nil {
		t.Fatal(err)
	}
	served := filepath.Join(publicinfo.PublicDir(st, id), "servers.json")
	keysOf := func() hostproto.ListKeys {
		b, err := os.ReadFile(served)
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
		return l.Keys
	}
	job := &publisherJob{st: st}
	if err := RevokePublishing(st, open(t, rootFile, rootPass)); err != nil {
		t.Fatal(err)
	}
	job.tick(time.Now())
	if k := keysOf(); len(k.Revoked) != 1 {
		t.Fatalf("the publisher replaced the revocation list: %+v", k)
	}
	// Seven days later it is re-signed as an ordinary list.
	job.tick(time.Now().Add(RepublishAfter + time.Hour))
	if k := keysOf(); len(k.Revoked) != 0 {
		t.Fatalf("the revocation list was never replaced: %+v", k)
	}

	if _, err := Recover(st, open(t, recFile, recPass), nil, true, "unit-new-root-passphrase"); err != nil {
		t.Fatal(err)
	}
	job.tick(time.Now())
	if k := keysOf(); len(k.Next) != 1 || len(k.Revoked) != 1 {
		t.Fatalf("the publisher replaced the recovery list: %+v", k)
	}
	// A change to the list publishes an ordinary list with the new delegation.
	setRanking(t, st, id, `{"default":{"preset":"glicko2"}}`)
	job.tick(time.Now())
	if k := keysOf(); len(k.Next) != 0 || len(k.Revoked) != 0 {
		t.Fatalf("a changed list was not published: %+v", k)
	}
}

// TestDirectoryAfterKeyChange: while a key-change list is the latest one, the directory of a
// new zip (its snapshot, the creator's current keys) still verifies like a first download.
func TestDirectoryAfterKeyChange(t *testing.T) {
	st, _, rootFile, recFile := unitCreator(t)
	if _, err := Publish(st); err != nil {
		t.Fatal(err)
	}
	check := func(step string) {
		t.Helper()
		d, err := Directory(st)
		if err != nil {
			t.Fatalf("%s: %v", step, err)
		}
		a, err := d.Anchors()
		if err != nil {
			t.Fatalf("%s: %v", step, err)
		}
		if _, _, err := hostproto.VerifyList(*d.Snapshot, a, hostproto.TrustState{}, time.Now()); err != nil {
			t.Fatalf("%s: a new zip refuses its own snapshot: %v", step, err)
		}
	}
	if _, err := AddRoot(st, []*store.Unlocked{open(t, rootFile, rootPass)}, "unit-second-root-pass"); err != nil {
		t.Fatal(err)
	}
	check("after AddRoot")
	if err := RevokePublishing(st, open(t, rootFile, rootPass)); err != nil {
		t.Fatal(err)
	}
	check("after RevokePublishing")
	ck, _ := st.LoadCreatorKeys()
	if _, err := Recover(st, open(t, recFile, recPass), []string{ck.Roots[0]}, true, "unit-third-root-pass"); err != nil {
		t.Fatal(err)
	}
	check("after Recover")
}
