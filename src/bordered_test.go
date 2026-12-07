package main

import (
	"bytes"
	"fmt"
	"image"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"testing"

	"gopkg.in/ini.v1"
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

// The log hint for a canvas that does not fit names a smaller canvas that
// does, and nothing when the canvas in use is already the smallest one.
func TestBorderFitHint(t *testing.T) {
	cases := []struct {
		cw, ch, uw, uh int32
		want           string
	}{
		// 1080p Bordered on a 1366x768 laptop: 720p fits.
		{1920, 1080, 1366, 728, " (use 720p Bordered, a 1280x720 canvas, for pixel-exact output)"},
		// 4K canvas on a 1920x1040 work area: 1600x900 is the largest that fits.
		{3840, 2160, 1920, 1040, " (use 900p Bordered, a 1600x900 canvas, for pixel-exact output)"},
		// 1920x1200 on 1920x1080: 16:9 1080p fits.
		{1920, 1200, 1920, 1080, " (use 1080p Bordered, a 1920x1080 canvas, for pixel-exact output)"},
		// 2560x1600 on 1920x1200: the 16:10 1920x1200 fits.
		{2560, 1600, 1920, 1200, " (use a 1920x1200 bordered canvas for pixel-exact output)"},
		// 540p Bordered on an 800x500 area: it is the smallest, no hint
		// (the retest log suggested 540p Bordered while it was in use).
		{960, 540, 800, 500, ""},
		// 720p on the same area: 540p does not fit either.
		{1280, 720, 800, 500, ""},
		// 720p on 1024x600: 540p fits.
		{1280, 720, 1024, 600, " (use 540p Bordered, a 960x540 canvas, for pixel-exact output)"},
		// A small custom canvas never suggests a larger one.
		{800, 450, 640, 400, ""},
	}
	for _, c := range cases {
		if got := borderFitHint(c.cw, c.ch, c.uw, c.uh); got != c.want {
			t.Errorf("borderFitHint(%d,%d,%d,%d) = %q, want %q", c.cw, c.ch, c.uw, c.uh, got, c.want)
		}
		// Each case is one the log line is written for.
		if _, _, changed := borderWindowSize(c.cw, c.ch, c.uw, c.uh); !changed {
			t.Errorf("case %v: the canvas fits, the hint would never be logged", c)
		}
	}
}

// T6: the border picture loads from an RGB PNG as RGBA, covers 1920x1080
// at 1.5 and 960x540 at 0.75, and a missing file is an error, not a panic.
func TestLoadBorderImage(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "border.png")
	src := image.NewRGBA(image.Rect(0, 0, 1280, 720))
	for i := 0; i < len(src.Pix); i += 4 {
		src.Pix[i], src.Pix[i+1], src.Pix[i+2], src.Pix[i+3] = 10, 20, 30, 255
	}
	// Written as 8-bit RGB (no alpha channel), as the HDBZ picture is.
	var buf bytes.Buffer
	if err := png.Encode(&buf, rgbOnly{src}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	img, err := loadBorderImage(path)
	if err != nil {
		t.Fatal(err)
	}
	if img.Rect.Dx() != 1280 || img.Rect.Dy() != 720 {
		t.Fatalf("size %v, want 1280x720", img.Rect)
	}
	if got := img.Pix[:4]; got[0] != 10 || got[1] != 20 || got[2] != 30 || got[3] != 255 {
		t.Fatalf("first pixel %v, want 10,20,30,255", got)
	}
	if _, err := loadBorderImage(filepath.Join(dir, "missing.png")); err == nil {
		t.Fatal("missing file: no error")
	}

	for _, c := range []struct {
		cw, ch int32
		scale  float32
	}{{1920, 1080, 1.5}, {960, 540, 0.75}, {1280, 720, 1}, {3840, 2160, 3}} {
		p := borderImagePlacements("cover", 1280, 720, c.cw, c.ch)
		if len(p) != 1 || !near(p[0].sx, c.scale) || !near(p[0].sy, c.scale) || !near(p[0].x, 0) || !near(p[0].y, 0) {
			t.Errorf("cover %dx%d: %+v, want scale %v at 0,0", c.cw, c.ch, p, c.scale)
		}
	}
	// Another canvas aspect crops evenly.
	if p := borderImagePlacements("cover", 1280, 720, 1600, 1200); len(p) != 1 || !near(p[0].sx, 1200.0/720) || !near(p[0].x, (1600-1280*1200.0/720)/2) || !near(p[0].y, 0) {
		t.Errorf("cover 4:3: %+v", p)
	}
	if p := borderImagePlacements("stretch", 1280, 720, 1600, 1200); len(p) != 1 || !near(p[0].sx, 1.25) || !near(p[0].sy, 1200.0/720) {
		t.Errorf("stretch: %+v", p)
	}
	if p := borderImagePlacements("center", 1280, 720, 1920, 1080); len(p) != 1 || p[0] != (borderPlacement{320, 180, 1, 1}) {
		t.Errorf("center: %+v", p)
	}
	if p := borderImagePlacements("tile", 1280, 720, 1920, 1080); len(p) != 4 || p[3] != (borderPlacement{1280, 720, 1, 1}) {
		t.Errorf("tile: %+v", p)
	}
}

// rgbOnly hides the alpha channel of an opaque image from png.Encode, which
// then writes 8-bit RGB.
type rgbOnly struct{ *image.RGBA }

func (r rgbOnly) Opaque() bool { return true }

// The picture's source: screenpack key first (empty turns it off), then the
// config, then the default.
func TestBorderImageSource(t *testing.T) {
	defer saveBorderState(t)()
	load := func(text string) *Motif {
		f, err := LoadINIText(text, ini.LoadOptions{InsensitiveSections: true, SkipUnrecognizableLines: true})
		if err != nil {
			t.Fatal(err)
		}
		m := &Motif{UserIniFile: f}
		m.Border.Image.File = "border.png" // the defaultMotif.ini value
		if sec, err := f.GetSection("Border"); err == nil && sec.HasKey("image.file") {
			m.Border.Image.File = sec.Key("image.file").String()
		}
		return m
	}
	sys.cfg.Video.Border.Image = ""
	if p, ex := sys.borderImageSource(load("[Info]\nname = x\n")); p != "border.png" || ex {
		t.Errorf("default: %q %v", p, ex)
	}
	sys.cfg.Video.Border.Image = "mine.png"
	if p, ex := sys.borderImageSource(load("[Info]\nname = x\n")); p != "mine.png" || !ex {
		t.Errorf("config: %q %v", p, ex)
	}
	if p, ex := sys.borderImageSource(load("[Border]\nimage.file = sp.png\n")); p != "sp.png" || !ex {
		t.Errorf("screenpack over config: %q %v", p, ex)
	}
	if p, ex := sys.borderImageSource(load("[Border]\nimage.file =\n")); p != "" || !ex {
		t.Errorf("screenpack off: %q %v", p, ex)
	}
}

// The defaults in defaultMotif.ini.
func TestBorderImageDefaults(t *testing.T) {
	f, err := LoadINIText(preprocessINIContent(NormalizeNewlines(string(defaultMotif))), ini.LoadOptions{
		InsensitiveSections: true, SkipUnrecognizableLines: true, PreserveSurroundedQuote: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	sec, err := f.GetSection("Border")
	if err != nil {
		t.Fatal(err)
	}
	var m Motif
	for _, key := range sec.Keys() {
		if err := assignField(&m, parseQueryPath("border."+key.Name()), key.Value(), ""); err != nil {
			t.Fatalf("%s: %v", key.Name(), err)
		}
	}
	if got := m.Border.Image; got != (BorderImageProperties{File: "border.png", Fit: "cover", Filter: "bilinear"}) {
		t.Errorf("[Border] image = %+v", got)
	}
}

// T1: where Lua screens draw between fights.
func TestIdleSurfaceRect(t *testing.T) {
	defer saveBorderState(t)()
	// No border: the canvas is the game size, menus draw on it as before.
	for _, c := range [][2]int32{{640, 480}, {1280, 960}, {1280, 720}} {
		initPresentation(c[0], c[1], 0, 0)
		want := [4]int32{0, 0, c[0], c[1]}
		if got := sys.idleSurfaceRect(); got != want || sys.menuInGameRect() {
			t.Errorf("unbordered %v: idle rect %v (in game rect %v), want %v", c, got, sys.menuInGameRect(), want)
		}
	}
	// Bordered: the game rect, pixel exact, for every HDBZ preset.
	for _, c := range []struct {
		cw, ch, gw, gh int32
		want           [4]int32
	}{
		{1920, 1080, 1280, 960, [4]int32{320, 60, 1280, 960}},
		{960, 540, 640, 480, [4]int32{160, 30, 640, 480}},
		{1280, 720, 960, 720, [4]int32{160, 0, 960, 720}},
		{2560, 1440, 1920, 1440, [4]int32{320, 0, 1920, 1440}},
		{3840, 2160, 2560, 1920, [4]int32{640, 120, 2560, 1920}},
	} {
		initPresentation(c.gw, c.gh, c.cw, c.ch)
		if got := sys.presentationGameRect(); got != c.want {
			t.Errorf("%dx%d in %dx%d: game rect %v, want %v", c.gw, c.gh, c.cw, c.ch, got, c.want)
		}
		if got := sys.idleSurfaceRect(); got != c.want || !sys.menuInGameRect() {
			t.Errorf("%dx%d in %dx%d: idle rect %v, want %v", c.gw, c.gh, c.cw, c.ch, got, c.want)
		}
		// scrrect stays the canvas between frames (the renderers' FBO size).
		if sys.scrrect != [4]int32{0, 0, c.cw, c.ch} {
			t.Errorf("%dx%d in %dx%d: scrrect %v between frames", c.gw, c.gh, c.cw, c.ch, sys.scrrect)
		}
	}
	// The lobby's canvas mode, or a watch window: the canvas.
	initPresentation(1280, 960, 1920, 1080)
	sys.presentation.surface = surfaceCanvas
	if got := sys.idleSurfaceRect(); got != sys.presentation.canvas || sys.menuInGameRect() {
		t.Errorf("canvas mode: idle rect %v", got)
	}
	sys.presentation.surface = surfaceGame
	sys.watchWindow.active = true
	if got := sys.idleSurfaceRect(); got != sys.presentation.canvas || sys.menuInGameRect() {
		t.Errorf("watching: idle rect %v", got)
	}
	sys.watchWindow.active = false
}

// A menu draw queued before refresh() is flushed on the game rect of a
// bordered mode, at the game's own aspect state, not on the canvas; the
// surface is the canvas again after the frame. Unbordered, it is flushed
// on the screen as before.
func TestRefreshDrawFlushesMenuInGameRect(t *testing.T) {
	defer saveBorderState(t)()
	defer sys.luaDiscardDrawQueue()
	type seen struct {
		origin  [2]int32
		scrrect [4]int32
		aspect  drawAspectState
	}
	queue := func(out *[]seen) {
		sys.luaQueueLayerDraw(0, func() {
			*out = append(*out, seen{sys.presentation.origin, sys.scrrect, sys.captureAspectState()})
		})
	}
	sys.cfg.Video.KeepAspect = false // resolveAtFlush must work without KeepAspect too

	initPresentation(1280, 960, 1920, 1080)
	var got []seen
	queue(&got)
	sys.refreshDraw()
	if len(got) != 1 {
		t.Fatalf("bordered: draw ran %d times, want 1", len(got))
	}
	if got[0].origin != [2]int32{320, 60} || got[0].scrrect != [4]int32{0, 0, 1280, 960} {
		t.Errorf("bordered: draw ran at origin %v scrrect %v, want 320,60 and 1280x960", got[0].origin, got[0].scrrect)
	}
	if want := aspectStateForSize(1280, 960); got[0].aspect != want {
		t.Errorf("bordered: draw aspect %+v, want %+v", got[0].aspect, want)
	}
	if sys.scrrect != [4]int32{0, 0, 1920, 1080} || sys.presentation.origin != [2]int32{0, 0} {
		t.Errorf("bordered: after the frame scrrect %v origin %v, want the canvas", sys.scrrect, sys.presentation.origin)
	}
	if sys.presentation.resolveAtFlush {
		t.Error("resolveAtFlush left set")
	}

	// 540p.
	initPresentation(640, 480, 960, 540)
	got = nil
	queue(&got)
	sys.refreshDraw()
	if len(got) != 1 || got[0].origin != [2]int32{160, 30} || got[0].scrrect != [4]int32{0, 0, 640, 480} {
		t.Errorf("540p: %+v, want one draw at 160,30 in 640x480", got)
	}

	// Canvas mode: the whole canvas.
	initPresentation(1280, 960, 1920, 1080)
	sys.presentation.surface = surfaceCanvas
	got = nil
	queue(&got)
	sys.refreshDraw()
	if len(got) != 1 || got[0].origin != [2]int32{0, 0} || got[0].scrrect != [4]int32{0, 0, 1920, 1080} {
		t.Errorf("canvas mode: %+v, want one draw on the 1920x1080 canvas", got)
	}
	sys.presentation.surface = surfaceGame

	// Unbordered: as before, on the screen, with the queue-time aspect.
	initPresentation(640, 480, 0, 0)
	before := sys.captureAspectState()
	got = nil
	queue(&got)
	sys.refreshDraw()
	if len(got) != 1 || got[0].origin != [2]int32{0, 0} || got[0].scrrect != [4]int32{0, 0, 640, 480} || got[0].aspect != before {
		t.Errorf("unbordered: %+v", got)
	}
}

// Storyboards and the hiscore table draw at once from Lua (runStoryboard,
// runHiscore), before refresh. With a border, refresh draws the border
// base over the canvas first, so those draws are held (luaDrawDirect) and
// run on the game rect, ahead of the frame's queued draws as before.
// Unbordered they still draw at once.
func TestRefreshDrawKeepsDirectDraws(t *testing.T) {
	defer saveBorderState(t)()
	defer sys.luaDiscardDrawQueue()
	var order []string
	var origin [2]int32
	direct := func() {
		order = append(order, "direct")
		origin = sys.presentation.origin
	}
	queued := func() { order = append(order, "queued") }

	for _, c := range []struct {
		name           string
		cw, ch, gw, gh int32
		surface        presentationSurface
		want           [2]int32
	}{
		{"1080p", 1920, 1080, 1280, 960, surfaceGame, [2]int32{320, 60}},
		{"540p", 960, 540, 640, 480, surfaceGame, [2]int32{160, 30}},
		{"canvas mode", 1920, 1080, 1280, 960, surfaceCanvas, [2]int32{0, 0}},
	} {
		initPresentation(c.gw, c.gh, c.cw, c.ch)
		sys.presentation.surface = c.surface
		order = nil
		sys.luaQueueLayerDraw(0, queued)
		sys.luaDrawDirect(direct)
		if len(order) != 0 {
			t.Errorf("%s: direct draw ran before refresh: %v", c.name, order)
		}
		sys.refreshDraw()
		if len(order) != 2 || order[0] != "direct" || order[1] != "queued" {
			t.Errorf("%s: draw order %v, want direct then queued", c.name, order)
		}
		if origin != c.want {
			t.Errorf("%s: direct draw at origin %v, want %v", c.name, origin, c.want)
		}
		sys.presentation.surface = surfaceGame
	}

	// A held draw goes with the queue: set aside by a canvas pass and
	// dropped on a skipped frame.
	initPresentation(1280, 960, 1920, 1080)
	order = nil
	sys.luaDrawDirect(direct)
	q := sys.takeLuaDrawQueue()
	sys.luaFlushDrawQueue()
	if len(order) != 0 {
		t.Errorf("taken queue still flushed the direct draw: %v", order)
	}
	sys.restoreLuaDrawQueue(q)
	sys.luaFlushDrawQueue()
	if len(order) != 1 {
		t.Errorf("restored queue: %v, want one direct draw", order)
	}
	order = nil
	sys.luaDrawDirect(direct)
	sys.luaDiscardDrawQueue()
	sys.luaFlushDrawQueue()
	if len(order) != 0 {
		t.Errorf("discarded direct draw ran: %v", order)
	}

	// Unbordered: at once, as before.
	initPresentation(640, 480, 0, 0)
	order = nil
	sys.luaDrawDirect(direct)
	if len(order) != 1 || len(sys.luaDrawDirectOps) != 0 {
		t.Errorf("unbordered: direct draw %v, held %d", order, len(sys.luaDrawDirectOps))
	}
}

// A fight's queued Lua draws (training displays, round titles) are flushed
// on the game rect, not on the canvas pass before it.
func TestPresentationFrameKeepsQueuedDrawsForGame(t *testing.T) {
	defer saveBorderState(t)()
	defer sys.luaDiscardDrawQueue()
	initPresentation(1280, 960, 1920, 1080)
	var origins [][2]int32
	sys.luaQueueLayerDraw(0, func() { origins = append(origins, sys.presentation.origin) })
	game := sys.presentationGameRect()
	gameDraws := 0
	sys.drawPresentationFrame(game, aspectStateForSize(1280, 960), false, func() {
		gameDraws++
		sys.luaFlushDrawQueue()
	})
	if gameDraws != 1 || len(origins) != 1 || origins[0] != [2]int32{320, 60} {
		t.Errorf("game draws %d, queued draw origins %v, want one at 320,60", gameDraws, origins)
	}
	if sys.scrrect != [4]int32{0, 0, 1920, 1080} || sys.presentation.origin != [2]int32{0, 0} {
		t.Errorf("after the frame scrrect %v origin %v, want the canvas", sys.scrrect, sys.presentation.origin)
	}
}

// The lobby's strips (room.bordered) are placed from the configured game
// rect: for every HDBZ preset and the fork's 1440x1080 one, in 1920x1080
// units, with a 224-unit column and a 240-unit minimum strip.
func TestBorderStrips(t *testing.T) {
	defer saveBorderState(t)()
	lc := [2]int32{1920, 1080}
	wide := [4]float32{320, 60, 1280, 960} // 4:3 with bands
	tall := [4]float32{240, 0, 1440, 1080} // 4:3 full height
	for _, c := range []struct {
		cw, ch, gw, gh int32
		game           [4]float32
	}{
		{960, 540, 640, 480, wide},
		{1280, 720, 960, 720, tall},
		{1920, 1080, 1280, 960, wide},
		{2560, 1440, 1920, 1440, tall},
		{3840, 2160, 2560, 1920, wide},
		{1920, 1080, 1440, 1080, tall},
	} {
		initPresentation(c.gw, c.gh, c.cw, c.ch)
		l, ok := sys.borderStrips(lc, 224, 240)
		name := fmt.Sprintf("%dx%d_%dx%d", c.cw, c.ch, c.gw, c.gh)
		if !ok {
			t.Errorf("%s: layout off", name)
			continue
		}
		if l.canvas != [4]float32{0, 0, 1920, 1080} || l.game != c.game {
			t.Errorf("%s: canvas %v game %v, want 0,0,1920,1080 and %v", name, l.canvas, l.game, c.game)
		}
		sw := c.game[0]
		if l.leftStrip != [4]float32{0, 0, sw, 1080} || l.rightStrip != [4]float32{1920 - sw, 0, sw, 1080} {
			t.Errorf("%s: strips %v %v", name, l.leftStrip, l.rightStrip)
		}
		m := (sw - 224) / 2
		if l.left != [4]float32{m, 0, 224, 1080} || l.right != [4]float32{1920 - sw + m, 0, 224, 1080} {
			t.Errorf("%s: columns %v %v", name, l.left, l.right)
		}
		// The columns never reach the game rect.
		if l.left[0]+l.left[2] > l.game[0] || l.right[0] < l.game[0]+l.game[2] {
			t.Errorf("%s: columns %v %v overlap the game %v", name, l.left, l.right, l.game)
		}
		// A watch window does not move them.
		sys.setWatchWindowGame(50)
		sys.fitWatchGameRect(16.0 / 9.0)
		if l2, ok := sys.borderStrips(lc, 224, 240); !ok || l2 != l {
			t.Errorf("%s: watching moved the strips: %+v", name, l2)
		}
		sys.clearWatchWindow()
		// Strips narrower than minstrip: off.
		if _, ok := sys.borderStrips(lc, 224, sw+1); ok {
			t.Errorf("%s: layout on with a minstrip wider than the strip", name)
		}
	}
	// No border, or no room beside the game: off.
	initPresentation(640, 480, 0, 0)
	if _, ok := sys.borderStrips(lc, 224, 240); ok {
		t.Error("unbordered: layout on")
	}
	initPresentation(1440, 1080, 1440, 1080)
	if _, ok := sys.borderStrips(lc, 224, 0); ok {
		t.Error("game as wide as the canvas: layout on")
	}
	// A column wider than its strip is the strip.
	initPresentation(960, 720, 1280, 720)
	if l, ok := sys.borderStrips(lc, 300, 0); !ok || l.left != l.leftStrip {
		t.Errorf("wide column: %v in %v", l.left, l.leftStrip)
	}
}
