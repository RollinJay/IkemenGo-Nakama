package main

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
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
		ra, rb := mcRules{mode: c.ma}, mcRules{mode: c.mb}
		if c.ma.isMugen() {
			ra.parts = MugenPartsAll
		}
		if c.mb.isMugen() {
			rb.parts = MugenPartsAll
		}
		if got := resolveMugenCompatPair(ra, c.la, c.attA, rb, c.lb, c.attB); got.mode != c.want {
			t.Errorf("%s: got %v want %v", c.name, got.mode, c.want)
		}
	}
	// The winner's parts come with its version, and two settings of the same
	// version with different parts are decided by the same rules
	tie := mcRules{MugenCompat10, MugenPartTieBreak}
	all := mcRules{MugenCompat10, MugenPartsAll}
	if got := resolveMugenCompatPair(tie, M, true, all, C, false); got != tie {
		t.Errorf("move parts vs char all: got %v", got)
	}
	if got := resolveMugenCompatPair(all, C, false, tie, C, true); got != tie {
		t.Errorf("attacker's parts: got %v", got)
	}
	if got := resolveMugenCompatPair(tie, C, false, all, C, false); got != tie {
		t.Errorf("earlier player's parts: got %v", got)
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

// The netplay content fingerprint covers the mugencompat settings of the
// characters and stages select.def names, and is unchanged for a roster that
// sets none.
func TestMugenCompatRosterFingerprint(t *testing.T) {
	savedChars, savedStages, savedSelect := sys.sel.charlist, sys.sel.stagelist, sys.motif.Files.Select
	t.Cleanup(func() {
		sys.sel.charlist, sys.sel.stagelist, sys.motif.Files.Select = savedChars, savedStages, savedSelect
	})
	selectDef := filepath.Join(t.TempDir(), "select.def")
	if err := os.WriteFile(selectDef, []byte("[Characters]\r\na, stages/s.def\r\nB\\b.def, order = 2 ; c.def\r\n[ExtraStages]\r\nstages/t.def\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	sys.motif.Files.Select = selectDef

	sys.sel.charlist = []SelectChar{{addedAs: "a"}, {addedAs: "B/b.def"}}
	sys.sel.stagelist = []SelectStage{{addedAs: "stages/s.def"}, {addedAs: "stages/t.def"}}
	if r := sys.mugenCompatRoster(); r != "" {
		t.Fatalf("no settings: roster %q, want empty", r)
	}
	plain := sys.currentContentFingerprint()

	sys.sel.charlist[1].mugenCompat = MugenCompat10
	sys.sel.stagelist[0].mugenCompat = MugenCompat11
	if r := sys.mugenCompatRoster(); r != "c:b/b.def=1.0;s:stages/s.def=1.1;" {
		t.Fatalf("roster %q", r)
	}
	withChar := sys.currentContentFingerprint()
	if withChar == plain {
		t.Fatal("fingerprint ignores mugencompat")
	}
	sys.sel.stagelist[0].mugenCompat = MugenCompat10
	withStage := sys.currentContentFingerprint()
	if withStage == withChar {
		t.Fatal("fingerprint ignores the stage setting")
	}

	// Local play (arcade paths, storyboards, the training options) appends
	// entries select.def does not name, here with a setting each, and a
	// second copy of a named one. The digest must not depend on that history
	sys.sel.charlist = append(sys.sel.charlist,
		SelectChar{addedAs: "c.def", mugenCompat: MugenCompatWinMugen}, // only in a comment
		SelectChar{addedAs: "arcadeboss", mugenCompat: MugenCompat10},
		SelectChar{addedAs: "b/B.def", mugenCompat: MugenCompat10})
	sys.sel.stagelist = append(sys.sel.stagelist, SelectStage{addedAs: "stages/story.def", mugenCompat: MugenCompat10})
	if got := sys.currentContentFingerprint(); got != withStage {
		t.Fatalf("entries added by local play changed the digest: roster %q", sys.mugenCompatRoster())
	}

	sys.sel.charlist = sys.sel.charlist[:2]
	sys.sel.stagelist = sys.sel.stagelist[:2]
	sys.sel.charlist[1].mugenCompat, sys.sel.stagelist[0].mugenCompat = MugenCompatUnset, MugenCompatUnset
	if sys.currentContentFingerprint() != plain {
		t.Fatal("fingerprint of a roster without settings changed")
	}
}

// A char in another player's custom state (a throw) follows the state owner's
// [Info] setting in every phase of the frame: in its states (minus 0, where
// the MugenCompat trigger runs) and after them (minus 2, where the push and
// hit detection run).
func TestMugenCompatCustomStateOwner(t *testing.T) {
	mcTestWorld(t)
	sys.cgi[0].mugenCompat = MugenCompat10 // the thrower
	thrower := mcTestChar(0, 1, -160, 1, MT_A)
	thrown := mcTestChar(1, 2, -160, 1, MT_H)
	thrown.ss.sb = newStateBytecode(0) // in P1's custom state

	for _, minus := range []int8{0, -1, 2, 3} {
		thrown.minus = minus
		if m, l := thrown.mugenCompatEffective(); m.mode != MugenCompat10 || l != mcLevelChar {
			t.Errorf("minus %d: thrown char follows %v (level %d), want the owner's 1.0", minus, m, l)
		}
	}
	// Back in its own state it follows its own [Info] again
	thrown.ss.sb = newStateBytecode(1)
	thrown.minus = 2
	if m := thrown.mugenCompatMode(); m != MugenCompatIkemen {
		t.Errorf("own state: %v, want ikemen", m)
	}
	// The push at minus 2 follows the owner too: P1 asks for IKEMEN rules,
	// and the thrown P2's own 1.0 does not count while it is in P1's state
	thrown.ss.sb = newStateBytecode(0)
	thrower.ss.moveType = MT_I
	sys.cgi[0].mugenCompat = MugenCompatIkemen
	sys.cgi[1].mugenCompat = MugenCompat10
	thrown.minus, thrower.minus = 2, 2
	if m := mugenCompatPair(thrower, thrown); m.mode != MugenCompatIkemen {
		t.Errorf("pair at minus 2: %v, want ikemen (both follow P1's ikemen setting)", m)
	}
}

// mcCornerPushSetup is an IKEMEN attacker whose hit gave cornerpush and its
// target at the left wall, after the stage's clamp put the target there.
func mcCornerPushSetup(t *testing.T, stage MugenCompat, xmin float32, st StateType) (a, b *Char) {
	mcTestWorld(t)
	sys.stage.mugenCompat = stage
	sys.xmin, sys.xmax = xmin, xmin+320
	a = mcTestChar(0, 1, xmin+40, -1, MT_A)
	b = mcTestChar(1, 2, xmin-5, 1, MT_H)
	b.ss.stateType = st
	b.ghv.playerid = a.id
	b.ghv.projid = -1
	a.mhv.cornerpush_veloff = -4
	a.mhv.cornerpush_velmul = 1
	sys.charList.runOrder = []*Char{a, b}
	b.xScreenBound() // the target rests where the stage stops it
	return
}

// The stage layer must not take an IKEMEN move's cornerpush away: on a stage in
// a MUGEN mode the target rests a little inside sys.xmin, and the cornered
// test follows the bound the stage really uses.
func TestMugenCompatStageKeepsIkemenCornerPush(t *testing.T) {
	cases := []struct {
		name  string
		stage MugenCompat
		xmin  float32
		st    StateType
	}{
		{"IKEMEN stage", MugenCompatUnset, -160.3, ST_S},
		{"1.0 stage, fractional xmin", MugenCompat10, -160.3, ST_S},
		{"1.0 stage, fractional xmin, airborne", MugenCompat10, -160.45, ST_A},
		{"1.1 stage", MugenCompat11, -160.3, ST_S},
		{"WinMUGEN stage, airborne target", MugenCompatWinMugen, -160, ST_A},
		{"WinMUGEN stage, lying target", MugenCompatWinMugen, -160.7, ST_L},
	}
	for _, c := range cases {
		a, b := mcCornerPushSetup(t, c.stage, c.xmin, c.st)
		if c.stage.isMugen() && c.stage != MugenCompat11 && !(b.pos[0] > sys.xmin) {
			t.Fatalf("%s: setup: the target rests at %v, not inside xmin %v", c.name, b.pos[0], sys.xmin)
		}
		// At rest against the wall, and sliding into it slowly (the wall stops
		// it, so the attacker gets the whole cornerpush)
		for _, vel := range []float32{0, 0.1} {
			b.vel[0] = -vel // facing right, moving back toward the left wall
			if dist, _ := a.checkCornerPush(); dist != -4 {
				t.Errorf("%s, target at %v (xmin %v), vel %v: cornerpush %v, want -4",
					c.name, b.pos[0], sys.xmin, vel, dist)
			}
		}
		// Away from the wall: no cornerpush, as on an IKEMEN stage
		b.setPosX(b.pos[0]+3, true)
		b.vel[0] = 0
		if dist, _ := a.checkCornerPush(); dist != 0 {
			t.Errorf("%s: target 3 px off the wall gets cornerpush %v", c.name, dist)
		}
	}
}

func TestParseMugenParts(t *testing.T) {
	cases := []struct {
		in   string
		want MugenParts
		ok   bool
	}{
		{"", 0, true},
		{"tiebreak", MugenPartTieBreak, true},
		{" TieBreak , boxes ", MugenPartTieBreak | MugenPartBoxes, true},
		{"push+cornerpush", MugenPartPush | MugenPartCornerPush, true},
		{"tiebreak push boxes cornerpush", MugenPartTieBreak | MugenPartPush | MugenPartBoxes | MugenPartCornerPush, true},
		{"tiebreak push boxes cornerpush landing helperorder", MugenPartsAll &^ MugenPartSlideTime, true},
		{"tiebreak push boxes cornerpush landing helperorder slidetime", MugenPartsAll, true},
		{"SlideTime", MugenPartSlideTime, true},
		{"HelperOrder", MugenPartHelperOrder, true},
		{"landing", MugenPartLanding, true},
		{"all", MugenPartsAll, true},
		{"\"tiebreak\" ; comment", MugenPartTieBreak, true},
		{"tiebreak, hitboxes", 0, false},
	}
	for _, c := range cases {
		got, ok := parseMugenParts(c.in)
		if got != c.want || ok != c.ok {
			t.Errorf("parseMugenParts(%q) = %v,%v, want %v,%v", c.in, got, ok, c.want, c.ok)
		}
	}
	if s := (MugenPartTieBreak | MugenPartBoxes).String(); s != "tiebreak,boxes" {
		t.Errorf("String: %q", s)
	}
	if s := MugenParts(0).String(); s != "all" {
		t.Errorf("String of unset: %q", s)
	}
	m, p, warn := mugenCompatSetting("1.0", "tiebreak")
	if m != MugenCompat10 || p != MugenPartTieBreak || warn != "" {
		t.Errorf("setting 1.0 tiebreak: %v %v %q", m, p, warn)
	}
	if m, p, warn = mugenCompatSetting("ikemen", "tiebreak"); m != MugenCompatIkemen || p != 0 || warn == "" {
		t.Errorf("ikemen with parts: %v %v %q", m, p, warn)
	}
	if m, p, warn = mugenCompatSetting("", "push"); m != MugenCompatUnset || p != MugenPartPush || warn != "" {
		t.Errorf("parts only: %v %v %q", m, p, warn)
	}
	// A typo in parts drops the whole setting, never turning on all parts
	for _, ver := range []string{"1.0", "winmugen", ""} {
		if m, p, warn = mugenCompatSetting(ver, "tiebrake"); m != MugenCompatUnset || p != 0 || warn == "" {
			t.Errorf("bad parts with %q: %v %v %q", ver, m, p, warn)
		}
	}
}

// Which rules a char asks for when the layers name parts.
func TestMugenCompatEffectiveParts(t *testing.T) {
	mcTestWorld(t)
	c := mcTestChar(0, 1, 0, 1, MT_A)
	get := func() mcRules { r, _ := c.mugenCompatEffective(); return r }
	reset := func() {
		sys.cgi[0].mugenCompat, sys.cgi[0].mugenParts = MugenCompatUnset, 0
		c.ss.sb.mugenCompat, c.ss.sb.mugenParts = MugenCompatUnset, 0
		c.setASF(ASF_mugencompat|ASF_nomugencompat, false)
		c.mcAssertParts = 0
	}
	cases := []struct {
		name  string
		setup func()
		want  mcRules
	}{
		{"nothing", func() {}, mcRules{mode: MugenCompatIkemen}},
		{"char version only: all parts", func() { sys.cgi[0].mugenCompat = MugenCompat10 },
			mcRules{MugenCompat10, MugenPartsAll}},
		{"char parts", func() { sys.cgi[0].mugenCompat, sys.cgi[0].mugenParts = MugenCompat11, MugenPartBoxes },
			mcRules{MugenCompat11, MugenPartBoxes}},
		{"state parts only: 1.0", func() { c.ss.sb.mugenParts = MugenPartTieBreak },
			mcRules{MugenCompat10, MugenPartTieBreak}},
		{"state parts only: the char's version", func() {
			sys.cgi[0].mugenCompat = MugenCompatWinMugen
			c.ss.sb.mugenParts = MugenPartTieBreak
		}, mcRules{MugenCompatWinMugen, MugenPartTieBreak}},
		{"state version and parts beat char", func() {
			sys.cgi[0].mugenCompat = MugenCompat10
			c.ss.sb.mugenCompat, c.ss.sb.mugenParts = MugenCompat11, MugenPartPush
		}, mcRules{MugenCompat11, MugenPartPush}},
		{"state ikemen beats char parts", func() {
			sys.cgi[0].mugenCompat, sys.cgi[0].mugenParts = MugenCompat10, MugenPartTieBreak
			c.ss.sb.mugenCompat = MugenCompatIkemen
		}, mcRules{mode: MugenCompatIkemen}},
		{"assert plain flag: all", func() { c.setASF(ASF_mugencompat, true) },
			mcRules{MugenCompat10, MugenPartsAll}},
		{"assert plain flag: the state's parts", func() {
			c.ss.sb.mugenParts = MugenPartCornerPush
			c.setASF(ASF_mugencompat, true)
		}, mcRules{MugenCompat10, MugenPartCornerPush}},
		{"assert part flags beat the state's parts", func() {
			c.ss.sb.mugenCompat, c.ss.sb.mugenParts = MugenCompat11, MugenPartCornerPush
			c.setASF(ASF_mugencompat, true)
			c.mcAssertParts = MugenPartTieBreak | MugenPartBoxes
		}, mcRules{MugenCompat11, MugenPartTieBreak | MugenPartBoxes}},
		{"nomugencompat beats all", func() {
			sys.cgi[0].mugenCompat = MugenCompat10
			c.setASF(ASF_mugencompat|ASF_nomugencompat, true)
			c.mcAssertParts = MugenPartTieBreak
		}, mcRules{mode: MugenCompatIkemen}},
	}
	for _, tc := range cases {
		reset()
		tc.setup()
		if got := get(); got != tc.want {
			t.Errorf("%s: got %+v want %+v", tc.name, got, tc.want)
		}
	}
	reset()
	sys.cgi[0].mugenCompat, sys.cgi[0].mugenParts = MugenCompat10, MugenPartTieBreak
	if _, ok := c.mugenCompatPart(MugenPartCornerPush); ok {
		t.Error("cornerpush part reported without being named")
	}
	if m, ok := c.mugenCompatPart(MugenPartTieBreak); !ok || m != MugenCompat10 {
		t.Error("tiebreak part not reported")
	}
}

// The HDBZ corner steal with one part at a time, on the move (StateDef).
func TestMugenCompatPartsCornerSteal(t *testing.T) {
	run := func(parts MugenParts) (ax, bx float32) {
		mcTestWorld(t)
		a := mcTestChar(0, 1, -160, 1, MT_A)
		b := mcTestChar(1, 2, -160, 1, MT_H)
		if parts != 0 {
			a.ss.sb.mugenParts = parts
		}
		mcCollide(a, b)
		return a.pos[0], b.pos[0]
	}
	ikA, ikB := run(0)
	if ikB != -160 || ikA <= -160 {
		t.Fatalf("IKEMEN default: attacker %v defender %v", ikA, ikB)
	}
	full := 2 * mcTestChar(0, 1, 0, 1, MT_A).size.pushfactor * 16 // IKEMEN pushes the whole 32 overlap out
	cases := []struct {
		name   string
		parts  MugenParts
		ax, bx float32
	}{
		// MUGEN's tie rule with IKEMEN's push: the attacker keeps the wall
		// and the defender takes IKEMEN's whole push at once
		{"tiebreak only", MugenPartTieBreak, -160, -160 + full},
		// MUGEN's push with IKEMEN's tie rule: the defender keeps the
		// corner, the attacker ends where MUGEN's two passes put it
		{"push only", MugenPartPush, -160 + 26.5, -160},
		// Gate and widths alone change nothing at a tie
		{"boxes only", MugenPartBoxes, ikA, ikB},
		{"cornerpush only", MugenPartCornerPush, ikA, ikB},
		{"tiebreak and push", MugenPartTieBreak | MugenPartPush, -160, -160 + 26.5},
		{"all", MugenPartsAll, -160, -160 + 26.5},
	}
	for _, tc := range cases {
		ax, bx := run(tc.parts)
		if ax != tc.ax || bx != tc.bx {
			t.Errorf("%s: attacker %v defender %v, want %v %v", tc.name, ax, bx, tc.ax, tc.bx)
		}
		t.Logf("%-18s attacker x=%v defender x=%v", tc.name, ax, bx)
	}

	// The same with AssertSpecial flag = mugencompat.tiebreak only
	mcTestWorld(t)
	a := mcTestChar(0, 1, -160, 1, MT_A)
	b := mcTestChar(1, 2, -160, 1, MT_H)
	a.setASF(ASF_mugencompat, true)
	a.mcAssertParts = MugenPartTieBreak
	mcCollide(a, b)
	if a.pos[0] != -160 || b.pos[0] != -160+full {
		t.Errorf("AssertSpecial mugencompat.tiebreak: attacker %v defender %v", a.pos[0], b.pos[0])
	}
	// And on the character: [Info] mugencompat.parts = tiebreak
	mcTestWorld(t)
	sys.cgi[0].mugenCompat, sys.cgi[0].mugenParts = MugenCompat10, MugenPartTieBreak
	a = mcTestChar(0, 1, -160, 1, MT_A)
	b = mcTestChar(1, 2, -160, 1, MT_H)
	mcCollide(a, b)
	if a.pos[0] != -160 || b.pos[0] != -160+full {
		t.Errorf("[Info] tiebreak: attacker %v defender %v", a.pos[0], b.pos[0])
	}
}

// The boxes part: MUGEN's height rule and widths stand in for the size box
// gate and overlap; without it the caller's size box overlap is used.
func TestMugenPushBoxesPart(t *testing.T) {
	a := body16(0, 1)
	b := body16(10, -1)
	b.y = -61
	b.standing, b.airborne = false, true
	if r := mugenPushResolveParts(MugenCompat10, MugenPartPush|MugenPartBoxes, a, b, 1, 0); r.ok {
		t.Error("boxes part: height rule not applied")
	}
	// Without the boxes part the height rule is IKEMEN's size box gate's job,
	// and the given box overlap shapes the push (here 4: 2 each, after the snap)
	r := mugenPushResolveParts(MugenCompat10, MugenPartPush, a, b, 1, 4)
	if !r.ok || r.ax != -2 || r.bx != 12 {
		t.Errorf("no boxes part: got %v %v %v, want -2 12", r.ok, r.ax, r.bx)
	}
	// MUGEN's widths use the facing sides: 16 + 16 - 10 = 22, 11 each
	r = mugenPushResolveParts(MugenCompat10, MugenPartPush|MugenPartBoxes, body16(0, 1), body16(10, -1), 1, 0)
	if r.ax != -11 || r.bx != 21 {
		t.Errorf("boxes part widths: got %v %v, want -11 21", r.ax, r.bx)
	}
	// IKEMEN's tie rule without the tiebreak part: the player being hit
	// stays, the attacker goes in front
	att, def := body16(0, 1), body16(0, 1)
	att.attacking, def.hit = true, true
	if mcBLeft(MugenCompat10, MugenPartPush, &att, &def) != true {
		t.Error("IKEMEN tie rule: the defender should stay on the left")
	}
	if mcBLeft(MugenCompat10, MugenPartTieBreak, &att, &def) != false {
		t.Error("MUGEN tie rule: the turned attacker should go behind (left)")
	}
}

// The fingerprint covers the parts a character names.
func TestMugenCompatRosterParts(t *testing.T) {
	sel := "[Characters]\na\nb\n"
	chars := []SelectChar{{addedAs: "a", mugenCompat: MugenCompat10, mugenParts: MugenPartsAll},
		{addedAs: "b", mugenCompat: MugenCompat10, mugenParts: MugenPartTieBreak | MugenPartBoxes}}
	if r := mugenCompatRosterFrom(sel, chars, nil); r != "c:a=1.0;c:b=1.0/tiebreak,boxes;" {
		t.Errorf("roster %q", r)
	}
}

// Part landing: MUGEN 1.0 and 1.1 default air.gethit.groundlevel to 10 where
// IKEMEN uses 25, for characters whose constants do not set it (HDBZ's).
func TestMugenCompatLandingGroundLevel(t *testing.T) {
	mcTestWorld(t)
	c := mcTestChar(0, 1, 0, 1, MT_H)
	gi := c.gi()
	gi.movement.init() // IKEMEN's default, 25
	reset := func() {
		sys.cgi[0].mugenCompat, sys.cgi[0].mugenParts = MugenCompatUnset, 0
		gi.airGethitGroundLevelSet = false
		gi.movement.air.gethit.groundlevel = ikemenAirGethitGroundLevel
		c.ss.sb = newStateBytecode(0)
	}
	cases := []struct {
		name  string
		setup func()
		want  float32
	}{
		{"no setting", func() {}, 25},
		{"[Info] 1.0", func() { sys.cgi[0].mugenCompat = MugenCompat10 }, 10},
		{"[Info] 1.1", func() { sys.cgi[0].mugenCompat = MugenCompat11 }, 10},
		{"[Info] winmugen (no such constant there)", func() { sys.cgi[0].mugenCompat = MugenCompatWinMugen }, 25},
		{"[Info] ikemen", func() { sys.cgi[0].mugenCompat = MugenCompatIkemen }, 25},
		{"[Info] 1.0, parts without landing", func() {
			sys.cgi[0].mugenCompat, sys.cgi[0].mugenParts = MugenCompat10, MugenPartTieBreak|MugenPartPush
		}, 25},
		{"[Info] 1.0, part landing", func() {
			sys.cgi[0].mugenCompat, sys.cgi[0].mugenParts = MugenCompat10, MugenPartLanding
		}, 10},
		{"constants set it", func() {
			sys.cgi[0].mugenCompat = MugenCompat10
			gi.airGethitGroundLevelSet = true
			gi.movement.air.gethit.groundlevel = 18
		}, 18},
		{"StateDef 1.0 on an IKEMEN char", func() { c.ss.sb.mugenCompat = MugenCompat10 }, 10},
		{"StateDef ikemen on a 1.0 char", func() {
			sys.cgi[0].mugenCompat = MugenCompat10
			c.ss.sb.mugenCompat = MugenCompatIkemen
		}, 25},
	}
	for _, tc := range cases {
		reset()
		tc.setup()
		if got := c.airGethitGroundLevel(); got != tc.want {
			t.Errorf("%s: groundlevel %v, want %v", tc.name, got, tc.want)
		}
	}
	// The default follows the character's localcoord, as IKEMEN's does
	reset()
	sys.cgi[0].mugenCompat = MugenCompat10
	gi.movement.air.gethit.groundlevel = ikemenAirGethitGroundLevel * 2 // a 640-wide character
	if got := c.airGethitGroundLevel(); got != 20 {
		t.Errorf("localcoord 640: %v, want 20", got)
	}
}

// HDBZ report (set 2): Gotenks jumps from just under an airborne opponent in
// his air fireball loop. The numbers are from a scripted run (Gotenks 3.5 px
// left of Satan on his first tick in the air): MUGEN 1.0 pushes
// them 30.5 px apart (Gotenks -265, Satan -234.5, as logged from MUGEN's
// memory), while IKEMEN's size boxes (Gotenks height 50) no longer overlap
// Satan's on the y axis, so IKEMEN does not push and Gotenks rises through
// Satan and comes out on the other side.
func TestMugenPushGotenksRiseUnderAirborne(t *testing.T) {
	gotenks := mcBody{x: -251.5, y: -19.49, facing: 1, front: 12, back: 12, height: 50, airborne: true}
	satan := mcBody{x: -248, y: -80, facing: -1, front: 12, back: 12, height: 60, airborne: true, hit: true}
	for _, parts := range []MugenParts{MugenPartsAll, MugenPartPush | MugenPartBoxes} {
		r := mugenPushResolveParts(MugenCompat10, parts, gotenks, satan, 1, 0)
		if !r.ok || r.ax != -265 || r.bx != -234.5 {
			t.Errorf("parts %v: got ok=%v Gotenks %v Satan %v, want -265 and -234.5 (MUGEN 1.0)", parts, r.ok, r.ax, r.bx)
		}
	}
	// IKEMEN's gate: the air size boxes (top at -height) do not overlap
	gbox := []ClsnFinal{{rect: [4]float32{-12, -50, 12, 0}}}
	sbox := []ClsnFinal{{rect: [4]float32{-12, -60, 12, 0}}}
	if ok, _, _ := sys.clsnOverlap(gbox, [2]float32{gotenks.x, gotenks.y}, 1, sbox, [2]float32{satan.x, satan.y}, -1); ok {
		t.Error("size boxes overlap; IKEMEN would push here too")
	}
	// Both airborne: MUGEN's height rule (standing players only) does not
	// stop this push
	if !mcHeightOK(&gotenks, &satan) {
		t.Error("height rule applied to two airborne players")
	}
}

// mcTestHelper adds a helper as newHelper does: the first free place, then the
// end of the list.
func mcTestHelper(pn int, id, helperID int32) *Char {
	h := mcTestChar(pn, id, 0, 1, MT_I)
	h.helperIndex = int(id)
	h.helperId = helperID
	h.helperSlot = sys.charList.freeHelperSlot()
	sys.charList.creationOrder = append(sys.charList.creationOrder, h)
	return h
}

func mcTestRemoveHelper(h *Char) {
	sys.charList.creationOrder = SliceDelete(sys.charList.creationOrder, slices.Index(sys.charList.creationOrder, h))
	h.helperIndex = -1
	h.setCSF(CSF_destroy, true)
}

// The sequence checked in MUGEN 1.0: a newer helper that takes a freed place is
// found before an older one, whichever player's helper left that place.
func TestMugenCompatHelperOrder(t *testing.T) {
	mcTestWorld(t)
	sys.charList = CharList{}
	p1, p2 := mcTestChar(0, 1, 0, 1, MT_I), mcTestChar(1, 2, 0, -1, MT_I)
	sys.charList.creationOrder = []*Char{p1, p2}
	check := func(step string, ikemen, mugen *Char) {
		t.Helper()
		for _, tc := range []struct {
			name string
			m    MugenCompat
			p    MugenParts
			want *Char
		}{
			{"no setting", MugenCompatUnset, 0, ikemen},
			{"ikemen", MugenCompatIkemen, 0, ikemen},
			{"1.0 without the part", MugenCompat10, MugenPartsAll &^ MugenPartHelperOrder, ikemen},
			{"1.0", MugenCompat10, 0, mugen},
			{"1.1", MugenCompat11, 0, mugen},
			{"winmugen", MugenCompatWinMugen, 0, mugen},
			{"only the part", MugenCompatUnset, MugenPartHelperOrder, mugen},
		} {
			sys.cgi[0].mugenCompat, sys.cgi[0].mugenParts = tc.m, tc.p
			if tc.m == MugenCompatUnset && tc.p != 0 {
				// How [Info] mugencompat.parts without a version loads
				sys.cgi[0].mugenCompat = MugenCompat10
			}
			if got := p1.helperTrigger(9001, 0); got != tc.want {
				t.Errorf("%s, %s: helper(9001) is %d, want %d", step, tc.name, got.id, tc.want.id)
			}
		}
		sys.cgi[0].mugenCompat, sys.cgi[0].mugenParts = MugenCompatUnset, 0
	}

	first := mcTestHelper(0, 10, 9000)
	foe := mcTestHelper(1, 11, 9001) // the opponent's never counts for p1
	old := mcTestHelper(0, 12, 9001)
	check("one", old, old)
	first.setCSF(CSF_destroy, true) // DestroySelf earlier in the frame frees the place
	newer := mcTestHelper(0, 13, 9001)
	if newer.helperSlot != first.helperSlot {
		t.Errorf("place freed in the same frame: got %d, want %d", newer.helperSlot, first.helperSlot)
	}
	mcTestRemoveHelper(first)
	check("newer in a lower place", old, newer)
	mcTestRemoveHelper(newer)
	check("newer gone", old, old)
	mcTestRemoveHelper(foe)
	free := mcTestHelper(0, 14, 9000)
	last := mcTestHelper(0, 15, 9001)
	check("place the opponent's helper left", old, last)

	// The index and isHelper follow the same order, and count every helper once
	order := func(id int32) (ids []int32) {
		for i := 0; i < 4; i++ {
			if h := p1.nthHelper(id, id <= 0, i); h != nil {
				ids = append(ids, h.id)
				if !h.isHelper(id, i) {
					t.Errorf("isHelper(%d, %d) is false for helper %d", id, i, h.id)
				}
			}
		}
		return
	}
	if got := order(9001); !reflect.DeepEqual(got, []int32{12, 15}) {
		t.Errorf("IKEMEN order %v", got)
	}
	sys.cgi[0].mugenCompat = MugenCompat10
	if got := order(9001); !reflect.DeepEqual(got, []int32{15, 12}) {
		t.Errorf("MUGEN order %v", got)
	}
	if got := order(-1); !reflect.DeepEqual(got, []int32{free.id, last.id, old.id}) {
		t.Errorf("MUGEN order, any ID %v", got)
	}

	// A move wins over the character, and the lookup follows whoever does it
	p1.ss.sb.mugenCompat = MugenCompatIkemen
	if got := p1.helperTrigger(9001, 0); got != old {
		t.Errorf("StateDef ikemen on a 1.0 character: helper %d, want %d", got.id, old.id)
	}
	if got := old.helperTrigger(9001, 0); got != last {
		t.Errorf("lookup by the helper: %d, want %d", got.id, last.id)
	}
	if got := p2.nthHelper(9001, false, 0); got != nil {
		t.Errorf("P2 found P1's helper %d", got.id)
	}
}

// GetHitVar(slidetime): MUGEN sets it only when the target stays on the ground
func TestMugenCompatSlideTime(t *testing.T) {
	mcTestWorld(t)
	for _, tc := range []struct {
		name    string
		st      StateType
		guarded bool
		yvel    float32
		ground  HitType
		keeps   bool
	}{
		{"standing", ST_S, false, 0, HT_High, false},
		{"crouching", ST_C, false, 0, HT_Low, false},
		{"standing, launched", ST_S, false, -5, HT_High, true},
		{"standing, falls", ST_S, false, -0.001, HT_High, true},
		{"standing, ground.type none", ST_S, false, 0, HT_None, true},
		{"in the air", ST_A, false, 0, HT_High, true},
		{"lying", ST_L, false, 0, HT_High, true},
		{"standing guard", ST_S, true, 0, HT_High, false},
		{"standing guard with a y velocity", ST_S, true, -2, HT_High, false},
		{"air guard", ST_A, true, 0, HT_High, true},
	} {
		for _, r := range []struct {
			m  MugenCompat
			p  MugenParts
			on bool
		}{
			{MugenCompatUnset, 0, false},
			{MugenCompatIkemen, 0, false},
			{MugenCompat10, MugenPartsAll &^ MugenPartSlideTime, false},
			{MugenCompat10, MugenPartSlideTime, true},
			{MugenCompat10, 0, true},
			{MugenCompat11, 0, true},
			{MugenCompatWinMugen, 0, true},
		} {
			sys.cgi[0].mugenCompat, sys.cgi[0].mugenParts = r.m, r.p
			c := mcTestChar(0, 1, 0, 1, MT_I)
			c.ss.stateType, c.ghv.yvel, c.ghv.groundtype = tc.st, tc.yvel, tc.ground
			if got, want := c.keepsSlideTime(tc.guarded), tc.keeps && r.on; got != want {
				t.Errorf("%s, %v (%v): keeps the slide time is %v, want %v", tc.name, r.m, r.p, got, want)
			}
		}
	}
	sys.cgi[0].mugenCompat, sys.cgi[0].mugenParts = MugenCompatUnset, 0
}

// The same rule through hitResultCheck, so its place after the velocities (KO
// velocity included) is checked too
func TestMugenCompatSlideTimeOnHit(t *testing.T) {
	const old, hit, guard = 7, 12, 9
	for _, tc := range []struct {
		name        string
		st          StateType
		guards      bool
		damage      int32
		yvel        float32
		mugen, ours int32
	}{
		{"standing", ST_S, false, 10, 0, hit, hit},
		{"standing, launched", ST_S, false, 10, -5, old, hit},
		{"in the air", ST_A, false, 10, 0, old, hit},
		{"standing, knocked out", ST_S, false, 1000, 0, old, hit},
		{"standing guard", ST_S, true, 10, 0, guard, guard},
		{"air guard", ST_A, true, 10, 0, old, guard},
	} {
		for _, m := range []MugenCompat{MugenCompatUnset, MugenCompat10} {
			mcTestWorld(t)
			sys.cgi[1].mugenCompat = m
			for i := range sys.cgi {
				sys.cgi[i].velocity.init()
			}
			a, b := mcTestChar(0, 1, 0, 1, MT_A), mcTestChar(1, 2, 20, -1, MT_I)
			for _, c := range []*Char{a, b} {
				c.life, c.lifeMax, c.kovelocity = 1000, 1000, true
				c.attackMul = [4]float32{1, 1, 1, 1}
				c.finalDefense = 1
				sys.cgi[c.playerNo].attackBase = 100
			}
			a.hitdef.reset(a, nil)
			hd := &a.hitdef
			hd.ground_type, hd.air_type = HT_High, HT_High
			hd.hitdamage, hd.guarddamage, hd.kill, hd.guard_kill = tc.damage, 0, true, true
			hd.ground_velocity, hd.air_velocity = [3]float32{-4, tc.yvel, 0}, [3]float32{-4, -3, 0}
			hd.ground_slidetime, hd.guard_slidetime = hit, guard
			hd.guardflag = int32(HF_H | HF_L | HF_A)
			b.setSCF(SCF_guard, tc.guards)
			b.ss.stateType, b.ghv.slidetime = tc.st, old

			want := tc.ours
			if m == MugenCompat10 {
				want = tc.mugen
			}
			res := a.hitResultCheck(b, nil, false)
			if guarded := res == 2; res <= 0 || guarded != tc.guards {
				t.Fatalf("%s: hit result %d", tc.name, res)
			}
			if b.ghv.slidetime != want {
				t.Errorf("%s, mugencompat %v: slide time %d, want %d (y velocity %v)", tc.name, m, b.ghv.slidetime, want, b.ghv.yvel)
			}
		}
	}
}
