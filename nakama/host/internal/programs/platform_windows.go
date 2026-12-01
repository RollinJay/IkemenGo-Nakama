//go:build windows

package programs

import (
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

// hideWindow keeps a console program started by ikemen-host-bg.exe from flashing a window.
func hideWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
}

func defaultSystem32Dir() string {
	d, err := windows.GetSystemDirectory()
	if err != nil {
		return ""
	}
	return d
}
