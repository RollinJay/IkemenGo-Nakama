//go:build !windows

package programs

import "os/exec"

func hideWindow(*exec.Cmd) {}

func system32Dir() string { return "" }
