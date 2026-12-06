package main

import (
	"os"
	"reflect"
	"strings"
	"testing"

	lua "github.com/yuin/gopher-lua"
	"gopkg.in/ini.v1"
)

func keysSet(keys []string) bool {
	for _, k := range keys {
		if strings.TrimSpace(k) != "" {
			return true
		}
	}
	return false
}

func defaultMotifINI(t *testing.T) *ini.File {
	t.Helper()
	f, err := LoadINIText(preprocessINIContent(NormalizeNewlines(string(defaultMotif))), ini.LoadOptions{
		InsensitiveSections: true, SkipUnrecognizableLines: true, PreserveSurroundedQuote: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	return f
}

// The select screen pop-up is off by default; other screenpacks keep their
// cancel key.
func TestSelectMenuKeyDefaultOff(t *testing.T) {
	si := selectInfoWith(t).SelectInfo
	if keysSet(si.Menu.Key) {
		t.Fatalf("menu.key = %q, want empty", si.Menu.Key)
	}
	if !reflect.DeepEqual(si.Cancel.Key, []string{"m"}) {
		t.Errorf("cancel.key = %q, want [m]", si.Cancel.Key)
	}
}

// HDBZ: Start opens the pop-up and no button goes back.
func TestSelectMenuKeyHDBZ(t *testing.T) {
	si := selectInfoWith(t, "menu.key", "m", "cancel.key", "").SelectInfo
	if !reflect.DeepEqual(si.Menu.Key, []string{"m"}) {
		t.Errorf("menu.key = %q, want [m]", si.Menu.Key)
	}
	if keysSet(si.Cancel.Key) {
		t.Errorf("cancel.key = %q, want empty", si.Cancel.Key)
	}
}

func vsScreenWith(t *testing.T, extra ...string) VsScreenProperties {
	t.Helper()
	sec, err := defaultMotifINI(t).GetSection("VS Screen")
	if err != nil {
		t.Fatal(err)
	}
	var m Motif
	for _, key := range sec.Keys() {
		if err := assignField(&m, parseQueryPath("vs_screen."+key.Name()), key.Value(), ""); err != nil {
			t.Fatalf("%s: %v", key.Name(), err)
		}
	}
	for i := 0; i+1 < len(extra); i += 2 {
		if err := assignField(&m, parseQueryPath("vs_screen."+extra[i]), extra[i+1], ""); err != nil {
			t.Fatalf("%s: %v", extra[i], err)
		}
	}
	return m.VsScreen
}

// Empty versus screen keys stay empty (only the timer ends the screen), and
// esc.debugkeys is off unless a screenpack turns it on.
func TestVsScreenKeysAndEsc(t *testing.T) {
	def := vsScreenWith(t)
	if def.Esc.DebugKeys {
		t.Error("esc.debugkeys defaults to 1, want 0")
	}
	if !reflect.DeepEqual(def.Skip.Key, []string{"s"}) || !reflect.DeepEqual(def.Cancel.Key, []string{"m"}) {
		t.Errorf("default skip/cancel = %q/%q, want [s]/[m]", def.Skip.Key, def.Cancel.Key)
	}
	vs := vsScreenWith(t, "done.key", "", "skip.key", "", "cancel.key", "", "esc.debugkeys", "1")
	if keysSet(vs.Done.Key) || keysSet(vs.Skip.Key) || keysSet(vs.Cancel.Key) {
		t.Errorf("keys = %q %q %q, want all empty", vs.Done.Key, vs.Skip.Key, vs.Cancel.Key)
	}
	if !vs.Esc.DebugKeys {
		t.Error("esc.debugkeys = 1 not read")
	}
}

// [Select Menu] in the built-in motif lists its four items in order and has
// no title of its own.
func TestSelectMenuDefaultItems(t *testing.T) {
	sec, err := defaultMotifINI(t).GetSection("Select Menu")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, k := range sec.Keys() {
		if n, ok := strings.CutPrefix(k.Name(), "menu.itemname."); ok {
			names = append(names, n)
			if k.Value() == "" {
				t.Errorf("menu.itemname.%s is empty", n)
			}
		}
	}
	if want := []string{"mainmenu", "menuinput", "menugame", "back"}; !reflect.DeepEqual(names, want) {
		t.Errorf("items = %v, want %v", names, want)
	}
	if !sec.HasKey("title.text") || sec.Key("title.text").Value() != "" {
		t.Errorf("title.text = %q, want an empty key", sec.Key("title.text").Value())
	}
}

// The default [Select Menu] takes the default [Pause Menu] look, but not its
// title or item names.
func TestSeedSelectMenuDefaults(t *testing.T) {
	defs := defaultMotifINI(t)
	merged := defaultMotifINI(t)
	seedSelectMenuDefaults(defs, merged)
	pause := defs.Section("Pause Menu")
	for _, f := range []*ini.File{defs, merged} {
		sm := f.Section("Select Menu")
		for _, k := range []string{"menu.pos", "menu.item.font", "menu.boxcursor.coords", "overlay.col", "menu.done.key", "menu.cancel.key", "cursor.move.snd"} {
			if got, want := sm.Key(k).Value(), pause.Key(k).Value(); got != want {
				t.Errorf("[Select Menu] %s = %q, want the pause menu's %q", k, got, want)
			}
		}
		if got := sm.Key("title.text").Value(); got != "" {
			t.Errorf("title.text = %q, want empty", got)
		}
		if got := sm.Key("menu.itemname.back").Value(); got != "Return" {
			t.Errorf("menu.itemname.back = %q, want Return", got)
		}
		if sm.HasKey("menu.itemname.commandlist") || sm.HasKey("menu.itemname.exit") {
			t.Error("pause menu items were copied into [Select Menu]")
		}
	}
}

// A screenpack's [Pause Menu] look carries over to [Select Menu], except
// title.text; [Select Menu] values win over both.
func TestSelectMenuInheritsUserPauseMenu(t *testing.T) {
	defs := defaultMotifINI(t)
	merged := defaultMotifINI(t)
	seedSelectMenuDefaults(defs, merged)
	user, err := LoadINIText("[Pause Menu]\ntitle.text = PAUSE\nmenu.pos = 85, 80\nmenu.item.spacing = 0, 14\n"+
		"[Select Menu]\nmenu.cancel.key = a, b, c\n", ini.LoadOptions{InsensitiveSections: true, SkipUnrecognizableLines: true})
	if err != nil {
		t.Fatal(err)
	}
	overlayUserFirstWins(merged, user)
	var m Motif
	m.initStruct()
	m.IniFile, m.UserIniFile, m.DefaultOnlyIni = merged, user, defs
	m.mergeWithInheritance([]InheritSpec{{SrcSec: "Pause Menu", DstSec: "Select Menu", Skip: selectMenuOwnKeys}})
	sm := merged.Section("Select Menu")
	if got := sm.Key("menu.pos").Value(); got != "85, 80" {
		t.Errorf("menu.pos = %q, want the screenpack pause menu's 85, 80", got)
	}
	if got := sm.Key("title.text").Value(); got != "" {
		t.Errorf("title.text = %q, want empty (not the pause title)", got)
	}
	if got := sm.Key("menu.cancel.key").Value(); got != "a, b, c" {
		t.Errorf("menu.cancel.key = %q, want a, b, c", got)
	}
	if m.SelectMenu.Menu.Pos != [2]float32{85, 80} {
		t.Errorf("SelectMenu.Menu.Pos = %v, want [85 80]", m.SelectMenu.Menu.Pos)
	}
}

// start.lua keeps the select screen's own input reads behind the pop-up's
// mute, and reads the keys the motif defines.
func TestSelectMenuScriptHooks(t *testing.T) {
	b, err := os.ReadFile("../external/script/start.lua")
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	for _, want := range []string{
		"motif.select_info.menu.key",
		"start.f_selectInputMute(true)",
		"start.f_selectInputMute(false)",
		"options.menu.submenu[name]",
		"motif.vs_screen.esc.debugkeys",
		"debugMode('debugdisplay')",
		"netPlay() or main.replayActive",
	} {
		if !strings.Contains(src, want) {
			t.Errorf("start.lua lacks %q", want)
		}
	}
}

// luaFunctionSource returns the source of a top-level Lua function in start.lua.
func luaFunctionSource(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile("../external/script/start.lua")
	if err != nil {
		t.Fatal(err)
	}
	src := NormalizeNewlines(string(b))
	i := strings.Index(src, "function "+name+"(")
	if i < 0 {
		t.Fatalf("start.lua lacks %s", name)
	}
	j := strings.Index(src[i:], "\nend\n")
	if j < 0 {
		t.Fatalf("no end for %s", name)
	}
	return src[i : i+j+len("\nend\n")]
}

// Where the pop-up cannot open (netplay, replays), menu.key joins cancel.key
// so Start goes back one step instead of leaving the select screen for both
// players; with the pop-up on, only cancel.key cancels.
func TestSelectCancelKeys(t *testing.T) {
	fn := luaFunctionSource(t, "start.f_selectCancelKeys")
	for _, tc := range []struct {
		cancel, menu string
		popup        bool
		want         string
	}{
		{"{'m'}", "{''}", false, "m"},
		{"{''}", "{'m'}", true, ""},
		{"{''}", "{'m'}", false, "m"},
		{"{'s'}", "{'m'}", false, "s,m"},
		{"{'s'}", "nil", false, "s"},
	} {
		l := lua.NewState()
		menu := "menu = {key = " + tc.menu + "},"
		if tc.menu == "nil" {
			menu = ""
		}
		code := "start = {}\nmotif = {select_info = {cancel = {key = " + tc.cancel + "}, " + menu + "}}\n" + fn +
			"\nresult = table.concat(start.f_selectCancelKeys(" + map[bool]string{true: "true", false: "false"}[tc.popup] + "), ',')"
		if err := l.DoString(code); err != nil {
			t.Fatal(err)
		}
		if got := l.GetGlobal("result").String(); got != tc.want {
			t.Errorf("cancel %s, menu %s, popup %v: keys %q, want %q", tc.cancel, tc.menu, tc.popup, got, tc.want)
		}
		l.Close()
	}
}

// The pop-up stays shut during a tournament set (tournament.playing): its
// Game Settings would change the event's rules mid-set and save them.
func TestSelectPopupShutDuringTournamentSet(t *testing.T) {
	fn := luaFunctionSource(t, "start.f_selectPopupEnabled")
	for _, tc := range []struct {
		tournament string
		want       bool
	}{
		{"nil", true},
		{"{playing = false}", true},
		{"{playing = true}", false},
	} {
		l := lua.NewState()
		code := "start = {}\nmain = {replayActive = false}\nmotif = {select_info = {menu = {key = {'m'}}}}\n" +
			"function f_keyListSet() return true end\nfunction netPlay() return false end\n" +
			"function start.f_selectPopupItems() return {{}} end\ntournament = " + tc.tournament + "\n" + fn +
			"\nresult = start.f_selectPopupEnabled()"
		if err := l.DoString(code); err != nil {
			t.Fatal(err)
		}
		if got := lua.LVAsBool(l.GetGlobal("result")); got != tc.want {
			t.Errorf("tournament %s: pop-up %v, want %v", tc.tournament, got, tc.want)
		}
		l.Close()
	}
}
