package main

import (
	"math"
	"time"
)

// The cushion a live spectator keeps: how many frames behind the newest frame
// received it plays (livePaceFPS steers there) and how many it waits for when
// it has run dry (liveRebufferNeed).
//
// Frames arrive in chunks (replayStreamChunkFrames, half a second), and the
// players' connection, the server's tick and the viewer's own connection make
// them arrive late now and then. While none arrive, the spectator plays its
// cushion away at 60 frames a second, so a cushion of 60*gap frames plays
// through a wait of gap without stopping. liveCushion measures the waits
// between the stream's contiguous frames moving on (one per chunk, or a burst
// after a stall) and keeps the frames the longest recent wait needs, plus two
// chunks: the wait can begin just before a chunk was due, when the cushion is
// a chunk short of its target, and pacing hovers a little under the target.
// The requirement of a long wait decays slowly (liveCushionDecay frames a
// second) once the frames arrive on time again, and the target never goes
// under the floor (the cushion that covers normal chunk jitter) or over the
// cap (a few seconds: a longer stall rebuffers once rather than holding every
// spectator that far behind).
const (
	liveCushionFloor  = liveReplayTargetFrames
	liveCushionCap    = 300
	liveCushionMargin = 2 * replayStreamChunkFrames
	// Frames a second the requirement of a long wait decays by: a 2.5 s
	// stall (210 frames) is back at the floor after 90 s of good network,
	// and one of 4 s or longer (the cap) after 180 s.
	liveCushionDecay = 1.0
	// A rebuffer waits for this many frames fewer than the target (as the
	// fixed 90 against 120 did), and never fewer than
	// liveReplayRebufferFrames.
	liveCushionRebufferShort = replayStreamChunkFrames
)

type liveCushion struct {
	// When the stream's contiguous frames last moved on.
	lastAdvance time.Time
	// The frames the worst wait needed, when it ended, and the wait.
	peak     float64
	peakAt   time.Time
	worstGap time.Duration
}

// liveCushionNeed is the cushion that plays through a wait of gap between
// frames arriving.
func liveCushionNeed(gap time.Duration) float64 {
	return gap.Seconds()*replayStreamFPS + liveCushionMargin
}

// observe records that the stream's contiguous frames moved on at now.
func (c *liveCushion) observe(now time.Time) {
	if !c.lastAdvance.IsZero() && now.After(c.lastAdvance) {
		gap := now.Sub(c.lastAdvance)
		// Capped as it is stored, so a long stall decays from the cap (back
		// at the floor (liveCushionCap-liveCushionFloor)/liveCushionDecay
		// seconds later), not from the frames it needed.
		if need := math.Min(liveCushionNeed(gap), liveCushionCap); need > c.current(now) {
			c.peak, c.peakAt, c.worstGap = need, now, gap
		}
	}
	c.lastAdvance = now
}

// current is the requirement of the worst recent wait, decayed to now.
func (c *liveCushion) current(now time.Time) float64 {
	if c.peakAt.IsZero() {
		return 0
	}
	elapsed := now.Sub(c.peakAt)
	if elapsed < 0 {
		elapsed = 0
	}
	v := c.peak - liveCushionDecay*elapsed.Seconds()
	if v < 0 {
		return 0
	}
	return v
}

// target is the cushion to keep at now, between the floor and the cap.
func (c *liveCushion) target(now time.Time) int32 {
	v := int32(math.Ceil(c.current(now)))
	if v < liveCushionFloor {
		return liveCushionFloor
	}
	if v > liveCushionCap {
		return liveCushionCap
	}
	return v
}

// liveCushionRebuffer is the cushion a spectator that ran dry waits for,
// for a target.
func liveCushionRebuffer(target int32) int32 {
	if r := target - liveCushionRebufferShort; r > liveReplayRebufferFrames {
		return r
	}
	return liveReplayRebufferFrames
}
