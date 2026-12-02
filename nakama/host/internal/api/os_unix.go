//go:build !windows

package api

import (
	"os"

	"golang.org/x/sys/unix"
)

// diskFree is the space an unprivileged user may still write under path.
func diskFree(path string) (uint64, error) {
	var st unix.Statfs_t
	if err := unix.Statfs(path, &st); err != nil {
		return 0, err
	}
	return uint64(st.Bavail) * uint64(st.Bsize), nil
}

// isAdmin reports running as root, which PostgreSQL refuses (spec §1.1 step 1).
func isAdmin() bool { return os.Geteuid() == 0 }
