package supervisor

import (
	"errors"
	"io/fs"
	"os"
)

// checkListenerOwner checks that every IPv4 and IPv6 listener on port belongs to this user
// (see listener.go). pid is not used: /proc/net/tcp names the uid, not the process.
func checkListenerOwner(port, pid int) error {
	var uids []int
	for _, f := range []string{"/proc/net/tcp", "/proc/net/tcp6"} {
		b, err := os.ReadFile(f)
		if errors.Is(err, fs.ErrNotExist) {
			continue // no IPv6
		}
		if err != nil {
			return err
		}
		u, err := procNetListenerUIDs(b, port)
		if err != nil {
			return err
		}
		uids = append(uids, u...)
	}
	return uidsError(port, os.Getuid(), uids)
}
