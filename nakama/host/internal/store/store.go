// Package store owns the host app's data root (spec §3.10): its folders, config files,
// secrets and keys. Every secret and key is written with privfile, and Open refuses a data
// root whose private folders are not private (spec §2.4.1, §4.5).
package store

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sync"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/privfile"
)

var (
	// ErrLocked is returned by Open when another supervisor holds run/lock.
	ErrLocked = errors.New("store: the data folder is in use by another ikemen-host")
	// ErrUnsafePermissions is returned by Open when keys/, secrets/, run/ or a file in them can
	// be read by other users, when other users can change the data folder or its program,
	// script and backup folders, or the file system cannot keep them private (FAT/exFAT, shares).
	ErrUnsafePermissions = errors.New("store: the data folder cannot keep secrets private")
	// ErrClosed is returned by Store methods after Close.
	ErrClosed = errors.New("store: closed")
)

// Store is an open data root. Only one Store per data root exists at a time (run/lock).
type Store struct {
	Root string

	mu     sync.Mutex // serializes generate-on-first-call and read-modify-write of files
	lock   *os.File
	closed bool
}

// Folders created by Open. The private ones get privfile protection and are verified.
var (
	privateDirs = []string{"keys", "secrets", "run", filepath.Join("caddy", "data")}
	plainDirs   = []string{"bin", "servers", "programs", "public", "creator", "backups", "dist", "logs", "caddy"}
)

// DefaultRoot returns the per-OS default data root (spec §4.1).
func DefaultRoot() (string, error) {
	switch runtime.GOOS {
	case "windows":
		d := os.Getenv("LOCALAPPDATA")
		if d == "" || !filepath.IsAbs(d) {
			return "", errors.New("store: %LOCALAPPDATA% is not set")
		}
		return filepath.Join(d, "ikemen-host"), nil
	case "darwin":
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("store: %w", err)
		}
		return filepath.Join(home, "Library", "Application Support", "ikemen-host"), nil
	default:
		if d := os.Getenv("XDG_DATA_HOME"); d != "" && filepath.IsAbs(d) {
			return filepath.Join(d, "ikemen-host"), nil
		}
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("store: %w", err)
		}
		return filepath.Join(home, ".local", "share", "ikemen-host"), nil
	}
}

// Open creates the data root's folders (the root itself and the private ones with privfile
// protection, the rest 0700), refuses a root or plain folder that other users can change,
// takes run/lock and verifies that keys/, secrets/, run/, caddy/data/ and every file in keys/
// and secrets/ are private. Nothing secret is created or read before that check passes.
func Open(root string) (*Store, error) {
	if root == "" {
		return nil, errors.New("store: empty data folder")
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, fmt.Errorf("store: %w", err)
	}
	// The root is created private, so on Windows every folder made below it inherits only the
	// user, SYSTEM and Administrators even when the root sits outside the profile (C:\IkemenHost).
	if err := privfile.MkdirPrivate(abs); err != nil {
		return nil, unsafeErr(err)
	}
	// An existing root (and the plain folders below) must not let other users change the
	// programs, scripts and backups the host runs or keeps (spec §4.5).
	if err := privfile.VerifyClosed(abs); err != nil {
		return nil, unsafeErr(err)
	}
	for _, d := range plainDirs {
		p := filepath.Join(abs, d)
		if err := os.MkdirAll(p, 0o700); err != nil {
			return nil, fmt.Errorf("store: %w", err)
		}
		if err := privfile.VerifyClosed(p); err != nil {
			return nil, unsafeErr(err)
		}
	}
	for _, d := range privateDirs {
		if err := privfile.MkdirPrivate(filepath.Join(abs, d)); err != nil {
			return nil, unsafeErr(err)
		}
	}
	runDir := filepath.Join(abs, "run")
	if err := privfile.Verify(runDir); err != nil {
		return nil, unsafeErr(err)
	}
	lockPath := filepath.Join(runDir, "lock")
	if _, err := os.Lstat(lockPath); errors.Is(err, fs.ErrNotExist) {
		if err := privfile.Write(lockPath, nil); err != nil {
			return nil, unsafeErr(err)
		}
	}
	f, err := os.OpenFile(lockPath, os.O_RDWR, 0)
	if err != nil {
		return nil, fmt.Errorf("store: %w", err)
	}
	if err := lockFile(f); err != nil {
		f.Close()
		return nil, err
	}
	s := &Store{Root: abs, lock: f}
	if err := s.verify(); err != nil {
		s.Close()
		return nil, err
	}
	return s, nil
}

func unsafeErr(err error) error {
	if errors.Is(err, privfile.ErrUnsafe) {
		return fmt.Errorf("%w: %w", ErrUnsafePermissions, err)
	}
	return fmt.Errorf("store: %w", err)
}

func (s *Store) verify() error {
	for _, d := range []string{"keys", "secrets"} {
		if err := privfile.VerifyTree(s.Path(d)); err != nil {
			return unsafeErr(err)
		}
	}
	for _, d := range []string{"run", filepath.Join("caddy", "data"), filepath.Join("run", "lock")} {
		if err := privfile.Verify(s.Path(d)); err != nil {
			return unsafeErr(err)
		}
	}
	return nil
}

// Close releases run/lock. The Store must not be used afterwards.
func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	unlockFile(s.lock)
	return s.lock.Close()
}

// Path joins parts below the data root.
func (s *Store) Path(parts ...string) string {
	return filepath.Join(append([]string{s.Root}, parts...)...)
}

// readPrivate verifies the protection of path before reading it.
func readPrivate(path string) ([]byte, error) {
	if err := privfile.Verify(path); err != nil {
		if errors.Is(err, privfile.ErrUnsafe) {
			return nil, unsafeErr(err)
		}
		return nil, err
	}
	return os.ReadFile(path)
}

// writeJSON writes v as indented JSON through privfile (atomic, 0600 / protected DACL).
func writeJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Errorf("store: %w", err)
	}
	return privfile.Write(path, append(b, '\n'))
}

func randomHex(nbytes int) string {
	b := make([]byte, nbytes)
	if _, err := rand.Read(b); err != nil {
		panic(err) // crypto/rand never fails on supported platforms
	}
	return hex.EncodeToString(b)
}
