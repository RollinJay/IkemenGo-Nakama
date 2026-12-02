//go:build !windows

package firewall

import "os/exec"

func hideWindow(*exec.Cmd) {}
