package main

import "testing"

// The camera's Y snap and a 3D stage's yshift offset are game values: they
// must not change with the window or the border canvas (sys.widthScale,
// sys.heightScale, scrrect), or netplay peers with the same aspect but
// different windows or bordered modes see the fight move differently.
func TestCameraValuesIgnoreWindowSize(t *testing.T) {
	oldW, oldH := sys.gameWidth, sys.gameHeight
	oldWS, oldHS, oldRect := sys.widthScale, sys.heightScale, sys.scrrect
	defer func() {
		sys.gameWidth, sys.gameHeight = oldW, oldH
		sys.widthScale, sys.heightScale, sys.scrrect = oldWS, oldHS, oldRect
	}()

	sys.gameWidth, sys.gameHeight = 640, 480
	var snaps []float32
	var shifts []float32
	for _, win := range []struct {
		scale float32
		rect  [4]int32
	}{
		{1, [4]int32{0, 0, 640, 480}},
		{2, [4]int32{0, 0, 1280, 960}},
		{1.125, [4]int32{0, 0, 960, 540}},  // 540p bordered canvas
		{2.25, [4]int32{0, 0, 1920, 1080}}, // 1080p bordered canvas
	} {
		sys.widthScale, sys.heightScale, sys.scrrect = win.scale, win.scale, win.rect
		snaps = append(snaps, cameraYSnapDistance())
		shifts = append(shifts, stageYShiftOffset(0.25, 240))
	}
	for i := range snaps {
		if snaps[i] != snaps[0] {
			t.Errorf("window %d: snap distance %v, want %v", i, snaps[i], snaps[0])
		}
		if shifts[i] != shifts[0] {
			t.Errorf("window %d: yshift offset %v, want %v", i, shifts[i], shifts[0])
		}
	}
	if snaps[0] != 1 {
		t.Errorf("a 640-wide game snaps within %v, want 1 (one game pixel)", snaps[0])
	}
	if shifts[0] != 30 {
		t.Errorf("yshift 0.25 on a 240-high stage is %v, want 30", shifts[0])
	}

	// The snap scales with the game resolution like the camera's other
	// speeds (sys.gameWidth/320), so it is the same distance in stage units.
	sys.gameWidth, sys.gameHeight = 1280, 960
	if got := cameraYSnapDistance(); got != 2 {
		t.Errorf("a 1280-wide game snaps within %v, want 2", got)
	}
}
