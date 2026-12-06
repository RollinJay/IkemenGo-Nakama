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
