//go:build linux || darwin

package supervisor

import (
	"os"
	"syscall"
	"time"
)

// interrupt asks a child to stop: SIGINT (Nakama, Caddy; a fast shutdown for PostgreSQL).
func interrupt(p *os.Process) error { return p.Signal(syscall.SIGINT) }

// attachToJob is Windows-only; Linux uses Pdeathsig and macOS the pid files.
func attachToJob(*os.Process) error { return nil }

func alive(pid int) bool { return syscall.Kill(pid, 0) == nil }

func pathEqual(a, b string) bool { return a == b }

// endStale ends a process an earlier supervisor left running: SIGINT for PostgreSQL (a fast
// shutdown), SIGTERM for the others, then SIGKILL after 15 s.
func endStale(pid int, postgres bool) {
	sig := syscall.SIGTERM
	if postgres {
		sig = syscall.SIGINT
	}
	if syscall.Kill(pid, sig) != nil {
		return
	}
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if !alive(pid) {
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
	syscall.Kill(pid, syscall.SIGKILL)
}

// watchPID is only needed on Windows (PostgreSQL started through pg_ctl).
func watchPID(int) (<-chan struct{}, error) { return nil, errNotChild }
