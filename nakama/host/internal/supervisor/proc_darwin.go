package supervisor

import (
	"bytes"
	"errors"
	"os/exec"
	"syscall"

	"golang.org/x/sys/unix"
)

// setProcAttrs puts the child in its own process group, so a Ctrl-C in the terminal reaches
// only ikemen-host, which then stops the children in order. macOS has no Pdeathsig: children
// a killed supervisor leaves behind are ended at the next start through run/*.pid.
func setProcAttrs(cmd *exec.Cmd, _ Component) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// exePath is the executable of a running process, from kern.procargs2 (argc, then the
// executable path).
func exePath(pid int) (string, error) {
	b, err := unix.SysctlRaw("kern.procargs2", pid)
	if err != nil {
		return "", err
	}
	if len(b) < 5 {
		return "", errors.New("short kern.procargs2")
	}
	rest := b[4:]
	if i := bytes.IndexByte(rest, 0); i > 0 {
		return string(rest[:i]), nil
	}
	return "", errors.New("no executable path")
}
