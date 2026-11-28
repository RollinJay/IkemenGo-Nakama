package main

import (
	"reflect"
	"testing"

	"gopkg.in/ini.v1"
)

// The Android and iOS apps get the same commands for the on-screen buttons
// (touchControlsUpdate, src/touch_glyphs_mobile.go, shared by both), and
// read them alike. These tests follow a screenpack set up as HDBZ's is
// through to what each app makes of it, as the apps' own code reads it.

// hdbzTouchControls is HDBZ's [Touch Controls]: the punches, the kicks, the
// taunt (s, IKEMEN's Start) in D's place and HDBZ's Start (m, IKEMEN's menu
// button), on a Vewlix-style panel, with its own round glyphs first.
const hdbzTouchControls = `[Touch Controls]
buttons = a, b, c, x, y, z, s, m
start.slot = d
glyph.s = ^TAUNT, ^S
layout = vewlix
panel.top = x, y, z, d
panel.bottom = a, b, c, w
glyph.x = ^TLP, ^LP, ^X
glyph.y = ^TMP, ^MP, ^Y
glyph.z = ^THP, ^HP, ^Z
glyph.a = ^TLK, ^LK, ^A
glyph.b = ^TMK, ^MK, ^B
glyph.c = ^THK, ^HK, ^C
glyph.m = ^TSTART, ^MENU, ^M
glyph.w = ^TTAG, ^TAG, ^W
glyph.d = ^TAST, ^AST, ^D
`

// screenpackTouchControls is [Touch Controls] as loadMotif makes it: the
// built-in motif's, then the screenpack's keys over it.
func screenpackTouchControls(t *testing.T, screenpack string) TouchControlsProperties {
	t.Helper()
	m := Motif{TouchControls: defaultTouchControls(t)}
	f, err := LoadINIText(preprocessINIContent(NormalizeNewlines(screenpack)), ini.LoadOptions{
		InsensitiveSections: true, SkipUnrecognizableLines: true, PreserveSurroundedQuote: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	sec, err := f.GetSection("Touch Controls")
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range sec.Keys() {
		if err := assignField(&m, parseQueryPath("touch_controls."+key.Name()), key.Value(), ""); err != nil {
			t.Fatalf("%s: %v", key.Name(), err)
		}
	}
	return m.TouchControls
}

// appButtons reads appMsgTouchButtons' parameter as both apps do
// (ControllerOverlay.setButtonsShown, TouchOverlayView setButtonsShown:):
// the buttons shown, the grid button whose place Start takes (-1 for none)
// and the layout.
func appButtons(msg int) (set, slot, layout int) {
	slot = (msg>>10)&0xF - 1
	layout = int(uint32(msg) >> 16 & 0xF)
	if layout == 0 {
		layout = touchLayoutClassic
		if msg&touchLayoutGrid != 0 {
			layout = touchLayoutGridID
		}
	} else if layout > len(touchLayouts) {
		layout = touchLayoutClassic
	}
	set = msg & touchButtonsAll
	if slot >= touchGridButtons || (slot >= 0 && set&(1<<slot) != 0) || set&(1<<8) == 0 {
		slot = -1
	}
	return set, slot, layout
}

// appPanelPlace is the panel place (0 to 7, top row then bottom row) of grid
// button b in appMsgTouchPanel's parameter, as both apps find it
// (TouchPanels.placeOf, TouchPanelPlaceOf), or -1.
func appPanelPlace(msg, b int) int {
	for p := 0; p < touchGridButtons; p++ {
		if uint32(msg)>>(4*p)&0xF == uint32(b+1) {
			return p
		}
	}
	return -1
}

func TestTouchControlsHDBZBothApps(t *testing.T) {
	tc := screenpackTouchControls(t, hdbzTouchControls)
	button := func(name string) int {
		for i, n := range touchButtonTokens {
			if n == name {
				return i
			}
		}
		t.Fatalf("no button %q", name)
		return -1
	}

	// What touchControlsUpdate sends, with the player's options left empty.
	set := touchButtonsShown("", tc.Buttons)
	msg := touchButtonsMessage(set, touchStartSlot(tc.Start.Slot, set), touchLayoutID("", tc.Layout))
	panel := touchPanelMessage(tc.Panel.Top, tc.Panel.Bottom)

	gotSet, slot, layout := appButtons(msg)
	wantSet := 0
	for _, b := range []string{"a", "b", "c", "x", "y", "z", "s", "m"} {
		wantSet |= 1 << button(b)
	}
	if gotSet != wantSet {
		t.Errorf("buttons shown = %#x, want %#x (no D and W)", gotSet, wantSet)
	}
	if slot != button("d") {
		t.Errorf("Start (the taunt) takes button %d's place, want D's (%d)", slot, button("d"))
	}
	if touchLayouts[layout-1] != "vewlix" {
		t.Errorf("layout = %d (%s), want vewlix", layout, touchLayouts[layout-1])
	}
	// On the panel, D's place (and so the taunt) is the fourth of the top
	// row, after the punches; the kicks are below them, W (hidden) last.
	wantPlaces := map[string]int{"x": 0, "y": 1, "z": 2, "d": 3, "a": 4, "b": 5, "c": 6, "w": 7}
	for name, want := range wantPlaces {
		if got := appPanelPlace(panel, button(name)); got != want {
			t.Errorf("%s on panel place %d, want %d", name, got, want)
		}
	}

	// The player's options win: On-screen Buttons All shows D and W again,
	// and Start goes back beside Menu; On-screen Layout Classic.
	set = touchButtonsShown("a, b, c, x, y, z, d, w, s, m", tc.Buttons)
	gotSet, slot, layout = appButtons(touchButtonsMessage(set, touchStartSlot(tc.Start.Slot, set), touchLayoutID("classic", tc.Layout)))
	if gotSet != touchButtonsAll || slot != -1 || layout != touchLayoutClassic {
		t.Errorf("with All and Classic: set %#x, slot %d, layout %d", gotSet, slot, layout)
	}
	// Grid: the grid bit too, for an app from before the layout numbers.
	if msg := touchButtonsMessage(wantSet, button("d"), touchLayoutID("grid", tc.Layout)); msg&touchLayoutGrid == 0 {
		t.Errorf("grid layout message %#x lacks the grid bit", msg)
	}
}

func TestTouchGlyphsHDBZTokens(t *testing.T) {
	tc := screenpackTouchControls(t, hdbzTouchControls)
	kc := joystickMapping(defaultJoystick...)

	// HDBZ's glyphs.sff with its touch glyphs (^TSTART, ^TTAG, ^TAST, ...)
	// and the default direction glyphs.
	hdbz := map[string]bool{
		"^TAUNT": true, "^S": true, "^TSTART": true, "^MENU": true, "^M": true,
		"^TTAG": true, "^TAG": true, "^W": true, "^TAST": true, "^AST": true, "^D": true,
		"^TLP": true, "^TMP": true, "^THP": true, "^TLK": true, "^TMK": true, "^THK": true,
		"^LP": true, "^MP": true, "^HP": true, "^LK": true, "^MK": true, "^HK": true,
		"_U": true, "_D": true, "_B": true, "_F": true,
	}
	got := touchGlyphTokens(kc, &tc, func(token string) bool { return hdbz[token] })
	want := map[string]string{
		"a": "^TLK", "b": "^TMK", "c": "^THK", "x": "^TLP", "y": "^TMP", "z": "^THP",
		// s (IKEMEN's Start, the on-screen Start button) is HDBZ's taunt,
		// m (IKEMEN's menu button, the on-screen Menu button) HDBZ's Start.
		"start": "^TAUNT", "menu": "^TSTART",
		"d": "^TAST", "w": "^TTAG",
		// Both apps draw these now: Android on its arrows, iOS round its disc.
		"up": "_U", "down": "_D", "left": "_B", "right": "_F",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("HDBZ glyphs:\n got %v\nwant %v", got, want)
	}

	// An older glyphs.sff without the round touch glyphs falls back to the
	// next token in each list.
	touchOnly := map[string]bool{
		"^TAUNT": true, "^TSTART": true, "^TTAG": true, "^TAST": true,
		"^TLP": true, "^TMP": true, "^THP": true, "^TLK": true, "^TMK": true, "^THK": true,
	}
	got = touchGlyphTokens(kc, &tc, func(token string) bool { return hdbz[token] && !touchOnly[token] })
	for name, token := range map[string]string{"menu": "^MENU", "start": "^S", "w": "^TAG", "d": "^AST", "x": "^LP"} {
		if got[name] != token {
			t.Errorf("without touch glyphs, %s = %q, want %q", name, got[name], token)
		}
	}
}
