// Package wakelock keeps the computer (not the display) awake while servers run (spec §4.7).
//
//   - Windows: a dedicated, OS-locked goroutine holds SetThreadExecutionState(ES_CONTINUOUS |
//     ES_SYSTEM_REQUIRED) until Release.
//   - macOS: a child `caffeinate -i -w <our pid>`.
//   - Linux: a child `systemd-inhibit --what=sleep:idle ... cat` whose stdin only ikemen-host
//     holds open, so it ends with ikemen-host however that exits (Pdeathsig as well).
//
// In test mode (IKEMEN_HOST_TEST=1) nothing is held: the would-be calls are recorded and
// Calls returns them.
package wakelock

import (
	"errors"
	"os"
	"sync"
)

// State is what the dashboard shows.
type State struct {
	Held      bool   // the computer is kept awake
	Mechanism string // "SetThreadExecutionState", "caffeinate", "systemd-inhibit", "test"
	Error     string // why it could not be held (Held is false)
	Disabled  bool   // the user turned the wake lock off
}

// holder is one OS mechanism; release undoes hold.
type holder interface {
	hold() error
	release()
	mechanism() string
}

var (
	mu       sync.Mutex
	held     bool
	disabled bool
	current  holder
	lastErr  error
	calls    []string
)

func testMode() bool { return os.Getenv("IKEMEN_HOST_TEST") == "1" }

// Hold keeps the computer awake until Release. It does nothing when already held or disabled.
func Hold() error {
	mu.Lock()
	defer mu.Unlock()
	if held || disabled {
		return nil
	}
	if testMode() {
		calls = append(calls, "hold")
		held, lastErr = true, nil
		return nil
	}
	h := newHolder()
	if h == nil {
		lastErr = errors.New("keeping this computer awake is not supported on this system")
		return lastErr
	}
	if err := h.hold(); err != nil {
		lastErr = err
		return err
	}
	current, held, lastErr = h, true, nil
	return nil
}

// Release lets the computer sleep again.
func Release() {
	mu.Lock()
	defer mu.Unlock()
	releaseLocked()
}

func releaseLocked() {
	if !held {
		return
	}
	if testMode() && current == nil {
		calls = append(calls, "release")
	}
	if current != nil {
		current.release()
		current = nil
	}
	held = false
}

// SetEnabled turns the wake lock on or off (a dashboard setting). Turning it off releases it.
func SetEnabled(on bool) {
	mu.Lock()
	defer mu.Unlock()
	disabled = !on
	if disabled {
		releaseLocked()
		lastErr = nil
	}
}

// Status reports the current state.
func Status() State {
	mu.Lock()
	defer mu.Unlock()
	s := State{Held: held, Disabled: disabled}
	switch {
	case current != nil:
		s.Mechanism = current.mechanism()
	case held && testMode():
		s.Mechanism = "test"
	}
	if lastErr != nil {
		s.Error = lastErr.Error()
	}
	return s
}

// Calls returns the calls recorded in test mode ("hold", "release"), oldest first.
func Calls() []string {
	mu.Lock()
	defer mu.Unlock()
	return append([]string(nil), calls...)
}

// ResetCalls clears the recorded calls (tests).
func ResetCalls() {
	mu.Lock()
	defer mu.Unlock()
	calls = nil
}
