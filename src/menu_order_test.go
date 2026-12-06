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

// HDBZNakama2's Online Mode: the classic P2P items in a submenu of their own,
// one level deeper than the default screenpack has them. No default item
// comes back at the top level (serverhost, serverjoin and their submenu's
// items are named), and serverjoin's items keep their order with Back last,
// where main.lua adds the known IP addresses (a key ending in
// _serverjoin_back, at any depth).
func TestTitleMenuNestedClassicP2P(t *testing.T) {
	user := collectMenuOrderEntries(menuOrderINI(t, `[Title Info]
menu.itemname.menunetwork = "Online Mode"
menu.itemname.menunetwork.onlinematch = "NAKAMA QUICK MATCH"
menu.itemname.menunetwork.onlineranked = "NAKAMA RANKED MATCH"
menu.itemname.menunetwork.onlinelobby = "NAKAMA LOBBIES"
menu.itemname.menunetwork.onlinerankings = "RANKINGS"
menu.itemname.menunetwork.onlineserver = "ONLINE SERVER"
menu.itemname.menunetwork.classicp2p = "CLASSIC P2P"
menu.itemname.menunetwork.classicp2p.serverhost = "HOST P2P GAME"
menu.itemname.menunetwork.classicp2p.serverjoin = "JOIN P2P GAME"
menu.itemname.menunetwork.classicp2p.back = "BACK"
menu.itemname.menunetwork.netplaysettings = "ONLINE SETTINGS"
menu.itemname.menunetwork.replay =
menu.itemname.menunetwork.back = "BACK"
menu.itemname.menunetwork.classicp2p.serverjoin.joinadd = "NEW OPPONENT"
menu.itemname.menunetwork.classicp2p.serverjoin.back = "BACK"
menu.itemname.options = "OPTIONS"
`), "Title Info", "menu.itemname.")
	defs := collectMenuOrderEntries(menuOrderINI(t, `[Title Info]
menu.itemname.arcade = ARCADE
menu.itemname.menunetwork = NETWORK
menu.itemname.menunetwork.serverhost = HOST GAME
menu.itemname.menunetwork.serverjoin = JOIN GAME
menu.itemname.menunetwork.netplaysettings = NETPLAY SETTINGS
menu.itemname.menunetwork.back = BACK
menu.itemname.menunetwork.serverjoin.joinadd = NEW ADDRESS
menu.itemname.menunetwork.serverjoin.back = BACK
`), "Title Info", "menu.itemname.")
	final, _ := menuItemOrder(user, defs)
	for _, c := range []struct {
		parent string
		want   []string
	}{
		{"menunetwork", []string{"onlinematch", "onlineranked", "onlinelobby", "onlinerankings", "onlineserver", "classicp2p", "netplaysettings", "back"}},
		{"menunetwork_classicp2p", []string{"serverhost", "serverjoin", "back"}},
		{"menunetwork_classicp2p_serverjoin", []string{"joinadd", "back"}},
	} {
		if got := menuChildren(final, c.parent); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %v, want %v", c.parent, got, c.want)
		}
	}
	for _, v := range final {
		if v == "menunetwork_serverhost" || v == "menunetwork_serverjoin" || strings.HasPrefix(v, "menunetwork_serverjoin_") {
			t.Errorf("a default item came back at the top level: %s (%v)", v, final)
		}
	}
	// Submenus come before their items, so that main.f_start has made the
	// classicp2p submenu before it adds serverhost to it.
	idx := slices.Index(final, "menunetwork_classicp2p")
	for _, k := range []string{"menunetwork_classicp2p_serverhost", "menunetwork_classicp2p_serverjoin_joinadd", "menunetwork_classicp2p_serverjoin_back"} {
		if i := slices.Index(final, k); i < 0 || i < idx {
			t.Errorf("%s at %d, its submenu at %d", k, i, idx)
		}
	}
}

// HDBZ's Online Mode with CLASSIC P2P first: the submenu, its address-list
// keys next to JOIN P2P GAME, then the Nakama items. The title menu follows
// the file's order, so CLASSIC P2P is the first item and its items keep
// theirs.
func TestTitleMenuClassicP2PFirst(t *testing.T) {
	user := collectMenuOrderEntries(menuOrderINI(t, `[Title Info]
menu.itemname.arcade = "ARCADE MODE"
menu.itemname.menunetwork = "Online Mode"
menu.itemname.menunetwork.classicp2p = "CLASSIC P2P"
menu.itemname.menunetwork.classicp2p.serverhost = "HOST P2P GAME"
menu.itemname.menunetwork.classicp2p.serverjoin = "JOIN P2P GAME"
menu.itemname.menunetwork.classicp2p.serverjoin.joinadd = "NEW OPPONENT"
menu.itemname.menunetwork.classicp2p.serverjoin.back = "BACK"
menu.itemname.menunetwork.classicp2p.back = "BACK"
menu.itemname.menunetwork.onlinematch = "NAKAMA QUICK MATCH"
menu.itemname.menunetwork.onlineranked = "NAKAMA RANKED MATCH"
menu.itemname.menunetwork.onlinelobby = "NAKAMA LOBBIES"
menu.itemname.menunetwork.onlinerankings = "RANKINGS"
menu.itemname.menunetwork.netplaysettings = "ONLINE SETTINGS"
menu.itemname.menunetwork.replay =
menu.itemname.menunetwork.back = "BACK"
menu.itemname.options = "OPTIONS"
`), "Title Info", "menu.itemname.")
	defs := collectMenuOrderEntries(menuOrderINI(t, `[Title Info]
menu.itemname.arcade = ARCADE
menu.itemname.menunetwork = NETWORK
menu.itemname.menunetwork.serverhost = HOST GAME
menu.itemname.menunetwork.serverjoin = JOIN GAME
menu.itemname.menunetwork.netplaysettings = NETPLAY SETTINGS
menu.itemname.menunetwork.back = BACK
menu.itemname.menunetwork.serverjoin.joinadd = NEW ADDRESS
menu.itemname.menunetwork.serverjoin.back = BACK
`), "Title Info", "menu.itemname.")
	final, _ := menuItemOrder(user, defs)
	for _, c := range []struct {
		parent string
		want   []string
	}{
		{"menunetwork", []string{"classicp2p", "onlinematch", "onlineranked", "onlinelobby", "onlinerankings", "netplaysettings", "back"}},
		{"menunetwork_classicp2p", []string{"serverhost", "serverjoin", "back"}},
		{"menunetwork_classicp2p_serverjoin", []string{"joinadd", "back"}},
	} {
		if got := menuChildren(final, c.parent); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %v, want %v", c.parent, got, c.want)
		}
	}
	for _, v := range final {
		if v == "menunetwork_serverhost" || v == "menunetwork_serverjoin" || strings.HasPrefix(v, "menunetwork_serverjoin_") {
			t.Errorf("a default item came back at the top level: %s (%v)", v, final)
		}
	}
	// Submenus come before their items (main.f_start makes a submenu before
	// it adds an item to it).
	for _, c := range [][2]string{
		{"menunetwork", "menunetwork_classicp2p"},
		{"menunetwork_classicp2p", "menunetwork_classicp2p_serverhost"},
		{"menunetwork_classicp2p_serverjoin", "menunetwork_classicp2p_serverjoin_joinadd"},
	} {
		if i, j := slices.Index(final, c[0]), slices.Index(final, c[1]); i < 0 || j < i {
			t.Errorf("%s at %d, %s at %d", c[0], i, c[1], j)
		}
	}
}

// A bordered resolution in the main Resolution list (OWxOH_GWxGH) stays
// when the plain resolution its name starts with is hidden, as in HDBZ's
// list (1280x720 hidden, 1280x720_960x720 "720p Bordered"); hiding the
// Resolution submenu itself still hides it.
func TestOptionMenuOrderBorderedBesideHiddenPlain(t *testing.T) {
	final, _ := optionMenuOrder(t, `[Option Info]
menu.itemname.menuvideo = "Video Settings"
menu.itemname.menuvideo.resolution = "Resolution"
menu.itemname.menuvideo.resolution.640x480 = "480p"
menu.itemname.menuvideo.resolution.960x540_640x480 = "540p Bordered"
menu.itemname.menuvideo.resolution.1280x720_960x720 = "720p Bordered"
menu.itemname.menuvideo.resolution.1920x1080_1280x960 = "1080p Bordered"
menu.itemname.menuvideo.resolution.back = "Back"
menu.itemname.menuvideo.resolution.1280x720 =
menu.itemname.menuvideo.resolution.1920x1080 =
menu.itemname.menuvideo.back = "Back"
`)
	for _, want := range []string{"menuvideo_resolution_960x540_640x480", "menuvideo_resolution_1280x720_960x720", "menuvideo_resolution_1920x1080_1280x960"} {
		if !slices.Contains(final, want) {
			t.Errorf("%s missing from %v", want, final)
		}
	}
	for _, gone := range []string{"menuvideo_resolution_1280x720", "menuvideo_resolution_1920x1080"} {
		if slices.Contains(final, gone) {
			t.Errorf("%s is hidden but listed", gone)
		}
	}
	final, _ = optionMenuOrder(t, `[Option Info]
menu.itemname.menuvideo = "Video Settings"
menu.itemname.menuvideo.resolution.1280x720_960x720 = "720p Bordered"
menu.itemname.menuvideo.resolution =
menu.itemname.menuvideo.back = "Back"
`)
	for _, v := range final {
		if strings.HasPrefix(v, "menuvideo_resolution") {
			t.Errorf("%s: in the hidden Resolution submenu", v)
		}
	}
}
