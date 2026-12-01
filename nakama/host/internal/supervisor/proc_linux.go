package supervisor

import (
	"os"
	"os/exec"
	"strconv"
	"syscall"
)

// setProcAttrs puts the child in its own process group (a Ctrl-C in the terminal reaches only
// ikemen-host, which then stops the children in order) and has the kernel signal it if
// ikemen-host dies: SIGINT for PostgreSQL (a fast shutdown), SIGTERM for the others.
func setProcAttrs(cmd *exec.Cmd, c Component) {
	sig := syscall.SIGTERM
	if c == Postgres {
		sig = syscall.SIGINT
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pdeathsig: sig}
}

// exePath is the executable of a running process.
func exePath(pid int) (string, error) {
	return os.Readlink("/proc/" + strconv.Itoa(pid) + "/exe")
}
