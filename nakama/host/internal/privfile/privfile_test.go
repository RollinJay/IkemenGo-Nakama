package privfile

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestWriteCreatesPrivateFile(t *testing.T) {
	dir := t.TempDir()
	if err := MkdirPrivate(filepath.Join(dir, "keys")); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "keys", "k.json")
	for _, data := range [][]byte{[]byte("first"), []byte("second, longer")} {
		if err := Write(p, data); err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, data) {
			t.Fatalf("content %q, want %q", got, data)
		}
		if err := Verify(p); err != nil {
			t.Fatalf("Verify after Write: %v", err)
		}
	}
	if err := VerifyTree(filepath.Join(dir, "keys")); err != nil {
		t.Fatalf("VerifyTree: %v", err)
	}
	ents, _ := os.ReadDir(filepath.Join(dir, "keys"))
	if len(ents) != 1 {
		t.Fatalf("temporary files left behind: %v", ents)
	}
}

func TestMkdirPrivateExistingAndFile(t *testing.T) {
	dir := t.TempDir()
	d := filepath.Join(dir, "a", "b")
	if err := MkdirPrivate(d); err != nil {
		t.Fatal(err)
	}
	if err := MkdirPrivate(d); err != nil {
		t.Fatalf("second MkdirPrivate: %v", err)
	}
	if err := Verify(d); err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(dir, "file")
	if err := os.WriteFile(f, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := MkdirPrivate(f); err == nil {
		t.Fatal("MkdirPrivate over a file succeeded")
	}
}

func TestWriteMissingFolder(t *testing.T) {
	if err := Write(filepath.Join(t.TempDir(), "nope", "x"), []byte("x")); err == nil {
		t.Fatal("Write into a missing folder succeeded")
	}
	if !errors.Is(Verify(filepath.Join(t.TempDir(), "missing")), os.ErrNotExist) {
		t.Fatal("Verify of a missing file should be ErrNotExist")
	}
}
