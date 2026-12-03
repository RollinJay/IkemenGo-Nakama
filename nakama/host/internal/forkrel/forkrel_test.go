package forkrel

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/ikemen-engine/Ikemen-GO/nakama/hostproto"
)

const testCommit = "0123456789abcdef0123456789abcdef01234567"

func digest(s string) string {
	h := sha256.Sum256([]byte(s))
	return "sha256:" + hex.EncodeToString(h[:])
}

func sumsText(files map[string]string) []byte {
	var b strings.Builder
	for name, body := range files {
		h := sha256.Sum256([]byte(body))
		b.WriteString(hex.EncodeToString(h[:]) + "  " + name + "\n")
	}
	return []byte(b.String())
}

// fakeGitHub serves release files at /<repo>/releases/download/<tag>/<name> and the releases
// list at /repos/<repo>/releases.
type fakeGitHub struct {
	mu       sync.Mutex
	files    map[string][]byte
	releases []map[string]any
	requests []string
}

func newFakeGitHub(t *testing.T) (*fakeGitHub, *http.Client) {
	t.Helper()
	g := &fakeGitHub{files: map[string][]byte{}}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		g.mu.Lock()
		defer g.mu.Unlock()
		g.requests = append(g.requests, r.URL.Path)
		if r.Header.Get("User-Agent") == "" {
			http.Error(w, "no user agent", http.StatusForbidden)
			return
		}
		if r.URL.Path == "/repos/"+DefaultRepo+"/releases" {
			json.NewEncoder(w).Encode(g.releases)
			return
		}
		b, ok := g.files[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Write(b)
	}))
	t.Cleanup(srv.Close)
	oldDL, oldAPI, oldKeys := downloadBase, apiBase, ReleaseKeys
	downloadBase, apiBase = srv.URL, srv.URL
	t.Cleanup(func() { downloadBase, apiBase, ReleaseKeys = oldDL, oldAPI, oldKeys })
	return g, srv.Client()
}

func (g *fakeGitHub) put(repo, tag, name string, b []byte) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.files["/"+repo+"/releases/download/"+tag+"/"+name] = b
}

func newKey(t *testing.T) ed25519.PrivateKey {
	_, k, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// publish puts a release with its sums and (when key is not nil) their signature.
func (g *fakeGitHub) publish(t *testing.T, key ed25519.PrivateKey, tag, modules string) []byte {
	t.Helper()
	sums := sumsText(map[string]string{"Ikemen_GO-" + tag + "-linux.zip": "zip " + tag, "Ikemen_GO-" + tag + "-nakama-modules.tar.gz": "mods"})
	g.put(DefaultRepo, tag, SumsFile, sums)
	if key != nil {
		sig, err := SignSums(key, DefaultRepo, tag, testCommit, sums, modules)
		if err != nil {
			t.Fatal(err)
		}
		g.put(DefaultRepo, tag, SigFile, sig)
	}
	return sums
}

func TestFetch(t *testing.T) {
	g, c := newFakeGitHub(t)
	key, other := newKey(t), newKey(t)
	ReleaseKeys = []ed25519.PublicKey{key.Public().(ed25519.PublicKey)}
	mods := digest("modules v1")
	ctx := context.Background()

	g.publish(t, key, "v1.0.0", mods)
	s, err := Fetch(ctx, c, DefaultRepo, "v1.0.0")
	if err != nil {
		t.Fatal(err)
	}
	h := sha256.Sum256([]byte("zip v1.0.0"))
	if s.Tag != "v1.0.0" || s.Commit != testCommit || s.ModulesDigest != mods || s.Files["Ikemen_GO-v1.0.0-linux.zip"] != hex.EncodeToString(h[:]) {
		t.Fatalf("sums %+v", s)
	}

	g.publish(t, nil, "v1.1.0", "")
	if _, err := Fetch(ctx, c, DefaultRepo, "v1.1.0"); !errors.Is(err, ErrUnsigned) {
		t.Fatalf("unsigned release = %v", err)
	}
	g.publish(t, other, "v1.2.0", mods)
	if _, err := Fetch(ctx, c, DefaultRepo, "v1.2.0"); !errors.Is(err, ErrUnsigned) {
		t.Fatalf("release signed by another key = %v", err)
	}
	// Tampered: SHA256SUMS.txt changed after signing.
	g.publish(t, key, "v1.3.0", mods)
	g.put(DefaultRepo, "v1.3.0", SumsFile, sumsText(map[string]string{"Ikemen_GO-v1.3.0-linux.zip": "evil"}))
	if _, err := Fetch(ctx, c, DefaultRepo, "v1.3.0"); !errors.Is(err, ErrMismatch) {
		t.Fatalf("tampered sums = %v", err)
	}
	// Replayed: an older release's sums and signature under a new tag.
	sums := g.files["/"+DefaultRepo+"/releases/download/v1.0.0/"+SumsFile]
	g.put(DefaultRepo, "v9.0.0", SumsFile, sums)
	g.put(DefaultRepo, "v9.0.0", SigFile, g.files["/"+DefaultRepo+"/releases/download/v1.0.0/"+SigFile])
	if _, err := Fetch(ctx, c, DefaultRepo, "v9.0.0"); !errors.Is(err, ErrMismatch) {
		t.Fatalf("replayed signature = %v", err)
	}
	g.put(DefaultRepo, "v1.4.0", SumsFile, []byte("x"))
	g.put(DefaultRepo, "v1.4.0", SigFile, []byte("{"))
	if _, err := Fetch(ctx, c, DefaultRepo, "v1.4.0"); !errors.Is(err, ErrUnsigned) {
		t.Fatalf("garbage signature = %v", err)
	}
	if _, err := Fetch(ctx, c, DefaultRepo, "missing"); err == nil {
		t.Fatal("missing release accepted")
	}
	for _, bad := range [][2]string{{"no-slash", "v1"}, {DefaultRepo, "../x"}, {DefaultRepo, ""}} {
		if _, err := Fetch(ctx, c, bad[0], bad[1]); err == nil {
			t.Errorf("Fetch(%q, %q) accepted", bad[0], bad[1])
		}
	}
	ReleaseKeys = nil
	if _, err := Fetch(ctx, c, DefaultRepo, "v1.0.0"); !errors.Is(err, ErrUnsigned) {
		t.Fatalf("no built-in key = %v", err)
	}
}

func TestOfficial(t *testing.T) {
	g, c := newFakeGitHub(t)
	key, other := newKey(t), newKey(t)
	ReleaseKeys = []ed25519.PublicKey{key.Public().(ed25519.PublicKey)}
	ctx := context.Background()
	embedded, inRelease, inNightly, forged, inRC := digest("embedded"), digest("v2 modules"), digest("nightly modules"), digest("forged"), digest("rc modules")
	g.publish(t, key, "v2.0.0", inRelease)
	g.publish(t, key, "nightly", inNightly)
	g.publish(t, key, "ci-test", inRelease) // the same modules as v2.0.0
	g.publish(t, key, "v2.1.0-rc.1", inRC)
	g.publish(t, key, "branch-feature", inRC)
	g.publish(t, other, "v3.0.0", forged)
	g.releases = []map[string]any{
		{"tag_name": "v3.0.0"}, {"tag_name": "nightly", "prerelease": true}, {"tag_name": "v2.0.0"},
		{"tag_name": "v0.1.0", "draft": true}, {"tag_name": "branch-feature"},
	}
	tests := []struct {
		name    string
		digest  string
		min     string
		hints   []string
		tag     string
		ok      bool
		refused string
		network bool
	}{
		{"embedded", embedded, "v9.0.0", nil, "", true, "", false},
		{"latest releases", inRelease, "", nil, "v2.0.0", true, "", true},
		{"hinted release", inRelease, "", []string{"v2.0.0"}, "v2.0.0", true, "", true},
		{"release at the minimum", inRelease, "v2.0.0", []string{"v2.0.0"}, "v2.0.0", true, "", true},
		// creator-vs-host-3 / supply-chain-2: a hint naming a signed nightly, ci-test, branch or
		// rc build, or a release older than the app's own, does not make it official.
		{"nightly only when named", inNightly, "", nil, "", false, "", true},
		{"nightly named", inNightly, "", []string{"nightly"}, "nightly", false, "pre-release", true},
		{"rc named", inRC, "", []string{"v2.1.0-rc.1"}, "v2.1.0-rc.1", false, "pre-release", true},
		{"branch build named", inRC, "", []string{"branch-feature"}, "branch-feature", false, "pre-release", true},
		{"older than the app", inRelease, "v2.1.0", []string{"v2.0.0"}, "v2.0.0", false, "older", true},
		{"ci-test named, also in a release", inRelease, "", []string{"ci-test"}, "v2.0.0", true, "", true},
		{"signed by another key", forged, "", []string{"v3.0.0"}, "", false, "", true},
		{"unknown digest", digest("custom"), "", []string{"v2.0.0", "../bad"}, "", false, "", true},
		{"malformed digest", "sha256:xyz", "", nil, "", false, "", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			g.mu.Lock()
			g.requests = nil
			g.mu.Unlock()
			m := Official(ctx, c, tc.digest, embedded, tc.min, tc.hints...)
			if m.Tag != tc.tag || m.OK != tc.ok || (tc.refused == "") != (m.Refused == "") || !strings.Contains(m.Refused, tc.refused) {
				t.Fatalf("Official = %+v, want %q %v %q", m, tc.tag, tc.ok, tc.refused)
			}
			if !tc.network && len(g.requests) != 0 {
				t.Fatalf("made requests %v", g.requests)
			}
		})
	}
	// The creator's release hint never decides alone: a hint naming a release without the
	// digest is not enough.
	if m := Official(ctx, c, digest("custom"), embedded, "", "v2.0.0"); m.OK {
		t.Fatal("hint alone made a bundle official")
	}
	ReleaseKeys = nil
	if m := Official(ctx, c, inRelease, embedded, ""); m.OK {
		t.Fatal("official without a built-in key")
	}
}

func TestReleaseVersions(t *testing.T) {
	for in, want := range map[string]string{"1.4.0": "v1.4.0", "1.4.0-rc.2": "v1.4.0", "dev": "", "nightly+1a2b3c4d": "",
		"branch-x+1a2b3c4d": "", "": "", "1.4": ""} {
		if got := MinRelease(in); got != want {
			t.Errorf("MinRelease(%q) = %q, want %q", in, got, want)
		}
	}
	for tag, stable := range map[string]bool{"v1.2.3": true, "v10.0.0": true, "v1.2.3-rc.1": false, "nightly": false,
		"ci-test": false, "branch-v1.2.3": false, "1.2.3": false} {
		if StableTag(tag) != stable {
			t.Errorf("StableTag(%q) = %v", tag, !stable)
		}
	}
	if !olderTag("v1.9.9", "v1.10.0") || olderTag("v1.10.0", "v1.9.9") || olderTag("v1.0.0", "v1.0.0") {
		t.Error("olderTag")
	}
}

func TestParseSumsAndHelpers(t *testing.T) {
	good := strings.Repeat("a", 64) + "  file.zip\n" + strings.Repeat("b", 64) + " *bin.tar.gz\r\n\n"
	files, err := ParseSums([]byte(good))
	if err != nil || len(files) != 2 || files["bin.tar.gz"] != strings.Repeat("b", 64) {
		t.Fatalf("ParseSums = %v %v", files, err)
	}
	for _, bad := range []string{"", "nohash\n", strings.Repeat("A", 64) + "  f\n", strings.Repeat("a", 64) + "  ../f\n",
		strings.Repeat("a", 64) + "  d/f\n", strings.Repeat("a", 64) + "  f\n" + strings.Repeat("c", 64) + "  f\n"} {
		if _, err := ParseSums([]byte(bad)); err == nil {
			t.Errorf("ParseSums(%q) accepted", bad)
		}
	}
	if TagFromURL("https://github.com/owner/repo/releases/download/v1.2.3/mods.tar.gz") != "v1.2.3" ||
		TagFromURL("https://game.example.org/.well-known/ikemen/modules/abc.tar.gz") != "" ||
		TagFromURL("::") != "" {
		t.Fatal("TagFromURL")
	}
	if _, err := SignSums(newKey(t), DefaultRepo, "v1", "short", []byte(good), ""); err == nil {
		t.Fatal("SignSums with a bad commit")
	}
	sig, err := SignSums(newKey(t), DefaultRepo, "v1", testCommit, []byte(good), digest("m"))
	if err != nil {
		t.Fatal(err)
	}
	if e, err := hostproto.UnmarshalEnvelope(sig); err != nil || e.Format != hostproto.KindReleaseSums || len(e.Sigs) != 1 {
		t.Fatalf("signature envelope: %v", err)
	}
}

// TestBuiltInReleaseKey pins the fork's release key: the public half of the repository secret
// IKEMEN_RELEASE_SIGNING_KEY.
func TestBuiltInReleaseKey(t *testing.T) {
	if len(ReleaseKeys) != 1 {
		t.Fatalf("%d built-in release keys, want 1", len(ReleaseKeys))
	}
	if got := hostproto.FormatPublicKey(ReleaseKeys[0]); got != ReleaseKeyText {
		t.Fatalf("built-in key %s, want %s", got, ReleaseKeyText)
	}
	if fp := hostproto.Fingerprint(ReleaseKeys[0]); fp != "6BUG-RADI-EGC3-2ZBB" {
		t.Fatalf("built-in key fingerprint %s", fp)
	}
}

// TestSignVerifyRoundTrip: what SignSums makes, VerifySums (Fetch's check) accepts, field for
// field; any change to the sums, repo, tag or key is refused.
func TestSignVerifyRoundTrip(t *testing.T) {
	key, other := newKey(t), newKey(t)
	pub := key.Public().(ed25519.PublicKey)
	sums := sumsText(map[string]string{"a.zip": "a", "Ikemen_GO-v2.0.0-nakama-modules.tar.gz": "m"})
	mods := digest("mods")
	for _, md := range []string{mods, ""} {
		sig, err := SignSums(key, DefaultRepo, "v2.0.0", testCommit, sums, md)
		if err != nil {
			t.Fatal(err)
		}
		s, err := VerifySums([]ed25519.PublicKey{other.Public().(ed25519.PublicKey), pub}, DefaultRepo, "v2.0.0", sums, sig)
		if err != nil {
			t.Fatal(err)
		}
		files, _ := ParseSums(sums)
		if s.Repo != DefaultRepo || s.Tag != "v2.0.0" || s.Commit != testCommit || s.ModulesDigest != md || len(s.Files) != len(files) {
			t.Fatalf("round trip gave %+v", s)
		}
		// The repository name is case-insensitive on GitHub.
		if _, err := VerifySums([]ed25519.PublicKey{pub}, strings.ToLower(DefaultRepo), "v2.0.0", sums, sig); err != nil {
			t.Fatalf("lower-case repo: %v", err)
		}
		for name, c := range map[string]struct {
			keys      []ed25519.PublicKey
			repo, tag string
			sums      []byte
			want      error
		}{
			"other key":    {[]ed25519.PublicKey{other.Public().(ed25519.PublicKey)}, DefaultRepo, "v2.0.0", sums, ErrUnsigned},
			"no key":       {nil, DefaultRepo, "v2.0.0", sums, ErrUnsigned},
			"other repo":   {[]ed25519.PublicKey{pub}, "someone/else", "v2.0.0", sums, ErrMismatch},
			"other tag":    {[]ed25519.PublicKey{pub}, DefaultRepo, "v2.0.1", sums, ErrMismatch},
			"changed sums": {[]ed25519.PublicKey{pub}, DefaultRepo, "v2.0.0", append(append([]byte{}, sums...), sums[:65]...), ErrMismatch},
		} {
			if _, err := VerifySums(c.keys, c.repo, c.tag, c.sums, sig); !errors.Is(err, c.want) {
				t.Errorf("%s: %v, want %v", name, err, c.want)
			}
		}
	}
}
