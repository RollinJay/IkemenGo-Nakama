-- Exit confirmation for the main menu (main.f_createMenu).
--
-- On the main menu, Back (the menu's cancel keys, or Esc: Android's Back
-- button and the iOS Back (Esc) button send Esc) moves the cursor to the
-- EXIT item. Back on EXIT, or confirming EXIT, asks "End the Game?" and the
-- game quits only on Yes. The question is drawn like the main menu (its
-- fonts, box cursor, keys and sounds) and starts on No. [Title Info]
-- exit.confirm.* keys set its text and look, and exit.confirm.enabled = 0
-- quits without asking.

local exitconfirm = {}

-- The index of the menu's EXIT item, or nil when the screenpack has none.
function exitconfirm.f_exitItem(t)
	for i, v in ipairs(t) do
		if v.itemname == 'exit' then
			return i
		end
	end
	return nil
end

-- What Back does on the main menu with the cursor on item:
--   'move', i: move the cursor to the EXIT item, index i
--   'ask':     ask before quitting (the cursor is on EXIT, or there is none)
--   'quit':    quit without asking (exit.confirm.enabled = 0)
function exitconfirm.f_backAction(t, item, enabled)
	local i = exitconfirm.f_exitItem(t)
	if i ~= nil and i ~= item then
		return 'move', i
	end
	if enabled then
		return 'ask'
	end
	return 'quit'
end

-- The menu row the cursor is drawn on for item (main.f_menuCommonCalc then
-- scrolls the list so that item is on that row).
function exitconfirm.f_cursorRow(item, visible)
	if visible == nil or visible <= 0 then
		return item
	end
	return math.min(item, visible)
end

-- Asks whether to quit. sec is the main menu's motif section
-- (motif.title_info), bg its background. Returns true for Yes; false for No,
-- the cancel keys or Esc.
function exitconfirm.f_ask(sec, bg)
	local cfg = sec.exit.confirm
	-- A private menu state, so the main menu's cursor and scrolling stay put.
	-- The footer (its button hints) stays on screen.
	local m = {menu = sec.menu, footer = sec.footer}
	local items = {
		{itemname = 'yes', displayname = cfg.yes.text, paramname = 'yes'},
		{itemname = 'no', displayname = cfg.no.text, paramname = 'no'},
	}
	local item, cursorPosY, moveTxt = 2, 2, 0
	-- The question: its own font if it has one, else the menu item font,
	-- on the menu's first row; the answers on the rows below it.
	local ownFont = cfg.TextSpriteData ~= nil and cfg.font ~= nil and (cfg.font[1] or -1) >= 0
	local heading = ownFont and cfg.TextSpriteData or sec.menu.item.TextSpriteData
	local label = main.f_itemnameUpper(cfg.text, sec.menu.item.uppercase)
	local offx = sec.menu.item.spacing[1] + cfg.items.offset[1]
	local offy = sec.menu.item.spacing[2] + cfg.items.offset[2]
	local function draw()
		clearColor(bg.bgclearcolor[1], bg.bgclearcolor[2], bg.bgclearcolor[3])
		bgDraw(bg.BGDef, 0)
		rectDraw(cfg.overlay.RectData)
		textImgReset(heading)
		if not ownFont then
			textImgAddPos(heading, cfg.offset[1], cfg.offset[2])
		end
		textImgSetText(heading, label)
		textImgDraw(heading)
		main.f_menuCommonDraw(items, item, cursorPosY, moveTxt, m, bg, true,
			{skipBG0 = true, skipTitle = true, offx = offx, offy = offy})
		refresh()
	end
	-- The button that opened the question does not answer it.
	resetKey()
	esc(false)
	local answer = false
	while true do
		-- Each frame is drawn before the buttons are read, so a button
		-- pressed on an earlier frame does not answer as well.
		draw()
		if esc() or getInput(-1, sec.menu.cancel.key) then
			esc(false)
			sndPlay(motif.Snd, sec.cancel.snd[1], sec.cancel.snd[2])
			break
		elseif getInput(-1, sec.menu.done.key) then
			if items[item].itemname == 'yes' then
				local snd = sec.cursor.done.snd.exit or sec.cursor.done.snd.default
				sndPlay(motif.Snd, snd[1], snd[2])
				answer = true
			else
				sndPlay(motif.Snd, sec.cancel.snd[1], sec.cancel.snd[2])
			end
			break
		else
			cursorPosY, moveTxt, item = main.f_menuCommonCalc(items, item, cursorPosY, moveTxt, m, sec.cursor)
		end
	end
	-- The button that answered does not also work the menu.
	resetKey()
	resetTokenGuard()
	return answer
end

return exitconfirm
