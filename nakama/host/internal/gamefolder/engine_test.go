package gamefolder

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/forkrel"
)

func zipBytes(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	slices.Sort(names)
	for _, n := range names {
		h := &zip.FileHeader{Name: n, Method: zip.Deflate}
		h.SetMode(0o644)
		if !strings.Contains(n, ".") {
			h.SetMode(0o755)
		}
		w, _ := zw.CreateHeader(h)
		w.Write([]byte(files[n]))
	}
	zw.Close()
	return buf.Bytes()
}

// fakeGitHub serves a release's API answer and files; every request of the client goes to it.
type fakeGitHub struct {
	files  map[string][]byte // name -> content
	signed bool
	key    ed25519.PrivateKey
	repo   string
	tag    string
}

func (g *fakeGitHub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.URL.Path == "/repos/"+g.repo+"/releases/tags/"+g.tag:
		type asset struct {
			Name string `json:"name"`
			Size int    `json:"size"`
		}
		var as []asset
		for n, b := range g.files {
			as = append(as, asset{n, len(b)})
		}
		json.NewEncoder(w).Encode(map[string]any{"tag_name": g.tag, "assets": as})
	case strings.HasPrefix(r.URL.Path, "/"+g.repo+"/releases/download/"+g.tag+"/"):
		name := strings.TrimPrefix(r.URL.Path, "/"+g.repo+"/releases/download/"+g.tag+"/")
		switch name {
		case forkrel.SumsFile:
			w.Write(g.sums())
		case forkrel.SigFile:
			if !g.signed {
				http.NotFound(w, r)
				return
			}
			sig, err := forkrel.SignSums(g.key, g.repo, g.tag, strings.Repeat("a", 40), g.sums(), "")
			if err != nil {
				panic(err)
			}
			w.Write(sig)
		default:
			b, ok := g.files[name]
			if !ok {
				http.NotFound(w, r)
				return
			}
			w.Write(b)
		}
	default:
		http.NotFound(w, r)
	}
}

// sums covers every file except the ipa (an unsigned asset must be left out).
func (g *fakeGitHub) sums() []byte {
	var b strings.Builder
	names := []string{}
	for n := range g.files {
		if !strings.HasSuffix(n, ".ipa") {
			names = append(names, n)
		}
	}
	slices.Sort(names)
	for _, n := range names {
		sum := sha256.Sum256(g.files[n])
		fmt.Fprintf(&b, "%s  %s\n", hex.EncodeToString(sum[:]), n)
	}
	return []byte(b.String())
}

type rewrite struct{ to *url.URL }

func (r rewrite) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	req.URL.Scheme, req.URL.Host = r.to.Scheme, r.to.Host
	return http.DefaultTransport.RoundTrip(req)
}

func newFakeGitHub(t *testing.T, signed bool) (*fakeGitHub, *http.Client) {
	t.Helper()
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	old := forkrel.ReleaseKeys
	forkrel.ReleaseKeys = []ed25519.PublicKey{pub}
	t.Cleanup(func() { forkrel.ReleaseKeys = old })
	g := &fakeGitHub{signed: signed, key: priv, repo: "example/IkemenGo-Fork", tag: "v1.2.3", files: map[string][]byte{
		"Ikemen_GO-1.2.3-linux.zip": zipBytes(t, map[string]string{"Ikemen_GO_Linux": "linux v2", "lib/libSDL2.so": "so v2",
			"external/script/online.lua": "nakama.connect() -- v2\n", "data/system.def": "[Title Info]\n", "chars/kfm/kfm.def": "kfm"}),
		"Ikemen_GO-1.2.3-windows.zip": zipBytes(t, map[string]string{"Ikemen_GO.exe": "exe v2", "lib/SDL2.dll": "dll v2",
			"external/script/online.lua": "nakama.connect() -- v2\n", "data/system.def": "[Title Info]\n", "chars/kfm/kfm.def": "kfm"}),
		"Ikemen_GO-1.2.3-android.zip": []byte("android zip"),
		"Ikemen_GO-1.2.3-ios.ipa":     []byte("ipa"),
		"Ikemen_GO-1.2.3-other.txt":   []byte("other"),
	}}
	srv := httptest.NewServer(g)
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	return g, &http.Client{Transport: rewrite{u}}
}

func TestForkReleaseAndInstall(t *testing.T) {
	g, c := newFakeGitHub(t, true)
	ctx := context.Background()
	rel, err := FetchForkRelease(ctx, c, g.repo, g.tag)
	if err != nil {
		t.Fatal(err)
	}
	var plats []string
	for p := range rel.Assets {
		plats = append(plats, p)
	}
	slices.Sort(plats)
	if !slices.Equal(plats, []string{"android", "linux", "windows"}) {
		t.Fatalf("assets %v (the unsigned ipa must be left out)", plats)
	}

	// A new game folder.
	dir := filepath.Join(t.TempDir(), "Demo")
	files, err := InstallEngine(ctx, c, rel, []string{"linux", "windows", "android"}, dir, InstallNew, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"Ikemen_GO_Linux", "Ikemen_GO.exe", "lib/SDL2.dll", "lib/libSDL2.so", "chars/kfm/kfm.def"} {
		if !slices.Contains(files, f) {
			t.Errorf("%s not installed (%v)", f, files)
		}
	}
	if _, err := os.Stat(filepath.Join(dir+"-mobile", "Ikemen_GO-1.2.3-android.zip")); err != nil {
		t.Fatal("the Android zip is not kept beside the game:", err)
	}
	if _, err := InstallEngine(ctx, c, rel, []string{"linux"}, dir, InstallNew, ""); err == nil {
		t.Fatal("installed into a folder that is not empty")
	}

	// Updating an existing folder replaces only the engine files, after a backup.
	game := filepath.Join(t.TempDir(), "Game")
	writeFiles(t, game, map[string]string{"Ikemen_GO_Linux": "linux v1", "lib/libSDL2.so": "so v1",
		"external/script/online.lua": "v1", "data/system.def": "my screenpack", "chars/kfm/kfm.def": "my kfm"})
	backups := filepath.Join(t.TempDir(), "backups")
	plan, err := InstallEngine(ctx, c, rel, []string{"linux"}, game, InstallPlanUpdate, "")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(plan, []string{"Ikemen_GO_Linux", "external/script/online.lua", "lib/libSDL2.so"}) {
		t.Fatalf("plan %v", plan)
	}
	if b, _ := os.ReadFile(filepath.Join(game, "Ikemen_GO_Linux")); string(b) != "linux v1" {
		t.Fatal("the plan wrote files")
	}
	if _, err := InstallEngine(ctx, c, rel, []string{"linux"}, game, InstallUpdate, backups); err != nil {
		t.Fatal(err)
	}
	for f, want := range map[string]string{"Ikemen_GO_Linux": "linux v2", "external/script/online.lua": "nakama.connect() -- v2\n",
		"data/system.def": "my screenpack", "chars/kfm/kfm.def": "my kfm"} {
		if b, _ := os.ReadFile(filepath.Join(game, filepath.FromSlash(f))); string(b) != want {
			t.Errorf("%s = %q", f, b)
		}
	}
	ents, _ := os.ReadDir(backups)
	if len(ents) != 1 {
		t.Fatalf("backups %v", ents)
	}
	zr, err := zip.OpenReader(filepath.Join(backups, ents[0].Name()))
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	got := map[string]string{}
	for _, f := range zr.File {
		rc, _ := f.Open()
		var b bytes.Buffer
		b.ReadFrom(rc)
		rc.Close()
		got[f.Name] = b.String()
	}
	if got["Ikemen_GO_Linux"] != "linux v1" || got["external/script/online.lua"] != "v1" || len(got) != 3 {
		t.Fatalf("backup %v", got)
	}

	// A tampered file is refused by its signed sha256.
	g.files["Ikemen_GO-1.2.3-linux.zip"] = append(g.files["Ikemen_GO-1.2.3-linux.zip"], 0)
	if _, err := InstallEngine(ctx, c, rel, []string{"linux"}, filepath.Join(t.TempDir(), "x"), InstallNew, ""); err == nil {
		t.Fatal("a file that does not match the signed sums was installed")
	}
}

func TestForkReleaseUnsigned(t *testing.T) {
	g, c := newFakeGitHub(t, false)
	if _, err := FetchForkRelease(context.Background(), c, g.repo, g.tag); !errors.Is(err, forkrel.ErrUnsigned) {
		t.Fatalf("unsigned release: %v", err)
	}
}
