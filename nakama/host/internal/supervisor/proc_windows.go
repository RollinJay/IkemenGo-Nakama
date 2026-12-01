package supervisor

import (
	"errors"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// setProcAttrs starts children without a console window.
func setProcAttrs(cmd *exec.Cmd, _ Component) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true,
		CreationFlags: windows.CREATE_NO_WINDOW | windows.CREATE_NEW_PROCESS_GROUP}
}

// interrupt ends the child: a CREATE_NO_WINDOW child cannot get CTRL_BREAK without console
// tricks, so Nakama and Caddy are ended with TerminateProcess. PostgreSQL is stopped cleanly
// with pg_ctl first, so nothing that keeps data is ended this way.
func interrupt(p *os.Process) error { return p.Kill() }

var (
	jobOnce   sync.Once
	jobHandle windows.Handle
	jobErr    error
)

// job is ikemen-host's Job Object with JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE. Its handle is never
// closed: when ikemen-host exits for any reason, Windows closes it and ends every child.
func job() (windows.Handle, error) {
	jobOnce.Do(func() {
		h, err := windows.CreateJobObject(nil, nil)
		if err != nil {
			jobErr = err
			return
		}
		info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
		info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
		if _, err := windows.SetInformationJobObject(h, windows.JobObjectExtendedLimitInformation,
			uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
			windows.CloseHandle(h)
			jobErr = err
			return
		}
		jobHandle = h
	})
	return jobHandle, jobErr
}

// attachToJob puts a child into the Job Object right after it started. Its own children (the
// PostgreSQL server pg_ctl starts, and its backends) inherit the job.
func attachToJob(p *os.Process) error {
	return attachPID(p.Pid)
}

func attachPID(pid int) error {
	j, err := job()
	if err != nil {
		return err
	}
	h, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(pid))
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)
	return windows.AssignProcessToJobObject(j, h)
}

func alive(pid int) bool {
	h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	ev, err := windows.WaitForSingleObject(h, 0)
	return err == nil && ev == uint32(windows.WAIT_TIMEOUT)
}

func pathEqual(a, b string) bool { return strings.EqualFold(a, b) }

// exePath is the executable of a running process.
func exePath(pid int) (string, error) {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return "", err
	}
	defer windows.CloseHandle(h)
	buf := make([]uint16, windows.MAX_LONG_PATH)
	n := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(h, 0, &buf[0], &n); err != nil {
		return "", err
	}
	return windows.UTF16ToString(buf[:n]), nil
}

// endStale ends a process an earlier supervisor left running (normally the Job Object already
// did).
func endStale(pid int, _ bool) {
	h, err := windows.OpenProcess(windows.PROCESS_TERMINATE|windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		return
	}
	defer windows.CloseHandle(h)
	windows.TerminateProcess(h, 1)
	windows.WaitForSingleObject(h, 15000)
}

// watchPID returns a channel closed when the process pid exits: the PostgreSQL server that
// pg_ctl started, which is not ikemen-host's child.
func watchPID(pid int) (<-chan struct{}, error) {
	h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		return nil, err
	}
	if err := attachPID(pid); err != nil && !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		_ = err // already in a job that does not allow nesting; pg_ctl's own job keeps it tied
	}
	done := make(chan struct{})
	go func() {
		windows.WaitForSingleObject(h, windows.INFINITE)
		windows.CloseHandle(h)
		close(done)
	}()
	return done, nil
}
