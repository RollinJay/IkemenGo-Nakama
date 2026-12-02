package programs

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/ulikunitz/xz"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/download"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/store"
)

func TestEmbeddedManifest(t *testing.T) {
	m := Embedded()
	for p, v := range map[Program]string{Nakama: "3.41.0", PostgreSQL: "17.12.0", Caddy: "2.11.9"} {
		if m.Default(p) != v {
			t.Errorf("%s default %q, want %q", p, m.Default(p), v)
		}
		for _, goos := range []string{"linux", "darwin", "windows"} {
			for _, goarch := range []string{"amd64", "arm64"} {
				a, err := m.Asset(p, "", goos, goarch)
				if err != nil {
					t.Errorf("%s %s/%s: %v", p, goos, goarch, err)
					continue
				}
				if !strings.HasPrefix(a.URL, "https://") || len(a.SHA256) != 64 || a.Size <= 0 || a.Use != "" {
					t.Errorf("%s %s/%s: %+v", p, goos, goarch, a)
				}
			}
		}
	}
	a, _ := m.Asset(Nakama, "3.41.0", "linux", "amd64")
	if a.URL != "https://github.com/heroiclabs/nakama/releases/download/v3.41.0/nakama-3.41.0-linux-amd64.tar.gz" ||
		a.SHA256 != "71aea14384b097e043917d0b1e8c3799594064acbab01853e71ea10d80624ce2" || a.Size != 24001480 ||
		a.Archive != download.TarGz {
		t.Fatalf("nakama linux-amd64: %+v", a)
	}
	// windows-arm64 runs the amd64 Nakama and PostgreSQL; Caddy has a native build.
	for _, p := range []Program{Nakama, PostgreSQL} {
		arm, _ := m.Asset(p, "", "windows", "arm64")
		amd, _ := m.Asset(p, "", "windows", "amd64")
		if arm != amd {
			t.Errorf("%s windows-arm64 does not follow its alias", p)
		}
	}
	if c, _ := m.Asset(Caddy, "", "windows", "arm64"); !strings.HasSuffix(c.URL, "windows_arm64.zip") || c.Archive != download.Zip {
		t.Errorf("caddy windows-arm64: %+v", c)
	}
	if pg, _ := m.Asset(PostgreSQL, "", "darwin", "arm64"); !strings.Contains(pg.URL, "darwin-arm64v8") || pg.Archive != download.JarTxz {
		t.Errorf("postgresql darwin-arm64: %+v", pg)
	}
	if _, err := m.Asset(Nakama, "", "linux", "386"); err == nil {
		t.Error("linux/386 found")
	}
	if _, err := m.Asset(Nakama, "9.9.9", "linux", "amd64"); err == nil {
		t.Error("unknown version found")
	}
	if _, err := m.Asset("redis", "", "linux", "amd64"); err == nil {
		t.Error("unknown program found")
	}
}

func TestParseManifestRefuses(t *testing.T) {
	asset := `{"url":"https://example.org/a.tar.gz","sha256":"` + strings.Repeat("ab", 32) + `","size":10,"archive":"tar.gz"}`
	wrap := func(assets string) string {
		return `{"v":1,"programs":{"nakama":{"default":"1.0","versions":{"1.0":{"assets":{` + assets + `}}}}}}`
	}
	if _, err := ParseManifest([]byte(wrap(`"linux-amd64":` + asset + `,"linux-arm64":{"use":"linux-amd64"}`))); err != nil {
		t.Fatalf("good manifest: %v", err)
	}
	for name, b := range map[string]string{
		"version 2":     `{"v":2,"programs":{}}`,
		"no default":    `{"v":1,"programs":{"nakama":{"default":"2.0","versions":{}}}}`,
		"http":          wrap(`"linux-amd64":` + strings.Replace(asset, "https", "http", 1)),
		"short sha":     wrap(`"linux-amd64":` + strings.Replace(asset, "abab", "", 1)),
		"no size":       wrap(`"linux-amd64":` + strings.Replace(asset, `"size":10`, `"size":0`, 1)),
		"unknown kind":  wrap(`"linux-amd64":` + strings.Replace(asset, `"tar.gz"}`, `"rar"}`, 1)),
		"alias missing": wrap(`"linux-arm64":{"use":"linux-amd64"}`),
		"alias loop":    wrap(`"a-b":{"use":"c-d"},"c-d":{"use":"a-b"}`),
		"alias + url":   wrap(`"linux-amd64":` + asset + `,"x-y":{"use":"linux-amd64","url":"https://example.org/x"}`),
	} {
		if _, err := ParseManifest([]byte(b)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestParseVersion(t *testing.T) {
	tests := []struct {
		p    Program
		out  string
		want string
	}{
		{Nakama, "3.41.0+cab8af58\n", "3.41.0"},
		{Caddy, "v2.11.9 h1:yj0Y4fYZGPkSvibBJ1sTWE33xC0fxztVyXEW5iIdUT4=\n", "2.11.9"},
		{PostgreSQL, "postgres (PostgreSQL) 17.12\n", "17.12"},
		{PostgreSQL, "postgres (PostgreSQL) 17.11 (Debian 17.11-0+deb13u1)\n", "17.11"},
		{PostgreSQL, "something else 1.2\n", ""},
		{Nakama, "no version here", ""},
	}
	for _, tc := range tests {
		got, err := parseVersion(tc.p, tc.out)
		if got != tc.want || (tc.want == "") != (err != nil) {
			t.Errorf("parseVersion(%s, %q) = %q, %v; want %q", tc.p, tc.out, got, err, tc.want)
		}
	}
	if major("17.12.0") != "17" || major("v2.11") != "2" || major("16\n") != "16" {
		t.Error("major")
	}
}

// ---- fake releases ----

type fakeFile struct {
	name, body string
	exec       bool
}

func tarGz(files []fakeFile) []byte {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	gz.Write(tarOf(files))
	gz.Close()
	return buf.Bytes()
}

func tarOf(files []fakeFile) []byte {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, f := range files {
		mode := int64(0o644)
		if f.exec {
			mode = 0o755
		}
		tw.WriteHeader(&tar.Header{Name: f.name, Typeflag: tar.TypeReg, Mode: mode, Size: int64(len(f.body))})
		tw.Write([]byte(f.body))
	}
	tw.Close()
	return buf.Bytes()
}

func zipOf(files []fakeFile) []byte {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, f := range files {
		w, _ := zw.Create(f.name)
		w.Write([]byte(f.body))
	}
	zw.Close()
	return buf.Bytes()
}

func jarOf(files []fakeFile) []byte {
	var x bytes.Buffer
	w, _ := xz.NewWriter(&x)
	w.Write(tarOf(files))
	w.Close()
	return zipOf([]fakeFile{{name: "META-INF/MANIFEST.MF", body: "Manifest-Version: 1.0\n"},
		{name: "postgres-linux-x86_64.txz", body: x.String()}})
}

type release struct {
	srv   *httptest.Server
	files map[string][]byte
	hits  atomic.Int32
}

func newRelease(t *testing.T) *release {
	r := &release{files: map[string][]byte{}}
	r.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		b, ok := r.files[req.URL.Path]
		if !ok {
			http.NotFound(w, req)
			return
		}
		r.hits.Add(1)
		w.Write(b)
	}))
	t.Cleanup(r.srv.Close)
	return r
}

func (r *release) asset(path string, body []byte, kind download.Kind) Asset {
	r.files[path] = body
	h := sha256.Sum256(body)
	return Asset{URL: r.srv.URL + path, SHA256: hex.EncodeToString(h[:]), Size: int64(len(body)), Archive: kind}
}

func manifestOf(p Program, def string, versions map[string]map[string]Asset) *Manifest {
	m := &Manifest{V: 1, Programs: map[Program]ProgramInfo{p: {Default: def, Versions: map[string]VersionInfo{}}}}
	for v, a := range versions {
		m.Programs[p].Versions[v] = VersionInfo{Assets: a}
	}
	return m
}

func openStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "data"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func readFile(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestInstallSwapAndCache(t *testing.T) {
	r := newRelease(t)
	st := openStore(t)
	v1 := r.asset("/nakama-1.tar.gz", tarGz([]fakeFile{{"nakama-1/nakama", "v1", true}, {"nakama-1/LICENSE", "Apache", false},
		{"nakama-1/README.md", "readme", false}}), download.TarGz)
	v2 := r.asset("/nakama-2.tar.gz", tarGz([]fakeFile{{"nakama", "v2", true}}), download.TarGz)
	m := manifestOf(Nakama, "1.0.0", map[string]map[string]Asset{
		"1.0.0": {"linux-amd64": v1}, "2.0.0": {"linux-amd64": v2}})
	cache := filepath.Join(t.TempDir(), "cache")
	var progressed atomic.Int64
	in := &Installer{St: st, Client: r.srv.Client(), Manifest: m, GOOS: "linux", GOARCH: "amd64", CacheDir: cache,
		Progress: func(p Program, done, total int64) {
			if p != Nakama || total <= 0 {
				t.Errorf("progress %s %d/%d", p, done, total)
			}
			progressed.Store(done)
		}}
	ref, err := in.Install(context.Background(), Nakama, "")
	if err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(st.Path("programs", "nakama"), "nakama")
	if ref != (store.ProgramRef{Version: "1.0.0", Path: exe, Source: "download"}) {
		t.Fatalf("ref %+v", ref)
	}
	if readFile(t, exe) != "v1" || readFile(t, filepath.Join(st.Path("programs", "nakama"), "VERSION")) != "1.0.0\n" ||
		readFile(t, filepath.Join(st.Path("programs", "nakama"), "LICENSE")) != "Apache" {
		t.Fatal("first install content")
	}
	if fi, _ := os.Stat(exe); runtime.GOOS != "windows" && fi.Mode().Perm()&0o100 == 0 {
		t.Fatal("not executable")
	}
	if progressed.Load() != v1.Size {
		t.Fatalf("progress ended at %d of %d", progressed.Load(), v1.Size)
	}
	// An update waits in nakama.new until Swap; the path stays the same.
	ref2, err := in.Install(context.Background(), Nakama, "2.0.0")
	if err != nil {
		t.Fatal(err)
	}
	if ref2.Path != exe || readFile(t, exe) != "v1" || readFile(t, filepath.Join(st.Path("programs", "nakama.new"), "nakama")) != "v2" {
		t.Fatal("update replaced the running program before Swap")
	}
	if err := in.Swap(Nakama); err != nil {
		t.Fatal(err)
	}
	if readFile(t, exe) != "v2" || readFile(t, filepath.Join(st.Path("programs", "nakama.old"), "nakama")) != "v1" {
		t.Fatal("swap")
	}
	if err := in.Swap(Nakama); err == nil {
		t.Fatal("Swap without a new version succeeded")
	}
	// The same asset again comes from the cache.
	hits := r.hits.Load()
	if _, err := in.Install(context.Background(), Nakama, "2.0.0"); err != nil {
		t.Fatal(err)
	}
	if r.hits.Load() != hits {
		t.Fatal("cached archive downloaded again")
	}
	if ents, _ := os.ReadDir(st.Path("programs")); len(ents) != 3 { // nakama, nakama.new, nakama.old
		var names []string
		for _, e := range ents {
			names = append(names, e.Name())
		}
		t.Fatalf("programs/ holds %v (extract folders left?)", names)
	}
	// A damaged cache entry is downloaded again.
	os.WriteFile(filepath.Join(cache, v2.SHA256+".tar.gz"), []byte("damaged"), 0o600)
	if _, err := in.Install(context.Background(), Nakama, "2.0.0"); err != nil || r.hits.Load() != hits+1 {
		t.Fatalf("damaged cache: %v", err)
	}
}

func TestInstallRefusals(t *testing.T) {
	r := newRelease(t)
	st := openStore(t)
	good := r.asset("/n.tar.gz", tarGz([]fakeFile{{"nakama", "x", true}}), download.TarGz)
	wrongSHA := good
	wrongSHA.SHA256 = strings.Repeat("0", 64)
	two := r.asset("/two.tar.gz", tarGz([]fakeFile{{"a/nakama", "x", true}, {"b/nakama", "y", true}}), download.TarGz)
	none := r.asset("/none.tar.gz", tarGz([]fakeFile{{"other", "x", true}}), download.TarGz)
	escape := r.asset("/escape.tar.gz", tarGz([]fakeFile{{"../nakama", "x", true}}), download.TarGz)
	for name, a := range map[string]Asset{"sha mismatch": wrongSHA, "two binaries": two, "no binary": none, "escape": escape} {
		in := &Installer{St: st, Client: r.srv.Client(), GOOS: "linux", GOARCH: "amd64",
			Manifest: manifestOf(Nakama, "1", map[string]map[string]Asset{"1": {"linux-amd64": a}})}
		if _, err := in.Install(context.Background(), Nakama, ""); err == nil {
			t.Errorf("%s: installed", name)
		}
		if _, err := os.Stat(st.Path("programs", "nakama")); err == nil {
			t.Fatalf("%s: left programs/nakama", name)
		}
	}
	if name := filepath.Join(st.Path("programs"), "..", "nakama"); fileExists(name) {
		t.Fatal("archive escaped")
	}
	in := &Installer{St: st, Client: r.srv.Client(), GOOS: "plan9", GOARCH: "amd64",
		Manifest: manifestOf(Nakama, "1", map[string]map[string]Asset{"1": {"linux-amd64": good}})}
	if _, err := in.Install(context.Background(), Nakama, ""); err == nil {
		t.Error("installed for a platform without an asset")
	}
}

func fileExists(p string) bool { _, err := os.Stat(p); return err == nil }

func TestInstallPostgresAndWindowsCaddy(t *testing.T) {
	r := newRelease(t)
	st := openStore(t)
	pg := r.asset("/pg.jar", jarOf([]fakeFile{{"bin/postgres", "pg", true}, {"bin/initdb", "i", true},
		{"bin/pg_ctl", "c", true}, {"lib/libpq.so.5", "l", false}, {"share/postgresql/x", "s", false}}), download.JarTxz)
	pgNoInitdb := r.asset("/pg-bad.jar", jarOf([]fakeFile{{"bin/postgres", "pg", true}}), download.JarTxz)
	caddyWin := r.asset("/caddy.zip", zipOf([]fakeFile{{"caddy.exe", "MZ", false}, {"LICENSE", "Apache", false}}), download.Zip)
	m := &Manifest{V: 1, Programs: map[Program]ProgramInfo{
		PostgreSQL: {Default: "17.12.0", Versions: map[string]VersionInfo{
			"17.12.0": {Assets: map[string]Asset{"linux-amd64": pg}},
			"16.0.0":  {Assets: map[string]Asset{"linux-amd64": pg}},
			"17.0.0":  {Assets: map[string]Asset{"linux-amd64": pgNoInitdb}},
		}},
		Caddy: {Default: "2.11.9", Versions: map[string]VersionInfo{
			"2.11.9": {Assets: map[string]Asset{"windows-amd64": caddyWin}}}},
	}}
	in := &Installer{St: st, Client: r.srv.Client(), Manifest: m, GOOS: "linux", GOARCH: "amd64"}
	if _, err := in.Install(context.Background(), PostgreSQL, "17.0.0"); err == nil {
		t.Fatal("PostgreSQL without initdb installed")
	}
	ref, err := in.Install(context.Background(), PostgreSQL, "")
	if err != nil {
		t.Fatal(err)
	}
	if ref.Path != st.Path("programs", "postgresql") || readFile(t, filepath.Join(ref.Path, "bin", "postgres")) != "pg" ||
		readFile(t, filepath.Join(ref.Path, "share", "postgresql", "x")) != "s" || readFile(t, filepath.Join(ref.Path, "VERSION")) != "17.12.0\n" {
		t.Fatalf("postgres layout: %+v", ref)
	}
	// A data folder made by PostgreSQL 17 refuses a 16.
	os.MkdirAll(st.Path("servers", "example", "pg"), 0o700)
	os.WriteFile(st.Path("servers", "example", "pg", "PG_VERSION"), []byte("17\n"), 0o600)
	if _, err := in.Install(context.Background(), PostgreSQL, "16.0.0"); !errors.Is(err, ErrPGMajor) {
		t.Fatalf("major change = %v", err)
	}
	if _, err := in.Install(context.Background(), PostgreSQL, "17.12.0"); err != nil {
		t.Fatalf("same major refused: %v", err)
	}

	win := &Installer{St: st, Client: r.srv.Client(), Manifest: m, GOOS: "windows", GOARCH: "arm64"}
	if _, err := win.Install(context.Background(), Caddy, ""); err == nil {
		t.Fatal("windows-arm64 caddy found without an asset")
	}
	win.GOARCH = "amd64"
	ref, err = win.Install(context.Background(), Caddy, "")
	if err != nil {
		t.Fatal(err)
	}
	if ref.Path != filepath.Join(st.Path("programs", "caddy"), "caddy.exe") || readFile(t, ref.Path) != "MZ" {
		t.Fatalf("windows caddy: %+v", ref)
	}
}

func TestUseExistingAndProbe(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses shell scripts as fake programs")
	}
	st := openStore(t)
	dir := t.TempDir()
	script := func(p, out string) string {
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte(fmt.Sprintf("#!/bin/sh\necho '%s'\n", out)), 0o755)
		return p
	}
	nk := script(filepath.Join(dir, "nakama"), "3.41.0+cab8af58")
	cd := script(filepath.Join(dir, "caddy"), "v2.11.7 h1:abc=")
	pgRoot := filepath.Join(dir, "pg")
	pgBin := script(filepath.Join(pgRoot, "bin", "postgres"), "postgres (PostgreSQL) 17.11 (Debian 17.11-0+deb13u1)")
	in := &Installer{St: st}
	tests := []struct {
		p       Program
		path    string
		version string
		refPath string
	}{
		{Nakama, nk, "3.41.0", nk},
		{Caddy, cd, "2.11.7", cd},
		{PostgreSQL, pgRoot, "17.11", pgRoot},
		{PostgreSQL, pgBin, "17.11", pgRoot},
	}
	for _, tc := range tests {
		ref, v, err := in.UseExisting(tc.p, tc.path)
		if err != nil || v != tc.version || ref != (store.ProgramRef{Version: tc.version, Path: tc.refPath, Source: "existing"}) {
			t.Errorf("UseExisting(%s, %s) = %+v %q %v", tc.p, tc.path, ref, v, err)
		}
	}
	if _, _, err := in.UseExisting(Nakama, dir); err == nil {
		t.Error("a folder accepted as nakama")
	}
	if _, _, err := in.UseExisting(PostgreSQL, dir); err == nil {
		t.Error("a folder without bin/postgres accepted")
	}
	failing := filepath.Join(dir, "fail")
	os.WriteFile(failing, []byte("#!/bin/sh\necho oops >&2\nexit 3\n"), 0o755)
	if _, err := ProbeVersion(Nakama, failing); err == nil || !strings.Contains(err.Error(), "oops") {
		t.Errorf("failing program = %v", err)
	}
	os.MkdirAll(st.Path("servers", "example", "pg"), 0o700)
	os.WriteFile(st.Path("servers", "example", "pg", "PG_VERSION"), []byte("16\n"), 0o600)
	if _, _, err := in.UseExisting(PostgreSQL, pgRoot); !errors.Is(err, ErrPGMajor) {
		t.Errorf("existing PostgreSQL of another major = %v", err)
	}
}
