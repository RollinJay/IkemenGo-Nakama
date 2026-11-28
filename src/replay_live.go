package main

import (
	"fmt"
	"log"
	"time"
)

// Live replays: watching a lobby match from its replay stream (see
// replay_stream.go). A spectator loads the same fight as the players (the
// stream header's MatchInfo names it) and plays it with the players'
// resolved inputs instead of local controllers:
//
//   - The stream starts at the match's first frame, so the screens before
//     the fight consume no frames; Synchronize, at the start of runMatch,
//     starts consuming them, and applies the rules the header carries
//     (round time, rounds to win) over the ones the screens set, and the
//     input slot each player read.
//   - A Turns match runs one runMatch, and one rollback session and stream,
//     per character change. Each later Synchronize during the same game moves
//     to the stream the players published next.
//   - The next frame is read once a frame is drawn (update) in which the
//     match ran on the current one: a paused replay keeps its place. A replay
//     runs by replay timing (System.replayTiming): pausing it does not change
//     how it runs.
//   - Frames that are late are waited for (the window stays responsive).
//     Frames arrive in chunks (replayStreamChunkFrames), so a spectator that
//     runs dry, and every stream's first frame, waits for a cushion
//     (liveReplayRebufferFrames) before it plays on: otherwise it would play
//     each chunk as it arrives and freeze until the next one.
//   - The spectator plays slightly faster or slower than 60 Hz to keep near
//     its cushion target behind the newest frame received (livePaceFPS),
//     and one far behind plays at 4x speed until it has caught up. The
//     target adapts to how the frames have been arriving (liveCushion,
//     replay_live_cushion.go), from liveReplayTargetFrames up to a few
//     seconds, and the rebuffer waits for a little less than it.
//   - Watching full screen (not the lobby's watch window), the viewer can
//     hold a button to fast-forward, never closer to the newest frame than
//     the target (liveSpeedFPS), and rewind over what it has played
//     (replay_live_seek.go).

const (
	// A spectator starts once this many frames are buffered (or the stream
	// has ended): a second of cushion against network jitter.
	liveReplayStartFrames = 60
	// A spectator that runs out of frames, and every stream's first frame
	// (Synchronize), waits until at least this many frames past the current
	// one are buffered (or the stream has ended) before it plays on
	// (liveCushionRebuffer: more while the target is raised).
	liveReplayRebufferFrames = 90
	// livePaceFPS steers the spectator towards at least this many frames
	// behind the newest frame received (the cushion target's floor): the
	// players' netTime does not run at exactly 60 Hz (time sync, round
	// starts), the spectator's does.
	liveReplayTargetFrames = 120
	// Late frames (the players' connection stalled) and a Turns match's next
	// stream are waited for this long, plus the stream's delay, before
	// watching ends.
	liveReplayStallLimit = 20 * time.Second
	// A spectator further behind the newest frame received than
	// liveReplayCatchUpStart plays at 4x until liveReplayCatchUpStop frames
	// (or 60 more than its target) are left, so that watching late ends
	// close to the match.
	liveReplayCatchUpStart = 600
	liveReplayCatchUpStop  = 180
	// Holding a button while watching full screen plays this many times as
	// fast (liveSpeedFPS), as it does a replay file, from more than
	// liveFastForwardResume frames past the cushion target down to the
	// target. Held at the cushion, each chunk arriving does not start a
	// burst of its own: the spectator plays on at its pace.
	liveFastForwardRate   = 4
	liveFastForwardResume = 2 * replayStreamChunkFrames
)

// liveWaitFrameHook replaces liveWaitFrame in tests, which have no window.
var liveWaitFrameHook func(sleep time.Duration) bool

// liveReplayReady reports whether a live stream can start playing.
func liveReplayReady(buffer *NakamaReplayBuffer) bool {
	header := buffer.Header()
	if header == nil || buffer.ResetReason() != "" {
		return false
	}
	buffered := buffer.BufferedThrough()
	if finalFrame, ended := buffer.FinalFrame(); ended && buffered >= finalFrame {
		return true
	}
	return buffered >= liveReplayStartNeed(header)
}

// liveReplayStartNeed is how many frames a stream needs buffered before it
// can start playing (liveReplayReady).
func liveReplayStartNeed(header *ReplayStreamHeader) int32 {
	need := int32(liveReplayStartFrames)
	if header != nil && header.DelayFrames < need {
		need = header.DelayFrames
	}
	return need
}

// playingMatchReplay reports whether a match replay plays (a match replay
// file or a watched stream), whose inputs are only its players': a session
// replay replays its menus too.
func (s *System) playingMatchReplay() bool {
	return s.replayFile != nil && s.replayFile.liveBuffer != nil
}

// isClosed reports whether the replay was closed (its file, or the live
// stream after a failure).
func (rf *ReplayFile) isClosed() bool {
	return rf == nil || (rf.file == nil && rf.liveBuffer == nil)
}

// exhausted reports whether the current match has no more input: the replay
// was closed or the live stream of this runMatch has ended.
func (rf *ReplayFile) exhausted() bool {
	return rf.isClosed() || rf.liveEnded
}

// isLiveStream reports whether the replay is a watched stream, not a match
// replay file.
func (rf *ReplayFile) isLiveStream() bool {
	return rf != nil && rf.liveBuffer != nil && !rf.fromFile
}

// liveBehind is how far behind the players a playing live replay is: the
// newest frame received, or, once the stream has ended, the frame that was
// the newest while it ran. The end sends the players' last seconds (the
// delay) at once; they are not a backlog. ok is false when the replay is not
// a live stream that is playing.
func (rf *ReplayFile) liveBehind() (behind int32, ok bool) {
	if !rf.isLiveStream() || !rf.liveStarted || rf.liveEnded {
		return 0, false
	}
	edge := rf.liveBuffer.BufferedThrough()
	if finalFrame, ended := rf.liveBuffer.FinalFrame(); ended {
		edge = finalFrame - rf.liveDelay
	}
	return edge - rf.liveFrame, true
}

// liveTarget is the cushion a live replay keeps behind the newest frame
// received (NakamaReplayBuffer.CushionTarget), logged when it moves.
func (rf *ReplayFile) liveTarget() int32 {
	if rf == nil || rf.liveBuffer == nil {
		return liveCushionFloor
	}
	target := rf.liveBuffer.CushionTarget()
	if rf.isLiveStream() {
		if rf.liveLoggedTarget == 0 {
			rf.liveLoggedTarget = liveCushionFloor
		}
		// Rises as they happen; the slow decay every 30 frames.
		if d := target - rf.liveLoggedTarget; d >= 10 || d <= -30 || (target == liveCushionFloor && d != 0) {
			log.Printf("Live replay cushion target %d frames (was %d; longest recent wait %v)",
				target, rf.liveLoggedTarget, rf.liveBuffer.CushionWorstGap().Round(time.Millisecond))
			rf.liveLoggedTarget = target
		}
	}
	return target
}

// liveCatchingUp reports whether a live replay plays fast to catch up. A
// match replay file has nothing to catch up with, nor has a viewer that
// rewound (it fast-forwards itself if it wants to).
func (rf *ReplayFile) liveCatchingUp() bool {
	behind, ok := rf.liveBehind()
	if !ok || rf.liveRewound {
		rf.liveCatchUp = false
		return false
	}
	if rf.liveCatchUp {
		stop := rf.liveTarget() + 60
		if stop < liveReplayCatchUpStop {
			stop = liveReplayCatchUpStop
		}
		rf.liveCatchUp = behind > stop
	} else {
		rf.liveCatchUp = behind > liveReplayCatchUpStart
	}
	return rf.liveCatchUp
}

// liveSpeedFPS is the speed a playing live replay runs at this frame.
// fastForward: the viewer, watching full screen, holds a fast-forward
// button (System.liveFastForwardHeld). From more than liveFastForwardResume
// frames past its cushion target it plays liveFastForwardRate times as fast
// until it is at the target, and stops there: the target is what keeps the
// frames still on their way from running out. Otherwise it catches up or
// keeps its cushion as it does by itself (liveCatchingUp, livePaceFPS).
//
// A jump back to live (liveJump: the watch window's live.key) plays as fast
// down to exactly the target, without the hold's liveFastForwardResume
// margin, and ends there.
//
// While the fight is held (sys.paused: the viewer's pause, a rewind hold,
// the pause menu) the viewer does not play: however close to the cushion
// it was held, it is not back there, and it does not start catching up as
// the stream goes on arriving. A viewer paused at the cushion so keeps its
// place (liveRewound) as one that rewound does.
func (rf *ReplayFile) liveSpeedFPS(fastForward bool) int {
	if sys.paused && !sys.frameStepFlag {
		return replayStreamFPS
	}
	behind, ok := rf.liveBehind()
	target := rf.liveTarget()
	if ok && rf.liveRewound && behind <= target+60 {
		// Back at the cushion: the viewer is watching live again.
		rf.liveRewound = false
	}
	if rf.liveJump && (!ok || behind <= target) {
		if ok {
			log.Printf("Live replay back at live: %d frames behind, cushion target %d", behind, target)
		}
		rf.liveJump = false
	}
	ff := rf.liveJump
	if !ff && fastForward && ok {
		if rf.liveFastForward {
			ff = behind > target
		} else {
			ff = behind > target+liveFastForwardResume
		}
	}
	if ff != rf.liveFastForward {
		if ff && rf.liveJump {
			log.Printf("Live replay going back to live: %d frames behind, cushion target %d", behind, target)
		} else if ff {
			log.Printf("Live replay fast-forward: %d frames behind, cushion target %d", behind, target)
		} else if fastForward && ok {
			log.Printf("Live replay fast-forward stopped at the cushion: %d frames behind, target %d", behind, target)
		} else {
			log.Printf("Live replay fast-forward released: %d frames behind, target %d", behind, target)
		}
		rf.liveFastForward = ff
	}
	if ff {
		rf.liveCatchUp = false
		return replayStreamFPS * liveFastForwardRate
	}
	if rf.liveCatchingUp() {
		return replayStreamFPS * 4
	}
	return rf.livePaceFPS()
}

// livePaceFPS is the speed a live replay plays at: a little slower whenever
// it is closer to the newest frame received than its target (liveTarget), a
// little faster when it is well behind, so that it neither drifts into the
// live edge (and rebuffers) nor falls further behind. The players' netTime
// runs a little below 60 Hz, so a flat 60 at the target would drain the
// cushion towards the edge; 57 under the target rebuilds it, and the
// cushion settles there. The difference (5%) is not noticeable. An ended
// stream has nothing left to wait for and does not slow down.
func (rf *ReplayFile) livePaceFPS() int {
	behind, ok := rf.liveBehind()
	if !ok {
		return 60
	}
	target := rf.liveTarget()
	switch {
	case behind > target+60:
		return 63
	case behind < target:
		if _, ended := rf.liveBuffer.FinalFrame(); ended {
			return 60
		}
		return 57
	}
	return 60
}

// liveStallLimit is how long missing frames are waited for: a stream's
// first frames arrive the delay after its header.
func (rf *ReplayFile) liveStallLimit() time.Duration {
	return liveReplayStallLimit + time.Duration(rf.liveDelay)*time.Second/replayStreamFPS
}

// liveFail ends watching: Esc for the screens, and the replay closes. The
// replay keeps why (failure), or that the viewer had pressed Esc, so that
// the scripts can tell the two apart (replayStopped).
func (rf *ReplayFile) liveFail(format string, args ...any) {
	message := fmt.Sprintf(format, args...)
	log.Print(message)
	if sys.esc || sys.watchStopRequested() {
		rf.viewerLeft = true
	} else if rf.failure == "" {
		rf.failure = message
	}
	sys.esc = true
	rf.Close()
}

func (rf *ReplayFile) liveSynchronize() {
	if rf.liveStarted {
		// The game's closing synchronize, after the match: nothing follows.
		if !sys.gameRunning {
			return
		}
		// A Turns character change: the players' next rollback session
		// published a stream of its own.
		next := rf.waitNextLiveSegment()
		if next == nil {
			rf.liveFail("Live replay: the match's next stream did not arrive")
			return
		}
		// The next stream comes over the same connection.
		if !rf.fromFile {
			next.InheritCushion(rf.liveBuffer)
		}
		rf.liveBuffer = next
		rf.liveFrame = 0
		rf.liveEnded = false
		rf.liveCatchUp = false
		rf.liveRewound = false
		rf.liveFastForward = false
		rf.liveJump = false
	}
	// The stream's first frame waits for a cushion, however long the fight
	// took to load (liveUpdate).
	rf.liveRebuffering = true
	header := rf.liveBuffer.Header()
	if header == nil {
		rf.liveFail("Live replay synchronization failed: missing replay header")
		return
	}
	Srand(header.Seed)
	rf.liveDelay = header.DelayFrames
	rf.preMatchTime = header.PreMatchTime
	sys.preMatchTime = header.PreMatchTime
	// runMatch has just set matchTime to 0; the players' rollback match
	// started from the netplay session's frame count.
	sys.matchTime = header.MatchTime
	// The rules the players' match ran with, before the round starts, its
	// context (match number, home side, consecutive wins, score), its game
	// parameters and the input slot each player read (a stream from a
	// publisher that predates them keeps the local ones). The players' own
	// state is applied once the round is set up (applyStartState).
	header.Rules.apply()
	header.Context.apply()
	header.Params.apply()
	applyReplayInputRemap(header.InputRemap)
	// A frame of inputs is a frame of the match at its speed: the debug speed
	// keys do not apply (they are off during replays).
	sys.debugAccel = 1
	rf.frameUsed = false
	rf.local = header.Local
	rf.liveStarted = true
	rf.liveUpdate()
	log.Printf("Live replay synchronized: stream=%s seed=%d pmTime=%d matchTime=%d delay=%d",
		header.Stream, header.Seed, header.PreMatchTime, header.MatchTime, header.DelayFrames)
}

// waitNextLiveSegment waits for the stream that follows the current one in
// the same match (the same MatchInfo, the next Segment), keeping the window
// responsive. A match replay file has it already.
func (rf *ReplayFile) waitNextLiveSegment() *NakamaReplayBuffer {
	if rf.fromFile {
		if len(rf.fileSegments) == 0 {
			return nil
		}
		next := rf.fileSegments[0]
		rf.fileSegments = rf.fileSegments[1:]
		return next
	}
	if sys.nakama == nil {
		return nil
	}
	deadline := time.Now().Add(rf.liveStallLimit())
	for time.Now().Before(deadline) {
		if next := sys.nakama.NextReplayBuffer(rf.liveBuffer); next != nil {
			return next
		}
		if !rf.liveWaitFrame(50 * time.Millisecond) {
			return nil
		}
	}
	return nil
}

// liveWaitFrame lets a frame pass while the stream is waited for: the
// lobby's watch window keeps running and drawn (a frame), a full-screen
// replay only keeps the window responsive (sleep). It returns false when
// watching should stop (Esc, stopWatching or the engine closing).
func (rf *ReplayFile) liveWaitFrame(sleep time.Duration) bool {
	if liveWaitFrameHook != nil {
		return liveWaitFrameHook(sleep)
	}
	if sys.watchWindow.active {
		if rf.liveHoldsFight() {
			return sys.watchHeldFrame() && !sys.watchStopRequested()
		}
		return sys.watchIdleFrame() && !sys.watchStopRequested()
	}
	if sleep > 0 {
		time.Sleep(sleep)
	}
	return sys.eventUpdate() && !sys.esc
}

// liveHoldsFight reports whether a wait of the live replay is in the middle
// of a fight that has drawn frames of the current stream: the watch window
// then keeps the fight's last frame drawn (watchHeldFrame), as full screen
// keeps it on screen, instead of going empty for a whole rebuffer. Before a
// stream's first frame (loading, Synchronize, a Turns match's next stream)
// the fight has nothing of its own to show.
func (rf *ReplayFile) liveHoldsFight() bool {
	return rf.isLiveStream() && rf.liveStarted && !rf.liveEnded && rf.liveFrame > 0
}

func (rf *ReplayFile) liveUpdate() bool {
	if !rf.liveStarted || rf.liveEnded {
		return !sys.gameEnd
	}
	deadline := time.Now().Add(rf.liveStallLimit())
	// The watch window draws a frame of the lobby per wait (liveWaitFrame),
	// so it waits a frame at a time.
	wait := 100 * time.Millisecond
	if sys.watchWindow.active {
		wait = time.Second / replayStreamFPS
	}
	if !rf.liveBuffer.WaitForFrame(rf.liveFrame, 0) {
		if !rf.liveRebuffering {
			if finalFrame, ended := rf.liveBuffer.FinalFrame(); !ended || rf.liveFrame < finalFrame {
				log.Printf("Live replay rebuffering at frame %d", rf.liveFrame)
			}
		}
		rf.liveRebuffering = true
	}
	if rf.liveRebuffering && !rf.liveRebuffer(deadline, wait) {
		return !sys.gameEnd
	}
	for !rf.liveBuffer.WaitForFrame(rf.liveFrame, wait) {
		if finalFrame, ended := rf.liveBuffer.FinalFrame(); ended && rf.liveFrame >= finalFrame {
			// The runMatch loop stops here (exhausted); a Turns match
			// continues with the next stream at the next Synchronize.
			rf.liveEnded = true
			return !sys.gameEnd
		}
		if reason := rf.liveBuffer.ResetReason(); reason != "" {
			rf.liveFail("Live replay withdrawn at frame %d: %s", rf.liveFrame, reason)
			return !sys.gameEnd
		}
		if time.Now().After(deadline) {
			rf.liveFail("Live replay stalled waiting for input frame %d", rf.liveFrame)
			return !sys.gameEnd
		}
		if !rf.liveWaitFrame(0) {
			rf.liveFail("Live replay stopped at frame %d", rf.liveFrame)
			return !sys.gameEnd
		}
	}
	frame, ok := rf.liveBuffer.Frame(rf.liveFrame)
	if !ok {
		rf.liveFail("Live replay lost input frame %d", rf.liveFrame)
		return !sys.gameEnd
	}
	rf.ibit = frame.Inputs
	rf.iaxes = frame.Axes
	rf.liveFrame++
	return !sys.gameEnd
}

// liveRebufferNeed is the contiguous frame count (BufferedThrough) a
// rebuffering live replay waits for: a little less than its cushion target
// past the current frame (liveCushionRebuffer, at least
// liveReplayRebufferFrames), or the end of a stream that has ended.
func (rf *ReplayFile) liveRebufferNeed() int32 {
	need := rf.liveFrame + liveCushionRebuffer(rf.liveTarget())
	if finalFrame, ended := rf.liveBuffer.FinalFrame(); ended && need > finalFrame {
		need = finalFrame
	}
	return need
}

// liveRebuffer waits, a frame at a time like liveUpdate's wait, until the
// cushion (liveRebufferNeed) is buffered. It returns false when watching
// ended instead (liveFail), the stream was withdrawn or stalled past
// deadline, or the viewer stopped.
func (rf *ReplayFile) liveRebuffer(deadline time.Time, wait time.Duration) bool {
	for {
		if rf.liveBuffer.WaitForBuffered(rf.liveRebufferNeed(), wait) {
			break
		}
		if finalFrame, ended := rf.liveBuffer.FinalFrame(); ended && rf.liveFrame >= finalFrame {
			// Nothing left to buffer: liveUpdate ends the stream.
			break
		}
		if reason := rf.liveBuffer.ResetReason(); reason != "" {
			rf.liveFail("Live replay withdrawn at frame %d: %s", rf.liveFrame, reason)
			return false
		}
		if time.Now().After(deadline) {
			rf.liveFail("Live replay stalled waiting for input frame %d", rf.liveFrame)
			return false
		}
		if !rf.liveWaitFrame(0) {
			rf.liveFail("Live replay stopped at frame %d", rf.liveFrame)
			return false
		}
	}
	rf.liveRebuffering = false
	return true
}
