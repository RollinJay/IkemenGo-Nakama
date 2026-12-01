package autostart

import (
	"context"
	"os/exec"
)

// runCommand runs name with args (no shell) and returns its combined output. On Windows the
// child gets no console window (hideWindow), so the background exe flashes nothing.
func runCommand(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	hideWindow(cmd)
	return cmd.CombinedOutput()
}
