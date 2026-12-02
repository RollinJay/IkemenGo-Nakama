package firewall

import (
	"context"
	"os/exec"
	"path/filepath"
)

// runCommand runs name with args (no shell) and returns its combined output. On Windows the
// child gets no console window (hideWindow), so the background exe flashes nothing.
func runCommand(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	hideWindow(cmd)
	return cmd.CombinedOutput()
}

// lookPath finds a program in PATH, or in /usr/sbin and /sbin, which a user's PATH often lacks.
func lookPath(name string) (string, error) {
	p, err := exec.LookPath(name)
	if err == nil {
		return p, nil
	}
	for _, dir := range []string{"/usr/sbin", "/sbin"} {
		if p, err2 := exec.LookPath(filepath.Join(dir, name)); err2 == nil {
			return p, nil
		}
	}
	return "", err
}
