package main

import (
	"os"
	"strings"
	"testing"

	lua "github.com/yuin/gopher-lua"
)

// mainLuaFunctionSource returns the source of a top-level function in
// main.lua.
func mainLuaFunctionSource(t *testing.T, name string) string {
	t.Helper()
	return scriptFunctionSource(t, "main.lua", name)
}

// scriptFunctionSource returns the source of a top-level function in
// external/script/<file>.
func scriptFunctionSource(t *testing.T, file, name string) string {
	t.Helper()
	b, err := os.ReadFile("../external/script/" + file)
	if err != nil {
		t.Skip(err)
	}
	src := NormalizeNewlines(string(b))
	i := strings.Index(src, "function "+name+"(")
	if i < 0 {
		t.Fatalf("%s lacks %s", file, name)
	}
	j := strings.Index(src[i:], "\nend\n")
	if j < 0 {
		t.Fatalf("no end for %s", name)
	}
	return src[i : i+j+len("\nend\n")]
}

// A spacer named with a text other than "-" is a heading; "-", blanks and
// other items are not.
func TestMenuHeadingItems(t *testing.T) {
	l := lua.NewState()
	defer l.Close()
	code := "main = {}\n" + mainLuaFunctionSource(t, "main.f_isMenuHeading") + `
		function check(cond, what) if not cond then error(what, 2) end end
		check(main.f_isMenuHeading({itemname = 'spacer2', displayname = '4:3 Resolutions'}), 'named spacer')
		check(main.f_isMenuHeading({itemname = 'spacer', displayname = 'Video'}), 'plain spacer name')
		check(not main.f_isMenuHeading({itemname = 'spacer1', displayname = '-'}), 'gap')
		check(not main.f_isMenuHeading({itemname = 'spacer1', displayname = '  '}), 'blank')
		check(not main.f_isMenuHeading({itemname = 'spacer1'}), 'no name')
		check(not main.f_isMenuHeading({itemname = '640x480', displayname = '480p'}), 'an item')
		check(not main.f_isMenuHeading({itemname = 'spacerx', displayname = 'X'}), 'not a spacer name')
		check(not main.f_isMenuHeading(nil), 'nil')
	`
	if err := l.DoString(code); err != nil {
		t.Fatal(err)
	}
}

// A menu that starts with a heading opens with the cursor on its first
// item, and moving up from there wraps to the last item, never onto the
// heading.
func TestMenuHeadingCursorStart(t *testing.T) {
	l := lua.NewState()
	defer l.Close()
	code := `
		main = {}
		pressed = nil
		getInput = function(_, keys) return keys ~= nil and keys[1] == pressed end
		sndPlay = function() end
		motif = {Snd = {}}
		function check(cond, what) if not cond then error(what, 2) end end
	` + mainLuaFunctionSource(t, "main.f_menuCommonCalc") + `
		local sec = {menu = {next = {key = {'down'}}, previous = {key = {'up'}}, window = {visibleitems = 10, margins = {y = {0, 0}}},
			tween = {wrap = {snap = false}}, item = {spacing = {0, 10}}},
			cursor = {move = {snd = {-1, 0}}}}
		sec.menu.tween = {wrap = {snap = false}, factor = {0, 0}}
		f_tweenStep = function(v, target) return target end
		local t = {{itemname = 'spacer2', displayname = '4:3'}, {itemname = '320x240'}, {itemname = '640x480'},
			{itemname = 'spacer3', displayname = '16:9'}, {itemname = '480x270_320x240'}, {itemname = 'back'}}
		local cursorPosY, moveTxt, item = main.f_menuCommonCalc(t, 1, 1, 0, sec, sec.cursor)
		check(item == 2 and cursorPosY == 2, 'opens on ' .. tostring(item) .. '/' .. tostring(cursorPosY))
		pressed = 'down'
		cursorPosY, moveTxt, item = main.f_menuCommonCalc(t, 3, 3, 0, sec, sec.cursor)
		check(item == 5, 'down skips the 16:9 heading: ' .. tostring(item))
		pressed = 'up'
		cursorPosY, moveTxt, item = main.f_menuCommonCalc(t, 2, 2, 0, sec, sec.cursor)
		check(item == 6, 'up from the first item wraps to the last: ' .. tostring(item))
	`
	if err := l.DoString(code); err != nil {
		t.Fatal(err)
	}
}

// Pruning keeps a heading at the start of a menu and drops a gap there; a
// heading with nothing of its own under it goes.
func TestMenuHeadingPrune(t *testing.T) {
	runOptionsLua(t, `
		local function names(tbl)
			local out = {}
			for _, v in ipairs(tbl.items) do out[#out + 1] = v.itemname end
			return table.concat(out, ',')
		end
		local function menu(list)
			local tbl = {items = {}, submenu = {}}
			for _, v in ipairs(list) do
				tbl.items[#tbl.items + 1] = {itemname = v[1], displayname = v[2] or v[1]}
			end
			return tbl
		end
		local m = menu({{'spacer2', '4:3 Resolutions'}, {'320x240'}, {'640x480'}, {'spacer3', '16:9 Resolutions'},
			{'480x270_320x240'}, {'spacer1', '-'}, {'customres'}, {'back'}})
		options.f_pruneEmptySubmenus(m)
		check(names(m) == 'spacer2,320x240,640x480,spacer3,480x270_320x240,spacer1,customres,back', 'kept: ' .. names(m))
		m = menu({{'spacer1', '-'}, {'a'}, {'back'}})
		options.f_pruneEmptySubmenus(m)
		check(names(m) == 'a,back', 'leading gap: ' .. names(m))
		m = menu({{'a'}, {'spacer2', 'Empty'}, {'spacer1', '-'}, {'back'}})
		options.f_pruneEmptySubmenus(m)
		check(names(m) == 'a,spacer1,back', 'empty heading: ' .. names(m))
		m = menu({{'spacer2', 'First'}, {'spacer3', 'Second'}, {'a'}, {'back'}})
		options.f_pruneEmptySubmenus(m)
		check(names(m) == 'spacer3,a,back', 'heading over a heading: ' .. names(m))
	`)
}

// menu.resume.key closes the pause menu from anywhere, but only once the
// key has been let go after the menu opened (it may be the key held to open
// it); with no resume key set it never fires.
func TestPauseMenuResumeKey(t *testing.T) {
	l := lua.NewState()
	defer l.Close()
	code := `
		menu = {resumeArmed = false}
		held, pressed = 0, false
		getInputTime = function(_, keys) return keys[1] == 'm' and held or 0 end
		getInput = function(_, keys) return keys[1] == 'm' and pressed end
		function check(cond, what) if not cond then error(what, 2) end end
	` + scriptFunctionSource(t, "menu.lua", "menu.f_resumePressed") + `
		local sec = {menu = {resume = {key = {'m'}}}}
		held, pressed = 20, true
		check(not menu.f_resumePressed(sec), 'fired while the opening hold goes on')
		check(not menu.f_resumePressed(sec), 'fired on the next frame of the hold')
		held, pressed = 0, false
		check(not menu.f_resumePressed(sec), 'fired on release')
		held, pressed = 1, true
		check(menu.f_resumePressed(sec), 'a fresh press did not resume')
		menu.resumeArmed = false
		check(not menu.f_resumePressed({menu = {resume = {key = {''}}}}), 'empty key fired')
		check(not menu.f_resumePressed({menu = {}}), 'no key fired')
	`
	if err := l.DoString(code); err != nil {
		t.Fatal(err)
	}
}
