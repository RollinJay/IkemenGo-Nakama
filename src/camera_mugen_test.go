package main

import (
	"math"
	"testing"
)

// MUGEN changes the camera's target only when a character moves it on X and one
// moves it on Y (ScreenBound movecamera). With an IKEMEN character in the match
// each axis is on its own.
func TestCameraTargetsNeedBothAxesForMugenChars(t *testing.T) {
	oldChars, oldCgi, oldCam := sys.chars, sys.cgi, sys.cam
	defer func() { sys.chars, sys.cgi, sys.cam = oldChars, oldCgi, oldCam }()
	for i := range sys.chars {
		sys.chars[i] = nil
		sys.cgi[i].ikemenver = [3]uint16{}
	}
	inf := float32(math.Inf(-1))
	const x, y = CSF_movecamera_x, CSF_movecamera_y
	type box struct{ l, r, h, b float32 }
	held := box{-20, 20, -90, -30} // the last good target, not zero

	for _, tc := range []struct {
		name     string
		flags    CharSpecialFlag
		y        float32
		ikemen   int // player slot with an IKEMEN version, -1 for none
		want     box
		moveVelX bool
	}{
		{"both axes", x | y, -700, -1, box{50, 50, -700, -700}, true},
		{"only Y", y, -700, -1, held, false},
		{"only X", x, -700, -1, held, false},
		{"nobody", 0, -700, -1, held, false},
		{"both axes, infinite height", x | y, inf, -1, box{50, 50, -90, -30}, true},
		{"only Y, IKEMEN fighter", y, -700, 1, box{-20, 20, -700, -700}, false},
		{"only X, IKEMEN fighter", x, -700, 1, box{50, 50, -90, -30}, true},
		{"only Y, IKEMEN attached character", y, -700, MaxSimul * 2, held, false},
	} {
		for i := range sys.cgi {
			sys.cgi[i].ikemenver = [3]uint16{}
		}
		sys.chars[MaxSimul*2] = nil
		p1, p2 := &Char{localscl: 1, facing: 1, acttmp: 1}, &Char{localscl: 1, facing: 1}
		p1.specialFlag = tc.flags
		p1.pos = [3]float32{50, tc.y}
		p1.interPos = p1.pos
		p1.vel[0] = 3
		sys.chars[0], sys.chars[1] = []*Char{p1}, []*Char{p2}
		if tc.ikemen >= 0 {
			if tc.ikemen >= MaxSimul*2 {
				sys.chars[tc.ikemen] = []*Char{{}}
			}
			sys.cgi[tc.ikemen].ikemenver = [3]uint16{1, 0}
		}

		c := &sys.cam
		c.View = Fighting_View
		c.prevLeftest, c.prevRightest, c.prevHighest, c.prevLowest = held.l, held.r, held.h, held.b
		c.prevZfrontest, c.prevZbackest = -5, 5
		c.ResetTracking()
		p1.track()
		p2.track()
		c.SaveRestoreTracking()
		got := box{c.leftest, c.rightest, c.highest, c.lowest}
		if got != tc.want {
			t.Errorf("%s: target %v, want %v", tc.name, got, tc.want)
		}
		if moves := c.leftestvel != 0; moves != tc.moveVelX {
			t.Errorf("%s: X speed %v, want moving %v", tc.name, c.leftestvel, tc.moveVelX)
		}
		if c.zfrontest != -5 || c.zbackest != 5 {
			t.Errorf("%s: Z target changed to %v %v", tc.name, c.zfrontest, c.zbackest)
		}

		// The frame after, with nobody moving the camera, keeps that target
		c.ResetTracking()
		c.SaveRestoreTracking()
		if next := (box{c.leftest, c.rightest, c.highest, c.lowest}); next != tc.want {
			t.Errorf("%s, next frame: target %v, want %v", tc.name, next, tc.want)
		}
	}
}
