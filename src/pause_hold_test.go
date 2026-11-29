package main

import (
	"reflect"
	"strings"
	"testing"

	"gopkg.in/ini.v1"
)

// defaultPauseMenuWith reads [Pause Menu] from the built-in motif, then the
// extra key/value pairs, as loadMotif assigns them (menu item lists aside).
func defaultPauseMenuWith(t *testing.T, extra ...string) *MenuInfoProperties {
	t.Helper()
	f, err := LoadINIText(preprocessINIContent(NormalizeNewlines(string(defaultMotif))), ini.LoadOptions{
		InsensitiveSections: true, SkipUnrecognizableLines: true, PreserveSurroundedQuote: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	sec, err := f.GetSection("Pause Menu")
	if err != nil {
		t.Fatal(err)
	}
	pm := &MenuInfoProperties{}
	for _, key := range sec.Keys() {
		// Menu item lists are read elsewhere, not into the struct.
		if strings.Contains(key.Name(), ".itemname.") || strings.Contains(key.Name(), ".valuename.") {
			continue
		}
		if err := assignField(pm, parseQueryPath(key.Name()), key.Value(), ""); err != nil {
			t.Fatalf("%s: %v", key.Name(), err)
		}
	}
	for i := 0; i+1 < len(extra); i += 2 {
		if err := assignField(pm, parseQueryPath(extra[i]), extra[i+1], ""); err != nil {
			t.Fatalf("%s: %v", extra[i], err)
		}
	}
	return pm
}

// By default the menu opens on a press of menu.cancel.key (m), as before.
func TestPauseOpenDefaults(t *testing.T) {
	pm := defaultPauseMenuWith(t)
	if pm.Open.Hold != 0 {
		t.Errorf("open.hold = %d, want 0", pm.Open.Hold)
	}
	if got := pm.openKeys(); !reflect.DeepEqual(got, []string{"m"}) {
		t.Errorf("open keys = %q, want menu.cancel.key [m]", got)
	}
	if pm.Open.Bar.Visible {
		t.Error("open.bar.visible is on by default")
	}
}

// A screenpack that makes m a confirm button names it in open.key, and the
// menu no longer opens with its new cancel keys.
func TestPauseOpenKeyOverridesCancel(t *testing.T) {
	pm := defaultPauseMenuWith(t,
		"menu.done.key", "x, y, z, m",
		"menu.cancel.key", "a, b, c",
		"open.key", "m",
		"open.hold", "15",
		"open.bar.visible", "1")
	if got := pm.openKeys(); !reflect.DeepEqual(got, []string{"m"}) {
		t.Errorf("open keys = %q, want [m]", got)
	}
	if pm.Open.Hold != 15 || !pm.Open.Bar.Visible {
		t.Errorf("open = %+v", pm.Open)
	}
}

func TestPauseHoldStep(t *testing.T) {
	// run feeds per-frame hold lengths (as the input buffer reports them) and
	// returns the frame on which a 15-frame hold opens the menu, or -1.
	run := func(held []int32) int {
		var count int32
		for i, h := range held {
			count = pauseHoldStep(count, h)
			if count >= 15 {
				return i
			}
		}
		return -1
	}
	ramp := func(from, n int32) []int32 {
		var out []int32
		for i := int32(0); i < n; i++ {
			out = append(out, from+i)
		}
		return out
	}
	// A tap of a few frames never opens it.
	if f := run(append(ramp(1, 5), 0, 0, 0)); f != -1 {
		t.Errorf("5-frame tap opened the menu on frame %d", f)
	}
	// 14 frames are not enough; the 15th held frame opens it.
	if f := run(ramp(1, 14)); f != -1 {
		t.Errorf("14-frame hold opened the menu on frame %d", f)
	}
	if f := run(ramp(1, 20)); f != 14 {
		t.Errorf("hold opened the menu on frame %d, want 14", f)
	}
	// Letting go starts the count again.
	held := append(ramp(1, 10), 0)
	held = append(held, ramp(1, 10)...)
	if f := run(held); f != -1 {
		t.Errorf("two 10-frame holds opened the menu on frame %d", f)
	}
	// A button already held when the match began counts from the match.
	if f := run(ramp(100, 20)); f != 14 {
		t.Errorf("held-in button opened the menu on frame %d, want 14", f)
	}
}

// In rollback netplay uiAction runs again for every re-simulated frame, with
// the input buffers restored to that frame, so the count steps more than once
// per real frame. Clamping it to the buffer's hold keeps a tap from opening the
// menu however often its frames are replayed, and a hold opens it only on a
// frame whose buffer has really been held 15 frames.
func TestPauseHoldStepRollback(t *testing.T) {
	ramp := func(from, to int32) []int32 {
		var out []int32
		for i := from; i <= to; i++ {
			out = append(out, i)
		}
		return out
	}
	// run returns the hold length of the buffer on the frame the menu opens,
	// or -1, checking that the count never runs ahead of the buffer.
	run := func(held []int32) int32 {
		var count int32
		for _, h := range held {
			count = pauseHoldStep(count, h)
			if count > h && h > 0 {
				t.Fatalf("count %d ran ahead of a %d-frame hold", count, h)
			}
			if count >= 15 {
				return h
			}
		}
		return -1
	}
	// A 7-frame tap whose frames are re-simulated three times over.
	var tap []int32
	tap = append(tap, ramp(1, 7)...)
	tap = append(tap, ramp(2, 7)...)
	tap = append(tap, ramp(1, 7)...)
	tap = append(tap, ramp(4, 7)...)
	tap = append(tap, 0)
	if h := run(tap); h != -1 {
		t.Errorf("re-simulated tap opened the menu at a %d-frame hold", h)
	}
	// A rollback restores a shorter hold: the count drops back to it.
	if got := pauseHoldStep(12, 6); got != 6 {
		t.Errorf("count after a rollback to a 6-frame hold = %d, want 6", got)
	}
	// A hold with rollbacks along the way opens on its 15th held frame.
	var hold []int32
	hold = append(hold, ramp(1, 10)...)
	hold = append(hold, ramp(6, 13)...)
	hold = append(hold, ramp(11, 20)...)
	if h := run(hold); h != 15 {
		t.Errorf("re-simulated hold opened the menu at a %d-frame hold, want 15", h)
	}
}

func TestInputBufferHeldFrames(t *testing.T) {
	ib := &InputBuffer{mb: 7, sb: -3, ab: 1, Db: 4}
	for tok, want := range map[string]int32{"m": 7, "s": 0, "a": 1, "D": 4, "LS_Y+": 4, " m ": 7, "b": 0, "?": 0} {
		if got := ib.heldFrames(tok); got != want {
			t.Errorf("heldFrames(%q) = %d, want %d", tok, got, want)
		}
	}
}

func TestUIRawHeldFrames(t *testing.T) {
	saved := sys.commandLists
	defer func() { sys.commandLists = saved }()
	p1, p2 := NewCommandList(NewInputBuffer()), NewCommandList(NewInputBuffer())
	p1.Buffer.mb = 3
	p2.Buffer.mb = 9
	p2.Buffer.ab = 2
	sys.commandLists = []*CommandList{p1, nil, p2}
	if got := sys.uiRawHeldFrames([]string{"m"}, -1); got != 9 {
		t.Errorf("any controller: %d, want 9", got)
	}
	if got := sys.uiRawHeldFrames([]string{"m"}, 0); got != 3 {
		t.Errorf("P1: %d, want 3", got)
	}
	if got := sys.uiRawHeldFrames([]string{"x", "y"}, -1); got != 0 {
		t.Errorf("unheld keys: %d, want 0", got)
	}
}

// With open.hold the menu opens once the key has been held that long, not on
// the press; without it, on the press.
func TestOpenKeyTriggered(t *testing.T) {
	saved := sys.commandLists
	defer func() { sys.commandLists = saved }()
	p1 := NewCommandList(NewInputBuffer())
	sys.commandLists = []*CommandList{p1}
	pm := defaultPauseMenuWith(t, "open.key", "m", "open.hold", "15")
	var me MotifMenu
	opened := -1
	for f := 1; f <= 20 && opened < 0; f++ {
		p1.Buffer.mb = int32(f)
		if me.openKeyTriggered(pm) {
			opened = f
		}
	}
	if opened != 15 {
		t.Errorf("held m opened the menu on frame %d, want 15", opened)
	}
	me = MotifMenu{}
	for f := 1; f <= 5; f++ {
		p1.Buffer.mb = int32(f)
		if me.openKeyTriggered(pm) {
			t.Fatalf("5-frame tap opened the menu on frame %d", f)
		}
	}
	p1.Buffer.mb = -1
	if me.openKeyTriggered(pm) || me.holdCount != 0 {
		t.Errorf("release: holdCount = %d", me.holdCount)
	}
}

func TestHoldBarWindow(t *testing.T) {
	c := [4]int32{110, 228, 210, 232}
	if got, want := holdBarWindow(c, 0, 15), [4]float32{110, 228, 110, 232}; got != want {
		t.Errorf("empty: %v, want %v", got, want)
	}
	if got := holdBarWindow(c, 5, 10); got[2] != 160 {
		t.Errorf("half: %v", got)
	}
	if got := holdBarWindow(c, 30, 15); got[2] != 210 {
		t.Errorf("full: %v", got)
	}
}
