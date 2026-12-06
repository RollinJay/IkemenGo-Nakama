-- The ONLINE SERVER screen (title menu item onlineserver): the game's
-- servers, from its shipped profiles and its signed server list
-- (nakama.serverList, src/nakama_serverlist.go), with their pings, then
-- the servers the player added (src/nakama_serveradded.go). The player
-- picks one, or the automatic choice (the nearest), adds a server (ADD
-- SERVER) or removes one they added.
--
-- The screen uses the lobby search screen's elements ([Lobby Info]
-- browser.*, [LobbyBgDef]) and its keys: browser.list.next/previous move
-- through the list, browser.menu.done picks, browser.menu.cancel goes back,
-- serverpicker.remove.key removes a server the player added (a remove key
-- that is also a confirm key confirms: by default start confirms here and
-- d removes). So every screenpack's own button setup works here too. The
-- texts below can be replaced by a screenpack's or a module's Lua.
--
-- Official servers (shipped, or in the creator's signed list) rank players
-- on the game's ranking. Unofficial ones, added by the player, each keep a
-- ranking of their own; rows carry an OFFICIAL or UNOFFICIAL tag
-- ([Lobby Info] serverpicker.official.text, serverpicker.unofficial.text).
--
-- The server picker popup (servers.f_popup, [Lobby Info] serverpicker.*)
-- is the same choice in a small menu over the title menu, before an online
-- mode starts (online.f_pickServer).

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
	-- Another region row of the selected server (same_account): the same
	-- server, so the same account; %s is the region's name.
	switch_region = 'Play from %s first?\nSame account and ranking.',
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
	-- Servers the player adds: the screen's last row, its detail line
	-- (%s: host:port), the tags when the screenpack has none, and the
	-- messages about adding and removing.
	add = 'ADD SERVER',
	add_detail = 'Add a server by its address and key.',
	added_by_you = 'added by you: %s',
	official = 'OFFICIAL',
	unofficial = 'UNOFFICIAL',
	add_failed = 'The server could not be added:\n%s',
	remove_ask = 'Remove %s?\nIts address and key are forgotten.',
	-- Under the details of a server the player added (%s: the remove
	-- key, START for s).
	remove_note = '%s: remove this server.',
	remove_failed = 'The server could not be removed:\n%s',
}

-- The longest address and server key ADD SERVER takes (characters).
servers.addressLength = 270
servers.keyLength = 128
servers.nameLength = 32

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

local function picker()
	if motif == nil then
		return nil
	end
	local li = info()
	return li ~= nil and li.serverpicker or nil
end

-- A server's tag: OFFICIAL for the game's own servers (shipped or listed;
-- a server list item without official counts as one), UNOFFICIAL for one
-- the player added.
function servers.f_tag(s)
	local sp = picker()
	if s.official == false then
		return sp ~= nil and sp.unofficial ~= nil and sp.unofficial.text or servers.text.unofficial
	end
	return sp ~= nil and sp.official ~= nil and sp.official.text or servers.text.official
end

-- host:port of a server the player added ([host]:port for IPv6).
function servers.f_address(s)
	if s.host == nil or s.host == '' then
		return ''
	end
	local host = s.host
	if host:find(':', 1, true) ~= nil then
		host = '[' .. host .. ']'
	end
	return host .. ':' .. tostring(s.port or 7350)
end

-- The rows of the screen from a nakama.serverList() answer: the automatic
-- choice first (when the game has one), then each server, then ADD SERVER
-- when withAdd. Each row is {kind = 'auto'|'server'|'add', id, name,
-- comment, ping, selected, server, tag}.
function servers.f_rows(sl, withAdd)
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
		if s.official == false then
			comment = fmt(servers.text.added_by_you, servers.f_address(s))
		end
		local name = s.name
		if s.selected then
			name = fmt(servers.text.selected, name)
		end
		table.insert(rows, {kind = 'server', id = s.id, name = name, comment = comment,
			ping = pingText(s.ping_ms), selected = s.selected, server = s, tag = servers.f_tag(s)})
	end
	if withAdd and nakama ~= nil and nakama.addServer ~= nil then
		table.insert(rows, {kind = 'add', id = 'add', name = servers.text.add, comment = servers.text.add_detail, ping = ''})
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
	-- The footer is about separate servers: not shown when every row is a
	-- region of one server (sl.groups, from builds that send it).
	if (sl.groups or 2) >= 2 then
		table.insert(notes, servers.text.footer)
	end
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

local function warnText(text)
	local menu = info().browser.menu
	main.f_warning(servers.f_wrap(text, servers.messageWidth), {menu = menu}, motif.lobbybgdef)
	resetKey()
end

local function warnFailed(err)
	warnText(fmt(servers.text.failed, tostring(err or '')))
end

-- ADD SERVER: asks for the address, the server key and a name (empty: the
-- address) with the lobby's text entry, then adds it (nakama.addServer).
-- Returns its id, or nil when the player backed out or it was refused
-- (the reason is shown).
function servers.f_add()
	if nakama.addServer == nil or lobby == nil or lobby.f_input == nil then
		return nil
	end
	local address = lobby.f_input('serveraddress', '', servers.addressLength)
	if address == nil or address:match('^%s*$') then
		return nil
	end
	local key = lobby.f_input('serverkey', '', servers.keyLength)
	if key == nil or key == '' then
		return nil
	end
	local name = lobby.f_input('servername', '', servers.nameLength)
	if name == nil then
		return nil
	end
	local id, err = nakama.addServer({name = name, address = address, server_key = key})
	if id == nil then
		warnText(fmt(servers.text.add_failed, tostring(err or '')))
		return nil
	end
	return id
end

-- Removes server s (one the player added), after a question. Returns
-- whether it was removed.
function servers.f_remove(s)
	if nakama.removeServer == nil or s == nil or s.official ~= false then
		return false
	end
	if not ask(fmt(servers.text.remove_ask, s.name)) then
		return false
	end
	local ok, err = nakama.removeServer(s.id)
	if not ok then
		warnText(fmt(servers.text.remove_failed, tostring(err or '')))
		return false
	end
	return true
end

-- The keys of remove (a key list) that are not among done (the screen's
-- confirm keys): a key that is both confirms.
function servers.f_removeKeys(remove, done)
	local isDone = {}
	for _, k in ipairs(done or {}) do
		isDone[k] = true
	end
	local out = {}
	for _, k in ipairs(remove or {}) do
		if not isDone[k] then
			table.insert(out, k)
		end
	end
	return out
end

-- The remove keys of a screen whose confirm keys are done:
-- serverpicker.remove.key without them.
local function removeKeys(done)
	local sp = picker()
	return servers.f_removeKeys(sp ~= nil and sp.remove ~= nil and sp.remove.key or nil, done)
end

-- The note that tells the remove key (servers.text.remove_note), for keys
-- from removeKeys; nil when there is none.
local function removeNote(keys)
	if keys == nil or keys[1] == nil then
		return nil
	end
	local k = keys[1]
	return fmt(servers.text.remove_note, k == 's' and 'START' or k:upper())
end

-- The question before switching to server s (a serverList() entry):
-- another region of the selected server keeps the account (same_account),
-- any other server has a separate one.
function servers.f_switchQuestion(s)
	if s.same_account then
		local region = s.region_label
		if region == nil or region == '' then
			region = (s.region ~= nil and s.region ~= '') and s.region or s.name
		end
		return fmt(servers.text.switch_region, region)
	end
	return fmt(servers.text.switch, s.name)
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
	if not row.selected and not ask(servers.f_switchQuestion(row.server)) then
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
		-- The tag goes where lobby search shows a lobby's phase.
		drawText(li.phase, row.tag, x, y)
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
		local origin = servers.text.shipped
		if s.official == false then
			origin = fmt(servers.text.added_by_you, servers.f_address(s))
		elseif s.operator ~= '' then
			origin = fmt(servers.text.by, s.operator)
		end
		drawText(d.host, origin, x, y, window)
	elseif row ~= nil then
		drawText(d.name, row.name, x, y, window)
		drawText(d.comment, row.comment, x, y, window)
	end
	local notes = {}
	local all = servers.f_notes(sl)
	local note = row ~= nil and row.server ~= nil and row.server.official == false and removeNote(removeKeys(bi.menu.done.key)) or nil
	if note ~= nil then
		table.insert(all, 1, note)
	end
	for _, note in ipairs(all) do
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
	local rows = servers.f_rows(sl, true)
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
			rows = servers.f_rows(sl, true)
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
		elseif rows[sel] ~= nil and rows[sel].server ~= nil and rows[sel].server.official == false and pressed(removeKeys(browserMenu.done.key)) then
			snd(info().cursor.done.snd)
			servers.f_remove(rows[sel].server)
			sl = nakama.serverList()
			rows = servers.f_rows(sl, true)
			sel = math.min(sel, math.max(1, #rows))
			top = math.max(1, math.min(top, sel))
			guard = 12
		elseif pressed(browserMenu.done.key) and rows[sel] ~= nil then
			snd(info().cursor.done.snd)
			if rows[sel].kind == 'add' then
				servers.f_add()
				bgReset(motif.lobbybgdef.BGDef)
			else
				choose(sl, rows[sel])
			end
			sl = nakama.serverList()
			rows = servers.f_rows(sl, true)
			sel = math.min(sel, math.max(1, #rows))
			guard = 12
		end
		drawScreen(sl, rows, sel, top)
		refresh()
	end
end

-- ---------------------------------------------------------------------------
-- The server picker popup ([Lobby Info] serverpicker.*)

-- The popup's rows from a nakama.serverList() answer: one per server
-- {kind = 'server', item, id, name, value (region and ping), tag,
-- official, selected, server}, then {kind = 'add'} and {kind = 'back'}
-- (left out when the screenpack hides the item with an empty name; the
-- cancel key still backs out). item is the menu
-- item's name: 'server:<id>', 'add' or 'back'.
function servers.f_popupRows(sl, sp)
	sp = sp or picker() or {}
	local menu = sp.menu or {}
	local itemname = menu.itemname or {}
	local valuename = menu.valuename or {}
	local rows = {}
	for _, s in ipairs(sl.servers or {}) do
		local region = s.region_label ~= nil and s.region_label ~= '' and s.region_label or s.region or ''
		local ping
		if s.ping_ms == nil or s.ping_ms < 0 then
			ping = valuename.noping or servers.text.ping_unknown
		else
			ping = fmt(valuename.ping or servers.text.ping, s.ping_ms)
		end
		local value = ping
		if region ~= '' then
			value = region .. '  ' .. ping
		end
		table.insert(rows, {kind = 'server', item = 'server:' .. s.id, id = s.id, name = s.name, value = value,
			tag = servers.f_tag(s), official = s.official ~= false, selected = s.selected == true, server = s})
	end
	if itemname.add ~= nil and itemname.add ~= '' and nakama ~= nil and nakama.addServer ~= nil then
		table.insert(rows, {kind = 'add', item = 'add', name = itemname.add})
	end
	if itemname.back ~= nil and itemname.back ~= '' then
		table.insert(rows, {kind = 'back', item = 'back', name = itemname.back})
	end
	return rows
end

-- The rows that are drawn, as main.f_menuCommonDraw draws them, with
-- their positions: {row, x, y}.
local function visibleRows(m, rows)
	local menu = m.sec.menu
	local visible = menu.window ~= nil and menu.window.visibleitems or 0
	if visible == nil or visible <= 0 then
		visible = #rows
	end
	local out = {}
	local first = m.item - m.cursorPosY + 1
	for i = math.max(1, first), math.min(#rows, first + visible - 1) do
		local x = menu.pos[1] + (i - 1) * menu.item.spacing[1]
		local y = menu.pos[2] + (i - 1) * menu.item.spacing[2] - (m.moveTxt or 0)
		table.insert(out, {row = rows[i], x = x, y = y})
	end
	return out
end

-- Draws the popup over the title menu (main.menuBehind, the menu the item
-- was chosen in, drawn inactive), or over the title background.
local function drawPopup(sp, m, rows, H)
	local bg = motif[main.background]
	if bg ~= nil then
		clearColor(bg.bgclearcolor[1], bg.bgclearcolor[2], bg.bgclearcolor[3])
	end
	local behind = main.menuBehind
	if behind ~= nil and bg ~= nil then
		main.f_menuCommonDraw(behind.t, behind.item, behind.cursorPosY, behind.moveTxt, motif[main.group], bg, true, {forceInactive = true})
	elseif bg ~= nil then
		bgDraw(bg.BGDef, 0)
		bgDraw(bg.BGDef, 1)
	end
	if sp.overlay ~= nil and sp.overlay.RectData ~= nil then
		rectDraw(sp.overlay.RectData)
	end
	H.drawPanels(sp.panel)
	H.drawText(sp.title, sp.title ~= nil and sp.title.text or '')
	H.draw(m)
	for _, v in ipairs(visibleRows(m, rows)) do
		if v.row.kind == 'server' then
			H.drawText(v.row.official and sp.official or sp.unofficial, v.row.tag, v.x, v.y)
		end
	end
	local row = rows[m.item]
	if row ~= nil and sp.info ~= nil and sp.info.text ~= nil then
		local key = row.kind
		if row.kind == 'server' then
			key = row.official and 'official' or 'unofficial'
		end
		H.drawText(sp.info, sp.info.text[key] or '')
	end
end

-- The popup: returns true once the player confirmed a server (it is then
-- the chosen one: nakama.selectServer, which ends a connection to another
-- server; the current choice stays as it is, automatic included), false
-- when they backed out. ADD SERVER adds one (servers.f_add) and the remove
-- key removes one they added (servers.f_remove); the popup stays open.
function servers.f_popup()
	local sp = picker()
	if sp == nil or sp.menu == nil or lobby == nil or lobby.menuHelpers == nil then
		return true
	end
	local H = lobby.menuHelpers
	local menu = sp.menu
	local m = H.new(menu)
	local sl, rows
	local function rebuild(keep)
		rows = servers.f_popupRows(sl, sp)
		local items = {}
		for _, r in ipairs(rows) do
			table.insert(items, {itemname = r.item, displayname = r.name, vardisplay = r.value, paramname = r.item})
		end
		H.setItems(m, items)
		if keep ~= nil then
			H.select(m, keep)
		end
	end
	nakama.refreshServers(true)
	sl = nakama.serverList()
	rebuild(nil)
	for _, r in ipairs(rows) do
		if r.selected then
			H.select(m, r.item)
			break
		end
	end
	main.f_menuSnap(m.sec)
	local guard = lobby.inputGuardFrames or 12
	resetKey()
	local frame = 0
	while true do
		frame = frame + 1
		if frame % servers.pollFrames == 0 then
			sl = nakama.serverList()
			rebuild(m.items[m.item] and m.items[m.item].itemname or nil)
		end
		local row = rows[m.item]
		if guard > 0 then
			guard = guard - 1
		elseif cancelPressed(menu) then
			snd(sp.cancel.snd)
			resetKey()
			return false
		elseif row ~= nil and row.kind == 'server' and not row.official and pressed(removeKeys(menu.done.key)) then
			snd(sp.cursor.done.snd)
			servers.f_remove(row.server)
			sl = nakama.serverList()
			rebuild(row.item)
			guard = lobby.inputGuardFrames or 12
		elseif row ~= nil and pressed(menu.done.key) then
			if row.kind == 'back' then
				snd(sp.cancel.snd)
				resetKey()
				return false
			end
			snd(sp.cursor.done.snd)
			if row.kind == 'add' then
				local id = servers.f_add()
				sl = nakama.serverList()
				rebuild(id ~= nil and 'server:' .. id or row.item)
				guard = lobby.inputGuardFrames or 12
			elseif row.selected then
				resetKey()
				return true
			else
				local ok, err = nakama.selectServer(row.id)
				if ok then
					resetKey()
					return true
				end
				warnFailed(err)
				sl = nakama.serverList()
				rebuild(row.item)
				guard = lobby.inputGuardFrames or 12
			end
		else
			H.move(m, sp.cursor)
		end
		drawPopup(sp, m, rows, H)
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
