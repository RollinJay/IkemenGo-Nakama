package wakelock

import (
	"errors"
	"runtime"

	"golang.org/x/sys/windows"
)

const (
	esContinuous     = 0x80000000
	esSystemRequired = 0x00000001
)

var procSetThreadExecutionState = windows.NewLazySystemDLL("kernel32.dll").NewProc("SetThreadExecutionState")

// threadHolder keeps one OS thread alive that holds the execution state: the state belongs
// to the thread that set it.
type threadHolder struct {
	stop chan struct{}
	done chan struct{}
}

func newHolder() holder { return &threadHolder{} }

func (t *threadHolder) mechanism() string { return "SetThreadExecutionState" }

func (t *threadHolder) hold() error {
	if err := procSetThreadExecutionState.Find(); err != nil {
		return errors.New("SetThreadExecutionState is not available")
	}
	t.stop, t.done = make(chan struct{}), make(chan struct{})
	result := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		defer close(t.done)
		r, _, err := procSetThreadExecutionState.Call(uintptr(esContinuous | esSystemRequired))
		if r == 0 {
			result <- errors.New("SetThreadExecutionState failed: " + err.Error())
			return
		}
		result <- nil
		<-t.stop
		procSetThreadExecutionState.Call(uintptr(esContinuous))
	}()
	return <-result
}

func (t *threadHolder) release() {
	if t.stop == nil {
		return
	}
	close(t.stop)
	<-t.done
}
