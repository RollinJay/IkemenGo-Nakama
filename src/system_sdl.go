package main

import (
	"fmt"
	"image"
	"image/draw"
	"math"
	"runtime"

	"github.com/veandco/go-sdl2/sdl"
)

type Window struct {
	*sdl.Window
	title           string
	x, y, w, h      int
	fullscreen      bool
	closeflag       bool
	focused         bool
	renderingPaused bool // for Android Activity resume behavior
}

func (s *System) newWindow(w, h int) (*Window, error) {
	var err error
	var window *sdl.Window
	var x, y int32
	var w2, h2 int32 = int32(w), int32(h)
	var fullscreen bool

	if runtime.GOOS == "android" {
		// Get the proper flag for the window type we need to create
		renderName := gfx.GetName()
		var windowFlags sdl.WindowFlags
		if renderName == "OpenGL ES 3.2" {
			windowFlags |= sdl.WINDOW_OPENGL
		} else {
			windowFlags |= sdl.WINDOW_VULKAN
		}
		// On Android, we MUST use 0,0 or SDL ignores it anyway,
		// but flags are the critical part.
		window, err = sdl.CreateWindow(
			s.cfg.Config.WindowTitle,
			sdl.WINDOWPOS_UNDEFINED,
			sdl.WINDOWPOS_UNDEFINED,
			0, 0, // Android ignores these and uses screen size
			sdl.WINDOW_SHOWN|windowFlags|sdl.WINDOW_FULLSCREEN,
		)

		if err != nil {
			return nil, fmt.Errorf("failed to create window: %w", err)
		}
		fullscreen = true
	} else if runtime.GOOS == "ios" {
		// Once again on iOS, flags are the critical part.
		mode, err := sdl.GetDesktopDisplayMode(0)
		window, err = sdl.CreateWindow(
			s.cfg.Config.WindowTitle,
			sdl.WINDOWPOS_UNDEFINED,
			sdl.WINDOWPOS_UNDEFINED,
			mode.W, mode.H,
			sdl.WINDOW_SHOWN|sdl.WINDOW_VULKAN|sdl.WINDOW_FULLSCREEN|sdl.WINDOW_ALLOW_HIGHDPI|sdl.WINDOW_BORDERLESS,
		)
		if err != nil {
			return nil, fmt.Errorf("failed to create window: %w", err)
		}
		fullscreen = true
	} else {

		var windowFlags sdl.WindowFlags = sdl.WINDOW_INPUT_FOCUS

		// 1. INITIALIZATION & HINTS
		chk(sdl.Init(sdl.INIT_AUDIO | sdl.INIT_VIDEO | sdl.INIT_JOYSTICK | sdl.INIT_EVENTS | sdl.INIT_GAMECONTROLLER | sdl.INIT_HAPTIC | sdl.INIT_TIMER))

		// 2. DISPLAY MODE (The Crash Point)
		var desktopW, desktopH int32
		mode, err := sdl.GetDesktopDisplayMode(0)
		if err != nil {
			return nil, fmt.Errorf("failed to obtain primary monitor")
		}
		desktopW, desktopH = mode.W, mode.H

		// 3. CALCULATION
		_, forceWindowed := sys.cmdFlags["-windowed"]
		fullscreen := s.cfg.Video.Fullscreen && !forceWindowed

		// Override default sizes if config specifies
		if sys.cfg.Video.WindowWidth > 0 || sys.cfg.Video.WindowHeight > 0 {
			w2, h2 = int32(sys.cfg.Video.WindowWidth), int32(sys.cfg.Video.WindowHeight)
		} else if !fullscreen && s.borderConfigured() {
			// A border canvas larger than the display (1080p Bordered on a
			// 1366x768 laptop) opens a window that fits: the canvas itself
			// keeps its size, only the last blit scales.
			if b, err := sdl.GetDisplayUsableBounds(0); err == nil {
				if nw, nh, changed := borderWindowSize(w2, h2, b.W, b.H); changed {
					LogMessage("Border canvas %dx%d does not fit the display (%dx%d usable); window %dx%d%s", w2, h2, b.W, b.H, nw, nh, borderFitHint(w2, h2, b.W, b.H))
					w2, h2 = nw, nh
				}
			}
		}

		x, y = (desktopW-w2)/2, (desktopH-h2)/2

		// 4. RENDERER PROFILE SETUP
		renderName := gfx.GetName()
		if renderName == "OpenGL ES 3.2" {
			sdl.GLSetAttribute(sdl.GL_CONTEXT_PROFILE_MASK, sdl.GL_CONTEXT_PROFILE_ES)
			sdl.GLSetAttribute(sdl.GL_CONTEXT_MAJOR_VERSION, 3)
			sdl.GLSetAttribute(sdl.GL_CONTEXT_MINOR_VERSION, 2)
			sdl.GLSetAttribute(sdl.GL_ALPHA_SIZE, 0)
			sdl.GLSetAttribute(sdl.GL_DEPTH_SIZE, 24)
			windowFlags |= sdl.WINDOW_OPENGL
		} else if renderName == "OpenGL 3.3" {
			sdl.GLSetAttribute(sdl.GL_CONTEXT_PROFILE_MASK, sdl.GL_CONTEXT_PROFILE_CORE)
			sdl.GLSetAttribute(sdl.GL_CONTEXT_MAJOR_VERSION, 3)
			sdl.GLSetAttribute(sdl.GL_CONTEXT_MINOR_VERSION, 3)
			sdl.GLSetAttribute(sdl.GL_CONTEXT_FORWARD_COMPATIBLE_FLAG, 1)
			sdl.GLSetAttribute(sdl.GL_DOUBLEBUFFER, 1)
			// Only load debug context if we will use it, so we avoid useless overhead
			if sys.cfg.Video.RendererDebugMode {
				sdl.GLSetAttribute(sdl.GL_CONTEXT_FLAGS, sdl.GL_CONTEXT_DEBUG_FLAG)
			}
			windowFlags |= sdl.WINDOW_OPENGL
		} else {
			windowFlags |= sdl.WINDOW_VULKAN
		}

		// 5. WINDOW CREATION
		if fullscreen {
			windowFlags |= sdl.WINDOW_FULLSCREEN_DESKTOP
		}
		windowFlags |= sdl.WINDOW_SHOWN
		if !s.cfg.Video.Borderless {
			windowFlags |= sdl.WINDOW_RESIZABLE
		} else {
			windowFlags |= sdl.WINDOW_BORDERLESS
		}

		window, err = sdl.CreateWindow(s.cfg.Config.WindowTitle, x, y, w2, h2, windowFlags)
		if err != nil {
			return nil, fmt.Errorf("failed to create window: %w", err)
		}

		// 6. POST-CREATION ATTRIBUTES
		window.SetResizable(true)
		if fullscreen {
			window.SetPosition(0, 0)
			if s.cfg.Video.Borderless {
				window.SetBordered(false)
				window.SetSize(desktopW, desktopH)
			}
			sdl.ShowCursor(sdl.DISABLE)
		} else {
			window.SetBordered(!s.cfg.Video.Borderless)
			window.SetSize(w2, h2)
			sdl.ShowCursor(sdl.ENABLE)
			if s.cfg.Video.WindowCentered {
				window.SetPosition(x, y)
			}
		}
	}

	for i := range input.controllers {
		input.controllerstate[i] = &ControllerState{Buttons: make(map[sdl.GameControllerButton]byte)}
	}

	return &Window{
		Window:          window,
		title:           s.cfg.Config.WindowTitle,
		x:               int(x),
		y:               int(y),
		w:               w,
		h:               h,
		fullscreen:      fullscreen,
		closeflag:       false,
		focused:         true,
		renderingPaused: false,
	}, nil
}

func (w *Window) SwapBuffers() {
	w.Window.GLSwap()
}

func (w *Window) imageToSurface(img image.Image) (*sdl.Surface, error) {
	bounds := img.Bounds()

	rgba := image.NewRGBA(bounds)
	draw.Draw(rgba, bounds, img, bounds.Min, draw.Src)

	var format uint32 = uint32(sdl.PIXELFORMAT_ABGR8888)

	surface, err := sdl.CreateRGBSurfaceWithFormat(
		0,
		int32(bounds.Dx()),
		int32(bounds.Dy()),
		32,
		format,
	)
	if err != nil {
		return nil, err
	}

	// 4. Lock the surface, copy data, and unlock
	if err := surface.Lock(); err != nil {
		surface.Free()
		return nil, err
	}

	// Copy the pixel data from the Go image (rgba.Pix) to the SDL surface (surface.Pixels())
	copy(surface.Pixels(), rgba.Pix)

	surface.Unlock()
	return surface, nil
}

func (w *Window) SetIcon(icon []image.Image) {
	if surface, err := w.imageToSurface(icon[0]); err == nil {
		w.Window.SetIcon(surface)
	}
}

func (w *Window) SetSwapInterval(interval int) {
	gfx.SetVSync(interval)
}

func (w *Window) GetSize() (int, int) {
	w2, h2 := w.Window.GetSize()
	return int(w2), int(h2)
}

// Calculates a position and size for the viewport to fill the window while centered (see render_gl.go)
// Returns x, y, width, height respectively
func (w *Window) GetScaledViewportSize() (int32, int32, int32, int32) {
	x, y, width, height, _ := w.ScaledViewport()
	return x, y, width, height
}

// borderWindowSize is the window size for a canvas of cw x ch on a display
// whose usable area is uw x uh: the canvas when it fits, else half of it,
// else the largest size of the canvas's aspect that fits.
func borderWindowSize(cw, ch, uw, uh int32) (w, h int32, changed bool) {
	if uw <= 0 || uh <= 0 || cw <= 0 || ch <= 0 || (cw <= uw && ch <= uh) {
		return cw, ch, false
	}
	if cw/2 <= uw && ch/2 <= uh {
		return cw / 2, ch / 2, true
	}
	w, h = uw, int32(int64(uw)*int64(ch)/int64(cw))
	if h > uh {
		w, h = int32(int64(uh)*int64(cw)/int64(ch)), uh
	}
	return Max(1, w), Max(1, h), true
}

// borderFitCanvases are the bordered canvases the stock screenpack and HDBZ
// offer, largest first.
var borderFitCanvases = [][2]int32{
	{2560, 1440}, {1920, 1200}, {1920, 1080}, {1600, 900}, {1280, 720}, {960, 540},
}

// borderFitHint ends the log line for a border canvas cw x ch that does not
// fit the usable display area uw x uh: the largest smaller canvas from
// borderFitCanvases that fits, which is pixel exact there. It is empty when
// none fits (the canvas is already the smallest one, or the display is tiny),
// so the log does not suggest the setting that is already in use.
func borderFitHint(cw, ch, uw, uh int32) string {
	for _, c := range borderFitCanvases {
		w, h := c[0], c[1]
		if w > uw || h > uh || w > cw || h > ch || (w == cw && h == ch) {
			continue
		}
		if w*9 == h*16 {
			return fmt.Sprintf(" (use %dp Bordered, a %dx%d canvas, for pixel-exact output)", h, w, h)
		}
		return fmt.Sprintf(" (use a %dx%d bordered canvas for pixel-exact output)", w, h)
	}
	return ""
}

// integerViewport centres the canvas in the window at the largest whole
// multiple of its size that fits (Border.IntegerScale). ok is false when not
// even 1x fits, and the caller fits the canvas to the window instead.
func integerViewport(winW, winH, canvasW, canvasH int32) (x, y, w, h int32, ok bool) {
	if winW <= 0 || winH <= 0 || canvasW <= 0 || canvasH <= 0 {
		return 0, 0, 0, 0, false
	}
	k := Min(winW/canvasW, winH/canvasH)
	if k < 1 {
		return 0, 0, 0, 0, false
	}
	w, h = canvasW*k, canvasH*k
	return (winW - w) / 2, (winH - h) / 2, w, h, true
}

// ScaledViewport is GetScaledViewportSize, and whether the canvas is scaled
// by a whole multiple (Border.IntegerScale), which the renderers' last pass
// draws with nearest filtering so that it stays pixel exact.
func (w *Window) ScaledViewport() (int32, int32, int32, int32, bool) {
	winWidth, winHeight := w.GetDrawablePixelSize() //w.GetSize()
	_, vulkan := gfx.(*Renderer_VK)
	return sys.scaledViewportIn(winWidth, winHeight, keyboardCover.Load(), !vulkan)
}

// scaledViewportIn is ScaledViewport for a drawable of winWidth x
// winHeight pixels whose bottom cover pixels the on-screen keyboard covers;
// coverFromBottom is true where the viewport's y counts from the bottom.
func (s *System) scaledViewportIn(winWidth, winHeight, cover int32, coverFromBottom bool) (int32, int32, int32, int32, bool) {
	// The game fits in the part of the window the on-screen keyboard leaves
	// (Android). OpenGL counts the viewport's y from the bottom, so the game
	// moves up by the keyboard's height; Vulkan counts it from the top, where
	// that part already starts.
	var bottom int32
	if cover > 0 && cover < winHeight {
		winHeight -= cover
		if coverFromBottom {
			bottom = cover
		}
	}

	// A bordered canvas snapped to a whole multiple of its size: before the
	// KeepAspect early return, which would otherwise skip it.
	if s.borderConfigured() && s.cfg.Video.Border.IntegerScale {
		if x, y, iw, ih, ok := integerViewport(winWidth, winHeight,
			s.presentation.canvas[2], s.presentation.canvas[3]); ok {
			return x, y + bottom, iw, ih, true
		}
	}

	// If aspect ratio should not be kept, just return full window
	if !s.cfg.Video.KeepAspect {
		return 0, bottom, int32(winWidth), int32(winHeight), false
	}

	var x, y, resizedWidth, resizedHeight int32 = 0, 0, int32(winWidth), int32(winHeight)

	// Select stage or default aspect ratio. With a border canvas the window shows
	// the whole canvas, so keep the canvas aspect instead of the fight aspect.
	aspectGame := s.getCurrentAspect()
	if s.presentationEnabled() {
		aspectGame = CalculateAspect(s.presentation.canvas[2], s.presentation.canvas[3])
	}
	aspectWindow := float32(winWidth) / float32(winHeight)

	// Keep aspect ratio
	if aspectWindow > aspectGame {
		// Window is wider: black bars on sides
		resizedHeight = int32(winHeight)
		resizedWidth = int32(float32(resizedHeight) * aspectGame)
		x = (int32(winWidth) - resizedWidth) / 2
		y = 0
	} else {
		// Window is taller: black bars on top and bottom
		resizedWidth = int32(winWidth)
		resizedHeight = int32(float32(resizedWidth) / aspectGame)
		x = 0
		y = (int32(winHeight) - resizedHeight) / 2
	}

	return x, y + bottom, resizedWidth, resizedHeight, false
}

func (w *Window) SetClipboardString(s string) bool {
	return sdl.SetClipboardText(s) == nil
}

func (w *Window) GetClipboardString() string {
	s, err := sdl.GetClipboardText()
	if err != nil {
		return ""
	}
	return s
}

func (w *Window) toggleFullscreen() {
	if w.fullscreen {
		w.Window.SetFullscreen(0)
		w.Window.SetBordered(!sys.cfg.Video.Borderless)
		w.Window.SetSize(int32(w.w), int32(w.h))
		if runtime.GOOS != "android" && sys.cfg.Video.WindowCentered {
			displayIndex, err := w.Window.GetDisplayIndex()
			if err != nil {
				displayIndex = 0 // default to primary monitor if we have no success
			}
			w.Window.SetPosition(sdl.WINDOWPOS_CENTERED_MASK|int32(displayIndex), sdl.WINDOWPOS_CENTERED_MASK|int32(displayIndex))
		}
		sdl.ShowCursor(sdl.ENABLE)
	} else {
		x2, y2 := w.Window.GetPosition()
		w2, h2 := w.Window.GetSize()

		w.x, w.y = int(x2), int(y2)
		w.w, w.h = int(w2), int(h2)

		w.Window.SetBordered(!sys.cfg.Video.Borderless)
		w.Window.SetFullscreen(uint32(sdl.WINDOW_FULLSCREEN_DESKTOP))
		sdl.ShowCursor(sdl.DISABLE)
	}
	if sys.cfg.Video.VSync != -1 {
		sdl.GLSetSwapInterval(sys.cfg.Video.VSync)
	}
	w.fullscreen = !w.fullscreen
}

func convertI16toI8(val int16) (converted int8) {
	const INT16_MAX float32 = 32768.0
	const INT8_MAX float32 = 128.0
	if val < 0 {
		return int8((float32(val) / INT16_MAX) * INT8_MAX)
	} else {
		return int8((float32(val) / (INT16_MAX - 1)) * (INT8_MAX - 1))
	}
}

// Zero out controller state and ensure maps stay allocated so stale values do not leak between devices.
func resetControllerState(idx int) {
	if idx < 0 || idx >= len(input.controllerstate) {
		return
	}
	if input.controllerstate[idx] == nil {
		input.controllerstate[idx] = &ControllerState{Buttons: make(map[sdl.GameControllerButton]byte)}
	}
	input.controllerstate[idx].Axes = [6]int8{}
	for k := range input.controllerstate[idx].Buttons {
		delete(input.controllerstate[idx].Buttons, k)
	}
	input.controllerstate[idx].HasRumble = false
}

// Helper to find the array index based on the SDL Instance ID
func findControllerIndex(instanceID sdl.JoystickID) int {
	for i, ctrl := range input.controllers {
		if ctrl != nil {
			// We need to check the Joystick associated with the GameController
			if joy := ctrl.Joystick(); joy != nil {
				if joy.InstanceID() == instanceID {
					return i
				}
			}
		}
	}
	return -1
}

// Finds the first free slot in the controller array.
func findFreeControllerSlot() int {
	for i, ctrl := range input.controllers {
		if ctrl == nil {
			return i
		}
	}
	return -1
}

// Open the SDL device index and attach it to the first available slot.
func attachController(deviceIndex int) {
	controller := sdl.GameControllerOpen(deviceIndex)
	if controller == nil {
		return
	}

	// If SDL reuses an existing instance ID, reuse its slot; otherwise, pick the first free one.
	slot := findControllerIndex(controller.Joystick().InstanceID())
	if slot == -1 {
		slot = findFreeControllerSlot()
	}

	if slot == -1 {
		controller.Close()
		return
	}

	input.controllers[slot] = controller
	resetControllerState(slot)
	input.controllerstate[slot].HasRumble = controller.HasRumble()
}

func (w *Window) UpdateDebugFPS() {
	// Capture current tick and ticks-per-second
	now := sdl.GetPerformanceCounter()
	freq := float64(sdl.GetPerformanceFrequency())

	// The first call has no previous time, so just remember "now" and wait
	if sys.gameFPSprevcount == 0 {
		sys.gameFPSprevcount = now
		return
	}

	// Time since we last updated the FPS
	dt := float64(now-sys.gameFPSprevcount) / freq
	sys.gameFPSprevcount = now
	if dt <= 0 {
		return
	}

	// What this one interval was worth, with no smoothing
	instant := float32(1.0 / dt)

	// Smooth the value over about the last second
	// More time passed: trust the new reading more
	const tau = 1.0 / 3.0
	a := float32(1 - math.Exp(-dt/tau))

	// The average starts from the instant value
	if sys.gameFPS <= 0 {
		sys.gameFPS = instant
		return
	}

	// Mix the new reading into the displayed average
	sys.gameFPS += (instant - sys.gameFPS) * a
}

func (w *Window) pollEvents() {
	for event := sdl.PollEvent(); event != nil; event = sdl.PollEvent() {
		switch t := event.(type) {
		case sdl.CommonEvent:
			// Android Vulkan behavior (Activity background/resume)
			switch t.Type {
			case sdl.APP_WILLENTERBACKGROUND:
			case sdl.APP_DIDENTERBACKGROUND:
				if rvk, ok := gfx.(*Renderer_VK); ok {
					rvk.Await()
					w.renderingPaused = true
				}
			case sdl.APP_DIDENTERFOREGROUND:
				if rvk, ok := gfx.(*Renderer_VK); ok {
					rvk.RecreateSurfaceAndSwapchain()
					rvk.surfaceLost = false
				}
			}
		case sdl.ControllerAxisEvent:
			// FIX: Map Instance ID (t.Which) to Array Index
			if idx := findControllerIndex(t.Which); idx != -1 {
				input.controllerstate[idx].Axes[t.Axis] = convertI16toI8(t.Value)
			}
		case sdl.ControllerButtonEvent:
			// FIX: Map Instance ID (t.Which) to Array Index
			if idx := findControllerIndex(t.Which); idx != -1 {
				input.controllerstate[idx].Buttons[t.Button] = byte(t.State)
			}
		case sdl.QuitEvent:
			w.closeflag = true
		case sdl.KeyboardEvent:
			key := t.Keysym.Sym
			if key == sdl.K_AC_BACK && runtime.GOOS == "android" {
				// Android's Back button, which the game keeps (main.go), works as Escape.
				key = KeyEscape
			}
			if t.State == sdl.PRESSED {
				OnKeyPressed(key, t.Keysym.Mod)
			} else if t.State == sdl.RELEASED {
				OnKeyReleased(key, t.Keysym.Mod)
			}
		case sdl.WindowEvent:
			switch t.Event {
			case sdl.WINDOWEVENT_EXPOSED:
				renderName := gfx.GetName()
				if renderName == "OpenGL 3.3" {
					gfx.EndFrame()
					w.SwapBuffers()
				}
			case sdl.WINDOWEVENT_CLOSE:
				w.closeflag = true
			case sdl.WINDOWEVENT_FOCUS_GAINED:
				w.focused = true
			case sdl.WINDOWEVENT_FOCUS_LOST:
				w.focused = false
			}
		case sdl.TextInputEvent:
			if len(t.Text) > 0 {
				OnTextEntered(t.Text)
			}
		case sdl.JoyDeviceAddedEvent:
			attachController(int(t.Which))
		case sdl.JoyDeviceRemovedEvent:
			// FIX: Map Instance ID (t.Which) to Array Index
			if idx := findControllerIndex(t.Which); idx != -1 {
				if controller := input.controllers[idx]; controller != nil {
					touch := isTouchControls(controller)
					controller.Close()
					input.controllers[idx] = nil // Clear the reference
					resetControllerState(idx)
					if touch {
						packControllers(idx)
					}
				}
			}
		}
	}
}

// touchControlsName is the name the Android and iOS apps give the controller
// their on-screen buttons play as (third_party/ikemen-droid's
// ControllerOverlay, third_party/ikemen-ios's TouchOverlayView).
const touchControlsName = "IKEMEN Touch Controls"

// isTouchControls reports whether c is the controller the app's on-screen
// buttons play as.
func isTouchControls(c *sdl.GameController) bool {
	if c == nil {
		return false
	}
	joy := c.Joystick()
	return joy != nil && joy.Name() == touchControlsName
}

// packControllers moves the controllers in the slots from from on down, in
// order, to fill the free ones. The Android and iOS apps remove their
// on-screen buttons' controller when a real one connects, which then takes
// their slot, and so their player, instead of the next one.
func packControllers(from int) {
	next := from
	for i := from; i < len(input.controllers); i++ {
		if input.controllers[i] == nil {
			continue
		}
		if i != next {
			input.controllers[next], input.controllers[i] = input.controllers[i], nil
			input.controllerstate[next], input.controllerstate[i] = input.controllerstate[i], input.controllerstate[next]
			resetControllerState(i)
		}
		next++
	}
}

func (w *Window) shouldClose() bool {
	return w.closeflag
}

func (w *Window) Focused() bool {
	return w.focused
}

func (w *Window) Close() {
	if w.Window != nil {
		w.Window.Destroy()
		w.Window = nil
	}
	sdl.Quit()
}
