//go:build !windows

package privfile

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestVerifyRefusesUnix(t *testing.T) {
	dir := t.TempDir()
	mk := func(name string, mode os.FileMode) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(p, mode); err != nil {
			t.Fatal(err)
		}
		return p
	}
	ok := mk("ok", 0o600)
	link := filepath.Join(dir, "link")
	if err := os.Symlink(ok, link); err != nil {
		t.Fatal(err)
	}
	openDir := filepath.Join(dir, "open")
	if err := os.Mkdir(openDir, 0o755); err != nil {
		t.Fatal(err)
	}
	os.Chmod(openDir, 0o755)
	tests := []struct {
		name string
		path string
		bad  bool
	}{
		{"0600 file", ok, false},
		{"0400 file", mk("ro", 0o400), false},
		{"0644 file", mk("world", 0o644), true},
		{"0640 file", mk("group", 0o640), true},
		{"0602 file", mk("otherw", 0o602), true},
		{"symlink", link, true},
		{"0755 folder", openDir, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := Verify(tc.path)
			if tc.bad != (err != nil) {
				t.Fatalf("Verify = %v, want bad=%v", err, tc.bad)
			}
			if tc.bad && !errors.Is(err, ErrUnsafe) {
				t.Fatalf("error %v does not wrap ErrUnsafe", err)
			}
		})
	}
}

func TestVerifyRefusesOtherOwner(t *testing.T) {
	p := filepath.Join(t.TempDir(), "f")
	if err := Write(p, []byte("x")); err != nil {
		t.Fatal(err)
	}
	old := currentUID
	t.Cleanup(func() { currentUID = old })
	currentUID = func() int { return os.Getuid() + 1 }
	if err := Verify(p); !errors.Is(err, ErrUnsafe) {
		t.Fatalf("Verify of a file owned by another uid = %v, want ErrUnsafe", err)
	}
	if err := Write(filepath.Join(filepath.Dir(p), "g"), []byte("secret")); !errors.Is(err, ErrUnsafe) {
		t.Fatalf("Write when the new file is not ours = %v, want ErrUnsafe", err)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(p), "g")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("refused Write left a file")
	}
}

func TestWriteIgnoresUmask(t *testing.T) {
	old := syscall.Umask(0)
	defer syscall.Umask(old)
	dir := filepath.Join(t.TempDir(), "d")
	if err := MkdirPrivate(dir); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "f")
	if err := Write(p, []byte("x")); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{dir, p} {
		fi, _ := os.Stat(q)
		if fi.Mode().Perm()&0o077 != 0 {
			t.Fatalf("%s mode %v", q, fi.Mode())
		}
	}
}

func TestVerifyClosedUnix(t *testing.T) {
	dir := t.TempDir()
	for _, tc := range []struct {
		mode os.FileMode
		bad  bool
	}{{0o700, false}, {0o755, false}, {0o750, false}, {0o770, true}, {0o757, true}, {0o777, true}} {
		p := filepath.Join(dir, tc.mode.String())
		if err := os.Mkdir(p, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(p, tc.mode); err != nil {
			t.Fatal(err)
		}
		err := VerifyClosed(p)
		if tc.bad != (err != nil) {
			t.Fatalf("mode %v: VerifyClosed = %v, want bad=%v", tc.mode, err, tc.bad)
		}
		if err != nil && !errors.Is(err, ErrUnsafe) {
			t.Fatalf("%v does not wrap ErrUnsafe", err)
		}
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	if err := VerifyClosed(link); !errors.Is(err, ErrUnsafe) {
		t.Fatalf("symlink: %v", err)
	}
}
