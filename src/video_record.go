package main

// Video recording: every engine frame (System.await) becomes one frame of a
// .webm file (VP8 + Opus, video_record_enc.go), with the sound the game
// mixed for that frame. Lua starts and stops it (videoRecordStart /
// videoRecordStop). Made for Record a Trial: a take's replay is played back
// with recording on, so a take costs nothing while it is played.
//
// The picture is the game's own canvas (Renderer.ReadGameFrame: before the
// post-processing shaders and the window's scaling), scaled to the video
// size. While recording runs, the game's sound goes to the file instead of
// the speakers, and in fast mode (the default) frames are not paced to real
// time: the game runs as fast as it can draw and encode.

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	lua "github.com/yuin/gopher-lua"
)

// frameLayout describes the pixels Renderer.ReadGameFrame returns.
type frameLayout struct {
	bgra     bool // B, G, R, A byte order (else R, G, B, A)
	bottomUp bool // the first row is the picture's bottom (OpenGL)
}

type videoJob struct {
	pix    []byte // nil: the previous picture again
	w, h   int
	layout frameLayout
	audio  []float32
}

type videoRecorder struct {
	path      string
	opts      webmOptions
	writer    *webmWriter
	jobs      chan videoJob
	free      chan []byte
	done      chan error
	matchOnly bool // frames only from the match loop (no loading or menus)
	fast      bool // not paced to real time
	frames    int  // frames sent to the encoder
	capturing bool // the speaker's mix goes to the file
	started   time.Time
	samples   [][2]float64
	haveFrame bool
}

// The recording in progress, if any. Main thread only.
var videoRec *videoRecorder

func startVideoRecording(path string, o webmOptions, matchOnly, fast bool) error {
	if videoRec != nil {
		return errors.New("a video is already being recorded")
	}
	if gfx == nil || speaker == nil {
		return errors.New("no renderer")
	}
	if sys.netConnection != nil || sys.rollback.session != nil {
		// fast mode and the speaker's capture would break an online match
		return errors.New("cannot record a video during an online session")
	}
	if o.cpuUsed == 0 {
		// phones encode with less effort: a take's video takes about as
		// long as the take there
		o.cpuUsed = 4
		if runtime.GOOS == "android" || runtime.GOOS == "ios" {
			o.cpuUsed = 8
		}
	}
	if o.width <= 0 || o.height <= 0 {
		o.width, o.height = int(sys.scrrect[2]), int(sys.scrrect[3])
	}
	// YUV 4:2:0 needs even sizes.
	o.width, o.height = o.width&^1, o.height&^1
	if o.width < 16 || o.height < 16 || o.width > 3840 || o.height > 2160 {
		return errors.New("bad video size")
	}
	if o.fps <= 0 {
		o.fps = 60
	}
	if dir := filepath.Dir(path); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	w, err := openWebm(path, o)
	if err != nil {
		return err
	}
	r := &videoRecorder{
		path:      path,
		opts:      o,
		writer:    w,
		jobs:      make(chan videoJob, 8),
		free:      make(chan []byte, 12),
		done:      make(chan error, 1),
		matchOnly: matchOnly,
		fast:      fast,
		started:   time.Now(),
	}
	go r.run()
	videoRec = r
	if fast {
		// a swap waiting for the display would pace the game again
		sys.window.SetSwapInterval(0)
	}
	return nil
}

// run encodes on its own goroutine; every call on the writer is made here.
func (r *videoRecorder) run() {
	var err error
	var last []byte
	var lastW, lastH int
	var lastLayout frameLayout
	for j := range r.jobs {
		if err == nil {
			if j.pix != nil {
				if last != nil {
					r.recycle(last)
				}
				last, lastW, lastH, lastLayout = j.pix, j.w, j.h, j.layout
			}
			if last != nil {
				err = r.writer.video(last, lastW, lastH, lastLayout.bgra, lastLayout.bottomUp)
			}
			if err == nil && len(j.audio) > 0 {
				err = r.writer.audio(j.audio)
			}
		} else if j.pix != nil {
			r.recycle(j.pix)
		}
	}
	if cerr := r.writer.close(); err == nil {
		err = cerr
	}
	r.done <- err
}

func (r *videoRecorder) recycle(b []byte) {
	select {
	case r.free <- b:
	default:
	}
}

func (r *videoRecorder) buffer(n int) []byte {
	for {
		select {
		case b := <-r.free:
			if len(b) == n {
				return b
			}
		default:
			return make([]byte, n)
		}
	}
}

// frame records the frame await just finished. rendered: the frame was drawn
// (not skipped, the window not hidden); a frame that wasn't repeats the last
// picture, so the video keeps the game's timing.
func (r *videoRecorder) frame(rendered bool) {
	if r.matchOnly && !sys.matchLoopFrame {
		r.setCapture(false)
		return
	}
	r.setCapture(true)
	j := videoJob{}
	if rendered {
		w, h := int(sys.scrrect[2]), int(sys.scrrect[3])
		pix := r.buffer(4 * w * h)
		if ok, layout := gfx.ReadGameFrame(pix, w, h); ok {
			j.pix, j.w, j.h, j.layout = pix, w, h, layout
		} else {
			r.recycle(pix)
		}
	}
	if j.pix == nil && !r.haveFrame {
		// nothing to repeat yet: the video starts at the first picture
		return
	}
	r.haveFrame = true
	if r.opts.sampleRate > 0 {
		// exactly sampleRate/fps samples a frame on average
		rate, fps := r.opts.sampleRate, r.opts.fps
		n := rate*(r.frames+1)/fps - rate*r.frames/fps
		if cap(r.samples) < n {
			r.samples = make([][2]float64, n)
		}
		s := r.samples[:n]
		speaker.ReadCapture(s)
		j.audio = make([]float32, 2*n)
		for i, v := range s {
			// clipped as the speaker clips it (floatToS16)
			j.audio[2*i] = float32(Clamp(v[0], -1, 1))
			j.audio[2*i+1] = float32(Clamp(v[1], -1, 1))
		}
	}
	r.frames++
	r.jobs <- j
}

func (r *videoRecorder) setCapture(on bool) {
	if r.opts.sampleRate <= 0 || r.capturing == on {
		return
	}
	r.capturing = on
	speaker.SetCapture(on)
}

// stopVideoRecording finishes the file and returns the number of frames.
func stopVideoRecording() (int, error) {
	r := videoRec
	if r == nil {
		return 0, errors.New("no video is being recorded")
	}
	videoRec = nil
	r.setCapture(false)
	close(r.jobs)
	err := <-r.done
	if r.fast {
		sys.window.SetSwapInterval(sys.cfg.Video.VSync)
	}
	if err == nil && r.frames == 0 {
		err = errors.New("no frames were recorded")
	}
	if err != nil {
		os.Remove(r.path)
		LogMessage("Video %s: %v", r.path, err)
	} else {
		secs := time.Since(r.started).Seconds()
		LogMessage("Video %s: %d frames (%.1f s of video) in %.1f s", r.path, r.frames,
			float64(r.frames)/float64(r.opts.fps), secs)
	}
	return r.frames, err
}

func videoRecordScriptInit(l *lua.LState) {
	luaRegister(l, "videoRecordStart", func(l *lua.LState) int {
		/*Records every following engine frame, with the game's sound, into
		a .webm file (VP8 video, Opus audio) until `videoRecordStop`. The
		picture is the game's canvas (no post-processing shaders), scaled
		to the video size. While it records, the game's sound goes to the
		file instead of the speakers.
		@function videoRecordStart
		@tparam string path The .webm file (its folder is created).
		@tparam[opt] int width The video's width (default: the game's).
		@tparam[opt] int height The video's height (default: the game's).
		@tparam[opt] int fps Frames a second (default 60): one video frame per engine frame.
		@tparam[opt] table opts `audio` (default true), `matchonly` (default
		true: frames only while a match runs, not menus or loading),
		`fast` (default true: the game runs as fast as it can encode instead
		of in real time), `bitrate` (kbps, VP8's ceiling, default 700),
		`crf` (VP8 quality 4-63, lower is better, default 32: about 5 MB a
		minute at 640x480, 60 fps), `audiobitrate` (kbps, default 64).
		@treturn boolean ok
		@treturn string err Why it could not start.*/
		path := strArg(l, 1)
		if !strings.HasSuffix(strings.ToLower(path), ".webm") {
			path += ".webm"
		}
		o := webmOptions{
			videoBitrate: 700 * 1000,
			crf:          32,
			sampleRate:   int(sys.cfg.Sound.SampleRate),
			audioBitrate: 64 * 1000,
		}
		if !nilArg(l, 2) {
			o.width = int(numArg(l, 2))
		}
		if !nilArg(l, 3) {
			o.height = int(numArg(l, 3))
		}
		if !nilArg(l, 4) {
			o.fps = int(numArg(l, 4))
		}
		matchOnly, fast := true, true
		if !nilArg(l, 5) {
			t := tableArg(l, 5)
			t.ForEach(func(k, v lua.LValue) {
				n, isNum := v.(lua.LNumber)
				switch strings.ToLower(k.String()) {
				case "audio":
					if v == lua.LFalse {
						o.sampleRate = 0
					}
				case "matchonly":
					matchOnly = lua.LVAsBool(v)
				case "fast":
					fast = lua.LVAsBool(v)
				case "bitrate":
					if isNum && n > 0 {
						o.videoBitrate = int(n) * 1000
					}
				case "crf":
					if isNum {
						o.crf = int(Clamp(int(n), 4, 63))
					}
				case "audiobitrate":
					if isNum && n > 0 {
						o.audioBitrate = int(n) * 1000
					}
				}
			})
		}
		if err := startVideoRecording(path, o, matchOnly, fast); err != nil {
			l.Push(lua.LFalse)
			l.Push(lua.LString(err.Error()))
			return 2
		}
		l.Push(lua.LTrue)
		return 1
	})
	luaRegister(l, "videoRecordStop", func(l *lua.LState) int {
		/*Finishes the video `videoRecordStart` began. A video that failed
		or got no frames is deleted.
		@function videoRecordStop
		@treturn boolean ok
		@treturn int|string frames The number of frames, or why it failed.*/
		n, err := stopVideoRecording()
		if err != nil {
			l.Push(lua.LFalse)
			l.Push(lua.LString(err.Error()))
			return 2
		}
		l.Push(lua.LTrue)
		l.Push(lua.LNumber(n))
		return 2
	})
	luaRegister(l, "videoRecording", func(l *lua.LState) int {
		/*Whether a video is being recorded.
		@function videoRecording
		@treturn boolean*/
		l.Push(lua.LBool(videoRec != nil))
		return 1
	})
}
