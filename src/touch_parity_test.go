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
	set, slot, layout, _ = appButtonsSticks(msg)
	return set, slot, layout
}

// appButtonsSticks is appButtons, and whether the apps show the analog
// sticks: only with touchSticks, and never on an arcade panel.
func appButtonsSticks(msg int) (set, slot, layout int, sticks bool) {
	set, slot, layout = appButtonsOnly(msg)
	sticks = msg&touchSticks != 0 && layout <= touchLayoutGridID
	return set, slot, layout, sticks
}

func appButtonsOnly(msg int) (set, slot, layout int) {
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

// appGridColumns are the attack grid's columns as both apps hold them
// (ControllerOverlay.GRID_COLUMNS, TouchOverlayView's GridColumns), right to
// left, each top (punch) over bottom (kick), by index in touchButtonTokens:
// w over d, z over c (heavies), y over b (mediums), x over a (lights).
var appGridColumns = [4][2]int{{7, 6}, {5, 2}, {4, 1}, {3, 0}}

// appColumnPlace is where an element stands in the classic or the grid
// layout: its column place, counted from the right (0 is the rightmost of
// the four), and its row (0 top, 1 bottom).
type appColumnPlace struct{ col, row int }

// appColumns is where both apps put each shown grid button, and Start when
// it is in the grid ("start"), in the classic and the grid layouts
// (ControllerOverlay closeGaps and arrangeGrid, TouchOverlayView
// arrangeGrid): a column is shown while either of its buttons, or Start in
// its slot, is; the shown columns keep their order in the rightmost places;
// each button stays in its own row, Start in its slot button's. Start
// outside the grid and Menu are not in it: they sit at the bottom middle.
func appColumns(set, slot int) map[string]appColumnPlace {
	out := map[string]appColumnPlace{}
	place := 0
	for _, column := range appGridColumns {
		shown := false
		for row, b := range column {
			name := ""
			if b == slot {
				name = "start"
			} else if set&(1<<b) != 0 {
				name = touchButtonTokens[b]
			}
			if name != "" {
				out[name] = appColumnPlace{place, row}
				shown = true
			}
		}
		if shown {
			place++
		}
	}
	return out
}

func TestTouchColumnsGapClosing(t *testing.T) {
	type cp = appColumnPlace
	all := touchButtonsAll
	without := func(names ...string) int {
		set := all
		for _, n := range names {
			for i, tok := range touchButtonTokens {
				if tok == n {
					set &^= 1 << i
				}
			}
		}
		return set
	}
	for _, tc := range []struct {
		what string
		set  int
		slot int
		want map[string]appColumnPlace
	}{
		{"every button: lights, mediums, heavies, then w over d", all, -1, map[string]appColumnPlace{
			"x": cp{3, 0}, "a": cp{3, 1}, "y": cp{2, 0}, "b": cp{2, 1},
			"z": cp{1, 0}, "c": cp{1, 1}, "w": cp{0, 0}, "d": cp{0, 1}}},
		// HDBZ: Start (its taunt) in D's place, W hidden. The column of D and
		// W stays, so LP stays over LK: before, the top row closed its own
		// gap and slid one place right of the bottom row.
		{"HDBZ: no D and W, Start in D's place", without("d", "w"), 6, map[string]appColumnPlace{
			"x": cp{3, 0}, "a": cp{3, 1}, "y": cp{2, 0}, "b": cp{2, 1},
			"z": cp{1, 0}, "c": cp{1, 1}, "start": cp{0, 1}}},
		{"no D and W, Start beside Menu: the three columns move right", without("d", "w"), -1, map[string]appColumnPlace{
			"x": cp{2, 0}, "a": cp{2, 1}, "y": cp{1, 0}, "b": cp{1, 1}, "z": cp{0, 0}, "c": cp{0, 1}}},
		{"W alone hidden: D keeps its place, no column moves", without("w"), -1, map[string]appColumnPlace{
			"x": cp{3, 0}, "a": cp{3, 1}, "y": cp{2, 0}, "b": cp{2, 1},
			"z": cp{1, 0}, "c": cp{1, 1}, "d": cp{0, 1}}},
		{"MP alone hidden: MK keeps its row, no column moves", without("y"), -1, map[string]appColumnPlace{
			"x": cp{3, 0}, "a": cp{3, 1}, "b": cp{2, 1},
			"z": cp{1, 0}, "c": cp{1, 1}, "w": cp{0, 0}, "d": cp{0, 1}}},
		{"both mediums hidden: the lights move into their column", without("y", "b"), -1, map[string]appColumnPlace{
			"x": cp{2, 0}, "a": cp{2, 1}, "z": cp{1, 0}, "c": cp{1, 1}, "w": cp{0, 0}, "d": cp{0, 1}}},
		{"Start in W's place, D hidden too", without("d", "w"), 7, map[string]appColumnPlace{
			"x": cp{3, 0}, "a": cp{3, 1}, "y": cp{2, 0}, "b": cp{2, 1},
			"z": cp{1, 0}, "c": cp{1, 1}, "start": cp{0, 0}}},
		{"Start in MP's place", without("y"), 4, map[string]appColumnPlace{
			"x": cp{3, 0}, "a": cp{3, 1}, "start": cp{2, 0}, "b": cp{2, 1},
			"z": cp{1, 0}, "c": cp{1, 1}, "w": cp{0, 0}, "d": cp{0, 1}}},
	} {
		if got := appColumns(tc.set, tc.slot); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s:\n got %v\nwant %v", tc.what, got, tc.want)
		}
	}

	// For every set of grid buttons and every Start slot the apps accept:
	// each button in its own row, a punch and its kick in one column, the
	// columns in order (lights left of mediums, left of heavies, left of the
	// fourth), packed to the right.
	for grid := 0; grid < 1<<touchGridButtons; grid++ {
		for slot := -1; slot < touchGridButtons; slot++ {
			set := grid | 1<<8 | 1<<9
			if slot >= 0 && set&(1<<slot) != 0 {
				continue
			}
			got := appColumns(set, slot)
			used := map[int]bool{}
			last := -1
			for _, column := range appGridColumns {
				col := -1
				for row, b := range column {
					name := touchButtonTokens[b]
					if b == slot {
						name = "start"
					}
					p, ok := got[name]
					if !ok {
						continue
					}
					if p.row != row {
						t.Errorf("set %#x slot %d: %s in row %d, want %d", set, slot, name, p.row, row)
					}
					if col >= 0 && p.col != col {
						t.Errorf("set %#x slot %d: %s in column %d, its partner in %d", set, slot, name, p.col, col)
					}
					col = p.col
				}
				if col < 0 {
					continue
				}
				if col != last+1 {
					t.Errorf("set %#x slot %d: column place %d after %d", set, slot, col, last)
				}
				last = col
				used[col] = true
			}
			if len(got) > 0 && len(used) != last+1 {
				t.Errorf("set %#x slot %d: places %v not packed", set, slot, used)
			}
		}
	}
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
	msg := touchButtonsMessage(set, touchStartSlot(tc.Start.Slot, set), touchLayoutID("", tc.Layout), false)
	panel := touchPanelMessage(tc.Panel.Top, tc.Panel.Bottom)

	gotSet, slot, layout, sticks := appButtonsSticks(msg)
	if sticks {
		t.Error("the analog sticks show by default")
	}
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
	gotSet, slot, layout = appButtons(touchButtonsMessage(set, touchStartSlot(tc.Start.Slot, set), touchLayoutID("classic", tc.Layout), false))
	if gotSet != touchButtonsAll || slot != -1 || layout != touchLayoutClassic {
		t.Errorf("with All and Classic: set %#x, slot %d, layout %d", gotSet, slot, layout)
	}
	// Grid: the grid bit too, for an app from before the layout numbers.
	if msg := touchButtonsMessage(wantSet, button("d"), touchLayoutID("grid", tc.Layout), false); msg&touchLayoutGrid == 0 {
		t.Errorf("grid layout message %#x lacks the grid bit", msg)
	}

	// On-screen Layout Classic or Grid with HDBZ's own buttons: the taunt
	// in D's place, next to HK, under W's empty place; LP over LK, MP over
	// MK, HP over HK. The sticks hidden, until On-screen Sticks is On, and
	// then never on HDBZ's own vewlix panel.
	for _, name := range []string{"classic", "grid"} {
		set = touchButtonsShown("", tc.Buttons)
		gotSet, slot, layout, sticks = appButtonsSticks(touchButtonsMessage(set, touchStartSlot(tc.Start.Slot, set), touchLayoutID(name, tc.Layout), false))
		if touchLayouts[layout-1] != name || sticks {
			t.Errorf("%s: layout %d, sticks %v", name, layout, sticks)
		}
		cols := appColumns(gotSet, slot)
		if got := cols["start"]; got != (appColumnPlace{0, 1}) {
			t.Errorf("%s: Start (the taunt) at %v, want D's place {0 1}", name, got)
		}
		for _, pair := range [][2]string{{"x", "a"}, {"y", "b"}, {"z", "c"}} {
			if cols[pair[0]].col != cols[pair[1]].col {
				t.Errorf("%s: %s in column %d, %s in %d", name, pair[0], cols[pair[0]].col, pair[1], cols[pair[1]].col)
			}
		}
		if _, ok := cols["w"]; ok {
			t.Errorf("%s: W shown", name)
		}
		if _, _, _, sticks = appButtonsSticks(touchButtonsMessage(set, -1, touchLayoutID(name, tc.Layout), true)); !sticks {
			t.Errorf("%s: On-screen Sticks On hides them", name)
		}
	}
	if _, _, _, sticks = appButtonsSticks(touchButtonsMessage(set, -1, touchLayoutID("", tc.Layout), true)); sticks {
		t.Error("the sticks show on the vewlix panel")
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
