-- iOS Simulator test mod (CI only). run.sh copies it into the test game
-- folder's external/mods; it is never part of the app or a release.
--
-- It walks the game through the screens the test screenshots, as a player
-- would, by pressing the screenpack's own menu keys (no touches needed):
--   title       the title menu is on screen
--   textbox     a text box is open (main.f_drawInput, as JOIN's name box),
--               which opens the on-screen keyboard
--   selectpopup the character select screen's Start pop-up ([Select Info]
--               menu.key, HDBZ's Start on the on-screen Menu button) is open
--               over Arcade's select screen; its Back to Main Menu then
--               returns to the title. An engine without the pop-up logs
--               "SKIP selectpopup" instead and stays at the title.
--   touchbuttons  Options > Input Settings > On-screen Buttons (in On-screen
--               Controls, where the engine has that submenu) is selected
--   layout-<name> On-screen Layout set to each value in turn (R, the menu's
--               add key): default (the screenpack's), straight, vewlix,
--               arch, staggered, grid, classic; the app has the new layout
--               once the game has sent it (within 30 frames)
--   all-grid    On-screen Buttons All (all ten buttons, Start beside Menu)
--               and On-screen Layout Grid
--   all-classic the same with On-screen Layout Classic
--   sticks-classic  On-screen Sticks On, still Classic with all ten buttons
--               (an engine without On-screen Sticks logs "SKIP
--               sticks-classic"); then Sticks, Layout and Buttons go back
--               to their defaults
--   editor      back on default, Edit On-screen Buttons is confirmed, which
--               opens the app's layout editor over the buttons
-- At each step it writes "STEP <name>" to ci/steps.log in the game folder,
-- then waits until run.sh creates ci/ack-<name> (after its screenshot), or
-- for stepTimeout seconds. Problems are written as "FAIL <what>", and "DONE"
-- ends the run. Each line also goes to the game's stdout as [ios-ci].

local ci = {
	frame = 0,       -- frames drawn since the mod loaded (refresh calls)
	step = 'title',  -- current step (see steps below)
	stepFrame = nil, -- frame the current step's wait began
	stepTime = 0,    -- and the time (os.time, seconds)
	nextAction = 0,  -- no key press before this frame (menus animate)
	press = nil,     -- menu key token pressed this frame
	pressAt = -1,
	moves = 0,       -- cursor moves in the current menu, to give up on loops
	presses = 0,     -- value changes in the current step (setOption)
	textbox = false, -- inside the test's text box
	layout = 0,      -- index in layouts of the On-screen Layout value shown (0: Default)
	selectFrame = nil, -- frame the select screen was first drawn
	done = false,
}
-- Seconds to wait for an ack, as run.sh waits for each step (STEP_TIMEOUT).
-- Seconds, not frames: the frame rate follows the device (an iPhone 17 runs at
-- 120 Hz), and a slow simulator screenshot can take a while.
local stepTimeout = 120
-- On-screen Layout's values after Default, in the menu's order
-- (options.t_touchLayouts), and the frames to wait after choosing one: the
-- game tells the app every 30 frames at most (touchControlsUpdate).
local layouts = {'straight', 'vewlix', 'arch', 'staggered', 'grid', 'classic'}
local layoutWait = 60

local function log(msg)
	print('[ios-ci] ' .. msg)
	local f = io.open('ci/steps.log', 'a')
	if f then
		f:write(msg .. '\n')
		f:close()
	end
end

local function exists(path)
	local f = io.open(path, 'r')
	if f then
		f:close()
		return true
	end
	return false
end

-- First token of a screenpack key list ("D, R" or {'D', 'R'}).
local function firstKey(keys)
	if type(keys) == 'table' then
		return keys[1]
	end
	if type(keys) == 'string' then
		return keys:match('^%s*([^,%s]+)')
	end
	return nil
end

local function hasKey(keys, k)
	if type(keys) == 'table' then
		for _, v in ipairs(keys) do
			if v == k then
				return true
			end
		end
		return false
	end
	if type(keys) == 'string' then
		for v in keys:gmatch('[^,%s]+') do
			if v == k then
				return true
			end
		end
	end
	return false
end

-- Starts waiting at a step: logs it once; true once run.sh acked it (or the
-- wait timed out).
local function stepReached(name)
	if ci.stepFrame == nil then
		ci.stepFrame = ci.frame
		ci.stepTime = os.time()
		log('STEP ' .. name)
	end
	if exists('ci/ack-' .. name) then
		return true
	end
	if os.time() - ci.stepTime > stepTimeout then
		log('FAIL no ack for ' .. name)
		return true
	end
	return false
end

local function skip(name)
	log('SKIP ' .. name)
end

local function nextStep(name)
	ci.step = name
	ci.stepFrame = nil
	ci.moves = 0
	ci.presses = 0
	ci.nextAction = ci.frame + 20
end

local function pressKey(token)
	if token == nil then
		return
	end
	ci.press = token
	ci.pressAt = ci.frame
	ci.nextAction = ci.frame + 15
end

-- In menu t (item selected), moves to the item called name (or ending in
-- ".name") and confirms it when confirm is true. Returns true once it is
-- selected (and confirmed).
local function goToItem(t, item, sec, name, confirm)
	if ci.frame < ci.nextAction or fadeActive() then
		return false
	end
	local target = nil
	for i, v in ipairs(t) do
		local n = v.itemname or ''
		if n == name or n:sub(-(#name + 1)) == '.' .. name then
			target = i
			break
		end
	end
	if target == nil then
		return false
	end
	local m = sec.menu or sec
	if item ~= target then
		if ci.moves > #t * 2 then
			log('FAIL could not reach menu item ' .. name)
			ci.done = true
			return false
		end
		ci.moves = ci.moves + 1
		pressKey(firstKey(m.next.key))
		return false
	end
	if confirm then
		pressKey(firstKey(m.done.key))
	end
	return true
end

-- In options menu t, moves to the item called name and presses its add key
-- (the next value) until want() is true. True once it is.
local function setOption(t, item, sec, name, want)
	if want() then
		return true
	end
	if not goToItem(t, item, sec, name, false) then
		return false
	end
	if ci.presses > 12 then
		log('FAIL could not set ' .. name)
		ci.done = true
		return false
	end
	ci.presses = ci.presses + 1
	pressKey(firstKey((sec.menu or sec).add.key))
	return false
end

-- config.ini's [Input] value of name, without spaces, in lower case.
local function inputOption(name)
	local v = gameOption('Input.' .. name)
	if type(v) ~= 'string' then
		return v
	end
	return (v:gsub('%s', ''):lower())
end

-- Whether menu t has an item called name (or ending in ".name").
local function hasItem(t, name)
	for _, v in ipairs(t) do
		local n = v.itemname or ''
		if n == name or n:sub(-(#name + 1)) == '.' .. name then
			return true
		end
	end
	return false
end

-- Whether this engine has the select screen's Start pop-up, and the test
-- screenpack turns it on ([Select Info] menu.key).
local function selectPopupAvailable()
	return start ~= nil and type(start.f_selectPopupEnabled) == 'function' and start.f_selectPopupEnabled()
end

-- The menus ask for keys through getInput; a pressed token counts as any
-- player's, once. Once only: a submenu opened by a press starts its loop in the
-- same frame, and would take it again. The press is made from the menu's draw
-- call, which ends with refresh() (main.f_menuCommonDraw), so the menu reads
-- input one frame later: the press holds for that frame too.
local realGetInput = getInput
getInput = function(pn, ...)
	if ci.press ~= nil and ci.frame - ci.pressAt <= 1 then
		for _, keys in ipairs({...}) do
			if hasKey(keys, ci.press) then
				ci.press = nil
				return true
			end
		end
	end
	return realGetInput(pn, ...)
end

-- A test press is player 1's (choosing a menu item remaps the last controller).
local realLast = getLastInputController
if realLast ~= nil then
	getLastInputController = function(...)
		local c = realLast(...)
		if c == nil or c < 1 then
			return 1
		end
		return c
	end
end

local realRefresh = refresh
refresh = function(...)
	ci.frame = ci.frame + 1
	-- refresh() itself returns nothing.
	realRefresh(...)
	-- Leaves the test's text box once run.sh has its screenshot. After the
	-- frame, not before: refresh polls events (sys.eventUpdate), which clears
	-- esc, so main.f_drawInput would never see it.
	if ci.textbox and stepReached('textbox') then
		esc(true)
	end
end

-- One frame of the test, from the menus' draw call (t: items, item: the
-- selected one, sec: the menu's motif section).
local function drive(t, item, sec)
	if ci.step == 'title' and sec == motif.title_info and not fadeActive() then
		if stepReached('title') then
			nextStep('textbox')
		end
	elseif ci.step == 'textbox' and sec == motif.title_info and ci.frame >= ci.nextAction then
		-- JOIN's name box; the on-screen keyboard opens while Lua reads typed
		-- text (src/text_entry.go).
		local ti = motif.title_info.textinput
		ci.textbox = true
		local ok, err = pcall(main.f_drawInput,
			ti.TextSpriteData,
			(ti.text and ti.text.name) or 'iOS Simulator test',
			motif.title_info,
			motif[main.background],
			ti.overlay.RectData
		)
		ci.textbox = false
		esc(false)
		resetKey()
		if not ok then
			log('FAIL text box: ' .. tostring(err))
		end
		nextStep('selectmode')
		ci.nextAction = ci.frame + 60
	elseif ci.step == 'selectmode' and sec == motif.title_info and ci.frame >= ci.nextAction and not fadeActive() then
		-- Arcade's select screen, from the title menu (or its Arcade submenu).
		if not selectPopupAvailable() then
			skip('selectpopup')
			nextStep('options')
		elseif hasItem(t, 'arcade') then
			if goToItem(t, item, sec, 'arcade', true) then
				nextStep('selectscreen')
			end
		elseif hasItem(t, 'menuarcade') then
			if goToItem(t, item, sec, 'menuarcade', true) then
				nextStep('selectmode')
			end
		else
			log('FAIL no Arcade in the title menu')
			skip('selectpopup')
			nextStep('options')
		end
	elseif ci.step == 'selectscreen' and hasItem(t, 'yes') and hasItem(t, 'no') then
		-- A Yes/No question before the mode (external/mods/cbr.lua's "Fight
		-- the CBR AI?" and "Train the CBR AI?"): No.
		if goToItem(t, item, sec, 'no', true) then
			ci.moves = 0
			ci.nextAction = ci.frame + 20
		end
	elseif ci.step == 'selectpopup' and sec == motif.select_menu then
		if ci.frame >= ci.nextAction and stepReached('selectpopup') then
			nextStep('selectleave')
		end
	elseif ci.step == 'selectleave' and sec == motif.select_menu then
		-- Back to Main Menu, which leaves the select screen.
		if goToItem(t, item, sec, 'mainmenu', true) then
			nextStep('options')
			ci.nextAction = ci.frame + 60
		end
	elseif ci.step == 'options' and sec == motif.title_info and not hasItem(t, 'options') then
		-- Back from Arcade's submenu to the title menu, by its Back item (the
		-- title menus read their cancel keys with getInputTime, which the
		-- test does not press).
		if goToItem(t, item, sec, 'back', true) then
			ci.moves = 0
			ci.nextAction = ci.frame + 20
		end
	elseif ci.step == 'options' and sec == motif.title_info then
		if goToItem(t, item, sec, 'options', true) then
			nextStep('menuinput')
		end
	elseif ci.step == 'menuinput' and sec == motif.option_info then
		if goToItem(t, item, sec, 'menuinput', true) then
			nextStep('touchbuttons')
		end
	elseif ci.step == 'touchbuttons' and sec == motif.option_info and hasItem(t, 'menutouch') and not hasItem(t, 'touchbuttons') then
		-- Input Settings > On-screen Controls, in an engine that groups them.
		if goToItem(t, item, sec, 'menutouch', true) then
			ci.moves = 0
			ci.nextAction = ci.frame + 20
		end
	elseif ci.step == 'touchbuttons' and sec == motif.option_info then
		if goToItem(t, item, sec, 'touchbuttons', false) and stepReached('touchbuttons') then
			nextStep('touchlayout')
		end
	elseif ci.step == 'touchlayout' and sec == motif.option_info then
		if goToItem(t, item, sec, 'touchlayout', false) then
			ci.layout = 0
			nextStep('layouts')
			ci.nextAction = ci.frame + layoutWait
		end
	elseif ci.step == 'layouts' and sec == motif.option_info and ci.frame >= ci.nextAction then
		local name = layouts[ci.layout] or 'default'
		if ci.stepFrame == nil then
			local want = ci.layout == 0 and '' or name
			local got = (gameOption('Input.TouchLayout') or ''):lower()
			if got ~= want then
				log('FAIL On-screen Layout is "' .. got .. '", want "' .. want .. '"')
			end
		end
		if stepReached('layout-' .. name) then
			local m = sec.menu or sec
			-- The next value; after the last, Default again.
			pressKey(firstKey(m.add.key))
			if ci.layout < #layouts then
				ci.layout = ci.layout + 1
				ci.stepFrame = nil
				ci.nextAction = ci.frame + layoutWait
			else
				nextStep('allbuttons')
			end
		end
	elseif ci.step == 'allbuttons' and sec == motif.option_info then
		-- On-screen Buttons All: the ten buttons, Start beside Menu.
		if setOption(t, item, sec, 'touchbuttons', function() return inputOption('TouchButtons') == 'a,b,c,x,y,z,d,w,s,m' end) then
			nextStep('allgrid')
		end
	elseif ci.step == 'allgrid' and sec == motif.option_info then
		if setOption(t, item, sec, 'touchlayout', function() return inputOption('TouchLayout') == 'grid' end) then
			nextStep('all-grid')
			ci.nextAction = ci.frame + layoutWait
		end
	elseif ci.step == 'all-grid' and sec == motif.option_info and ci.frame >= ci.nextAction then
		if stepReached('all-grid') then
			nextStep('allclassic')
		end
	elseif ci.step == 'allclassic' and sec == motif.option_info then
		if setOption(t, item, sec, 'touchlayout', function() return inputOption('TouchLayout') == 'classic' end) then
			nextStep('all-classic')
			ci.nextAction = ci.frame + layoutWait
		end
	elseif ci.step == 'all-classic' and sec == motif.option_info and ci.frame >= ci.nextAction then
		if stepReached('all-classic') then
			nextStep('sticks')
		end
	elseif ci.step == 'sticks' and sec == motif.option_info then
		-- On-screen Sticks On (still Classic, all ten buttons).
		if not hasItem(t, 'touchsticks') then
			skip('sticks-classic')
			nextStep('restorelayout')
		elseif setOption(t, item, sec, 'touchsticks', function() return inputOption('TouchSticks') == true end) then
			nextStep('sticks-classic')
			ci.nextAction = ci.frame + layoutWait
		end
	elseif ci.step == 'sticks-classic' and sec == motif.option_info and ci.frame >= ci.nextAction then
		if stepReached('sticks-classic') then
			nextStep('restoresticks')
		end
	elseif ci.step == 'restoresticks' and sec == motif.option_info then
		if setOption(t, item, sec, 'touchsticks', function() return inputOption('TouchSticks') ~= true end) then
			nextStep('restorelayout')
		end
	elseif ci.step == 'restorelayout' and sec == motif.option_info then
		if setOption(t, item, sec, 'touchlayout', function() return inputOption('TouchLayout') == '' end) then
			nextStep('restorebuttons')
		end
	elseif ci.step == 'restorebuttons' and sec == motif.option_info then
		if setOption(t, item, sec, 'touchbuttons', function() return inputOption('TouchButtons') == '' end) then
			nextStep('touchedit')
			ci.nextAction = ci.frame + layoutWait
		end
	elseif ci.step == 'touchedit' and sec == motif.option_info then
		if goToItem(t, item, sec, 'touchedit', true) then
			nextStep('editor')
			ci.nextAction = ci.frame + layoutWait
		end
	elseif ci.step == 'editor' and ci.frame >= ci.nextAction then
		if stepReached('editor') then
			log('DONE')
			ci.done = true
		end
	end
end

-- The select screen draws no menu until the pop-up opens: this hook runs on
-- each of its frames, and presses the pop-up's key (menu.key) once the screen
-- has faded in. The press is read at the top of the next frame.
if hook ~= nil and hook.add ~= nil then
	hook.add('start.f_selectScreen', 'ios_ci', function()
		if ci.done or ci.step ~= 'selectscreen' then
			return
		end
		if ci.selectFrame == nil then
			ci.selectFrame = ci.frame
			ci.nextAction = ci.frame + 90
		end
		if ci.frame >= ci.nextAction and not fadeActive() then
			pressKey(firstKey(motif.select_info.menu.key))
			nextStep('selectpopup')
			-- The pop-up's own fade and cursor, before the screenshot.
			ci.nextAction = ci.frame + 30
		end
	end)
end

local realDraw = main.f_menuCommonDraw
main.f_menuCommonDraw = function(t, item, cursorPosY, moveTxt, sec, ...)
	if not ci.done then
		-- A mistake here ends the test, not the game.
		local ok, err = pcall(drive, t, item, sec)
		if not ok then
			log('FAIL ' .. tostring(err))
			ci.done = true
		end
	end
	return realDraw(t, item, cursorPosY, moveTxt, sec, ...)
end

log('LOADED runtime=' .. tostring(getRuntimeOS and getRuntimeOS() or '?'))
