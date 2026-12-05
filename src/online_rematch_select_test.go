package main

import (
	"testing"

	lua "github.com/yuin/gopher-lua"
)

// onlineRematchSelectLua runs start.f_selectMode (start.lua) for one online
// rematch against a stub engine. The stub launchFight puts the rematch's
// teams in t_selected (as launchFight does, P2's cleared afterwards: an
// online rematch has continue = false), sets the online decision the fight
// ended with (nil: none) and returns fought. The stub select screen records
// what it starts with and leaves (false), which ends f_selectMode.
func onlineRematchSelectLua(t *testing.T, fought bool, decision string) *lua.LState {
	t.Helper()
	src := `
start = {p = {{t_selected = {}, t_selTemp = {}}, {t_selected = {}, t_selTemp = {}}}, onlineP2PRequested = false, exit = false}
main = {motif = {victoryscreen = true}, background = 'title', group = 'title'}
motif = {title = {BGDef = 0, fadein = {FadeData = 0}}}
calls = {}
screen = nil
function gameOption() return 0 end
function panicError(msg) error(msg, 0) end
function bgReset() end
function fadeInInit() end
function playBgm() end
function start.f_selectReset(hardReset)
	table.insert(calls, 'reset ' .. tostring(hardReset))
	for side = 1, 2 do
		start.p[side].t_selected = {}
		start.p[side].t_selTemp = {}
	end
end
function start.f_clearOnlineRematchState()
	start.onlineNextAction = nil
	start.onlineRematchSnapshot = nil
end
function start.f_prepareOnlineRematchSnapshot(snap) return snap end
function start.f_startOnlineP2P() return true end
function start.f_waitOnlineP2P() return true end
function start.f_leaveOnlineSession() table.insert(calls, 'leave') end
function launchFight(data)
	table.insert(calls, 'fight')
	for side = 1, 2 do
		for i, v in ipairs(data['p' .. side .. 'char']) do
			start.p[side].t_selected[i] = {ref = v.ref, pal = v.pal}
		end
	end
	start.p[2].t_selected = {}
	start.p[2].t_selTemp = {}
	start.onlineNextAction = DECISION
	return FOUGHT
end
function start.f_selectScreen()
	table.insert(calls, 'select')
	screen = {p1 = #start.p[1].t_selected, p2 = #start.p[2].t_selected, p2p = start.onlineP2PRequested}
	return false
end
start.onlineNextAction = 'rematch'
start.onlineRematchSnapshot = {version = 1, stageNo = 1, p1teammode = 'single', p2teammode = 'single',
	p1 = {{ref = 0, pal = 1}}, p2 = {{ref = 1, pal = 1}}}
`
	src += luaScriptFunction(t, "../external/script/start.lua", "start.f_selectMode")
	l := lua.NewState()
	l.SetGlobal("FOUGHT", lua.LBool(fought))
	if decision != "" {
		l.SetGlobal("DECISION", lua.LString(decision))
	}
	if err := l.DoString(src + "\nstart.f_selectMode()\n"); err != nil {
		l.Close()
		t.Fatal(err)
	}
	return l
}

func luaCalls(l *lua.LState) []string {
	var out []string
	l.GetGlobal("calls").(*lua.LTable).ForEach(func(_, v lua.LValue) { out = append(out, v.String()) })
	return out
}

// An online rematch that ends with no online decision (a draw, or nobody
// chose in time) goes on to Character Select with nothing selected, the
// select screen opening the P2P socket again as after the 'select'
// decision. Before, the rematch's P1 team stayed in t_selected and every
// pick was added to it as one more team member: P1's names stacked on the
// select screen, and the 1-character team could never be complete.
func TestOnlineRematchWithoutDecisionResetsSelection(t *testing.T) {
	l := onlineRematchSelectLua(t, true, "")
	defer l.Close()
	screen, ok := l.GetGlobal("screen").(*lua.LTable)
	if !ok {
		t.Fatalf("no select screen after the rematch; calls %v", luaCalls(l))
	}
	if n := lua.LVAsNumber(screen.RawGetString("p1")); n != 0 {
		t.Errorf("select screen starts with %v P1 selections, want 0 (calls %v)", n, luaCalls(l))
	}
	if n := lua.LVAsNumber(screen.RawGetString("p2")); n != 0 {
		t.Errorf("select screen starts with %v P2 selections, want 0", n)
	}
	if !lua.LVAsBool(screen.RawGetString("p2p")) {
		t.Error("select screen after the rematch does not ask for the P2P socket")
	}
	want := []string{"reset true", "fight", "reset false", "select", "leave"}
	if got := luaCalls(l); len(got) != len(want) {
		t.Errorf("calls %v, want %v", got, want)
	} else {
		for i := range want {
			if got[i] != want[i] {
				t.Errorf("calls %v, want %v", got, want)
				break
			}
		}
	}
}

// A rematch quit without an online decision (launchFight returns false,
// nothing chosen: Esc) still goes back to the online session's menu, with
// no select screen and no reset. A decided rematch (launchFight returns
// false with the decision set) takes that decision instead: 'select' opens
// Character Select with nothing selected.
func TestOnlineRematchQuitWithoutDecisionLeaves(t *testing.T) {
	l := onlineRematchSelectLua(t, false, "")
	defer l.Close()
	if l.GetGlobal("screen") != lua.LNil {
		t.Errorf("select screen shown after a quit rematch; calls %v", luaCalls(l))
	}
	want := []string{"reset true", "fight", "leave"}
	got := luaCalls(l)
	if len(got) != len(want) {
		t.Fatalf("calls %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("calls %v, want %v", got, want)
		}
	}
}

func TestOnlineRematchDecidedSelectOpensEmptySelect(t *testing.T) {
	l := onlineRematchSelectLua(t, false, "select")
	defer l.Close()
	screen, ok := l.GetGlobal("screen").(*lua.LTable)
	if !ok {
		t.Fatalf("no select screen after a rematch decided 'select'; calls %v", luaCalls(l))
	}
	if n := lua.LVAsNumber(screen.RawGetString("p1")); n != 0 {
		t.Errorf("select screen starts with %v P1 selections, want 0 (calls %v)", n, luaCalls(l))
	}
	if !lua.LVAsBool(screen.RawGetString("p2p")) {
		t.Error("select screen after the rematch does not ask for the P2P socket")
	}
}
