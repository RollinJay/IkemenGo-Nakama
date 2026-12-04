package main

import (
	"net"
	"testing"
	"time"
)

// netplayTestPair connects two delay-netplay sessions in memory (net.Pipe),
// both at frame time with their input streams running, as Synchronize leaves
// them just before its closing update.
func netplayTestPair(t *testing.T, at int32) (a, b *NetConnection) {
	t.Helper()
	savedSync, savedLoading := sys.cfg.Netplay.SyncTimeout, sys.cfg.Netplay.LoadingTimeout
	savedEsc, savedGameEnd := sys.esc, sys.gameEnd
	sys.cfg.Netplay.SyncTimeout, sys.cfg.Netplay.LoadingTimeout = 5000, 5000
	sys.esc, sys.gameEnd = false, false
	ca, cb := net.Pipe()
	a, b = NewNetConnection(), NewNetConnection()
	a.conn, a.host = ca, true
	b.conn = cb
	for _, nc := range []*NetConnection{a, b} {
		nc.locIn, nc.remIn = 0, 1
		nc.time = at
		nc.buf[nc.locIn].reset(at)
		nc.buf[nc.remIn].reset(at)
		// A frame passes in about a millisecond here, not 1/60 s.
		nc.awaitFrame = func(int) bool {
			time.Sleep(time.Millisecond)
			return true
		}
		nc.startInputStreams()
	}
	t.Cleanup(func() {
		a.Close()
		b.Close()
		sys.cfg.Netplay.SyncTimeout, sys.cfg.Netplay.LoadingTimeout = savedSync, savedLoading
		sys.esc, sys.gameEnd = savedEsc, savedGameEnd
	})
	return a, b
}

// waitState waits until the session leaves NS_Playing (its receiver read the
// other game's end marker).
func waitStopped(t *testing.T, nc *NetConnection) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for nc.st == NS_Playing {
		if time.Now().After(deadline) {
			t.Fatalf("the other game's end of stream never arrived")
		}
		time.Sleep(time.Millisecond)
	}
}

// The closing update of the synchronization after a quick match: game B
// advances one frame on both games' frame and goes straight on to the
// automatic next match, whose first step stops the input streams (Stop),
// while game A still waits for B's frame. B's frame arrives before B's end
// marker, so A must advance on it as B did. It did not: A saw the stream
// stopped and left the frame, one frame behind B, and the next match's
// synchronization failed on the time check (A 1924, B 1925).
func TestNetplayEndOfStreamStillAdvances(t *testing.T) {
	const at = 1924
	a, b := netplayTestPair(t, at)
	// Both games hold buttons on these frames (players mash through the
	// end of the match): the ready bit makes the frames non-empty.
	a.ready, b.ready = true, true

	bStop := make(chan error, 1)
	first := true
	a.awaitFrame = func(int) bool {
		if first {
			first = false
			// B gets A's frame and advances first.
			b.update(false)
			if b.time != at+1 {
				t.Errorf("B did not advance: time %d", b.time)
			}
			// B's next match stops the streams before any other frame.
			go func() { bStop <- b.Stop() }()
			waitStopped(t, a)
			return true
		}
		time.Sleep(time.Millisecond)
		return true
	}
	a.update(false)
	if err := <-bStop; err != nil {
		t.Fatalf("B's Stop: %v", err)
	}
	if err := a.Stop(); err != nil {
		t.Fatalf("A's Stop: %v", err)
	}
	if a.time != b.time {
		t.Fatalf("the games are a frame apart after the closing update: A %d, B %d", a.time, b.time)
	}
	if a.time != at+1 {
		t.Fatalf("A at %d, want %d", a.time, at+1)
	}
}

// A game whose stream ended without the frame this one waits for (the
// other game stopped before it advanced) is not advanced on: the update
// returns at once, as before, for the next Synchronize to compare times.
func TestNetplayEndOfStreamWithoutFrame(t *testing.T) {
	const at = 500
	a, b := netplayTestPair(t, at)
	bStop := make(chan error, 1)
	go func() { bStop <- b.Stop() }()
	waitStopped(t, a)
	done := make(chan struct{})
	go func() {
		a.update(false)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatalf("update hangs once the other game's stream ended")
	}
	if err := <-bStop; err != nil {
		t.Fatalf("B's Stop: %v", err)
	}
	if err := a.Stop(); err != nil {
		t.Fatalf("A's Stop: %v", err)
	}
	if a.time != at || b.time != at {
		t.Fatalf("times A %d, B %d; want both %d", a.time, b.time, at)
	}
}

// Honest lockstep frames before the end still pass one per update on both
// games, and both stop at the same time.
func TestNetplayLockstepThenStop(t *testing.T) {
	const at, frames = 100, 120
	a, b := netplayTestPair(t, at)
	errs := make(chan error, 2)
	for _, nc := range []*NetConnection{a, b} {
		nc := nc
		go func() {
			for i := 0; i < frames; i++ {
				nc.ready = i%3 == 0
				nc.update(false)
			}
			errs <- nil
		}()
	}
	<-errs
	<-errs
	if a.time != at+frames || b.time != at+frames {
		t.Fatalf("times A %d, B %d; want both %d", a.time, b.time, at+frames)
	}
	stopped := make(chan error, 1)
	go func() { stopped <- b.Stop() }()
	if err := a.Stop(); err != nil {
		t.Fatalf("A's Stop: %v", err)
	}
	if err := <-stopped; err != nil {
		t.Fatalf("B's Stop: %v", err)
	}
}

// The other game ended its stream and then stopped reading this one's: the
// end marker this game's sender then writes never completes (net.Pipe
// writes block until read, as a full send window would). update must not
// wait for it forever: it fails the session after the sync timeout instead
// of hanging the game loop.
func TestNetplayEndOfStreamPeerNotReading(t *testing.T) {
	const at = 700
	savedSync, savedLoading := sys.cfg.Netplay.SyncTimeout, sys.cfg.Netplay.LoadingTimeout
	savedEsc, savedGameEnd, savedWarning := sys.esc, sys.gameEnd, sys.sessionWarning
	sys.cfg.Netplay.SyncTimeout, sys.cfg.Netplay.LoadingTimeout = 300, 5000
	sys.esc, sys.gameEnd, sys.sessionWarning = false, false, ""
	ca, cb := net.Pipe()
	a := NewNetConnection()
	a.conn, a.host = ca, true
	a.locIn, a.remIn = 0, 1
	a.time = at
	a.buf[a.locIn].reset(at)
	a.buf[a.remIn].reset(at)
	a.awaitFrame = func(int) bool {
		time.Sleep(time.Millisecond)
		return true
	}
	a.startInputStreams()
	t.Cleanup(func() {
		a.Close()
		cb.Close()
		sys.cfg.Netplay.SyncTimeout, sys.cfg.Netplay.LoadingTimeout = savedSync, savedLoading
		sys.esc, sys.gameEnd, sys.sessionWarning = savedEsc, savedGameEnd, savedWarning
	})
	// The other game: its end marker, then it reads nothing more.
	go cb.Write([]byte{0xff, 0xff})
	waitStopped(t, a)

	done := make(chan struct{})
	go func() {
		a.update(false)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatalf("update hangs while the other game does not read")
	}
	if a.time != at {
		t.Fatalf("A advanced to %d without the other game's frame", a.time)
	}
	if a.st != NS_Error && a.st != NS_End {
		t.Fatalf("session state %d, want it failed", a.st)
	}
}
