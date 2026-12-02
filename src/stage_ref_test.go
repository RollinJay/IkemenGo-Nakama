package main

import (
	"os"
	"regexp"
	"strings"
	"testing"

	lua "github.com/yuin/gopher-lua"
)

// luaScriptFunction returns the source of the top-level function name in a
// script: from its "function name(" line to the first "end" at the start of
// a line after it.
func luaScriptFunction(t *testing.T, path, name string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Skip(err)
	}
	src := string(b)
	start := strings.Index(src, "\nfunction "+name+"(")
	if start < 0 {
		t.Fatalf("%s: function %s not found", path, name)
	}
	loc := regexp.MustCompile(`(?m)^end\s*$`).FindStringIndex(src[start+1:])
	if loc == nil {
		t.Fatalf("%s: end of %s not found", path, name)
	}
	return src[start+1:start+1+loc[1]] + "\n"
}

// stageRefLua runs the stage key, lookup and registration functions of
// main.lua and start.lua against a stub engine: addStage resolves a path the
// way Select.AddStage does (".def" added, the stages/ folder searched, the
// file's case as on disk), and getStageInfo reports that resolved path.
func stageRefLua(t *testing.T, body string) {
	t.Helper()
	src := `
main = {t_stageDef = {['random'] = 0}, t_selStages = {}}
start = {}
added = {}
local onDisk = {
	['stages/hdbz_lookout.def'] = true,
	['stages/hdbz_chamber.def'] = true,
	['stages/hdbz_seacoast.def'] = true,
	['stages/hdbz_seacoast2.def'] = true,
	['stages/hdbz_city.def'] = true,
}
local engine = {}
function addStage(file)
	table.insert(added, file)
	local def = file:gsub('\\', '/')
	if not def:lower():match('%.def$') then
		def = def .. '.def'
	end
	for _, path in ipairs({def, 'stages/' .. def}) do
		if onDisk[path:lower()] then
			table.insert(engine, path:lower())
			return true
		end
	end
	return false
end
function getStageInfo(n)
	return {name = engine[n], def = engine[n], portraitscale = 1, localcoord = 320, attachedchardef = ''}
end
function getStageNo() return -1 end
function animNew() return {} end
function gameOption() return 1 end
function main.f_materializeStagePortrait() end
function check(ok, msg)
	if not ok then error(msg, 2) end
end
`
	src += luaScriptFunction(t, "../external/script/main.lua", "main.f_stageKey")
	src += luaScriptFunction(t, "../external/script/main.lua", "main.f_findStageRef")
	src += luaScriptFunction(t, "../external/script/main.lua", "main.f_addStage")
	src += luaScriptFunction(t, "../external/script/start.lua", "start.f_plainDefName")
	src += luaScriptFunction(t, "../external/script/start.lua", "start.f_getStageRef")
	l := lua.NewState()
	defer l.Close()
	if err := l.DoString(src + body); err != nil {
		t.Fatal(err)
	}
}

// One stage is one key however a path names it.
func TestStageKeyNormalised(t *testing.T) {
	stageRefLua(t, `
		local cases = {
			{[[stages\HDBZ_chamber.def]], 'stages/hdbz_chamber.def'},
			{'stages/hdbz_chamber.def', 'stages/hdbz_chamber.def'},
			{'Stages/HDBZ_Chamber.DEF', 'stages/hdbz_chamber.def'},
			{[[.\stages\\HDBZ_seacoast]], 'stages/hdbz_seacoast.def'},
			{' ./stages//hdbz_seacoast2.def ', 'stages/hdbz_seacoast2.def'},
			{'hdbz_city', 'hdbz_city.def'},
			{'stages/pack.zip', 'stages/pack.zip'},
			{'random', 'random'},
			{'', ''},
		}
		for _, c in ipairs(cases) do
			local got = main.f_stageKey(c[1])
			check(got == c[2], c[1] .. ' -> ' .. got .. ', want ' .. c[2])
		end
	`)
}

// The file named in an online stream header (sys.stage.def: forward
// slashes, the case on disk) finds the stage select.def listed with
// backslashes and other case, without adding it again; seacoast is not
// confused with seacoast2; a path select.def gave without the folder is
// found by the file the engine resolved.
func TestStageRefFindsSelectDefEntry(t *testing.T) {
	stageRefLua(t, `
		for _, line in ipairs({[[stages\HDBZ_lookout.def]], [[stages\HDBZ_chamber.def]], [[stages\HDBZ_seacoast.def]], [[stages\HDBZ_seacoast2.def]], 'hdbz_city'}) do
			check(main.f_addStage(line) ~= nil, 'not added: ' .. line)
		end
		local before = #added
		local want = {
			['stages/hdbz_lookout.def'] = 1,
			['stages/hdbz_chamber.def'] = 2,
			['stages/hdbz_seacoast.def'] = 3,
			['stages/hdbz_seacoast2.def'] = 4,
			['stages/hdbz_city.def'] = 5,
			[ [[stages\HDBZ_chamber.def]] ] = 2,
			['HDBZ_Seacoast'] = 3,
			['hdbz_city.def'] = 5,
		}
		for def, ref in pairs(want) do
			local got = start.f_getStageRef(def)
			check(got == ref, def .. ' -> ' .. tostring(got) .. ', want ' .. ref)
			check(getStageInfo(got).def == main.f_stageKey(getStageInfo(ref).def), def .. ': engine stage differs')
		end
		check(#added == before, 'a known stage was added again: ' .. tostring(added[#added]))
		check(#main.t_selStages == 5, 'stage list grew: ' .. #main.t_selStages)
	`)
}

// A stage the list does not have yet is added once and then found; one no
// game folder has gives nil (the watcher then refuses the match instead of
// playing a random stage).
func TestStageRefAddsUnknownOnce(t *testing.T) {
	stageRefLua(t, `
		check(main.f_addStage([[stages\HDBZ_lookout.def]]) == 1, 'lookout')
		local ref = start.f_getStageRef('stages/hdbz_chamber.def')
		check(ref == 2, 'chamber added as ' .. tostring(ref))
		check(start.f_getStageRef([[stages\HDBZ_Chamber.def]]) == 2, 'chamber found again')
		check(#added == 2, 'chamber added twice')
		check(start.f_getStageRef('stages/missing.def') == nil, 'missing stage gave a ref')
		check(start.f_getStageRef('random') == 0, 'random is the random stage')
	`)
}

// A forced stage is the stage the fight loads even when a mod wraps
// start.f_setStage and drops its third argument (HDBZ's dojo did, and the
// lobby's stage menu then chose another stage for a spectator).
func TestFightStageForcedPastWrapper(t *testing.T) {
	b, err := os.ReadFile("../external/script/start.lua")
	if err != nil {
		t.Skip(err)
	}
	if !regexp.MustCompile(`t\.stageNo = start\.f_fightStage\(t\.stageNo, [^\n]*t\.forceStage\)`).Match(b) {
		t.Fatal("launchFight does not set its stage through start.f_fightStage")
	}
	src := `
main = {stageMenu = true}
start = {}
selected = nil
function selectStage(n) selected = n end
function main.f_preloadBoostStage() end
-- The engine's own: a forced stage is kept, the stage menu picks otherwise.
function start.f_setStage(num, assigned, forceStage)
	if forceStage and num ~= nil then
		selectStage(num)
		return num
	end
	selectStage(17)
	return 17
end
-- A mod's wrapper that passes on two arguments.
local orig = start.f_setStage
function start.f_setStage(num, assigned)
	return orig(num, assigned)
end
`
	src += luaScriptFunction(t, "../external/script/start.lua", "start.f_fightStage")
	src += `
local got = start.f_fightStage(5, true, true)
assert(got == 5 and selected == 5, 'forced stage replaced: ' .. tostring(got) .. ' ' .. tostring(selected))
got = start.f_fightStage(5, true, false)
assert(got == 17 and selected == 17, 'unforced stage not chosen by the stage menu')
got = start.f_fightStage(nil, false, true)
assert(got == 17, 'a forced stage without a reference did not fall back')
`
	l := lua.NewState()
	defer l.Close()
	if err := l.DoString(src); err != nil {
		t.Fatal(err)
	}
}
