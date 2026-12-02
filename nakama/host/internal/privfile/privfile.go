// Package privfile writes files and folders whose protection is set when they are created
// (never afterwards) and reads back the protection that actually took effect (spec §2.4.1, §4.5).
//
// Unix: files are created with O_CREATE|O_EXCL and mode 0600, folders with 0700, and Verify
// requires no group/other bits and the current user as owner. Windows: files and folders are
// created with a protected DACL (the current user and SYSTEM full access, Administrators read,
// no inheritance), and Verify requires a protected DACL that allows only those three. Under
// Wine, which stores no access lists, the protected flag cannot be kept; there Verify accepts an
// unprotected DACL that still allows only those three, and says so once through Logf.
package privfile

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
)

// Logf receives privfile's notices (only the one-time Wine notice so far). It writes to the
// standard logger unless a program sets it.
var Logf = log.Printf

// ErrUnsafe is returned (wrapped) by Verify, Write and MkdirPrivate when a file or folder is
// readable by other users, or the file system cannot keep it private (FAT/exFAT, some shares).
var ErrUnsafe = errors.New("privfile: unsafe permissions")

func unsafeErr(path, why string) error {
	return fmt.Errorf("%w: %s: %s", ErrUnsafe, path, why)
}

// Write atomically replaces path with data. The data goes to a temporary file in the same folder
// that is created private, verified before anything is written, synced and renamed over path.
func Write(path string, data []byte) error {
	dir, base := filepath.Split(path)
	if dir == "" {
		dir = "."
	}
	var (
		f   *os.File
		tmp string
		err error
	)
	for range 100 {
		tmp = filepath.Join(dir, "."+base+".tmp-"+randHex(6))
		f, err = createPrivate(tmp)
		if !errors.Is(err, os.ErrExist) {
			break
		}
	}
	if err != nil {
		return fmt.Errorf("privfile: create %s: %w", path, err)
	}
	ok := false
	defer func() {
		if !ok {
			f.Close()
			os.Remove(tmp)
		}
	}()
	if err := verifyOpen(f); err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		return fmt.Errorf("privfile: write %s: %w", path, err)
	}
	if err := f.Sync(); err != nil {
		return fmt.Errorf("privfile: sync %s: %w", path, err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("privfile: close %s: %w", path, err)
	}
	if err := os.Rename(tmp, path); err != nil {
		return fmt.Errorf("privfile: rename %s: %w", path, err)
	}
	ok = true
	syncDir(dir)
	return nil
}

// MkdirPrivate creates dir (and any missing parents with mode 0700) with private protection.
// An existing folder is left as it is; call Verify to check it.
func MkdirPrivate(dir string) error {
	if fi, err := os.Lstat(dir); err == nil {
		if !fi.IsDir() {
			return fmt.Errorf("privfile: %s exists and is not a folder", dir)
		}
		return nil
	}
	if parent := filepath.Dir(dir); parent != dir {
		if err := os.MkdirAll(parent, 0o700); err != nil {
			return fmt.Errorf("privfile: %w", err)
		}
	}
	if err := mkdirPrivate(dir); err != nil && !errors.Is(err, os.ErrExist) {
		return fmt.Errorf("privfile: mkdir %s: %w", dir, err)
	}
	return nil
}

// VerifyTree runs Verify on dir and on every file and folder below it.
func VerifyTree(dir string) error {
	return filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := Verify(p); err != nil {
			return err
		}
		return nil
	})
}

func randHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}
