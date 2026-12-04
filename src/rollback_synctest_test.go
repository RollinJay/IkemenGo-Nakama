package main

import "testing"

// The offline rollback sync test (Netplay.Rollback DesyncTestFrames with
// DesyncTestAI off) has no netConnection: each GGPO input slot reads its own
// player's controller.
func TestRollbackSyncTestLocalInputs(t *testing.T) {
	localReplayTestInput(t)
	rs := &RollbackSystem{}
	hold(0, 0, true) // P1 up
	hold(1, 4, true) // P2 a
	values := [][]byte{rs.getInputs(0), rs.getInputs(1)}
	for i, b := range values {
		if len(b) != 8 {
			t.Fatalf("slot %d: %d bytes", i, len(b))
		}
	}
	inputs, _ := decodeInputs(values)
	if inputs[0] != IB_PU {
		t.Fatalf("slot 0 = %b, want P1's up", inputs[0])
	}
	if inputs[1] != IB_A {
		t.Fatalf("slot 1 = %b, want P2's a", inputs[1])
	}
}
