package main

import "testing"

// A stream's publisher (or a server) decides which chunks arrive: chunks far
// past the first missing frame, oversized chunks and frames past a stream's
// limit are not stored.
func TestReplayBufferLimitsStoredFrames(t *testing.T) {
	b := NewNakamaReplayBuffer()
	b.ApplyHeader(ReplayStreamHeader{Stream: "s"})
	if err := b.ApplyChunk(testChunk("s", 0, replayStreamChunkFrames)); err != nil {
		t.Fatalf("honest chunk refused: %v", err)
	}
	// Far ahead of the first missing frame.
	if err := b.ApplyChunk(testChunk("s", replayStreamChunkFrames+replayStreamMaxAhead, 30)); err == nil {
		t.Fatal("chunk far past the first missing frame accepted")
	}
	// Too many frames in one chunk.
	if err := b.ApplyChunk(testChunk("s", replayStreamChunkFrames, replayStreamMaxChunkFrames+1)); err == nil {
		t.Fatal("oversized chunk accepted")
	}
	b.mu.RLock()
	n := len(b.frames)
	b.mu.RUnlock()
	if n != replayStreamChunkFrames {
		t.Fatalf("stored %d frames, want %d", n, replayStreamChunkFrames)
	}
	// A chunk just inside the window is kept (an honest gap while a chunk is late).
	if err := b.ApplyChunk(testChunk("s", replayStreamMaxAhead, 30)); err != nil {
		t.Fatalf("chunk inside the window refused: %v", err)
	}
	if got := b.BufferedThrough(); got != replayStreamChunkFrames {
		t.Fatalf("buffered through %d, want %d", got, replayStreamChunkFrames)
	}
}

func TestReplayBufferResetsPastStreamLimit(t *testing.T) {
	b := NewNakamaReplayBuffer()
	b.ApplyHeader(ReplayStreamHeader{Stream: "s"})
	b.mu.Lock()
	b.nextFrame = replayStreamMaxFrames - 10
	b.mu.Unlock()
	if err := b.ApplyChunk(testChunk("s", replayStreamMaxFrames-10, 30)); err == nil {
		t.Fatal("frames past the stream limit accepted")
	}
	if b.ResetReason() == "" {
		t.Fatal("stream not reset past its limit")
	}
	if err := b.ApplyChunk(testChunk("s", replayStreamMaxFrames-10, 5)); err != nil || len(b.frames) != 0 {
		t.Fatalf("reset stream still stores frames (err %v, %d frames)", err, len(b.frames))
	}
}
