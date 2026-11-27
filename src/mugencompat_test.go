package main

import (
	"testing"
)

func TestParseMugenCompat(t *testing.T) {
	cases := []struct {
		in   string
		want MugenCompat
		ok   bool
	}{
		{"", MugenCompatUnset, true},
		{"ikemen", MugenCompatIkemen, true},
		{" IKEMEN ", MugenCompatIkemen, true},
		{"0", MugenCompatIkemen, true},
		{"winmugen", MugenCompatWinMugen, true},
		{"WinMugen", MugenCompatWinMugen, true},
		{"1.0", MugenCompat10, true},
		{"1", MugenCompat10, true},
		{"1.1", MugenCompat11, true},
		{"\"1.0\"", MugenCompat10, true},
		{"2.0", MugenCompatUnset, false},
		{"yes", MugenCompatUnset, false},
	}
	for _, c := range cases {
		got, ok := parseMugenCompat(c.in)
		if got != c.want || ok != c.ok {
			t.Errorf("parseMugenCompat(%q) = %v,%v, want %v,%v", c.in, got, ok, c.want, c.ok)
		}
	}
	if MugenCompatIkemen.isMugen() || MugenCompatUnset.isMugen() || !MugenCompatWinMugen.isMugen() || !MugenCompat11.isMugen() {
		t.Error("isMugen is wrong")
	}
	if MugenCompat10.triggerValue() != 1 || MugenCompat11.triggerValue() != float32(1.1) ||
		MugenCompatWinMugen.triggerValue() != 0.5 || MugenCompatIkemen.triggerValue() != 0 {
		t.Error("triggerValue is wrong")
	}
}

// body16 is a standing 32-wide player (16 each side), 60 tall.
func body16(x, facing float32) mcBody {
	return mcBody{x: x, facing: facing, front: 16, back: 16, height: 60, standing: true}
}

// The cases below are at the left wall (x = 0). The push routine does not clamp;
// mcWall applies the wall the way the screen bound would.
func mcWall(x float32) float32 { return Max(x, 0) }

func TestMugenPushTieBreak(t *testing.T) {
	type tc struct {
		name      string
		m         MugenCompat
		a, b      mcBody
		wantALeft bool // a ends on the left (keeps the left corner)
	}
	attack := func(p mcBody) mcBody { p.attacking = true; return p }
	air := func(p mcBody) mcBody { p.airborne = true; p.standing = false; return p }
	cases := []tc{
		// Facing each other: the one facing right goes left
		{"defender faces out, attacker faces wall", MugenCompat10, attack(body16(0, -1)), body16(0, 1), false},
		{"P1 faces out, P2 faces wall", MugenCompat10, body16(0, 1), attack(body16(0, -1)), true},
		// Same facing, out of the left corner (right): attacker or airborne goes behind = left
		{"corner steal: attacker turned to face out", MugenCompat10, attack(body16(0, 1)), body16(0, 1), true},
		{"corner steal, attacker is P2", MugenCompat10, body16(0, 1), attack(body16(0, 1)), false},
		{"airborne P2 takes the corner", MugenCompat10, body16(0, 1), air(body16(0, 1)), false},
		{"neither attacks, facing right: P1 left", MugenCompat10, body16(0, 1), body16(0, 1), true},
		{"neither attacks, facing left: P1 left", MugenCompat10, body16(0, -1), body16(0, -1), true},
		// Same facing toward the left wall: the attacker goes behind = right
		{"both face the wall, P1 attacks", MugenCompat10, attack(body16(0, -1)), body16(0, -1), false},
		{"both face the wall, P2 attacks", MugenCompat10, body16(0, -1), attack(body16(0, -1)), true},
		{"both attack, facing right", MugenCompat10, attack(body16(0, 1)), attack(body16(0, 1)), false},
		{"both attack, facing left", MugenCompat10, attack(body16(0, -1)), attack(body16(0, -1)), false},
		// 1.1 is the same routine
		{"1.1 corner steal", MugenCompat11, attack(body16(0, 1)), body16(0, 1), true},
		// WinMUGEN has no tie rule: P1 is always on the left
		{"winmugen corner steal by P2 fails", MugenCompatWinMugen, body16(0, 1), attack(body16(0, 1)), true},
		{"winmugen facing each other", MugenCompatWinMugen, attack(body16(0, -1)), body16(0, 1), true},
	}
	for _, c := range cases {
		r := mugenPushResolve(c.m, c.a, c.b, 1)
		if !r.ok {
			t.Errorf("%s: push refused", c.name)
			continue
		}
		if gotALeft := r.ax < r.bx; gotALeft != c.wantALeft {
			t.Errorf("%s: a left = %v (ax %v, bx %v), want %v", c.name, gotALeft, r.ax, r.bx, c.wantALeft)
		}
	}
}

// The corner steal from FINDINGS.md case 2, with both push passes and the wall
func TestMugenPushCornerStealDistances(t *testing.T) {
	a := body16(0, 1)
	a.attacking = true
	b := body16(0, 1)
	// Pass 1: tie, snap to -5/+5, then each out by half of 32: -21/+21
	r := mugenPushResolve(MugenCompat10, a, b, 1)
	if r.ax != -21 || r.bx != 21 {
		t.Fatalf("pass 1: got %v %v, want -21 21", r.ax, r.bx)
	}
	a.x, b.x = mcWall(r.ax), mcWall(r.bx)
	// Pass 2: 21 apart, overlap 11, each out by 5.5; the wall keeps a at 0
	r = mugenPushResolve(MugenCompat10, a, b, 1)
	if r.ax != -5.5 || r.bx != 26.5 {
		t.Fatalf("pass 2: got %v %v, want -5.5 26.5", r.ax, r.bx)
	}
	if mcWall(r.ax) != 0 {
		t.Fatalf("attacker should keep the corner")
	}
}

func TestMugenPushSnapAndSplit(t *testing.T) {
	// Closer than 10 without overlapping widths: snapped 10 apart, no push
	a := mcBody{x: 0, facing: 1, front: 1, back: 1, height: 60, standing: true}
	b := mcBody{x: 4, facing: -1, front: 1, back: 1, height: 60, standing: true}
	r := mugenPushResolve(MugenCompat10, a, b, 1)
	if r.ax != -3 || r.bx != 7 {
		t.Errorf("snap: got %v %v, want -3 7", r.ax, r.bx)
	}
	// No snap, overlap 12: 6 each way, no matter who is cornered
	a = body16(100, 1)
	b = body16(120, -1)
	r = mugenPushResolve(MugenCompat10, a, b, 1)
	if r.ax != 94 || r.bx != 126 {
		t.Errorf("split: got %v %v, want 94 126", r.ax, r.bx)
	}
	// Exactly touching: nothing moves
	b.x = 132
	r = mugenPushResolve(MugenCompat10, a, b, 1)
	if r.ax != 100 || r.bx != 132 {
		t.Errorf("touching: got %v %v", r.ax, r.bx)
	}
	// World units twice the 320 pixel: thresholds scale
	a = body16(0, 1)
	b = body16(8, -1) // 4 screen pixels apart in a 640-wide world
	a.front, a.back, b.front, b.back = 2, 2, 2, 2
	r = mugenPushResolve(MugenCompat10, a, b, 2)
	if r.ax != -6 || r.bx != 14 {
		t.Errorf("unit 2 snap: got %v %v, want -6 14", r.ax, r.bx)
	}
}

func TestMugenPushRounding(t *testing.T) {
	// 1.0 rounds widths to game pixels, half a screen pixel at GameWidth 640
	a := mcBody{x: 0, facing: 1, front: 16.3, back: 16.3, height: 60, standing: true}
	b := mcBody{x: 40, facing: -1, front: 16.3, back: 16.3, height: 60, standing: true}
	r := mugenPushResolve(MugenCompat10, a, b, 1)
	// 16.3 -> 16.5 each, overlap 33-40 < 0: no push
	if r.ax != 0 || r.bx != 40 {
		t.Errorf("1.0 no overlap: got %v %v", r.ax, r.bx)
	}
	b.x = 30
	r = mugenPushResolve(MugenCompat10, a, b, 1)
	if r.ax != -1.5 || r.bx != 31.5 { // (33-30)/2
		t.Errorf("1.0 rounding: got %v %v, want -1.5 31.5", r.ax, r.bx)
	}
	// WinMUGEN works in whole screen pixels: 16 each
	r = mugenPushResolve(MugenCompatWinMugen, a, b, 1)
	if r.ax != -1 || r.bx != 31 {
		t.Errorf("winmugen rounding: got %v %v, want -1 31", r.ax, r.bx)
	}
}

func TestMugenPushHeightRule(t *testing.T) {
	a := body16(0, 1)
	b := body16(10, -1)
	b.y = -61 // more than a's 60 height above a
	b.standing, b.airborne = false, true
	if r := mugenPushResolve(MugenCompat10, a, b, 1); r.ok {
		t.Error("standing player was pushed by someone above its height")
	}
	b.y = -59
	if r := mugenPushResolve(MugenCompat10, a, b, 1); !r.ok {
		t.Error("push refused within height")
	}
	// A crouching lower player has no height rule
	a.standing = false
	b.y = -200
	if r := mugenPushResolve(MugenCompat10, a, b, 1); !r.ok {
		t.Error("crouching player should still be pushed")
	}
}

func TestResolveMugenCompatPair(t *testing.T) {
	ik, m10, m11, wm := MugenCompatIkemen, MugenCompat10, MugenCompat11, MugenCompatWinMugen
	D, C, M := mcLevelDefault, mcLevelChar, mcLevelMove
	cases := []struct {
		name string
		ma   MugenCompat
		la   int32
		attA bool
		mb   MugenCompat
		lb   int32
		attB bool
		want MugenCompat
	}{
		{"same", m10, C, false, m10, C, false, m10},
		{"move beats char", ik, M, true, m10, C, false, ik},
		{"move beats char, other side", m10, C, true, ik, M, false, ik},
		{"move beats default", m10, M, false, ik, D, true, m10},
		{"IKEMEN attacker vs MUGEN char defender", ik, D, true, m10, C, false, ik},
		{"MUGEN attacker vs IKEMEN defender", m10, C, true, ik, D, false, m10},
		{"no attacker: char beats default", ik, D, false, m10, C, false, m10},
		{"both attack: char beats default", m10, C, true, ik, D, true, m10},
		{"both char, MUGEN beats IKEMEN", ik, C, false, m10, C, false, m10},
		{"two MUGEN versions: earlier player's", m11, C, false, wm, C, false, m11},
		{"two moves, attacker decides", m10, M, false, ik, M, true, ik},
	}
	for _, c := range cases {
		if got := resolveMugenCompatPair(c.ma, c.la, c.attA, c.mb, c.lb, c.attB); got != c.want {
			t.Errorf("%s: got %v want %v", c.name, got, c.want)
		}
	}
}

// mcTestWorld sets up a minimal 320-wide fight at the left wall and restores
// the globals afterwards.
func mcTestWorld(t *testing.T) {
	t.Helper()
	saved := struct {
		cgi                    [2]CharGlobalInfo
		stage                  *Stage
		xmin, xmax, zmin, zmax float32
		gameWidth              float32
		view                   CameraView
		charList               CharList
		supertime              int32
	}{[2]CharGlobalInfo{sys.cgi[0], sys.cgi[1]}, sys.stage, sys.xmin, sys.xmax, sys.zmin, sys.zmax,
		sys.gameWidth, sys.cam.View, sys.charList, sys.supertime}
	t.Cleanup(func() {
		sys.cgi[0], sys.cgi[1] = saved.cgi[0], saved.cgi[1]
		sys.stage, sys.xmin, sys.xmax, sys.zmin, sys.zmax = saved.stage, saved.xmin, saved.xmax, saved.zmin, saved.zmax
		sys.gameWidth, sys.cam.View, sys.charList, sys.supertime = saved.gameWidth, saved.view, saved.charList, saved.supertime
	})
	sys.cgi[0], sys.cgi[1] = CharGlobalInfo{}, CharGlobalInfo{}
	sys.stage = &Stage{leftbound: -1000, rightbound: 1000, localscl: 1}
	sys.gameWidth = 320
	sys.xmin, sys.xmax = -160, 160
	sys.zmin, sys.zmax = 0, 0
	sys.cam.View = Fighting_View
	sys.supertime = 0
}

// mcTestChar is a standing 32-wide player at x, facing f, with SizePushOnly
// (the test chars have no animation, so no Clsn2 boxes).
func mcTestChar(pn int, id int32, x, f float32, mt MoveType) *Char {
	c := &Char{playerNo: pn, id: id, localscl: 1, baselocalscl: 1, facing: f, teamside: pn, minus: 3}
	c.size.init()
	c.ss.sb = newStateBytecode(pn)
	c.ss.stateType = ST_S
	c.ss.moveType = mt
	c.setCSF(CSF_playerpush|CSF_screenbound, true)
	c.setASF(ASF_sizepushonly, true)
	c.pos[0], c.oldPos[0], c.interPos[0] = x, x, x
	return c
}

// mcCollide runs the push part of a frame's collision detection: the first
// pass, then (after where hit detection would be) the MUGEN second pass.
func mcCollide(a, b *Char) {
	sys.charList.runOrder = []*Char{a, b}
	sys.charList.pushDetection(a, false)
	if sys.charList.anyMugenCompat() {
		sys.charList.pushDetection(a, true)
	}
}

// The HDBZ corner steal: P1 attacks, has turned to face out of the left
// corner (the same way as P2, who is being hit), and both end on the wall.
func TestMugenCompatCornerStealThroughPushDetection(t *testing.T) {
	run := func(setup func(a, b *Char)) (ax, bx float32) {
		mcTestWorld(t)
		a := mcTestChar(0, 1, -160, 1, MT_A)
		b := mcTestChar(1, 2, -160, 1, MT_H)
		setup(a, b)
		mcCollide(a, b)
		return a.pos[0], b.pos[0]
	}

	// IKEMEN default: the defender keeps the corner, the attacker takes the push
	ax, bx := run(func(a, b *Char) {})
	if bx != -160 || ax <= -160 {
		t.Fatalf("IKEMEN default: attacker %v defender %v, want defender at the wall -160", ax, bx)
	}
	ikemenAx := ax
	t.Logf("IKEMEN default: attacker x=%v, defender x=%v (defender keeps the corner)", ax, bx)

	// Character setting on the attacker: MUGEN 1.0 gives the corner to the attacker
	ax, bx = run(func(a, b *Char) { sys.cgi[0].mugenCompat = MugenCompat10 })
	if ax != -160 || bx != -160+26.5 {
		t.Fatalf("char 1.0: attacker %v defender %v, want -160 and %v", ax, bx, -160+26.5)
	}
	t.Logf("[Info] mugencompat = 1.0: attacker x=%v, defender x=%v (attacker takes the corner)", ax, bx)

	// Per-move setting (StateDef mugencompat = 1.0) without a character setting
	ax, bx = run(func(a, b *Char) { a.ss.sb.mugenCompat = MugenCompat10 })
	if ax != -160 || bx != -160+26.5 {
		t.Fatalf("StateDef 1.0: attacker %v defender %v", ax, bx)
	}

	// AssertSpecial mugencompat without any other setting: MUGEN 1.0 rules
	ax, bx = run(func(a, b *Char) { a.setASF(ASF_mugencompat, true) })
	if ax != -160 || bx != -160+26.5 {
		t.Fatalf("AssertSpecial mugencompat: attacker %v defender %v", ax, bx)
	}

	// A move tuned for IKEMEN keeps IKEMEN rules even on a 1.0 character...
	ax, bx = run(func(a, b *Char) {
		sys.cgi[0].mugenCompat = MugenCompat10
		a.ss.sb.mugenCompat = MugenCompatIkemen
	})
	if bx != -160 || ax != ikemenAx {
		t.Fatalf("StateDef ikemen on a 1.0 char: attacker %v defender %v", ax, bx)
	}
	// ...and with AssertSpecial nomugencompat
	ax, bx = run(func(a, b *Char) {
		sys.cgi[0].mugenCompat = MugenCompat10
		a.setASF(ASF_nomugencompat, true)
	})
	if bx != -160 || ax != ikemenAx {
		t.Fatalf("nomugencompat on a 1.0 char: attacker %v defender %v", ax, bx)
	}

	// An IKEMEN attacker against a 1.0 defender keeps IKEMEN rules (the
	// attacking side decides)
	ax, bx = run(func(a, b *Char) { sys.cgi[1].mugenCompat = MugenCompat10 })
	if bx != -160 || ax != ikemenAx {
		t.Fatalf("IKEMEN attacker vs 1.0 defender: attacker %v defender %v", ax, bx)
	}

	// WinMUGEN has no tie rule: P1 (the attacker here) is simply on the left
	ax, bx = run(func(a, b *Char) { sys.cgi[0].mugenCompat = MugenCompatWinMugen })
	if ax != -160 || bx <= -160 {
		t.Fatalf("winmugen: attacker %v defender %v", ax, bx)
	}

	// The stage setting alone does not change who keeps the corner
	for _, m := range []MugenCompat{MugenCompatWinMugen, MugenCompat10, MugenCompat11} {
		ax, bx = run(func(a, b *Char) { sys.stage.mugenCompat = m })
		if bx != -160 || ax != ikemenAx {
			t.Fatalf("stage %v only: attacker %v defender %v, want the IKEMEN result %v / -160", m, ax, bx, ikemenAx)
		}
	}
}

func TestMugenCompatStageBounds(t *testing.T) {
	mcTestWorld(t)
	c := mcTestChar(0, 1, 0, 1, MT_I)

	// ScreenBound off: IKEMEN lets the player leave the stage bound, MUGEN 1.0
	// and WinMUGEN stages do not, and a 1.1 stage only stops older characters
	c.setCSF(CSF_screenbound, false)
	try := func(m MugenCompat, mugenver [2]uint16) float32 {
		sys.stage.mugenCompat = m
		sys.cgi[0].mugenver = mugenver
		c.setPosX(-1200, true)
		c.xScreenBound()
		return c.pos[0]
	}
	if x := try(MugenCompatUnset, [2]uint16{1, 0}); x != -1200 {
		t.Errorf("IKEMEN stage: %v, want -1200", x)
	}
	if x := try(MugenCompat10, [2]uint16{1, 0}); x != -1000 {
		t.Errorf("1.0 stage: %v, want -1000", x)
	}
	if x := try(MugenCompatWinMugen, [2]uint16{1, 1}); x != -1000 {
		t.Errorf("winmugen stage: %v, want -1000", x)
	}
	if x := try(MugenCompat11, [2]uint16{1, 0}); x != -1000 {
		t.Errorf("1.1 stage, 1.0 char: %v, want -1000", x)
	}
	if x := try(MugenCompat11, [2]uint16{1, 1}); x != -1200 {
		t.Errorf("1.1 stage, 1.1 char: %v, want -1200", x)
	}

	// Screen bound: 1.0 truncates the bound to game pixels (half pixels here)
	c.setCSF(CSF_screenbound, true)
	sys.xmin, sys.xmax = -160.3, 160.3
	sys.stage.mugenCompat = MugenCompat10
	c.setPosX(-170, true)
	c.xScreenBound()
	if c.pos[0] != -160 {
		t.Errorf("1.0 screen bound: %v, want -160", c.pos[0])
	}
	sys.stage.mugenCompat = MugenCompat11 // float bounds
	c.setPosX(-170, true)
	c.xScreenBound()
	if c.pos[0] != float32(-160.3) {
		t.Errorf("1.1 screen bound: %v, want -160.3", c.pos[0])
	}
	sys.stage.mugenCompat = MugenCompatWinMugen // whole pixels, +1 in the air
	c.ss.stateType = ST_A
	c.setPosX(-170, true)
	c.xScreenBound()
	if c.pos[0] != -159 {
		t.Errorf("winmugen screen bound in the air: %v, want -159", c.pos[0])
	}
}

func TestMugenCornered(t *testing.T) {
	mcTestWorld(t)
	c := mcTestChar(1, 2, 0, 1, MT_H)
	at := func(m MugenCompat, x float32) bool {
		c.pos[0] = x
		return mugenCornered(m, c)
	}
	// 1.0: under 5 game pixels = 2.5 screen pixels at GameWidth 640
	if !at(MugenCompat10, -158) || at(MugenCompat10, -157.5) || !at(MugenCompat10, 157.6) {
		t.Error("1.0 cornered threshold")
	}
	// WinMUGEN: within 4 whole pixels
	if !at(MugenCompatWinMugen, -156) || at(MugenCompatWinMugen, -155) {
		t.Error("winmugen cornered threshold")
	}
}

// The netplay content fingerprint covers roster mugencompat settings, and is
// unchanged for a roster that sets none.
func TestMugenCompatRosterFingerprint(t *testing.T) {
	savedChars, savedStages := sys.sel.charlist, sys.sel.stagelist
	t.Cleanup(func() { sys.sel.charlist, sys.sel.stagelist = savedChars, savedStages })

	sys.sel.charlist = []SelectChar{{def: "a.def"}, {def: "b.def"}}
	sys.sel.stagelist = []SelectStage{{def: "s.def"}}
	if r := sys.mugenCompatRoster(); r != "" {
		t.Fatalf("no settings: roster %q, want empty", r)
	}
	plain := sys.currentContentFingerprint()

	sys.sel.charlist[1].mugenCompat = MugenCompat10
	sys.sel.stagelist[0].mugenCompat = MugenCompat11
	if r := sys.mugenCompatRoster(); r != "c1=1.0;s0=1.1;" {
		t.Fatalf("roster %q", r)
	}
	withChar := sys.currentContentFingerprint()
	if withChar == plain {
		t.Fatal("fingerprint ignores mugencompat")
	}
	sys.sel.stagelist[0].mugenCompat = MugenCompat10
	if sys.currentContentFingerprint() == withChar {
		t.Fatal("fingerprint ignores the stage setting")
	}
	sys.sel.charlist[1].mugenCompat, sys.sel.stagelist[0].mugenCompat = MugenCompatUnset, MugenCompatUnset
	if sys.currentContentFingerprint() != plain {
		t.Fatal("fingerprint of a roster without settings changed")
	}
}
