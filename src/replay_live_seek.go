package main

import (
	"log"
	"time"
)

// Rewinding a live stream: a viewer watching full screen, or in the lobby's
// watch window once it selected the window (setWatchFocus: its cursor moved
// onto the window and confirmed), holds back (L; in the window,
// room.watch.focus.rewind.key) to go back over what it has already watched,
// and plays forward again from there when it lets go. Holding forward (R or
// an attack button; in the window, room.watch.focus.forward.key, R by
// default, as its attack buttons are the room's) fast-forwards
// (liveSpeedFPS), never closer to the newest frame received than the
// cushion target, so a viewer that rewound can play back up to the live
// edge's cushion but not into it.
//
// A live stream only carries inputs: the game state at an earlier frame is
// not in it. So, while the viewer has the controls (full screen, or the
// window selected), the fight's state is saved every liveRewindInterval
// frames (liveRewindIntervalFF while fast-forwarding; the engine's rollback
// save states, as Replay++ does for replay files), up to liveRewindHistory
// of them and liveRewindHistory*liveRewindInterval frames, with the stream
// frame each was saved at. While the match plays in the lobby's watch window
// unselected, a state is saved every liveRewindIntervalWindow frames (once a
// second: each save clones the whole fight, which Android and Fire TV pay
// for; and not while it catches up from further back than a rewind
// reaches), so a viewer that has just selected the window can go back to
// what it saw before it did. They are dropped when the stream closes or its
// match ends (liveSeekRelease); letting go of the window keeps them. A
// rewind keeps the viewer's own input and flags (liveViewerVars). A rewind
// loads the newest saved state at least liveRewindStep frames back and
// moves the stream's cursor (liveFrame) back to its frame; the inputs from there are
// all still in the stream's buffer. The fight then plays forward from there
// with the same inputs, which gives the same fight (the players' match is
// deterministic).
//
// Limits: a rewind stays inside the round it is in (states saved in an
// earlier round are dropped when a round starts, as Replay++ does: a round's
// start reloads more than a save state restores), reaches at most
// liveRewindHistory*liveRewindInterval frames back (30 s) and never past
// the first state saved in the round after the viewer started watching
// (in an unselected window states are a second apart, so the first second
// can be out of reach).
// While back is held the fight holds still on the frame it went back to; a
// press with nothing to go back to does not stop it.
// A viewer that rewound does not catch up by itself (liveRewound): it keeps
// its place, plays a little faster than 60 Hz as any spectator well behind
// does (livePaceFPS), and can fast-forward back up to the cushion.
//
// The selected watch window has two more controls, pressed rather than held
// (room.watch.focus.live.key and pause.key):
//   - Live (goLive) plays fast (liveSpeedFPS, as fast-forward) until the
//     viewer is exactly at the cushion target, never past it; at the cushion
//     already (within liveJumpMargin of the target), it does nothing.
//   - Pause (pause, resume) toggles the viewer's playback: the fight holds
//     its frame (sys.paused) while the stream goes on arriving, and plays on
//     from that frame when pause is pressed again. A paused viewer does not
//     catch up by itself afterwards (liveRewound). Live, and holding
//     forward, also unpause; a rewind while paused stays paused, on the
//     frame it went back to. Letting go of the window, or the stream or
//     match ending, unpauses too.
const (
	liveRewindInterval = 20
	// While fast-forwarding, a state every this many frames: the same
	// saves a second as at 60 Hz, not four times as many (each clones the
	// whole fight, stage included).
	liveRewindIntervalFF = 60
	// While the match plays in the watch window unselected, a state every
	// this many frames (once a second).
	liveRewindIntervalWindow = 60
	liveRewindHistory        = 90
	// Frames each rewind step goes back; the first comes when back is
	// pressed, then one every liveRewindRepeat frames once it has been held
	// for liveRewindHoldDelay frames (wall clock).
	liveRewindStep      = 120
	liveRewindRepeat    = 8
	liveRewindHoldDelay = 12
	// Live does nothing this close to the cushion target (goLive): a
	// viewer watching live is up to two chunks past it (livePaceFPS plays
	// at 60 Hz there, and liveSpeedFPS counts it as back at the cushion).
	liveJumpMargin = liveFastForwardResume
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
	// The press found nothing to go back to: the rest of the hold does
	// nothing (the fight runs on).
	missed bool
	// The viewer paused its playback (pause.key in the selected window;
	// sys.paused while it lasts).
	userPaused bool
	// The live and pause buttons were held on the last pass (a press is
	// the pass they go down on).
	liveHeld, pauseHeld bool
	// What the saves cost, logged every liveRewindHistory saves (to measure
	// on slow devices).
	saves    int
	saveTime time.Duration
	saveMax  time.Duration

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

// releaseHold lets go of the rewind hold: the fight plays on, unless the
// viewer paused it.
func (ls *liveSeekState) releaseHold() {
	if ls.paused {
		if !ls.userPaused {
			sys.paused = false
		}
		ls.paused = false
	}
	ls.held = 0
	ls.missed = false
	ls.pressedAt, ls.repeatedAt = time.Time{}, time.Time{}
}

// pause holds the viewer's playback on its frame (pause.key). The stream
// goes on arriving meanwhile; once it plays on, the viewer keeps its place
// (liveRewound) as after a rewind.
func (ls *liveSeekState) pause(rf *ReplayFile) {
	if ls.userPaused {
		return
	}
	ls.userPaused = true
	sys.paused = true
	rf.liveRewound = true
	rf.liveJump = false
	log.Printf("Live replay paused at frame %d", rf.liveFrame)
}

// resume plays the viewer's paused playback on from its frame (unless a
// rewind hold still holds it).
func (ls *liveSeekState) resume() {
	if !ls.userPaused {
		return
	}
	ls.userPaused = false
	if !ls.paused {
		sys.paused = false
	}
	if ls.file != nil {
		log.Printf("Live replay resumed at frame %d", ls.file.liveFrame)
	}
}

// goLive (live.key) plays rf fast down to its cushion target (liveJump,
// liveSpeedFPS), unpausing it first. At the cushion already (no more than
// liveJumpMargin past the target, where a viewer watching live plays: the
// frames arrive in chunks), it does nothing. It reports whether a jump
// started.
func (ls *liveSeekState) goLive(rf *ReplayFile) bool {
	ls.resume()
	behind, ok := rf.liveBehind()
	target := rf.liveTarget()
	if !ok || behind <= target+liveJumpMargin {
		return false
	}
	rf.liveJump = true
	return true
}

// reset forgets the stream: another stream (a Turns match's next one) or,
// with newMatch, another match. The objects the last load gave the game are
// left to it (and the garbage collector), not handed back to the pool: only
// a later load in the same fight replaces them all.
func (ls *liveSeekState) reset(newMatch bool) {
	ls.resume()
	ls.releaseHold()
	ls.liveHeld, ls.pauseHeld = false, false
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

// record saves the fight's state at rf's frame, every interval frames, in
// round of match.
func (ls *liveSeekState) record(rf *ReplayFile, round, match, interval int32) {
	if n := len(ls.history); n > 0 {
		last := ls.history[n-1]
		if last.round != round || last.match != match {
			ls.clearHistory()
		} else if rf.liveFrame <= last.frame || rf.liveFrame-last.frame < interval {
			return
		}
	}
	ls.nextID++
	id := ls.nextID
	start := time.Now()
	gs := ls.saveState(id)
	if gs == nil {
		return
	}
	ls.noteSave(time.Since(start))
	ls.history = append(ls.history, &liveSnapshot{state: gs, id: id, frame: rf.liveFrame,
		bits: rf.ibit, axes: rf.iaxes, round: round, match: match})
	for len(ls.history) > liveRewindHistory ||
		rf.liveFrame-ls.history[0].frame > liveRewindHistory*liveRewindInterval {
		ls.freeSaveState(ls.history[0].id)
		ls.history[0].state = nil
		ls.history = ls.history[1:]
	}
}

// interval is how many frames apart record saves states.
func (ls *liveSeekState) interval(rf *ReplayFile) int32 {
	if rf.liveFastForward {
		return liveRewindIntervalFF
	}
	return liveRewindInterval
}

// noteSave adds a save that took d to the cost logged every
// liveRewindHistory saves.
func (ls *liveSeekState) noteSave(d time.Duration) {
	ls.saves++
	ls.saveTime += d
	if d > ls.saveMax {
		ls.saveMax = d
	}
	if ls.saves >= liveRewindHistory {
		log.Printf("Live replay rewind: %d states saved, %.2f ms each on average, %.2f ms at most",
			ls.saves, float64(ls.saveTime.Microseconds())/1000/float64(ls.saves), float64(ls.saveMax.Microseconds())/1000)
		ls.saves, ls.saveTime, ls.saveMax = 0, 0, 0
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
	// A save state carries the viewer's side of the system too (the pause
	// and Esc flags, the keys and UI input of when it was saved): the
	// viewer's own are the ones that hold.
	viewer := saveLiveViewerVars()
	ls.loadState(snap.state, loadID)
	viewer.restore()
	if ls.lastLoadID != 0 && ls.lastLoadID != loadID {
		ls.freeLoadState(ls.lastLoadID)
	}
	ls.lastLoadID = loadID
	from := rf.liveFrame
	rf.liveFrame = snap.frame
	rf.ibit, rf.iaxes = snap.bits, snap.axes
	rf.liveRewound = true
	rf.liveCatchUp = false
	rf.liveJump = false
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

// liveViewerVars are the parts of SystemStateVars that are the viewer's,
// not the fight's: a rewind (GameState.LoadState copies them all) keeps
// them as they are, so a key pressed seconds ago is not pressed again for
// the Lua overlay, nor an exit or quit undone.
type liveViewerVars struct {
	paused, esc, gameEnd, frameStepFlag bool
	keyInput                            Key
	keyString                           string
	keyInputFresh, keyInputReleased     bool
	textEntry                           textEntry
	lastInputController                 int
	uiLastInputToken                    string
	uiConsumeInputFrame                 int32
	uiRepeatToken                       string
	uiRepeatController                  int
	uiRepeatFrame                       int32
	uiFrameCounter                      int32
}

func saveLiveViewerVars() liveViewerVars {
	v := &sys.SystemStateVars
	return liveViewerVars{
		paused: v.paused, esc: v.esc, gameEnd: v.gameEnd, frameStepFlag: v.frameStepFlag,
		keyInput: v.keyInput, keyString: v.keyString,
		keyInputFresh: v.keyInputFresh, keyInputReleased: v.keyInputReleased,
		textEntry: v.textEntry, lastInputController: v.lastInputController,
		uiLastInputToken: v.uiLastInputToken, uiConsumeInputFrame: v.uiConsumeInputFrame,
		uiRepeatToken: v.uiRepeatToken, uiRepeatController: v.uiRepeatController,
		uiRepeatFrame: v.uiRepeatFrame, uiFrameCounter: v.uiFrameCounter,
	}
}

func (w liveViewerVars) restore() {
	v := &sys.SystemStateVars
	v.paused, v.esc, v.gameEnd, v.frameStepFlag = w.paused, w.esc, w.gameEnd, w.frameStepFlag
	v.keyInput, v.keyString = w.keyInput, w.keyString
	v.keyInputFresh, v.keyInputReleased = w.keyInputFresh, w.keyInputReleased
	v.textEntry, v.lastInputController = w.textEntry, w.lastInputController
	v.uiLastInputToken, v.uiConsumeInputFrame = w.uiLastInputToken, w.uiConsumeInputFrame
	v.uiRepeatToken, v.uiRepeatController = w.uiRepeatToken, w.uiRepeatController
	v.uiRepeatFrame, v.uiFrameCounter = w.uiRepeatFrame, w.uiFrameCounter
}

// liveSeekInput is the state of the viewer's controls step reads.
type liveSeekInput struct {
	// Watching full screen (not in the lobby's watch window).
	fullScreen bool
	// Watching in the lobby's watch window, selected or not.
	window bool
	// Watching in the lobby's watch window, which the viewer selected.
	windowFocused bool
	// The fight is in a state a rewind can go back in (liveSeekValid).
	valid bool
	// And in the middle of a fight that can be rewound, with no menu open.
	focused bool
	// Back is held (and forward is not), forward is held (and back is
	// not).
	back    bool
	forward bool
	// Live and pause went down this pass (the selected watch window's
	// presses).
	livePress  bool
	pausePress bool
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
		ls.resume()
		ls.releaseHold()
		if in.window && !in.windowFocused {
			// An unselected watch window has no controls; it saves a
			// state a second for when it is selected (not while it
			// catches up from further back than a rewind reaches: those
			// would be dropped before it got to the live edge).
			if in.valid && in.running && rf.liveStarted && !rf.liveEnded && !liveSeekFarBehind(rf) {
				ls.record(rf, in.round, in.match, liveRewindIntervalWindow)
			}
		} else if !in.fullScreen && !in.window {
			// Not watching.
			ls.clearHistory()
		}
		return
	}
	wasPaused := ls.userPaused
	switch {
	case in.pausePress && ls.userPaused:
		ls.resume()
	case in.pausePress:
		ls.pause(rf)
	case in.livePress:
		ls.goLive(rf)
	case in.forward && ls.userPaused:
		ls.resume()
	}
	if ls.userPaused != wasPaused {
		in.running = !sys.paused
	}
	if !in.back {
		if ls.held > 0 {
			ls.releaseHold()
			in.running = !sys.paused
		}
		if in.running {
			ls.record(rf, in.round, in.match, ls.interval(rf))
		}
		return
	}
	ls.held++
	if ls.held == 1 {
		ls.pressedAt, ls.repeatedAt = in.now, time.Time{}
		ls.missed = !ls.rewindAndHold(rf, in)
		return
	}
	if !ls.missed && replayHeldRepeat(ls.pressedAt, ls.repeatedAt, in.now, liveRewindHoldDelay, liveRewindRepeat) &&
		ls.rewindAndHold(rf, in) {
		ls.repeatedAt = in.now
	}
}

// liveSeekFarBehind reports whether rf catches up from further behind the
// newest frame than a rewind reaches back.
func liveSeekFarBehind(rf *ReplayFile) bool {
	behind, ok := rf.liveBehind()
	return ok && rf.liveCatchUp && behind > liveRewindHistory*liveRewindInterval
}

// rewindAndHold rewinds a step and, when it did, holds the fight still
// there while back stays held. A press with nothing to go back to (no state
// saved before this frame yet, or already at the oldest) leaves the fight
// running, for the whole hold (missed).
func (ls *liveSeekState) rewindAndHold(rf *ReplayFile, in liveSeekInput) bool {
	if !ls.rewind(rf, liveRewindStep, in.round, in.match) {
		return false
	}
	if !sys.paused {
		sys.paused = true
		ls.paused = true
	}
	return true
}

// liveControlsFocused reports whether the viewer of a live stream can
// fast-forward and rewind it: watching full screen, or in the lobby's watch
// window once the viewer selected it (otherwise its buttons are the lobby's
// menus and chat), and not in a menu.
func (s *System) liveControlsFocused() bool {
	return s.replayFile.isLiveStream() && s.gameRunning && !s.motif.me.active &&
		(!s.watchWindow.active || s.watchFocused())
}

// liveButtons are the viewer's live stream controls held this frame.
type liveButtons struct {
	back, forward, live, pause bool
}

// watchHeldButtons reports which buttons (GetKeyboardState indexes) are
// held on any local keyboard or controller. Tests replace it.
var watchHeldButtons = func(s *System) (held [14]bool) {
	read := func(b [14]bool) {
		for i, v := range b {
			held[i] = held[i] || v
		}
	}
	for _, kc := range s.keyConfig {
		read(GetKeyboardState(kc))
	}
	for _, kc := range s.joystickConfig {
		read(GetJoystickState(kc))
	}
	return held
}

// liveSeekKeys reads the viewer's controls on every local keyboard and
// controller: full screen, back is L and fast-forward is R or an attack
// button (as for a replay file), and there is no live or pause; in the
// selected watch window, the buttons the room gave (setWatchFocus: L, R, U
// and s by default), less those still held from selecting it
// (watchControlButtons). Tests replace it.
var liveSeekKeys = func(s *System) liveButtons {
	held := watchHeldButtons(s)
	on := func(idx []int) bool {
		for _, i := range idx {
			if i >= 0 && i < len(held) && held[i] {
				return true
			}
		}
		return false
	}
	if w := &s.watchWindow; w.active {
		held = w.controlButtons(held)
		return liveButtons{back: on(w.focusRewind), forward: on(w.focusForward),
			live: on(w.focusLive), pause: on(w.focusPause)}
	}
	return liveButtons{back: on([]int{2}), forward: on([]int{3, 4, 5, 6, 7, 8, 9})}
}

// liveFastForwardHeld reports whether the viewer fast-forwards a live
// stream this frame (liveSpeedFPS caps it at the cushion).
func (s *System) liveFastForwardHeld() bool {
	if !s.liveControlsFocused() {
		return false
	}
	b := liveSeekKeys(s)
	return b.forward && !b.back
}

// presses reports whether live and pause went down since the last pass
// (b: held this pass).
func (ls *liveSeekState) presses(b liveButtons) (live, pause bool) {
	live, pause = b.live && !ls.liveHeld, b.pause && !ls.pauseHeld
	ls.liveHeld, ls.pauseHeld = b.live, b.pause
	return live, pause
}

// liveSeekStep is liveSeekState.step for the running match.
func (s *System) liveSeekStep() {
	rf := s.replayFile
	if !rf.isLiveStream() && liveSeek.file == nil {
		return
	}
	in := liveSeekInput{now: time.Now(), round: s.roundNo, match: s.matchNo}
	in.fullScreen = !s.watchWindow.active
	in.window = s.watchWindow.active
	in.windowFocused = s.watchWindow.active && s.watchFocused()
	in.valid = s.liveSeekValid()
	controls := s.liveControlsFocused()
	in.focused = controls && in.valid
	// The buttons are read whenever the viewer has the controls, so that a
	// pass that cannot act (in.valid false for a moment) does not make a
	// button still held count as pressed again on the next.
	var b liveButtons
	if controls {
		b = liveSeekKeys(s)
	}
	livePress, pausePress := liveSeek.presses(b)
	if in.focused {
		in.back = b.back && !b.forward
		in.forward = b.forward && !b.back
		in.livePress, in.pausePress = livePress, pausePress
		in.running = !s.paused
	} else if in.window && in.valid {
		in.running = !s.paused
	}
	liveSeek.step(rf, in)
}

// liveSeekRelease drops what a live stream's rewind holds (the saved
// states, the stream it was for) once the stream closes or its match ends:
// nothing runs liveSeekStep in the lobby to do it.
func liveSeekRelease(rf *ReplayFile) {
	if liveSeek.file == nil && len(liveSeek.history) == 0 && !liveSeek.paused && !liveSeek.userPaused {
		return
	}
	if rf != nil && liveSeek.file != nil && liveSeek.file != rf {
		return
	}
	liveSeek.reset(true)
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
