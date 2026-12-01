package download

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/ulikunitz/xz"
)

func sum(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func TestFile(t *testing.T) {
	body := bytes.Repeat([]byte("ikemen "), 5000)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/missing" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		w.Write(body)
	}))
	defer srv.Close()
	dir := t.TempDir()
	dest := filepath.Join(dir, "sub", "f.bin")

	var last, total int64
	err := File(context.Background(), srv.Client(), srv.URL+"/f", "sha256:"+strings.ToUpper(sum(body)), dest,
		func(d, t int64) { last, total = d, t })
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(dest); !bytes.Equal(got, body) {
		t.Fatal("content differs")
	}
	if last != int64(len(body)) || total != int64(len(body)) {
		t.Fatalf("progress %d/%d", last, total)
	}
	if err := CheckFile(dest, sum(body)); err != nil {
		t.Fatal(err)
	}
	if err := CheckFile(dest, sum([]byte("other"))); !errors.Is(err, ErrChecksum) {
		t.Fatalf("CheckFile mismatch = %v", err)
	}

	// A mismatch deletes the download and leaves no temporary file.
	bad := filepath.Join(dir, "bad.bin")
	err = File(context.Background(), srv.Client(), srv.URL+"/f", sum([]byte("something else")), bad, nil)
	if !errors.Is(err, ErrChecksum) {
		t.Fatalf("mismatch = %v", err)
	}
	if _, err := os.Stat(bad); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("file kept after a mismatch")
	}
	ents, _ := os.ReadDir(dir)
	for _, e := range ents {
		if strings.Contains(e.Name(), ".part-") {
			t.Fatalf("temporary file left: %s", e.Name())
		}
	}
	// An existing file is not replaced by a failed download.
	if err := File(context.Background(), srv.Client(), srv.URL+"/f", sum([]byte("x")), dest, nil); err == nil {
		t.Fatal("mismatch accepted")
	}
	if got, _ := os.ReadFile(dest); !bytes.Equal(got, body) {
		t.Fatal("a failed download replaced the earlier file")
	}

	if err := File(context.Background(), srv.Client(), srv.URL+"/missing", sum(body), bad, nil); err == nil {
		t.Fatal("404 accepted")
	}
	if err := File(context.Background(), srv.Client(), srv.URL+"/f", "abc", bad, nil); err == nil {
		t.Fatal("malformed sha accepted")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := File(ctx, srv.Client(), srv.URL+"/f", sum(body), bad, nil); err == nil {
		t.Fatal("cancelled context ignored")
	}
}

// entry describes one archive entry for the builders below.
type entry struct {
	name, body, link string
	typ              byte // tar type; zip uses dir/symlink/regular
	mode             int64
}

func dirE(n string) entry     { return entry{name: n, typ: tar.TypeDir, mode: 0o755} }
func fileE(n, b string) entry { return entry{name: n, body: b, typ: tar.TypeReg, mode: 0o644} }
func execE(n, b string) entry { return entry{name: n, body: b, typ: tar.TypeReg, mode: 0o755} }
func linkE(n, target string) entry {
	return entry{name: n, link: target, typ: tar.TypeSymlink, mode: 0o777}
}
func hardE(n, target string) entry {
	return entry{name: n, link: target, typ: tar.TypeLink, mode: 0o644}
}

func tarBytes(t *testing.T, ents []entry) []byte {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, e := range ents {
		h := &tar.Header{Name: e.name, Typeflag: e.typ, Mode: e.mode, Linkname: e.link, Size: int64(len(e.body))}
		if e.typ != tar.TypeReg {
			h.Size = 0
		}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if e.typ == tar.TypeReg {
			tw.Write([]byte(e.body))
		}
	}
	tw.Close()
	return buf.Bytes()
}

func writeTarGz(t *testing.T, ents []entry) string {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	gz.Write(tarBytes(t, ents))
	gz.Close()
	p := filepath.Join(t.TempDir(), "a.tar.gz")
	os.WriteFile(p, buf.Bytes(), 0o644)
	return p
}

func zipBytes(t *testing.T, ents []entry) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, e := range ents {
		h := &zip.FileHeader{Name: e.name, Method: zip.Deflate}
		switch e.typ {
		case tar.TypeDir:
			h.Name = strings.TrimSuffix(e.name, "/") + "/"
			h.SetMode(fs.ModeDir | 0o755)
		case tar.TypeSymlink:
			h.SetMode(fs.ModeSymlink | 0o777)
		default:
			h.SetMode(fs.FileMode(e.mode))
		}
		w, err := zw.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		if e.typ == tar.TypeSymlink {
			w.Write([]byte(e.link))
		} else {
			w.Write([]byte(e.body))
		}
	}
	zw.Close()
	return buf.Bytes()
}

func writeZip(t *testing.T, ents []entry) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "a.zip")
	os.WriteFile(p, zipBytes(t, ents), 0o644)
	return p
}

func txzBytes(t *testing.T, ents []entry) []byte {
	t.Helper()
	var buf bytes.Buffer
	w, err := xz.NewWriter(&buf)
	if err != nil {
		t.Fatal(err)
	}
	w.Write(tarBytes(t, ents))
	w.Close()
	return buf.Bytes()
}

func writeJar(t *testing.T, txz map[string][]byte) string {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, _ := zw.Create("META-INF/MANIFEST.MF")
	w.Write([]byte("Manifest-Version: 1.0\n"))
	for name, b := range txz {
		w, _ := zw.Create(name)
		w.Write(b)
	}
	zw.Close()
	p := filepath.Join(t.TempDir(), "a.jar")
	os.WriteFile(p, buf.Bytes(), 0o644)
	return p
}

var goodEntries = []entry{
	dirE("pkg/"), dirE("pkg/bin/"), execE("pkg/bin/tool", "#!/bin/sh\n"), fileE("pkg/lib/libx.so.5.1", "lib"),
	linkE("pkg/lib/libx.so.5", "libx.so.5.1"), linkE("pkg/lib/up", "../bin/tool"), hardE("pkg/bin/tool2", "pkg/bin/tool"),
	fileE("./pkg/share/a.txt", "a"),
}

func checkGood(t *testing.T, dest string, links bool) {
	t.Helper()
	read := func(p string) string {
		b, err := os.ReadFile(filepath.Join(dest, filepath.FromSlash(p)))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	if read("pkg/bin/tool") != "#!/bin/sh\n" || read("pkg/share/a.txt") != "a" {
		t.Fatal("content")
	}
	if runtime.GOOS != "windows" {
		fi, _ := os.Stat(filepath.Join(dest, "pkg", "bin", "tool"))
		if fi.Mode().Perm()&0o100 == 0 {
			t.Fatalf("executable bit lost: %v", fi.Mode())
		}
	}
	if links {
		if read("pkg/lib/libx.so.5") != "lib" || read("pkg/lib/up") != "#!/bin/sh\n" || read("pkg/bin/tool2") != "#!/bin/sh\n" {
			t.Fatal("links")
		}
	}
}

func TestExtractGood(t *testing.T) {
	for _, copies := range []bool{false, true} {
		if !copies && copyLinks {
			continue // Windows always copies
		}
		t.Run(map[bool]string{false: "links", true: "copies"}[copies], func(t *testing.T) {
			old := copyLinks
			copyLinks = copies
			t.Cleanup(func() { copyLinks = old })
			testExtractGood(t)
		})
	}
}

func testExtractGood(t *testing.T) {
	dest := filepath.Join(t.TempDir(), "out")
	if err := Extract(writeTarGz(t, goodEntries), TarGz, dest); err != nil {
		t.Fatal(err)
	}
	checkGood(t, dest, true)
	fi, err := os.Lstat(filepath.Join(dest, "pkg", "lib", "libx.so.5"))
	if err != nil || (fi.Mode()&fs.ModeSymlink != 0) == copyLinks {
		t.Fatalf("link kind: %v %v (copyLinks %v)", fi.Mode(), err, copyLinks)
	}

	zipEnts := []entry{dirE("pkg/bin"), execE("pkg/bin/tool", "#!/bin/sh\n"), fileE("pkg/lib/libx.so.5.1", "lib"),
		linkE("pkg/lib/libx.so.5", "libx.so.5.1"), linkE("pkg/lib/up", "../bin/tool"), fileE("pkg\\share\\a.txt", "a")}
	dest = filepath.Join(t.TempDir(), "out")
	if err := Extract(writeZip(t, zipEnts), Zip, dest); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(dest, "pkg", "bin", "tool")); string(b) != "#!/bin/sh\n" {
		t.Fatal("zip content")
	}
	if b, _ := os.ReadFile(filepath.Join(dest, "pkg", "share", "a.txt")); string(b) != "a" {
		t.Fatal("zip backslash name")
	}

	dest = filepath.Join(t.TempDir(), "out")
	jar := writeJar(t, map[string][]byte{"postgres-linux-x86_64.txz": txzBytes(t, goodEntries)})
	if err := Extract(jar, JarTxz, dest); err != nil {
		t.Fatal(err)
	}
	checkGood(t, dest, true)
}

func TestExtractRefusesEscapes(t *testing.T) {
	for _, copies := range []bool{false, true} {
		if !copies && copyLinks {
			continue
		}
		t.Run(map[bool]string{false: "links", true: "copies"}[copies], func(t *testing.T) {
			old := copyLinks
			copyLinks = copies
			t.Cleanup(func() { copyLinks = old })
			testExtractRefusesEscapes(t)
		})
	}
}

func testExtractRefusesEscapes(t *testing.T) {
	tests := []struct {
		name string
		ents []entry
	}{
		{"dot-dot", []entry{fileE("../evil", "x")}},
		{"dot-dot inside", []entry{fileE("a/../../evil", "x")}},
		{"dot-dot harmless-looking", []entry{fileE("a/../b", "x")}},
		{"absolute", []entry{fileE("/tmp/evil", "x")}},
		{"backslash dot-dot", []entry{fileE(`a\..\..\evil`, "x")}},
		{"drive letter", []entry{fileE("C:/evil", "x")}},
		{"stream name", []entry{fileE("a.txt:stream", "x")}},
		{"symlink out", []entry{linkE("l", "../evil")}},
		{"symlink deep out", []entry{dirE("a/"), linkE("a/l", "../../evil")}},
		{"symlink absolute", []entry{linkE("l", "/etc/passwd")}},
		{"write through symlink", []entry{dirE("sub/"), linkE("d", "sub"), fileE("d/f", "x")}},
		{"symlink chain out", []entry{dirE("sub/"), linkE("y", "sub/.."), linkE("x", "y/..")}},
		{"hard link out", []entry{hardE("h", "../etc/passwd")}},
		{"hard link to missing", []entry{hardE("h", "nothing")}},
		{"device", []entry{{name: "dev", typ: tar.TypeChar, mode: 0o644}}},
		{"file over folder", []entry{dirE("a/"), fileE("a", "x")}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			base := t.TempDir()
			dest := filepath.Join(base, "out")
			err := Extract(writeTarGz(t, tc.ents), TarGz, dest)
			if err == nil {
				t.Fatal("accepted")
			}
			if _, err := os.Lstat(filepath.Join(base, "evil")); err == nil {
				t.Fatal("wrote outside the folder")
			}
			if !errors.Is(err, ErrUnsafeArchive) {
				t.Fatalf("error %v is not ErrUnsafeArchive", err)
			}
		})
	}
	// The same rules apply to zips and to the tar inside a jar.
	for _, ents := range [][]entry{{fileE("../evil", "x")}, {linkE("l", "../evil")}, {fileE("/abs", "x")}} {
		if err := Extract(writeZip(t, ents), Zip, filepath.Join(t.TempDir(), "o")); !errors.Is(err, ErrUnsafeArchive) {
			t.Errorf("zip %q = %v", ents[0].name, err)
		}
		jar := writeJar(t, map[string][]byte{"p.txz": txzBytes(t, ents)})
		if err := Extract(jar, JarTxz, filepath.Join(t.TempDir(), "o")); !errors.Is(err, ErrUnsafeArchive) {
			t.Errorf("jar %q = %v", ents[0].name, err)
		}
	}
}

func TestExtractJarNeedsOneTxz(t *testing.T) {
	one := txzBytes(t, []entry{fileE("bin/postgres", "x")})
	for name, files := range map[string]map[string][]byte{
		"none": {},
		"two":  {"a.txz": one, "b.txz": one},
	} {
		if err := Extract(writeJar(t, files), JarTxz, filepath.Join(t.TempDir(), "o")); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if err := Extract(writeTarGz(t, nil), "rar", t.TempDir()); err == nil {
		t.Error("unknown kind accepted")
	}
	if err := Extract(filepath.Join(t.TempDir(), "missing.tar.gz"), TarGz, t.TempDir()); err == nil {
		t.Error("missing archive accepted")
	}
}

// A link whose text stays inside but whose real target, through another link, is outside and
// missing at unpack time must not survive: the target could be created there later.
func TestExtractRemovesDanglingLinks(t *testing.T) {
	if copyLinks {
		t.Skip("links are copied on this OS")
	}
	base := t.TempDir()
	dest := filepath.Join(base, "out")
	ents := []entry{linkE("y", "."), linkE("x", "y/../evil"), linkE("pkg/missing", "nothing"),
		fileE("pkg/f", "f"), linkE("pkg/ok", "f")}
	if err := Extract(writeTarGz(t, ents), TarGz, dest); err != nil {
		t.Fatal(err)
	}
	for _, gone := range []string{"x", "pkg/missing"} {
		if _, err := os.Lstat(filepath.Join(dest, filepath.FromSlash(gone))); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("dangling link %s kept (%v)", gone, err)
		}
	}
	os.WriteFile(filepath.Join(base, "evil"), []byte("secret"), 0o600)
	if b, err := os.ReadFile(filepath.Join(dest, "x")); err == nil {
		t.Fatalf("link reads %q from outside the folder", b)
	}
	if b, err := os.ReadFile(filepath.Join(dest, "pkg", "ok")); err != nil || string(b) != "f" {
		t.Fatalf("good link: %q %v", b, err)
	}
}

// With copyLinks (Windows) the copies are made after unpacking, so archive order does not matter,
// and a later entry with the same name replaces a link.
func TestExtractCopiesLinksAfterUnpacking(t *testing.T) {
	old := copyLinks
	copyLinks = true
	t.Cleanup(func() { copyLinks = old })
	dest := filepath.Join(t.TempDir(), "out")
	ents := []entry{linkE("lib/a.so", "a.so.1"), linkE("lib/a.so.1", "a.so.1.2"), fileE("lib/a.so.1.2", "lib"),
		linkE("b", "lib/a.so.1.2"), fileE("b", "file wins"), linkE("dirlink", "lib")}
	err := Extract(writeTarGz(t, ents), TarGz, dest)
	if !errors.Is(err, ErrUnsafeArchive) || !strings.Contains(err.Error(), "dirlink") {
		t.Fatalf("link to a folder = %v", err)
	}
	dest = filepath.Join(t.TempDir(), "out")
	if err := Extract(writeTarGz(t, ents[:5]), TarGz, dest); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"lib/a.so": "lib", "lib/a.so.1": "lib", "b": "file wins"} {
		p := filepath.Join(dest, filepath.FromSlash(name))
		fi, err := os.Lstat(p)
		if err != nil || !fi.Mode().IsRegular() {
			t.Fatalf("%s: %v %v", name, fi, err)
		}
		if b, _ := os.ReadFile(p); string(b) != want {
			t.Errorf("%s = %q, want %q", name, b, want)
		}
	}
}
