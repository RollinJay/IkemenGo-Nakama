package wakelock

import (
	"os"
	"strconv"
	"syscall"
)

func newHolder() holder {
	// -w: caffeinate ends by itself when ikemen-host exits (macOS has no Pdeathsig).
	return &childHolder{name: "caffeinate", args: []string{"-i", "-w", strconv.Itoa(os.Getpid())}}
}

func sysProcAttr() *syscall.SysProcAttr { return &syscall.SysProcAttr{Setpgid: true} }
