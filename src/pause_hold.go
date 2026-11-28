package main

import "strings"

// PauseOpenProperties are a pause menu's open.* keys: which buttons open it
// during a match, how long they must be held, and an optional bar that fills
// while they are.
type PauseOpenProperties struct {
	// Key lists the buttons that open the menu during a match (in modes
	// without a pause menu they leave the match). Empty uses menu.cancel.key,
	// as before open.key existed.
	Key []string `ini:"key"`
	// Hold is the number of frames Key must be held, without letting go,
	// before the menu opens. 0 opens it on the press. Esc (Android's Back
	// button) always opens the menu at once.
	Hold int32 `ini:"hold"`
	Bar  struct {
		Visible    bool     `ini:"visible"`
		Coords     [4]int32 `ini:"coords"` // x1, y1, x2, y2 of the full bar; it fills from x1
		Col        [3]int32 `ini:"col"`
		Trans      string   `ini:"trans" default:"default"`
		Alpha      [2]int32 `ini:"alpha" default:"255,0"`
		Layerno    int16    `ini:"layerno" default:"2"`
		Localcoord [2]int32 `ini:"localcoord"`
	} `ini:"bar"`
}

// openKeys is the list of buttons that open pm during a match: open.key, or
// menu.cancel.key when open.key names none.
func (pm *MenuInfoProperties) openKeys() []string {
	for _, k := range pm.Open.Key {
		if strings.TrimSpace(k) != "" {
			return pm.Open.Key
		}
	}
	return pm.Menu.Cancel.Key
}

// heldFrames is how many frames tok, a key as screenpacks name them in their
// menu key lists, has been held down on ib, or 0 when it is up.
func (ib *InputBuffer) heldFrames(tok string) int32 {
	var v int32
	switch strings.TrimSpace(tok) {
	case "U", "LS_Y-":
		v = ib.Ub
	case "D", "LS_Y+":
		v = ib.Db
	case "B", "LS_X-":
		v = ib.Bb
	case "F", "LS_X+":
		v = ib.Fb
	case "L":
		v = ib.Lb
	case "R":
		v = ib.Rb
	case "a":
		v = ib.ab
	case "b":
		v = ib.bb
	case "c":
		v = ib.cb
	case "x":
		v = ib.xb
	case "y":
		v = ib.yb
	case "z":
		v = ib.zb
	case "s":
		v = ib.sb
	case "d":
		v = ib.db
	case "w":
		v = ib.wb
	case "m":
		v = ib.mb
	}
	if v < 0 {
		return 0
	}
	return v
}

// uiRawHeldFrames is the longest time, in frames, any of btns has been held
// on controller controllerIdx (-1: any controller), or 0 when none is down.
// Unlike uiRawInput it reads the hold without using up the press.
func (s *System) uiRawHeldFrames(btns []string, controllerIdx int) int32 {
	var best int32
	for i, cl := range s.commandLists {
		if controllerIdx >= 0 && i != controllerIdx {
			continue
		}
		if cl == nil || cl.Buffer == nil {
			continue
		}
		for _, b := range btns {
			if h := cl.Buffer.heldFrames(b); h > best {
				best = h
			}
		}
	}
	return best
}

// pauseHoldStep advances a hold count by a frame: count is the frames counted
// so far, held how long the button has been down (0: up). Frames it was held
// before counting began (before the match) do not count, and letting go starts
// the count again.
func pauseHoldStep(count, held int32) int32 {
	if held <= 0 {
		return 0
	}
	count++
	if count > held {
		count = held
	}
	return count
}

// openKeyTriggered reports whether pm's open key opens it this frame: on the
// press, or with open.hold once it has been held that many frames of the match.
func (me *MotifMenu) openKeyTriggered(pm *MenuInfoProperties) bool {
	keys := pm.openKeys()
	if pm.Open.Hold <= 0 {
		me.holdCount = 0
		return sys.uiRawInput(keys, -1)
	}
	me.holdCount = pauseHoldStep(me.holdCount, sys.uiRawHeldFrames(keys, -1))
	return me.holdCount >= pm.Open.Hold
}

// holdBarWindow is the part of the bar coords filled after count of hold frames.
func holdBarWindow(coords [4]int32, count, hold int32) [4]float32 {
	frac := float32(1)
	if hold > 0 && count < hold {
		frac = float32(count) / float32(hold)
	}
	if frac < 0 {
		frac = 0
	}
	x1, x2 := float32(coords[0]), float32(coords[2])
	return [4]float32{x1, float32(coords[1]), x1 + (x2-x1)*frac, float32(coords[3])}
}

// drawHoldBar draws open.bar while the open key is being held (open.hold > 0).
func (me *MotifMenu) drawHoldBar(m *Motif, layerno int16) {
	pm := me.pauseMenu(m)
	if pm == nil || pm.Open.Hold <= 0 || me.holdCount <= 0 {
		return
	}
	b := &pm.Open.Bar
	if !b.Visible || b.Layerno != layerno || b.Coords[2] == b.Coords[0] || b.Coords[3] == b.Coords[1] {
		return
	}
	r := NewRect()
	r.SetLocalcoord(float32(b.Localcoord[0]), float32(b.Localcoord[1]))
	r.SetWindow(holdBarWindow(b.Coords, me.holdCount, pm.Open.Hold))
	r.SetColor(b.Col)
	r.SetAlpha(b.Alpha)
	tt, _ := transBlend(b.Trans, nil)
	r.SetTrans(tt)
	r.layerno = layerno
	r.Draw(layerno)
}
