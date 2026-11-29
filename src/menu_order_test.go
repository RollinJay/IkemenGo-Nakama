package main

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"gopkg.in/ini.v1"
)

func menuOrderINI(t *testing.T, text string) *ini.File {
	t.Helper()
	f, err := LoadINIText(preprocessINIContent(NormalizeNewlines(text)), ini.LoadOptions{
		InsensitiveSections: true, SkipUnrecognizableLines: true, PreserveSurroundedQuote: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	return f
}

// The direct children of parent ("" for the top) in final, in order.
func menuChildren(final []string, parent string) (out []string) {
	for _, v := range final {
		rest := v
		if parent != "" {
			var ok bool
			if rest, ok = strings.CutPrefix(v, parent+"_"); !ok {
				continue
			}
		}
		if !strings.Contains(rest, "_") || strings.HasPrefix(parent, "menuvideo_menuborder_borderedresolution") {
			out = append(out, rest)
		}
	}
	return
}

func optionMenuOrder(t *testing.T, user string) ([]string, map[string]string) {
	t.Helper()
	defs := collectMenuOrderEntries(defaultMotifINI(t), "Option Info", "menu.itemname.")
	var u []menuOrderEntry
	if user != "" {
		u = collectMenuOrderEntries(menuOrderINI(t, user), "Option Info", "menu.itemname.")
	}
	return menuItemOrder(u, defs)
}

// The default Options menu: grouped Game Settings, the border items in a
// submenu of their own, the on-screen controls in one (shown on Android and
// iOS only), and the bordered resolutions before their submenu's Back.
func TestOptionMenuDefaultOrder(t *testing.T) {
	final, _ := optionMenuOrder(t, "")
	for _, c := range []struct {
		parent string
		want   []string
	}{
		{"", []string{"menugame", "menuvideo", "menuaudio", "menuinput", "menuengine", "menunetplay", "spacer1", "default", "spacer2", "savereturn", "return"}},
		{"menugame", []string{"language", "difficulty", "roundtime", "lifemul", "gamespeed", "roundsnumsingle", "maxdrawgames", "credits", "quickcontinue", "spacer1", "menurules", "menucpu", "menuteam", "spacer2", "back"}},
		{"menugame_menucpu", []string{"aipalette", "aisurvivalpalette", "airamping", "menucbr", "spacer1", "back"}},
		{"menugame_menuteam", []string{"singlevsteamlife", "teamduplicates", "teamlifeshare", "teampowershare", "menutag", "menusimul", "menuturns", "spacer1", "back"}},
		{"menuvideo", []string{"resolution", "fullscreen", "vsync", "windowscalemode", "aspectratio", "keepaspect", "menuborder", "spacer1", "renderer", "msaa", "shaders", "model", "spacer2", "back"}},
		{"menuinput", []string{"keyboard", "gamepad", "menutouch", "spacer1", "inputdefault", "back"}},
		{"menuinput_menutouch", []string{"touchbuttons", "touchlayout", "touchsticks", "touchedit", "spacer1", "back"}},
		{"menuengine", []string{"players", "vsscreenloading", "turnsloading", "localversusreplays", "debugkeys", "debugmode", "spacer1", "back"}},
	} {
		if got := menuChildren(final, c.parent); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%q: %v\nwant %v", c.parent, got, c.want)
		}
	}
	br := menuChildren(final, "menuvideo_menuborder_borderedresolution")
	if len(br) == 0 || br[0] != "1280x720_960x720" || br[len(br)-1] != "back" {
		t.Errorf("bordered resolutions: %v, want 1280x720_960x720 first and back last", br)
	}
}

// A screenpack with the old layout keeps its own submenus: a default item it
// leaves out joins its submenu of that name instead of making another one
// under the default path.
func TestOptionMenuOrderOldLayout(t *testing.T) {
	final, moved := optionMenuOrder(t, `[Option Info]
menu.itemname.menugame = Game
menu.itemname.menugame.autoguard = Auto-Guard
menu.itemname.menugame.menutag = Tag
menu.itemname.menugame.menutag.roundsnumtag = Rounds
menu.itemname.menugame.menutag.back = Back
menu.itemname.menugame.back = Back
`)
	if got := menuChildren(final, "menugame_menutag"); !reflect.DeepEqual(got, []string{"roundsnumtag", "back", "losekotag", "spacer1", "mintag", "maxtag", "spacer2"}) {
		t.Errorf("menugame_menutag: %v", got)
	}
	if moved["menugame_menutag_losekotag"] != "menugame_menuteam_menutag_losekotag" {
		t.Errorf("moved = %v", moved)
	}
	for _, v := range final {
		if strings.Contains(v, "menuteam_menutag") || v == "menugame_menurules_autoguard" {
			t.Errorf("%s: a default item the screenpack has elsewhere", v)
		}
	}
}

// Hiding a submenu under its old path hides the default items in it too.
func TestOptionMenuOrderHiddenOldPath(t *testing.T) {
	final, _ := optionMenuOrder(t, `[Option Info]
menu.itemname.menugame = Game
menu.itemname.menugame.menutag =
menu.itemname.menugame.back = Back
`)
	for _, v := range final {
		if strings.Contains(v, "menutag") {
			t.Errorf("%s: in a hidden submenu", v)
		}
	}
	if !slices.Contains(final, "menugame_menuteam_menusimul_roundsnumsimul") {
		t.Error("the other team submenus went too")
	}
}

// A screenpack that names (or hides) every item of its menus gets nothing
// added after its Backs, as HDBZ's data/system.def does.
func TestOptionMenuOrderNamedMenus(t *testing.T) {
	final, _ := optionMenuOrder(t, `[Option Info]
menu.itemname.menugame = "Game Settings"
menu.itemname.menugame.difficulty = "Difficulty Level"
menu.itemname.menugame.aipalette = "CPU Color Palette"
menu.itemname.menugame.spacer1 = "-"
menu.itemname.menugame.menucbr = "Learning AI Settings"
menu.itemname.menugame.menucbr.cbrenabled = "Learning AI"
menu.itemname.menugame.menucbr.back = "Back"
menu.itemname.menugame.spacer2 = "-"
menu.itemname.menugame.back = "Back"
menu.itemname.menugame.language =
menu.itemname.menugame.roundtime =
menu.itemname.menugame.lifemul =
menu.itemname.menugame.gamespeed =
menu.itemname.menugame.roundsnumsingle =
menu.itemname.menugame.maxdrawgames =
menu.itemname.menugame.credits =
menu.itemname.menugame.quickcontinue =
menu.itemname.menugame.menurules =
menu.itemname.menugame.menucpu =
menu.itemname.menugame.menuteam =
menu.itemname.menuinput = "Input Settings"
menu.itemname.menuinput.keyboard = "Keyboard Controls"
menu.itemname.menuinput.gamepad = "Joystick Controls"
menu.itemname.menuinput.menutouch = "On-screen Controls"
menu.itemname.menuinput.menutouch.touchbuttons = "On-screen Buttons"
menu.itemname.menuinput.menutouch.touchlayout = "On-screen Layout"
menu.itemname.menuinput.menutouch.touchsticks = "On-screen Sticks"
menu.itemname.menuinput.menutouch.touchedit = "Edit On-screen Buttons"
menu.itemname.menuinput.menutouch.spacer1 = "-"
menu.itemname.menuinput.menutouch.back = "Back"
menu.itemname.menuinput.spacer1 = "-"
menu.itemname.menuinput.inputdefault = "Default Controls"
menu.itemname.menuinput.back = "Back"
menu.itemname.menunetplay = "Online Settings"
menu.itemname.menunetplay.framedelay = "Frame Delay"
menu.itemname.menunetplay.rollbackport = "UDP Port"
menu.itemname.menunetplay.spacer1 = "-"
menu.itemname.menunetplay.netcode = "P2P Netcode"
menu.itemname.menunetplay.portchange = "P2P Host Port (TCP)"
menu.itemname.menunetplay.spacer2 = "-"
menu.itemname.menunetplay.back = "Back"
menu.itemname.menunetplay.onlinenetcode =
menu.itemname.menunetplay.rankedbestof =
menu.itemname.menunetplay.rankedswitchsides =
menu.itemname.menunetplay.rankedwinnerkeepsselection =
`)
	for _, c := range []struct {
		parent string
		want   []string
	}{
		{"menugame", []string{"difficulty", "aipalette", "spacer1", "menucbr", "spacer2", "back"}},
		{"menuinput", []string{"keyboard", "gamepad", "menutouch", "spacer1", "inputdefault", "back"}},
		{"menuinput_menutouch", []string{"touchbuttons", "touchlayout", "touchsticks", "touchedit", "spacer1", "back"}},
		{"menunetplay", []string{"framedelay", "rollbackport", "spacer1", "netcode", "portchange", "spacer2", "back"}},
	} {
		if got := menuChildren(final, c.parent); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%q: %v\nwant %v", c.parent, got, c.want)
		}
	}
	if got := menuChildren(final, "menugame_menucbr"); got[0] != "cbrenabled" || got[1] != "back" {
		t.Errorf("menugame_menucbr: %v", got)
	}
}

// The default title menu has the netplay settings item in menunetwork, the
// submenu a screenpack's online modes are in.
func TestTitleNetplaySettingsItem(t *testing.T) {
	defs := collectMenuOrderEntries(defaultMotifINI(t), "Title Info", "menu.itemname.")
	user := collectMenuOrderEntries(menuOrderINI(t, `[Title Info]
menu.itemname.arcade = ARCADE
menu.itemname.menunetwork = NETWORK
menu.itemname.menunetwork.serverhost = HOST GAME
menu.itemname.menunetwork.back = BACK
menu.itemname.exit = EXIT
`), "Title Info", "menu.itemname.")
	final, _ := menuItemOrder(user, defs)
	if got := menuChildren(final, "menunetwork"); !reflect.DeepEqual(got, []string{"serverhost", "back", "netplaysettings"}) {
		t.Errorf("menunetwork: %v (main.lua moves netplaysettings before back)", got)
	}
	hidden := collectMenuOrderEntries(menuOrderINI(t, "[Title Info]\nmenu.itemname.menunetwork = NETWORK\nmenu.itemname.menunetwork.netplaysettings =\n"), "Title Info", "menu.itemname.")
	if final, _ := menuItemOrder(hidden, defs); slices.Contains(final, "menunetwork_netplaysettings") {
		t.Error("an empty name does not hide it")
	}
}
