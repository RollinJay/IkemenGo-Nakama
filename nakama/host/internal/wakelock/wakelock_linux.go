package wakelock

import "syscall"

// newHolder runs systemd-inhibit around `cat`, whose stdin is a pipe only ikemen-host writes
// to: when ikemen-host exits, even killed, cat reads EOF, so cat and systemd-inhibit end and
// the lock goes with them. (`sleep infinity` would outlive a killed ikemen-host.)
func newHolder() holder {
	return &childHolder{name: "systemd-inhibit", stdinPipe: true, args: []string{
		"--what=sleep:idle", "--who=IKEMEN Server Host", "--why=Game server running", "--mode=block",
		"cat"}}
}

func sysProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Pdeathsig: syscall.SIGTERM, Setpgid: true}
}
