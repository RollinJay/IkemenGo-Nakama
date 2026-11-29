package main

// Unit tests of a live spectator's adaptive cushion (liveCushion), its
// fast-forward cap (liveSpeedFPS), the focus gating of its controls and
// rewinding (replay_live_seek.go).

import (
	"testing"
	"time"
)

// fakeClock is a buffer clock the test moves.
type fakeClock struct{ t time.Time }

func (c *fakeClock) now() time.Time      { return c.t }
func (c *fakeClock) add(d time.Duration) { c.t = c.t.Add(d) }
func newFakeClock(b *NakamaReplayBuffer) *fakeClock {
	c := &fakeClock{t: time.Unix(1000, 0)}
	b.now = c.now
	return c
}

// feedEvery delivers count chunks, one each gap, from *next on.
func feedEvery(b *NakamaReplayBuffer, c *fakeClock, next *int32, count int, gap time.Duration) {
	for i := 0; i < count; i++ {
		c.add(gap)
		_ = b.ApplyChunk(testChunk("s", *next, 30))
		*next += 30
	}
}

func TestLiveCushionAdapts(t *testing.T) {
	b := NewNakamaReplayBuffer()
	b.ApplyHeader(ReplayStreamHeader{Stream: "s", DelayFrames: 180, InputCount: REPLAY_NUM_INPUTS, InputBytes: REPLAY_INPUT_BYTES})
	c := newFakeClock(b)
	next := int32(0)

	// The first frames come the delay after the header: not a wait.
	feedEvery(b, c, &next, 1, 3*time.Second)
	if got := b.CushionTarget(); got != liveCushionFloor {
		t.Fatalf("after the first chunk: %d", got)
	}
	// Chunks on time, with jitter, keep the floor.
	for i := 0; i < 20; i++ {
		feedEvery(b, c, &next, 1, 400*time.Millisecond)
		feedEvery(b, c, &next, 1, 600*time.Millisecond)
	}
	if got := b.CushionTarget(); got != liveCushionFloor {
		t.Fatalf("on time: %d, want the floor %d", got, liveCushionFloor)
	}
	if got := liveCushionRebuffer(b.CushionTarget()); got != liveReplayRebufferFrames {
		t.Fatalf("rebuffer at the floor: %d", got)
	}
	// A 2.5 s stall (then a burst) raises it to cover 150 frames plus two
	// chunks, and the rebuffer with it.
	feedEvery(b, c, &next, 1, 2500*time.Millisecond)
	feedEvery(b, c, &next, 4, time.Millisecond)
	if got := b.CushionTarget(); got != 210 {
		t.Fatalf("after a 2.5 s stall: %d, want 210", got)
	}
	if got := b.CushionWorstGap(); got != 2500*time.Millisecond {
		t.Fatalf("worst gap %v", got)
	}
	if got := liveCushionRebuffer(b.CushionTarget()); got != 180 {
		t.Fatalf("rebuffer after the stall: %d, want 180", got)
	}
	// A shorter wait does not lower it; it decays a frame a second.
	feedEvery(b, c, &next, 1, 1500*time.Millisecond)
	feedEvery(b, c, &next, 57, 500*time.Millisecond) // 30 s since the stall
	if got := b.CushionTarget(); got < 178 || got > 181 {
		t.Fatalf("30 s after the stall: %d, want about 180", got)
	}
	feedEvery(b, c, &next, 120, 500*time.Millisecond) // 90 s since the stall
	if got := b.CushionTarget(); got != liveCushionFloor {
		t.Fatalf("90 s after the stall: %d, want the floor", got)
	}
	if got := b.CushionWorstGap(); got != 0 {
		t.Fatalf("worst gap at the floor: %v", got)
	}
	// A very long stall is capped: it rebuffers once instead.
	feedEvery(b, c, &next, 1, 10*time.Second)
	if got := b.CushionTarget(); got != liveCushionCap {
		t.Fatalf("after a 10 s stall: %d, want the cap %d", got, liveCushionCap)
	}
	// It decays from the cap, not from the 660 frames the stall needed.
	feedEvery(b, c, &next, 6, 500*time.Millisecond)
	if got := b.CushionTarget(); got >= liveCushionCap || got < liveCushionCap-4 {
		t.Fatalf("3 s after a 10 s stall: %d, want just under the cap", got)
	}
	// A second long stall while it decays tops it up to the cap again.
	feedEvery(b, c, &next, 1, 8*time.Second)
	if got := b.CushionTarget(); got != liveCushionCap {
		t.Fatalf("after another stall: %d, want the cap", got)
	}
	stalled := c.t
	feedEvery(b, c, &next, 2*170, 500*time.Millisecond)
	if got := b.CushionTarget(); got < liveCushionFloor+8 || got > liveCushionFloor+12 {
		t.Fatalf("%v after the stall: %d, want about %d", c.t.Sub(stalled), got, liveCushionFloor+10)
	}
	feedEvery(b, c, &next, 2*10, 500*time.Millisecond)
	if got := b.CushionTarget(); got != liveCushionFloor {
		t.Fatalf("%v after the stall: %d, want the floor", c.t.Sub(stalled), got)
	}
	// One near the stall limit decays the same way.
	feedEvery(b, c, &next, 1, 19*time.Second)
	stalled = c.t
	feedEvery(b, c, &next, 2*180, 500*time.Millisecond)
	if got := b.CushionTarget(); got != liveCushionFloor {
		t.Fatalf("180 s after a 19 s stall: %d, want the floor", got)
	}
	feedEvery(b, c, &next, 1, 10*time.Second)

	// A Turns match's next stream starts with what this one learnt; its
	// header's delay is not a wait.
	n := NewNakamaReplayBuffer()
	n.now = c.now
	n.ApplyHeader(ReplayStreamHeader{Stream: "s", DelayFrames: 180, InputCount: REPLAY_NUM_INPUTS, InputBytes: REPLAY_INPUT_BYTES})
	n.InheritCushion(b)
	if got := n.CushionTarget(); got != liveCushionCap {
		t.Fatalf("next stream: %d, want %d", got, liveCushionCap)
	}
	c.add(5 * time.Second)
	_ = n.ApplyChunk(testChunk("s", 0, 30))
	if got := n.CushionTarget(); got > liveCushionCap || got < liveCushionCap-10 {
		t.Fatalf("next stream after its first chunk: %d", got)
	}
}

// The spectator's pacing and rebuffer follow the raised target.
func TestLivePaceFollowsCushion(t *testing.T) {
	b, rf := liveTestStream(t, 600)
	c := newFakeClock(b)
	next := int32(600)
	feedEvery(b, c, &next, 1, time.Second)
	feedEvery(b, c, &next, 1, 2500*time.Millisecond) // target 210
	rf.liveStarted = true
	edge := b.BufferedThrough()
	for _, tc := range []struct {
		behind int32
		fps    int
	}{{300, 63}, {270, 60}, {210, 60}, {209, 57}, {150, 57}} {
		rf.liveFrame = edge - tc.behind
		if got := rf.livePaceFPS(); got != tc.fps {
			t.Errorf("%d behind (target 210): %d fps, want %d", tc.behind, got, tc.fps)
		}
	}
	rf.liveFrame = 100
	if got := rf.liveRebufferNeed(); got != 100+180 {
		t.Fatalf("rebuffer need %d, want %d", got, 100+180)
	}
	// Catching up stops 60 frames past the target, not at 180.
	rf.liveFrame = edge - 700
	if !rf.liveCatchingUp() {
		t.Fatal("700 behind and not catching up")
	}
	rf.liveFrame = edge - 275
	if !rf.liveCatchingUp() {
		t.Fatal("stopped catching up inside target+60")
	}
	rf.liveFrame = edge - 265
	if rf.liveCatchingUp() {
		t.Fatal("still catching up at 265 behind (target 210)")
	}
}

// Fast-forward runs at 4x down to the cushion target, never into it.
func TestLiveFastForwardStopsAtCushion(t *testing.T) {
	b, rf := liveTestStream(t, 600)
	rf.liveStarted = true
	edge := b.BufferedThrough()
	rf.liveFrame = edge - 300
	if got := rf.liveSpeedFPS(true); got != 240 {
		t.Fatalf("300 behind holding fast-forward: %d", got)
	}
	steps := 0
	for rf.liveSpeedFPS(true) == 240 {
		rf.liveFrame++
		steps++
		if steps > 1000 {
			t.Fatal("never stopped")
		}
	}
	if behind := edge - rf.liveFrame; behind != liveCushionFloor {
		t.Fatalf("stopped %d behind, want the target %d", behind, liveCushionFloor)
	}
	// At the target it plays at the pace, held or not, and never faster.
	for i := 0; i < 30; i++ {
		if got := rf.liveSpeedFPS(true); got > 60 {
			t.Fatalf("%d behind: %d fps", edge-rf.liveFrame, got)
		}
		rf.liveFrame++
	}
	// Held at the cushion, a chunk arriving does not start a burst: it
	// starts again only more than liveFastForwardResume past the target.
	rf.liveFrame = edge - liveCushionFloor - liveFastForwardResume
	if got := rf.liveSpeedFPS(true); got == 240 {
		t.Fatal("a burst of fast-forward for two chunks")
	}
	rf.liveFrame--
	if got := rf.liveSpeedFPS(true); got != 240 {
		t.Fatalf("%d behind holding fast-forward: %d", edge-rf.liveFrame, got)
	}
	rf.liveSpeedFPS(false)
	// Without the button it does not fast-forward a spectator that is a
	// little behind.
	rf.liveFrame = edge - 300
	if got := rf.liveSpeedFPS(false); got != 63 {
		t.Fatalf("300 behind, not held: %d", got)
	}
	// With a raised target it stops earlier.
	c := newFakeClock(b)
	next := edge
	feedEvery(b, c, &next, 1, time.Second)
	feedEvery(b, c, &next, 1, 3*time.Second) // target 240
	edge = b.BufferedThrough()
	rf.liveFrame = edge - 301
	if got := rf.liveSpeedFPS(true); got != 240 {
		t.Fatalf("301 behind (target 240): %d", got)
	}
	rf.liveFrame = edge - 241
	if got := rf.liveSpeedFPS(true); got != 240 {
		t.Fatalf("241 behind (target 240), fast-forwarding: %d", got)
	}
	rf.liveFrame = edge - 240
	if got := rf.liveSpeedFPS(true); got == 240 {
		t.Fatal("fast-forwarding at the raised target")
	}
}

// withLiveSystem sets the parts of sys the live controls read, and the keys.
func withLiveSystem(t *testing.T, rf *ReplayFile, window bool, back, forward *bool) {
	t.Helper()
	oldRF, oldWindow, oldRunning, oldPaused, oldMenu := sys.replayFile, sys.watchWindow.active, sys.gameRunning, sys.paused, sys.motif.me.active
	oldKeys := liveSeekKeys
	sys.replayFile, sys.watchWindow.active, sys.gameRunning, sys.paused, sys.motif.me.active = rf, window, true, false, false
	liveSeekKeys = func(*System) liveButtons { return liveButtons{back: *back, forward: *forward} }
	t.Cleanup(func() {
		sys.replayFile, sys.watchWindow.active, sys.gameRunning, sys.paused, sys.motif.me.active = oldRF, oldWindow, oldRunning, oldPaused, oldMenu
		liveSeekKeys = oldKeys
	})
}

func TestLiveControlsOnlyFullScreen(t *testing.T) {
	_, rf := liveTestStream(t, 600)
	rf.liveStarted = true
	back, forward := false, true
	withLiveSystem(t, rf, true, &back, &forward)
	if sys.liveControlsFocused() || sys.liveFastForwardHeld() {
		t.Fatal("the watch window fast-forwards")
	}
	sys.watchWindow.active = false
	if !sys.liveControlsFocused() || !sys.liveFastForwardHeld() {
		t.Fatal("full screen does not fast-forward")
	}
	back = true
	if sys.liveFastForwardHeld() {
		t.Fatal("back and forward together fast-forward")
	}
	back = false
	sys.motif.me.active = true
	if sys.liveFastForwardHeld() {
		t.Fatal("fast-forwards with the pause menu open")
	}
	sys.motif.me.active = false
	// A replay file is not a live stream: its own button fast-forward
	// (update) applies, not this one.
	rf.fromFile = true
	if sys.liveControlsFocused() {
		t.Fatal("a replay file counts as a live stream")
	}
}

// fakeSeek is a liveSeekState whose save states are counted, not taken.
type fakeSeek struct {
	saved, freed, loaded int
	loadedState          *GameState
}

func newFakeSeek(t *testing.T) (*liveSeekState, *fakeSeek) {
	t.Helper()
	f := &fakeSeek{}
	ls := &liveSeekState{nextID: 1 << 24}
	ls.save = func(int) *GameState { f.saved++; return &GameState{} }
	ls.load = func(gs *GameState, _ int) { f.loaded++; f.loadedState = gs }
	ls.freeSave = func(int) { f.freed++ }
	ls.freeLoad = func(int) {}
	oldPaused := sys.paused
	t.Cleanup(func() { sys.paused = oldPaused; pausedState = nil })
	sys.paused = false
	return ls, f
}

// play runs frames passes of a full-screen fight that runs: step, then the
// tick reads the next frame.
func play(ls *liveSeekState, rf *ReplayFile, frames int, in liveSeekInput) {
	for i := 0; i < frames; i++ {
		in.running = !sys.paused
		ls.step(rf, in)
		if !sys.paused {
			rf.liveFrame++
		}
		in.now = in.now.Add(time.Second / 60)
	}
}

func TestLiveRewindBounds(t *testing.T) {
	b, rf := liveTestStream(t, 6000)
	rf.liveStarted, rf.liveFrame = true, 1
	ls, f := newFakeSeek(t)
	full := liveSeekInput{fullScreen: true, focused: true, round: 1, match: 1, now: time.Unix(2000, 0)}

	// A state every liveRewindInterval frames.
	play(ls, rf, 100, full)
	if len(ls.history) != 5 || f.saved != 5 {
		t.Fatalf("saved %d states (%d held) in 100 frames, want 5", f.saved, len(ls.history))
	}
	if ls.history[0].frame != 1 || ls.history[4].frame != 81 {
		t.Fatalf("saved at frames %d..%d", ls.history[0].frame, ls.history[4].frame)
	}

	// One press goes back at least liveRewindStep frames, to a saved state.
	press := full
	press.back = true
	ls.step(rf, press)
	if rf.liveFrame != 1 || !rf.liveRewound || !sys.paused || f.loaded != 1 {
		t.Fatalf("after a press at 101: frame %d rewound %v paused %v loads %d", rf.liveFrame, rf.liveRewound, sys.paused, f.loaded)
	}
	if len(ls.history) != 1 {
		t.Fatalf("states of the abandoned future kept: %d", len(ls.history))
	}
	// Holding it never goes before the first saved state.
	play(ls, rf, 120, press)
	if rf.liveFrame != 1 || f.loaded != 1 {
		t.Fatalf("held: frame %d loads %d", rf.liveFrame, f.loaded)
	}
	// Letting go plays forward again from there, saving as it goes.
	play(ls, rf, 400, full)
	if sys.paused || rf.liveFrame != 401 {
		t.Fatalf("after letting go: paused %v frame %d", sys.paused, rf.liveFrame)
	}
	// A viewer that rewound does not catch up by itself, but can
	// fast-forward back up to its cushion, and is live again there.
	edge := b.BufferedThrough()
	if rf.liveCatchingUp() {
		t.Fatal("catching up after a rewind")
	}
	if got := rf.liveSpeedFPS(false); got != 63 {
		t.Fatalf("rewound, not held: %d fps", got)
	}
	if got := rf.liveSpeedFPS(true); got != 240 {
		t.Fatalf("rewound, fast-forward held: %d fps", got)
	}
	rf.liveFrame = edge - liveCushionFloor
	rf.liveSpeedFPS(true)
	if rf.liveRewound {
		t.Fatal("still rewound at the cushion")
	}

	// The history holds at most liveRewindHistory states (30 s).
	rf.liveFrame = 1000
	ls.clearHistory()
	play(ls, rf, 3000, full)
	if len(ls.history) != liveRewindHistory {
		t.Fatalf("history %d states, want %d", len(ls.history), liveRewindHistory)
	}
	oldest := ls.history[0].frame
	if rf.liveFrame-oldest > liveRewindHistory*liveRewindInterval {
		t.Fatalf("reaches %d frames back", rf.liveFrame-oldest)
	}
	press.now = time.Unix(3000, 0)
	play(ls, rf, 600, press) // ten seconds held
	if rf.liveFrame != oldest {
		t.Fatalf("held long: frame %d, want the oldest state %d", rf.liveFrame, oldest)
	}
	play(ls, rf, 1, full)

	// A new round drops what was saved in the last one.
	play(ls, rf, 100, full)
	next := full
	next.round = 2
	at := rf.liveFrame
	press.round = 2
	ls.step(rf, press)
	if rf.liveFrame != at {
		t.Fatalf("rewound into the previous round: frame %d -> %d", at, rf.liveFrame)
	}
	play(ls, rf, 1, next)
	if len(ls.history) != 1 || ls.history[0].round != 2 {
		t.Fatalf("history after the round change: %d states", len(ls.history))
	}
}

// The lobby's watch window, unselected, has no rewind: back is ignored. It
// saves a state a second, for when it is selected.
func TestLiveRewindNotInWindow(t *testing.T) {
	_, rf := liveTestStream(t, 3000)
	rf.liveStarted, rf.liveFrame = true, 1
	ls, f := newFakeSeek(t)
	window := liveSeekInput{window: true, valid: true, back: true, round: 1, match: 1, now: time.Unix(2000, 0)}
	// Nothing while it catches up from further back than a rewind reaches.
	rf.liveCatchUp = true
	play(ls, rf, 120, window)
	if f.saved != 0 {
		t.Fatalf("saved %d states catching up from far behind", f.saved)
	}
	rf.liveCatchUp, rf.liveFrame = false, 1
	play(ls, rf, 300, window)
	if f.saved != 5 || f.loaded != 0 || sys.paused || rf.liveFrame != 301 || rf.liveRewound {
		t.Fatalf("window: saved %d loaded %d paused %v frame %d", f.saved, f.loaded, sys.paused, rf.liveFrame)
	}
	// Nothing while the fight cannot be rewound (between rounds,
	// rebuffering), and what was saved stays.
	wait := window
	wait.valid = false
	play(ls, rf, 120, wait)
	if f.saved != 5 || len(ls.history) != 5 {
		t.Fatalf("window not valid: saved %d history %d", f.saved, len(ls.history))
	}
	// At most liveRewindHistory*liveRewindInterval frames (30 s) back.
	play(ls, rf, 3000, window)
	n := len(ls.history)
	if span := ls.history[n-1].frame - ls.history[0].frame; n != 31 || span > liveRewindHistory*liveRewindInterval {
		t.Fatalf("window history %d states over %d frames", n, span)
	}
	ls.clearHistory()
	rf.liveFrame = 1
	// Not watching drops the history and lets go of a hold.
	full := liveSeekInput{fullScreen: true, focused: true, round: 1, match: 1, now: time.Unix(2100, 0)}
	play(ls, rf, 200, full)
	press := full
	press.back = true
	ls.step(rf, press)
	if !sys.paused {
		t.Fatal("not held")
	}
	ls.step(rf, liveSeekInput{round: 1, match: 1, now: time.Unix(2200, 0)})
	if sys.paused || len(ls.history) != 0 {
		t.Fatalf("after leaving full screen: paused %v history %d", sys.paused, len(ls.history))
	}
	// A pause menu or a round's end (not focused, still full screen) lets
	// go of the hold but keeps the history.
	play(ls, rf, 100, full)
	kept := len(ls.history)
	ls.step(rf, press)
	menu := full
	menu.focused = false
	ls.step(rf, menu)
	if sys.paused || len(ls.history) == 0 || len(ls.history) > kept {
		t.Fatalf("menu: paused %v history %d (had %d)", sys.paused, len(ls.history), kept)
	}
}

// Another stream (a Turns match's next) or another match starts a new
// history.
func TestLiveRewindForgetsOtherStreams(t *testing.T) {
	_, rf := liveTestStream(t, 3000)
	rf.liveStarted, rf.liveFrame = true, 1
	ls, f := newFakeSeek(t)
	full := liveSeekInput{fullScreen: true, focused: true, running: true, round: 1, match: 1, now: time.Unix(2000, 0)}
	play(ls, rf, 200, full)
	_, other := liveTestStream(t, 3000)
	rf.liveBuffer = other.liveBuffer
	rf.liveFrame = 1
	ls.step(rf, full)
	if len(ls.history) != 1 || ls.history[0].frame != 1 || f.freed != 10 {
		t.Fatalf("next stream: history %d freed %d", len(ls.history), f.freed)
	}
	ls.step(nil, full)
	if ls.file != nil || len(ls.history) != 0 {
		t.Fatal("kept a history after the replay closed")
	}
}

// A press of back with nothing to go back to leaves the fight running.
func TestLiveRewindPressWithNothingSaved(t *testing.T) {
	_, rf := liveTestStream(t, 3000)
	rf.liveStarted, rf.liveFrame = true, 1
	ls, f := newFakeSeek(t)
	full := liveSeekInput{fullScreen: true, focused: true, round: 1, match: 1, now: time.Unix(2000, 0)}
	press := full
	press.back = true
	// Held from entering full screen: no state saved before this frame.
	play(ls, rf, 60, press)
	if sys.paused || f.loaded != 0 || rf.liveFrame != 61 {
		t.Fatalf("nothing saved: paused %v loads %d frame %d", sys.paused, f.loaded, rf.liveFrame)
	}
	// Once there is, a press (held) goes back and holds.
	play(ls, rf, 100, full)
	play(ls, rf, 1, press)
	if !sys.paused || f.loaded != 1 {
		t.Fatalf("press: paused %v loads %d", sys.paused, f.loaded)
	}
	play(ls, rf, 1, full)
	// At the oldest saved state, a new press does not freeze the fight.
	for len(ls.history) > 1 {
		ls.history = ls.history[1:]
	}
	rf.liveFrame = ls.history[0].frame
	play(ls, rf, 30, press)
	if sys.paused || f.loaded != 1 {
		t.Fatalf("at the oldest: paused %v loads %d", sys.paused, f.loaded)
	}
}

// A rewind keeps the viewer's side of the system (keys, UI input, pause,
// Esc, quit) as it is, not as it was when the state was saved.
func TestLiveRewindKeepsViewerState(t *testing.T) {
	_, rf := liveTestStream(t, 3000)
	rf.liveStarted, rf.liveFrame = true, 1
	ls, _ := newFakeSeek(t)
	old := sys.SystemStateVars
	t.Cleanup(func() { sys.SystemStateVars = old })
	// The load copies the saved SystemStateVars, as GameState.LoadState does.
	ls.load = func(gs *GameState, _ int) {
		sys.keyInput, sys.keyString, sys.keyInputFresh = KeyEnter, "a", true
		sys.uiLastInputToken, sys.uiConsumeInputFrame, sys.uiFrameCounter = "a", 7, 7
		sys.gameEnd, sys.frameStepFlag, sys.esc = false, true, false
		sys.roundNo = 9
	}
	full := liveSeekInput{fullScreen: true, focused: true, round: 1, match: 1, now: time.Unix(2000, 0)}
	play(ls, rf, 200, full)
	sys.keyInput, sys.keyString, sys.keyInputFresh = KeyUnknown, "", false
	sys.uiLastInputToken, sys.uiConsumeInputFrame, sys.uiFrameCounter = "", 0, 500
	sys.gameEnd, sys.frameStepFlag, sys.esc = true, false, true
	if !ls.rewind(rf, liveRewindStep, 1, 1) {
		t.Fatal("no rewind")
	}
	if sys.keyInput != KeyUnknown || sys.keyString != "" || sys.keyInputFresh ||
		sys.uiLastInputToken != "" || sys.uiConsumeInputFrame != 0 || sys.uiFrameCounter != 500 ||
		!sys.gameEnd || sys.frameStepFlag || !sys.esc {
		t.Fatalf("viewer state rolled back: %+v", saveLiveViewerVars())
	}
	if sys.roundNo != 9 {
		t.Fatal("the fight's state was not loaded")
	}
}

// Fast-forwarding saves a state every liveRewindIntervalFF frames.
func TestLiveRewindSavesLessWhileFastForwarding(t *testing.T) {
	_, rf := liveTestStream(t, 3000)
	rf.liveStarted, rf.liveFrame = true, 1
	ls, f := newFakeSeek(t)
	full := liveSeekInput{fullScreen: true, focused: true, round: 1, match: 1, now: time.Unix(2000, 0)}
	rf.liveFastForward = true
	play(ls, rf, 240, full)
	if f.saved != 4 {
		t.Fatalf("fast-forwarding: %d saves in 240 frames, want 4", f.saved)
	}
	rf.liveFastForward = false
	play(ls, rf, 240, full)
	if f.saved != 4+12 {
		t.Fatalf("at 60 Hz: %d saves in all, want 16", f.saved)
	}
}

// The saved states go when the live replay closes or its match ends, not
// at the next match.
func TestLiveRewindReleasedWhenWatchingEnds(t *testing.T) {
	_, rf := liveTestStream(t, 3000)
	rf.liveStarted, rf.liveFrame = true, 1
	ls, f := newFakeSeek(t)
	oldSeek := liveSeek
	t.Cleanup(func() { liveSeek = oldSeek })
	full := liveSeekInput{fullScreen: true, focused: true, round: 1, match: 1, now: time.Unix(2000, 0)}

	// Closing another replay leaves the history alone.
	liveSeek = *ls
	play(&liveSeek, rf, 200, full)
	_, other := liveTestStream(t, 300)
	other.Close()
	if len(liveSeek.history) == 0 {
		t.Fatal("history dropped when another replay closed")
	}
	// Closing the watched one drops it, and lets go of a hold.
	press := full
	press.back = true
	liveSeek.step(rf, press)
	if !sys.paused {
		t.Fatal("not held")
	}
	saved := f.saved
	rf.Close()
	if len(liveSeek.history) != 0 || liveSeek.file != nil || liveSeek.buffer != nil || sys.paused || liveSeek.paused {
		t.Fatalf("after close: history %d file %v paused %v", len(liveSeek.history), liveSeek.file != nil, sys.paused)
	}
	if f.freed != saved {
		t.Fatalf("freed %d of %d saved states", f.freed, saved)
	}
	// The end of a match (runMatch) drops it too.
	_, rf2 := liveTestStream(t, 3000)
	rf2.liveStarted, rf2.liveFrame = true, 1
	play(&liveSeek, rf2, 200, full)
	liveSeekRelease(nil)
	if len(liveSeek.history) != 0 || liveSeek.file != nil {
		t.Fatal("history kept after the match")
	}
}

// withWatchFocus keeps the watch window's selection as it was.
func withWatchFocus(t *testing.T) {
	t.Helper()
	w := &sys.watchWindow
	focused, rewind, forward, live, pause, guard := w.focused, w.focusRewind, w.focusForward, w.focusLive, w.focusPause, w.focusGuard
	t.Cleanup(func() {
		w.focused, w.focusRewind, w.focusForward, w.focusLive, w.focusPause, w.focusGuard = focused, rewind, forward, live, pause, guard
	})
	w.focused = false
	w.focusGuard = [14]bool{}
}

// The lobby's watch window takes the controls only once the viewer selects
// it, and lets go of them when the match ends or the window closes.
func TestWatchFocusSelectsTheWindowControls(t *testing.T) {
	_, rf := liveTestStream(t, 600)
	rf.liveStarted = true
	back, forward := false, true
	withLiveSystem(t, rf, true, &back, &forward)
	withWatchFocus(t)
	if sys.liveControlsFocused() || sys.liveFastForwardHeld() || sys.watchSeekState() != "" {
		t.Fatal("an unselected window has the controls")
	}
	if !sys.setWatchFocus(true, []string{"L"}, []string{"R"}, nil, nil) || !sys.watchFocused() {
		t.Fatal("the window cannot be selected")
	}
	if !sys.liveControlsFocused() || !sys.liveFastForwardHeld() {
		t.Fatal("the selected window does not fast-forward")
	}
	if got := sys.watchSeekState(); got != "cushion" {
		t.Fatalf("forward held, not fast-forwarding: state %q, want cushion", got)
	}
	rf.liveFastForward = true
	if got := sys.watchSeekState(); got != "forward" {
		t.Fatalf("fast-forwarding: state %q", got)
	}
	rf.liveFastForward = false
	// A pause menu still takes the controls.
	sys.motif.me.active = true
	if sys.liveFastForwardHeld() {
		t.Fatal("fast-forwards with a menu open")
	}
	sys.motif.me.active = false
	// Letting go.
	if sys.setWatchFocus(false, nil, nil, nil, nil) || sys.liveControlsFocused() {
		t.Fatal("still selected after letting go")
	}
	// The match ends: the selection goes, and does not come back with the
	// next match.
	sys.setWatchFocus(true, nil, nil, nil, nil)
	sys.gameRunning = false
	if sys.watchFocused() {
		t.Fatal("still selected after the match")
	}
	sys.gameRunning = true
	if sys.watchFocused() || sys.liveControlsFocused() {
		t.Fatal("selected again in the next match")
	}
	// Nothing to select before the match runs.
	sys.gameRunning = false
	if sys.setWatchFocus(true, nil, nil, nil, nil) {
		t.Fatal("selected while loading")
	}
	sys.gameRunning = true
	// Not a live stream (a replay file), or no window.
	rf.fromFile = true
	if sys.setWatchFocus(true, nil, nil, nil, nil) {
		t.Fatal("a replay file's window selected")
	}
	rf.fromFile = false
	sys.watchWindow.active = false
	if sys.setWatchFocus(true, nil, nil, nil, nil) {
		t.Fatal("selected with no window")
	}
	// Clearing the window lets go of it.
	sys.watchWindow.active = true
	sys.setWatchFocus(true, nil, nil, nil, nil)
	oldGame := sys.presentation.game
	t.Cleanup(func() { sys.presentation.game = oldGame })
	sys.watchWindow.savedGame = oldGame
	sys.clearWatchWindow()
	if sys.watchWindow.focused {
		t.Fatal("still selected after the window was cleared")
	}
	sys.watchWindow.active = true
	// The replay closing (the stream failed or the viewer stopped) too.
	sys.setWatchFocus(true, nil, nil, nil, nil)
	rf.Close()
	if sys.watchFocused() {
		t.Fatal("still selected after the replay closed")
	}
}

// The selected window reads the buttons the room gave it, not the attack
// buttons full screen fast-forwards with (the room's: kicks leave the
// window).
func TestWatchFocusButtons(t *testing.T) {
	const keyL, keyR, keyA, keyX = Key(1001), Key(1002), Key(1003), Key(1004)
	oldKeys, oldState, oldJoy := sys.keyConfig, sys.keyState, sys.joystickConfig
	oldActive := sys.watchWindow.active
	withWatchFocus(t)
	t.Cleanup(func() {
		sys.keyConfig, sys.keyState, sys.joystickConfig = oldKeys, oldState, oldJoy
		sys.watchWindow.active = oldActive
	})
	sys.keyConfig = []KeyConfig{{Joy: -1, dL: int(keyL), dR: int(keyR), bA: int(keyA), bX: int(keyX)}}
	sys.joystickConfig = nil
	sys.keyState = map[Key]bool{}
	press := func(keys ...Key) (bool, bool) {
		sys.keyState = map[Key]bool{}
		for _, k := range keys {
			sys.keyState[k] = true
		}
		b := liveSeekKeys(&sys)
		return b.back, b.forward
	}
	sys.watchWindow.active = false
	if back, fwd := press(keyA); back || !fwd {
		t.Fatalf("full screen, a: back %v forward %v", back, fwd)
	}
	sys.watchWindow.active = true
	sys.watchWindow.focusRewind = watchButtons([]string{"L"}, 2)
	sys.watchWindow.focusForward = watchButtons([]string{"R"}, 3)
	if back, fwd := press(keyA); back || fwd {
		t.Fatalf("window, a: back %v forward %v", back, fwd)
	}
	if back, fwd := press(keyR); back || !fwd {
		t.Fatalf("window, R: back %v forward %v", back, fwd)
	}
	if back, fwd := press(keyL); !back || fwd {
		t.Fatalf("window, L: back %v forward %v", back, fwd)
	}
	// A screenpack's own buttons; unknown tokens fall back to L and R.
	sys.watchWindow.focusForward = watchButtons([]string{"x", " R "}, 3)
	if _, fwd := press(keyX); !fwd {
		t.Fatal("window, forward.key x not read")
	}
	if got := watchButtons([]string{"nope", ""}, 2); len(got) != 1 || got[0] != 2 {
		t.Fatalf("unknown tokens: %v", got)
	}
}

// In the selected window rewind works as full screen: states are saved
// while it is selected (also through a rebuffer, which only pauses the
// controls), and dropped when the viewer lets go of the window.
func TestLiveRewindInSelectedWindow(t *testing.T) {
	_, rf := liveTestStream(t, 3000)
	rf.liveStarted, rf.liveFrame = true, 1
	ls, f := newFakeSeek(t)
	sel := liveSeekInput{window: true, windowFocused: true, valid: true, focused: true, round: 1, match: 1, now: time.Unix(2000, 0)}
	play(ls, rf, 200, sel)
	if f.saved != 10 {
		t.Fatalf("selected window saved %d states in 200 frames, want 10", f.saved)
	}
	press := sel
	press.back = true
	ls.step(rf, press)
	if !rf.liveRewound || !sys.paused || f.loaded != 1 || rf.liveFrame > 201-liveRewindStep {
		t.Fatalf("rewind in the window: frame %d paused %v loads %d", rf.liveFrame, sys.paused, f.loaded)
	}
	play(ls, rf, 100, sel)
	// A rebuffer (or a round's end) takes the controls for a while: the
	// hold goes, the history stays.
	kept := len(ls.history)
	ls.step(rf, press)
	wait := sel
	wait.focused = false
	ls.step(rf, wait)
	if sys.paused || len(ls.history) == 0 || len(ls.history) > kept {
		t.Fatalf("rebuffering: paused %v history %d (had %d)", sys.paused, len(ls.history), kept)
	}
	// Letting go of the window: the hold goes, the history stays (and
	// grows a state a second).
	play(ls, rf, 60, sel)
	ls.step(rf, press)
	kept = len(ls.history)
	left := liveSeekInput{window: true, valid: true, round: 1, match: 1, now: time.Unix(2100, 0)}
	ls.step(rf, left)
	if sys.paused || len(ls.history) != kept {
		t.Fatalf("after leaving the window: paused %v history %d (had %d)", sys.paused, len(ls.history), kept)
	}
	// The position it rewound to stays: no jump back to live.
	if !rf.liveRewound {
		t.Fatal("leaving the window jumped back to live")
	}
}

// A window selected after it played a while unselected rewinds at once, to
// what was saved before it was selected.
func TestLiveRewindRightAfterSelecting(t *testing.T) {
	_, rf := liveTestStream(t, 3000)
	rf.liveStarted, rf.liveFrame = true, 1
	ls, f := newFakeSeek(t)
	window := liveSeekInput{window: true, valid: true, round: 1, match: 1, now: time.Unix(2000, 0)}
	play(ls, rf, 600, window)
	if f.saved != 10 {
		t.Fatalf("unselected window saved %d states in 600 frames, want 10", f.saved)
	}
	press := window
	press.windowFocused, press.focused, press.back = true, true, true
	ls.step(rf, press)
	if !rf.liveRewound || f.loaded != 1 || rf.liveFrame > 601-liveRewindStep || rf.liveFrame < 601-liveRewindStep-liveRewindIntervalWindow {
		t.Fatalf("first press after selecting: frame %d loads %d", rf.liveFrame, f.loaded)
	}
	// Held, it goes back to the oldest state saved unselected.
	press.now = time.Unix(2100, 0)
	play(ls, rf, 600, press)
	if rf.liveFrame != 1 {
		t.Fatalf("held: frame %d, want 1", rf.liveFrame)
	}
}

// Fast-forwarding in the selected window, the room's tick keeps to 60 Hz of
// wall time as it does while the replay catches up.
func TestWatchTickThrottledWhileFastForwarding(t *testing.T) {
	_, rf := liveTestStream(t, 600)
	rf.liveStarted = true
	old := sys.replayFile
	t.Cleanup(func() { sys.replayFile = old })
	sys.replayFile = rf
	if sys.watchCatchingUp() {
		t.Fatal("catching up at the normal pace")
	}
	rf.liveFastForward = true
	if !sys.watchCatchingUp() {
		t.Fatal("fast-forward does not throttle the room's tick")
	}
}

// Live (the selected window's live.key) plays fast down to exactly the
// cushion target and stops there; at the cushion already it does nothing.
func TestLiveJumpStopsAtCushion(t *testing.T) {
	b, rf := liveTestStream(t, 3000)
	rf.liveStarted = true
	edge := b.BufferedThrough()
	ls, _ := newFakeSeek(t)
	ls.file = rf
	rf.liveFrame = edge - 900
	rf.liveRewound = true
	if !ls.goLive(rf) || !rf.liveJump {
		t.Fatal("live 900 behind did not start a jump")
	}
	steps := 0
	// Held or not, as fast as a fast-forward, and without its resume
	// margin.
	for rf.liveSpeedFPS(false) == replayStreamFPS*liveFastForwardRate {
		rf.liveFrame++
		steps++
		if steps > 2000 {
			t.Fatal("never stopped")
		}
	}
	if behind := edge - rf.liveFrame; behind != liveCushionFloor {
		t.Fatalf("stopped %d behind, want the target %d", behind, liveCushionFloor)
	}
	if rf.liveJump || rf.liveFastForward || rf.liveRewound {
		t.Fatalf("after the jump: jump %v ff %v rewound %v", rf.liveJump, rf.liveFastForward, rf.liveRewound)
	}
	// At the cushion, or closer: nothing.
	if ls.goLive(rf) || rf.liveJump {
		t.Fatal("live at the cushion started a jump")
	}
	rf.liveFrame = edge - liveCushionFloor + 20
	if ls.goLive(rf) || rf.liveJump {
		t.Fatal("live inside the cushion started a jump")
	}
	// Up to two chunks past the target a viewer watches live: nothing.
	rf.liveFrame = edge - liveCushionFloor - liveJumpMargin
	if ls.goLive(rf) || rf.liveJump {
		t.Fatal("live at the cushion's margin started a jump")
	}
	// Further, it goes all the way down to the target, not the margin.
	rf.liveFrame--
	if !ls.goLive(rf) {
		t.Fatal("live past the margin did nothing")
	}
	steps = 0
	for rf.liveSpeedFPS(false) == replayStreamFPS*liveFastForwardRate {
		rf.liveFrame++
		steps++
	}
	if steps != liveJumpMargin+1 || edge-rf.liveFrame != liveCushionFloor || rf.liveJump {
		t.Fatalf("from past the margin: %d fast frames, stopped %d behind", steps, edge-rf.liveFrame)
	}
	rf.liveFrame++
	if rf.liveSpeedFPS(false) > 60 {
		t.Fatal("went on past the cushion")
	}
	// A rewind ends a jump.
	rf.liveFrame = edge - 900
	ls.goLive(rf)
	ls.history = []*liveSnapshot{{state: &GameState{}, id: 1, frame: edge - 1200, round: 1, match: 1}}
	if !ls.rewind(rf, liveRewindStep, 1, 1) || rf.liveJump {
		t.Fatal("the jump went on after a rewind")
	}
	// A new stream (Turns) ends it too.
	rf.liveJump = true
	rf.liveFrame = edge - 900
	if _, ok := rf.liveBehind(); !ok {
		t.Fatal("not playing")
	}
	rf.liveEnded = true
	rf.liveSpeedFPS(false)
	if rf.liveJump {
		t.Fatal("jump kept after the stream ended")
	}
}

// Pause holds the frame while the stream goes on arriving; pressing it
// again plays on from that frame; live and forward unpause; a rewind while
// paused stays paused; letting go of the window unpauses.
func TestLivePauseInSelectedWindow(t *testing.T) {
	b, rf := liveTestStream(t, 3000)
	rf.liveStarted, rf.liveFrame = true, 1
	ls, f := newFakeSeek(t)
	sel := liveSeekInput{window: true, windowFocused: true, valid: true, focused: true, round: 1, match: 1, now: time.Unix(2000, 0)}
	play(ls, rf, 300, sel)
	pause := sel
	pause.pausePress = true
	ls.step(rf, pause)
	if !ls.userPaused || !sys.paused || !rf.liveRewound {
		t.Fatalf("pause: paused %v sys %v rewound %v", ls.userPaused, sys.paused, rf.liveRewound)
	}
	at := rf.liveFrame
	saved := f.saved
	// Longer than catching up waits for (liveReplayCatchUpStart), with the
	// speed asked every pass as System.update does.
	next, edge := int32(3000), b.BufferedThrough()
	if got := playPaced(ls, rf, b, &next, 700, sel); got > 63 {
		t.Fatalf("a paused viewer catches up by itself: %d fps", got)
	}
	if rf.liveFrame != at || !sys.paused || f.saved != saved {
		t.Fatalf("paused: frame %d (was %d) sys.paused %v saves %d (were %d)", rf.liveFrame, at, sys.paused, f.saved, saved)
	}
	if b.BufferedThrough() < edge+690 {
		t.Fatal("the stream stopped arriving while paused")
	}
	// Unpause: on from the same frame.
	ls.step(rf, pause)
	if ls.userPaused || sys.paused {
		t.Fatal("pause again did not unpause")
	}
	play(ls, rf, 10, sel)
	if rf.liveFrame != at+10 {
		t.Fatalf("played on from %d, want %d", rf.liveFrame-10, at)
	}
	// A rewind while paused stays paused, on the frame it went back to.
	ls.step(rf, pause)
	back := sel
	back.back = true
	ls.step(rf, back)
	rewound := rf.liveFrame
	if rewound >= at || !sys.paused {
		t.Fatalf("rewind while paused: frame %d (from %d) paused %v", rewound, at+10, sys.paused)
	}
	play(ls, rf, 30, sel)
	if !sys.paused || !ls.userPaused || rf.liveFrame != rewound {
		t.Fatalf("after the rewind's release: paused %v frame %d (want %d)", sys.paused, rf.liveFrame, rewound)
	}
	// Live while paused: unpauses and jumps.
	live := sel
	live.livePress = true
	ls.step(rf, live)
	if ls.userPaused || sys.paused || !rf.liveJump {
		t.Fatalf("live while paused: paused %v sys %v jump %v", ls.userPaused, sys.paused, rf.liveJump)
	}
	rf.liveJump = false
	// Forward held while paused unpauses.
	ls.step(rf, pause)
	fwd := sel
	fwd.forward = true
	ls.step(rf, fwd)
	if ls.userPaused || sys.paused {
		t.Fatal("forward did not unpause")
	}
	// Pausing during a rewind hold: the release keeps it paused.
	ls.step(rf, back)
	if !sys.paused || !ls.paused {
		t.Fatal("not held")
	}
	backPause := back
	backPause.pausePress = true
	ls.step(rf, backPause)
	play(ls, rf, 5, sel)
	if !sys.paused || !ls.userPaused {
		t.Fatal("the hold's release unpaused a pause")
	}
	// Letting go of the window unpauses, where it is.
	at = rf.liveFrame
	left := liveSeekInput{window: true, valid: true, round: 1, match: 1, now: time.Unix(2100, 0)}
	play(ls, rf, 1, left)
	if ls.userPaused || sys.paused || rf.liveFrame != at+1 {
		t.Fatalf("after leaving: paused %v sys %v frame %d (was %d)", ls.userPaused, sys.paused, rf.liveFrame, at)
	}
	// So does the stream ending (reset).
	ls.step(rf, pause)
	ls.reset(true)
	if ls.userPaused || sys.paused {
		t.Fatal("reset kept the pause")
	}
}

// playPaced is play as System.update runs it: the speed (liveSpeedFPS) is
// asked on every pass, paused or not, while the stream goes on arriving (a
// 30-frame chunk every 30 passes from *next). It returns the fastest speed
// asked for.
func playPaced(ls *liveSeekState, rf *ReplayFile, b *NakamaReplayBuffer, next *int32, frames int, in liveSeekInput) int {
	fastest := 0
	for i := 0; i < frames; i++ {
		if fps := rf.liveSpeedFPS(false); fps > fastest {
			fastest = fps
		}
		play(ls, rf, 1, in)
		in.now = in.now.Add(time.Second / 60)
		if i%30 == 0 {
			_ = b.ApplyChunk(testChunk("s", *next, 30))
			*next += 30
		}
	}
	return fastest
}

// Paused at the cushion, where a viewer watching live plays, the viewer
// keeps its place however long the pause, and the stream arrives
// meanwhile: it neither counts as back at the cushion while held there
// (which would let it catch up by itself) nor catches up once unpaused.
// Live then takes it back down to the cushion.
func TestLivePauseAtCushionKeepsPlace(t *testing.T) {
	for _, passes := range []int{120, 900} {
		b, rf := liveTestStream(t, 3000)
		ls, _ := newFakeSeek(t)
		target := rf.liveTarget()
		rf.liveStarted, rf.liveFrame = true, b.BufferedThrough()-target
		sel := liveSeekInput{window: true, windowFocused: true, valid: true, focused: true, round: 1, match: 1, now: time.Unix(2000, 0)}
		next := int32(3000)
		if fps := playPaced(ls, rf, b, &next, 30, sel); fps > 63 {
			t.Fatalf("watching live at %d fps", fps)
		}
		pause := sel
		pause.pausePress = true
		ls.step(rf, pause)
		at := rf.liveFrame
		if fps := playPaced(ls, rf, b, &next, passes, sel); fps > replayStreamFPS {
			t.Errorf("%d passes paused: asked for %d fps", passes, fps)
		}
		behind, _ := rf.liveBehind()
		if rf.liveFrame != at || !rf.liveRewound || rf.liveCatchUp || behind < target+int32(passes)-30 {
			t.Fatalf("%d passes paused: frame %d (was %d) rewound %v catch-up %v behind %d",
				passes, rf.liveFrame, at, rf.liveRewound, rf.liveCatchUp, behind)
		}
		ls.step(rf, pause)
		if sys.paused {
			t.Fatal("not unpaused")
		}
		if fps := playPaced(ls, rf, b, &next, 300, sel); fps > 63 {
			t.Errorf("unpaused after %d passes: plays on at up to %d fps", passes, fps)
		}
		if rf.liveCatchUp || !rf.liveRewound {
			t.Errorf("unpaused after %d passes: catch-up %v rewound %v", passes, rf.liveCatchUp, rf.liveRewound)
		}
		// Live: fast down to the cushion.
		live := sel
		live.livePress = true
		ls.step(rf, live)
		if !rf.liveJump || rf.liveSpeedFPS(false) != replayStreamFPS*liveFastForwardRate {
			t.Fatalf("live after the pause: jump %v", rf.liveJump)
		}
	}
}

// A rewind held at the cushion (one that found nothing to go back to holds
// the fight too) does not make the viewer catch up either.
func TestLiveRewindHoldAtCushionKeepsPlace(t *testing.T) {
	b, rf := liveTestStream(t, 3000)
	ls, _ := newFakeSeek(t)
	target := rf.liveTarget()
	rf.liveStarted, rf.liveFrame = true, b.BufferedThrough()-target
	sel := liveSeekInput{window: true, windowFocused: true, valid: true, focused: true, round: 1, match: 1, now: time.Unix(2000, 0)}
	next := int32(3000)
	playPaced(ls, rf, b, &next, 120, sel)
	back := sel
	back.back = true
	if fps := playPaced(ls, rf, b, &next, 700, back); fps > replayStreamFPS {
		t.Errorf("rewind held: asked for %d fps", fps)
	}
	if !sys.paused || rf.liveCatchUp || !rf.liveRewound {
		t.Fatalf("rewind held: paused %v catch-up %v rewound %v", sys.paused, rf.liveCatchUp, rf.liveRewound)
	}
	if fps := playPaced(ls, rf, b, &next, 120, sel); fps > 63 {
		t.Errorf("after the hold: %d fps", fps)
	}
}

// A press is the pass a button goes down on.
func TestLiveSeekPresses(t *testing.T) {
	var ls liveSeekState
	if l, p := ls.presses(liveButtons{live: true}); !l || p {
		t.Fatalf("live down: %v %v", l, p)
	}
	if l, _ := ls.presses(liveButtons{live: true}); l {
		t.Fatal("live held pressed again")
	}
	if l, p := ls.presses(liveButtons{pause: true}); l || !p {
		t.Fatalf("pause down: %v %v", l, p)
	}
	ls.presses(liveButtons{})
	if _, p := ls.presses(liveButtons{pause: true}); !p {
		t.Fatal("pause after a release not pressed")
	}
}

// HDBZ's mapping (rewind x, forward y, live z, pause m): each control reads
// its button, a kick is none of them, and the button that selected the
// window counts only once it is let go.
func TestWatchFocusHDBZButtons(t *testing.T) {
	const keyX, keyY, keyZ, keyM, keyA, keyL = Key(1001), Key(1002), Key(1003), Key(1004), Key(1005), Key(1006)
	_, rf := liveTestStream(t, 600)
	rf.liveStarted = true
	oldKeys, oldState, oldJoy := sys.keyConfig, sys.keyState, sys.joystickConfig
	oldRF, oldActive, oldRunning := sys.replayFile, sys.watchWindow.active, sys.gameRunning
	withWatchFocus(t)
	t.Cleanup(func() {
		sys.keyConfig, sys.keyState, sys.joystickConfig = oldKeys, oldState, oldJoy
		sys.replayFile, sys.watchWindow.active, sys.gameRunning = oldRF, oldActive, oldRunning
	})
	sys.replayFile, sys.watchWindow.active, sys.gameRunning = rf, true, true
	sys.keyConfig = []KeyConfig{{Joy: -1, dL: int(keyL), bA: int(keyA), bX: int(keyX), bY: int(keyY), bZ: int(keyZ), bM: int(keyM)}}
	sys.joystickConfig = nil
	hold := func(keys ...Key) liveButtons {
		sys.keyState = map[Key]bool{}
		for _, k := range keys {
			sys.keyState[k] = true
		}
		return liveSeekKeys(&sys)
	}
	// Selected with Start (m) held, as HDBZ's confirm.
	hold(keyM)
	if !sys.setWatchFocus(true, []string{"x"}, []string{"y"}, []string{"z"}, []string{"m"}) {
		t.Fatal("not selected")
	}
	if b := hold(keyM); b.pause {
		t.Fatal("the confirm's Start paused")
	}
	if b := hold(keyM, keyX); !b.back || b.pause {
		t.Fatalf("x with the confirm still held: %+v", b)
	}
	hold()
	if b := hold(keyM); !b.pause {
		t.Fatal("Start after its release does not pause")
	}
	want := map[Key]liveButtons{
		keyX: {back: true}, keyY: {forward: true}, keyZ: {live: true}, keyM: {pause: true},
		keyA: {}, keyL: {},
	}
	for k, w := range want {
		if b := hold(k); b != w {
			t.Errorf("key %d: %+v, want %+v", k, b, w)
		}
	}
	// Selecting again while selected keeps the guard as it is.
	hold(keyX)
	sys.setWatchFocus(true, []string{"x"}, []string{"y"}, []string{"z"}, []string{"m"})
	if b := hold(keyX); !b.back {
		t.Fatal("reselecting guarded a button")
	}
	// The defaults: live U, pause s.
	w := &sys.watchWindow
	sys.setWatchFocus(true, nil, nil, nil, nil)
	if len(w.focusLive) != 1 || w.focusLive[0] != 0 || len(w.focusPause) != 1 || w.focusPause[0] != 10 {
		t.Fatalf("default live %v pause %v", w.focusLive, w.focusPause)
	}
}

// The hint's state: rewind while a rewind holds, paused, live while going
// back to live.
func TestWatchSeekStatePausedAndLive(t *testing.T) {
	_, rf := liveTestStream(t, 600)
	rf.liveStarted = true
	back, forward := false, false
	withLiveSystem(t, rf, true, &back, &forward)
	withWatchFocus(t)
	oldSeek := liveSeek
	t.Cleanup(func() { liveSeek = oldSeek })
	liveSeek = liveSeekState{file: rf}
	sys.setWatchFocus(true, nil, nil, nil, nil)
	if got := sys.watchSeekState(); got != "" {
		t.Fatalf("idle: %q", got)
	}
	liveSeek.userPaused = true
	if got := sys.watchSeekState(); got != "paused" {
		t.Fatalf("paused: %q", got)
	}
	liveSeek.held = 1
	if got := sys.watchSeekState(); got != "rewind" {
		t.Fatalf("rewinding while paused: %q", got)
	}
	liveSeek.missed = true
	if got := sys.watchSeekState(); got != "paused" {
		t.Fatalf("a missed rewind while paused: %q", got)
	}
	liveSeek = liveSeekState{file: rf}
	rf.liveJump, rf.liveFastForward = true, true
	if got := sys.watchSeekState(); got != "live" {
		t.Fatalf("going back to live: %q", got)
	}
	rf.liveJump = false
	if got := sys.watchSeekState(); got != "forward" {
		t.Fatalf("fast-forwarding: %q", got)
	}
}
