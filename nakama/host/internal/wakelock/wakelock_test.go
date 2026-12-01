package wakelock

import (
	"strings"
	"testing"
)

// TestTestModeRecords: in test mode the calls are recorded and nothing real is held.
func TestTestModeRecords(t *testing.T) {
	t.Setenv("IKEMEN_HOST_TEST", "1")
	ResetCalls()
	SetEnabled(true)
	if err := Hold(); err != nil {
		t.Fatal(err)
	}
	Hold() // already held: nothing more
	if s := Status(); !s.Held || s.Mechanism != "test" || s.Error != "" {
		t.Errorf("status: %+v", s)
	}
	Release()
	Release()
	if got := strings.Join(Calls(), ","); got != "hold,release" {
		t.Errorf("calls: %s", got)
	}
	SetEnabled(false)
	Hold()
	if s := Status(); s.Held || !s.Disabled {
		t.Errorf("disabled: %+v", s)
	}
	if got := strings.Join(Calls(), ","); got != "hold,release" {
		t.Errorf("a disabled lock was taken: %s", got)
	}
	SetEnabled(true)
	ResetCalls()
}
