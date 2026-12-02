//go:build !windows

package store

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/privfile"
)

func TestOpenRefusesUnsafeFolders(t *testing.T) {
	tests := []struct {
		name  string
		spoil func(root string) error
	}{
		{"keys folder 0755", func(root string) error { return os.Chmod(filepath.Join(root, "keys"), 0o755) }},
		{"secrets file 0644", func(root string) error {
			return os.WriteFile(filepath.Join(root, "secrets", "x.json"), []byte("{}"), 0o644)
		}},
		{"run folder 0750", func(root string) error { return os.Chmod(filepath.Join(root, "run"), 0o750) }},
		{"caddy data 0755", func(root string) error { return os.Chmod(filepath.Join(root, "caddy", "data"), 0o755) }},
		{"data folder group-writable", func(root string) error { return os.Chmod(root, 0o770) }},
		{"bin folder writable by others", func(root string) error { return os.Chmod(filepath.Join(root, "bin"), 0o757) }},
		{"backups folder group-writable", func(root string) error { return os.Chmod(filepath.Join(root, "backups"), 0o770) }},
		{"symlink in keys", func(root string) error {
			return os.Symlink("/etc/hostname", filepath.Join(root, "keys", "link.json"))
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			root := filepath.Join(t.TempDir(), "data")
			s, err := Open(root)
			if err != nil {
				t.Fatal(err)
			}
			s.Close()
			if err := tc.spoil(root); err != nil {
				t.Fatal(err)
			}
			_, err = Open(root)
			if !errors.Is(err, ErrUnsafePermissions) || !errors.Is(err, privfile.ErrUnsafe) {
				t.Fatalf("Open = %v, want ErrUnsafePermissions", err)
			}
			// The refused Open released the lock.
			if _, err := Open(root); errors.Is(err, ErrLocked) {
				t.Fatal("lock kept after a refused Open")
			}
		})
	}
}

func TestSecretReadRefusesUnsafeFile(t *testing.T) {
	s := openTemp(t)
	if _, err := s.Secrets("example"); err != nil {
		t.Fatal(err)
	}
	os.Chmod(s.Path("secrets", "example.json"), 0o644)
	if _, err := s.Secrets("example"); !errors.Is(err, ErrUnsafePermissions) {
		t.Fatalf("Secrets of a 0644 file = %v", err)
	}
}

func TestOpenRefusesExistingOpenRootBeforeCreatingAnything(t *testing.T) {
	root := filepath.Join(t.TempDir(), "data")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(root, 0o777); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(root); !errors.Is(err, ErrUnsafePermissions) {
		t.Fatalf("Open = %v, want ErrUnsafePermissions", err)
	}
	ents, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(ents) != 0 {
		t.Fatalf("Open created %d entries in a folder others can change", len(ents))
	}
}
