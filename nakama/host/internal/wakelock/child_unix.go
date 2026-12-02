//go:build linux || darwin

package wakelock

import (
	"bytes"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"syscall"
	"time"
)

// childHolder holds the lock through a child process that keeps it while it runs.
type childHolder struct {
	name string
	args []string
	// stdinPipe gives the child a pipe as stdin whose write end only ikemen-host holds: when
	// ikemen-host exits for any reason, even SIGKILL, the child reads EOF.
	stdinPipe bool
	cmd       *exec.Cmd
	stdin     interface{ Close() error }
	done      chan struct{}
}

func (c *childHolder) mechanism() string { return c.name }

func (c *childHolder) hold() error {
	exe, err := exec.LookPath(c.name)
	if err != nil {
		return fmt.Errorf("%s is not available on this computer", c.name)
	}
	var stderr bytes.Buffer
	cmd := exec.Command(exe, c.args...)
	cmd.Stderr = &lockedBuffer{b: &stderr}
	cmd.SysProcAttr = sysProcAttr()
	if c.stdinPipe {
		w, err := cmd.StdinPipe()
		if err != nil {
			return fmt.Errorf("%s: %w", c.name, err)
		}
		c.stdin = w
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("%s: %w", c.name, err)
	}
	c.cmd, c.done = cmd, make(chan struct{})
	go func() {
		cmd.Wait()
		close(c.done)
	}()
	// A refusal (polkit, a missing logind) ends the child at once.
	select {
	case <-c.done:
		msg := strings.TrimSpace(stderrText(cmd))
		if msg == "" {
			msg = "it exited at once"
		}
		return errors.New(c.name + ": " + firstLine(msg))
	case <-time.After(700 * time.Millisecond):
		return nil
	}
}

func (c *childHolder) release() {
	if c.cmd == nil || c.cmd.Process == nil {
		return
	}
	if c.stdin != nil {
		c.stdin.Close()
	}
	select {
	case <-c.done:
		return
	case <-time.After(time.Second):
	}
	// The child leads its own process group (Setpgid): end the whole group.
	syscall.Kill(-c.cmd.Process.Pid, syscall.SIGTERM)
	select {
	case <-c.done:
	case <-time.After(3 * time.Second):
		syscall.Kill(-c.cmd.Process.Pid, syscall.SIGKILL)
		<-c.done
	}
}

func stderrText(cmd *exec.Cmd) string {
	if lb, ok := cmd.Stderr.(*lockedBuffer); ok {
		return lb.String()
	}
	return ""
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}
