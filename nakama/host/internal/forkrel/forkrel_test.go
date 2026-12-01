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

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/store/hostproto"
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
	embedded, inRelease, inNightly, forged := digest("embedded"), digest("v2 modules"), digest("nightly modules"), digest("forged")
	g.publish(t, key, "v2.0.0", inRelease)
	g.publish(t, key, "nightly", inNightly)
	g.publish(t, other, "v3.0.0", forged)
	g.releases = []map[string]any{
		{"tag_name": "v3.0.0"}, {"tag_name": "nightly", "prerelease": true}, {"tag_name": "v2.0.0"},
		{"tag_name": "v0.1.0", "draft": true},
	}
	tests := []struct {
		name    string
		digest  string
		hints   []string
		tag     string
		ok      bool
		network bool
	}{
		{"embedded", embedded, nil, "", true, false},
		{"latest releases", inRelease, nil, "v2.0.0", true, true},
		{"hinted release", inRelease, []string{"v2.0.0"}, "v2.0.0", true, true},
		{"nightly only when named", inNightly, nil, "", false, true},
		{"nightly named", inNightly, []string{"nightly"}, "nightly", true, true},
		{"signed by another key", forged, []string{"v3.0.0"}, "", false, true},
		{"unknown digest", digest("custom"), []string{"v2.0.0", "../bad"}, "", false, true},
		{"malformed digest", "sha256:xyz", nil, "", false, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			g.mu.Lock()
			g.requests = nil
			g.mu.Unlock()
			tag, ok := Official(ctx, c, tc.digest, embedded, tc.hints...)
			if tag != tc.tag || ok != tc.ok {
				t.Fatalf("Official = %q %v, want %q %v", tag, ok, tc.tag, tc.ok)
			}
			if !tc.network && len(g.requests) != 0 {
				t.Fatalf("made requests %v", g.requests)
			}
		})
	}
	// The creator's release hint never decides alone: a hint naming a release without the
	// digest is not enough.
	if _, ok := Official(ctx, c, digest("custom"), embedded, "v2.0.0"); ok {
		t.Fatal("hint alone made a bundle official")
	}
	ReleaseKeys = nil
	if _, ok := Official(ctx, c, inRelease, embedded); ok {
		t.Fatal("official without a built-in key")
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
