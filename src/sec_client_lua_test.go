package main

import (
	"testing"

	lua "github.com/yuin/gopher-lua"
)

// The injected select.def line of the lobby-stream and rematch attacks: a
// real character, then an 'unlock' condition (Lua code) that would run on
// the next menu pass.
const injectedCharRef = `kfm, unlock = os.execute('echo pwned') --`

// secClientLua runs the roster, selection and stage checks of main.lua,
// start.lua and lobby.lua against a stub engine with a roster of kfm (ref
// 0), a randomselect cell (ref 1) and a skipslot (ref 2), and one stage.
func secClientLua(t *testing.T, body string) {
	t.Helper()
	src := `
main = {t_charDef = {}, t_selChars = {}, t_selStages = {{def = 'stages/kfm.def'}}, t_stageDef = {['stages/kfm.def'] = 1},
	t_unlockLua = {chars = {}, stages = {}, modes = {}}, t_selGrid = {}, t_bonusChars = {}}
start = {}
lobby = {}
hook = {run = function() end}
motif = {def = ''}
added = {}
paletteMax = 12
function gameOption(k) if k == 'Config.PaletteMax' then return paletteMax end return 1 end
function panicError(msg) error(msg, 0) end
function addChar(c) table.insert(added, c) return true end
function getCharName() return 'x' end
function getCharInfo(ref) return {def = 'chars/' .. main.t_selChars[ref + 1].char .. '/x.def', intro = '', ending = '', arcadepath = ''} end
function searchFile(f) return f end
function animNew() return {} end
function orderParamMode() return nil end
function addOrderChar() end
function commandAdd() end
function main.f_tableMerge(a, b) for k, v in pairs(b) do a[k] = v end return a end
function main.f_charParam(t, c)
	local k, v = c:match('^%s*(.-)%s*=%s*(.-)%s*$')
	if k then t[k] = tonumber(v) or v end
end
function main.f_syncCharPaletteData() end
function main.f_materializeCharCell() end
function main.f_loadingRefresh() end
function main.f_stageKey(def) return (def:gsub('\\', '/'):lower()) end
function main.f_findStageRef(def) return main.t_stageDef[main.f_stageKey(def)] end
function main.f_addStage(def) table.insert(added, def) return nil end
function getStageNo() return 1 end
function check(ok, msg)
	if not ok then error(msg, 2) end
end
`
	src += luaScriptFunction(t, "../external/script/main.lua", "main.f_strsplit")
	src += luaScriptFunction(t, "../external/script/main.lua", "main.f_addChar")
	for _, name := range []string{"start.f_plainDefName", "start.f_getCharRef", "start.f_getStageRef",
		"start.f_validCharRef", "start.f_validPal", "start.f_validCharEntry", "start.f_validSide",
		"start.f_validTeamModeName", "start.f_validSelection", "start.f_validRematchSnapshot",
		"start.f_validLaunchChars"} {
		src += luaScriptFunction(t, "../external/script/start.lua", name)
	}
	src += luaScriptFunction(t, "../external/script/lobby.lua", "lobby.f_watchStageName")
	src += `
start.onlineTeamModes = {single = true, simul = true, turns = true, tag = true}
start.onlineSideMax = 16
main.f_addChar('kfm', true, false)
main.f_addChar('randomselect', true, false)
main.f_addChar('skipslot', true, false)
`
	l := lua.NewState()
	defer l.Close()
	if err := l.DoString(src + body); err != nil {
		t.Fatal(err)
	}
}

// A name that would add select.def parameters ('unlock' Lua code) is never
// added as a character, and a character added at run time never gets an
// unlock condition.
func TestCharRefRefusesInjectedUnlock(t *testing.T) {
	secClientLua(t, `
		local ok = pcall(start.f_getCharRef, [[`+injectedCharRef+`]])
		check(not ok, 'an injected name was accepted')
		for _, name in ipairs({'kfm;x', 'a=b', 'kfm\n', 'kfm,order=1'}) do
			check(not pcall(start.f_getCharRef, name), 'accepted ' .. name)
		end
		check(next(main.t_unlockLua.chars) == nil, 'an unlock condition was stored')
		check(#added == 3, 'the engine was asked to add an injected character')
		-- A run-time add with an unlock parameter (a line that got past the
		-- name check) stores no unlock code; select.def's own lines still do.
		main.f_addChar('ryu, unlock = true', true, false, nil, true)
		check(next(main.t_unlockLua.chars) == nil, 'a run-time add stored an unlock condition')
		main.f_addChar('ken, unlock = true', true, false)
		check(main.t_unlockLua.chars[#main.t_selChars] == 'true', 'select.def unlock no longer parsed')
		-- Honest names still work.
		check(start.f_getCharRef('kfm') == 0, 'kfm')
		check(start.f_getCharRef('chars/ryu2/ryu2.def') ~= nil, 'a plain path')
	`)
}

// Online selections (lobby streams, rematch snapshots) take roster numbers
// of real characters only, and launchFight refuses names for online, forced
// stage (watch, rematch, replay) launches.
func TestOnlineSelectionValidation(t *testing.T) {
	secClientLua(t, `
		local good = {p1 = {{ref = 0, pal = 1}}, p2 = {{ref = 0, pal = 12}}, p1teammode = 'single', p2teammode = 'single'}
		check(start.f_validSelection(good), 'an honest selection was refused')
		local bad = {
			{p1 = {{ref = [[`+injectedCharRef+`]], pal = 1}}, p2 = {{ref = 0, pal = 1}}},
			{p1 = {[[`+injectedCharRef+`]]}, p2 = {{ref = 0, pal = 1}}},
			{p1 = {{ref = 1, pal = 1}}, p2 = {{ref = 0, pal = 1}}}, -- randomselect
			{p1 = {{ref = 2, pal = 1}}, p2 = {{ref = 0, pal = 1}}}, -- skipslot
			{p1 = {{ref = 99, pal = 1}}, p2 = {{ref = 0, pal = 1}}},
			{p1 = {{ref = -1, pal = 1}}, p2 = {{ref = 0, pal = 1}}},
			{p1 = {{ref = 0.5, pal = 1}}, p2 = {{ref = 0, pal = 1}}},
			{p1 = {{ref = 0/0, pal = 1}}, p2 = {{ref = 0, pal = 1}}},
			{p1 = {{ref = 0, pal = 13}}, p2 = {{ref = 0, pal = 1}}},
			{p1 = {{ref = 0, pal = 0}}, p2 = {{ref = 0, pal = 1}}},
			{p1 = {{ref = 0, pal = '1'}}, p2 = {{ref = 0, pal = 1}}},
			{p1 = {}, p2 = {{ref = 0, pal = 1}}},
			{p1 = {{ref = 0}}, p2 = {{ref = 0}}, p1teammode = 'os.exit'},
		}
		for i, sel in ipairs(bad) do
			check(not start.f_validSelection(sel), 'bad selection ' .. i .. ' accepted')
		end
		local many = {}
		for i = 1, 17 do many[i] = {ref = 0, pal = 1} end
		check(not start.f_validSelection({p1 = many, p2 = {{ref = 0}}}), 'too many characters accepted')
		-- anyMax: before the host's settings apply, any palette number.
		check(start.f_validSelection({p1 = {{ref = 0, pal = 40}}, p2 = {{ref = 0}}}, true), 'anyMax')
		check(not start.f_validSelection({p1 = {{ref = 0, pal = 40}}, p2 = {{ref = 0}}}), 'pal over PaletteMax')

		local snap = {version = 1, stageNo = 1, p1teammode = 'single', p2teammode = 'single', p1 = {{ref = 0, pal = 1}}, p2 = {{ref = 0, pal = 2}}}
		check(start.f_validRematchSnapshot(snap), 'an honest snapshot was refused')
		snap.stageNo = 2
		check(not start.f_validRematchSnapshot(snap), 'a stage out of range was accepted')
		snap.stageNo = 1
		snap.p1 = {{ref = [[`+injectedCharRef+`]], pal = 1}}
		check(not start.f_validRematchSnapshot(snap), 'an injected snapshot was accepted')
		check(not start.f_validRematchSnapshot({version = 2}), 'version 2')

		check(start.f_validLaunchChars({p1char = {'kfm'}, p2char = {'kfm'}}), 'offline names refused')
		check(not start.f_validLaunchChars({p1char = {'kfm'}, onlineSession = true}), 'online name accepted')
		check(not start.f_validLaunchChars({p1char = {'kfm'}, forceStage = true}), 'forced-stage name accepted')
		check(not start.f_validLaunchChars({p1char = {{ref = [[`+injectedCharRef+`]]}}}), 'table entry with a name accepted')
		check(start.f_validLaunchChars({p1char = {{ref = 0, pal = 1}}, p2char = {0}, onlineSession = true}), 'online refs refused')
	`)
}

// A stream's stage is a plain .def file inside the game's folder, unless
// the roster already has it.
func TestWatchStageName(t *testing.T) {
	secClientLua(t, `
		check(lobby.f_watchStageName('stages/kfm.def'), 'known stage')
		check(lobby.f_watchStageName('STAGES\\KFM.DEF'), 'known stage, other spelling')
		check(lobby.f_watchStageName('stages/new.def'), 'new stage in the folder')
		for _, def in ipairs({'stages/x.def, unlock = os.exit()', '/etc/x.def', 'C:/x.def', '../x.def', 'stages/../../x.def', 'stages/x.txt', ''}) do
			check(not lobby.f_watchStageName(def), 'accepted ' .. def)
		end
		check(start.f_getStageRef('stages/x.def, unlock = true') == nil, 'f_getStageRef took an injected name')
		check(#added == 3, 'an injected stage reached the engine')
	`)
}
