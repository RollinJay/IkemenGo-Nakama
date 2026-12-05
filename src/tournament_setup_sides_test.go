package main

import (
	"os"
	"testing"

	lua "github.com/yuin/gopher-lua"
)

// tournamentSidesStubs plays a setup's set through the real pieces that
// switch sides and keep the winner's pick: the engine's ranked set (the
// nakama API from Go), start.lua's start.f_game and its
// applyRankedCarrySelection, and tournament_match.lua. The rest is a
// stand-in:
//   - remap[pn] is the controller that drives side pn (remapInput and
//     friends, main.f_restoreInput and main.f_saveBaseRemapInput as in
//     main.lua);
//   - script[n] is who wins game n: 'a', 'b' or 'draw'; game() returns
//     the side the winner's controller drives;
//   - each player picks a new character every game (a: 100 + n, b:
//     200 + n) unless the select screen locked their side;
//   - games[n] = {aSide, chars = {side 1, side 2}} records each game;
//   - pauseAfter = n leaves the select screen after game n.
const tournamentSidesStubs = `
nakama.beginSet = realNakama.beginSet
nakama.rankedSet = realNakama.rankedSet
nakama.rankedSetRecordMatch = realNakama.rankedSetRecordMatch
nakama.rankedSetForfeit = realNakama.rankedSetForfeit
nakama.submitRankedSet = realNakama.submitRankedSet
nakama.setReady = realNakama.setReady
exitNetPlay = goExitNetPlay
begins = 0
local beginSet = nakama.beginSet
nakama.beginSet = function(t) begins = begins + 1 lastBegin = t return beginSet(t) end
online.f_submitRankedSet = function() return nakama.submitRankedSet() end
online.f_rankedSetOver = function() return tournament.f_onlineSetOver() end
remap = {1, 2}
local base = {1, 2}
getRemapInput = function(pn) return remap[pn] end
remapInput = function(pn, c) remap[pn] = c end
resetRemapInput = function() remap = {1, 2} end
gameOption = function(k) if k == 'Config.Players' then return 2 end return false end
gameMode = function() return false end
updateCommon = function() end
shutdown = function() return false end
main.f_default = function() resetRemapInput() end
main.f_saveBaseRemapInput = function() base = {remap[1], remap[2]} end
main.f_restoreInput = function() remap = {base[1], base[2]} end
local function deep(v)
	if type(v) ~= 'table' then return v end
	local out = {}
	for k, x in pairs(v) do out[k] = deep(x) end
	return out
end
main.f_tableCopy = deep
start.f_getPlayerNo = function(side) return side end
start.challenger = 0
start.p = {{}, {}}
t_reservedChars = {{}, {}}
titles = {}
motif.select_info = {title = {TextSpriteData = true}}
motif.lobby_info.tournament.call = {selecttitle = {text = 'SET %s %d-%d'}}
textImgSetText = function(_, text) table.insert(titles, text) end
script = {}
games = {}
pauseAfter = nil
finishedAt = nil
local function aSeat()
	return T.localSet.swapped and 2 or 1
end
local function sideOf(controller)
	return remap[1] == controller and 1 or 2
end
game = function()
	local n = #games
	local w = script[n]
	if w == 'draw' then
		return 0, 0
	end
	local controller = w == 'a' and aSeat() or 3 - aSeat()
	return sideOf(controller), 0
end
launchFight = function()
	start.f_game({})
	if start.rankedSetFinished then
		finishedAt = #games
		online.f_rankedSetOver()
		start.rankedSetFinished = false
		start.exit = true
	end
	return true
end
start.f_selectMode = function()
	start.rankedCarry = nil
	start.rankedSetFinished = false
	while true do
		for side = 1, 2 do
			start.p[side] = {t_selected = {}, teamMode = 0, numChars = 1}
		end
		applyRankedCarrySelection()
		local n = #games + 1
		for side = 1, 2 do
			if not start.p[side].selEnd then
				local who = remap[side] == aSeat() and 'a' or 'b'
				start.p[side].t_selected = {{ref = (who == 'a' and 100 or 200) + n}}
			end
		end
		main.f_saveBaseRemapInput()
		games[n] = {aSide = sideOf(aSeat()), chars = {start.p[1].t_selected[1].ref, start.p[2].t_selected[1].ref}}
		dofile('../external/script/tournament_match.lua')
		if start.exit then
			start.exit = false
			return
		end
		if pauseAfter == n then
			return
		end
	end
end
function aSides()
	local out = {}
	for _, g in ipairs(games) do table.insert(out, tostring(g.aSide)) end
	return table.concat(out, ' ')
end
function setCall(rules, bestOf)
	call = {set = 'W1-1', gen = 4, best_of = bestOf or 3, a = {name = 'ANNA'}, b = {name = 'BEN'}, rules = rules, state = 'playing'}
end
function newSet(swapped)
	games, titles, finishedAt, begins = {}, {}, nil, 0
	local ls = T.newLocalSet('t1', call, swapped)
	T.localSet = ls
	return ls
end
`

// runTournamentSidesLua runs body over the setup stubs with the engine's
// nakama API, start.f_game and applyRankedCarrySelection from start.lua.
func runTournamentSidesLua(t *testing.T, body string) {
	t.Helper()
	for _, f := range []string{"../external/script/tournament.lua", "../external/script/tournament_match.lua",
		"../external/script/lobby.lua"} {
		if _, err := os.Stat(f); err != nil {
			t.Skip(err)
		}
	}
	l, _ := tournamentScriptState(t, "", "")
	l.SetGlobal("goExitNetPlay", l.NewFunction(func(*lua.LState) int {
		sys.rankedSet.Reset()
		return 0
	}))
	if err := l.DoString(`realNakama = nakama`); err != nil {
		t.Fatal(err)
	}
	src := luaFunctionSource(t, "start.f_game") + luaFunctionSource(t, "applyRankedCarrySelection")
	if err := l.DoString(lobbyLuaStubs + lobbyLuaNakama + tournamentLuaSetup + tournamentSetupStubs + src +
		tournamentSidesStubs + body); err != nil {
		t.Fatal(err)
	}
}

// Switch sides on a setup: the players change sides after every game that
// counts (not after a draw), the controllers follow them, the score stays
// by seat, and the report is the same as without switching. The select
// title shows the games of the player on side 1 first. After the set the
// ranked set is gone and each controller drives its own side again.
func TestTournamentSetupSwitchSides(t *testing.T) {
	runTournamentSidesLua(t, `
		setCall({rounds = 2, switch_sides = true}, 5)
		script = {'a', 'draw', 'b', 'a', 'a'}
		local ls = newSet(false)
		check(T.f_playSet(call, ls) == 'decided', 'set not decided')
		check(begins == 1 and lastBegin['local'] == true and lastBegin.switch_sides == true and lastBegin.winner_keeps == false,
			'beginSet')
		check(lastBegin.host == 'a' and lastBegin.best_of == 5, 'host and best of')
		check(aSides() == '1 2 2 1 2', 'a sides: ' .. aSides())
		check(finishedAt == 5 and #games == 5, 'the ranked set decided at game ' .. tostring(finishedAt))
		check(ls.wins[1] == 3 and ls.wins[2] == 1 and ls.winnerSide == 1, 'wins by seat')
		local w, s = T.mapResult(ls.winnerSide, ls.wins, ls.swapped)
		check(w == 'a' and s[1] == 3 and s[2] == 1, 'report')
		check(titles[3] == 'SET W1-1 0-1' and titles[#titles] == 'SET W1-1 1-3', 'titles: ' .. table.concat(titles, ', '))
		check(nakama.rankedSet().active == false, 'ranked set left active')
		check(remap[1] == 1 and remap[2] == 2, 'controllers left swapped')
		-- a sits at controller 2: b starts on side 1.
		setCall({switch_sides = true}, 3)
		script = {'a', 'a'}
		ls = newSet(true)
		check(T.f_playSet(call, ls) == 'decided', 'swapped set')
		check(lastBegin.host == 'b' and aSides() == '2 1', 'swapped sides: ' .. aSides())
		check(ls.wins[2] == 2 and ls.winnerSide == 2, 'swapped wins by seat')
		w, s = T.mapResult(ls.winnerSide, ls.wins, ls.swapped)
		check(w == 'a' and s[1] == 2 and s[2] == 0, 'swapped report')
	`)
}

// A paused switch sides set comes back with the sides and controllers
// where they were, and the engine's count still decides with the setup's.
func TestTournamentSetupSwitchSidesAfterPause(t *testing.T) {
	runTournamentSidesLua(t, `
		setCall({switch_sides = true}, 5)
		script = {'b', 'a', 'a', 'b', 'a'}
		local ls = newSet(false)
		pauseAfter = 1
		check(T.f_playSet(call, ls) == 'paused', 'not paused')
		check(nakama.rankedSet().active == false and remap[1] == 1, 'pause kept the ranked set or the controllers')
		pauseAfter = 3
		check(T.f_playSet(call, ls) == 'paused', 'not paused again')
		pauseAfter = nil
		check(T.f_playSet(call, ls) == 'decided', 'not decided')
		check(aSides() == '1 2 1 2 1', 'a sides: ' .. aSides())
		check(finishedAt == 5 and ls.wins[1] == 3 and ls.wins[2] == 2, 'count after pauses')
		check(begins == 3, 'begins: ' .. begins)
	`)
}

// Winner keeps on a setup: the winner of a game plays the next one with
// the same character; the loser picks again.
func TestTournamentSetupWinnerKeeps(t *testing.T) {
	runTournamentSidesLua(t, `
		setCall({winner_keeps_selection = true}, 3)
		script = {'a', 'b', 'b'}
		local ls = newSet(false)
		check(T.f_playSet(call, ls) == 'decided', 'set')
		check(lastBegin.winner_keeps == true and lastBegin.switch_sides == false, 'beginSet')
		check(aSides() == '1 1 1', 'sides moved: ' .. aSides())
		check(games[1].chars[1] == 101 and games[1].chars[2] == 201, 'game 1 picks')
		check(games[2].chars[1] == 101, 'the winner (a) did not keep: ' .. games[2].chars[1])
		check(games[2].chars[2] == 202, 'the loser (b) kept: ' .. games[2].chars[2])
		check(games[3].chars[2] == 202 and games[3].chars[1] == 103, 'game 3: ' .. games[3].chars[1] .. ' ' .. games[3].chars[2])
		check(ls.wins[2] == 2 and ls.winnerSide == 2, 'wins')
		-- Both rules: the kept pick follows the winner to the other side.
		setCall({switch_sides = true, winner_keeps_selection = true}, 3)
		script = {'a', 'b', 'a'}
		ls = newSet(false)
		T.f_playSet(call, ls)
		check(aSides() == '1 2 1', 'both: sides ' .. aSides())
		check(games[2].chars[2] == 101 and games[2].chars[1] == 202, 'both: game 2 ' .. games[2].chars[1] .. ' ' .. games[2].chars[2])
	`)
}

// Without the side rules nothing changes: no ranked set, fixed sides,
// fresh picks every game; the setup's report is the same as before.
func TestTournamentSetupNoSideRules(t *testing.T) {
	runTournamentSidesLua(t, `
		setCall({rounds = 2}, 3)
		script = {'a', 'b', 'a'}
		local ls = newSet(false)
		check(T.f_playSet(call, ls) == 'decided', 'set')
		check(begins == 0 and finishedAt == nil, 'a ranked set began')
		check(aSides() == '1 1 1', 'sides moved: ' .. aSides())
		check(games[2].chars[1] == 102 and games[3].chars[2] == 203, 'a pick was kept')
		local w, s = T.mapResult(ls.winnerSide, ls.wins, ls.swapped)
		check(w == 'a' and s[1] == 2 and s[2] == 1, 'report')
		-- An engine without beginSet plays with fixed sides too.
		nakama.beginSet = nil
		setCall({switch_sides = true}, 3)
		script = {'a', 'b', 'a'}
		ls = newSet(false)
		check(T.f_playSet(call, ls) == 'decided' and aSides() == '1 1 1', 'old engine: ' .. aSides())
	`)
}

// The screen after an online set ends at once for a setup's set: it has
// no claim and no session.
func TestTournamentLocalSetOverIsQuiet(t *testing.T) {
	runTournamentSidesLua(t, `
		check(nakama.beginSet{kind = 'tournament', ['local'] = true, id = 't1', set = 'W1-1', gen = 1,
			players = {'a', 'b'}, best_of = 3, switch_sides = true} == true, 'begin')
		frameNo = 0
		check(T.f_onlineSetOver() == false and frameNo == 0, 'frames drawn: ' .. frameNo)
		goExitNetPlay()
	`)
}
