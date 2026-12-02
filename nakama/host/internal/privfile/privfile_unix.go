//go:build !windows

package privfile

import (
	"os"
	"syscall"
)

// currentUID is a variable so tests can simulate a file owned by someone else.
var currentUID = os.Getuid

func createPrivate(name string) (*os.File, error) {
	return os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
}

func mkdirPrivate(dir string) error {
	if err := os.Mkdir(dir, 0o700); err != nil {
		return err
	}
	// The folder is new and empty: undo a umask that removed owner bits.
	return os.Chmod(dir, 0o700)
}

// Verify checks that path is a regular file or folder (not a symlink), has no group or other
// permission bits, and is owned by the current user.
func Verify(path string) error {
	fi, err := os.Lstat(path)
	if err != nil {
		return err
	}
	return verifyInfo(path, fi)
}

func verifyInfo(path string, fi os.FileInfo) error {
	if fi.Mode()&os.ModeSymlink != 0 {
		return unsafeErr(path, "is a symbolic link")
	}
	if perm := fi.Mode().Perm(); perm&0o077 != 0 {
		return unsafeErr(path, "readable or writable by other users (mode "+perm.String()+")")
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok && int(st.Uid) != currentUID() {
		return unsafeErr(path, "owned by another user")
	}
	return nil
}

// VerifyClosed checks a folder that holds programs, scripts or backups rather than secrets: it
// must not be a symlink, must be owned by the current user, and no other user may change it (no
// group or other write bit). Its files and folders are created 0700/0600, so read bits on the
// folder itself reveal only names.
func VerifyClosed(path string) error {
	fi, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return unsafeErr(path, "is a symbolic link")
	}
	if perm := fi.Mode().Perm(); perm&0o022 != 0 {
		return unsafeErr(path, "other users can change it (mode "+perm.String()+")")
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok && int(st.Uid) != currentUID() {
		return unsafeErr(path, "owned by another user")
	}
	return nil
}

// verifyOpen checks the file Write just created through its descriptor, so the check is about
// that file and not whatever the name points to by now.
func verifyOpen(f *os.File) error {
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	return verifyInfo(f.Name(), fi)
}

func syncDir(dir string) {
	if d, err := os.Open(dir); err == nil {
		d.Sync()
		d.Close()
	}
}

// UnderWine reports whether this program runs under Wine; never on Unix builds.
func UnderWine() bool { return false }
