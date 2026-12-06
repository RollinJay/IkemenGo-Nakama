package main

import (
	"math"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ikemen-engine/reisen"
)

// The WebM writer makes a file the engine's own video player can open: VP8
// at the asked size, Opus audio, the right length.
func TestWebmWriterRoundTrip(t *testing.T) {
	const w, h, fps, frames, rate = 64, 48, 60, 120, 44100
	path := filepath.Join(t.TempDir(), "take.webm")
	wr, err := openWebm(path, webmOptions{width: w, height: h, fps: fps, videoBitrate: 500000, crf: 10, cpuUsed: 4,
		sampleRate: rate, audioBitrate: 96000})
	if err != nil {
		if strings.Contains(err.Error(), "no ") && strings.Contains(err.Error(), "in this FFmpeg") {
			t.Skipf("this FFmpeg cannot record: %v", err)
		}
		t.Fatal(err)
	}
	// The game canvas is larger than the video (shrunk) and stored bottom-up,
	// as OpenGL returns it.
	const cw, ch = 128, 96
	pix := make([]byte, cw*ch*4)
	phase := 0.0
	for f := 0; f < frames; f++ {
		for i := range pix {
			pix[i] = byte(i + f)
		}
		if err := wr.video(pix, cw, ch, false, true); err != nil {
			t.Fatal(err)
		}
		n := rate*(f+1)/fps - rate*f/fps
		s := make([]float32, 2*n)
		for i := 0; i < n; i++ {
			v := float32(0.5 * math.Sin(phase))
			phase += 2 * math.Pi * 440 / rate
			s[2*i], s[2*i+1] = v, v
		}
		if err := wr.audio(s); err != nil {
			t.Fatal(err)
		}
	}
	if err := wr.close(); err != nil {
		t.Fatal(err)
	}

	m, err := reisen.NewMedia(path)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	if !strings.Contains(m.FormatName(), "webm") {
		t.Errorf("format %q, want webm", m.FormatName())
	}
	vs, as := m.VideoStreams(), m.AudioStreams()
	if len(vs) != 1 || len(as) != 1 {
		t.Fatalf("%d video and %d audio streams, want 1 and 1", len(vs), len(as))
	}
	// The name is the decoder's: "libvpx" where FFmpeg has only libvpx's
	// (the game's own build), "vp8" with FFmpeg's native decoder.
	if c := vs[0].CodecName(); (c != "vp8" && c != "libvpx") || vs[0].Width() != w || vs[0].Height() != h {
		t.Errorf("video %s %dx%d, want VP8 %dx%d", vs[0].CodecName(), vs[0].Width(), vs[0].Height(), w, h)
	}
	if as[0].CodecName() != "opus" || as[0].ChannelCount() != 2 {
		t.Errorf("audio %s with %d channels, want opus stereo", as[0].CodecName(), as[0].ChannelCount())
	}
	if d, err := m.Duration(); err != nil || d < 1900*time.Millisecond || d > 2100*time.Millisecond {
		t.Errorf("duration %v (%v), want 2s", d, err)
	}
	if err := m.OpenDecode(); err != nil {
		t.Fatal(err)
	}
	videoPackets := 0
	for {
		p, ok, err := m.ReadPacket()
		if err != nil {
			t.Fatal(err)
		}
		if !ok {
			break
		}
		if p.Type() == reisen.StreamVideo {
			videoPackets++
		}
	}
	if videoPackets != frames {
		t.Errorf("%d video frames, want %d", videoPackets, frames)
	}
}
