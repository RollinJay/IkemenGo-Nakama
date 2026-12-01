package main

import (
	"os"
	"strings"
	"testing"

	lua "github.com/yuin/gopher-lua"
	"github.com/yuin/gopher-lua/parse"
	"gopkg.in/ini.v1"
)

// titleInfoWith reads [Title Info] from the built-in motif, then the extra
// lines, as loadMotif assigns them.
func titleInfoWith(t *testing.T, extra ...string) Motif {
	t.Helper()
	f, err := LoadINIText(preprocessINIContent(NormalizeNewlines(string(defaultMotif))), ini.LoadOptions{
		InsensitiveSections: true, SkipUnrecognizableLines: true, PreserveSurroundedQuote: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	sec, err := f.GetSection("Title Info")
	if err != nil {
		t.Fatal(err)
	}
	var m Motif
	for _, key := range sec.Keys() {
		if strings.HasPrefix(key.Name(), "menu.itemname.") {
			continue // loadMotif leaves these to script.go, which keeps their order
		}
		if err := assignField(&m, parseQueryPath("title_info."+key.Name()), key.Value(), ""); err != nil {
			t.Fatalf("%s: %v", key.Name(), err)
		}
	}
	for i := 0; i+1 < len(extra); i += 2 {
		if err := assignField(&m, parseQueryPath("title_info."+extra[i]), extra[i+1], ""); err != nil {
			t.Fatalf("%s: %v", extra[i], err)
		}
	}
	return m
}

// The exit question is on by default and asks "End the Game?".
func TestExitConfirmDefaults(t *testing.T) {
	c := titleInfoWith(t).TitleInfo.Exit.Confirm
	if !c.Enabled {
		t.Error("exit.confirm.enabled = false, want true")
	}
	if c.Text != "End the Game?" {
		t.Errorf("exit.confirm.text = %q, want %q", c.Text, "End the Game?")
	}
	if c.Yes.Text != "Yes" || c.No.Text != "No" {
		t.Errorf("answers = %q / %q, want Yes / No", c.Yes.Text, c.No.Text)
	}
	if c.Font[0] != -1 {
		t.Errorf("exit.confirm.font = %v, want -1 (the menu item font)", c.Font)
	}
}

func TestExitConfirmScreenpackKeys(t *testing.T) {
	c := titleInfoWith(t,
		"exit.confirm.enabled", "0",
		"exit.confirm.text", "Quit?",
		"exit.confirm.yes.text", "Sure",
		"exit.confirm.no.text", "Nope",
		"exit.confirm.items.offset", "4, 8",
	).TitleInfo.Exit.Confirm
	if c.Enabled || c.Text != "Quit?" || c.Yes.Text != "Sure" || c.No.Text != "Nope" || c.Items.Offset != [2]float32{4, 8} {
		t.Errorf("exit.confirm = %+v", c)
	}
}

func TestExitConfirmScriptsParse(t *testing.T) {
	for _, name := range []string{"../external/script/main.lua", "../external/script/exitconfirm.lua"} {
		f, err := os.Open(name)
		if err != nil {
			t.Fatal(err)
		}
		_, err = parse.Parse(f, name)
		f.Close()
		if err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// exitConfirmLuaStubs stands in for the engine around exitconfirm.f_ask.
// frames lists what is pressed on each drawn frame: 'esc', 'cancel',
// 'done', 'next' or nil; frame counts refresh() calls.
const exitConfirmLuaStubs = `
function check(cond, what)
	if not cond then
		error(what, 2)
	end
end
frames = {}
frame = 0
sounds = {}
texts = {}
local function pressed() return frames[frame] end
escDown = false
esc = function(v)
	if v == nil then return escDown or pressed() == 'esc' end
	escDown = v
	if v == false and pressed() == 'esc' then frames[frame] = nil end
end
getInput = function(pn, keys) return pressed() == keys end
resetKey = function() end
resetTokenGuard = function() end
refresh = function() frame = frame + 1 end
clearColor = function() end
bgDraw = function() end
rectDraw = function() end
textImgReset = function() end
textImgAddPos = function() end
textImgSetText = function(ts, s) table.insert(texts, s) end
textImgDraw = function() end
sndPlay = function(snd, g, n) table.insert(sounds, g .. ',' .. n) end
motif = {}
main = {
	f_itemnameUpper = function(s, up) if up then return s:upper() end return s end,
	f_menuCommonDraw = function(items) drawnItems = items end,
	f_menuCommonCalc = function(items, item, cursorPosY, moveTxt)
		if pressed() == 'next' then
			item = item % #items + 1
		end
		return item, moveTxt, item
	end,
}
sec = {
	menu = {done = {key = 'done'}, cancel = {key = 'cancel'}, item = {spacing = {0, 13}, uppercase = false}},
	cursor = {done = {snd = {default = {100, 0}}}},
	cancel = {snd = {100, 2}},
	exit = {confirm = {
		text = 'End the Game?', font = {-1}, offset = {0, 0},
		yes = {text = 'Yes'}, no = {text = 'No'}, items = {offset = {0, 0}},
		overlay = {},
	}},
}
bg = {bgclearcolor = {0, 0, 0}}
exitconfirm = dofile('../external/script/exitconfirm.lua')
menu = {{itemname = 'arcade'}, {itemname = 'versus'}, {itemname = 'options'}, {itemname = 'exit'}}
`

func runExitConfirmLua(t *testing.T, body string) {
	t.Helper()
	l := lua.NewState()
	defer l.Close()
	if err := l.DoString(exitConfirmLuaStubs + body); err != nil {
		t.Fatal(err)
	}
}

// Back moves the cursor to EXIT, Back on EXIT asks, and with the question
// off Back on EXIT quits.
func TestExitConfirmBackAction(t *testing.T) {
	runExitConfirmLua(t, `
local a, i = exitconfirm.f_backAction(menu, 1, true)
check(a == 'move' and i == 4, 'Back on ARCADE moves to EXIT, got ' .. tostring(a) .. ' ' .. tostring(i))
a = exitconfirm.f_backAction(menu, 4, true)
check(a == 'ask', 'Back on EXIT asks, got ' .. tostring(a))
a = exitconfirm.f_backAction(menu, 4, false)
check(a == 'quit', 'Back on EXIT with the question off quits, got ' .. tostring(a))
a = exitconfirm.f_backAction({{itemname = 'arcade'}}, 1, true)
check(a == 'ask', 'Back without an EXIT item asks, got ' .. tostring(a))
check(exitconfirm.f_cursorRow(4, 3) == 3, 'cursor row clamps to the visible rows')
check(exitconfirm.f_cursorRow(4, 0) == 4, 'visibleitems 0 shows every row')
`)
}

// The question starts on No and shows "End the Game?"; only Yes answers true.
func TestExitConfirmAsk(t *testing.T) {
	runExitConfirmLua(t, `
-- done on the first frame: the cursor starts on No
frames, frame = {[1] = 'done'}, 0
check(exitconfirm.f_ask(sec, bg) == false, 'done on the default answer is No')
check(texts[1] == 'End the Game?', 'question text: ' .. tostring(texts[1]))
check(drawnItems[1].displayname == 'Yes' and drawnItems[2].displayname == 'No', 'answers drawn')
-- move to Yes, then confirm
frames, frame, sounds = {[2] = 'next', [4] = 'done'}, 0, {}
check(exitconfirm.f_ask(sec, bg) == true, 'Yes quits')
check(sounds[#sounds] == '100,0', 'Yes plays the done sound')
-- cancel and Esc close it
frames, frame, sounds = {[2] = 'next', [3] = 'cancel'}, 0, {}
check(exitconfirm.f_ask(sec, bg) == false, 'cancel answers No even on Yes')
check(sounds[#sounds] == '100,2', 'cancel plays the cancel sound')
frames, frame = {[2] = 'next', [3] = 'esc'}, 0
check(exitconfirm.f_ask(sec, bg) == false, 'Esc answers No')
check(escDown == false, 'Esc is consumed')
-- an Esc left over from the press that opened it does not answer
escDown = true
frames, frame = {[3] = 'next', [4] = 'done'}, 0
check(exitconfirm.f_ask(sec, bg) == true, 'stale Esc was cleared before the question')
`)
}
