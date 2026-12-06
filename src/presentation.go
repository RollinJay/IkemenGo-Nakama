package main

import "math"

// presentationGeometry holds render-only layout information for the optional
// widescreen border/presentation canvas. It must never be part of
// SystemStateVars because changing it cannot affect deterministic gameplay.
type presentationGeometry struct {
	canvas [4]int32 // physical presentation canvas, normally [0,0,W,H]
	game   [4]int32 // physical game viewport inside canvas
	origin [2]int32 // current top-left render origin in canvas coordinates
	// The configured game resolution (Video.GameWidth/GameHeight), which
	// the fight aspect is based on in bordered modes: the canvas around it
	// is render-only and never changes the fight (fightBaseAspect).
	baseGame [2]int32
	// Where Lua screens draw between fights with a configured border
	// (refreshDraw): the game rect, or the canvas for the lobby.
	surface presentationSurface
	// Set while refreshDraw flushes bordered menu draws: they resolve
	// their aspect state to the surface they are flushed on.
	resolveAtFlush bool
}

type presentationSurface int

const (
	surfaceGame presentationSurface = iota
	surfaceCanvas
)

// menuInGameRect reports whether Lua screens draw in the game rect inside
// the border (refreshDraw): a border is configured, the lobby has not taken
// the canvas, and no watch window is set.
func (s *System) menuInGameRect() bool {
	return s.borderConfigured() && s.presentation.surface == surfaceGame && !s.watchWindow.active
}

// resetPresentationSurfaceForMatch puts Lua screens back in the game rect
// (surfaceGame) when a match starts that is not watched in the lobby's
// window. The lobby sets the canvas surface for its room and restores it
// itself (lobby.f_withSurface); this is the engine's backstop for a path
// that left it set, so that the screens after a match never spread over
// the whole canvas. A watched match keeps the lobby's surface: the room
// goes on around it.
func (s *System) resetPresentationSurfaceForMatch() {
	if !s.watchWindow.active {
		s.presentation.surface = surfaceGame
	}
}

// idleSurfaceRect is the rect Lua screens draw in (refreshDraw), in canvas
// pixels: the game rect when menuInGameRect, else the canvas, which is the
// game size itself without a border. scrrect stays the canvas between
// frames either way: the renderers size the FBO and frame from it.
func (s *System) idleSurfaceRect() [4]int32 {
	if s.menuInGameRect() {
		return s.presentation.game
	}
	return s.presentation.canvas
}

// presentationEnabled reports whether the game renders into its own viewport
// inside the canvas: a configured border, or the lobby's watch window
// (watch_window.go), which reuses the border path at runtime.
func (s *System) presentationEnabled() bool {
	if s == nil {
		return false
	}
	return s.borderConfigured() || s.watchWindow.active
}

// borderConfigured reports whether the config sets a border canvas.
func (s *System) borderConfigured() bool {
	if s == nil {
		return false
	}
	return s.cfg.Video.Border.Enabled && s.cfg.Video.Border.Width > 0 && s.cfg.Video.Border.Height > 0
}

func (s *System) presentationCanvasSize(gameW, gameH int32) (int32, int32) {
	if s.borderConfigured() {
		return Max(1, s.cfg.Video.Border.Width), Max(1, s.cfg.Video.Border.Height)
	}
	return Max(1, gameW), Max(1, gameH)
}

// configurePresentation computes the physical canvas and game viewport. The
// game is centered by default; offsets are additive and intentionally allowed
// to move the viewport partially outside the canvas for custom layouts.
func (s *System) configurePresentation(gameW, gameH int32) {
	canvasW, canvasH := s.presentationCanvasSize(gameW, gameH)
	gw, gh := Max(1, gameW), Max(1, gameH)

	// Keep the requested game resolution intact when it fits. If a custom
	// border is smaller than the game, scale the physical viewport down while
	// preserving the game aspect so the render surface still fits the canvas.
	if gw > canvasW || gh > canvasH {
		if s.borderConfigured() {
			LogMessage("Border canvas %dx%d is smaller than the game %dx%d; the game is scaled down to fit", canvasW, canvasH, gw, gh)
		}
		scale := Min(float32(canvasW)/float32(gw), float32(canvasH)/float32(gh))
		gw = Max(1, int32(float32(gw)*scale))
		gh = Max(1, int32(float32(gh)*scale))
	}

	x := (canvasW-gw)/2 + s.cfg.Video.Border.GameOffsetX
	y := (canvasH-gh)/2 + s.cfg.Video.Border.GameOffsetY

	s.presentation.canvas = [4]int32{0, 0, canvasW, canvasH}
	s.presentation.game = [4]int32{x, y, gw, gh}
	s.presentation.baseGame = [2]int32{Max(1, gameW), Max(1, gameH)}
	s.presentation.origin = [2]int32{0, 0}
}

// fightBaseAspect is the aspect a fight defaults to (FightAspect 0,0, or a
// stage aspect with no stage localcoord): the screen's. With a border canvas
// that is the configured game resolution, not the canvas: between frames
// scrrect is the canvas (16:9 around a 4:3 game), and a fight based on it
// would be squashed into the 4:3 game rect, see more of the stage, and
// compute other camera bounds than an unbordered peer with the same
// GameWidth/GameHeight (netplay compares only those).
func (s *System) fightBaseAspect() float32 {
	if s.borderConfigured() && s.presentation.baseGame[0] > 0 && s.presentation.baseGame[1] > 0 {
		return CalculateAspect(s.presentation.baseGame[0], s.presentation.baseGame[1])
	}
	return s.getMotifAspect()
}

func (s *System) presentationGameRect() [4]int32 {
	if s == nil || s.presentation.game[2] <= 0 || s.presentation.game[3] <= 0 {
		return s.scrrect
	}
	return s.presentation.game
}

func (s *System) renderViewport() [4]int32 {
	return [4]int32{s.presentation.origin[0], s.presentation.origin[1], s.scrrect[2], s.scrrect[3]}
}

func (s *System) outerRenderState() drawAspectState {
	return aspectStateForSize(s.presentation.canvas[2], s.presentation.canvas[3])
}

type renderSurfaceState struct {
	scrrect [4]int32
	origin  [2]int32
	aspect  drawAspectState
}

func (s *System) captureRenderSurfaceState() renderSurfaceState {
	return renderSurfaceState{
		scrrect: s.scrrect,
		origin:  s.presentation.origin,
		aspect:  s.captureAspectState(),
	}
}

func (s *System) beginRenderSurface(rect [4]int32, aspect drawAspectState) {
	s.scrrect = [4]int32{0, 0, rect[2], rect[3]}
	s.presentation.origin = [2]int32{rect[0], rect[1]}
	s.restoreAspectState(aspect)
	if gfx != nil {
		gfx.SetViewport(rect[0], rect[1], rect[2], rect[3])
	}
	// TTF fonts already refresh their resolution per draw (Fnt.DrawTtf).
}

func (s *System) restoreRenderSurface(st renderSurfaceState) {
	s.scrrect = st.scrrect
	s.presentation.origin = st.origin
	s.restoreAspectState(st.aspect)
	if gfx != nil {
		viewport := [4]int32{st.origin[0], st.origin[1], st.scrrect[2], st.scrrect[3]}
		gfx.SetViewport(viewport[0], viewport[1], viewport[2], viewport[3])
	}
}

func (s *System) borderGameX() int32 {
	return s.presentation.game[0]
}

func (s *System) borderGameY() int32 {
	return s.presentation.game[1]
}

func (s *System) borderGameWidth() int32 {
	return s.presentation.game[2]
}

func (s *System) borderGameHeight() int32 {
	return s.presentation.game[3]
}

// canvasPixelsToLocal converts a rectangle in canvas pixels to a
// localcoord's units: the inverse of watchWindowPixels, the way elements of
// that localcoord are placed on a canvas of that size. On a 16:9 canvas a
// 16:9 localcoord spans it exactly.
func canvasPixelsToLocal(px [4]int32, localcoord [2]int32, canvasW, canvasH int32) [4]float32 {
	lx, ly := float32(localcoord[0]), float32(localcoord[1])
	if lx <= 0 || ly <= 0 {
		lx, ly = 320, 240
	}
	v := lx
	if lx*3 > ly*4 {
		v = ly * 4 / 3
	}
	localScale := v / 320
	offsetX := localcoordOffsetX(float64(lx), float64(v))
	st := aspectStateForSize(Max(1, canvasW), Max(1, canvasH))
	x := (float32(px[0])/st.widthScale - offsetX - (st.gameWidth-320)/2) * localScale
	y := (float32(px[1])/st.heightScale - (st.gameHeight - 240)) * localScale
	w := float32(px[2]) / st.widthScale * localScale
	h := float32(px[3]) / st.heightScale * localScale
	return [4]float32{x, y, w, h}
}

// borderStripLayout is where a layout for the side strips of a configured
// border goes, in a localcoord's units (canvasPixelsToLocal): the canvas,
// the configured game rect, the strips left and right of it (full canvas
// height), and in each strip a column columnWidth wide, centered in it
// (the whole strip when the strip is narrower, or columnWidth is 0).
type borderStripLayout struct {
	canvas, game          [4]float32
	leftStrip, rightStrip [4]float32
	left, right           [4]float32
}

// borderStrips lays out the side strips for a localcoord. ok is false
// without a configured border, or when a strip is narrower than minStrip
// units: a preset with no room beside the game (or one that leaves only a
// sliver) keeps the screen's ordinary layout.
func (s *System) borderStrips(localcoord [2]int32, columnWidth, minStrip float32) (l borderStripLayout, ok bool) {
	if !s.borderConfigured() {
		return l, false
	}
	cw, ch := s.presentation.canvas[2], s.presentation.canvas[3]
	l.canvas = canvasPixelsToLocal(s.presentation.canvas, localcoord, cw, ch)
	l.game = canvasPixelsToLocal(s.borderConfiguredGameRect(), localcoord, cw, ch)
	// Rounded to 1/1000 of a unit: 1920 / 2560 * 320 must be 240, not
	// 239.99998, against a minstrip of 240.
	round := func(r [4]float32) [4]float32 {
		for i := range r {
			r[i] = float32(math.Round(float64(r[i])*1000) / 1000)
		}
		return r
	}
	l.canvas, l.game = round(l.canvas), round(l.game)
	top, height := l.canvas[1], l.canvas[3]
	l.leftStrip = [4]float32{l.canvas[0], top, l.game[0] - l.canvas[0], height}
	gameRight := l.game[0] + l.game[2]
	l.rightStrip = [4]float32{gameRight, top, l.canvas[0] + l.canvas[2] - gameRight, height}
	column := func(strip [4]float32) [4]float32 {
		w := columnWidth
		if w <= 0 || w > strip[2] {
			w = strip[2]
		}
		return [4]float32{strip[0] + (strip[2]-w)/2, strip[1], w, strip[3]}
	}
	l.left, l.right = column(l.leftStrip), column(l.rightStrip)
	if l.leftStrip[2] <= 0 || l.rightStrip[2] <= 0 || l.leftStrip[2] < minStrip || l.rightStrip[2] < minStrip {
		return l, false
	}
	return l, true
}
