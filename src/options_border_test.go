package main

import (
	"os"
	"testing"

	lua "github.com/yuin/gopher-lua"
)

// optionsLuaStubs loads options.lua with an option store (opts) instead
// of the engine's config, and no screenpack items.
const optionsLuaStubs = `
opts = {
	['Video.Border.Enabled'] = false, ['Video.Border.Width'] = 0, ['Video.Border.Height'] = 0,
	['Video.GameWidth'] = 640, ['Video.GameHeight'] = 480, ['Video.Border.IntegerScale'] = false,
	['Video.WindowWidth'] = 1280, ['Video.WindowHeight'] = 960,
	['Video.Border.GameOffsetX'] = 8, ['Video.Border.GameOffsetY'] = -4,
}
gameOption = function(k) return opts[k] end
modifyGameOption = function(k, v) opts[k] = v end
motif = {option_info = {keymenu = {itemname_order = {}}, menu = {itemname_order = {}, itemname = {}, done = {key = {'a'}}, add = {key = {'R'}}, subtract = {key = {'L'}}, valuename = {yes = 'Yes', no = 'No'}},
	cursor = {move = {snd = {-1, 0}}, done = {snd = {-1, 0}}}}}
main = {f_tableCopy = function(t) return t end}
isUIKeyAction = function() return false end
sndPlay = function() end
pressedKey = nil
getInput = function(_, ...)
	for _, keys in ipairs({...}) do
		for _, k in ipairs(keys) do
			if k == pressedKey then return true end
		end
	end
	return false
end
function check(cond, what)
	if not cond then
		error(what, 2)
	end
end
options = dofile('../external/script/options.lua')
`

func runOptionsLua(t *testing.T, body string) {
	t.Helper()
	if _, err := os.Stat("../external/script/options.lua"); err != nil {
		t.Skip(err)
	}
	l := lua.NewState()
	defer l.Close()
	if err := l.DoString(optionsLuaStubs + body); err != nil {
		t.Fatal(err)
	}
}

// T8: the main Resolution list takes bordered items (OWxOH_GWxGH, review
// note 6): choosing one sets the border canvas, the game resolution and a
// window at the canvas size; the list marks it as selected, and the
// Resolution value shows the canvas and the game. A plain item clears the
// border as before. Pixel Perfect toggles Border.IntegerScale.
func TestOptionsResolutionKeys(t *testing.T) {
	runOptionsLua(t, `
		local ow, oh, gw, gh = options.f_borderedResolution('1920x1080_1280x960')
		check(ow == 1920 and oh == 1080 and gw == 1280 and gh == 960, 'not parsed')
		check(options.f_borderedResolution('640x480') == nil, 'plain item parsed as bordered')
		check(options.f_borderedResolution('x1920x1080_1280x960') == nil, 'loose match')
		check(options.t_vardisplay.resolution() == '640x480', 'plain display ' .. options.t_vardisplay.resolution())
		for _, p in ipairs({{960, 540, 640, 480}, {1280, 720, 960, 720}, {1920, 1080, 1280, 960}, {2560, 1440, 1920, 1440}, {3840, 2160, 2560, 1920}}) do
			options.f_setBordered(p[1], p[2], p[3], p[4])
			check(opts['Video.Border.Enabled'] == true and opts['Video.Border.Width'] == p[1] and opts['Video.Border.Height'] == p[2] and
				opts['Video.GameWidth'] == p[3] and opts['Video.GameHeight'] == p[4], 'not set: ' .. p[1])
			check(opts['Video.WindowWidth'] == 0 and opts['Video.WindowHeight'] == 0, 'window size kept')
			check(opts['Video.Border.GameOffsetX'] == 0 and opts['Video.Border.GameOffsetY'] == 0, 'offset kept')
			check(options.needReload, 'no reload')
			check(options.f_isBorderedResolution(p[1], p[2], p[3], p[4]), 'not recognised')
		end
		check(options.t_vardisplay.resolution() == '3840x2160 (2560x1920)', 'bordered display ' .. options.t_vardisplay.resolution())
		-- The Resolution submenu marks the bordered item that is set.
		options.f_setBordered(1920, 1080, 1280, 960)
		local sub = {items = {
			{itemname = '640x480'}, {itemname = '1920x1080_1280x960'}, {itemname = '960x540_640x480'}, {itemname = 'customres'},
		}}
		sub.loop = function() end
		local t = {items = {{itemname = 'resolution'}}, submenu = {resolution = sub}}
		pressedKey = 'a'
		options.t_itemname.resolution(t, 1)
		check(not sub.items[1].selected and sub.items[2].selected and not sub.items[3].selected and not sub.items[4].selected,
			'selection wrong with a border')
		check(t.items[1].vardisplay == '1920x1080 (1280x960)', 'value ' .. tostring(t.items[1].vardisplay))
		-- Named in the Resolution list: the name.
		motif.option_info.menu.itemname_order = {'menuvideo_resolution_1920x1080_1280x960', 'menuvideo_menuborder_borderedresolution_960x540_640x480'}
		motif.option_info.menu.itemname = {menuvideo_resolution_1920x1080_1280x960 = '1080p Bordered', menuvideo_menuborder_borderedresolution_960x540_640x480 = 'x'}
		check(options.t_vardisplay.resolution() == '1080p Bordered', 'named value ' .. options.t_vardisplay.resolution())
		options.f_setBordered(960, 540, 640, 480)
		check(options.t_vardisplay.resolution() == '960x540 (640x480)', 'only the Resolution list names it: ' .. options.t_vardisplay.resolution())
		options.f_setBordered(1920, 1080, 1280, 960)
		motif.option_info.menu.itemname_order = {}
		opts['Video.Border.Enabled'] = false
		opts['Video.GameWidth'], opts['Video.GameHeight'] = 640, 480
		options.t_itemname.resolution(t, 1)
		check(sub.items[1].selected and not sub.items[2].selected and not sub.items[3].selected, 'selection wrong without a border')
		-- Pixel Perfect.
		local item = {{}}
		options.t_itemname.borderintegerscale({items = item}, 1)
		check(opts['Video.Border.IntegerScale'] == true, 'Pixel Perfect not turned on')
		pressedKey = 'L'
		options.t_itemname.borderintegerscale({items = item}, 1)
		check(opts['Video.Border.IntegerScale'] == false, 'Pixel Perfect not turned off')
	`)
}
