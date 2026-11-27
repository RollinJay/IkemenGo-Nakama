package main

import (
	"log"
	"time"
)

// Rewinding a live stream: a viewer watching full screen (not the lobby's
// watch window) holds back (L) to go back over what it has already watched,
// and plays forward again from there when it lets go. Holding forward (R) or
// an attack button fast-forwards (liveSpeedFPS), never closer to the newest
// frame received than the cushion target, so a viewer that rewound can play
// back up to the live edge's cushion but not into it.
//
// A live stream only carries inputs: the game state at an earlier frame is
// not in it. So, while the viewer watches full screen, the fight's state is
// saved every liveRewindInterval frames (the engine's rollback save states,
// as Replay++ does for replay files), up to liveRewindHistory of them, with
// the stream frame each was saved at. A rewind loads the newest saved state
// at least liveRewindStep frames back and moves the stream's cursor
// (liveFrame) back to its frame; the inputs from there are all still in the
// stream's buffer. The fight then plays forward from there with the same
// inputs, which gives the same fight (the players' match is deterministic).
//
// Limits: a rewind stays inside the round it is in (states saved in an
// earlier round are dropped when a round starts, as Replay++ does: a round's
// start reloads more than a save state restores), reaches at most
// liveRewindHistory*liveRewindInterval frames back (30 s) and never past
// the first state saved after the viewer started watching full screen.
// While back is held the fight holds still on the frame it went back to.
// A viewer that rewound does not catch up by itself (liveRewound): it keeps
// its place, plays a little faster than 60 Hz as any spectator well behind
// does (livePaceFPS), and can fast-forward back up to the cushion.
const (
	liveRewindInterval = 20
	liveRewindHistory  = 90
	// Frames each rewind step goes back; the first comes when back is
	// pressed, then one every liveRewindRepeat frames once it has been held
	// for liveRewindHoldDelay frames (wall clock).
	liveRewindStep      = 120
	liveRewindRepeat    = 8
	liveRewindHoldDelay = 12
)

type liveSnapshot struct {
	state *GameState
	id    int
	// The stream frame the next update reads (liveFrame), and the frame
	// already read for the next tick (ibit, iaxes).
	frame int32
	bits  [REPLAY_NUM_INPUTS]InputBits
	axes  [REPLAY_NUM_INPUTS][6]int8
	round int32
	match int32
}

type liveSeekState struct {
	file    *ReplayFile
	buffer  *NakamaReplayBuffer
	history []*liveSnapshot
	nextID  int
	// The pool id of the last load: its objects are the game's until the
	// next load replaces them.
	lastLoadID int
	// Back held (passes), when it was pressed and last repeated.
	held       int
	pressedAt  time.Time
	repeatedAt time.Time
	// The rewind hold paused the fight (sys.paused), and lets it go.
	paused bool

	// The engine's save states; tests replace them.
	save     func(id int) *GameState
	load     func(gs *GameState, loadID int)
	freeSave func(id int)
	freeLoad func(id int)
}

// Save state ids of their own, apart from rollback's slots and Replay++'s.
var liveSeek = liveSeekState{nextID: 1 << 24}

func (ls *liveSeekState) saveState(id int) *GameState {
	if ls.save != nil {
		return ls.save(id)
	}
	old := sys.savePool.curStateID
	sys.savePool.curStateID = id
	gs := NewGameState()
	gs.SaveState(id)
	sys.savePool.curStateID = old
	return gs
}

func (ls *liveSeekState) loadState(gs *GameState, loadID int) {
	if ls.load != nil {
		ls.load(gs, loadID)
		return
	}
	old := sys.loadPool.curStateID
	sys.loadPool.curStateID = loadID
	gs.LoadState(loadID)
	sys.loadPool.curStateID = old
}

func (ls *liveSeekState) freeSaveState(id int) {
	if ls.freeSave != nil {
		ls.freeSave(id)
		return
	}
	sys.savePool.Free(id)
}

func (ls *liveSeekState) freeLoadState(id int) {
	if ls.freeLoad != nil {
		ls.freeLoad(id)
		return
	}
	sys.loadPool.Free(id)
}

// forgetLoadState drops the pool's record of a load's objects without
// reusing them.
func (ls *liveSeekState) forgetLoadState(id int) {
	if ls.freeLoad != nil {
		return
	}
	delete(sys.loadPool.poolObjs, id)
}

// clearHistory drops the saved states.
func (ls *liveSeekState) clearHistory() {
	for _, snap := range ls.history {
		ls.freeSaveState(snap.id)
		snap.state = nil
	}
	ls.history = nil
}

// releaseHold lets go of the rewind hold: the fight plays on.
func (ls *liveSeekState) releaseHold() {
	if ls.paused {
		sys.paused = false
		ls.paused = false
	}
	ls.held = 0
	ls.pressedAt, ls.repeatedAt = time.Time{}, time.Time{}
}

// reset forgets the stream: another stream (a Turns match's next one) or,
// with newMatch, another match. The objects the last load gave the game are
// left to it (and the garbage collector), not handed back to the pool: only
// a later load in the same fight replaces them all.
func (ls *liveSeekState) reset(newMatch bool) {
	ls.releaseHold()
	ls.clearHistory()
	if ls.lastLoadID != 0 {
		ls.forgetLoadState(ls.lastLoadID)
		ls.lastLoadID = 0
	}
	if newMatch {
		ls.file = nil
	}
	ls.buffer = nil
}

// record saves the fight's state at rf's frame, every liveRewindInterval
// frames, in round of match.
func (ls *liveSeekState) record(rf *ReplayFile, round, match int32) {
	if n := len(ls.history); n > 0 {
		last := ls.history[n-1]
		if last.round != round || last.match != match {
			ls.clearHistory()
		} else if rf.liveFrame <= last.frame || rf.liveFrame-last.frame < liveRewindInterval {
			return
		}
	}
	ls.nextID++
	id := ls.nextID
	gs := ls.saveState(id)
	if gs == nil {
		return
	}
	ls.history = append(ls.history, &liveSnapshot{state: gs, id: id, frame: rf.liveFrame,
		bits: rf.ibit, axes: rf.iaxes, round: round, match: match})
	for len(ls.history) > liveRewindHistory {
		ls.freeSaveState(ls.history[0].id)
		ls.history[0].state = nil
		ls.history = ls.history[1:]
	}
}

// liveRewindPick is the saved state a rewind of step frames from frame
// lands on: the newest saved at or before frame-step, or the oldest when the
// history does not reach that far back. -1: none was saved before frame.
func liveRewindPick(history []*liveSnapshot, frame, step int32) int {
	if len(history) == 0 || history[0].frame >= frame {
		return -1
	}
	pick := 0
	for i, snap := range history {
		if snap.frame > frame-step {
			break
		}
		pick = i
	}
	return pick
}

// rewind moves rf back step frames (liveRewindPick) in round of match. It
// reports whether it did.
func (ls *liveSeekState) rewind(rf *ReplayFile, step int32, round, match int32) bool {
	if n := len(ls.history); n > 0 && (ls.history[n-1].round != round || ls.history[n-1].match != match) {
		ls.clearHistory()
	}
	i := liveRewindPick(ls.history, rf.liveFrame, step)
	if i < 0 {
		return false
	}
	snap := ls.history[i]
	// The frames from there on are all still buffered (the buffer keeps the
	// whole stream); check the one the restored tick reads next.
	if _, ok := rf.liveBuffer.Frame(snap.frame); !ok {
		return false
	}
	ls.nextID++
	loadID := ls.nextID
	// A save state carries the pause and Esc flags of when it was saved:
	// the viewer's are the ones that hold.
	paused, esc := sys.paused, sys.esc
	ls.loadState(snap.state, loadID)
	sys.paused, sys.esc = paused, esc
	if ls.lastLoadID != 0 && ls.lastLoadID != loadID {
		ls.freeLoadState(ls.lastLoadID)
	}
	ls.lastLoadID = loadID
	from := rf.liveFrame
	rf.liveFrame = snap.frame
	rf.ibit, rf.iaxes = snap.bits, snap.axes
	rf.liveRewound = true
	rf.liveCatchUp = false
	// What a paused pass holds (holdPausedState) is the state rewound to now.
	pausedState = nil
	// States saved after it are of a future the viewer plays again.
	for len(ls.history) > i+1 {
		last := len(ls.history) - 1
		ls.freeSaveState(ls.history[last].id)
		ls.history[last].state = nil
		ls.history = ls.history[:last]
	}
	log.Printf("Live replay rewound from frame %d to %d (%d saved states left)", from, rf.liveFrame, len(ls.history))
	return true
}

// liveSeekInput is the state of the viewer's controls step reads.
type liveSeekInput struct {
	// Watching full screen (not in the lobby's watch window).
	fullScreen bool
	// And in the middle of a fight that can be rewound, with no menu open.
	focused bool
	// Back is held (and forward is not).
	back bool
	// The fight runs this pass (not paused by anything else).
	running bool
	round   int32
	match   int32
	now     time.Time
}

// step runs once per pass of the runMatch loop, where a saved state can be
// loaded: it rewinds while back is held and otherwise saves the state the
// next rewind can go back to.
func (ls *liveSeekState) step(rf *ReplayFile, in liveSeekInput) {
	if !rf.isLiveStream() {
		if ls.file != nil {
			ls.reset(true)
		}
		return
	}
	if ls.file != rf {
		ls.reset(true)
		ls.file = rf
	}
	if ls.buffer != rf.liveBuffer {
		ls.reset(false)
		ls.buffer = rf.liveBuffer
	}
	if !in.focused || !rf.liveStarted || rf.liveEnded {
		ls.releaseHold()
		if !in.fullScreen {
			// The watch window has no controls and saves nothing.
			ls.clearHistory()
		}
		return
	}
	if !in.back {
		if ls.held > 0 {
			ls.releaseHold()
			in.running = !sys.paused
		}
		if in.running {
			ls.record(rf, in.round, in.match)
		}
		return
	}
	ls.held++
	if ls.held == 1 {
		ls.pressedAt, ls.repeatedAt = in.now, time.Time{}
		if !sys.paused {
			sys.paused = true
			ls.paused = true
		}
		ls.rewind(rf, liveRewindStep, in.round, in.match)
		return
	}
	if replayHeldRepeat(ls.pressedAt, ls.repeatedAt, in.now, liveRewindHoldDelay, liveRewindRepeat) &&
		ls.rewind(rf, liveRewindStep, in.round, in.match) {
		ls.repeatedAt = in.now
	}
}

// liveControlsFocused reports whether the viewer of a live stream can
// fast-forward and rewind it: watching full screen, not in the lobby's
// watch window (whose buttons are the lobby's menus and chat), nor in a
// menu.
func (s *System) liveControlsFocused() bool {
	return s.replayFile.isLiveStream() && !s.watchWindow.active && s.gameRunning && !s.motif.me.active
}

// liveSeekKeys reads the viewer's back and fast-forward controls on every
// local keyboard and controller: back is L; fast-forward is R or an attack
// button (as for a replay file). Tests replace it.
var liveSeekKeys = func(s *System) (back, forward bool) {
	read := func(b [14]bool) {
		back = back || b[2]
		forward = forward || b[3] || b[4] || b[5] || b[6] || b[7] || b[8] || b[9]
	}
	for _, kc := range s.keyConfig {
		read(GetKeyboardState(kc))
	}
	for _, kc := range s.joystickConfig {
		read(GetJoystickState(kc))
	}
	return back, forward
}

// liveFastForwardHeld reports whether the viewer fast-forwards a live
// stream this frame (liveSpeedFPS caps it at the cushion).
func (s *System) liveFastForwardHeld() bool {
	if !s.liveControlsFocused() {
		return false
	}
	back, forward := liveSeekKeys(s)
	return forward && !back
}

// liveSeekStep is liveSeekState.step for the running match.
func (s *System) liveSeekStep() {
	rf := s.replayFile
	if !rf.isLiveStream() && liveSeek.file == nil {
		return
	}
	in := liveSeekInput{now: time.Now(), round: s.roundNo, match: s.matchNo}
	in.fullScreen = !s.watchWindow.active
	in.focused = s.liveControlsFocused() && s.liveSeekValid()
	if in.focused {
		back, forward := liveSeekKeys(s)
		in.back = back && !forward
		in.running = !s.paused
	}
	liveSeek.step(rf, in)
}

// liveSeekValid reports whether the fight is in a state a rewind can go
// back in: inside a round of a running match, with no screen over it.
func (s *System) liveSeekValid() bool {
	rf := s.replayFile
	return rf != nil && rf.liveStarted && !rf.liveEnded && !rf.liveRebuffering &&
		s.gameRunning && !s.postMatchFlg && !s.fightLoopEnd && !s.endMatch && !s.matchOver() &&
		s.stage != nil && s.rollback.session == nil && s.netConnection == nil &&
		!s.motif.vi.active && !s.motif.wi.active && !s.motif.co.active &&
		!s.storyboard.active && !s.motif.di.active && !s.motif.ch.active
}
