-- The ONLINE SERVER screen (title menu item onlineserver): the game's
-- servers, from its shipped profiles and its signed server list
-- (nakama.serverList, src/nakama_serverlist.go), with their pings. The
-- player picks one, or the automatic choice (the nearest).
--
-- The screen uses the lobby search screen's elements ([Lobby Info]
-- browser.*, [LobbyBgDef]) and its keys: browser.list.next/previous move
-- through the list, browser.menu.done picks, browser.menu.cancel goes back.
-- So every screenpack's own button setup works here too. The texts below
-- can be replaced by a screenpack's or a module's Lua.

local servers = {}

servers.text = {
	title = 'ONLINE SERVER',
	count = '%d SERVERS',
	auto = 'AUTOMATIC (NEAREST)',
	auto_on = '%s  %s',
	auto_pending = 'PICKED WHEN YOU GO ONLINE',
	auto_manual = 'NOT USED: YOU PICKED A SERVER',
	auto_off = 'AUTOMATIC: OFF',
	ping = '%d ms',
	ping_unknown = '-- ms',
	selected = '> %s',
	by = 'by %s',
	shipped = 'built into the game',
	pinging = 'PINGING...',
	fetching = 'UPDATING THE LIST...',
	footer = 'Name, rating and friends are separate on each server.',
	switch = 'Switch to %s?\nYour account there is separate from this one.',
	switch_auto = 'Use the nearest server?\nYour account on another server is separate from this one.',
	auto_off_ask = 'Turn the automatic choice off?\nThe game will use %s.',
	ask_auto = '%s has servers in several regions, run by different people. To find the nearest, the game will contact each of them.',
	ask_auto_keys = 'CONFIRM: FIND THE NEAREST\nBACK: ALWAYS USE %s',
	-- Added to ask_auto for a player who already has an account on their
	-- server (sl.sticky): a yes only tells them about a closer server. No
	-- semicolon: some screenpack fonts have none.
	ask_auto_stay = 'You stay on %s. The game only tells you when another server is closer.',
	disabled = 'Server list disabled (key revoked).',
	stale = '(list not updated since %s)',
	better = 'A closer server is available: %s (SERVER menu)',
	failed = 'The server could not be chosen:\n%s',
}

-- Characters per line of the details panel and of message boxes.
servers.detailWidth = 26
servers.messageWidth = 44
-- How often the screen reads the list again, in frames.
servers.pollFrames = 10

local function info()
	return motif.lobby_info
end

local function fmt(pattern, ...)
	if pattern == nil or pattern == '' then
		return ''
	end
	local ok, out = pcall(string.format, pattern, ...)
	if ok then
		return out
	end
	return pattern
end

local function snd(pair)
	if pair ~= nil and pair[1] ~= nil and pair[1] >= 0 then
		sndPlay(motif.Snd, pair[1], pair[2])
	end
end

local function pressed(keys)
	return keys ~= nil and #keys > 0 and getInput(-1, keys)
end

local function cancelPressed(menu)
	if esc() then
		esc(false)
		return true
	end
	return pressed(menu.cancel.key)
end

-- Breaks text into lines of at most width characters, at spaces; the
-- line breaks already in text stay.
function servers.f_wrap(text, width)
	local out = {}
	local all = tostring(text or '')
	all = all .. '\n'
	for para in all:gmatch('(.-)\n') do
		local line = ''
		for word in para:gmatch('%S+') do
			if line == '' then
				line = word
			elseif #line + 1 + #word <= width then
				line = line .. ' ' .. word
			else
				table.insert(out, line)
				line = word
			end
		end
		table.insert(out, line)
	end
	return table.concat(out, '\n')
end

local function drawText(el, text, x, y, window)
	if el == nil or el.TextSpriteData == nil or text == nil or text == '' then
		return
	end
	local ts = el.TextSpriteData
	textImgReset(ts)
	if x ~= nil then
		textImgAddPos(ts, x, y)
	end
	if window ~= nil then
		textImgSetWindow(ts, window[1], window[2], window[3], window[4])
	end
	-- Literal: names come from the server list and are shown as they are.
	textImgSetText(ts, text, true)
	textImgDraw(ts)
end

local function drawBox(box, x, y)
	if box == nil or not box.visible or box.RectData == nil then
		return
	end
	local c = box.coords
	rectSetWindow(box.RectData, x + c[1], y + c[2], x + c[3] + 1, y + c[4] + 1)
	rectUpdate(box.RectData)
	rectDraw(box.RectData)
end

local function drawPanels(panels)
	if panels == nil then
		return
	end
	local names = {}
	for name in pairs(panels) do
		table.insert(names, name)
	end
	table.sort(names)
	for _, name in ipairs(names) do
		drawBox(panels[name], 0, 0)
	end
end

local function pingText(ms)
	if ms == nil or ms < 0 then
		return servers.text.ping_unknown
	end
	return fmt(servers.text.ping, ms)
end

-- The rows of the screen from a nakama.serverList() answer: the automatic
-- choice first (when the game has one), then each server. Each row is
-- {kind = 'auto'|'server', id, name, comment, ping, selected, server}.
function servers.f_rows(sl)
	local rows = {}
	local byId = {}
	for _, s in ipairs(sl.servers or {}) do
		byId[s.id] = s
	end
	if sl.auto_available then
		local comment
		if sl.auto_allowed ~= true then
			comment = servers.text.auto_off
		elseif not sl.auto then
			comment = servers.text.auto_manual
		elseif sl.selected ~= '' and byId[sl.selected] ~= nil then
			comment = fmt(servers.text.auto_on, byId[sl.selected].name, pingText(byId[sl.selected].ping_ms))
		else
			comment = servers.text.auto_pending
		end
		table.insert(rows, {kind = 'auto', id = 'auto', name = servers.text.auto, comment = comment,
			ping = '', selected = sl.auto and sl.auto_allowed == true})
	end
	for _, s in ipairs(sl.servers or {}) do
		local region = s.region_label ~= '' and s.region_label or s.region or ''
		local comment = region
		if s.operator ~= nil and s.operator ~= '' then
			comment = comment .. '  ' .. fmt(servers.text.by, s.operator)
		end
		local name = s.name
		if s.selected then
			name = fmt(servers.text.selected, name)
		end
		table.insert(rows, {kind = 'server', id = s.id, name = name, comment = comment,
			ping = pingText(s.ping_ms), selected = s.selected, server = s})
	end
	return rows
end

-- The lines under the details: the footer, then what the player should
-- know about the list.
function servers.f_notes(sl)
	local notes = {}
	if sl.disabled then
		table.insert(notes, servers.text.disabled)
	elseif sl.stale and sl.updated ~= nil then
		table.insert(notes, fmt(servers.text.stale, sl.updated))
	end
	if sl.better ~= nil then
		table.insert(notes, fmt(servers.text.better, sl.better_name or sl.better))
	end
	if sl.notice ~= nil then
		table.insert(notes, sl.notice)
	end
	table.insert(notes, servers.text.footer)
	return notes
end

local function defaultName(sl)
	for _, s in ipairs(sl.servers or {}) do
		if s.id == sl.default then
			return s.name
		end
	end
	return sl.default or ''
end

-- Asks a yes/no question with the screenpack's message box: confirm is
-- yes, back is no.
local function ask(text)
	local menu = info().browser.menu
	pressed(menu.done.key)
	pressed(menu.cancel.key)
	local yes = main.f_warning(servers.f_wrap(text, servers.messageWidth), {menu = menu}, motif.lobbybgdef)
	resetKey()
	return yes
end

-- The text of the first-run question. A player who already has an
-- account on their automatic choice (sl.sticky and sl.auto) is told that
-- they stay there, and BACK keeps them there too. A manual choice is not
-- kept by a yes (the automatic choice picks again), so it gets the plain
-- question.
function servers.f_askAutoText(sl)
	local title = sl.title ~= nil and sl.title ~= '' and sl.title or 'This game'
	local text = fmt(servers.text.ask_auto, title)
	local backName = defaultName(sl)
	if sl.sticky and sl.auto ~= false and servers.text.ask_auto_stay ~= nil and servers.text.ask_auto_stay ~= '' then
		local name = sl.selected_name ~= nil and sl.selected_name ~= '' and sl.selected_name or backName
		text = text .. ' ' .. fmt(servers.text.ask_auto_stay, name)
		backName = name
	end
	return servers.f_wrap(text, servers.messageWidth) .. '\n\n' .. fmt(servers.text.ask_auto_keys, backName)
end

-- The first-run question of the automatic choice (online.lua asks it
-- before the first connection too). true: find the nearest (for a player
-- who stays on their server: look for a closer one), false: always the
-- default server.
function servers.f_askAuto(sl, background)
	local text = servers.f_askAutoText(sl)
	local sec = {menu = info().browser.menu}
	if motif.title_info ~= nil and motif.title_info.menu ~= nil then
		sec = motif.title_info
	end
	local yes = main.f_warning(text, sec, background or motif.lobbybgdef)
	resetKey()
	return yes
end

local function warnFailed(err)
	local menu = info().browser.menu
	main.f_warning(servers.f_wrap(fmt(servers.text.failed, tostring(err or '')), servers.messageWidth), {menu = menu}, motif.lobbybgdef)
	resetKey()
end

-- Acts on the row the player picked.
local function choose(sl, row)
	if row.kind == 'auto' then
		if sl.auto_allowed ~= true then
			if not servers.f_askAuto(sl) then
				return
			end
			nakama.setAutoAllowed(true)
		elseif sl.auto then
			if ask(fmt(servers.text.auto_off_ask, defaultName(sl))) then
				nakama.setAutoAllowed(false)
			end
			return
		elseif not ask(servers.text.switch_auto) then
			return
		end
		local ok, err = nakama.selectServer('auto')
		if not ok then
			warnFailed(err)
			return
		end
		nakama.refreshServers(true)
		return
	end
	if row.selected and not sl.auto then
		return
	end
	if not row.selected and not ask(fmt(servers.text.switch, row.server.name)) then
		return
	end
	local ok, err = nakama.selectServer(row.id)
	if not ok then
		warnFailed(err)
	end
end

local function drawScreen(sl, rows, sel, top)
	local bi = info().browser
	local li = bi.list
	local bg = motif.lobbybgdef
	clearColor(bg.bgclearcolor[1], bg.bgclearcolor[2], bg.bgclearcolor[3])
	bgDraw(bg.BGDef, 0)
	drawPanels(bi.panel)
	drawText(bi.title, servers.text.title)
	drawText(bi.count, fmt(servers.text.count, #(sl.servers or {})))
	if sl.state == 'pinging' then
		drawText(bi.account, servers.text.pinging)
	elseif sl.state == 'fetching' then
		drawText(bi.account, servers.text.fetching)
	end
	local visible = math.max(1, li.visibleitems or 5)
	drawBox(li.box, li.pos[1], li.pos[2])
	for n = 1, visible do
		local i = top + n - 1
		local row = rows[i]
		if row == nil then
			break
		end
		local x = li.pos[1] + (n - 1) * li.spacing[1]
		local y = li.pos[2] + (n - 1) * li.spacing[2]
		local rowEl = i == sel and li.active or li.row
		drawBox(rowEl.box, x + (rowEl.offset ~= nil and rowEl.offset[1] or 0), y + (rowEl.offset ~= nil and rowEl.offset[2] or 0))
		local c = rowEl.box.coords
		local window = rowEl.box.visible and {x + c[1], y + c[2], x + c[3], y + c[4] + 1} or nil
		drawText(li.name, row.name, x, y, window)
		drawText(li.comment, row.comment, x, y, window)
		drawText(li.players, row.ping, x, y)
	end
	if top > 1 then
		main.f_animPosDraw(li.arrow.up.AnimData)
	end
	if top + visible - 1 < #rows then
		main.f_animPosDraw(li.arrow.down.AnimData)
	end
	local d = bi.detail
	local x, y = d.pos[1], d.pos[2]
	drawBox(d.box, x, y)
	local c = d.box.coords
	local window = d.box.visible and {x + c[1], y + c[2], x + c[3], y + c[4] + 1} or nil
	local row = rows[sel]
	if row ~= nil and row.server ~= nil then
		local s = row.server
		drawText(d.name, s.name, x, y, window)
		drawText(d.comment, s.region_label ~= '' and s.region_label or s.region, x, y, window)
		drawText(d.code, pingText(s.ping_ms), x, y, window)
		drawText(d.host, s.operator ~= '' and fmt(servers.text.by, s.operator) or servers.text.shipped, x, y, window)
	elseif row ~= nil then
		drawText(d.name, row.name, x, y, window)
		drawText(d.comment, row.comment, x, y, window)
	end
	local notes = {}
	for _, note in ipairs(servers.f_notes(sl)) do
		table.insert(notes, servers.f_wrap(note, servers.detailWidth))
	end
	drawText(d.rules, table.concat(notes, '\n\n'), x, y, window)
	bgDraw(bg.BGDef, 1)
end

-- The screen. Returns when the player backs out.
function servers.f_screen()
	local bi = info().browser
	local li = bi.list
	local browserMenu = bi.menu
	local nextKeys = li.next.key
	local previousKeys = li.previous.key
	local visible = math.max(1, li.visibleitems or 5)
	nakama.refreshServers(true)
	local sl = nakama.serverList()
	local rows = servers.f_rows(sl)
	local sel, top = 1, 1
	for i, row in ipairs(rows) do
		if row.selected then
			sel = i
			break
		end
	end
	top = math.max(1, sel - visible + 1)
	bgReset(motif.lobbybgdef.BGDef)
	fadeInInit(info().fadein.FadeData)
	local guard = 12
	local closing = false
	local frame = 0
	while true do
		frame = frame + 1
		if frame % servers.pollFrames == 0 then
			sl = nakama.serverList()
			rows = servers.f_rows(sl)
			sel = math.min(sel, math.max(1, #rows))
		end
		if closing then
			if not fadeActive() then
				break
			end
		elseif guard > 0 then
			guard = guard - 1
		elseif fadeActive() then
			if esc() or pressed(browserMenu.cancel.key) then
				fadeSkip()
			end
		elseif cancelPressed(browserMenu) then
			snd(info().cancel.snd)
			fadeOutInit(info().fadeout.FadeData)
			closing = true
		elseif pressed(nextKeys) then
			if sel < #rows then
				snd(info().cursor.move.snd)
				sel = sel + 1
				if sel > top + visible - 1 then
					top = sel - visible + 1
				end
			end
		elseif pressed(previousKeys) then
			if sel > 1 then
				snd(info().cursor.move.snd)
				sel = sel - 1
				if sel < top then
					top = sel
				end
			end
		elseif pressed(browserMenu.done.key) and rows[sel] ~= nil then
			snd(info().cursor.done.snd)
			choose(sl, rows[sel])
			sl = nakama.serverList()
			rows = servers.f_rows(sl)
			guard = 12
		end
		drawScreen(sl, rows, sel, top)
		refresh()
	end
end

-- main.t_itemname.onlineserver: returns the function the title menu runs
-- after its fade out (nil when this build has no server list).
function servers.f_menu(t, item)
	if nakama == nil or nakama.serverList == nil then
		return nil
	end
	hook.run('main.t_itemname', t, item)
	return function()
		main.f_waitForPreloads(true)
		servers.f_screen()
		esc(false)
		resetKey()
		bgReset(motif[main.background].BGDef)
		fadeInInit(motif[main.group].fadein.FadeData)
		playBgm({source = 'motif.title', interrupt = true})
	end
end

return servers
