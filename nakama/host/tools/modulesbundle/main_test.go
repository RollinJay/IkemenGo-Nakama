package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ikemen-engine/Ikemen-GO/nakama/hostproto"
	ikemenmodules "github.com/ikemen-engine/Ikemen-GO/nakama/modules"
)

func writeModules(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestBundleIsDeterministic(t *testing.T) {
	mods := writeModules(t, map[string]string{"main.lua": "-- main\n", "b.lua": "return 2\n", "README.md": "not a module"})
	outDir := t.TempDir()
	var outs [][]byte
	for i, name := range []string{"one.tar.gz", "two.tar.gz"} {
		var stdout, stderr bytes.Buffer
		out := filepath.Join(outDir, name)
		if err := run([]string{"-modules", mods, "-out", out}, &stdout, &stderr); err != nil {
			t.Fatalf("run %d: %v (%s)", i, err, stderr.String())
		}
		data, err := os.ReadFile(out)
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(data)
		digest, err := hostproto.ModulesDigest(os.DirFS(mods))
		if err != nil {
			t.Fatal(err)
		}
		want := "sha256=" + hex.EncodeToString(sum[:]) + "\ndigest=" + digest + "\n"
		if stdout.String() != want {
			t.Fatalf("output %q, want %q", stdout.String(), want)
		}
		outs = append(outs, data)
	}
	if !bytes.Equal(outs[0], outs[1]) {
		t.Fatal("two builds of the same files differ")
	}
	// Nothing but the two bundles is left in the output folder.
	ents, _ := os.ReadDir(outDir)
	if len(ents) != 2 {
		t.Fatalf("output folder holds %d entries", len(ents))
	}
}

func TestBundleRefusals(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if err := run([]string{"-modules", t.TempDir()}, &stdout, &stderr); err == nil || !strings.Contains(err.Error(), "usage") {
		t.Fatalf("no -out: %v", err)
	}
	empty := t.TempDir()
	if err := run([]string{"-modules", empty, "-out", filepath.Join(t.TempDir(), "x.tar.gz")}, &stdout, &stderr); err == nil {
		t.Fatal("a folder without .lua files was bundled")
	}
	sub := writeModules(t, map[string]string{"main.lua": "x"})
	if err := os.Mkdir(filepath.Join(sub, "nested"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"-modules", sub, "-out", filepath.Join(t.TempDir(), "x.tar.gz")}, &stdout, &stderr); err == nil {
		t.Fatal("a modules folder with a subfolder was bundled")
	}
}

// The fork's own modules bundle as the release builds it: its digest is the one of the modules
// ikemen-host embeds, so a volunteer's app calls the release's bundle official.
func TestForkModules(t *testing.T) {
	var stdout, stderr bytes.Buffer
	out := filepath.Join(t.TempDir(), "Ikemen_GO-test-nakama-modules.tar.gz")
	if err := run([]string{"-modules", "../../../modules", "-out", out}, &stdout, &stderr); err != nil {
		t.Fatalf("%v (%s)", err, stderr.String())
	}
	digest, err := hostproto.ModulesDigest(ikemenmodules.FS)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stdout.String(), "digest="+digest+"\n") {
		t.Fatalf("output %q lacks digest %s", stdout.String(), digest)
	}
}
