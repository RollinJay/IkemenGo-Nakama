-- Online lobbies: lobby search, lobby settings and the lobby room.
--
-- A lobby runs on the Nakama server (nakama/modules/ikemen_lobby.lua). The
-- server keeps the members, their ready states and the settings, and decides
-- who plays whom. This script shows the lobby and acts on it:
--   * lobby search lists public lobbies and joins one, or one by room ID,
--     and changes the player's online name (asked for on the first visit);
--   * lobby settings creates a lobby, or changes it for the host;
--   * the room shows the members. When this player's match starts, the
--     script plays it over a P2P netplay session (online.lua), reports the
--     result and returns to the room. The other members can watch the match
--     from the players' replay stream while it is played: in a window of
--     the room, which keeps working around it (automatically with WATCH
--     AUTO), or full screen when the screenpack has no window.
-- The RANKINGS screen (lobby.f_rankings) shows the game's ranked
-- leaderboard with the same screenpack sections (rankings.* keys).
-- Every element comes from [Lobby Info] and [LobbyBgDef] in the screenpack.

local lobby = {}

-- Timings in frames (60 per second). The ping and report intervals, and the
-- match clock and results countdown, run on the wall clock (os.clock): while
-- a watched match catches up, the room ticks faster than 60 times a second.
lobby.requestFrames = 60 * 12
lobby.pingInterval = 60 * 3
lobby.reportInterval = 60 * 15
lobby.inputGuardFrames = 12
-- Input ignored after a match: players mashing through the victory screen
-- would otherwise toggle READY in the room.
lobby.afterMatchGuardFrames = 60
-- Wait before listing lobbies after leaving a room: Nakama updates the
-- listing about once a second (match.label_update_interval_ms), and an
-- earlier list would still show this player in the room just left.
lobby.listDelayFrames = 75

-- Chat history kept in memory and the longest message the server accepts.
lobby.chatHistory = 50
lobby.chatLimit = 80

-- Online names: 2 to 16 characters, each one the lifebar's name fonts can
-- draw (the fight screen shows the name in place of the name of the
-- character the player controls). Names need not be unique: lobbies show a
-- tag from the account ID beside them. The server checks the length and
-- refuses control characters.
lobby.nameLength = {2, 16}
-- How long saving a name may take: a session refresh, a new sign-in and the
-- request itself can each take up to the request timeout (10 seconds).
lobby.accountFrames = 60 * 35
-- How long watching waits for the match's stream to start playing.
lobby.watchFrames = 60 * 30

-- Values offered by lobby settings, in order.
lobby.choices = {
	size = {2, 3, 4, 5, 6, 7, 8},
	format = {'queue', 'winner_stays_on', 'round_robin', 'bracket'},
	maxgames = {1, 2, 3, 4, 5, 7, 10, 15, 20, 99},
	rounds = {0, 1, 2, 3, 4, 5},
	time = {0, 30, 45, 60, 90, 99, -1},
	teams = {'any', 'single'},
	stage = {'select', 'random'},
	start = {'auto', 'host'},
	interval = {3, 5, 8, 10, 15, 20, 30},
	type = {false, true},
	-- Seconds a watched match runs behind the players; 0: nobody can watch.
	watch = {0, 1, 3, 5, 10},
}

-- Settings item -> field of the settings table sent to the server.
local FIELD = {
	size = 'size', format = 'format', maxgames = 'max_games', rounds = 'rounds',
	time = 'time', teams = 'teams', stage = 'stage', start = 'start',
	interval = 'interval', type = 'private', watch = 'watch',
}

lobby.defaultSettings = {
	name = '',
	comment = '',
	size = 8,
	format = 'queue',
	max_games = 3,
	rounds = 0,
	time = 0,
	teams = 'any',
	stage = 'select',
	start = 'auto',
	interval = 5,
	private = false,
	watch = 3,
}

-- Session state of the lobby this client is in.
local L = {
	state = nil,
	version = -1,
	stateTime = 0, -- os.clock() when the state arrived
	byId = {},
	me = nil,
	chat = {},
	muted = {},
	handledSeq = -1,
	kicked = false,
	pingAt = 0, -- os.clock() of the next ping
	reportAt = 0, -- os.clock() from which a small ping change is reported
	reportedPing = nil,
	frame = 0,
	reportedConnection = nil,
	-- Replies to asynchronous requests, filled by the nakama callbacks below.
	listReply = nil,
	createReply = nil,
	findReply = nil,
	accountReply = nil,
	accountInfo = nil,
}
lobby.session = L

-- ---------------------------------------------------------------------------
-- Helpers

-- Where the player's lobby choices are kept: WATCH AUTO / OFF and the match
-- settings' last rules.
lobby.prefsPath = 'save/lobby.json'
local prefs = nil

local function loadPrefs()
	if prefs == nil then
		prefs = {}
		-- A missing file must not raise an error, not even in a pcall: with
		-- any error gopher-lua parts the locals of the functions that are
		-- running from the functions inside them that use those (its
		-- closeAllUpvalues), and lobby.f_browser's list stays empty.
		if main == nil or main.f_fileExists == nil or main.f_fileExists(lobby.prefsPath) then
			local ok, t = pcall(jsonDecode, lobby.prefsPath)
			if ok and type(t) == 'table' then
				prefs = t
			end
		end
	end
	return prefs
end

local function savePrefs()
	local ok, err = pcall(jsonEncode, loadPrefs(), lobby.prefsPath)
	if not ok then
		print('Lobby: ' .. tostring(err))
	end
end

-- The name the player goes by, as they chose it last on any server.
local function savedName()
	local name = loadPrefs().name
	if type(name) ~= 'string' then
		return ''
	end
	return name
end

function lobby.f_savedName()
	return savedName()
end

local function saveName(name)
	if type(name) == 'string' and name ~= '' and name ~= savedName() then
		loadPrefs().name = name
		savePrefs()
	end
end

-- Screenpack texts write a line break as \n, which the engine decodes when it
-- draws a text. The lobby draws its texts as given (drawText), so that a "\n"
-- a player types in a name, lobby name or chat message stays two characters
-- instead of starting a line that could pass for another message. The
-- screenpack's own texts are decoded here instead, once per loaded motif.
local decodedInfo = nil

local function decodeTexts(t, seen)
	for k, v in pairs(t) do
		if type(v) == 'string' then
			if v:find('\\n') ~= nil then
				t[k] = (v:gsub('\\n', '\n'))
			end
		elseif type(v) == 'table' and not seen[v] then
			seen[v] = true
			decodeTexts(v, seen)
		end
	end
end

local function info()
	local t = motif.lobby_info
	if t ~= nil and t ~= decodedInfo then
		decodedInfo = t
		decodeTexts(t, {[t] = true})
	end
	return t
end

local function status()
	return online.f_status()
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

local function copy(t)
	local out = {}
	for k, v in pairs(t or {}) do
		out[k] = v
	end
	return out
end

local function snd(pair)
	if pair ~= nil and pair[1] ~= nil and pair[1] >= 0 then
		sndPlay(motif.Snd, pair[1], pair[2])
	end
end

local function eventSnd(name)
	local event = info().event
	if event ~= nil and event.snd ~= nil then
		snd(event.snd[name])
	end
end

-- Removes the last UTF-8 character of text.
local function dropLastChar(text)
	local i = #text
	while i > 0 do
		local c = text:byte(i)
		if c < 0x80 or c >= 0xC0 then
			return text:sub(1, i - 1)
		end
		i = i - 1
	end
	return ''
end

local function charCount(text)
	local n = 0
	for i = 1, #text do
		local c = text:byte(i)
		if c < 0x80 or c >= 0xC0 then
			n = n + 1
		end
	end
	return n
end

-- Draws a text element at its offset plus (x, y). window clips it:
-- x1, y1, x2, y2 in lobby coordinates.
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
	-- Literal: the screenpack's \n are already line breaks (info), and those
	-- typed by players stay as typed.
	textImgSetText(ts, text, true)
	textImgDraw(ts)
end

-- Width of text in lobby coordinates when drawn with el.
local function textWidth(el, text)
	if el == nil or el.TextSpriteData == nil or text == nil or text == '' then
		return 0
	end
	local w = textImgGetTextWidth(el.TextSpriteData, text)
	local scale = el.scale ~= nil and el.scale[1] or 1
	return w * scale
end

-- Draws a box at (x, y); gx, gy widen it to the right and upwards.
local function drawBox(box, x, y, gx, gy)
	if box == nil or not box.visible or box.RectData == nil then
		return
	end
	local c = box.coords
	gx, gy = gx or 0, gy or 0
	rectSetWindow(box.RectData, x + c[1], y + c[2] - gy, x + c[3] + gx + 1, y + c[4] + 1)
	rectUpdate(box.RectData)
	rectDraw(box.RectData)
end

local function hasArt(el)
	return el ~= nil and el.AnimData ~= nil and ((el.anim ~= nil and el.anim >= 0) or (el.spr ~= nil and el.spr[1] >= 0))
end

-- Draws an element (box, then sprite or animation, then text) at (x, y).
-- The box is placed relative to the element's offset. text replaces the
-- element's own text; %s-style patterns in the element's text are
-- formatted with the extra arguments.
local function drawElement(el, x, y, text, ...)
	if el == nil then
		return
	end
	local ox, oy = 0, 0
	if el.offset ~= nil then
		ox, oy = el.offset[1] or 0, el.offset[2] or 0
	end
	drawBox(el.box, x + ox, y + oy)
	if hasArt(el) then
		main.f_animPosDraw(el.AnimData, x, y)
	end
	local t = text
	if t == nil then
		t = fmt(el.text, ...)
	end
	drawText(el, t, x, y)
end

local function drawBackground()
	local bg = motif.lobbybgdef
	clearColor(bg.bgclearcolor[1], bg.bgclearcolor[2], bg.bgclearcolor[3])
	bgDraw(bg.BGDef, 0)
end

-- Draws a screen's panel.<name> boxes in name order.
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

local function drawForeground()
	bgDraw(motif.lobbybgdef.BGDef, 1)
end

-- Full-screen message (status.text.<key>) over the current screen.
local function drawStatus(key, ...)
	local s = info().status
	rectDraw(s.overlay.RectData)
	local text = s.text ~= nil and s.text[key] or nil
	drawText(s, fmt(text or key, ...))
end

local function playMusic(interrupt)
	local music = motif.Music
	if music ~= nil and music.lobby ~= nil and music.lobby[1] ~= nil and (music.lobby[1].bgm or '') ~= '' then
		playBgm({source = 'motif.lobby', interrupt = interrupt})
	elseif interrupt then
		playBgm({source = 'motif.title', interrupt = true})
	end
end

-- Menu items from a lobby menu's itemname order; include(name) filters them.
local function menuItems(menu, include, display)
	local t = {}
	for _, name in ipairs(menu.itemname_order or {}) do
		local text = menu.itemname[name]
		if text ~= nil and (include == nil or include(name)) then
			local shown = text
			if display ~= nil then
				shown = display(name, text) or text
			end
			table.insert(t, {itemname = name, displayname = shown, paramname = name})
		end
	end
	return t
end

-- A menu that keeps its cursor on the same item when its items change. When
-- that item is gone (SETTINGS while a match is played, for example), the
-- cursor moves to the next item that is still there (or the one before it),
-- never back to the first item: a player pressing confirm again should not
-- toggle READY by surprise.
local function newMenu(menu)
	return {sec = {menu = menu}, items = {}, item = 1, cursorPosY = 1, moveTxt = 0}
end

local function setMenuItems(m, items)
	local old = m.items or {}
	local index = {}
	for i, it in ipairs(items) do
		index[it.itemname] = i
	end
	local pick = nil
	for i = m.item, #old do
		pick = index[old[i].itemname]
		if pick ~= nil then
			break
		end
	end
	for i = m.item - 1, 1, -1 do
		if pick ~= nil then
			break
		end
		pick = index[old[i].itemname]
	end
	m.items = items
	m.item = pick or 1
	local visible = m.sec.menu.window.visibleitems
	if visible == nil or visible <= 0 then
		visible = #items
	end
	m.cursorPosY = math.min(m.item, math.max(1, visible))
	main.menuSnap = true
end

local function selectMenuItem(m, name)
	for i, it in ipairs(m.items) do
		if it.itemname == name then
			m.item = i
			local visible = m.sec.menu.window.visibleitems
			if visible == nil or visible <= 0 then
				visible = #m.items
			end
			m.cursorPosY = math.min(i, math.max(1, visible))
			main.menuSnap = true
			return
		end
	end
end

-- cursor: the move sound's owner ({move = {snd = ...}}), the lobby's when
-- nil.
local function menuMove(m, cursor)
	if #m.items == 0 then
		return
	end
	m.cursorPosY, m.moveTxt, m.item = main.f_menuCommonCalc(m.items, m.item, m.cursorPosY, m.moveTxt, m.sec, cursor or info().cursor)
end

-- offx, offy: the bordered layout's anchor (nil: the menu's own pos).
local function menuDraw(m, inactive, offx, offy)
	if #m.items == 0 then
		return
	end
	main.f_menuCommonDraw(m.items, m.item, m.cursorPosY, m.moveTxt, m.sec, motif.lobbybgdef, true,
		{skipBG0 = true, skipBG1 = true, skipTitle = true, forceInactive = inactive, offx = offx, offy = offy})
end

local function pressed(keys)
	return keys ~= nil and getInput(-1, keys)
end

local function cancelPressed(menu)
	if esc() then
		esc(false)
		return true
	end
	return pressed(menu.cancel.key)
end

-- Shows a message with the screenpack's warning screen. A button pressed
-- this frame (the confirm that led here) is consumed first: getInput reports
-- a press once per frame, so it does not also close the message.
local function warn(text)
	local menu = info().browser.menu
	pressed(menu.done.key)
	pressed(menu.cancel.key)
	main.f_warning(tostring(text or ''), {menu = menu}, motif.lobbybgdef)
	resetKey()
end

-- ---------------------------------------------------------------------------
-- Text entry

-- Ends a text entry's key: the token guard keeps the key's press as a
-- player's button (Return is Start in the default key configuration), which
-- shows one frame later, from also working the screen that follows, such as
-- closing a message about the entry.
--
-- Not while a match plays in the room's window: editText then runs inside
-- the engine's frame (game.watch_tick), and the engine's token guard would
-- also drop the watched match's own reads of the players' inputs on the next
-- frame. The room's own guard (rs.guard) covers the frames that follow
-- instead.
local function guardEntryEnd()
	if watchWindowActive ~= nil and watchWindowActive() then
		return
	end
	resetTokenGuard()
end

-- Edits entry.text from the keyboard for one frame. Returns true when
-- confirmed, false when cancelled, nil while typing.
local function editText(entry, limit)
	local ti = info().textinput
	if esc() then
		esc(false)
		resetKey()
		guardEntryEnd()
		return false
	end
	if getKey(ti.confirm.keycode) then
		resetKey()
		guardEntryEnd()
		return true
	elseif getKey(ti.truncate.keycode) then
		entry.text = dropLastChar(entry.text)
	elseif getKey(ti.trim.keycode) then
		entry.text = ''
	elseif getKey(ti.paste.keycode) then
		entry.text = entry.text .. (getClipboardString() or '')
	else
		entry.text = entry.text .. getKeyText()
	end
	resetKey()
	while charCount(entry.text) > limit do
		entry.text = dropLastChar(entry.text)
	end
	return nil
end

-- Full-screen text entry (textinput.text.<key>). Returns the text, or nil
-- when cancelled. tick() runs every frame and may return true to abort.
-- masked: the text shows as stars (a secret, such as a token).
function lobby.f_input(key, default, limit, tick, masked)
	local ti = info().textinput
	local entry = {text = default or ''}
	resetKey()
	while true do
		if tick ~= nil and tick() then
			return nil
		end
		local done = editText(entry, limit)
		if done == true then
			return entry.text
		elseif done == false then
			snd(info().cancel.snd)
			return nil
		end
		drawBackground()
		rectDraw(ti.overlay.RectData)
		local prompt = ti.text ~= nil and ti.text[key] or ''
		local shown = entry.text
		if masked then
			shown = string.rep('*', math.min(charCount(entry.text), 40))
		end
		drawText(ti, (prompt or '') .. '\n\n' .. shown .. '_')
		drawForeground()
		refresh()
	end
end

-- Full-screen message that changes, over the status overlay: text() runs
-- every frame and gives it, or nil when it is over (true is returned).
-- Back leaves it early (false).
function lobby.f_show(text)
	local s = info().status
	resetKey()
	while true do
		if esc() then
			esc(false)
			resetKey()
			return false
		end
		local t = text()
		if t == nil then
			resetKey()
			return true
		end
		drawBackground()
		rectDraw(s.overlay.RectData)
		drawText(s, t)
		drawForeground()
		refresh()
	end
end

-- ---------------------------------------------------------------------------
-- Server replies and lobby state

-- Named handlers ('lobby'): another script's nakama.on(event, fn) for the
-- same events does not replace them.
if nakama ~= nil and nakama.on ~= nil then
	nakama.on('lobby_list', function(_, ev)
		L.listReply = ev
	end, 'lobby')
	nakama.on('lobby_created', function(_, ev)
		L.createReply = ev
	end, 'lobby')
	nakama.on('lobby_found', function(_, ev)
		L.findReply = ev
	end, 'lobby')
	nakama.on('account', function(_, ev)
		L.accountInfo = ev
	end, 'lobby')
	nakama.on('account_name', function(_, ev)
		L.accountReply = ev
	end, 'lobby')
	nakama.on('leaderboard', function(_, ev)
		L.rankingsReply = ev
	end, 'lobby')
	nakama.on('ranking_info', function(_, ev)
		L.rankingInfoReply = ev
	end, 'lobby')
end

local function addChat(entry)
	table.insert(L.chat, entry)
	while #L.chat > lobby.chatHistory do
		table.remove(L.chat, 1)
	end
end

-- The name lobbies show for a member: the online name, or the account's
-- username until the player chooses a name.
local function memberName(m)
	if m == nil then
		return ''
	end
	if (m.name or '') ~= '' then
		return m.name
	end
	return m.username or ''
end

local function nameOf(userId)
	if userId == nil then
		return ''
	end
	return memberName(L.byId[userId])
end

-- A member's tag: four digits from the account ID (online.f_tag, as the
-- lobby module's tag_of), which tell members with the same name apart.
local function tagOf(userId)
	return online.f_tag(userId)
end

-- The name the fight screen shows for a member: the online name the player
-- chose, or '' (the character's name) when there is none.
local function hudName(userId)
	local m = nil
	if userId ~= nil then
		m = L.byId[userId]
	end
	if m == nil then
		return ''
	end
	return m.display_name or ''
end

-- This player's online name, or the username until one is chosen.
local function myName()
	local name = ''
	if nakama.displayName ~= nil then
		name = nakama.displayName()
	end
	if name == '' then
		name = nakama.username()
	end
	return name
end

-- Pulls the latest lobby state and the queued lobby events.
function lobby.f_poll()
	L.frame = L.frame + 1
	if nakama == nil or nakama.lobbyState == nil then
		return
	end
	local s, version = nakama.lobbyState(L.version)
	if s ~= nil then
		L.state = s
		L.stateTime = os.clock()
		L.byId = {}
		for _, m in ipairs(s.members or {}) do
			L.byId[m.user_id] = m
		end
		L.me = L.byId[nakama.userId()]
	elseif version ~= L.version then
		L.state = nil
		L.byId = {}
		L.me = nil
	end
	L.version = version
	-- The player hears in the chat log, once, when their matches have more
	-- delay.
	if L.frame % 30 == 0 and online.f_slowText ~= nil then
		local slow = online.f_slowText()
		if slow ~= nil and slow ~= L.slow then
			addChat({kind = 'error', text = slow})
			eventSnd('error')
			L.slow = slow
		end
	end
	for _, ev in ipairs(nakama.lobbyEvents()) do
		if ev.kind == 'chat' then
			if not L.muted[ev.user_id] then
				addChat({kind = 'chat', name = ev.name or ev.username or '', tag = tagOf(ev.user_id), text = ev.text or ''})
				if ev.user_id ~= nakama.userId() then
					eventSnd('chat')
				end
			end
		elseif ev.kind == 'notice' then
			addChat({kind = 'notice', notice = ev.notice, name = ev.name or ev.username or '', tag = tagOf(ev.user_id)})
			if ev.notice == 'joined' then
				eventSnd('join')
			elseif ev.notice == 'left' or ev.notice == 'kicked' then
				eventSnd('leave')
			end
		elseif ev.kind == 'error' then
			addChat({kind = 'error', text = tostring(ev.error or '')})
			eventSnd('error')
		elseif ev.kind == 'kicked' then
			L.kicked = true
		end
	end
end

-- Seconds left in the results phase, counted down locally.
local function phaseRemaining()
	if L.state == nil then
		return 0
	end
	local left = (L.state.phase_remaining or 0) - (os.clock() - L.stateTime)
	return math.max(0, math.ceil(left))
end

local function matchElapsed()
	local cur = L.state and L.state.current
	if cur == nil then
		return 0
	end
	return math.floor((cur.elapsed or 0) + (os.clock() - L.stateTime))
end

local function isHost()
	return L.me ~= nil and L.me.host == true
end

local function isQueueFormat(format)
	return format == 'queue' or format == 'winner_stays_on'
end

-- True when the current pairing includes this player and has not been played.
local function myPairingPending()
	local s = L.state
	if s == nil or s.phase ~= 'playing' or s.current == nil then
		return false
	end
	local me = nakama.userId()
	return s.current.seq ~= L.handledSeq and (s.current.player1 == me or s.current.player2 == me)
end

-- Number of bars a round trip shows with the ping element p (room.slot.ping
-- by default), or nil when it is unknown.
local function pingLevel(ping, p)
	p = p or info().room.slot.ping
	if ping == nil or ping < 0 then
		return nil
	end
	local level = 0
	for _, limit in ipairs(p.thresholds or {}) do
		if ping <= limit then
			level = level + 1
		end
	end
	return math.min(level, math.max(0, p.bars or level))
end

-- Measures the server round trip now and then and reports it to the lobby
-- when the number of bars it shows changes, together with the region and
-- the connection type (wired, wifi, mobile). The round trip to the player
-- this client plays is measured and reported by the engine while their
-- direct connection is open.
function lobby.f_tickPing()
	local now = os.clock()
	if now >= L.pingAt then
		L.pingAt = now + lobby.pingInterval / 60
		pcall(nakama.ping)
	end
	local st = status()
	local rtt = st.rtt_ms
	local connection = st.connection or ''
	if connection ~= L.reportedConnection then
		pcall(nakama.lobbySend, 'member', {connection = connection})
		L.reportedConnection = connection
	end
	if rtt == nil or rtt < 0 then
		return
	end
	local changed = L.reportedPing == nil or pingLevel(rtt) ~= pingLevel(L.reportedPing)
	if changed or (now >= L.reportAt and math.abs(rtt - L.reportedPing) >= 20) then
		pcall(nakama.lobbySend, 'member', {ping = rtt, region = st.region or '', connection = connection})
		L.reportedPing = rtt
		L.reportAt = now + lobby.reportInterval / 60
	end
end

-- Rules summary: format, rounds, time and the other rules that differ from
-- the defaults, joined with sep.
function lobby.f_rules(set, sep)
	local v = info().valuename or {}
	set = set or {}
	local parts = {}
	local format = v[set.format or 'queue'] or set.format or ''
	if set.format == 'winner_stays_on' and (v.streak_rule or '') ~= '' then
		format = format .. ' ' .. fmt(v.streak_rule, tonumber(set.max_games) or 3)
	end
	table.insert(parts, format)
	local rounds = tonumber(set.rounds) or 0
	if rounds > 0 and (v.rounds_rule or '') ~= '' then
		table.insert(parts, fmt(v.rounds_rule, rounds))
	end
	local time = tonumber(set.time) or 0
	if time > 0 and (v.time_rule or '') ~= '' then
		table.insert(parts, fmt(v.time_rule, time))
	elseif time < 0 and (v.infinite_rule or '') ~= '' then
		table.insert(parts, v.infinite_rule)
	end
	if set.teams == 'single' and (v.single_rule or '') ~= '' then
		table.insert(parts, v.single_rule)
	end
	if set.stage == 'random' and (v.random_rule or '') ~= '' then
		table.insert(parts, v.random_rule)
	end
	if set.private and (v.private_rule or '') ~= '' then
		table.insert(parts, v.private_rule)
	end
	if tonumber(set.watch) == 0 and (v.nowatch_rule or '') ~= '' then
		table.insert(parts, v.nowatch_rule)
	end
	return table.concat(parts, sep)
end

-- Waits for step() to return true or false while drawing the status
-- message key (the current screen is drawn by drawBehind, if given).
-- Returns that value, 'cancel' or 'timeout'.
local function waitFor(key, args, frames, step, drawBehind)
	local n = 0
	while frames == nil or n < frames do
		local r = step()
		if r ~= nil then
			return r
		end
		if esc() or pressed(info().browser.menu.cancel.key) then
			esc(false)
			snd(info().cancel.snd)
			return 'cancel'
		end
		drawBackground()
		if drawBehind ~= nil then
			drawBehind()
		end
		drawStatus(key, unpack(args or {}))
		drawForeground()
		refresh()
		n = n + 1
	end
	return 'timeout'
end

-- The server error of the last request, or text.
local function lastError(text)
	local st = status()
	if st.error ~= nil and st.error ~= '' then
		return st.error
	end
	return text
end

-- ---------------------------------------------------------------------------
-- Joining, creating and leaving

local function leaveLobby()
	online.f_endSession()
	if nakama ~= nil and nakama.currentMatch ~= nil and nakama.currentMatch() ~= '' then
		pcall(nakama.leaveMatch)
	end
	L.state = nil
	L.byId = {}
	L.me = nil
	L.kicked = false
end

-- Test AI (a game launched with -netplay-ai, src/netplay_testai.go): asks
-- the server whether this account may use it before creating or joining a
-- lobby (online.f_checkTestAI). Returns nil when it may (or the game has no
-- flag), or the refusal's text ('' when the player cancelled).
function lobby.f_checkTestAI()
	if online.f_testAI == nil or online.f_testAI() == nil then
		return nil
	end
	local reason = online.f_checkTestAI('lobby', true, function(key)
		drawBackground()
		drawStatus(online.f_statusText(key))
		drawForeground()
		refresh()
	end)
	if reason == nil then
		return nil
	end
	if reason == 'cancel' then
		return ''
	end
	return online.f_reasonText(reason)
end

-- Joins a lobby and waits for its first state. code is the room ID
-- (private lobbies need it). Returns true, or false and an error text.
function lobby.f_join(matchId, code)
	leaveLobby()
	nakama.clearError()
	local denied = lobby.f_checkTestAI()
	if denied ~= nil then
		return false, denied ~= '' and denied or nil
	end
	local metadata = {}
	if code ~= nil and code ~= '' then
		metadata.code = code
	end
	local ok, err = pcall(nakama.joinMatch, matchId, nil, metadata)
	if not ok then
		return false, tostring(err)
	end
	local r = waitFor('joining', nil, lobby.requestFrames, function()
		local st = status()
		if not st.connected then
			return false
		end
		if st.error ~= nil and st.error ~= '' then
			return false
		end
		if st.match_id == matchId then
			lobby.f_poll()
			if L.state ~= nil then
				return true
			end
		end
	end)
	if r ~= true then
		local reason = lastError(r == 'timeout' and 'The lobby did not answer.' or nil)
		leaveLobby()
		return false, reason
	end
	L.chat = {}
	L.slow = nil
	L.muted = {}
	L.handledSeq = L.state.current ~= nil and L.state.current.seq or -1
	L.reportedPing = nil
	L.pingAt = 0
	L.reportAt = 0
	L.reportedConnection = status().connection or ''
	pcall(nakama.lobbySend, 'member', {region = status().region or '', ping = -1, connection = L.reportedConnection})
	return true
end

-- Resolves a room ID and joins that lobby.
function lobby.f_joinCode(code)
	code = (code or ''):upper():gsub('[^%w]', '')
	if code == '' then
		return false
	end
	nakama.clearError()
	L.findReply = nil
	nakama.findLobby(code)
	local r = waitFor('finding', nil, lobby.requestFrames, function()
		if L.findReply ~= nil then
			return L.findReply.error == nil and L.findReply.match_id ~= nil
		end
		if not status().connected then
			return false
		end
	end)
	if r ~= true then
		return false, L.findReply and L.findReply.error or lastError(nil)
	end
	return lobby.f_join(L.findReply.match_id, code)
end

-- The rules a lobby's matches are played by besides its settings: the
-- options of the game that creates the lobby or changes its settings (the
-- lobby's host), "Default" rounds and time included. The server keeps them
-- with the settings (settings.rules, nakama/modules/ikemen_match_rules.lua),
-- and the host of each pairing puts them in its netplay session
-- (lobby.f_matchRules), so a lobby plays by its host's rules, not by those
-- of whichever player hosts the pairing.
function lobby.f_hostRules()
	local function opt(name)
		local ok, v = pcall(gameOption, name)
		if ok then
			return v
		end
		return nil
	end
	return {
		rounds = opt('Options.Match.Wins'),
		time = opt('Options.Time'),
		life = opt('Options.Life'),
		game_speed = opt('Options.GameSpeed'),
		max_draw_games = opt('Options.Match.MaxDrawGames'),
		auto_guard = opt('Options.AutoGuard'),
		guard_break = opt('Options.GuardBreak'),
		dizzy = opt('Options.Dizzy'),
		red_life = opt('Options.RedLife'),
	}
end

-- The rules of a pairing of a lobby with settings set: the lobby's rules
-- (of version 1; a server older than them keeps none), with the lobby's
-- rounds and time where they are not "Default".
function lobby.f_matchRules(set)
	local r = {}
	if type(set.rules) == 'table' and tonumber(set.rules.v) == 1 then
		for k, v in pairs(set.rules) do
			if k ~= 'v' then
				r[k] = v
			end
		end
	end
	local rounds = tonumber(set.rounds) or 0
	if rounds > 0 then
		r.rounds = rounds
	end
	local time = tonumber(set.time) or 0
	if time ~= 0 then
		r.time = time
	end
	return r
end

-- Creates a lobby with settings and joins it.
function lobby.f_create(settings)
	settings.rules = lobby.f_hostRules()
	nakama.clearError()
	local denied = lobby.f_checkTestAI()
	if denied ~= nil then
		return false, denied ~= '' and denied or nil
	end
	L.createReply = nil
	nakama.createLobby({settings = settings, name = settings.name, format = settings.format, max_games = settings.max_games})
	local r = waitFor('creating', nil, lobby.requestFrames, function()
		if L.createReply ~= nil then
			return L.createReply.error == nil and L.createReply.match_id ~= nil
		end
		if not status().connected then
			return false
		end
	end)
	if r ~= true then
		return false, L.createReply and L.createReply.error or lastError(nil)
	end
	local code = L.createReply.payload and L.createReply.payload.code or nil
	return lobby.f_join(L.createReply.match_id, code)
end

-- ---------------------------------------------------------------------------
-- Lobby settings

local function settingValue(name, s)
	local v = info().valuename or {}
	if name == 'name' then
		return s.name
	elseif name == 'comment' then
		if s.comment == nil or s.comment == '' then
			return v.none
		end
		return s.comment
	elseif name == 'size' then
		return fmt(v.size, s.size)
	elseif name == 'format' then
		return v[s.format] or s.format
	elseif name == 'maxgames' then
		return fmt(v.maxgames, s.max_games)
	elseif name == 'rounds' then
		if s.rounds == 0 then
			return v.default
		end
		return fmt(v.rounds, s.rounds)
	elseif name == 'time' then
		if s.time == 0 then
			return v.default
		elseif s.time < 0 then
			return v.infinite
		end
		return fmt(v.time, s.time)
	elseif name == 'teams' or name == 'stage' or name == 'start' then
		return v[s[name]] or s[name]
	elseif name == 'interval' then
		return fmt(v.interval, s.interval)
	elseif name == 'type' then
		return s.private and v.private or v.public
	elseif name == 'watch' then
		if (tonumber(s.watch) or 0) <= 0 then
			return v.off
		end
		return fmt(v.watch, s.watch)
	end
	return nil
end

local function cycle(name, s, dir)
	local list = lobby.choices[name]
	local field = FIELD[name]
	if list == nil or field == nil then
		return false
	end
	local index = 1
	for i, value in ipairs(list) do
		if value == s[field] then
			index = i
			break
		end
	end
	index = index + dir
	if index < 1 then
		index = #list
	elseif index > #list then
		index = 1
	end
	s[field] = list[index]
	return true
end

-- A settings screen (lobby settings, match settings): menu (a menu of
-- [Lobby Info], drawn in settings.menu's style), o.value(name) the value
-- shown beside an item, changed with left/right (o.cycle(name, dir), true
-- when it changed) or with confirm. o.select(name) handles confirm first:
-- 'done' or 'back' close the screen (it returns true, or nil), 'edited'
-- (after a text entry) rebuilds the menu; nil leaves the press to o.cycle.
-- o.include(name) and o.display(name, text) filter and rename items. tick()
-- runs every frame and may return true to close the screen (nil). Drawn
-- with settings.*: panels, title (o.title) and info (o.info(name)).
local function settingsScreen(menu, o)
	local si = info().settings
	local m = newMenu(menu)
	local function rebuild()
		setMenuItems(m, menuItems(menu, o.include, o.display))
		for _, it in ipairs(m.items) do
			it.vardisplay = o.value(it.itemname)
		end
	end
	rebuild()
	main.f_menuSnap(m.sec)
	local guard = lobby.inputGuardFrames
	resetKey()
	while true do
		if o.tick ~= nil and o.tick() then
			return nil
		end
		local name = m.items[m.item] and m.items[m.item].itemname or ''
		local addPressed, subtractPressed = false, false
		if guard == 0 then
			addPressed = pressed(menu.add.key)
			subtractPressed = not addPressed and pressed(menu.subtract.key)
		end
		if guard > 0 then
			guard = guard - 1
		elseif cancelPressed(menu) then
			snd(info().cancel.snd)
			return nil
		elseif addPressed or subtractPressed then
			-- getInput consumes a press, so each key is read once per frame.
			local dir = addPressed and 1 or -1
			if o.cycle(name, dir) then
				snd(info().cursor.move.snd)
				rebuild()
			end
		elseif pressed(menu.done.key) then
			local r = o.select(name)
			if r == 'done' then
				snd(info().cursor.done.snd)
				return true
			elseif r == 'back' then
				snd(info().cancel.snd)
				return nil
			elseif r == 'edited' then
				rebuild()
				guard = lobby.inputGuardFrames
			elseif o.cycle(name, 1) then
				snd(info().cursor.move.snd)
				rebuild()
			end
		else
			menuMove(m)
		end
		drawBackground()
		drawPanels(si.panel)
		drawText(si.title, o.title or '')
		menuDraw(m)
		drawText(si.info, o.info(m.items[m.item] and m.items[m.item].itemname or '') or '')
		drawForeground()
		refresh()
	end
end

-- Lobby settings. mode is 'create' or 'edit'. Returns the chosen settings,
-- or nil when cancelled. tick() runs every frame (the room keeps playing)
-- and may return true to close the screen.
function lobby.f_settings(mode, current, tick)
	local si = info().settings
	local s = copy(current)
	local v = info().valuename or {}
	local done = settingsScreen(si.menu, {
		title = si.title.text ~= nil and si.title.text[mode] or '',
		tick = tick,
		include = function(name)
			if name == 'maxgames' then
				return s.format == 'winner_stays_on'
			end
			return true
		end,
		display = function(name, text)
			if name == 'confirm' and mode == 'edit' and (v.apply or '') ~= '' then
				return v.apply
			end
		end,
		value = function(name)
			return settingValue(name, s)
		end,
		cycle = function(name, dir)
			return cycle(name, s, dir)
		end,
		select = function(name)
			if name == 'confirm' then
				if s.name == nil or s.name == '' then
					s.name = myName()
				end
				return 'done'
			elseif name == 'back' then
				return 'back'
			elseif name == 'name' or name == 'comment' then
				snd(info().cursor.done.snd)
				local text = lobby.f_input(name, s[name], name == 'name' and 24 or 40, tick)
				if text ~= nil then
					s[name] = text
				end
				return 'edited'
			end
			return nil
		end,
		info = function(name)
			return si.info.text ~= nil and si.info.text[name] or ''
		end,
	})
	if done then
		return s
	end
	return nil
end

-- ---------------------------------------------------------------------------
-- Match settings: the casual rules of a P2P game this player hosts, or of a
-- quick match search (nakama/README.md, Quick match rules). The rules are
-- those of NetplayMatchRules (src/netplay_rules.go), by their keys.

-- Menu item -> rule key, and the values each rule offers after its first,
-- not-set value (DEFAULT on the host's screen, ANY on the quick match's).
lobby.matchRuleItems = {
	rounds = 'rounds', time = 'time', life = 'life', speed = 'game_speed',
	draws = 'max_draw_games', autoguard = 'auto_guard',
	guardbreak = 'guard_break', dizzy = 'dizzy', redlife = 'red_life',
}
lobby.matchChoices = {
	rounds = {1, 2, 3, 4, 5},
	time = {30, 45, 60, 90, 99, -1},
	life = {50, 75, 100, 125, 150, 200},
	game_speed = {-3, -2, -1, 0, 1, 2, 3},
	max_draw_games = {0, 1, 2, 3},
	auto_guard = {false, true},
	guard_break = {false, true},
	dizzy = {false, true},
	red_life = {false, true},
}

-- The rules from t that are rules (by key) with a value of the right kind;
-- anything else is dropped (a hand-edited save/lobby.json).
function lobby.f_cleanRules(t)
	local out = {}
	if type(t) ~= 'table' then
		return out
	end
	for _, key in pairs(lobby.matchRuleItems) do
		local v = t[key]
		local list = lobby.matchChoices[key]
		if type(list[1]) == 'boolean' then
			if type(v) == 'boolean' then
				out[key] = v
			end
		elseif type(v) == 'number' then
			out[key] = v
		end
	end
	return out
end

-- Changes rule key of rules by dir steps: not set, then the choices in
-- order, round again. A value not among the choices (from the command line
-- or a save) moves to the choice after it.
function lobby.f_cycleRule(rules, key, dir)
	local list = lobby.matchChoices[key]
	if list == nil then
		return false
	end
	-- The value's place: 0 when not set, i for choice i, i - 0.5 just before
	-- the first larger choice i (past the end when there is none).
	local pos = 0
	local v = rules[key]
	if v ~= nil then
		pos = #list + 0.5
		for i, c in ipairs(list) do
			if c == v then
				pos = i
				break
			end
		end
		if pos > #list and type(v) == 'number' then
			for i, c in ipairs(list) do
				if c > v then
					pos = i - 0.5
					break
				end
			end
		end
	end
	local index
	if dir > 0 then
		index = math.floor(pos) + 1
	else
		index = math.ceil(pos) - 1
	end
	index = index % (#list + 1)
	if index == 0 then
		rules[key] = nil
	else
		rules[key] = list[index]
	end
	return true
end

-- A rule's value as the screen shows it.
function lobby.f_ruleText(key, value)
	local v = info().valuename or {}
	if value == nil then
		return ''
	elseif type(value) == 'boolean' then
		return value and (v.on or 'ON') or (v.off or 'OFF')
	elseif key == 'time' then
		if value < 0 then
			return v.infinite
		end
		return fmt(v.time, value)
	elseif key == 'life' then
		return fmt(v.life or '%d%%', value)
	elseif key == 'game_speed' then
		if value > 0 then
			return fmt(v.fast or 'FAST %d', value)
		elseif value < 0 then
			return fmt(v.slow or 'SLOW %d', -value)
		end
		return v.normal or 'NORMAL'
	elseif key == 'max_draw_games' then
		return fmt(v.draws or '%d', value)
	end
	return fmt(v.rounds or '%d', value)
end

-- The match settings' last choices, by mode ('host', 'quickmatch'): kept for
-- the session and in save/lobby.json.
function lobby.f_lastMatchRules(mode)
	local p = loadPrefs()
	return lobby.f_cleanRules(type(p.match_rules) == 'table' and p.match_rules[mode] or nil)
end

function lobby.f_saveMatchRules(mode, rules)
	local p = loadPrefs()
	if type(p.match_rules) ~= 'table' then
		p.match_rules = {}
	end
	p.match_rules[mode] = lobby.f_cleanRules(rules)
	savePrefs()
end

-- A ranked search's last matching scope: 'near' (players near this
-- player's level, the default) or 'open' (any ranked player); kept in
-- save/lobby.json.
function lobby.f_lastRankedMatching()
	return loadPrefs().ranked_matching == 'open' and 'open' or 'near'
end

function lobby.f_saveRankedMatching(scope)
	loadPrefs().ranked_matching = scope == 'open' and 'open' or 'near'
	savePrefs()
end

-- The REGION choice of a search by mode ('quickmatch', 'ranked'): 'priority'
-- (MY REGION FIRST: the player's region, then nearby regions, then
-- worldwide; the default) or 'open' (worldwide from the start); kept in
-- save/lobby.json (region_search).
function lobby.f_lastRegionSearch(mode)
	local p = loadPrefs()
	local t = type(p.region_search) == 'table' and p.region_search or {}
	return t[mode] == 'open' and 'open' or 'priority'
end

function lobby.f_saveRegionSearch(mode, value)
	local p = loadPrefs()
	if type(p.region_search) ~= 'table' then
		p.region_search = {}
	end
	p.region_search[mode] = value == 'open' and 'open' or 'priority'
	savePrefs()
end

-- True when the screenpack shows the match settings' item name (an empty
-- matchsettings.menu.itemname.<name> hides it).
local function matchItemShown(name)
	local ms = info() ~= nil and info().matchsettings or nil
	local names = ms ~= nil and ms.menu ~= nil and ms.menu.itemname or nil
	if names == nil or names[name] == nil then
		return false
	end
	if ms.menu.itemname_order == nil then
		return true
	end
	for _, n in ipairs(ms.menu.itemname_order) do
		if n == name then
			return true
		end
	end
	return false
end

-- The REGION choice a search of mode uses: the saved one while the screen
-- shows the region item, else 'priority' (a hidden item sends no saved
-- value: the player could neither see nor change it; the save is kept).
function lobby.f_regionSearch(mode)
	if lobby.f_matchSettingsShown(mode) and matchItemShown('region') then
		return lobby.f_lastRegionSearch(mode)
	end
	return 'priority'
end

-- True when the screenpack shows the match settings (it has the confirm
-- item; an empty matchsettings.menu.itemname.confirm turns them off). For
-- mode 'ranked', the matching or the region item is needed too.
function lobby.f_matchSettingsShown(mode)
	local ms = info() ~= nil and info().matchsettings or nil
	local shown = ms ~= nil and ms.menu ~= nil and ms.menu.itemname ~= nil and ms.menu.itemname.confirm ~= nil
		and info().settings ~= nil and info().settings.menu ~= nil
	if shown and mode == 'ranked' then
		return ms.menu.itemname.matching ~= nil or ms.menu.itemname.region ~= nil
	end
	return shown
end

-- The items of the match settings screen of mode, in order: a ranked
-- search shows only the matching scope and the region choice (first,
-- wherever the screenpack put them), Start and Back; a quick match
-- everything but the matching scope; hosting a P2P game neither (it has no
-- search). An item the screenpack hides is dropped when the menu is made.
function lobby.f_matchSettingsOrder(mode, order)
	local out = {}
	if mode == 'ranked' then
		table.insert(out, 'matching')
		table.insert(out, 'region')
	end
	for _, name in ipairs(order or {}) do
		if mode == 'ranked' then
			if name == 'confirm' or name == 'back' then
				table.insert(out, name)
			end
		elseif name ~= 'matching' and (mode ~= 'host' or name ~= 'region') then
			table.insert(out, name)
		end
	end
	return out
end

-- The REGION item's value text.
local function regionValue(v, region)
	if region == 'open' then
		return v.regionopen or 'OPEN'
	end
	return v.regionpriority or 'MY REGION FIRST'
end

-- The ranked search's screen: the matching scope, Start and Back. Returns
-- {matching = 'near' | 'open'}, or nil when the player went back.
local function rankedMatchSettings(menu, ms, v)
	-- Only the region item shown: the search is near the player's level.
	local scope = matchItemShown('matching') and lobby.f_lastRankedMatching() or 'near'
	local region = lobby.f_regionSearch('ranked')
	local done = settingsScreen(menu, {
		title = ms.title ~= nil and ms.title.text ~= nil and ms.title.text.ranked or '',
		value = function(name)
			if name == 'region' then
				return regionValue(v, region)
			elseif name ~= 'matching' then
				return nil
			elseif scope == 'open' then
				return v.matchopen or 'OPEN'
			end
			return v.matchnear or 'NEAR MY LEVEL'
		end,
		cycle = function(name, dir)
			if name == 'region' then
				region = region == 'open' and 'priority' or 'open'
				return true
			elseif name ~= 'matching' then
				return false
			end
			scope = scope == 'open' and 'near' or 'open'
			return true
		end,
		select = function(name)
			if name == 'confirm' then
				return 'done'
			elseif name == 'back' then
				return 'back'
			end
			return nil
		end,
		info = function(name)
			local t = ms.info ~= nil and ms.info.text or {}
			return t[name] or ''
		end,
	})
	esc(false)
	resetKey()
	if not done then
		return nil
	end
	if matchItemShown('matching') then
		lobby.f_saveRankedMatching(scope)
	end
	if matchItemShown('region') then
		lobby.f_saveRegionSearch('ranked', region)
	end
	return {matching = scope}, {region = region}
end

-- The match settings screen: mode is 'host' (a P2P game this player hosts:
-- not set is the host's own options), 'quickmatch' (a quick match search:
-- not set is Any) or 'ranked' (a ranked search: only whom it may meet, as
-- the server sets the rules). Returns the chosen rules ({rounds = 2, ...},
-- the rules set; {matching = 'near' | 'open'} for 'ranked') and the search
-- ({region = 'priority' | 'open'}: the REGION choice), or nil when the
-- player went back. Without the screen (turned off by the screenpack)
-- returns at once: {} (the host's options, Any), {matching = 'near'}, and
-- {region = 'priority'}. The rules stay rules only (the search is apart).
function lobby.f_matchSettings(mode)
	if not lobby.f_matchSettingsShown(mode) then
		if mode == 'ranked' then
			return {matching = 'near'}, {region = 'priority'}
		end
		return {}, {region = 'priority'}
	end
	local si = info().settings
	local ms = info().matchsettings
	local v = info().valuename or {}
	-- The lobby settings' menu (fonts, positions, cursor, keys) with the
	-- match settings' items.
	local menu = copy(si.menu)
	menu.itemname = ms.menu.itemname
	menu.itemname_order = lobby.f_matchSettingsOrder(mode, ms.menu.itemname_order)
	if mode == 'ranked' then
		return rankedMatchSettings(menu, ms, v)
	end
	local rules = lobby.f_shownMatchRules(lobby.f_lastMatchRules(mode))
	local region = mode == 'host' and 'priority' or lobby.f_regionSearch(mode)
	local own = lobby.f_hostRules()
	local function unset(key)
		if mode == 'host' then
			local text = lobby.f_ruleText(key, own[key])
			if text ~= '' and (v.defaultvalue or '') ~= '' then
				return fmt(v.defaultvalue, text)
			end
			return v.default or 'DEFAULT'
		end
		return v.any or 'ANY'
	end
	local done = settingsScreen(menu, {
		title = ms.title ~= nil and ms.title.text ~= nil and ms.title.text[mode] or '',
		value = function(name)
			if name == 'region' then
				return regionValue(v, region)
			end
			local key = lobby.matchRuleItems[name]
			if key == nil then
				return nil
			elseif rules[key] == nil then
				return unset(key)
			end
			return lobby.f_ruleText(key, rules[key])
		end,
		cycle = function(name, dir)
			if name == 'region' then
				region = region == 'open' and 'priority' or 'open'
				return true
			end
			local key = lobby.matchRuleItems[name]
			return key ~= nil and lobby.f_cycleRule(rules, key, dir)
		end,
		select = function(name)
			if name == 'confirm' then
				return 'done'
			elseif name == 'back' then
				return 'back'
			end
			return nil
		end,
		info = function(name)
			local t = ms.info ~= nil and ms.info.text or {}
			local text = t[name] or ''
			local extra = lobby.matchRuleItems[name] ~= nil and t[mode == 'host' and 'default' or 'any'] or ''
			if text ~= '' and extra ~= '' then
				return text .. '\n' .. extra
			end
			return text .. extra
		end,
	})
	esc(false)
	resetKey()
	if not done then
		return nil
	end
	lobby.f_saveMatchRules(mode, rules)
	if mode ~= 'host' and matchItemShown('region') then
		lobby.f_saveRegionSearch(mode, region)
	end
	return lobby.f_cleanRules(rules), {region = region}
end

-- rules without the rules whose items the screenpack hides (an empty
-- matchsettings.menu.itemname.<item>): a value saved in save/lobby.json
-- before the item was hidden is not sent, since the player can no longer
-- see or change it. Hidden rules are unset: Any in a quick match, the
-- host's own options when hosting.
function lobby.f_shownMatchRules(rules)
	local ms = info() ~= nil and info().matchsettings or nil
	local names = ms ~= nil and ms.menu ~= nil and ms.menu.itemname or nil
	if names == nil or ms.menu.itemname_order == nil then
		return rules
	end
	local inOrder = {}
	for _, name in ipairs(ms.menu.itemname_order or {}) do
		inOrder[name] = true
	end
	for name, key in pairs(lobby.matchRuleItems) do
		if names[name] == nil or not inOrder[name] then
			rules[key] = nil
		end
	end
	return rules
end

-- What lobby.f_matchSettings(mode) returns when the player confirms the
-- screen as it opens: the last choices (save/lobby.json). For a -menu start,
-- which skips the screen.
function lobby.f_savedMatchSettings(mode)
	if not lobby.f_matchSettingsShown(mode) then
		return lobby.f_matchSettings(mode)
	end
	local search = {region = mode == 'host' and 'priority' or lobby.f_regionSearch(mode)}
	if mode == 'ranked' then
		return {matching = matchItemShown('matching') and lobby.f_lastRankedMatching() or 'near'}, search
	end
	return lobby.f_shownMatchRules(lobby.f_lastMatchRules(mode)), search
end

-- ---------------------------------------------------------------------------
-- Online name

local function message(key, fallback)
	local m = info().message or {}
	local text = m[key]
	if text == nil or text == '' then
		return fallback or ''
	end
	return text
end

-- Asks for the player's online name (textinput.text.account, or
-- textinput.text.firstaccount when first is true) and saves it. A name the
-- lifebar cannot show (nakama.nameMissing) or the server refuses is asked
-- for again. Returns true when the name was saved.
function lobby.f_accountName(first)
	local name = ''
	if nakama.displayName ~= nil then
		name = nakama.displayName()
	end
	-- A new account starts with the name the player has elsewhere; in a
	-- friends' room, where every account is new, it is taken as it is.
	local unasked = false
	if name == '' then
		name = savedName()
		unasked = first and name ~= '' and lobby.f_inFriendsRoom()
	end
	while true do
		local text = name
		if not unasked then
			text = lobby.f_input(first and 'firstaccount' or 'account', name, lobby.nameLength[2])
		end
		unasked = false
		if text == nil then
			return false
		end
		text = text:gsub('^%s+', ''):gsub('%s+$', '')
		name = text
		local missing = ''
		if nakama.nameMissing ~= nil then
			missing = nakama.nameMissing(text)
		end
		if charCount(text) < lobby.nameLength[1] then
			warn(message('nameinvalid', 'A name has 2 to 16 characters.'))
		elseif missing ~= '' then
			warn(fmt(message('namefont', 'The lifebar cannot show: %s'), missing))
		else
			L.accountReply = nil
			nakama.clearError()
			if not pcall(nakama.setAccountName, text) then
				warn(message('namefailed', 'The name could not be changed.'))
				return false
			end
			-- A late reply to an earlier request names another name.
			local function answered()
				local r = L.accountReply
				return r ~= nil and (type(r.payload) ~= 'table' or r.payload.name == nil or r.payload.name == text)
			end
			local n = 0
			while not answered() and n < lobby.accountFrames do
				drawBackground()
				drawStatus('account')
				drawForeground()
				refresh()
				n = n + 1
			end
			local reply = nil
			if answered() then
				reply = L.accountReply
			end
			if reply ~= nil and reply.error == nil then
				saveName(text)
				snd(info().cursor.done.snd)
				return true
			end
			local reason, err = 'failed', ''
			if reply ~= nil then
				err = reply.error or ''
				if type(reply.payload) == 'table' and reply.payload.reason ~= nil then
					reason = reply.payload.reason
				end
			end
			if reason == 'invalid' then
				warn(message('nameinvalid', err))
			else
				warn(message('namefailed', err))
				return false
			end
		end
	end
end

-- First visit to lobby search in this session with this account: an account
-- whose name was never chosen (it has no display name) is asked for one.
-- Later visits only read the name again when the client lost it: a new
-- connection (nakama.connect) starts without it.
local function checkAccountName()
	local user = ''
	if nakama.userId ~= nil then
		user = nakama.userId()
	end
	if user == '' then
		return
	end
	if lobby.accountChecked == user then
		if nakama.displayName ~= nil and nakama.displayName() == '' then
			pcall(nakama.getAccount)
		end
		return
	end
	lobby.accountChecked = user
	L.accountInfo = nil
	if not pcall(nakama.getAccount) then
		return
	end
	local r = waitFor('connecting', nil, lobby.requestFrames, function()
		if L.accountInfo ~= nil then
			return L.accountInfo.error == nil
		end
		if not status().connected then
			return false
		end
	end)
	-- (Written without "x = cond and value or nil": gopher-lua miscompiles
	-- that form in some functions.)
	if r ~= true then
		return
	end
	local account = L.accountInfo.payload
	if type(account) == 'table' then
		if (account.display_name or '') == '' then
			lobby.f_accountName(true)
		else
			saveName(account.display_name)
		end
	end
end

-- Whether the player is in a friends' room (src/nakama_room.go).
function lobby.f_inFriendsRoom()
	return nakama ~= nil and nakama.room ~= nil and nakama.room().in_use == true
end

-- In a friends' room the player's account is new: it gets its name
-- before the other screens too.
function lobby.f_roomName()
	if lobby.f_inFriendsRoom() then
		checkAccountName()
	end
end

-- ---------------------------------------------------------------------------
-- Lobby search

local function parseLobbies(payload, filter)
	local out = {}
	local st = status()
	for _, m in ipairs(payload or {}) do
		local d = m.label_data
		if type(d) == 'table' and d.kind == 'ikemen-lobby' and d.visibility ~= 'private' and
			((d.game or '') == '' or d.game == (st.game or '')) and
			((d.build or '') == '' or d.build == (st.build or '')) then
			local name = d.name or ''
			-- Lobbies with testers (src/netplay_testai.go) say so.
			if (tonumber(d.test_ai) or 0) > 0 then
				name = name .. ' [TEST AI]'
			end
			local entry = {
				match_id = m.match_id,
				name = name,
				comment = d.comment or '',
				code = d.code or '',
				host = d.host or '',
				hostTag = d.host_tag or '',
				region = d.region or '',
				players = tonumber(d.players) or tonumber(m.size) or 0,
				size = tonumber(d.size) or 8,
				phase = d.phase or 'waiting',
				open = d.open ~= 'no',
				members = d.members or {},
				tags = d.tags or {},
				settings = {
					format = d.format, max_games = d.max_games, rounds = d.rounds,
					time = d.time, teams = d.teams, stage = d.stage, watch = d.watch,
				},
			}
			local shown = true
			if filter == 'open' then
				shown = entry.open
			elseif filter == 'region' then
				shown = entry.open and entry.region ~= '' and entry.region == (st.region or '')
			end
			if shown then
				table.insert(out, entry)
			end
		end
	end
	table.sort(out, function(a, b)
		if a.open ~= b.open then
			return a.open
		end
		if (a.phase == 'waiting') ~= (b.phase == 'waiting') then
			return a.phase == 'waiting'
		end
		if a.players ~= b.players then
			return a.players > b.players
		end
		return a.name < b.name
	end)
	return out
end

local function drawBrowser(b, list, sel, top)
	local bi = info().browser
	local li = bi.list
	drawPanels(bi.panel)
	drawText(bi.title, bi.title.text)
	drawText(bi.count, fmt(bi.count.text, #list))
	drawText(bi.account, fmt(bi.account.text, myName()))
	drawText(li.header, li.header.text)
	local visible = math.max(1, li.visibleitems or 5)
	drawBox(li.box, li.pos[1], li.pos[2])
	if #list == 0 then
		drawText(li.empty, li.empty.text, li.pos[1], li.pos[2])
	end
	for row = 1, visible do
		local i = top + row - 1
		local entry = list[i]
		if entry == nil then
			break
		end
		local x = li.pos[1] + (row - 1) * li.spacing[1]
		local y = li.pos[2] + (row - 1) * li.spacing[2]
		local active = i == sel
		local rowEl = active and li.active or li.row
		drawElement(rowEl, x, y)
		-- Name and comment are cut off at the row box when it is visible.
		local c = rowEl.box.coords
		local window = rowEl.box.visible and {x + c[1], y + c[2], x + c[3], y + c[4] + 1} or nil
		drawText(li.name, fmt(li.name.text, entry.name), x, y, window)
		drawText(li.comment, fmt(li.comment.text, entry.comment), x, y, window)
		drawText(li.players, fmt(li.players.text, entry.players, entry.size), x, y)
		drawText(li.format, fmt(li.format.text, (info().valuename or {})[entry.settings.format or ''] or ''), x, y)
		drawText(li.code, fmt(li.code.text, entry.code), x, y)
		drawText(li.host, fmt(li.host.text, entry.host, entry.hostTag), x, y)
		local phase = li.phase.text ~= nil and li.phase.text[entry.phase] or ''
		if not entry.open and li.phase.text ~= nil and li.phase.text.full ~= nil then
			phase = li.phase.text.full
		end
		drawText(li.phase, phase, x, y)
	end
	if top > 1 then
		main.f_animPosDraw(li.arrow.up.AnimData)
	end
	if top + visible - 1 < #list then
		main.f_animPosDraw(li.arrow.down.AnimData)
	end
	local entry = list[sel]
	local d = bi.detail
	if entry ~= nil then
		local x, y = d.pos[1], d.pos[2]
		drawBox(d.box, x, y)
		local c = d.box.coords
		local window = d.box.visible and {x + c[1], y + c[2], x + c[3], y + c[4] + 1} or nil
		drawText(d.name, fmt(d.name.text, entry.name), x, y, window)
		drawText(d.comment, fmt(d.comment.text, entry.comment), x, y, window)
		drawText(d.code, fmt(d.code.text, entry.code), x, y, window)
		drawText(d.host, fmt(d.host.text, entry.host, entry.hostTag), x, y, window)
		drawText(d.rules, fmt(d.rules.text, lobby.f_rules(entry.settings, '\n')), x, y, window)
		for i, name in ipairs(entry.members) do
			drawText(d.member, fmt(d.member.text, name, entry.tags[i] or ''), x + (i - 1) * d.member.spacing[1], y + (i - 1) * d.member.spacing[2], window)
		end
	end
	menuDraw(b)
end

-- Lobby search. Returns when the player backs out.
-- fromRoom: the player comes from a friends' room that is a lobby
-- (servers.f_goTo): its host creates the lobby, and a friend goes into it,
-- at once.
function lobby.f_browser(fromRoom)
	local bi = info().browser
	local b = newMenu(bi.menu)
	local filter = 'all'
	local payload = {}
	local list = {}
	local sel, top = 1, 1
	local v = info().valuename or {}
	local function rebuild()
		setMenuItems(b, menuItems(bi.menu))
		for _, it in ipairs(b.items) do
			if it.itemname == 'filter' then
				it.vardisplay = v[filter] or filter
			end
		end
	end
	local function applyFilter()
		local current = list[sel] and list[sel].match_id
		list = parseLobbies(payload, filter)
		sel = 1
		for i, entry in ipairs(list) do
			if entry.match_id == current then
				sel = i
			end
		end
		top = 1
	end
	-- delay: frames to wait before asking the server (see lobby.listDelayFrames).
	local function search(delay)
		L.listReply = nil
		nakama.clearError()
		delay = delay or 0
		local sent = false
		local r = waitFor('searching', nil, delay + lobby.requestFrames, function()
			if not sent then
				if delay > 0 then
					delay = delay - 1
					return nil
				end
				sent = true
				if not pcall(nakama.listLobbies) then
					return false
				end
			end
			if L.listReply ~= nil then
				return L.listReply.error == nil
			end
			if not status().connected then
				return false
			end
		end, function()
			drawBrowser(b, list, sel, top)
		end)
		if r == true then
			payload = L.listReply.payload or {}
			applyFilter()
		elseif r ~= 'cancel' then
			warn(L.listReply and L.listReply.error or lastError(online.text.service))
		end
	end
	-- Returns false when the connection to the server is gone.
	local function enterRoom()
		local reason = lobby.f_room()
		leaveLobby()
		if reason == 'service' or not status().connected then
			return false
		end
		bgReset(motif.lobbybgdef.BGDef)
		fadeInInit(info().fadein.FadeData)
		playMusic(false)
		search(lobby.listDelayFrames)
		return true
	end

	if not online.f_ensureConnected(true, function(key)
		drawBackground()
		drawStatus('connecting')
		drawForeground()
		refresh()
	end) then
		warn(online.f_reasonText('service'))
		return
	end
	rebuild()
	main.f_menuSnap(b.sec)
	bgReset(motif.lobbybgdef.BGDef)
	fadeInInit(info().fadein.FadeData)
	playMusic(false)
	checkAccountName()
	if not status().connected then
		warn(online.f_reasonText('service'))
		return
	end
	search()
	if fromRoom then
		local ok, err
		if #list > 0 then
			ok, err = lobby.f_join(list[1].match_id, list[1].code)
		elseif nakama.room().hosting then
			local settings = copy(lobby.defaultSettings)
			settings.name = myName()
			ok, err = lobby.f_create(settings)
		end
		if ok then
			if not enterRoom() then
				leaveLobby()
				return
			end
		elseif err ~= nil then
			warn(err)
		end
	end
	local guard = lobby.inputGuardFrames
	-- Backing out fades out (fadeout) before returning to the title menu.
	local closing = false
	local function close()
		snd(info().cancel.snd)
		fadeOutInit(info().fadeout.FadeData)
		closing = true
	end
	while true do
		local visible = math.max(1, bi.list.visibleitems or 5)
		if not status().connected then
			warn(online.f_reasonText('service'))
			break
		end
		if closing then
			if not fadeActive() then
				break
			end
		elseif guard > 0 then
			guard = guard - 1
		elseif fadeActive() then
			if esc() or pressed(bi.menu.cancel.key) then
				fadeSkip()
			end
		elseif cancelPressed(bi.menu) then
			close()
		elseif pressed(bi.list.next.key) then
			if sel < #list then
				sel = sel + 1
				snd(info().cursor.move.snd)
			end
		elseif pressed(bi.list.previous.key) then
			if sel > 1 then
				sel = sel - 1
				snd(info().cursor.move.snd)
			end
		elseif pressed(bi.menu.done.key) then
			local name = b.items[b.item] and b.items[b.item].itemname or ''
			if name == 'back' then
				close()
			else
				snd(info().cursor.done.snd)
			end
			if name == 'join' then
				local entry = list[sel]
				if entry ~= nil then
					local ok, err = lobby.f_join(entry.match_id, entry.code)
					if ok then
						if not enterRoom() then
							break
						end
					else
						warn(err or online.text.service)
						search()
					end
				end
			elseif name == 'search' then
				search()
			elseif name == 'create' then
				local defaults = copy(lobby.lastSettings or lobby.defaultSettings)
				if defaults.name == nil or defaults.name == '' then
					defaults.name = myName()
				end
				local settings = lobby.f_settings('create', defaults)
				if settings ~= nil then
					lobby.lastSettings = copy(settings)
					local ok, err = lobby.f_create(settings)
					if ok then
						if not enterRoom() then
							break
						end
					elseif err ~= nil then
						warn(err)
					end
				end
			elseif name == 'code' then
				local code = lobby.f_input('code', '', 12)
				if code ~= nil and code ~= '' then
					local ok, err = lobby.f_joinCode(code)
					if ok then
						if not enterRoom() then
							break
						end
					elseif err ~= nil then
						warn(err)
					end
				end
			elseif name == 'filter' then
				-- all -> open (not full) -> region (open, host in my region)
				filter = ({all = 'open', open = 'region', region = 'all'})[filter] or 'all'
				rebuild()
				applyFilter()
			elseif name == 'account' then
				lobby.f_accountName(false)
				if not status().connected then
					warn(online.f_reasonText('service'))
					break
				end
			end
			guard = lobby.inputGuardFrames
		else
			menuMove(b)
		end
		if sel > #list then
			sel = math.max(1, #list)
		end
		if sel < top then
			top = sel
		elseif sel > top + visible - 1 then
			top = sel - visible + 1
		end
		drawBackground()
		drawBrowser(b, list, sel, top)
		drawForeground()
		refresh()
	end
	leaveLobby()
end

-- ---------------------------------------------------------------------------
-- Lobby room

-- The code that friends join with: in a friends' room (src/nakama_room.go)
-- the room's, which they need to reach this lobby at all.
local function roomCode(s)
	if lobby.f_inFriendsRoom() and nakama.room().code ~= '' then
		return nakama.room().code
	end
	return s.code or ''
end

-- With a configured border ([Video] Border) the room uses room.bordered.*
-- instead of room.* (nakama/lobby-screenpack.md, "Lobby room with a
-- border"): its elements go in the side strips beside the game rect, and a
-- watched match plays in the game rect itself (setWatchWindowGame) instead
-- of a smaller window. The layout is picked once, when the room is entered
-- (lobby.newRoomState), and kept for the whole room, watching or not.

-- Where an element goes when room.bordered.anchor.<element> is not set.
local borderedAnchors = {
	title = 'left', comment = 'left', code = 'left', count = 'left', rules = 'left', slot = 'left', status = 'left',
	menu = 'right', playermenu = 'right', match = 'right', chat = 'right', transport = 'right', focus = 'right',
	results = 'game',
}

local function flagOn(v)
	return v ~= nil and v ~= false and v ~= 0
end

-- The strips of the bordered room layout (the engine's borderStrips, in
-- room.bordered.localcoord units), or nil when the room keeps room.*: no
-- border configured, an engine without the border calls, room.bordered
-- turned off, or a strip narrower than room.bordered.minstrip.
function lobby.f_borderLayout()
	if borderEnabled == nil or setPresentationSurface == nil or setWatchWindowGame == nil or borderStrips == nil then
		return nil
	end
	if not borderEnabled() then
		return nil
	end
	local R = info().room.bordered
	if R == nil or not flagOn(R.enabled) then
		return nil
	end
	local lc = R.localcoord or {}
	local column = R.column or {}
	return borderStrips(tonumber(lc[1]) or 1920, tonumber(lc[2]) or 1080, tonumber(column.width) or 0,
		tonumber(R.minstrip) or 0)
end

-- The room's layout: R its properties (room.bordered or room) and B the
-- strips (nil without the bordered layout). rs.R and rs.B are set when the
-- room is entered; a room state without them (or no room: rs nil and no
-- lobby.room) picks them now.
local function roomLayout(rs)
	rs = rs or lobby.room
	if rs == nil then
		local B = lobby.f_borderLayout()
		return B ~= nil and info().room.bordered or info().room, B
	end
	if rs.R == nil then
		rs.B = lobby.f_borderLayout()
		rs.R = rs.B ~= nil and info().room.bordered or info().room
	end
	return rs.R, rs.B
end

-- The origin of a bordered element (room.bordered.anchor.<name>): the top
-- left of the left or right column, or the centre of the game rect. 0, 0
-- without the bordered layout, where positions are the screen's.
local function anchorPos(R, B, name)
	if B == nil then
		return 0, 0
	end
	local a = R.anchor ~= nil and R.anchor[name] or nil
	if a ~= 'left' and a ~= 'right' and a ~= 'game' then
		a = borderedAnchors[name] or 'left'
	end
	if a == 'game' then
		return B.game.cx, B.game.cy
	end
	local col = a == 'right' and B.right or B.left
	return col.x, col.y
end

-- A box around the game rect g ({x, y, w, h}), edge-relative: x1, y1 from
-- its top left, x2, y2 added to its right and bottom edges. ring draws only
-- the part outside the rect (a frame), so the border picture or the match
-- shows inside it.
local function drawEdgeBox(box, g, ring)
	if box == nil or not box.visible or box.RectData == nil then
		return
	end
	local c = box.coords
	local x1, y1 = g.x + c[1], g.y + c[2]
	local x2, y2 = g.x + g.w + c[3] + 1, g.y + g.h + c[4] + 1
	local function fill(a, b, cc, d)
		if cc > a and d > b then
			rectSetWindow(box.RectData, a, b, cc, d)
			rectUpdate(box.RectData)
			rectDraw(box.RectData)
		end
	end
	if not ring then
		fill(x1, y1, x2, y2)
		return
	end
	local gx2, gy2 = g.x + g.w, g.y + g.h
	fill(x1, y1, x2, math.min(y2, g.y))
	fill(x1, math.max(y1, gy2), x2, y2)
	fill(x1, math.max(y1, g.y), math.min(x2, g.x), math.min(y2, gy2))
	fill(math.max(x1, gx2), math.max(y1, g.y), x2, math.min(y2, gy2))
end

-- sl: the slot properties in use (room.slot, or room.watching.slots while
-- the room shows a match in its window, or room.bordered.slot). ox, oy:
-- the bordered layout's anchor (nil: the screen's origin).
local function slotPos(i, sl, ox, oy)
	sl = sl or info().room.slot
	local cols = math.max(1, sl.columns or 1)
	local col = (i - 1) % cols
	local row = math.floor((i - 1) / cols)
	-- Columns advance by spacing x, rows by spacing y.
	local x, y = sl.pos[1] + col * sl.spacing[1], sl.pos[2] + row * sl.spacing[2]
	if ox ~= nil then
		x, y = x + ox, y + oy
	end
	return x, y
end

-- Connection bars of the ping element p for a round trip in ms. direct: the
-- round trip was measured over the players' direct connection, which
-- draws p.direct too and colours lit bars with p.directon when it is set.
local function drawPing(p, x, y, ping, direct)
	local level = pingLevel(ping, p)
	if level == nil then
		drawText(p.unknown, p.unknown.text, x, y)
		return
	end
	local art = p.level ~= nil and p.level[tostring(level)] or nil
	if art ~= nil and art.AnimData ~= nil then
		main.f_animPosDraw(art.AnimData, x, y)
	else
		local on = p.on
		if direct and p.directon ~= nil and p.directon.visible then
			on = p.directon
		end
		for bar = 1, math.max(0, p.bars or 0) do
			local box = bar <= level and on or p.off
			local bx = x + p.offset[1] + (bar - 1) * p.spacing[1]
			local by = y + p.offset[2] + (bar - 1) * p.spacing[2]
			drawBox(box, bx, by, (bar - 1) * p.grow[1], (bar - 1) * p.grow[2])
		end
	end
	drawText(p.text, fmt(p.text.text, ping), x, y)
	if direct then
		drawElement(p.direct, x, y, nil, ping)
	end
end

-- The tag in front of a lobby member's name for test AI (the level the
-- server wrote: member.test_ai; src/netplay_testai.go): 'TEST AI ' for the
-- CPU, 'TESTER ' for a person testing against it, '' for other members.
lobby.text_test_ai = 'TEST AI '
lobby.text_tester = 'TESTER '
function lobby.f_testAILabel(level)
	level = tonumber(level)
	if level == nil then
		return ''
	elseif level > 0 then
		return lobby.text_test_ai
	end
	return lobby.text_tester
end

-- The name of player n (1 or 2) of a pairing of the lobby state (current or
-- next), with the test AI tag of the level the server kept for it.
function lobby.f_pairName(pair, n)
	local id = pair['player' .. n]
	return lobby.f_testAILabel(pair['player' .. n .. '_test_ai']) .. (pair['player' .. n .. '_name'] or nameOf(id))
end

local function drawSlots(cursorIndex, sl, ox, oy)
	sl = sl or info().room.slot
	local s = L.state
	local members = s and s.members or {}
	local size = s and s.settings and s.settings.size or 8
	local me = nakama.userId()
	local count = math.max(8, #members)
	for i = 1, count do
		local x, y = slotPos(i, sl, ox, oy)
		local m = members[i]
		local kind = 'member'
		if m == nil then
			kind = i <= size and 'empty' or 'closed'
		elseif m.user_id == me then
			kind = 'self'
		end
		local bg = sl.bg[kind] or (kind == 'self' and sl.bg.member) or sl.bg.default
		drawElement(bg, x, y)
		if cursorIndex == i then
			drawElement(sl.cursor, x, y)
		end
		drawText(sl.number, fmt(sl.number.text, i), x, y)
		if m == nil then
			if kind == 'empty' then
				drawText(sl.empty, sl.empty.text, x, y)
			else
				drawText(sl.closed, sl.closed.text, x, y)
			end
		else
			drawText(sl.name, fmt(sl.name.text, lobby.f_testAILabel(m.test_ai) .. memberName(m), tagOf(m.user_id)), x, y)
			drawText(sl.tag, fmt(sl.tag.text, tagOf(m.user_id)), x, y)
			if m.host then
				drawElement(sl.host, x, y)
			end
			if m.user_id == me then
				drawElement(sl.self, x, y)
			end
			local region = m.region or ''
			local flag = region ~= '' and sl.flag ~= nil and sl.flag[region:lower()] or nil
			if flag ~= nil and flag.AnimData ~= nil then
				main.f_animPosDraw(flag.AnimData, x, y)
			elseif region ~= '' then
				drawText(sl.region, fmt(sl.region.text, region), x, y)
			end
			if sl.connection ~= nil and sl.connection[m.connection or ''] ~= nil then
				drawElement(sl.connection[m.connection or ''], x, y)
			end
			-- A member this player has played shows the round trip measured
			-- over their direct connection; the others their round trip to
			-- the server.
			local direct = nil
			if m.user_id ~= me and L.me ~= nil and type(L.me.links) == 'table' then
				direct = tonumber(L.me.links[m.user_id])
			end
			if direct ~= nil then
				drawPing(sl.ping, x, y, direct, true)
			else
				drawPing(sl.ping, x, y, m.ping)
			end
			drawText(sl.record, fmt(sl.record.text, m.wins or 0, m.losses or 0), x, y)
			local badge = sl.badge[m.state or 'standby'] or sl.badge.default
			if badge ~= nil then
				drawElement(badge, x, y)
			end
		end
	end
end

-- Splits a word wider than width into pieces that fit, between UTF-8
-- characters: text without spaces, such as Chinese or Japanese, and long
-- words. Every piece has at least one character.
local function splitWord(el, word, width)
	local pieces, piece = {}, ''
	local i, n = 1, #word
	while i <= n do
		local c = word:byte(i)
		local size = 1
		if c >= 0xF0 then
			size = 4
		elseif c >= 0xE0 then
			size = 3
		elseif c >= 0xC0 then
			size = 2
		end
		local ch = word:sub(i, i + size - 1)
		if piece ~= '' and textWidth(el, piece .. ch) > width then
			table.insert(pieces, piece)
			piece = ch
		else
			piece = piece .. ch
		end
		i = i + size
	end
	if piece ~= '' then
		table.insert(pieces, piece)
	end
	return pieces
end

-- Splits text into lines no wider than width when drawn with el: at spaces
-- and line breaks, and inside a word too wide for a line of its own.
local function wrapText(el, text, width)
	local lines = {}
	for paragraph in (text .. '\n'):gmatch('(.-)\n') do
		local line = ''
		for word in paragraph:gmatch('%S+') do
			local candidate = word
			if line ~= '' then
				candidate = line .. ' ' .. word
			end
			if textWidth(el, candidate) <= width then
				line = candidate
			else
				if line ~= '' then
					table.insert(lines, line)
					line = ''
				end
				if textWidth(el, word) <= width then
					line = word
				else
					local pieces = splitWord(el, word, width)
					for k = 1, #pieces - 1 do
						table.insert(lines, pieces[k])
					end
					line = pieces[#pieces] or ''
				end
			end
		end
		table.insert(lines, line)
	end
	return lines
end

-- Chat log rows: long messages wrap within the chat box and continue under
-- the message text.
local function chatRows(c)
	local rows = {}
	local right = c.box.visible and (c.box.coords[3] - 4) or 300
	local lines = math.max(0, c.lines or 0)
	local first = math.max(1, #L.chat - lines + 1)
	for i = first, #L.chat do
		local line = L.chat[i]
		if line.kind == 'chat' then
			local name = fmt(c.name.text, line.name, line.tag or '')
			local indent = textWidth(c.name, name) + (c.text.offset ~= nil and c.text.offset[1] or 0)
			if right - indent < right / 3 then
				-- A name too wide to leave room beside it: the message
				-- starts on the next row.
				table.insert(rows, {el = c.text, text = '', name = name, indent = 0})
				for _, text in ipairs(wrapText(c.text, line.text, right)) do
					table.insert(rows, {el = c.text, text = text, indent = 0})
				end
			else
				for n, text in ipairs(wrapText(c.text, line.text, right - indent)) do
					table.insert(rows, {el = c.text, text = text, name = n == 1 and name or nil, indent = textWidth(c.name, name)})
				end
			end
		else
			local el, text = c.error, line.text
			if line.kind == 'notice' then
				el = c.notice
				local pattern = c.notice.text ~= nil and c.notice.text[line.notice] or nil
				text = (pattern ~= nil and pattern ~= '') and fmt(pattern, line.name, line.tag or '') or nil
			end
			if text ~= nil and text ~= '' then
				for _, part in ipairs(wrapText(el, text, right)) do
					table.insert(rows, {el = el, text = part, indent = 0})
				end
			end
		end
	end
	return rows
end

-- c: the chat properties (room.chat or room.bordered.chat); ox, oy: the
-- bordered layout's anchor.
local function drawChat(c, entry, ox, oy)
	local x0, y0 = c.pos[1] + (ox or 0), c.pos[2] + (oy or 0)
	drawBox(c.box, x0, y0)
	local rows = chatRows(c)
	local lines = math.max(0, c.lines or 0)
	local first = math.max(1, #rows - lines + 1)
	for i = first, #rows do
		local row = rows[i]
		local n = i - first
		local x = x0 + n * c.spacing[1]
		local y = y0 + n * c.spacing[2]
		if row.name ~= nil then
			drawText(c.name, row.name, x, y)
		end
		drawText(row.el, row.text, x + row.indent, y)
	end
	if entry ~= nil then
		drawBox(c.input.box, x0 + c.input.offset[1], y0 + c.input.offset[2])
		-- Long input shows its end, so the caret stays in view.
		local right = c.box.visible and (c.box.coords[3] - 4) or 300
		local text = entry.text
		local shown = fmt(c.input.text, text)
		while text ~= '' and textWidth(c.input, shown) > right - c.input.offset[1] do
			text = text:sub(2)
			while text ~= '' and text:byte(1) >= 0x80 and text:byte(1) < 0xC0 do
				text = text:sub(2)
			end
			shown = fmt(c.input.text, text)
		end
		drawText(c.input, shown, x0, y0)
	end
end

-- The status line, the in-game panel or the between-matches panel.
-- watching: this player is still watching the match in the room's window,
-- a few seconds behind the players; the between-matches panel would tell the
-- result before the window shows it, so only the status line is drawn.
-- r: the room's properties (room or room.bordered), B the bordered
-- layout's strips (nil without it).
local function drawPhase(r, B, watching)
	local s = L.state
	if s == nil then
		return
	end
	local texts = r.status.text or {}
	-- The status line: at its anchor's column in the bordered layout.
	local sx, sy = nil, nil
	if B ~= nil then
		sx, sy = anchorPos(r, B, 'status')
	end
	if s.phase == 'playing' and s.current ~= nil then
		local mt = r.match
		local ax, ay = anchorPos(r, B, 'match')
		local x, y = mt.pos[1] + ax, mt.pos[2] + ay
		drawElement(mt.bg, x, y)
		drawText(mt.title, mt.title.text, x, y)
		drawText(mt.p1, fmt(mt.p1.text, lobby.f_pairName(s.current, 1)), x, y)
		drawText(mt.vs, mt.vs.text, x, y)
		drawText(mt.p2, fmt(mt.p2.text, lobby.f_pairName(s.current, 2)), x, y)
		local elapsed = matchElapsed()
		drawText(mt.time, fmt(mt.time.text, math.floor(elapsed / 60), elapsed % 60), x, y)
		if s.streak ~= nil and (s.streak.count or 0) > 0 then
			drawText(mt.streak, fmt(mt.streak.text, s.streak.count, nameOf(s.streak.user_id)), x, y)
		end
		-- The players' round trip over their direct connection, and whether it
		-- runs direct or through the server's relay (link_kind, from servers
		-- with the connection telemetry).
		if tonumber(s.current.link) ~= nil then
			drawPing(mt.link, x, y, tonumber(s.current.link), true)
		end
		local kind = s.current.link_kind
		if (kind == 'direct' or kind == 'relay') and mt.route ~= nil then
			local routes = mt.route.text or {}
			drawText(mt.route, routes[kind] or '', x, y)
		end
		return
	end
	local finished = s.phase == 'finished' or (s.tournament ~= nil and s.tournament.finished == true)
	if s.phase == 'results' and s.last_result ~= nil then
		if not watching then
			local rs = r.results
			local res = s.last_result
			local ax, ay = anchorPos(r, B, 'results')
			local x, y = rs.pos[1] + ax, rs.pos[2] + ay
			drawElement(rs.bg, x, y)
			local titles = rs.title.text or {}
			if res.no_contest then
				drawText(rs.title, titles.nocontest or '', x, y)
				local reasons = rs.reason.text or {}
				local text = reasons[res.reason or ''] or reasons.default or ''
				drawText(rs.reason, fmt(text, res.player1_name or '', res.player2_name or ''), x, y)
			else
				-- The final of a tournament is titled text.finished.
				local title = titles.win or ''
				if finished and (titles.finished or '') ~= '' then
					title = titles.finished
				end
				drawText(rs.title, title, x, y)
				drawText(rs.winner, fmt(rs.winner.text, res.winner_name or ''), x, y)
				drawText(rs.loser, fmt(rs.loser.text, res.loser_name or ''), x, y)
				if (res.streak or 0) > 1 then
					drawText(rs.streak, fmt(rs.streak.text, res.streak), x, y)
				end
			end
			drawText(rs.timer, fmt(rs.timer.text, phaseRemaining()), x, y)
			if s.next ~= nil then
				drawText(rs.next, fmt(rs.next.text, lobby.f_pairName(s.next, 1), lobby.f_pairName(s.next, 2)), x, y)
			end
		end
		if s.next ~= nil then
			drawText(r.status, fmt(texts.results, phaseRemaining()), sx, sy)
			return
		end
		-- No pairing is announced: the status line says what the lobby waits for.
	end
	local text = nil
	local set = s.settings or {}
	if finished then
		local t = s.tournament or {}
		local winner = t.winner_name or nameOf(t.winner)
		if winner == '' and type(t.tied_names) == 'table' and #t.tied_names > 0 then
			-- A round robin in which several entrants share the most wins.
			local v = info().valuename or {}
			text = fmt(texts.finishedtie, table.concat(t.tied_names, (v.separator or ',') .. ' '))
		else
			text = fmt(texts.finished, winner)
		end
	elseif isQueueFormat(set.format) then
		if not s.started then
			text = texts.waithost
		elseif L.me ~= nil and not L.me.ready then
			text = texts.notready
		else
			text = texts.waiting
		end
	else
		local t = s.tournament or {}
		if not t.started then
			text = set.start == 'host' and texts.waithost or texts.waitall
		elseif s.next ~= nil then
			local waitingFor = nil
			for _, id in ipairs({s.next.player1, s.next.player2}) do
				local m = L.byId[id]
				if m ~= nil and not m.ready then
					waitingFor = memberName(m)
				end
			end
			if waitingFor ~= nil then
				text = fmt(texts.waitentrant, waitingFor)
			end
		end
	end
	if text ~= nil then
		drawText(r.status, text, sx, sy)
	end
end

-- The room menu as a bar (room.watching.menu) while the room shows a match
-- in its window: the items side by side, each as wide as its text, so a
-- long value such as WATCH AUTO takes the room it needs.
local function barDraw(m, inactive)
	local bar = info().room.watching.menu
	if #m.items == 0 then
		return
	end
	local x, y = bar.pos[1], bar.pos[2]
	drawBox(bar.box, x, y)
	for i, it in ipairs(m.items) do
		-- One line: an item name broken in two for the room menu's narrow
		-- column (HDBZ's WATCH:\nAUTO) would hang its second line below the bar.
		local text = (string.gsub(it.displayname or '', '\n', ' '))
		local w = textWidth(bar.item, text)
		if i == m.item and not inactive then
			drawBox(bar.cursor, x, y, w)
			drawText(bar.active, text, x, y)
		else
			drawText(bar.item, text, x, y)
		end
		x = x + w + (bar.spacing or 0)
	end
end

-- Moves along the bar with its own keys (left and right by default; up and
-- down stay with the member list).
local function barMove(m)
	local bar = info().room.watching.menu
	local n = #m.items
	if n == 0 then
		return
	end
	if pressed(bar.next.key) then
		m.item = m.item % n + 1
		snd(info().cursor.move.snd)
	elseif pressed(bar.previous.key) then
		m.item = (m.item - 2) % n + 1
		snd(info().cursor.move.snd)
	end
end

-- layout: nil for the usual room, or {watching = bool} while the room keeps
-- the match window (room.watch.window) on screen: the members in their
-- column (room.watching.slots) and the menu as a bar (room.watching.menu).
-- watching is true while the match plays in the window. The bordered
-- layout (rs.B) keeps one layout throughout: the columns beside the game
-- rect, the menu up and down. rs: the room's state, for its layout (nil:
-- lobby.room's).
local function drawRoom(rs, m, focus, cursorIndex, entry, layout)
	local r, B = roomLayout(rs)
	local s = L.state
	if s == nil then
		return
	end
	local set = s.settings or {}
	local inactive = focus == 'players' or focus == 'chat' or focus == 'window' or focus == 'control' or
		focus == 'ended'
	local v = info().valuename or {}
	if B ~= nil then
		local function at(name)
			return anchorPos(r, B, name)
		end
		if r.column ~= nil then
			drawBox(r.column.box, B.left.x, B.left.y)
			drawBox(r.column.box, B.right.x, B.right.y)
		end
		local x, y = at('title')
		drawText(r.title, fmt(r.title.text, set.name or ''), x, y)
		x, y = at('comment')
		drawText(r.comment, fmt(r.comment.text, set.comment or ''), x, y)
		x, y = at('code')
		drawText(r.code, fmt(r.code.text, roomCode(s)), x, y)
		x, y = at('count')
		drawText(r.count, fmt(r.count.text, #(s.members or {}), set.size or 8), x, y)
		x, y = at('rules')
		drawText(r.rules, fmt(r.rules.text, lobby.f_rules(set, (v.separator or ',') .. ' ')), x, y)
		x, y = at('slot')
		drawSlots(cursorIndex, r.slot, x, y)
		drawPhase(r, B, layout ~= nil and layout.watching)
		if m ~= nil then
			x, y = at(rs ~= nil and m == rs.pm and 'playermenu' or 'menu')
			menuDraw(m, inactive, x, y)
		end
		x, y = at('chat')
		drawChat(r.chat, entry, x, y)
		return
	end
	drawPanels(r.panel)
	drawText(r.title, fmt(r.title.text, set.name or ''))
	drawText(r.comment, fmt(r.comment.text, set.comment or ''))
	drawText(r.code, fmt(r.code.text, roomCode(s)))
	drawText(r.count, fmt(r.count.text, #(s.members or {}), set.size or 8))
	drawText(r.rules, fmt(r.rules.text, lobby.f_rules(set, (v.separator or ',') .. ' ')))
	if layout ~= nil then
		drawSlots(cursorIndex, r.watching.slots)
	else
		drawSlots(cursorIndex)
	end
	drawPhase(r, nil, layout ~= nil and layout.watching)
	if m ~= nil then
		if layout ~= nil then
			barDraw(m, inactive)
		else
			menuDraw(m, inactive)
		end
	end
	drawChat(r.chat, entry)
end

-- True when the room has to close: removed, lobby gone, connection lost.
local function roomClosed()
	if L.kicked then
		return 'kicked'
	end
	local st = status()
	if not st.connected then
		return 'service'
	end
	if st.match_id == '' or L.state == nil then
		return 'gone'
	end
	return nil
end

-- Plays this player's match: P2P session, the fight, then the result.
function lobby.f_playMatch()
	local s = L.state
	local cur = s.current
	L.handledSeq = cur.seq
	local me = nakama.userId()
	local host = cur.player1 == me
	local peer = host and cur.player2 or cur.player1
	local peerName = (host and cur.player2_name or cur.player1_name) or nameOf(peer)
	local settings = copy(s.settings)
	eventSnd('match')
	-- The test AI levels the lobby kept for this pairing, from the same
	-- state as the players (src/netplay_testai.go), so that both games
	-- check the same values.
	pcall(nakama.setPairing, peer, host, {player1 = cur.player1_test_ai, player2 = cur.player2_test_ai})
	-- The fight screen shows each player's online name in place of the name
	-- of the character they play as; the stream carries the names to the
	-- members who watch (f_publishSelection).
	lobby.matchNames = {hudName(cur.player1), hudName(cur.player2)}
	online.f_clearMatchNames()
	pcall(nakama.setMatchNames, lobby.matchNames[1], lobby.matchNames[2], cur.player1, cur.player2)
	-- The match replay names the lobby and the players' accounts (replay.lua).
	local accounts = {}
	for _, uid in ipairs({cur.player1, cur.player2}) do
		local m = L.byId[uid]
		if m ~= nil then
			accounts[uid] = {username = m.username or '', display_name = m.display_name or ''}
		end
	end
	replay.context = {kind = 'lobby', lobby = {name = settings.name or '', code = s.code or '', seq = cur.seq},
		accounts = accounts}
	-- The pairing's host publishes the match for the members who watch it,
	-- when the lobby allows it; lobby_match.lua adds the selection.
	local watch = tonumber(settings.watch) or 0
	lobby.matchSeq = cur.seq
	pcall(nakama.setReplayPublish, {enabled = host and watch > 0, delay = watch, info = {kind = 'lobby', seq = cur.seq}})
	local ok, reason = online.f_openSession(true, host, function(key)
		-- The room stays current behind the message. When the pairing ends
		-- meanwhile (the other player backed out or reported a failure),
		-- stop waiting for a player who is no longer coming.
		lobby.f_poll()
		local now = L.state and L.state.current
		if now == nil or now.seq ~= cur.seq then
			return 'ended'
		end
		-- (On the room's own surface: with a border, the whole canvas.)
		local rs = lobby.room
		local _, B = roomLayout(rs)
		if B == nil then
			drawBackground()
		end
		drawRoom(rs, nil, 'menu', nil, nil)
		drawStatus(key == 'session' and 'session' or 'pairing', peerName)
		if B == nil then
			drawForeground()
		end
		refresh()
	end)
	if not ok then
		if reason ~= 'ended' then
			-- The lobby knows p2p, session_failed and cancel: to it, an older
			-- game on the other side is a p2p failure (the chat line below
			-- tells this player why).
			local sent = reason or 'p2p'
			if sent == 'p2p_old' then
				sent = 'p2p'
			end
			pcall(nakama.lobbySend, 'pair_failed', {seq = cur.seq, reason = sent})
		end
		online.f_endSession()
		-- A cancelled or already ended pairing needs no explanation here: the
		-- results panel tells every member (room.results.reason.text.*).
		if reason ~= 'cancel' and reason ~= 'ended' then
			addChat({kind = 'error', text = online.f_reasonText(reason or 'p2p')})
		end
		pcall(nakama.setReplayPublish)
		online.f_clearMatchNames()
		replay.context = nil
		esc(false)
		return
	end
	local winner = nil
	-- The lobby's rules, which this game puts in the session when it hosts
	-- the pairing (an older host sends its own options, which both games
	-- then play by).
	if setNetplayMatchRules ~= nil then
		pcall(setNetplayMatchRules, lobby.f_matchRules(settings), 'lobby')
	end
	-- synchronize() raises an error for failures that are not session
	-- warnings; the player stays in the lobby either way.
	local okSync, synced = pcall(synchronize)
	if not okSync then
		addChat({kind = 'error', text = tostring(synced)})
		synced = false
	end
	if synced then
		main.f_clearShuffleTables()
		lobby.f_setupMatch(settings)
		lobby.matchWinner = nil
		-- Select, the fight and the screens after it draw inside the
		-- border, also when the room has the whole canvas.
		lobby.f_withSurface('game', start.f_selectMode)
		winner = lobby.matchWinner
	end
	replayStop()
	exitNetPlay()
	exitReplay()
	online.f_endSession()
	pcall(nakama.setReplayPublish)
	online.f_clearMatchNames()
	replay.context = nil
	local warning = getSessionWarning()
	if warning ~= nil and warning ~= '' then
		addChat({kind = 'error', text = warning})
	end
	if winner == 1 or winner == 2 then
		local winnerId = winner == 1 and cur.player1 or cur.player2
		local loserId = winner == 1 and cur.player2 or cur.player1
		pcall(nakama.reportLobbyResult, winnerId, loserId, cur.seq)
	elseif not synced then
		-- The two games could not agree on a session (different content or
		-- settings, see the warning above): like a failed connection, the
		-- lobby should not pair these two players again.
		pcall(nakama.lobbySend, 'pair_failed', {seq = cur.seq, reason = 'session_failed'})
	else
		pcall(nakama.lobbySend, 'no_contest', {seq = cur.seq, reason = winner == 0 and 'draw' or 'aborted'})
	end
	main.f_default()
	esc(false)
	resetKey()
	bgReset(motif.lobbybgdef.BGDef)
	fadeInInit(info().fadein.FadeData)
	playMusic(true)
end

-- Versus rules for a lobby match, applied the same way on both machines
-- from the lobby's settings (they cannot change while a match is played).
function lobby.f_setupMatch(set)
	main.f_default()
	main.cpuSide[2] = false
	main.motif.vsscreen = true
	main.motif.victoryscreen = true
	main.orderSelect[1] = true
	main.orderSelect[2] = true
	main.pauseMenu = false
	main.selectMenu[2] = true
	main.stageMenu = set.stage ~= 'random'
	local single = set.teams == 'single'
	for side = 1, 2 do
		main.teamMenu[side].single = true
		main.teamMenu[side].simul = not single
		main.teamMenu[side].tag = not single
		main.teamMenu[side].turns = not single
	end
	local rounds = tonumber(set.rounds) or 0
	if rounds > 0 then
		main.matchWins.single = {rounds, rounds}
		main.matchWins.simul = {rounds, rounds}
		main.matchWins.tag = {rounds, rounds}
	end
	local time = tonumber(set.time) or 0
	if time ~= 0 then
		main.roundTime = time
	end
	local title = motif.select_info.title.text.netplaylobby or motif.select_info.title.text.netplayversus
	-- A tournament lobby's match names its round (QUARTER-FINALS) or its
	-- place in the round robin (MATCH 3 OF 6); a long one in a big title
	-- font is drawn smaller rather than off the screen.
	local tournamentTitle = lobby.f_selectTitleText(L.state)
	textImgSetText(motif.select_info.title.TextSpriteData, tournamentTitle or title or '')
	if tournamentTitle ~= nil and textImgFitWidth ~= nil then
		textImgFitWidth(motif.select_info.title.TextSpriteData)
	end
	setGameMode('netplaylobby')
	setHomeTeam(1)
	-- One match, then back to the room (external/script/lobby_match.lua).
	main.luaPath = 'external/script/lobby_match.lua'
	hook.run('lobby.f_setupMatch', set)
end

-- The fight about to start, as a spectator loads it: character refs and
-- palettes in fight order (after order select) and team modes
-- (replay.f_selection). lobby_match.lua sends it with the replay stream
-- (nakama.setReplayInfo); the stream's header names the stage.
function lobby.f_selection()
	return replay.f_selection()
end

function lobby.f_publishSelection()
	if lobby.matchSeq == nil then
		return
	end
	pcall(nakama.setReplayInfo, {kind = 'lobby', seq = lobby.matchSeq, selection = lobby.f_selection(),
		names = lobby.matchNames or {'', ''}})
end

-- The stream of the pairing seq when this client has it: nakama.replayStatus()
-- with match_info from the lobby screens of the publishing player.
local function streamOf(seq)
	if nakama.replayStatus == nil then
		return nil
	end
	local ok, st = pcall(nakama.replayStatus)
	if not ok or type(st) ~= 'table' then
		return nil
	end
	local mi = st.match_info
	if type(mi) ~= 'table' or mi.kind ~= 'lobby' or tonumber(mi.seq) ~= seq then
		return nil
	end
	return st
end

-- Whether this client should ask the lobby for match seq from its start: it
-- missed the stream's start, or a direct link it stopped on purpose left a
-- gap in it (replayStatus().hole_seq).
local function needsBackfill(seq)
	local st = streamOf(seq)
	return st == nil or tonumber(st.hole_seq) == seq
end

-- The stage reference of the stage the players are on, or nil when this game
-- has no such stage. The stream header names the file the players' engine
-- loaded (sys.stage.def), which may be written differently from select.def
-- (start.f_getStageRef matches it however it is written). The fight is
-- launched with this reference and forceStage, so neither the stage menu
-- nor a random stage replaces it.
-- Whether def, a stream's stage, may be looked up or loaded: a plain file
-- name (start.f_plainDefName), and unless this game's roster already has
-- the stage, a .def file inside the game's folder (no absolute path, no
-- '..'), as a replay's (replay.lua).
function lobby.f_watchStageName(def)
	if not start.f_plainDefName(def) then
		return false
	end
	if main.f_findStageRef(def) ~= nil then
		return true
	end
	local slashed = '/' .. (def:gsub('\\', '/')) .. '/'
	return not def:match('^[/\\]') and not def:match('^%a:') and not slashed:find('/%.%./')
		and def:lower():match('%.def$') ~= nil
end

function lobby.f_watchStageRef(def)
	if type(def) ~= 'string' or not lobby.f_watchStageName(def) then
		print('Lobby watch: invalid stage name')
		return nil
	end
	local ok, ref = pcall(start.f_getStageRef, def)
	if not ok or type(ref) ~= 'number' or ref < 1 then
		print('Lobby watch: stage ' .. def .. ' not found')
		return nil
	end
	print('Lobby watch: stage ' .. def .. ' (' .. tostring(getStageInfo(ref).def) .. ', ref ' .. ref .. ')')
	return ref
end

-- Watches the current match: waits until its stream can play (asking the
-- lobby for it from the start when this client missed its beginning),
-- loads the same fight and plays it from the players' inputs. Esc stops
-- watching. Returns when the watched match (or watching) ends.
function lobby.f_watchMatch()
	local cur = L.state and L.state.current
	if cur == nil then
		return
	end
	local seq = cur.seq
	if needsBackfill(seq) then
		pcall(nakama.lobbySend, 'watch', {seq = seq})
	end
	pcall(nakama.lobbySend, 'watching', {watching = true})
	-- The stream straight from the host where a direct connection can be
	-- made, from the start of the wait; the lobby's relay is the fallback.
	if nakama.startWatchLink ~= nil then
		pcall(nakama.startWatchLink, cur.player1)
	end
	local function stop(key)
		if nakama.stopWatchLink ~= nil then
			pcall(nakama.stopWatchLink)
		end
		pcall(nakama.lobbySend, 'watching', {watching = false})
		if key ~= nil then
			warn(message(key))
		end
	end
	local r = waitFor('watching', {cur.player1_name or '', cur.player2_name or ''}, lobby.watchFrames, function()
		lobby.f_poll()
		lobby.f_tickPing()
		if roomClosed() ~= nil then
			return false
		end
		local st = streamOf(seq)
		if st ~= nil then
			if st.reset_reason ~= nil then
				return false
			end
			if st.ready then
				return true
			end
		end
		local now = L.state and L.state.current
		if (now == nil or now.seq ~= seq) and (st == nil or not st.ended) then
			return false
		end
	end, function()
		-- Full screen, inside the border when there is one (lobby.f_room
		-- runs this on the game surface): the room's own layout.
		drawRoom({R = info().room}, nil, 'menu', nil, nil)
	end)
	if r ~= true then
		if r ~= 'cancel' and roomClosed() == nil then
			stop('watchfailed')
		else
			stop()
		end
		return
	end
	local stream = streamOf(seq)
	local selection = stream.match_info.selection
	-- The stream header comes from the playing member: roster numbers only
	-- (start.f_validSelection; launchFight checks the palettes once the
	-- players' settings apply), and a stage file name (lobby.f_watchStageRef).
	if not start.f_validSelection(selection, true) or type(stream.stage) ~= 'string' or stream.stage == '' then
		stop('watchfailed')
		return
	end
	-- The players' settings first (the host's game options, in the stream
	-- header), then the lobby's rules on top, as on the players' machines.
	-- The stream is ready (checked above); wait = false keeps the engine's
	-- own spectator loading screen out if that changed meanwhile.
	local ok, started = pcall(nakama.startSpectatorReplay, {wait = false})
	if not ok or started ~= true then
		exitReplay()
		print('Lobby watch: ' .. tostring(started))
		if not ok and tostring(started):find('mismatch', 1, true) then
			stop('watchcontent')
		else
			stop('watchfailed')
		end
		return
	end
	-- The players' online names, as their fight screens show them.
	local names = stream.match_info.names
	online.f_clearMatchNames()
	if type(names) == 'table' then
		pcall(nakama.setMatchNames, tostring(names[1] or ''), tostring(names[2] or ''))
	end
	local settings = copy(L.state and L.state.settings or {})
	lobby.f_setupMatch(settings)
	start.f_selectReset(true)
	local stageRef = lobby.f_watchStageRef(stream.stage)
	if stageRef == nil then
		online.f_clearMatchNames()
		exitReplay()
		main.f_default()
		stop('watchcontent')
		return
	end
	main.t_availableChars = main.f_tableCopy(start.f_getOrderChars())
	start.t_roster = {}
	-- Replay inputs are read per side: controller 1 is player 1.
	resetRemapInput()
	main.f_saveBaseRemapInput()
	local winner = nil
	local game = start.f_game
	start.f_game = function(common)
		winner = game(common)
		return winner
	end
	local okFight, err = pcall(launchFight, {
		p1char = selection.p1,
		p2char = selection.p2,
		p1teammode = selection.p1teammode,
		p2teammode = selection.p2teammode,
		p1numchars = #selection.p1,
		p2numchars = #selection.p2,
		stage = stream.stage,
		stageNo = stageRef,
		forceStage = true,
		vsscreen = false,
		p1orderselect = false,
		p2orderselect = false,
		continue = false,
		quickcontinue = true,
		victoryscreen = false,
		winscreen = false,
	})
	start.f_game = game
	if not okFight then
		print('Lobby watch: ' .. tostring(err))
	end
	print('Lobby watch: match ' .. tostring(seq) .. ' winner ' .. tostring(winner))
	online.f_clearMatchNames()
	exitReplay()
	setMatchNo(-1)
	main.f_default()
	stop()
	esc(false)
	resetKey()
	bgReset(motif.lobbybgdef.BGDef)
	fadeInInit(info().fadein.FadeData)
	playMusic(true)
end

-- ---------------------------------------------------------------------------
-- Watching from the room
--
-- A member who does not play watches the match in a window of the room
-- (room.watch.window) while the room goes on around it: chat, the menus and
-- the member list keep working. WATCH AUTO (the default, kept per player)
-- starts it on its own once the players' stream can play; WATCH watches a
-- match this player skipped, or, when the screenpack has no window, watches
-- it full screen (lobby.f_watchMatch). The engine draws the fight inside
-- the window (setWatchWindow) and runs the room from its hooks meanwhile:
--   * game.watch_tick: lobby.roomTick, once per engine frame;
--   * game.border_bg and game.border: lobby.roomDraw, behind and around the
--     window.
-- Nothing that waits on the player (a message, lobby settings, this player's
-- own match) may run inside those hooks: lobby.roomTick leaves it in
-- rs.request and ends the watch (stopWatching), and the room loop runs it
-- once launchFight has returned.

-- True when matches are watched automatically (WATCH AUTO, the default).
function lobby.f_autoWatch()
	return loadPrefs().autowatch ~= 'off'
end

function lobby.f_setAutoWatch(on)
	loadPrefs().autowatch = on and 'auto' or 'off'
	savePrefs()
end

-- The match window in [Lobby Info] coordinates (x, y, width, height), or
-- nil when the screenpack has none (room.watch.window = 0, 0, 0, 0).
local function watchWindow()
	local w = info().room.watch
	local win = w and w.window
	if type(win) ~= 'table' then
		return nil
	end
	local x, y = tonumber(win[1]) or 0, tonumber(win[2]) or 0
	local width, height = tonumber(win[3]) or 0, tonumber(win[4]) or 0
	if width <= 0 or height <= 0 then
		return nil
	end
	return x, y, width, height
end

-- True when this game and the screenpack can show a match in the room. In
-- the bordered layout the match plays in the game rect (setWatchWindowGame),
-- whatever room.watch.window is. rs: the room's state (nil: lobby.room).
function lobby.f_watchWindowAvailable(rs)
	if clearWatchWindow == nil or stopWatching == nil then
		return false
	end
	local _, B = roomLayout(rs)
	if B ~= nil then
		return setWatchWindowGame ~= nil
	end
	return setWatchWindow ~= nil and watchWindow() ~= nil
end

-- A localcoord as the engine maps it onto its 320 units wide 4:3 space
-- (Rect.SetLocalcoord): the size of one game unit and the left edge.
local function localSpace(lc)
	local lx, ly = 320, 240
	if type(lc) == 'table' and (tonumber(lc[1]) or 0) > 0 and (tonumber(lc[2]) or 0) > 0 then
		lx, ly = tonumber(lc[1]), tonumber(lc[2])
	end
	local v = lx
	if lx * 3 > ly * 4 then
		v = ly * 4 / 3
	end
	return v / 320, -(lx * 320 / v - 320) / 2
end

-- A rectangle in [Lobby Info] coordinates converted to the screenpack's
-- ([Info] localcoord), the units setWatchWindow takes. The two differ when
-- [Lobby Info] sets its own localcoord.
function lobby.f_toMotifRect(x, y, w, h)
	local ls, lo = localSpace(info().localcoord)
	local ms, mo = localSpace(motif.info and motif.info.localcoord)
	return (x / ls + lo - mo) * ms, y / ls * ms, w / ls * ms, h / ls * ms
end

-- The pairing the room's window shows or waits for, or nil: the match
-- being played when this player is not in it, the lobby allows watching,
-- the screenpack has a window, and WATCH is AUTO and the match was not
-- watched or skipped already, or WATCH asked for this match.
function lobby.f_watchSeq(rs)
	local s = L.state
	local cur = s and s.current
	if s == nil or s.phase ~= 'playing' or cur == nil then
		return nil
	end
	if (tonumber(s.settings and s.settings.watch) or 0) <= 0 then
		return nil
	end
	local me = nakama.userId()
	if cur.player1 == me or cur.player2 == me or not lobby.f_watchWindowAvailable(rs) then
		return nil
	end
	if rs.watch.manual == cur.seq then
		return cur.seq
	end
	if not lobby.f_autoWatch() or rs.watch.done[cur.seq] then
		return nil
	end
	return cur.seq
end

-- The room's state from one frame to the next (lobby.roomTick,
-- lobby.roomDraw). Its layout is picked here, once: room.bordered with a
-- border it fits (B, the strips), else room.
function lobby.newRoomState()
	local B = lobby.f_borderLayout()
	local r = info().room
	if B ~= nil then
		r = r.bordered
	end
	return {
		R = r,
		B = B,
		m = newMenu(r.menu),
		pm = newMenu(r.playermenu),
		-- 'menu', 'chat', 'players', 'playermenu', or, while the match plays
		-- in the window, 'window' (the cursor is on it) and 'control' (it is
		-- selected: its rewind and fast-forward controls are the player's).
		focus = 'menu',
		cursorIndex = 1,
		target = nil,
		entry = nil,
		guard = lobby.inputGuardFrames,
		signature = nil,
		-- What the room loop runs next: {kind = 'closed' (reason), 'leave',
		-- 'play', 'settings', 'watch' (full screen) or 'window' (seq)}.
		request = nil,
		-- The match plays in the window (lobby.roomTick runs from the engine).
		watching = false,
		watch = {
			seq = nil, -- the pairing the window shows or waits for
			ready = false, -- its stream can play
			done = {}, -- pairings watched or skipped: WATCH AUTO leaves them
			asked = {}, -- pairings whose stream was asked for from its start
			manual = nil, -- the pairing WATCH asked for
			transport = nil, -- how the stream arrives: 'p2p' or 'server'
			link = nil, -- the pairing the direct link to its host was started for
		},
	}
end

-- Leaves req for the room loop. While the match plays in the window, the
-- watch ends first: req runs once launchFight has returned.
local function roomRequest(rs, req, opts)
	if rs.request == nil then
		rs.request = req
	end
	if opts.watching and stopWatching ~= nil then
		stopWatching()
	end
end

-- The direct link to the host of pairing seq (nakama.startWatchLink), the
-- stream's first choice: started once per pairing, as soon as the window
-- waits for it, so the stream comes straight from the host where it can and
-- the lobby's relay is only the fallback.
function lobby.f_startWatchLink(w, seq, host)
	if w.link == seq or host == nil then
		return
	end
	if w.link ~= nil then
		lobby.f_stopWatchLink(w)
	end
	w.link = seq
	if nakama.startWatchLink ~= nil then
		pcall(nakama.startWatchLink, host)
	end
end

-- Closes the direct link, when one was started.
function lobby.f_stopWatchLink(w)
	if w.link == nil then
		return
	end
	w.link = nil
	if nakama.stopWatchLink ~= nil then
		pcall(nakama.stopWatchLink)
	end
end

-- Follows the pairing the window waits for (not while it plays).
local function updateWatch(rs)
	local w = rs.watch
	local cur = L.state and L.state.current
	if w.manual ~= nil and (cur == nil or cur.seq ~= w.manual) then
		w.manual = nil
	end
	w.seq = lobby.f_watchSeq(rs)
	w.ready = false
	if w.seq == nil then
		-- WATCH OFF, the match ended or this player plays next.
		lobby.f_stopWatchLink(w)
		return
	end
	-- The players' stream has started: connect to the host now.
	if cur.watch then
		lobby.f_startWatchLink(w, w.seq, cur.player1)
	end
	local st = streamOf(w.seq)
	-- A member who missed the start of the stream (joined the lobby during
	-- the match) asks the lobby to send it from its start.
	if st == nil and cur.watch and not w.asked[w.seq] then
		w.asked[w.seq] = true
		pcall(nakama.lobbySend, 'watch', {seq = w.seq})
	elseif cur.watch and needsBackfill(w.seq) then
		-- A gap left by a link stopped earlier: sending the command clears it.
		pcall(nakama.lobbySend, 'watch', {seq = w.seq})
	end
	if st ~= nil and st.reset_reason ~= nil then
		-- The players withdrew the stream: nothing to watch.
		w.done[w.seq] = true
		w.seq = nil
		lobby.f_stopWatchLink(w)
	elseif st ~= nil and st.ready then
		w.ready = true
	end
end

-- ---------------------------------------------------------------------------
-- Tournament chart (BRACKET on the room menu)
--
-- A round robin or bracket lobby's matches as a chart: the round-robin
-- grid or the bracket, drawn by tournament.lua's chart code
-- (tournament_chart.lua lays it out from plain tables) with tournament.
-- bracket's and tournament.pools' boxes, texts and windows, under the
-- room's own room.chart title, status and hint. The chart comes from the
-- lobby's state (tournament.schedule or tournament.rounds, entrants as
-- indices); a server that does not send it gives no chart.

local roundKeys = {'final', 'semis', 'quarters'}
local defaultRoundText = {round = 'ROUND %d', quarters = 'QUARTER-FINALS', semis = 'SEMI-FINALS', final = 'FINAL'}

-- A lobby bracket round's name ({key, n}, as tournament.round.text names
-- it): final, semis and quarters count back from the last round (total).
function lobby.f_roundInfo(r, total)
	return {key = roundKeys[total - r + 1] or 'round', n = r}
end

-- The text of a round ({key, n}) from tournament.round.text.
function lobby.f_roundText(ri)
	if type(ri) ~= 'table' or ri.key == nil then
		return ''
	end
	local texts = ((info().tournament or {}).round or {}).text or {}
	local text = texts[ri.key]
	if text == nil or text == '' then
		text = defaultRoundText[ri.key] or tostring(ri.key)
	end
	return fmt(text, tonumber(ri.n) or 0)
end

-- The matches in each round of a lobby bracket: the rounds the server sent
-- (tournament.rounds), then the rounds to come, each half the round
-- before, rounded up, down to the final. An older server sends no rounds:
-- the entrants make round 1.
function lobby.f_bracketCounts(t)
	local counts = {}
	if type(t) ~= 'table' then
		return counts
	end
	if type(t.rounds) == 'table' and #t.rounds > 0 then
		for r, round in ipairs(t.rounds) do
			counts[r] = type(round) == 'table' and #round or 0
		end
	else
		local n = type(t.entrants) == 'table' and #t.entrants or 0
		if n < 2 then
			return counts
		end
		counts[1] = math.ceil(n / 2)
	end
	while counts[#counts] > 1 do
		counts[#counts + 1] = math.ceil(counts[#counts] / 2)
	end
	return counts
end

-- Whether a match ({a, b} ids) is the pairing pair ({player1, player2}).
local function isPairing(x, pair)
	return type(pair) == 'table' and x.a ~= nil and x.b ~= nil and
		((pair.player1 == x.a and pair.player2 == x.b) or (pair.player1 == x.b and pair.player2 == x.a))
end

-- The chart of lobby state s as a tournament view (tournament_chart.lua's
-- input), and the floor that marks the match being played; nil when the
-- lobby has no chart (not a tournament, not started, or an older server).
-- me: this player's user id. A round robin is one pool (sets M<i>); a
-- bracket is single elimination (sets W<round>-<match>), its later rounds
-- empty until they are drawn.
function lobby.f_chartView(s, me)
	local t = type(s) == 'table' and s.tournament or nil
	if type(t) ~= 'table' or not t.started or type(t.entrants) ~= 'table' then
		return nil
	end
	local format = (s.settings or {}).format
	local ids = t.entrants
	local names = type(t.entrant_names) == 'table' and t.entrant_names or {}
	local entrants = {}
	for i, id in ipairs(ids) do
		local name = names[i]
		if name == nil or name == '' then
			name = nameOf(id)
		end
		table.insert(entrants, {id = id, name = name})
	end
	local function idOf(i)
		return i ~= nil and ids[tonumber(i) or 0] or nil
	end
	local floor = {on_setups = {}}
	local function playing(x)
		table.insert(floor.on_setups, {set = x.id, state = 'playing'})
	end
	local view = {state = t.finished and 'finished' or 'running', entrants = entrants, you = me, sets = {}}
	if format == 'round_robin' then
		if type(t.schedule) ~= 'table' then
			return nil
		end
		local wins, decided = {}, false
		for i, m in ipairs(t.schedule) do
			if type(m) == 'table' then
				local x = {id = 'M' .. i, phase = 'pools', pool = 1, round = 1, match = i, a = idOf(m.a), b = idOf(m.b),
					winner = idOf(m.winner)}
				if x.winner ~= nil then
					x.status = 'done'
					wins[x.winner] = (wins[x.winner] or 0) + 1
					decided = true
				elseif m.skipped or t.finished then
					x.status = 'dead'
				elseif i == tonumber(t.schedule_index) and isPairing(x, s.current) then
					x.status = 'ready'
					playing(x)
				elseif isPairing(x, s.next) then
					x.status = 'ready'
				else
					x.status = 'pending'
				end
				table.insert(view.sets, x)
			end
		end
		view.format, view.phase = 'pools', 'pools'
		view.pools = {ids}
		-- Places by sets won, once a match has a result.
		view.standings = {}
		if decided then
			for _, id in ipairs(ids) do
				local rank = 1
				for _, other in ipairs(ids) do
					if (wins[other] or 0) > (wins[id] or 0) then
						rank = rank + 1
					end
				end
				table.insert(view.standings, {id = id, pool_rank = rank})
			end
		end
		return view, floor
	elseif format == 'bracket' then
		if type(t.rounds) ~= 'table' or #t.rounds == 0 then
			return nil
		end
		local counts = lobby.f_bracketCounts(t)
		local total = #counts
		local round = tonumber(t.round) or #t.rounds
		local index = tonumber(t.match_index) or 1
		for r = 1, total do
			local known = type(t.rounds[r]) == 'table' and t.rounds[r] or nil
			local later = type(t.rounds[r + 1]) == 'table' and t.rounds[r + 1] or nil
			for m = 1, counts[r] do
				local km = known and type(known[m]) == 'table' and known[m] or nil
				local x = {id = 'W' .. r .. '-' .. m, phase = 'bracket', bracket = 'W', round = r, match = m,
					round_info = lobby.f_roundInfo(r, total)}
				if km ~= nil then
					x.a, x.b, x.winner = idOf(km.a), idOf(km.b), idOf(km.winner)
					if x.a ~= nil and km.b == nil then
						-- A bye: the entrant goes through.
						x.b_dead = true
						x.kind = 'bye'
					end
					if x.winner ~= nil then
						x.status = 'done'
					elseif t.finished or r < round or (r == round and m < index) then
						-- Both entrants left before it was played.
						x.status = 'dead'
					elseif isPairing(x, s.current) then
						x.status = 'ready'
						playing(x)
					elseif isPairing(x, s.next) then
						x.status = 'ready'
					else
						x.status = 'pending'
					end
				else
					x.status = 'pending'
				end
				if r < total then
					-- Where the winner went (the next round's draw, when it is
					-- known), else where the pairing order sends them.
					local nm, slot = nil, nil
					if later ~= nil and km ~= nil and km.winner ~= nil then
						for j, n in ipairs(later) do
							if type(n) == 'table' and n.a == km.winner then
								nm, slot = j, 'a'
							elseif type(n) == 'table' and n.b == km.winner then
								nm, slot = j, 'b'
							end
						end
					end
					if nm == nil then
						nm = math.ceil(m / 2)
						slot = (m % 2 == 1) and 'a' or 'b'
					end
					x.next = 'W' .. (r + 1) .. '-' .. nm
					x.next_slot = slot
				end
				table.insert(view.sets, x)
			end
		end
		view.format, view.phase = 'single', 'bracket'
		return view, floor
	end
	return nil
end

-- What the chart's status line and the select screen's title say of the
-- tournament: the current round's name (a bracket) or the match number
-- and count (a round robin); nil when the lobby has neither.
function lobby.f_tournamentProgress(s)
	local t = type(s) == 'table' and s.tournament or nil
	if type(t) ~= 'table' or not t.started then
		return nil
	end
	local format = (s.settings or {}).format
	if format == 'bracket' then
		local counts = lobby.f_bracketCounts(t)
		local r = tonumber(t.round) or 0
		if r < 1 or r > #counts then
			return nil
		end
		return {kind = 'bracket', round = lobby.f_roundText(lobby.f_roundInfo(r, #counts))}
	elseif format == 'round_robin' then
		local i = tonumber(t.schedule_index)
		local n = type(t.schedule) == 'table' and #t.schedule or 0
		if i == nil or n == 0 then
			return nil
		end
		return {kind = 'roundrobin', match = math.min(i, n), count = n}
	end
	return nil
end

-- The select screen's title for the lobby's current match:
-- room.selecttitle.text.bracket (%s: the round) or text.roundrobin (%d,
-- %d: the match, the count); nil for other lobbies (the screenpack's
-- netplaylobby title).
function lobby.f_selectTitleText(s)
	local p = lobby.f_tournamentProgress(s)
	if p == nil then
		return nil
	end
	local texts = (info().room.selecttitle or {}).text or {}
	local text
	if p.kind == 'bracket' then
		text = fmt(texts.bracket, p.round)
	else
		text = fmt(texts.roundrobin, p.match, p.count)
	end
	if text == '' then
		return nil
	end
	return text
end

-- Whether the room offers the chart: the lobby sends one and the game has
-- the tournament screens' chart code.
function lobby.f_chartAvailable()
	if type(tournament) ~= 'table' or type(tournament.chart) ~= 'table' or tournament.drawChart == nil then
		return false
	end
	local s = L.state
	local t = type(s) == 'table' and s.tournament or nil
	if type(t) ~= 'table' or not t.started or type(t.entrants) ~= 'table' then
		return false
	end
	local format = (s.settings or {}).format
	if format == 'round_robin' then
		return type(t.schedule) == 'table'
	end
	return format == 'bracket' and type(t.rounds) == 'table' and #t.rounds > 0
end

-- The chart screen (BRACKET on the room menu): the lobby's round-robin
-- grid or bracket, kept current with the lobby. Up and down step through
-- the boxes (the room menu's next and previous keys), tournament.bracket's
-- left and right keys follow the bracket, a held key repeats; confirm or
-- cancel goes back. tick() runs every frame (the room keeps playing) and
-- may return true to close the screen: this player's match, or the room
-- closing.
function lobby.f_chart(tick)
	if type(tournament) ~= 'table' or type(tournament.chart) ~= 'table' then
		return
	end
	local tc = tournament.chart
	local C = tc.C
	local r = info().room
	local rc = r.chart or {}
	local keys = r.menu
	local bt = (info().tournament or {}).bracket or {}
	-- The screen's state, in one table: this gopher-lua loses a write to a
	-- local made outside the closures that capture it.
	local S = {state = nil, kind = nil, ch = {}, sel = nil, gsel = nil, cam = {x = 0, y = 0}, status = ''}
	local function focus()
		if S.ch.layout ~= nil and S.sel ~= nil then
			local cw = tc.window(false)
			S.cam = C.camera(S.ch.layout, S.sel, S.cam, cw.innerW, cw.innerH)
		elseif S.ch.grid ~= nil and S.gsel ~= nil then
			local cw = tc.window(true)
			S.cam = C.gridCamera(S.ch.grid, S.gsel, S.cam, tc.gridGeometry(), cw.innerW, cw.innerH)
		end
	end
	local function rebuild()
		S.state = L.state
		local view, floor = lobby.f_chartView(L.state, nakama.userId())
		local pages = view and C.pages(view) or {}
		local page = pages[C.firstPage(view, pages) or 1]
		local grid = page ~= nil and page.kind == 'pool'
		local txt = tc.texts(grid)
		txt.name = function(id)
			for _, e in ipairs(view.entrants) do
				if e.id == id then
					return e.name
				end
			end
			return ''
		end
		-- (No setups in a lobby.)
		txt.setup = function()
			return ''
		end
		S.kind = view and (grid and 'roundrobin' or 'bracket') or nil
		if page == nil then
			S.ch = {}
		elseif grid then
			S.ch = {page = page, grid = C.poolGrid(view, page.n, txt, floor)}
			if S.gsel == nil or S.ch.grid.rows[S.gsel.row] == nil or S.gsel.col > S.ch.grid.cols then
				S.gsel = tc.firstCell(S.ch.grid)
				S.cam = {x = 0, y = 0}
			end
		else
			S.ch = {page = page, layout = C.bracketLayout(view, page, tc.bracketGeometry(), floor, txt)}
			if S.sel == nil or S.ch.layout.byId[S.sel] == nil then
				S.sel = C.firstSelection(S.ch.layout, view)
				S.cam = {x = 0, y = 0}
			end
		end
		local texts = (rc.status or {}).text or {}
		local p = lobby.f_tournamentProgress(L.state)
		local t = L.state and L.state.tournament or {}
		if t.finished then
			S.status = texts.finished or ''
		elseif p ~= nil and p.kind == 'bracket' then
			S.status = fmt(texts.bracket, p.round)
		elseif p ~= nil then
			S.status = fmt(texts.roundrobin, p.match, p.count)
		else
			S.status = ''
		end
		focus()
	end
	local function draw()
		drawBackground()
		drawPanels(rc.panel)
		local titles = (rc.title or {}).text or {}
		drawText(rc.title, titles[S.kind or ''] or '')
		drawText(rc.hint, (rc.hint or {}).text)
		tournament.drawChart(S.ch, S.cam, S.sel, S.gsel, '')
		drawText(rc.status, S.status)
		drawForeground()
	end
	local step = tournament.stepPressed or function(k)
		return pressed(k)
	end
	local guard = lobby.inputGuardFrames
	resetKey()
	while true do
		if tick ~= nil and tick() then
			return
		end
		if L.state == nil then
			return
		end
		if L.state ~= S.state then
			rebuild()
		end
		if guard > 0 then
			guard = guard - 1
		elseif cancelPressed(keys) or pressed(keys.done.key) then
			snd(info().cancel.snd)
			return
		else
			local dir
			if step(keys.next.key) then
				dir = 'down'
			elseif step(keys.previous.key) then
				dir = 'up'
			elseif step((bt.right or {}).key) then
				dir = 'right'
			elseif step((bt.left or {}).key) then
				dir = 'left'
			end
			if dir ~= nil then
				local moved = false
				if S.ch.layout ~= nil and S.sel ~= nil then
					local to = C.move(S.ch.layout, S.sel, dir, true)
					moved = to ~= S.sel
					S.sel = to
				elseif S.ch.grid ~= nil and S.gsel ~= nil then
					local to = C.gridMove(S.ch.grid, S.gsel, dir, true)
					moved = to.row ~= S.gsel.row or to.col ~= S.gsel.col
					S.gsel = to
				end
				if moved then
					snd(info().cursor.move.snd)
					focus()
				end
			end
		end
		draw()
		refresh()
	end
end

local function roomMenuItems(rs)
	local m = rs.m
	local s = L.state
	local set = s and s.settings or {}
	local host = isHost()
	local v = m.sec.menu.valuename or {}
	setMenuItems(m, menuItems(m.sec.menu, function(name)
		if name == 'settings' then
			if not host or s == nil then
				return false
			end
			if s.phase == 'playing' or s.phase == 'results' then
				return false
			end
			return isQueueFormat(set.format) or s.phase == 'finished' or not (s.tournament and s.tournament.started)
		elseif name == 'start' then
			if not host or s == nil then
				return false
			end
			if isQueueFormat(set.format) then
				return set.start == 'host' and not s.started
			end
			local t = s.tournament or {}
			return not t.started or t.finished
		elseif name == 'watch' then
			-- Not while the window shows the match or waits for it.
			return lobby.f_canWatch() and rs.watch.seq == nil and not rs.watching
		elseif name == 'autowatch' then
			return lobby.f_watchWindowAvailable(rs)
		elseif name == 'chart' then
			return lobby.f_chartAvailable()
		end
		return true
	end, function(name, text)
		if name == 'ready' and L.me ~= nil and L.me.ready and (v.unready or '') ~= '' then
			return v.unready
		elseif name == 'chart' and set.format == 'round_robin' and (v.roundrobin or '') ~= '' then
			return v.roundrobin
		elseif name == 'autowatch' then
			local shown = v.watchoff
			if lobby.f_autoWatch() then
				shown = v.watchauto
			end
			if (shown or '') ~= '' then
				return shown
			end
		end
	end))
end

-- True when this player can watch the match being played: the lobby allows
-- it, the players' stream has started, and this player is not one of them.
function lobby.f_canWatch()
	local s = L.state
	local cur = s and s.current
	if s == nil or s.phase ~= 'playing' or cur == nil or not cur.watch then
		return false
	end
	if (tonumber(s.settings and s.settings.watch) or 0) <= 0 then
		return false
	end
	local me = nakama.userId()
	return cur.player1 ~= me and cur.player2 ~= me
end

local function playerMenuItems(pm, target)
	local host = isHost()
	local me = nakama.userId()
	local v = pm.sec.menu.valuename or {}
	setMenuItems(pm, menuItems(pm.sec.menu, function(name)
		if name == 'kick' or name == 'host' then
			return host and target ~= me
		elseif name == 'mute' then
			return target ~= me
		end
		return true
	end, function(name, text)
		if name == 'mute' and L.muted[target] and (v.unmute or '') ~= '' then
			return v.unmute
		end
	end))
end

-- ---------------------------------------------------------------------------
-- Selecting the watch window
--
-- While the match plays in the window, the cursor moves from the menu bar
-- onto the window (room.watch.focus.enter.key, up by default) and back
-- (leave.key, exit.key, Esc or the room menu's cancel.key less confirm.key's
-- buttons). Confirming there (confirm.key; when it is empty, the room
-- menu's done.key less exit.key's buttons, so that a kick only goes back)
-- selects the window (setWatchFocus): the engine then rewinds the match
-- while rewind.key is held, fast-forwards it up to the stream's cushion
-- while forward.key is held, plays it fast up to the cushion when live.key
-- is pressed and pauses or unpauses it when pause.key is pressed, and the
-- room's menus take no input. A button still held from the confirm counts
-- only once it is let go. exit.key (the kicks by default), Esc (Android's
-- Back) and the room menu's cancel.key (less the controls' buttons: HDBZ's
-- Start cancels the menus but pauses here) give the cursor back to the menu
-- bar; the match plays on from where it is, unpaused (a rewound match
-- catches up by itself as the engine paces it). The window closing with the
-- cursor on it does the same. The match ending while the window is
-- selected shows a notice over it instead (room.watch.focus.hint.text.
-- ended) until a button is pressed: the window's buttons are also the
-- menus' (HDBZ's punches confirm, Start cancels), and one meant for the
-- window just after the match ended must not select a menu item, however
-- long after. That press only closes the notice. The engine keeps rewind
-- points while the
-- window plays unselected too (one a second), so a rewind just after
-- selecting it reaches back before the selection.

-- The window's state from the engine: selected, can be selected, and what
-- its controls do ('rewind', 'paused', 'live', 'forward', 'cushion' or
-- '').
local function watchFocusState()
	if watchFocus == nil or setWatchFocus == nil then
		return false, false, ''
	end
	local focused, available, state = watchFocus()
	return focused == true, available == true, state or ''
end

-- keys less the buttons in minus (key lists, as the screenpack gives them).
local function keysWithout(keys, minus)
	local out = {}
	for _, k in ipairs(keys or {}) do
		local found = false
		for _, m in ipairs(minus or {}) do
			if k == m then
				found = true
				break
			end
		end
		if not found then
			table.insert(out, k)
		end
	end
	return out
end

-- The window was let go of while selected (its match ended): the room's
-- menus take no input until a button has been pressed (watchNoticeKeys:
-- it closes the notice and does nothing else). A button still held then
-- counts only once pressed again (getInput reports a press).
local function watchEnded(rs)
	local fk = roomLayout(rs).watch.focus
	local text = fk and fk.hint and fk.hint.text and fk.hint.text.ended or ''
	if text == '' then
		-- No notice: the menus take input at once.
		rs.focus = 'menu'
		return
	end
	rs.focus = 'ended'
end

-- Puts the cursor back on the menu bar when the window it was on stopped
-- playing, or is no longer selected. Let go of while selected (its match
-- ended), the room shows the 'ended' notice (watchEnded) until a button is
-- pressed.
local function syncWatchFocus(rs, watching)
	if rs.focus ~= 'window' and rs.focus ~= 'control' then
		return
	end
	local focused, available = watchFocusState()
	if not watching or not available or (rs.focus == 'control' and not focused) then
		if focused then
			setWatchFocus(false)
		end
		if rs.focus == 'control' then
			watchEnded(rs)
		else
			rs.focus = 'menu'
		end
	end
end

-- A focus key list (room.watch.focus.<name>.key), or nil.
local function focusKeys(fk, name)
	return fk[name] ~= nil and fk[name].key or nil
end

-- The buttons that select the window: confirm.key, or when it is empty the
-- room menu's done.key less exit.key's buttons.
local function watchConfirmKeys(fk, keys)
	local confirm = focusKeys(fk, 'confirm')
	if confirm == nil or #confirm == 0 then
		confirm = keysWithout(keys.done.key, focusKeys(fk, 'exit'))
	end
	return confirm
end

-- The selected window's control buttons (rewind, forward, live, pause).
local function watchControlKeys(fk)
	local out = {}
	for _, name in ipairs({'rewind', 'forward', 'live', 'pause'}) do
		for _, k in ipairs(focusKeys(fk, name) or {}) do
			table.insert(out, k)
		end
	end
	return out
end

-- Directions (and the sticks' tokens for them) repeat while held.
local directionTokens = {U = true, D = true, L = true, R = true, B = true, F = true, ['LS_X-'] = true,
	['LS_X+'] = true, ['LS_Y-'] = true, ['LS_Y+'] = true}

-- The buttons that close the 'ended' notice: the window's (confirm, the
-- controls, exit) and the room menu's done.key and cancel.key, less the
-- directions: one held as the match ended (rewinding with the default L)
-- repeats, and would close the notice at once.
local function watchNoticeKeys(fk, keys)
	local out = {}
	local lists = {watchConfirmKeys(fk, keys), watchControlKeys(fk), focusKeys(fk, 'exit'),
		keys.done and keys.done.key, keys.cancel and keys.cancel.key}
	for _, list in ipairs(lists) do
		for _, k in ipairs(list or {}) do
			if not directionTokens[k] then
				table.insert(out, k)
			end
		end
	end
	return out
end

-- This frame's input for the window: moving onto it, selecting it, leaving
-- it, closing the notice of its match's end. Returns true when the input
-- was the window's (the room's menus take none of it).
local function watchFocusTick(rs, keys, watching)
	local fk = roomLayout(rs).watch.focus
	if fk == nil then
		if rs.focus == 'ended' then
			rs.focus = 'menu'
		end
		return false
	end
	if rs.focus == 'ended' then
		-- The menus wait for a press to close the notice; that press is
		-- only the notice's.
		local back = esc()
		if back then
			esc(false)
		end
		if back or pressed(watchNoticeKeys(fk, keys)) then
			snd(info().cancel.snd)
			rs.focus = 'menu'
		end
		return true
	elseif rs.focus == 'control' then
		-- The room menu's cancel.key exits less the controls' buttons.
		if esc() or pressed(focusKeys(fk, 'exit')) or pressed(keysWithout(keys.cancel.key, watchControlKeys(fk))) then
			esc(false)
			setWatchFocus(false)
			snd(info().cancel.snd)
			rs.focus = 'menu'
		end
		return true
	elseif rs.focus == 'window' then
		-- exit.key goes back here too, so its buttons do not also confirm;
		-- the room menu's cancel.key less the confirm's buttons.
		local confirm = watchConfirmKeys(fk, keys)
		local back = esc()
		if back then
			esc(false)
		end
		if back or pressed(keysWithout(keys.cancel.key, confirm)) or pressed(fk.leave.key) or pressed(focusKeys(fk, 'exit')) then
			snd(info().cancel.snd)
			rs.focus = 'menu'
		elseif pressed(confirm) then
			if setWatchFocus(true, fk.rewind.key, fk.forward.key, focusKeys(fk, 'live'), focusKeys(fk, 'pause')) then
				snd(info().cursor.done.snd)
				rs.focus = 'control'
			end
		end
		return true
	elseif rs.focus == 'menu' and watching then
		local _, available = watchFocusState()
		if available and pressed(fk.enter.key) then
			snd(info().cursor.move.snd)
			rs.focus = 'window'
			return true
		end
	end
	return false
end

-- One frame of the room: the lobby state, this player's input and what
-- follows from them. It never waits: what does is left in rs.request for
-- the room loop. opts.watching: run by the engine (game.watch_tick) while
-- the match plays in the window.
function lobby.roomTick(rs, opts)
	opts = opts or {}
	local watching = opts.watching == true
	if rs.request ~= nil then
		-- On the way out of the watch, or the room loop runs it next.
		return
	end
	local r, B = roomLayout(rs)
	lobby.f_poll()
	local closed = roomClosed()
	if closed ~= nil then
		roomRequest(rs, {kind = 'closed', reason = closed}, opts)
		return
	end
	lobby.f_tickPing()
	-- This player's match comes first, even over the match being watched.
	if myPairingPending() then
		roomRequest(rs, {kind = 'play'}, opts)
		return
	end
	local w = rs.watch
	if watching then
		if L.frame % 30 == 0 then
			local st = streamOf(w.seq)
			w.transport = st and st.transport or nil
		end
	else
		updateWatch(rs)
	end
	local layout = watching or w.seq ~= nil
	local m, pm = rs.m, rs.pm
	-- Rebuild the menus when what they depend on changes.
	local s = L.state
	local sig = table.concat({tostring(isHost()), s.phase, tostring(s.started), tostring(L.me and L.me.ready),
		tostring(s.settings and s.settings.start), tostring(s.tournament and s.tournament.started),
		tostring(s.tournament and s.tournament.finished), tostring(s.settings and s.settings.format),
		tostring(lobby.f_canWatch()), tostring(layout), tostring(rs.watching), tostring(w.seq),
		tostring(lobby.f_autoWatch()), tostring(lobby.f_chartAvailable())}, '|')
	if sig ~= rs.signature then
		rs.signature = sig
		roomMenuItems(rs)
		if rs.focus == 'playermenu' then
			playerMenuItems(pm, rs.target)
		end
	end
	local move = menuMove
	local keys = r.menu
	if layout and B == nil then
		move = barMove
	end
	local members = s.members or {}
	if rs.focus == 'players' and rs.cursorIndex > #members then
		rs.cursorIndex = math.max(1, #members)
	end
	syncWatchFocus(rs, watching)
	if rs.guard > 0 then
		rs.guard = rs.guard - 1
	elseif rs.focus == 'chat' then
		local done = editText(rs.entry, lobby.chatLimit)
		if done ~= nil then
			if done and rs.entry.text ~= '' then
				pcall(nakama.lobbySend, 'chat', {text = rs.entry.text})
			end
			rs.entry = nil
			rs.focus = 'menu'
			rs.guard = lobby.inputGuardFrames
		end
	elseif not watching and fadeActive() then
		-- (While watching, the fade is the fight's.)
		if esc() or pressed(keys.cancel.key) then
			fadeSkip()
		end
	elseif watchFocusTick(rs, keys, watching) then
		-- The window's input (moving onto it, selecting it, leaving it).
	elseif rs.focus == 'players' then
		if cancelPressed(keys) then
			snd(info().cancel.snd)
			rs.focus = 'menu'
		elseif pressed(keys.next.key) then
			if rs.cursorIndex < #members then
				rs.cursorIndex = rs.cursorIndex + 1
				snd(info().cursor.move.snd)
			end
		elseif pressed(keys.previous.key) then
			if rs.cursorIndex > 1 then
				rs.cursorIndex = rs.cursorIndex - 1
				snd(info().cursor.move.snd)
			end
		elseif pressed(keys.done.key) and members[rs.cursorIndex] ~= nil then
			snd(info().cursor.done.snd)
			rs.target = members[rs.cursorIndex].user_id
			playerMenuItems(pm, rs.target)
			pm.item, pm.cursorPosY = 1, 1
			rs.focus = 'playermenu'
		end
	elseif rs.focus == 'playermenu' then
		if cancelPressed(r.playermenu) then
			snd(info().cancel.snd)
			rs.focus = 'players'
		elseif pressed(r.playermenu.done.key) then
			local name = pm.items[pm.item] and pm.items[pm.item].itemname or ''
			snd(info().cursor.done.snd)
			if name == 'mute' then
				L.muted[rs.target] = not L.muted[rs.target] or nil
			elseif name == 'kick' then
				pcall(nakama.lobbySend, 'kick', {user_id = rs.target})
			elseif name == 'host' then
				pcall(nakama.lobbySend, 'host', {user_id = rs.target})
			end
			rs.focus = 'players'
		else
			move(pm)
		end
	else
		if cancelPressed(keys) then
			local name = m.items[m.item] and m.items[m.item].itemname or ''
			snd(info().cancel.snd)
			-- Cancel moves the cursor to LEAVE, and leaves from there. A
			-- screenpack that hides LEAVE leaves on the first cancel.
			local hasLeave = false
			for _, it in ipairs(m.items) do
				if it.itemname == 'leave' then
					hasLeave = true
				end
			end
			if name == 'leave' or not hasLeave then
				roomRequest(rs, {kind = 'leave'}, opts)
				return
			end
			selectMenuItem(m, 'leave')
		elseif pressed(keys.done.key) then
			local name = m.items[m.item] and m.items[m.item].itemname or ''
			if name == 'leave' then
				snd(info().cancel.snd)
				roomRequest(rs, {kind = 'leave'}, opts)
				return
			end
			snd(info().cursor.done.snd)
			if name == 'ready' then
				local ready = not (L.me ~= nil and L.me.ready)
				pcall(nakama.lobbySend, 'ready', {ready = ready})
				if ready then
					eventSnd('ready')
				end
			elseif name == 'chat' then
				rs.entry = {text = ''}
				rs.focus = 'chat'
				resetKey()
			elseif name == 'settings' then
				roomRequest(rs, {kind = 'settings'}, opts)
				return
			elseif name == 'chart' then
				roomRequest(rs, {kind = 'chart'}, opts)
				return
			elseif name == 'start' then
				pcall(nakama.lobbySend, 'start')
			elseif name == 'watch' and s.current ~= nil then
				if lobby.f_watchWindowAvailable(rs) then
					-- In the window, also when WATCH is OFF or this match
					-- was skipped.
					w.manual = s.current.seq
					w.done[s.current.seq] = nil
					rs.signature = nil
				else
					roomRequest(rs, {kind = 'watch'}, opts)
					return
				end
			elseif name == 'autowatch' then
				local on = not lobby.f_autoWatch()
				lobby.f_setAutoWatch(on)
				if not on and w.seq ~= nil then
					-- OFF ends the watch, and WATCH AUTO does not start this
					-- match again.
					w.done[w.seq] = true
					w.manual = nil
					if watching then
						stopWatching()
					else
						w.seq = nil
						w.ready = false
						lobby.f_stopWatchLink(w)
					end
				end
				rs.signature = nil
			elseif name == 'players' then
				rs.focus = 'players'
				rs.cursorIndex = 1
				for i, member in ipairs(members) do
					if member.user_id == nakama.userId() then
						rs.cursorIndex = i
					end
				end
			end
		else
			move(m)
		end
	end
	if not watching and w.ready and w.seq ~= nil then
		roomRequest(rs, {kind = 'window', seq = w.seq}, opts)
	end
end

-- The watch properties in use (room.watch, or room.bordered.watch) and the
-- origin of the element name: the match window's top left, or in the
-- bordered layout the anchor of name ('transport' or 'focus'). x is nil
-- when the room has no window.
local function watchAt(rs, name)
	local R, B = roomLayout(rs)
	if B ~= nil then
		local x, y = anchorPos(R, B, name)
		return R.watch or {}, x, y
	end
	local x, y = watchWindow()
	return R.watch, x, y
end

-- The match window's frame and background, and its text (room.watch.text,
-- %s, %s: the players): text.waiting until the stream can play,
-- text.loading behind the fight while it loads (the fight covers it). The
-- frame is room.watch.focus.cursor while the cursor is on the window, and
-- room.watch.focus.frame while it is selected. In the bordered layout the
-- window is the game rect: the frames are drawn around it, the
-- background over it, and the text from its centre.
local function drawWatchWindow(rs, watching, focus)
	local R, B = roomLayout(rs)
	local w = R.watch or {}
	local x, y, g = nil, nil, nil
	if B ~= nil then
		g = B.game
		x, y = g.cx, g.cy
	else
		x, y = watchWindow()
		if x == nil then
			return
		end
	end
	local fk = w.focus or {}
	local frame = w.frame
	if watching and focus == 'control' and fk.frame ~= nil and fk.frame.visible then
		frame = fk.frame
	elseif watching and focus == 'window' and fk.cursor ~= nil and fk.cursor.visible then
		frame = fk.cursor
	end
	if g ~= nil then
		drawEdgeBox(frame, g, true)
		drawEdgeBox(w.bg, g, false)
	else
		drawBox(frame, x, y)
		drawBox(w.bg, x, y)
	end
	local cur = L.state and L.state.current
	local p1, p2 = '', ''
	if cur ~= nil then
		p1 = lobby.f_pairName(cur, 1)
		p2 = lobby.f_pairName(cur, 2)
	end
	local texts = w.text and w.text.text or {}
	drawText(w.text, fmt(texts[watching and 'loading' or 'waiting'], p1, p2), x, y)
end

-- How the watched stream arrives (room.watch.transport.text.p2p or
-- .server), next to the window.
local function drawWatchTransport(rs)
	local tr = rs.watch.transport
	local w, x, y = watchAt(rs, 'transport')
	if x == nil or tr == nil or tr == '' or w.transport == nil then
		return
	end
	local texts = w.transport.text or {}
	drawText(w.transport, texts[tr] or '', x, y)
end

-- Over the playing window: the hint (room.watch.focus.hint) while the
-- cursor is on it or it is selected, else the tip (room.watch.focus.tip)
-- while it can be selected from the menu bar. Returns true when the hint
-- was drawn (the transport text gives way to it).
local function drawWatchFocus(rs)
	local w, x, y = watchAt(rs, 'focus')
	local fk = w.focus
	if fk == nil or x == nil then
		return false
	end
	local focused, available, state = watchFocusState()
	local texts = fk.hint and fk.hint.text or {}
	local text = nil
	if rs.focus == 'control' and focused then
		text = texts[state] or ''
		if text == '' then
			text = texts.focused
		end
	elseif rs.focus == 'window' and available then
		text = texts.cursor
	end
	if text == nil then
		if rs.focus == 'menu' and available and fk.tip ~= nil then
			drawText(fk.tip, fk.tip.text, x, y)
		end
		return false
	end
	drawBox(fk.bar, x, y)
	drawText(fk.hint, text, x, y)
	return true
end

-- Over the window, once its match ended while it was selected: the notice
-- (room.watch.focus.hint.text.ended) until a button is pressed.
local function drawWatchEnded(rs)
	local w, x, y = watchAt(rs, 'focus')
	local fk = w.focus
	if rs.focus ~= 'ended' or fk == nil or x == nil then
		return false
	end
	local text = fk.hint and fk.hint.text and fk.hint.text.ended or ''
	if text == '' then
		return false
	end
	drawBox(fk.bar, x, y)
	drawText(fk.hint, text, x, y)
	return true
end

-- Draws the room. opts.watching: the match plays in the window. opts.layer:
-- 'bg' draws what lies behind the window (game.border_bg), 'fg' the rest
-- (game.border), nil both. The bordered layout has no [LobbyBgDef]
-- background: the border picture is the room's background, and shows in
-- the game rect (room.bordered.idle over it) while no match plays there.
function lobby.roomDraw(rs, opts)
	opts = opts or {}
	local R, B = roomLayout(rs)
	local layout = nil
	if opts.watching or rs.watch.seq ~= nil then
		layout = {watching = opts.watching == true}
	end
	if opts.layer ~= 'fg' then
		if B == nil then
			drawBackground()
		elseif layout == nil or not layout.watching then
			drawElement(R.idle, B.game.cx, B.game.cy)
		end
		if layout ~= nil then
			drawWatchWindow(rs, layout.watching, rs.focus)
		end
	end
	if opts.layer ~= 'bg' then
		local shown = rs.m
		if rs.focus == 'playermenu' then
			shown = rs.pm
		end
		local cursor = nil
		if rs.focus == 'players' or rs.focus == 'playermenu' then
			cursor = rs.cursorIndex
		end
		drawRoom(rs, shown, rs.focus, cursor, rs.entry, layout)
		if drawWatchEnded(rs) then
			-- (The match it was for ended.)
		elseif layout ~= nil and layout.watching and not drawWatchFocus(rs) then
			drawWatchTransport(rs)
		end
		if B == nil then
			drawForeground()
		end
	end
end

-- Loading while a match plays in the room's window goes through the engine
-- (whose loading runs the room's hooks) instead of the select screen's own
-- full-screen loop, which Config.VsScreenLoading picks. The Lua side reads
-- the option as off for the watch; the option itself (and config.ini) is
-- never changed.
local engineLoading = false
local loadingShim = false
function lobby.f_forceEngineLoading(on)
	engineLoading = on == true
	if engineLoading and not loadingShim and gameOption ~= nil then
		loadingShim = true
		local orig = gameOption
		gameOption = function(name, ...)
			if engineLoading and name == 'Config.VsScreenLoading' then
				return false
			end
			return orig(name, ...)
		end
	end
end

-- Runs fn(...) with Lua screens drawing on the presentation surface mode
-- ('game' or 'canvas', setPresentationSurface), and puts back the surface
-- that was set before it, also when fn raises an error (which is raised
-- again afterwards). With a border the room draws on the whole canvas;
-- what it opens from there (character select and the player's own match,
-- lobby settings, messages, full-screen watching) runs in 'game', inside
-- the border. On an engine without the call it just runs fn.
local function packResults(...)
	return {n = select('#', ...), ...}
end
function lobby.f_withSurface(mode, fn, ...)
	if setPresentationSurface == nil or presentationSurface == nil then
		return fn(...)
	end
	local prev = presentationSurface()
	if prev == mode then
		return fn(...)
	end
	setPresentationSurface(mode)
	local res = packResults(pcall(fn, ...))
	setPresentationSurface(prev)
	if not res[1] then
		error(res[2], 0)
	end
	return unpack(res, 2, res.n)
end

-- Watches the pairing seq in the room's window, whose stream is ready
-- (lobby.roomTick checked). Returns when the match, or watching, ends.
local function watchInRoom(rs, seq)
	local w = rs.watch
	w.ready = false
	local cur = L.state and L.state.current
	local stream = streamOf(seq)
	if cur == nil or cur.seq ~= seq or stream == nil or not stream.ready then
		-- Gone or not ready after all: the next tick looks again.
		w.seq = nil
		return
	end
	-- One go per match: when it ends, fails or is stopped, WATCH AUTO does
	-- not start it again.
	w.done[seq] = true
	w.manual = nil
	local selection = stream.match_info.selection
	-- The stream header comes from the playing member: roster numbers only
	-- (start.f_validSelection; launchFight checks the palettes once the
	-- players' settings apply), and a stage file name (lobby.f_watchStageRef).
	if not start.f_validSelection(selection, true) or type(stream.stage) ~= 'string' or stream.stage == '' then
		addChat({kind = 'error', text = message('watchfailed', 'This match cannot be watched.')})
		w.seq = nil
		lobby.f_stopWatchLink(w)
		return
	end
	-- As lobby.f_watchMatch: the players' settings from the stream header,
	-- then the lobby's rules on top.
	local ok, started = pcall(nakama.startSpectatorReplay, {wait = false})
	if not ok or started ~= true then
		exitReplay()
		print('Lobby watch: ' .. tostring(started))
		local key = 'watchfailed'
		if not ok and tostring(started):find('mismatch', 1, true) then
			key = 'watchcontent'
		end
		addChat({kind = 'error', text = message(key, 'This match cannot be watched.')})
		w.seq = nil
		lobby.f_stopWatchLink(w)
		return
	end
	local winner = nil
	local stageRef = nil
	local game = start.f_game
	-- Undoes everything from here on, also when the setup below fails
	-- halfway.
	local function cleanup()
		start.f_game = game
		lobby.f_forceEngineLoading(false)
		pcall(clearWatchWindow)
		-- (hook.stop raises for a list nothing was ever added to: the
		-- setup can fail before the hooks are added.)
		pcall(hook.stop, 'game.watch_tick', 'lobbywatch')
		pcall(hook.stop, 'game.border_bg', 'lobbywatch')
		pcall(hook.stop, 'game.border', 'lobbywatch')
		rs.watching = false
		if rs.focus == 'control' then
			-- (clearWatchWindow let the window go.)
			watchEnded(rs)
		elseif rs.focus == 'window' then
			rs.focus = 'menu'
		end
		w.seq = nil
		w.transport = nil
		rs.signature = nil
		lobby.f_stopWatchLink(w)
		online.f_clearMatchNames()
		exitReplay()
		setMatchNo(-1)
		main.f_default()
		pcall(nakama.lobbySend, 'watching', {watching = false})
		esc(false)
		-- The room stayed on screen: no fade, and keys typed into the chat
		-- meanwhile are kept. The fight's music gives way to the room's.
		playMusic(true)
	end
	local okSetup, errSetup = pcall(function()
		pcall(nakama.lobbySend, 'watching', {watching = true})
		-- Normally already open since the wait began (updateWatch).
		lobby.f_startWatchLink(w, seq, cur.player1)
		local names = stream.match_info.names
		online.f_clearMatchNames()
		if type(names) == 'table' then
			pcall(nakama.setMatchNames, tostring(names[1] or ''), tostring(names[2] or ''))
		end
		lobby.f_setupMatch(copy(L.state and L.state.settings or {}))
		start.f_selectReset(true)
		stageRef = lobby.f_watchStageRef(stream.stage)
		if stageRef == nil then
			error('stage not found: ' .. tostring(stream.stage))
		end
		main.t_availableChars = main.f_tableCopy(start.f_getOrderChars())
		start.t_roster = {}
		-- Replay inputs are read per side: controller 1 is player 1.
		resetRemapInput()
		main.f_saveBaseRemapInput()
		start.f_game = function(common)
			winner = game(common)
			return winner
		end
		lobby.f_forceEngineLoading(true)
		local R, B = roomLayout(rs)
		if B ~= nil then
			-- The game rect itself, at the size a fight has, with the
			-- border picture around it; the room stays in the strips.
			setWatchWindowGame(tonumber(R.watch and R.watch.volume) or 50)
		else
			local x, y, width, height = lobby.f_toMotifRect(watchWindow())
			setWatchWindow(x, y, width, height, tonumber(R.watch.volume) or 50)
		end
		rs.watching = true
		w.seq = seq
		w.transport = stream.transport
		rs.signature = nil
		-- The hooks run inside the engine's frame: an error must not leave
		-- the player stuck in a room that no longer answers.
		local reported = {}
		local function guarded(what, fn, ...)
			local okRun, errRun = pcall(fn, ...)
			if not okRun then
				if not reported[what] then
					reported[what] = true
					print('Lobby watch ' .. what .. ': ' .. tostring(errRun))
				end
				if what == 'tick' then
					stopWatching()
				end
			end
		end
		hook.add('game.watch_tick', 'lobbywatch', function()
			guarded('tick', lobby.roomTick, rs, {watching = true})
		end)
		hook.add('game.border_bg', 'lobbywatch', function()
			guarded('draw', lobby.roomDraw, rs, {watching = true, layer = 'bg'})
		end)
		hook.add('game.border', 'lobbywatch', function()
			guarded('draw', lobby.roomDraw, rs, {watching = true, layer = 'fg'})
		end)
	end)
	if not okSetup then
		print('Lobby watch: ' .. tostring(errSetup))
		cleanup()
		addChat({kind = 'error', text = message('watchfailed', 'This match cannot be watched.')})
		return
	end
	local okFight, err = pcall(launchFight, {
		p1char = selection.p1,
		p2char = selection.p2,
		p1teammode = selection.p1teammode,
		p2teammode = selection.p2teammode,
		p1numchars = #selection.p1,
		p2numchars = #selection.p2,
		stage = stream.stage,
		stageNo = stageRef,
		forceStage = true,
		vsscreen = false,
		p1orderselect = false,
		p2orderselect = false,
		continue = false,
		quickcontinue = true,
		victoryscreen = false,
		winscreen = false,
	})
	if not okFight then
		print('Lobby watch: ' .. tostring(err))
	end
	print('Lobby watch: match ' .. tostring(seq) .. ' winner ' .. tostring(winner))
	cleanup()
end

-- Runs what lobby.roomTick left in rs.request. Returns true and the room's
-- result when the player leaves the room.
local function runRoomRequest(rs, req)
	local r = roomLayout(rs)
	if req.kind == 'closed' or req.kind == 'leave' or req.kind == 'play' then
		-- No longer waiting to watch: leaving, or this player's own match.
		lobby.f_stopWatchLink(rs.watch)
	end
	if req.kind == 'closed' then
		-- Messages, lobby settings and full-screen watching draw inside the
		-- border, also when the room has the whole canvas (lobby.f_room).
		local text = nil
		if req.reason == 'kicked' then
			text = r.status.text ~= nil and r.status.text.kicked or 'You were removed from the lobby.'
		elseif req.reason == 'service' then
			text = online.f_reasonText('service')
		else
			text = r.status.text ~= nil and r.status.text.closed or 'The lobby has closed.'
		end
		lobby.f_withSurface('game', warn, text)
		return true, req.reason
	elseif req.kind == 'leave' then
		return true, nil
	elseif req.kind == 'play' then
		-- Still pending: the watch that ended first took a moment.
		if myPairingPending() then
			rs.entry = nil
			rs.focus = 'menu'
			lobby.f_playMatch()
			rs.guard = lobby.afterMatchGuardFrames
		end
	elseif req.kind == 'settings' then
		if isHost() and L.state ~= nil and roomClosed() == nil then
			local new = lobby.f_withSurface('game', lobby.f_settings, 'edit', L.state.settings, function()
				lobby.f_poll()
				lobby.f_tickPing()
				return roomClosed() ~= nil or myPairingPending()
			end)
			if new ~= nil and roomClosed() == nil then
				new.rules = lobby.f_hostRules()
				pcall(nakama.lobbySend, 'settings', {settings = new})
			end
		end
		rs.guard = lobby.inputGuardFrames
	elseif req.kind == 'chart' then
		if L.state ~= nil and roomClosed() == nil then
			lobby.f_chart(function()
				lobby.f_poll()
				lobby.f_tickPing()
				return roomClosed() ~= nil or myPairingPending()
			end)
		end
		rs.guard = lobby.inputGuardFrames
	elseif req.kind == 'watch' then
		-- f_watchMatch starts the link to the same host again, which keeps
		-- the open one (startWatchLink), and closes it when it is done.
		rs.watch.link = nil
		lobby.f_withSurface('game', lobby.f_watchMatch)
		rs.guard = lobby.afterMatchGuardFrames
	elseif req.kind == 'window' then
		watchInRoom(rs, req.seq)
	end
	rs.signature = nil
	return false
end

-- The lobby room. Returns when the player leaves or the lobby ends: nil,
-- or the roomClosed() reason ('kicked', 'service', 'gone').
function lobby.f_room()
	local rs = lobby.newRoomState()
	lobby.room = rs
	if rs.B ~= nil or (borderEnabled ~= nil and borderEnabled()) then
		-- With a border the room draws over the whole canvas until it is
		-- left (also through an error); what it opens draws in the game rect
		-- (f_withSurface). The bordered layout uses the strips beside the
		-- game rect. A room that keeps room.* (room.bordered off, strips too
		-- narrow) also stays on the canvas, where its watch window is
		-- placed, so it does not jump from the game rect when a match is
		-- watched.
		return lobby.f_withSurface('canvas', lobby.f_roomLoop, rs)
	end
	return lobby.f_roomLoop(rs)
end

-- The room's loop (lobby.f_room).
function lobby.f_roomLoop(rs)
	bgReset(motif.lobbybgdef.BGDef)
	fadeInInit(info().fadein.FadeData)
	playMusic(false)
	resetKey()
	while true do
		if rs.request == nil then
			lobby.roomTick(rs)
		end
		local req = rs.request
		if req ~= nil then
			rs.request = nil
			local done, result = runRoomRequest(rs, req)
			if done then
				lobby.f_stopWatchLink(rs.watch)
				lobby.room = nil
				return result
			end
		else
			lobby.roomDraw(rs)
			refresh()
		end
	end
end

-- ---------------------------------------------------------------------------
-- Rankings

-- The rows of an ikemen_leaderboard answer (nakama.getLeaderboard): {rows,
-- mine, label, cursor, tiers, placement}. Each row is {rank, user_id,
-- name, level, wins, title, tier, tier_key, tier_index, self}: level the
-- server's text (level_text), title '' when the player holds none (or
-- when it only repeats the tier: show_tier_as_title, for older games),
-- tier '' in a game without tiers (the placement text for a placing
-- player), self true for the player's own row. mine is the player's own
-- row (whichever page), or nil; it also has next_tier,
-- next_tier_level_text and tier_progress when the server sent them.
-- tiers is true in a game with tiers; placement {label, played, needed}
-- while the player is placing.
function lobby.f_rankingRows(payload, me)
	local out = {rows = {}, mine = nil, label = '', cursor = '', tiers = false, placement = nil}
	if type(payload) ~= 'table' then
		return out
	end
	out.label = tostring(payload.label or '')
	out.cursor = tostring(payload.cursor or '')
	out.tiers = payload.tiers == true
	local function placementOf(p)
		if type(p) == 'table' and tonumber(p.needed) ~= nil then
			return {label = tostring(p.label or ''), played = tonumber(p.played) or 0, needed = tonumber(p.needed) or 0}
		end
		return nil
	end
	out.placement = placementOf(payload.placement)
	local function row(r)
		if type(r) ~= 'table' then
			return nil
		end
		local x = {
			rank = tonumber(r.rank) or 0,
			user_id = tostring(r.user_id or ''),
			name = tostring(r.name or ''),
			level = tostring(r.level_text or r.level or ''),
			wins = tonumber(r.wins) or 0,
			title = type(r.title) == 'string' and r.title or '',
			tier = type(r.tier) == 'string' and r.tier or '',
			tier_key = type(r.tier_key) == 'string' and r.tier_key or '',
			tier_index = tonumber(r.tier_index) or 0,
			self = me ~= nil and me ~= '' and r.user_id == me,
		}
		local p = placementOf(r.placement)
		if x.tier == '' and p ~= nil then
			x.tier = string.format('%s %d/%d', p.label, p.played, p.needed)
		end
		if x.title ~= '' and x.title == x.tier then
			x.title = ''
		end
		if type(r.next_tier) == 'string' and r.next_tier ~= '' then
			x.next_tier = r.next_tier
			x.next_tier_level_text = tostring(r.next_tier_level_text or '')
			x.tier_progress = tonumber(r.tier_progress)
		end
		return x
	end
	for _, r in ipairs(type(payload.records) == 'table' and payload.records or {}) do
		local x = row(r)
		if x ~= nil then
			table.insert(out.rows, x)
		end
	end
	out.mine = row(payload.mine)
	if out.mine ~= nil then
		out.mine.self = true
	end
	return out
end

-- The lines of the HOW RANKING WORKS panel from an ikemen_ranking_info
-- answer (nakama.getRankingInfo): each {kind, args}, kind the element of
-- rankings.info that draws it (system, conservative, points, bonus,
-- repeat, placement, tiersheader, floor, tier, apex, kept, titlesheader,
-- titleitem) and args its values. A game ranked by ladder points has the
-- points line (and the bonus line when an upset win adds points) in place
-- of the system line, which comes for Glicko-2 or a game ranked by the
-- conservative score; the repeat line comes when repeat opponents count
-- less, the kept line after the tiers when a tier reached is kept. Empty
-- for a classic game with neither placement, tiers nor titles.
function lobby.f_rankingInfoLines(payload)
	local lines = {}
	if type(payload) ~= 'table' then
		return lines
	end
	local rankBy = payload.rank_by or 'rating'
	local pts = payload.points
	if rankBy == 'points' and type(pts) == 'table' then
		table.insert(lines, {kind = 'points', args = {tonumber(pts.win) or 0, tonumber(pts.loss) or 0}})
		local bonus = tonumber(pts.upset_bonus_max) or 0
		if bonus > 0 and (tonumber(pts.upset_bonus_per_100) or 0) > 0 then
			table.insert(lines, {kind = 'bonus', args = {bonus}})
		end
	elseif (payload.system ~= nil and payload.system ~= 'elo') or rankBy ~= 'rating' then
		table.insert(lines, {kind = 'system', args = {tostring(payload.system_name or payload.system or '')}})
		if rankBy == 'conservative' then
			table.insert(lines, {kind = 'conservative', args = {}})
		end
	end
	local rp = payload['repeat']
	if type(rp) == 'table' and (tonumber(rp.free_sets) or 0) > 0 then
		table.insert(lines, {kind = 'repeat', args = {tonumber(rp.free_sets), tostring(rp.window_hours or '')}})
	end
	local p = payload.placement
	if type(p) == 'table' and (tonumber(p.sets) or 0) > 0 then
		table.insert(lines, {kind = 'placement', args = {tostring(p.label or ''), tonumber(p.sets)}})
	end
	local tiers = type(payload.tiers) == 'table' and payload.tiers or {}
	if #tiers > 0 then
		table.insert(lines, {kind = 'tiersheader', args = {}})
		for _, t in ipairs(tiers) do
			if type(t) == 'table' then
				local name = tostring(t.name or '')
				if t.min_level_text == nil then
					table.insert(lines, {kind = 'floor', args = {name}})
				elseif tonumber(t.top) ~= nil then
					table.insert(lines, {kind = 'apex', args = {name, tostring(t.min_level_text), tonumber(t.top)}})
				else
					table.insert(lines, {kind = 'tier', args = {name, tostring(t.min_level_text)}})
				end
			end
		end
		if payload.tier_floor == true then
			table.insert(lines, {kind = 'kept', args = {}})
		end
	end
	local titles = type(payload.titles) == 'table' and payload.titles or {}
	if #titles > 0 then
		table.insert(lines, {kind = 'titlesheader', args = {}})
		for _, t in ipairs(titles) do
			if type(t) == 'table' then
				table.insert(lines, {kind = 'titleitem', args = {tostring(t.name or ''), tostring(t.text or '')}})
			end
		end
	end
	return lines
end

-- Draws one leaderboard row's columns (rankings.list) at (x, y).
local function drawRankingRow(li, r, x, y)
	drawText(li.rank, fmt(li.rank.text, r.rank), x, y)
	drawText(li.name, fmt(li.name.text, r.name), x, y)
	if r.title ~= '' then
		drawText(li.title, fmt(li.title.text, r.title), x, y)
	end
	drawText(li.level, fmt(li.level.text, r.level), x, y)
	drawText(li.wins, fmt(li.wins.text, r.wins), x, y)
	if r.tier ~= nil and r.tier ~= '' and li.tier ~= nil then
		local icon = li.tier.icon ~= nil and r.tier_key ~= '' and li.tier.icon[r.tier_key] or nil
		if icon ~= nil and icon.AnimData ~= nil then
			main.f_animPosDraw(icon.AnimData, x, y)
		end
		drawText(li.tier, fmt(li.tier.text, r.tier), x, y)
	end
end

-- Draws the HOW RANKING WORKS panel: lines (lobby.f_rankingInfoLines)
-- from the first one, top. With no lines but the unofficial one, the
-- panel shows the empty text too.
local function drawRankingInfo(ri, lines, top)
	local ii = ri.info
	if ii == nil then
		return
	end
	-- The unofficial line's text is the screen's (rankings.unofficial),
	-- unless the panel's own font sets one.
	local unofficial = ii.unofficial
	if unofficial ~= nil and (unofficial.text == nil or unofficial.text == '') and ri.unofficial ~= nil then
		unofficial = setmetatable({text = ri.unofficial.text}, {__index = ii.unofficial})
	end
	drawPanels(ii.panel)
	drawText(ii.title, ii.title.text)
	if #lines == 0 then
		drawText(ii.empty, ii.empty.text)
		return
	end
	local els = {
		system = ii.system, conservative = ii.conservative, points = ii.points, bonus = ii.bonus, ['repeat'] = ii['repeat'], placement = ii.placement,
		tiersheader = ii.tiers and ii.tiers.header, floor = ii.floor, tier = ii.tier, apex = ii.apex, kept = ii.kept,
		titlesheader = ii.titles and ii.titles.header, titleitem = ii.titleitem,
		unofficial = unofficial,
	}
	local n = math.max(1, ii.visibleitems or 16)
	-- Long lines are cut as far from the right edge as they start from
	-- the left.
	local lc = info().localcoord or {320, 240}
	local w, hgt = (lc[1] ~= nil and lc[1] > 0) and lc[1] or 320, (lc[2] ~= nil and lc[2] > 0) and lc[2] or 240
	local window = {math.max(0, ii.pos[1] - 8), 0, w - math.max(0, ii.pos[1] - 8), hgt}
	for i = top, math.min(#lines, top + n - 1) do
		local line = lines[i]
		local el = els[line.kind]
		if el ~= nil then
			local x = ii.pos[1] + (i - top) * ii.spacing[1]
			local y = ii.pos[2] + (i - top) * ii.spacing[2]
			drawText(el, fmt(el.text, unpack(line.args)), x, y, window)
		end
	end
	for _, line in ipairs(lines) do
		if line.kind ~= 'unofficial' then
			return
		end
	end
	drawText(ii.empty, ii.empty.text)
end

-- On a server the player added (view.unofficial: its name), the line that
-- its ranking is that server's own, not the game's.
local function drawRankingUnofficial(ri, view)
	if view ~= nil and view.unofficial ~= nil and ri.unofficial ~= nil then
		drawText(ri.unofficial, fmt(ri.unofficial.text, view.unofficial))
	end
end

-- The HOW RANKING WORKS lines (lobby.f_rankingInfoLines) of a server the
-- player added (name, nil on the game's own servers): they start with
-- the unofficial line.
function lobby.f_rankingInfoForServer(lines, name)
	if name ~= nil then
		table.insert(lines, 1, {kind = 'unofficial', args = {name}})
	end
	return lines
end

local function drawRankings(data, page, more, loaded, view)
	local ri = info().rankings
	local li = ri.list
	drawPanels(ri.panel)
	drawText(ri.title, ri.title.text)
	drawText(ri.page, fmt(ri.page.text, page))
	drawText(ri.hint, ri.hint.text)
	drawRankingUnofficial(ri, view)
	if view ~= nil and view.lines ~= nil and ri.info ~= nil then
		drawText(ri.info.hint, ri.info.hint.text)
	end
	local x0, y0 = li.pos[1], li.pos[2]
	drawBox(li.box, x0, y0)
	local h = li.header
	drawText(h.rank, h.rank.text, x0, y0)
	drawText(h.name, h.name.text, x0, y0)
	local label = data.label ~= '' and data.label or 'LEVEL'
	if data.tiers and h.tier ~= nil and h.tier.text ~= nil and h.tier.text ~= '' then
		drawText(h.tier, fmt(h.tier.text, label), x0, y0)
	else
		drawText(h.level, fmt(h.level.text, label), x0, y0)
	end
	drawText(h.wins, h.wins.text, x0, y0)
	drawText(h.title, h.title.text, x0, y0)
	if loaded and #data.rows == 0 then
		drawText(li.empty, li.empty.text, x0, y0)
	end
	for i, r in ipairs(data.rows) do
		local x = x0 + (i - 1) * li.spacing[1]
		local y = y0 + (i - 1) * li.spacing[2]
		drawElement(r.self and li.self or li.row, x, y, '')
		drawRankingRow(li, r, x, y)
	end
	if page > 1 then
		main.f_animPosDraw(li.arrow.up.AnimData)
	end
	if more then
		main.f_animPosDraw(li.arrow.down.AnimData)
	end
	local m = ri.mine
	local mx, my = m.pos[1], m.pos[2]
	if loaded then
		drawElement(m.bg, mx, my, '')
		drawText(m.header, m.header.text, mx, my)
		if data.mine ~= nil then
			drawRankingRow(li, data.mine, mx, my)
			-- The next tier and the way there: screen coordinates, like
			-- the title and the page.
			if data.mine.next_tier ~= nil then
				drawText(m.next, fmt(m.next.text, data.mine.next_tier, data.mine.next_tier_level_text))
				if data.mine.tier_progress ~= nil then
					drawText(m.progress, fmt(m.progress.text, data.mine.tier_progress))
				end
			end
		elseif data.placement ~= nil and m.placement ~= nil and m.placement.text ~= nil and m.placement.text ~= '' then
			drawText(m.placement, fmt(m.placement.text, data.placement.label, data.placement.played, data.placement.needed), mx, my)
		else
			drawText(m.empty, m.empty.text, mx, my)
		end
	end
	if view ~= nil and view.open and view.lines ~= nil then
		drawRankingInfo(ri, view.lines, view.top)
	end
end

-- The RANKINGS screen: the game's ranked leaderboard, a page at a time
-- (rankings.list.visibleitems players), and the player's own row. Returns
-- when the player backs out.
function lobby.f_rankings()
	local ri = info().rankings
	local li = ri.list
	local limit = math.max(1, math.min(100, li.visibleitems or 10))
	local browserMenu = info().browser.menu
	local nextKeys = (li.next.key ~= nil and #li.next.key > 0) and li.next.key or info().browser.list.next.key
	local previousKeys = (li.previous.key ~= nil and #li.previous.key > 0) and li.previous.key or info().browser.list.previous.key
	-- cursors[n]: the cursor of page n ('' for the first).
	local cursors = {''}
	local page = 1
	local data = lobby.f_rankingRows(nil)
	local loaded = false
	-- The HOW RANKING WORKS panel: lines once the server answered (nil
	-- until then, and on a server without ikemen_ranking_info), open while
	-- shown, top its first line shown.
	-- unofficial: the name of the server when the player added it (its
	-- ranking is its own), read once connected.
	local view = {lines = nil, open = false, top = 1, asked = false, unofficial = nil}
	local infoKeys = ri.info ~= nil and ri.info.key or nil
	local function askInfo()
		if view.asked or nakama.getRankingInfo == nil then
			return
		end
		view.asked = true
		L.rankingInfoReply = nil
		pcall(nakama.getRankingInfo)
	end
	local function takeInfo()
		local reply = L.rankingInfoReply
		if view.lines == nil and reply ~= nil then
			L.rankingInfoReply = nil
			if reply.error == nil and type(reply.payload) == 'table' then
				view.lines = lobby.f_rankingInfoForServer(lobby.f_rankingInfoLines(reply.payload), view.unofficial)
				print(string.format('Rankings info: %d lines', #view.lines))
			else
				print('Rankings info: ' .. tostring(reply.error))
			end
		end
	end
	-- Asks for page n; returns whether the connection is still there and
	-- whether the page came.
	local function load(n)
		L.rankingsReply = nil
		nakama.clearError()
		local sent = false
		local r = waitFor('rankings', nil, lobby.requestFrames, function()
			if not sent then
				sent = true
				if not pcall(nakama.getLeaderboard, limit, cursors[n]) then
					return false
				end
			end
			if L.rankingsReply ~= nil then
				return L.rankingsReply.error == nil
			end
			if not status().connected then
				return false
			end
		end, function()
			drawRankings(data, page, false, loaded, view)
		end)
		if r == true then
			page = n
			-- The account id is read here, once the game has signed in:
			-- RANKINGS can be the run's first online screen, and before
			-- signing in there is no id to mark the player's own row by.
			local me = nakama.userId ~= nil and nakama.userId() or ''
			data = lobby.f_rankingRows(L.rankingsReply.payload, me)
			loaded = true
			cursors[n + 1] = data.cursor ~= '' and data.cursor or nil
			print(string.format('Rankings page %d: %d players%s', n, #data.rows,
				data.mine ~= nil and string.format(', mine #%d', data.mine.rank) or ''))
		elseif r ~= 'cancel' then
			warn(L.rankingsReply and L.rankingsReply.error or lastError(online.text.service))
		end
		return status().connected, r == true
	end
	if not online.f_ensureConnected(true, function(key)
		drawBackground()
		drawStatus('connecting')
		drawForeground()
		refresh()
	end) then
		warn(online.f_reasonText('service'))
		return
	end
	if online.f_unofficialServer ~= nil then
		local s = online.f_unofficialServer()
		view.unofficial = s ~= nil and s.name or nil
	end
	bgReset(motif.lobbybgdef.BGDef)
	fadeInInit(info().fadein.FadeData)
	playMusic(false)
	local connected, came = load(1)
	if not connected or not came then
		return
	end
	askInfo()
	local guard = lobby.inputGuardFrames
	local closing = false
	local infoRows = math.max(1, (ri.info ~= nil and ri.info.visibleitems) or 16)
	while true do
		takeInfo()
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
		elseif view.open and (cancelPressed(browserMenu) or pressed(browserMenu.done.key) or pressed(infoKeys)) then
			-- Back from the panel to the list.
			snd(info().cancel.snd)
			view.open = false
			guard = lobby.inputGuardFrames
		elseif view.open and pressed(nextKeys) then
			if view.top + infoRows <= #view.lines then
				snd(info().cursor.move.snd)
				view.top = view.top + infoRows
				guard = lobby.inputGuardFrames
			end
		elseif view.open and pressed(previousKeys) then
			if view.top > 1 then
				snd(info().cursor.move.snd)
				view.top = math.max(1, view.top - infoRows)
				guard = lobby.inputGuardFrames
			end
		elseif view.lines ~= nil and infoKeys ~= nil and #infoKeys > 0 and pressed(infoKeys) then
			snd(info().cursor.done.snd)
			view.open = true
			view.top = 1
			guard = lobby.inputGuardFrames
		elseif cancelPressed(browserMenu) or pressed(browserMenu.done.key) then
			snd(info().cancel.snd)
			fadeOutInit(info().fadeout.FadeData)
			closing = true
		elseif pressed(nextKeys) then
			if cursors[page + 1] ~= nil then
				snd(info().cursor.move.snd)
				if not load(page + 1) then
					break
				end
				guard = lobby.inputGuardFrames
			end
		elseif pressed(previousKeys) then
			if page > 1 then
				snd(info().cursor.move.snd)
				if not load(page - 1) then
					break
				end
				guard = lobby.inputGuardFrames
			end
		end
		drawBackground()
		drawRankings(data, page, cursors[page + 1] ~= nil, loaded, view)
		drawForeground()
		refresh()
	end
end

-- main.t_itemname.onlinerankings: returns the function the title menu runs
-- after its fade out.
function lobby.f_rankingsMenu(t, item)
	if nakama == nil or nakama.getLeaderboard == nil then
		return nil
	end
	hook.run('main.t_itemname', t, item)
	-- The server picker, when the screenpack has it: back stays in the menu.
	if online.f_pickServer ~= nil and not online.f_pickServer('rankings', t[item].itemname) then
		return nil
	end
	return function()
		main.f_waitForPreloads(true)
		lobby.f_rankings()
		esc(false)
		resetKey()
		bgReset(motif[main.background].BGDef)
		fadeInInit(motif[main.group].fadein.FadeData)
		playBgm({source = 'motif.title', interrupt = true})
	end
end

-- ---------------------------------------------------------------------------
-- Title menu item

-- main.t_itemname.onlinelobby: returns the function the title menu runs
-- after its fade out.
function lobby.f_menu(t, item)
	if nakama == nil then
		return nil
	end
	hook.run('main.t_itemname', t, item)
	-- The server picker, when the screenpack has it: back stays in the menu.
	if online.f_pickServer ~= nil and not online.f_pickServer('lobby', t[item].itemname) then
		return nil
	end
	return function()
		main.f_waitForPreloads(true)
		lobby.f_browser()
		esc(false)
		resetKey()
		bgReset(motif[main.background].BGDef)
		fadeInInit(motif[main.group].fadein.FadeData)
		playBgm({source = 'motif.title', interrupt = true})
	end
end

-- The lobby's menu helpers, for the server picker (servers.lua): a menu
-- that keeps its cursor on its item when the items change, drawn with
-- main.f_menuCommonDraw over the screen.
lobby.menuHelpers = {
	new = newMenu,
	setItems = setMenuItems,
	select = selectMenuItem,
	move = menuMove,
	draw = menuDraw,
	drawText = drawText,
	drawPanels = drawPanels,
}

-- The room's internals, for the unit tests (src/motif_lobby_test.go).
lobby.internal = {
	drawRankingInfo = drawRankingInfo,
	drawRankingUnofficial = drawRankingUnofficial,
	editText = editText,
	phaseRemaining = phaseRemaining,
	matchElapsed = matchElapsed,
	updateWatch = updateWatch,
	watchInRoom = watchInRoom,
	syncWatchFocus = syncWatchFocus,
	watchFocusTick = watchFocusTick,
	drawWatchEnded = drawWatchEnded,
	watchNoticeKeys = watchNoticeKeys,
	keysWithout = keysWithout,
	watchConfirmKeys = watchConfirmKeys,
	watchControlKeys = watchControlKeys,
	drawWatchFocus = drawWatchFocus,
	roomLayout = roomLayout,
	anchorPos = anchorPos,
	drawEdgeBox = drawEdgeBox,
	drawWatchWindow = drawWatchWindow,
	runRoomRequest = runRoomRequest,
}

-- The screen helpers, for the screens that share [Lobby Info] and
-- [LobbyBgDef] (external/script/tournament.lua): drawing, menus, input and
-- dialogs, as the lobby screens use them.
lobby.ui = {
	-- drawing
	info = info,
	fmt = fmt,
	snd = snd,
	drawText = drawText,
	textWidth = textWidth,
	drawBox = drawBox,
	drawElement = drawElement,
	drawBackground = drawBackground,
	drawPanels = drawPanels,
	drawForeground = drawForeground,
	drawStatus = drawStatus,
	playMusic = playMusic,
	-- menus
	menuItems = menuItems,
	newMenu = newMenu,
	setMenuItems = setMenuItems,
	menuMove = menuMove,
	selectMenuItem = selectMenuItem,
	menuDraw = menuDraw,
	settingsScreen = settingsScreen,
	-- input and dialogs
	pressed = pressed,
	cancelPressed = cancelPressed,
	warn = warn,
	waitFor = waitFor,
	editText = editText,
	wrapText = wrapText,
}

return lobby
