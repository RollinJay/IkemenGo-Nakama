package main

// Where the menu with the online items shows a ranked result that came in
// late: connecting.late.offset and connecting.late.lines in [Title Info],
// read by online.f_lateLinePlace (online.lua).

import (
	"testing"

	lua "github.com/yuin/gopher-lua"
)

// The default screenpack leaves both keys at 0, which keeps the old place
// (the connecting text's x at 86% of the screen height, three lines).
func TestConnectingLateDefaults(t *testing.T) {
	c := titleInfoWith(t).TitleInfo.Connecting
	if c.Late.Offset != [2]float32{0, 0} || c.Late.Lines != 0 {
		t.Errorf("connecting.late = %+v, want offset 0,0 and lines 0", c.Late)
	}
}

func TestConnectingLateScreenpackKeys(t *testing.T) {
	c := titleInfoWith(t,
		"connecting.late.offset", "160, 134",
		"connecting.late.lines", "2",
	).TitleInfo.Connecting
	if c.Late.Offset != [2]float32{160, 134} || c.Late.Lines != 2 {
		t.Errorf("connecting.late = %+v, want offset 160,134 and lines 2", c.Late)
	}
}

func TestOnlineLateLinePlace(t *testing.T) {
	l := loadOnlineLua(t)
	if err := l.DoString(`
		local lc = {320, 240}
		local function place(c)
			local x, y, n = online.f_lateLinePlace(c, lc)
			return x .. ',' .. y .. ',' .. n
		end
		old = place({offset = {160, 120}})
		zero = place({offset = {160, 120}, late = {offset = {0, 0}, lines = 0}})
		set = place({offset = {160, 120}, late = {offset = {150, 134}, lines = 2}})
		only_lines = place({offset = {160, 120}, late = {offset = {0, 0}, lines = 1}})
		only_y = place({offset = {160, 120}, late = {offset = {0, 140}}})
	`); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ name, want string }{
		{"old", "160,206,3"},
		{"zero", "160,206,3"},
		{"set", "150,134,2"},
		{"only_lines", "160,206,1"},
		{"only_y", "0,140,3"},
	} {
		if got := l.GetGlobal(c.name); got.Type() != lua.LTString || got.String() != c.want {
			t.Errorf("%s: %v, want %q", c.name, got, c.want)
		}
	}
}
