//go:build !windows

package programs

import "os/exec"

func hideWindow(*exec.Cmd) {}

func defaultSystem32Dir() string { return "" }
