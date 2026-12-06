package main

import (
	"math"
	"testing"
)

// saveBorderState keeps the parts of sys the bordered tests change, and
// returns a func that puts them back.
func saveBorderState(t *testing.T) func() {
	t.Helper()
	cfg := sys.cfg.Video
	scr := sys.scrrect
	pres := sys.presentation
	aspect := sys.captureAspectState()
	watch := sys.watchWindow
	sel := sys.sel.selectedStageNo
	stage := sys.stage
	return func() {
		sys.cfg.Video = cfg
		sys.scrrect = scr
		sys.presentation = pres
		sys.restoreAspectState(aspect)
		sys.watchWindow = watch
		sys.sel.selectedStageNo = sel
		sys.stage = stage
	}
}

// initPresentation sets sys up as System.init does for a game of gw x gh,
// bordered in a canvas of cw x ch (cw = 0: no border), without a window.
func initPresentation(gw, gh, cw, ch int32) {
	sys.watchWindow = watchWindowState{}
	sys.cfg.Video.GameWidth, sys.cfg.Video.GameHeight = gw, gh
	sys.cfg.Video.Border.Enabled = cw > 0
	sys.cfg.Video.Border.Width, sys.cfg.Video.Border.Height = cw, ch
	sys.cfg.Video.Border.GameOffsetX, sys.cfg.Video.Border.GameOffsetY = 0, 0
	sys.setGameSize(gw, gh)
	sys.configurePresentation(gw, gh)
	sys.scrrect = sys.presentation.canvas
	sys.presentation.origin = [2]int32{0, 0}
	sys.restoreAspectState(sys.outerRenderState())
}

func near(a, b float32) bool { return math.Abs(float64(a-b)) < 1e-4 }

// T3: the default fight aspect is the game resolution's, bordered or not.
func TestFightBaseAspect(t *testing.T) {
	defer saveBorderState(t)()
	sys.stage = nil
	cases := []struct {
		name           string
		gw, gh, cw, ch int32
		want           float32
	}{
		{"1080p bordered 1280x960", 1280, 960, 1920, 1080, 4.0 / 3},
		{"540p bordered 640x480", 640, 480, 960, 540, 4.0 / 3},
		{"720p bordered 960x720", 960, 720, 1280, 720, 4.0 / 3},
		{"unbordered 640x480", 640, 480, 0, 0, 4.0 / 3},
		{"unbordered 1280x720", 1280, 720, 0, 0, 16.0 / 9},
	}
	for _, c := range cases {
		initPresentation(c.gw, c.gh, c.cw, c.ch)
		sys.cfg.Video.FightAspectWidth, sys.cfg.Video.FightAspectHeight = 0, 0
		if got := sys.fightBaseAspect(); !near(got, c.want) {
			t.Errorf("%s: fightBaseAspect = %v, want %v", c.name, got, c.want)
		}
		if got := sys.getFightAspect(); !near(got, c.want) {
			t.Errorf("%s: getFightAspect = %v, want %v", c.name, got, c.want)
		}
	}
	// Unbordered, the default stays the screen's (getMotifAspect), as before.
	initPresentation(1280, 720, 0, 0)
	if sys.fightBaseAspect() != sys.getMotifAspect() {
		t.Errorf("unbordered fightBaseAspect %v != getMotifAspect %v", sys.fightBaseAspect(), sys.getMotifAspect())
	}
}

// T4: a bordered fight gets the same gameWidth and scale as an unbordered
// one of the same GameWidth/GameHeight (the 4.1 aspect bug: 426.67 against
// 320, widthScale 3 against heightScale 4, at 1920x1080 around 1280x960).
func TestBorderedFightAspectMatchesUnbordered(t *testing.T) {
	defer saveBorderState(t)()
	sys.stage = nil
	sys.sel.selectedStageNo = 0
	type res struct{ gameWidth, gameHeight, widthScale, heightScale float32 }
	run := func(gw, gh, cw, ch, faw, fah int32) res {
		initPresentation(gw, gh, cw, ch)
		sys.cfg.Video.FightAspectWidth, sys.cfg.Video.FightAspectHeight = faw, fah
		sys.applyFightAspect()
		return res{sys.gameWidth, sys.gameHeight, sys.widthScale, sys.heightScale}
	}
	for _, fa := range [][2]int32{{0, 0}, {-1, -1}} {
		for _, c := range []struct{ gw, gh, cw, ch int32 }{
			{1280, 960, 1920, 1080},
			{640, 480, 960, 540},
			{960, 720, 1280, 720},
			{1920, 1440, 2560, 1440},
			{2560, 1920, 3840, 2160},
		} {
			plain := run(c.gw, c.gh, 0, 0, fa[0], fa[1])
			bordered := run(c.gw, c.gh, c.cw, c.ch, fa[0], fa[1])
			if !near(plain.gameWidth, bordered.gameWidth) || !near(plain.gameHeight, bordered.gameHeight) {
				t.Errorf("%dx%d in %dx%d, fight aspect %v: bordered game %vx%v, unbordered %vx%v",
					c.gw, c.gh, c.cw, c.ch, fa, bordered.gameWidth, bordered.gameHeight, plain.gameWidth, plain.gameHeight)
			}
			if !near(bordered.widthScale, bordered.heightScale) {
				t.Errorf("%dx%d in %dx%d, fight aspect %v: widthScale %v != heightScale %v (squashed)",
					c.gw, c.gh, c.cw, c.ch, fa, bordered.widthScale, bordered.heightScale)
			}
			if !near(plain.widthScale, bordered.widthScale) {
				t.Errorf("%dx%d in %dx%d: widthScale bordered %v, unbordered %v", c.gw, c.gh, c.cw, c.ch, bordered.widthScale, plain.widthScale)
			}
			if !near(bordered.gameWidth, 320) {
				t.Errorf("%dx%d in %dx%d: gameWidth %v, want 320", c.gw, c.gh, c.cw, c.ch, bordered.gameWidth)
			}
		}
	}
}

// T2: Border.IntegerScale snaps the canvas to a whole multiple of its size.
func TestIntegerViewport(t *testing.T) {
	cases := []struct {
		name             string
		winW, winH       int32
		canvasW, canvasH int32
		x, y, w, h       int32
		ok               bool
	}{
		{"540p on 1080p: 2x, full screen", 1920, 1080, 960, 540, 0, 0, 1920, 1080, true},
		{"540p on 4K: 4x", 3840, 2160, 960, 540, 0, 0, 3840, 2160, true},
		{"1080p on 4K: 2x", 3840, 2160, 1920, 1080, 0, 0, 3840, 2160, true},
		{"1080p on 1440p: 1x with bars", 2560, 1440, 1920, 1080, 320, 180, 1920, 1080, true},
		{"540p on 1440p: 2x with bars", 2560, 1440, 960, 540, 320, 180, 1920, 1080, true},
		{"1080p on a 1366x768 laptop: no multiple fits", 1366, 768, 1920, 1080, 0, 0, 0, 0, false},
		{"empty window", 0, 0, 1920, 1080, 0, 0, 0, 0, false},
	}
	for _, c := range cases {
		x, y, w, h, ok := integerViewport(c.winW, c.winH, c.canvasW, c.canvasH)
		if ok != c.ok || (ok && [4]int32{x, y, w, h} != [4]int32{c.x, c.y, c.w, c.h}) {
			t.Errorf("%s: integerViewport = %v,%v,%v,%v,%v, want %v,%v,%v,%v,%v",
				c.name, x, y, w, h, ok, c.x, c.y, c.w, c.h, c.ok)
		}
	}
}

func TestScaledViewportIntegerScale(t *testing.T) {
	defer saveBorderState(t)()
	initPresentation(1280, 960, 1920, 1080)
	sys.cfg.Video.KeepAspect = true

	// Off: 1080p on 1440p fits at 1.33.
	sys.cfg.Video.Border.IntegerScale = false
	x, y, w, h, integer := sys.scaledViewportIn(2560, 1440, 0, true)
	if integer || [4]int32{x, y, w, h} != [4]int32{0, 0, 2560, 1440} {
		t.Errorf("IntegerScale off: %v,%v,%v,%v,%v, want 0,0,2560,1440,false", x, y, w, h, integer)
	}
	// On: 1x with bars.
	sys.cfg.Video.Border.IntegerScale = true
	x, y, w, h, integer = sys.scaledViewportIn(2560, 1440, 0, true)
	if !integer || [4]int32{x, y, w, h} != [4]int32{320, 180, 1920, 1080} {
		t.Errorf("IntegerScale on: %v,%v,%v,%v,%v, want 320,180,1920,1080,true", x, y, w, h, integer)
	}
	// KeepAspect off must not skip it (its early return comes after).
	sys.cfg.Video.KeepAspect = false
	x, y, w, h, integer = sys.scaledViewportIn(3840, 2160, 0, true)
	if !integer || [4]int32{x, y, w, h} != [4]int32{0, 0, 3840, 2160} {
		t.Errorf("IntegerScale with KeepAspect off: %v,%v,%v,%v,%v, want 0,0,3840,2160,true", x, y, w, h, integer)
	}
	sys.cfg.Video.KeepAspect = true
	// No multiple fits: the fit result, not integer.
	x, y, w, h, integer = sys.scaledViewportIn(1366, 768, 0, true)
	if integer || w != 1365 || h != 768 {
		t.Errorf("k<1 fallback: %v,%v,%v,%v,%v, want a 1365x768 fit, not integer", x, y, w, h, integer)
	}
	// Keyboard cover: 540p on a 1080p-tall phone with 540 px covered fits
	// 1x in what is left, moved up by the cover where y counts from the
	// bottom (OpenGL), not where it counts from the top (Vulkan).
	initPresentation(640, 480, 960, 540)
	sys.cfg.Video.Border.IntegerScale = true
	x, y, w, h, integer = sys.scaledViewportIn(1920, 1080, 540, true)
	if !integer || [4]int32{x, y, w, h} != [4]int32{480, 540, 960, 540} {
		t.Errorf("keyboard cover (GL): %v,%v,%v,%v,%v, want 480,540,960,540,true", x, y, w, h, integer)
	}
	x, y, w, h, integer = sys.scaledViewportIn(1920, 1080, 540, false)
	if !integer || [4]int32{x, y, w, h} != [4]int32{480, 0, 960, 540} {
		t.Errorf("keyboard cover (VK): %v,%v,%v,%v,%v, want 480,0,960,540,true", x, y, w, h, integer)
	}
	// Unbordered, IntegerScale does nothing.
	initPresentation(640, 480, 0, 0)
	sys.cfg.Video.Border.IntegerScale = true
	x, y, w, h, integer = sys.scaledViewportIn(1920, 1080, 0, true)
	if integer || [4]int32{x, y, w, h} != [4]int32{240, 0, 1440, 1080} {
		t.Errorf("unbordered: %v,%v,%v,%v,%v, want 240,0,1440,1080,false", x, y, w, h, integer)
	}
}

func TestBorderWindowSize(t *testing.T) {
	cases := []struct {
		cw, ch, uw, uh int32
		w, h           int32
		changed        bool
	}{
		{1920, 1080, 1920, 1080, 1920, 1080, false},
		{960, 540, 1366, 728, 960, 540, false},
		{1920, 1080, 1366, 728, 960, 540, true},
		{3840, 2160, 1920, 1040, 1848, 1040, true},
		{1920, 1080, 800, 600, 800, 450, true},
	}
	for _, c := range cases {
		w, h, changed := borderWindowSize(c.cw, c.ch, c.uw, c.uh)
		if w != c.w || h != c.h || changed != c.changed {
			t.Errorf("borderWindowSize(%d,%d,%d,%d) = %d,%d,%v, want %d,%d,%v",
				c.cw, c.ch, c.uw, c.uh, w, h, changed, c.w, c.h, c.changed)
		}
	}
}
