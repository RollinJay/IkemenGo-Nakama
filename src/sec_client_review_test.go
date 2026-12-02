package main

import "testing"

// The frame delay is a host setting: a value the other player's game sent
// must not make GGPO's input queue pad more frames than it holds (a panic).
func TestRollbackFrameDelayBounded(t *testing.T) {
	cases := map[int]int{
		-5:   0,
		0:    0,
		2:    2,
		10:   10,
		1000: maxRollbackFrameDelay,
	}
	for in, want := range cases {
		if got := rollbackFrameDelay(in); got != want {
			t.Errorf("rollbackFrameDelay(%d) = %d, want %d", in, got, want)
		}
	}
	if maxRollbackFrameDelay >= 64 {
		t.Errorf("maxRollbackFrameDelay %d reaches GGPO's first-input limit", maxRollbackFrameDelay)
	}
}
