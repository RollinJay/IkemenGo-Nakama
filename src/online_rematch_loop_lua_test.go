package main

import (
	"testing"

	lua "github.com/yuin/gopher-lua"
)

// rematchLoopLua runs start.f_selectMode of start.lua against a stub engine
// for an online session whose next decision is a rematch. Each fight
// launchFight starts takes the next entry of 'fights': the decision the
// rematch prompt sets before ik_rematch.lua ends the match with endMatch()
// (launchFight then returns false, as a rollback session reports the match
// as quit), or false for a quit without a decision (Esc).
func rematchLoopLua(t *testing.T, body string) {
	t.Helper()
	src := `
main = {motif = {victoryscreen = false}, background = 'bg', group = 'grp'}
motif = {bg = {}, grp = {fadein = {}}}
start = {p = {{}, {}}}
calls = {}
local function call(name) calls[name] = (calls[name] or 0) + 1 end
function count(name) return calls[name] or 0 end
function check(ok, msg)
	if not ok then error(msg, 2) end
end
function gameOption() return 0 end
function panicError(msg) error(msg, 0) end
function bgReset() end
function fadeInInit() end
function playBgm() end
function start.f_selectReset() call('selectReset') end
function start.f_startOnlineP2P() call('startP2P') return true end
function start.f_waitOnlineP2P() return true end
function start.f_leaveOnlineSession() call('leave') end
function start.f_selectScreen() call('selectScreen') return false end
online = {f_sessionActive = function() return true end}
nakama = {endNetPlay = function() call('endNetPlay') end}
snapshot = {p1 = {{ref = 0}}, p2 = {{ref = 0}}, stageNo = 1}
fights = {}
function launchFight(data)
	call('fight')
	check(data.onlineSession and data.p1char == snapshot.p1, 'rematch data')
	local decision = table.remove(fights, 1)
	if decision then
		start.onlineRematchSnapshot = snapshot
		start.onlineNextAction = decision
	end
	return false
end
`
	src += luaScriptFunction(t, "../external/script/start.lua", "start.f_clearOnlineRematchState")
	src += luaScriptFunction(t, "../external/script/start.lua", "start.f_selectMode")
	src += `
-- The first match of the session (from Character Select) left a rematch.
start.onlineRematchSnapshot = snapshot
start.onlineNextAction = 'rematch'
`
	l := lua.NewState()
	defer l.Close()
	if err := l.DoString(src + body); err != nil {
		t.Fatal(err)
	}
}

// A match a rematch started is followed by the next decision of the same
// session: more rematches, then the players' Exit, without f_selectMode
// returning to the online menu in between.
func TestOnlineRematchLoopTakesNextDecision(t *testing.T) {
	rematchLoopLua(t, `
fights = {'rematch', 'rematch', 'exit'}
start.f_selectMode()
check(count('fight') == 3, 'fights: ' .. count('fight'))
check(count('endNetPlay') == 1, 'Exit did not end the session')
check(count('selectScreen') == 0, 'Character Select shown')
check(start.onlineNextAction == nil, 'decision left: ' .. tostring(start.onlineNextAction))
`)
}

// Character Select after rematches goes to the select screen.
func TestOnlineRematchLoopCharacterSelect(t *testing.T) {
	rematchLoopLua(t, `
fights = {'rematch', 'select'}
start.f_selectMode()
check(count('fight') == 2, 'fights: ' .. count('fight'))
check(count('selectScreen') == 1, 'Character Select not shown')
check(count('endNetPlay') == 0, 'session ended')
`)
}

// A rematch fight quit without a decision (Esc) still leaves f_selectMode.
func TestOnlineRematchLoopQuitLeaves(t *testing.T) {
	rematchLoopLua(t, `
fights = {'rematch', false}
start.f_selectMode()
check(count('fight') == 2, 'fights: ' .. count('fight'))
check(count('leave') == 1, 'session not left')
check(count('selectScreen') == 0, 'Character Select shown')
`)
}
