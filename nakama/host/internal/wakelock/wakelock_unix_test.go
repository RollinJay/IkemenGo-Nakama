//go:build linux || darwin

package wakelock

import (
	"os"
	"testing"
)

// TestRealHold holds and releases the real wake lock of this system. It changes the system's
// sleep state for a moment, so it only runs with IKEMEN_HOST_WAKELOCK_REAL=1 (and never in test
// mode).
func TestRealHold(t *testing.T) {
	if os.Getenv("IKEMEN_HOST_WAKELOCK_REAL") != "1" {
		t.Skip("set IKEMEN_HOST_WAKELOCK_REAL=1 to hold the real wake lock for a moment")
	}
	t.Setenv("IKEMEN_HOST_TEST", "")
	SetEnabled(true)
	if err := Hold(); err != nil {
		t.Skipf("this system refused the wake lock: %v", err)
	}
	s := Status()
	t.Logf("held: %+v", s)
	if !s.Held || s.Mechanism == "" || s.Mechanism == "test" {
		t.Errorf("status: %+v", s)
	}
	h, _ := current.(*childHolder)
	Release()
	if Status().Held {
		t.Error("still held")
	}
	if h != nil {
		select {
		case <-h.done:
		default:
			t.Error("the wake lock child is still running")
		}
	}
}
