package api

import (
	"os"
	"path/filepath"
	"sort"
	"testing"
)

// TestCopyRuntimeDLLs: the VC++ runtime DLLs shipped next to ikemen-host.exe follow it into
// <root>/bin (lower-cased, as programs.CopyVCRuntime looks them up), and nothing else does.
func TestCopyRuntimeDLLs(t *testing.T) {
	from, bin := t.TempDir(), t.TempDir()
	files := map[string]string{
		"VCRUNTIME140.dll":   "a",
		"vcruntime140_1.dll": "b",
		"msvcp140.dll":       "c",
		"ikemen-host.exe":    "exe",
		"other.dll":          "x",
		"HOSTING.md":         "doc",
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(from, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(from, "msvcp140_dir.dll"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := copyRuntimeDLLs(from, bin); err != nil {
		t.Fatal(err)
	}
	ents, err := os.ReadDir(bin)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range ents {
		got = append(got, e.Name())
	}
	sort.Strings(got)
	want := []string{"msvcp140.dll", "vcruntime140.dll", "vcruntime140_1.dll"}
	if len(got) != len(want) {
		t.Fatalf("copied %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("copied %v, want %v", got, want)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(bin, "vcruntime140.dll")); string(b) != "a" {
		t.Fatalf("vcruntime140.dll holds %q", b)
	}
	// Again (the copies already there) and from a folder without DLLs: no error.
	if err := copyRuntimeDLLs(from, bin); err != nil {
		t.Fatal(err)
	}
	if err := copyRuntimeDLLs(t.TempDir(), bin); err != nil {
		t.Fatal(err)
	}
	if err := copyRuntimeDLLs(filepath.Join(from, "missing"), bin); err != nil {
		t.Fatal(err)
	}
}

// TestCopySelfBringsDLLs runs CopySelf for the test binary with DLLs placed next to it.
func TestCopySelfBringsDLLs(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Skip(err)
	}
	dll := filepath.Join(filepath.Dir(exe), "vcruntime140.dll")
	if err := os.WriteFile(dll, []byte("dll"), 0o644); err != nil {
		t.Skip("cannot write next to the test binary:", err)
	}
	t.Cleanup(func() { os.Remove(dll) })
	root := t.TempDir()
	got, err := CopySelf(root)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Dir(got) != filepath.Join(root, "bin") {
		t.Fatalf("CopySelf returned %s", got)
	}
	if b, err := os.ReadFile(filepath.Join(root, "bin", "vcruntime140.dll")); err != nil || string(b) != "dll" {
		t.Fatalf("the DLL was not copied: %q %v", b, err)
	}
}
