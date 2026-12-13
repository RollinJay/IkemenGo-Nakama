-- Nakama online play: from a matchmaker or lobby pairing into IKEMEN netplay.
--
-- Nakama only passes connection details. Once two players are paired, both
-- clients join the pairing's Nakama match, trade UDP candidates through it and
-- punch a path through their NATs (nakama.startP2P). The netplay session then
-- runs over that path (nakama.enterNetPlay), with rollback netcode whatever
-- the players' Netcode option says (that option is for Host Game / Join
-- Game). From connected() on, the flow is the one Host Game / Join Game
-- use: synchronize(), then the netplay menu.

local online = {}

-- How long each step may take, in frames (60 per second). The connection to
-- the other player tries one way after another for up to 30 seconds (the
-- engine's p2pDefaultTimeout); p2pFrames leaves it room.
online.connectFrames = 60 * 15
online.p2pFrames = 60 * 35
online.sessionFrames = 60 * 15
-- The wait for the automatic choice of a server: longer than the engine's
-- 6 seconds for all the pings.
online.findServerFrames = 420

-- Status and failure texts. A screenpack or module can replace them. In
-- the texts of ranked levels, {name} stands for a value the server sends
-- (nakama/README.md, Levels): the server writes the numbers, with thousands
-- separators. The engine's default font for these screens (f-6x9) draws
-- ASCII only, hence "->" for an arrow.
online.text = {
	connecting = 'Connecting to the online service...',
	-- While the game pings the servers of its server list to pick the
	-- nearest (nakama.serverReady).
	finding_server = 'Finding the nearest server...',
	-- The same wait for a player who stays on their server (it already
	-- has their account): the one-time look for a closer server.
	checking_server = 'Looking for a closer server...',
	searching = 'Searching for an opponent...',
	-- Under searching, in a ranked search: the player's level, and under it
	-- the title they hold (on a server whose levels have titles).
	searching_level = '{label} {level}',
	searching_title = '{title}',
	-- Between them, on a server whose ranking has tiers: the player's
	-- tier, or how far their placement sets are.
	searching_tier = '{tier}',
	searching_placement = '{label} {played}/{needed}',
	-- Under searching, in quick match and ranked searches: whom the search
	-- looks for now (status().search_stage), {region} the player's region.
	-- searching_forced: the server makes every search worldwide.
	-- searching_ruled: the player chose OPEN and the server runs it as MY
	-- REGION FIRST; {line} is the own or nearby line.
	searching_own = 'Players in {region} first',
	searching_near = '{region} and nearby regions',
	searching_world = 'Players worldwide',
	searching_forced = 'Players worldwide (server rule)',
	searching_ruled = '{line} (server rule)',
	found = 'Opponent found. Opening a connection...',
	-- In place of found in a ranked search, when the server sent the
	-- opponent's rank ({tier} may be empty); found_retry is added under it
	-- once the game tries other ways to connect.
	found_ranked = 'Opponent found: {name}\n{label} {level} {tier}',
	found_retry = 'Trying another way to connect...',
	-- Shown instead of found once the direct connection has not worked and
	-- the game also tries IPv6, a port the router opens and the relay
	-- through the server (status().p2p_stage).
	found_other = 'Opponent found. Trying another way to connect...',
	session = 'Starting the netplay session...',
	service = 'Could not reach the online service.',
	match = 'Matchmaking stopped before an opponent was found.',
	p2p = 'Could not open a connection to the other player,\neither directly or through the server.',
	p2p_old = 'The other player\'s game is an older version.\nBoth players need the latest download.',
	session_failed = 'The netplay session with the other player could not start.',
	-- The player's matches have more delay than they could, for a reason on
	-- this player's side (status().slow; the other player is not told).
	slow_hide = 'SLOWER CONNECTION: your IP is hidden. With friends you trust, turn HIDE MY IP off and open or join the room again.',
	slow_router = 'SLOWER CONNECTION: your router or internet provider does not let other players connect to you directly.',
	slow_blocked = 'SLOWER CONNECTION: your network or firewall blocks direct connections to other players.',
	slow_unknown = 'SLOWER CONNECTION: you and the other player could not connect directly.',
	-- The screen after a ranked set: while it waits for the result, then
	-- who won it and the player's level before and after it, or another
	-- final answer about it.
	ranked_reporting = 'The ranked set is over.\nReporting the result...',
	ranked_waiting_other = 'The ranked set is over.\nWaiting for the other player\'s result...',
	ranked_pending = 'The result is still being reported;\nit will show when it arrives.',
	ranked_won = 'You won the ranked set.',
	ranked_lost = 'You lost the ranked set.',
	ranked_level = '{label} {before} -> {after} ({change})',
	-- Under the level: the title the player holds after the set, one they
	-- have just earned, or one they have just lost.
	ranked_title = '{title}',
	ranked_new_title = 'New title: {title}!',
	ranked_lost_title = 'Title lost: {title}',
	ranked_title_earned = 'Title earned: {title}!',
	-- Between the level and the title, on a server whose ranking has
	-- tiers: a placement that ended, a promotion (or the tier's own
	-- announcement), a demotion, or how far the placement sets are.
	ranked_placed = 'Placed in {tier}!',
	ranked_promoted = 'Promoted to {tier}!',
	ranked_demoted = 'Demoted to {tier}',
	ranked_placement = '{label} set {played} of {needed}',
	-- Last, when the lines above left room: a win streak of streakMin or
	-- more, or a set against a repeat opponent that counted less.
	ranked_streak = '{n} wins in a row!',
	ranked_damped = 'Repeat opponent: smaller change',
	ranked_settled = 'The ranked set is settled.',
	ranked_disputed = 'Result disputed: a moderator will decide.',
	ranked_void = 'The ranked set has no result (void).',
	ranked_refused = 'The server refused the result:\n{reason}',
	ranked_expired = 'The result could not be reported.',
	-- A result that came later, on the next screen ({result}: its text).
	ranked_last = 'Last ranked set: {result}',
	-- Test AI for online tests (a game launched with -netplay-ai; the
	-- server runner allows accounts, nakama/README.md): under found, the
	-- other player's test AI level, or that they test as a person; the
	-- refusals ({user_id}: this account's ID, for the server runner).
	test_ai_checking = 'Checking test AI permission...',
	found_test_ai = 'Opponent: TEST AI (level {level})',
	found_tester = 'Opponent: tester',
	test_ai_denied = 'This account may not use test AI on this server.\nAccount ID: {user_id}',
	test_ai_server = 'This server does not offer test AI.',
	test_ai_ranked = 'Test AI is never used in ranked matches.',
	-- Before a ranked search on a server the player added, when the
	-- screenpack has no [Lobby Info] serverpicker.ranked.unofficial.text.
	ranked_unofficial = 'UNOFFICIAL SERVER\nRANKED SETS HERE COUNT ONLY ON THIS SERVER\'S OWN RANKING, NOT ON THE GAME\'S.',
}

-- The shortest win streak the screen after a ranked set mentions.
online.streakMin = 3
-- The most lines of the searching screen, the late result's lines
-- included: as many as before tiers (searching, level, title and a
-- three-line late result).
online.searchLines = 6

-- text with each {name} replaced by values[name] ({name} stays when values
-- has no such value).
function online.f_fill(text, values)
	return (string.gsub(text or '', '{([%w_]+)}', function(name)
		local v = values[name]
		if v == nil then
			return nil
		end
		return tostring(v)
	end))
end

-- True while a Nakama netplay session owns the P2P socket and the match.
-- start.f_leaveOnlineSession leaves both alone until online.f_leave runs.
local sessionActive = false

function online.f_sessionActive()
	return sessionActive
end

local function status()
	if nakama == nil or nakama.status == nil then
		return {connected = false, matchmaking = false, match_id = '', p2p = 'none', netplay = 'none'}
	end
	return nakama.status()
end

-- nakama.status(), or a disconnected status when Nakama is unavailable.
function online.f_status()
	return status()
end

-- The player's rating for a ranked search (the answer of ikemen_get_rating:
-- rating, level, level_text, label), asked for when the player queues.
local searchMode = nil
local searchRating = nil
local ratingRequest = 0

-- Why this player's matches have more delay now, as text; nil when they do
-- not. The reason is kept to be shown again before the next match, since
-- the screen between two players who found each other is short.
local slowSeen = nil
local slowShown = nil

function online.f_slowText()
	local slow = status().slow
	if slow == nil or slow == '' then
		return nil
	end
	slowSeen = slow
	return online.text['slow_' .. slow]
end

-- The text of a status key, with the player's level under "searching" in a
-- ranked search once the server has sent it.
function online.f_statusText(key)
	if key == 'found' then
		local stage = status().p2p_stage
		local retry = stage == 'extras' or stage == 'relay'
		if searchMode == 'ranked' and online.text.found_ranked ~= nil then
			local ranked = online.f_foundText(status().peer_rank, retry)
			if ranked ~= nil then
				return ranked
			end
		end
		if retry and online.text.found_other ~= nil then
			key = 'found_other'
		end
		local text = online.text[key] or tostring(key)
		local line = online.f_testAIFoundLine(status().peer_test_ai)
		if line ~= nil then
			text = text .. '\n' .. line
		end
		return text
	end
	local text = online.text[key] or tostring(key)
	if key == 'session' then
		local slow = online.f_slowText()
		if slow ~= nil then
			text = text .. '\n\n' .. (servers ~= nil and servers.f_wrap ~= nil and servers.f_wrap(slow, servers.messageWidth) or slow)
		end
	end
	if key == 'searching' then
		local stage = online.f_stageText(status())
		if searchMode == 'ranked' then
			local last = online.f_lateResultText ~= nil and online.f_lateResultText() or nil
			return online.f_searchText(text, searchRating, last, stage)
		end
		if stage ~= nil then
			return text .. '\n' .. stage
		end
	end
	return text
end

-- The searching screen's region line from a status (search_stage,
-- search_forced, region_label): nil without a region search, or on a
-- server without region priority.
function online.f_stageText(st)
	local stage = type(st) == 'table' and st.search_stage or ''
	if stage == nil or stage == '' then
		return nil
	end
	local key = 'searching_' .. stage
	if st.search_forced == 'only' and online.text.searching_forced ~= nil then
		key = 'searching_forced'
	end
	local text = online.text[key]
	if text == nil or text == '' then
		return nil
	end
	local region = st.region_label
	if region == nil or region == '' then
		region = st.region or ''
	end
	text = online.f_fill(text, {region = region})
	local ruled = online.text.searching_ruled
	if st.search_forced == 'off' and stage ~= 'world' and ruled ~= nil and ruled ~= '' then
		text = online.f_fill(ruled, {line = text})
	end
	return text
end

-- The searching screen's text: text, then the player's level, the region
-- line (stage, online.f_stageText), the tier (or placement) and title from
-- their rating (the answer of ikemen_get_rating, nil until it came), then
-- last (a late result's text), at most online.searchLines lines: the
-- title, then the tier, give way to last; the region line does not.
function online.f_searchText(text, rating, last, stage)
	local lines = {text}
	local extra = {}
	local rated = type(rating) == 'table' and rating.level_text ~= nil
	if rated then
		table.insert(lines, online.f_fill(online.text.searching_level, {label = rating.label or '', level = rating.level_text}))
	end
	if stage ~= nil and stage ~= '' then
		table.insert(lines, stage)
	end
	if rated then
		local p = rating.placement
		if type(rating.tier) == 'string' and rating.tier ~= '' and online.text.searching_tier ~= nil then
			table.insert(extra, online.f_fill(online.text.searching_tier, {tier = rating.tier}))
		elseif type(p) == 'table' and p.needed ~= nil and online.text.searching_placement ~= nil then
			table.insert(extra, online.f_fill(online.text.searching_placement, {label = p.label or '', played = p.played or 0, needed = p.needed}))
		end
		if type(rating.title) == 'string' and rating.title ~= '' and rating.title ~= rating.tier and online.text.searching_title ~= nil then
			table.insert(extra, online.f_fill(online.text.searching_title, {title = rating.title}))
		end
	end
	local lastLines = 0
	if last ~= nil then
		lastLines = select(2, string.gsub(last, '\n', '')) + 1
	end
	local room = math.max(1, online.searchLines) - #lines - lastLines
	for i = 1, math.min(#extra, math.max(0, room)) do
		table.insert(lines, extra[i])
	end
	if last ~= nil then
		table.insert(lines, last)
	end
	return table.concat(lines, '\n')
end

-- The found screen's text in a ranked search from the opponent's rank (the
-- rank_* properties the server wrote into their ticket: status().peer_rank),
-- or nil when it has none (an older server); retry adds found_retry.
function online.f_foundText(rank, retry)
	if type(rank) ~= 'table' or type(rank.rank_level) ~= 'string' then
		return nil
	end
	local text = online.f_fill(online.text.found_ranked, {
		name = rank.rank_name or '',
		label = rank.rank_label or '',
		level = rank.rank_level,
		tier = rank.rank_tier or '',
	})
	-- No trailing spaces when there is no tier (or no name).
	text = text:gsub(' +\n', '\n'):gsub(' +$', '')
	if retry and online.text.found_retry ~= nil then
		text = text .. '\n' .. online.text.found_retry
	end
	return text
end

-- Test AI (-netplay-ai, src/netplay_testai.go). The level this game was
-- launched with, or nil.
function online.f_testAI()
	if netplayTestAI == nil then
		return nil
	end
	return netplayTestAI()
end

-- The found screen's line about the other player's test AI (the level the
-- server wrote: status().peer_test_ai), or nil.
function online.f_testAIFoundLine(level)
	level = tonumber(level)
	if level == nil then
		return nil
	end
	if level > 0 then
		return online.f_fill(online.text.found_test_ai, {level = level})
	end
	return online.text.found_tester
end

-- The reason keys of the test AI refusals.
local testAIReasons = {test_ai_denied = true, test_ai_server = true, test_ai_ranked = true}

function online.f_isTestAIReason(reason)
	return testAIReasons[reason] == true
end

-- Asks the server for the player's rating and level, for the ranked search
-- screen (the "rating" event brings it).
local function requestRating()
	searchRating = nil
	if nakama == nil or nakama.getRating == nil then
		return
	end
	ratingRequest = ratingRequest + 1
	local request = ratingRequest
	nakama.on('rating', function(_, ev)
		if request ~= ratingRequest then
			return
		end
		if ev.error ~= nil or type(ev.payload) ~= 'table' then
			print('Ranked rating: ' .. tostring(ev.error))
			return
		end
		searchRating = ev.payload
		if searchRating.level_text ~= nil then
			local title = ''
			if type(searchRating.title) == 'string' and searchRating.title ~= '' then
				title = ' (' .. searchRating.title .. ')'
			end
			print('Ranked search: ' .. online.f_fill(online.text.searching_level, {label = searchRating.label or '', level = searchRating.level_text}) .. title)
		end
	end, 'online')
	pcall(nakama.getRating)
end

-- Draws the "connecting" overlay used by Host Game / Join Game when a
-- screenpack is loaded; the command-line path only keeps the window alive.
local function drawStatus(text)
	if motif ~= nil and motif.title_info ~= nil and main.background ~= nil and motif[main.background] ~= nil then
		local bg = motif[main.background]
		clearColor(bg.bgclearcolor[1], bg.bgclearcolor[2], bg.bgclearcolor[3])
		bgDraw(bg.BGDef, 0)
		rectDraw(motif.title_info.connecting.overlay.RectData)
		textImgReset(motif.title_info.connecting.TextSpriteData)
		textImgSetText(motif.title_info.connecting.TextSpriteData, text)
		textImgDraw(motif.title_info.connecting.TextSpriteData)
		bgDraw(bg.BGDef, 1)
	end
	refresh()
end

local function cancelled(interactive)
	if esc() then
		return true
	end
	if interactive and motif ~= nil and getInput(-1, motif.title_info.menu.cancel.key) then
		sndPlay(motif.Snd, motif.title_info.cancel.snd[1], motif.title_info.cancel.snd[2])
		return true
	end
	return false
end

-- Calls step() once per frame until it returns true or false. Returns that
-- value, 'cancel' or 'timeout'. frames == nil waits without a limit. key
-- names the online.text entry shown meanwhile; draw(key), when given, draws
-- the frame instead (the lobby draws its own screens) and must end with
-- refresh(). draw may instead return a reason key to stop waiting; wait
-- then returns that key.
local function wait(key, frames, interactive, step, draw)
	local n = 0
	while frames == nil or n < frames do
		local r = step()
		if r ~= nil then
			return r
		end
		if cancelled(interactive) then
			return 'cancel'
		end
		if draw ~= nil then
			local stop = draw(key)
			if stop ~= nil then
				return stop
			end
		else
			drawStatus(online.f_statusText(key))
		end
		n = n + 1
	end
	return 'timeout'
end

-- This account's ID as the server's test AI answer named it.
online.testAIUser = nil

-- Before a game with -netplay-ai searches or joins a lobby: asks the server
-- whether this account may use test AI (ikemen_test_ai). Returns nil when
-- it may, or a reason key: test_ai_ranked (mode 'ranked'), test_ai_server
-- (the server does not offer it, or its modules predate it), test_ai_denied
-- (this account is not on the server's list), or 'cancel'. draw: as wait's.
function online.f_checkTestAI(mode, interactive, draw)
	local level = online.f_testAI()
	if level == nil then
		return nil
	end
	if mode == 'ranked' then
		return 'test_ai_ranked'
	end
	if nakama == nil or nakama.checkTestAI == nil then
		return 'test_ai_server'
	end
	local answer = nil
	nakama.on('test_ai', function(_, ev)
		answer = ev
	end, 'online_test_ai')
	if not pcall(nakama.checkTestAI) then
		return 'test_ai_server'
	end
	local r = wait('test_ai_checking', online.connectFrames, interactive, function()
		if answer ~= nil then
			return true
		end
		if not status().connected then
			return false
		end
	end, draw)
	if r == 'cancel' then
		return 'cancel'
	end
	if r ~= true or answer.error ~= nil or type(answer.payload) ~= 'table' or answer.payload.enabled ~= true then
		print('Test AI: the server does not offer it' .. (answer ~= nil and answer.error ~= nil and (' (' .. tostring(answer.error) .. ')') or ''))
		return 'test_ai_server'
	end
	online.testAIUser = answer.payload.user_id
	if answer.payload.allowed ~= true then
		-- The account ID is on the refusal screen only: logs get pasted
		-- into public bug reports.
		print('Test AI: this account is not on this server\'s list (its ID is on the refusal screen)')
		return 'test_ai_denied'
	end
	print('Test AI: allowed for this account, level ' .. tostring(level))
	return nil
end

-- The notices about the server choice already shown this run: the
-- notice_id of nakama.serverList() and the closer server's id.
local shownNotice = 0
local shownBetter = nil

-- Before the first connection of a game with a server list: the one-time
-- question whether the game may contact the listed servers to find the
-- nearest, then the wait while it pings them (nakama.serverReady), then,
-- once each, a notice that the player's server left the list or that a
-- closer one is available. A player who already has an account on their
-- server (sl.sticky: they signed in there, also before the game had a
-- server list) is asked too, but stays there: a yes only looks for a
-- closer server, which the notice names. Returns false when the player
-- cancelled.
function online.f_chooseServer(interactive, draw)
	if nakama.serverList == nil or servers == nil then
		return true
	end
	local sl = nakama.serverList()
	if interactive and sl.auto_allowed == nil and sl.pick_due then
		local background = motif ~= nil and main.background ~= nil and motif[main.background] or nil
		nakama.setAutoAllowed(servers.f_askAuto(sl, background) == true)
	end
	if nakama.serverReady ~= nil and not nakama.serverReady() then
		local key = 'finding_server'
		if sl.sticky and online.text.checking_server ~= nil then
			key = 'checking_server'
		end
		local r = wait(key, online.findServerFrames, interactive, function()
			if nakama.serverReady() then
				return true
			end
		end, draw)
		if r == 'cancel' then
			return false
		end
	end
	if not interactive or motif == nil or main.background == nil or motif[main.background] == nil then
		return true
	end
	sl = nakama.serverList()
	local text = nil
	if sl.notice ~= nil and sl.notice_id ~= shownNotice then
		shownNotice = sl.notice_id
		text = sl.notice
	elseif sl.better ~= nil and sl.better ~= shownBetter then
		shownBetter = sl.better
		text = string.format(servers.text.better, sl.better_name or sl.better)
	elseif slowSeen ~= nil and slowSeen ~= slowShown then
		slowShown = slowSeen
		text = online.text['slow_' .. slowSeen]
	end
	if text ~= nil then
		main.f_warning(servers.f_wrap(text, servers.messageWidth), motif.title_info, motif[main.background])
	end
	return true
end

-- The server the game connects to (nakama.serverList's selected one) when
-- the player added it: the server list's item, else nil (an official
-- server, whose ranking is the game's).
function online.f_unofficialServer(sl)
	if nakama == nil or nakama.serverList == nil then
		return nil
	end
	sl = sl or nakama.serverList()
	for _, s in ipairs(sl.servers or {}) do
		if s.selected then
			if s.official == false then
				return s
			end
			return nil
		end
	end
	return nil
end

-- -menu: whether the path's last item is itemname (main.f_menuPathSelected
-- without using up its answer, which the match settings read later).
local function menuPathAt(itemname)
	local last = main ~= nil and main.menuPathLast or nil
	return last ~= nil and itemname ~= nil and last:lower() == tostring(itemname):lower()
end

-- The server picker popup ([Lobby Info] serverpicker.popup = 1) before an
-- online mode (mode: 'unranked', 'ranked', 'lobby', 'rankings'; itemname:
-- the title menu item). Returns false when the player backed out: the
-- mode does not start. Without the popup, with -nakama-server or at the
-- end of a -menu path it returns true at once.
function online.f_pickServer(mode, itemname)
	if nakama == nil or nakama.serverList == nil or servers == nil or servers.f_popup == nil then
		return true
	end
	local li = motif ~= nil and motif.lobby_info or nil
	if li == nil or li.serverpicker == nil or li.serverpicker.popup ~= true then
		return true
	end
	if menuPathAt(itemname) then
		return true
	end
	if nakama.serverList().flag_server ~= nil then
		return true
	end
	return servers.f_popup() == true
end

-- The ranked notices already accepted this run, by server id.
local rankedNoticeSeen = {}

-- Before a ranked search on a server the player added: a yes/no notice
-- that its ranked sets count on that server's own ranking only, once per
-- server per run (until the player says yes). Returns false when the
-- player said no. On the game's own servers, and when not interactive,
-- nothing is shown.
function online.f_rankedNotice(interactive)
	local s = online.f_unofficialServer()
	if s == nil or rankedNoticeSeen[s.id] or not interactive then
		return true
	end
	local text = online.text.ranked_unofficial
	local li = motif ~= nil and motif.lobby_info or nil
	local sp = li ~= nil and li.serverpicker or nil
	if sp ~= nil and sp.ranked ~= nil and sp.ranked.unofficial ~= nil and (sp.ranked.unofficial.text or '') ~= '' then
		text = sp.ranked.unofficial.text:gsub('\\n', '\n')
	end
	if servers ~= nil and servers.f_wrap ~= nil then
		text = servers.f_wrap(text, servers.messageWidth)
	end
	local yes = main.f_warning(text, motif[main.group], motif[main.background])
	resetKey()
	if yes then
		rankedNoticeSeen[s.id] = true
	end
	return yes == true
end

-- Connects to the Nakama server from the client profile when needed.
-- draw(key), when given, draws the frame while connecting.
function online.f_ensureConnected(interactive, draw)
	if nakama == nil then
		return false
	end
	if status().connected then
		return true
	end
	if not online.f_chooseServer(interactive, draw) then
		return false
	end
	nakama.connect()
	return wait('connecting', online.connectFrames, interactive, function()
		local st = status()
		if st.connected then
			return true
		end
		if st.error ~= nil then
			return false
		end
	end, draw) == true
end

-- Ends a netplay session opened with f_openSession but stays in the Nakama
-- match: a lobby member keeps their place in the lobby between matches.
-- Call exitNetPlay() first.
function online.f_endSession()
	sessionActive = false
	if nakama ~= nil and nakama.stopP2P ~= nil then
		nakama.stopP2P()
	end
end

-- Leaves the Nakama match and closes the P2P socket. Safe to call any time.
function online.f_leave()
	sessionActive = false
	if nakama == nil then
		return
	end
	pcall(nakama.cancelMatchmaking)
	if nakama.stopP2P ~= nil then
		nakama.stopP2P()
	end
	if nakama.currentMatch ~= nil and nakama.currentMatch() ~= '' then
		pcall(nakama.leaveMatch)
	end
end

-- Queues for a 1v1 match ('unranked' or 'ranked') and waits until the
-- matchmaker has paired this client and it has joined the pairing's match.
-- rules: the quick match rules of an unranked search ({rounds = 2, ...};
-- a rule left out is Any), which the ticket carries: the matchmaker pairs
-- only players whose rules agree (src/netplay_quickmatch.go). For a ranked
-- search, rules.matching is its scope: 'near' (players near this player's
-- level, also without rules) or 'open' (any ranked player).
-- search is the REGION choice of either mode ({region = 'priority' |
-- 'open'}, lobby.f_matchSettings' second value; nil: 'priority').
function online.f_findMatch(mode, interactive, rules, search)
	online.f_leave()
	nakama.clearError()
	-- Test AI: the server must allow this account, never in ranked play.
	local denied = online.f_checkTestAI(mode or 'unranked', interactive)
	if denied ~= nil then
		return false, denied
	end
	searchMode = mode or 'unranked'
	if searchMode == 'ranked' then
		requestRating()
	end
	local ok
	local region = type(search) == 'table' and search.region == 'open' and 'open' or 'priority'
	if searchMode == 'ranked' then
		local scope = type(rules) == 'table' and rules.matching == 'open' and 'open' or 'near'
		ok = pcall(nakama.matchmake, searchMode, {matching = scope, region_search = region})
	elseif type(rules) == 'table' and next(rules) ~= nil then
		ok = pcall(nakama.matchmake, searchMode, {rules = rules, region_search = region})
	else
		ok = pcall(nakama.matchmake, searchMode, {region_search = region})
	end
	if not ok then
		return false
	end
	local r = wait('searching', nil, interactive, function()
		local st = status()
		if st.match_id ~= '' and st.host ~= nil then
			return true
		end
		if st.error ~= nil or not st.connected then
			return false
		end
	end)
	if r ~= true then
		pcall(nakama.cancelMatchmaking)
	end
	-- The server wrote the level it allowed into the ticket; a server whose
	-- modules predate test AI passes the request through and writes none.
	local level = online.f_testAI()
	if r == true and level ~= nil and status().test_ai ~= level then
		print('Test AI: the server did not write this game\'s level into the ticket')
		online.f_leave()
		return false, 'test_ai_server'
	end
	return r == true, r
end

-- The failure reason of a wait() result: 'cancel' or a reason key returned
-- by draw is kept; failures and timeouts become fallback.
local function reasonOf(r, fallback)
	if type(r) == 'string' and r ~= 'timeout' then
		return r
	end
	return fallback
end

-- Opens the P2P path to the paired player and starts the netplay session on
-- it. host overrides the pairing's role (lobby UIs pass it explicitly);
-- draw(key) replaces the status screen ('found', then 'session') and may
-- return a reason key to give up (the lobby does when the pairing has ended).
-- Returns true once connected(); on failure returns false and a reason key.
function online.f_openSession(interactive, host, draw)
	local stun = getCommandLineValue('-nakama-stun') or ''
	local ok = pcall(nakama.startP2P, gameOption('Netplay.Rollback.Port'), stun)
	if not ok then
		return false, 'p2p'
	end
	local r = wait('found', online.p2pFrames, interactive, function()
		local st = status()
		if st.p2p == 'ready' then
			return true
		end
		if st.p2p == 'failed' or st.p2p == 'closed' or st.match_id == '' then
			if st.p2p_error == 'old_peer' then
				return 'p2p_old'
			end
			return false
		end
	end, draw)
	if r ~= true then
		return false, reasonOf(r, 'p2p')
	end
	if host == nil then
		ok = pcall(nakama.enterNetPlay)
	else
		ok = pcall(nakama.enterNetPlay, host)
	end
	if not ok then
		return false, 'session_failed'
	end
	sessionActive = true
	r = wait('session', online.sessionFrames, interactive, function()
		online.f_slowText()
		if connected() then
			return true
		end
		if status().netplay == 'failed' then
			return false
		end
	end, draw)
	if r ~= true then
		exitNetPlay()
		sessionActive = false
		return false, reasonOf(r, 'session_failed')
	end
	-- The session's replays: one per match, and the whole session's for the
	-- matches those do not cover (replay.lua). A Nakama session always uses
	-- rollback netcode (nakama.enterNetPlay).
	replay.f_record(true)
	return true
end

-- Matchmaking through to a connected netplay session. Returns true, or false
-- and a reason key: 'service', 'match', 'p2p', 'p2p_old', 'session_failed'
-- or 'cancel'.
-- rules are the player's quick match rules (an unranked search:
-- lobby.f_matchSettings, or the command line's -rounds, -time and -draws),
-- or a ranked search's {matching = 'near' | 'open'}. search is the REGION
-- choice ({region = 'priority' | 'open'}; nil: 'priority').
function online.f_connect(mode, interactive, rules, search)
	online.matchMode = mode
	if not online.f_ensureConnected(interactive) then
		return false, 'service'
	end
	local found, r = online.f_findMatch(mode, interactive, rules, search)
	if not found then
		if r == 'cancel' or online.f_isTestAIReason(r) then
			return false, r
		end
		return false, 'match'
	end
	local ok, reason = online.f_openSession(interactive)
	if not ok then
		online.f_leave()
	end
	return ok, reason
end

function online.f_reasonText(reason)
	local text = online.text[reason] or tostring(reason)
	if reason == 'test_ai_denied' then
		text = online.f_fill(text, {user_id = online.testAIUser or '?'})
	end
	local st = status()
	if reason == 'service' and st.error ~= nil then
		text = text .. '\n' .. st.error
	elseif reason == 'session_failed' and st.netplay_error ~= nil then
		text = text .. '\n' .. st.netplay_error
	end
	return text
end

-- Ranked sets. A matchmade ranked session plays best-of-N sets; the ranked
-- set's state is kept by the engine (nakama.rankedSet), and start.f_game
-- records each match's winner in it. When a set has been decided (by its
-- last match or a forfeit), each player's game claims the set's winner with
-- the server, which changes the two players' ratings once both claims agree
-- (nakama/README.md, Ranked sets). The claim goes once per set, from both
-- players' games, and the engine sends it again until the server's answer
-- is final (the claims of the set's id: claims[id]).
local claims = {}

-- The final answers about ranked sets, by set ID: {kind, content, text}.
-- kind is settled, disputed, void, refused or expired; content the set's
-- result for this player (the ikemen_ranked_settled notification's content,
-- or the result of the server's answer to the claim), when settled.
local rankedResults = {}

-- Set IDs whose result the screen after the set has shown.
local shownResults = {}

-- The result of a set that came after the screen after the set had ended
-- without it (or for a claim of an earlier run of the game): {id, text}.
-- The next screen the game draws itself shows it as "Last ranked set: ...":
-- the ranked search screen, the menu with the online items, or the screen
-- after the next set (which clears it).
online.lateResult = nil

-- Set IDs whose screen after the set is to come or showing (from the
-- claim on): a result that comes meanwhile is not late.
local screenFor = {}

function online.f_submitRankedSet()
	if nakama == nil or nakama.submitRankedSet == nil then
		return false
	end
	local ok, sent, id = pcall(nakama.submitRankedSet)
	if not ok then
		print('Ranked set claim failed: ' .. tostring(sent))
		return false
	end
	if sent == true then
		id = id or online.f_rankedSetId()
		claims[id] = true
		screenFor[id] = true
	end
	return sent == true
end

-- The ID of the ranked set being played, or just decided: the session's
-- match ID for its first set, "<match ID>#<n>" for its n-th.
function online.f_rankedSetId()
	if nakama == nil or nakama.rankedSet == nil then
		return ''
	end
	local rs = nakama.rankedSet()
	-- A tournament set (nakama.beginSet): its claim's id,
	-- "t:<tournament id>:<set>:<gen>".
	if rs.kind == 'tournament' and type(rs.tournament) == 'table' then
		local ts = rs.tournament
		return string.format('t:%s:%s:%d', tostring(ts.id or ''), tostring(ts.set or ''), tonumber(ts.gen) or 0)
	end
	local id = tostring(rs.match_id or '')
	if id == '' and nakama.currentMatch ~= nil then
		id = nakama.currentMatch()
	end
	local n = tonumber(rs.set) or 1
	if id ~= '' and n > 1 and not string.find(id, '#', 1, true) then
		id = id .. '#' .. n
	end
	return id
end

-- The title line of a settled set's result: the title the player holds
-- after the set (title), as newly earned when it differs from the one held
-- before (title_before); a kept title the set earned (titles_earned); a
-- title lost; or the title held now (title_now: an answer to a claim sent
-- again, which knows no title_before). A title that only repeats the tier
-- (a server with show_tier_as_title, for older games) is no title here.
-- nil without a title.
local function titleLine(c)
	local function name(v, tier)
		if type(v) == 'string' and v ~= '' and v ~= tier then
			return v
		end
		return nil
	end
	local after, before, now = name(c.title, c.tier), name(c.title_before, c.tier_before), name(c.title_now, c.tier)
	if after ~= nil and after ~= before and online.text.ranked_new_title ~= nil then
		return online.f_fill(online.text.ranked_new_title, {title = after})
	end
	if type(c.titles_earned) == 'table' and type(c.titles_earned[1]) == 'string' and online.text.ranked_title_earned ~= nil then
		return online.f_fill(online.text.ranked_title_earned, {title = c.titles_earned[1]})
	end
	if after ~= nil then
		return online.f_fill(online.text.ranked_title or '{title}', {title = after})
	end
	if before ~= nil and online.text.ranked_lost_title ~= nil then
		return online.f_fill(online.text.ranked_lost_title, {title = before})
	end
	if now ~= nil then
		return online.f_fill(online.text.ranked_title or '{title}', {title = now})
	end
	return nil
end

-- The tier line of a settled set's result: placed, promoted (or the tier's
-- own announcement, tier_announce), demoted, or how far the placement sets
-- are; nil when the tier did not change (or the server has no tiers).
local function tierLine(c)
	local tier = type(c.tier) == 'string' and c.tier or nil
	if tier ~= nil and c.placed == true and online.text.ranked_placed ~= nil then
		return online.f_fill(online.text.ranked_placed, {tier = tier})
	end
	if tier ~= nil and c.promoted == true then
		if type(c.tier_announce) == 'string' and c.tier_announce ~= '' then
			return c.tier_announce
		end
		if online.text.ranked_promoted ~= nil then
			return online.f_fill(online.text.ranked_promoted, {tier = tier})
		end
	end
	if tier ~= nil and c.demoted == true and online.text.ranked_demoted ~= nil then
		return online.f_fill(online.text.ranked_demoted, {tier = tier})
	end
	local p = c.placement
	if type(p) == 'table' and p.needed ~= nil and online.text.ranked_placement ~= nil then
		return online.f_fill(online.text.ranked_placement, {label = p.label or '', played = p.played or 0, needed = p.needed})
	end
	return nil
end

-- The text of a settled set's result for this player, at most 4 lines:
-- won or lost; the level before and after (label, level_before_text,
-- level_text, change_text); the tier line; the title line (title and
-- title_before on a server whose levels have titles); and, when those two
-- left room, a win streak of online.streakMin or more (streak) or a set
-- against a repeat opponent that counted less (weight below 1).
local function settledText(c)
	local head = c.won == true and online.text.ranked_won or online.text.ranked_lost
	if c.level_text == nil then
		return head
	end
	local lines = {head, online.f_fill(online.text.ranked_level, {
		label = c.label or '',
		before = c.level_before_text or '',
		after = c.level_text or '',
		change = c.change_text or '',
	})}
	local tier = tierLine(c)
	if tier ~= nil then
		table.insert(lines, tier)
	end
	local title = titleLine(c)
	if title ~= nil then
		table.insert(lines, title)
	end
	if #lines < 4 then
		local streak = tonumber(c.streak)
		local weight = tonumber(c.weight)
		if streak ~= nil and streak >= online.streakMin and online.text.ranked_streak ~= nil then
			table.insert(lines, online.f_fill(online.text.ranked_streak, {n = streak}))
		elseif weight ~= nil and weight < 1 and online.text.ranked_damped ~= nil then
			table.insert(lines, online.text.ranked_damped)
		end
	end
	return table.concat(lines, '\n')
end

-- For the tests (src/online_titles_test.go, src/online_tiers_test.go).
online.f_settledText = settledText

-- The text of a ranked set's result, or nil while it has not come.
function online.f_rankedResultText(setId)
	local r = rankedResults[setId or '']
	if r == nil then
		return nil
	end
	return r.text
end

-- Records the final answer about a set (from a notification or from the
-- answer to the claim); a settled result with content is kept over one
-- without. A result that comes when no screen after the set is showing it
-- becomes online.lateResult.
local function recordResult(id, kind, content, text)
	local had = rankedResults[id]
	if had ~= nil and (had.content ~= nil or content == nil) then
		return
	end
	rankedResults[id] = {kind = kind, content = content, text = text}
	print('Ranked set ' .. id .. ': ' .. string.gsub(text, '\n', ' '))
	if not screenFor[id] and not shownResults[id] and kind ~= 'expired' then
		online.lateResult = {id = id, text = text}
	end
end

if nakama ~= nil and nakama.on ~= nil then
	-- The answers to the claims (src/nakama_ranked_queue.go): payload
	-- {set_id, status, final, sends, ...the server's answer}.
	nakama.on('ranked_result', function(_, ev)
		local p = type(ev.payload) == 'table' and ev.payload or {}
		local id = tostring(p.set_id or p.match_id or '')
		if ev.error ~= nil then
			print('Ranked set ' .. id .. ' claim: ' .. tostring(p.status) .. ': ' .. tostring(ev.error))
		else
			print('Ranked set ' .. id .. ' claim: ' .. tostring(p.status))
		end
		if id == '' or p.final ~= true then
			return
		end
		claims[id] = nil
		if p.status == 'settled' then
			if type(p.result) == 'table' then
				if p.result.title == nil and p.result.title_before == nil and type(p.title) == 'string' then
					-- An answer to a claim sent again: the title held now.
					p.result.title_now = p.title
				end
				recordResult(id, 'settled', p.result, settledText(p.result))
			else
				recordResult(id, 'settled', nil, online.text.ranked_settled)
			end
		elseif p.status == 'disputed' then
			recordResult(id, 'disputed', nil, online.text.ranked_disputed)
		elseif p.status == 'void' then
			recordResult(id, 'void', nil, online.text.ranked_void)
		elseif p.status == 'expired' then
			recordResult(id, 'expired', nil, online.text.ranked_expired)
		else
			recordResult(id, 'refused', nil, online.f_fill(online.text.ranked_refused, {reason = tostring(ev.error or '')}))
		end
	end, 'online')

	-- The server's notifications about ranked sets (ikemen_ranked_settled
	-- and ikemen_ranked_disputed, nakama/README.md, Levels) are final
	-- answers too.
	nakama.on('notification', function(_, ev)
		local p = ev.payload
		if type(p) ~= 'table' or type(p.content) ~= 'table' then
			return
		end
		if p.subject ~= 'ikemen_ranked_settled' and p.subject ~= 'ikemen_ranked_disputed' then
			return
		end
		local id = tostring(p.content.match_id or '')
		if id == '' then
			return
		end
		if p.subject == 'ikemen_ranked_disputed' then
			recordResult(id, 'disputed', nil, online.text.ranked_disputed)
		else
			recordResult(id, 'settled', p.content, settledText(p.content))
		end
	end, 'online')

	-- Claims an earlier run of the game could not deliver go now: ranked
	-- sets' and tournament sets'.
	if nakama.resumeRankedClaims ~= nil then
		pcall(nakama.resumeRankedClaims)
	end
	if nakama.resumeTournamentClaims ~= nil then
		pcall(nakama.resumeTournamentClaims)
	end
end

-- online.lateResult as a line ("Last ranked set: ..."), or nil.
function online.f_lateResultText()
	if online.lateResult == nil then
		return nil
	end
	return online.f_fill(online.text.ranked_last, {result = online.lateResult.text})
end

-- How long the screen after a ranked set waits for the result at most: in
-- frames of the session (60 per second), which both games count the same,
-- and in seconds in all when this game waits alone (the other player has
-- left the session). Then how long it shows the result, in frames.
online.rankedWaitFrames = 60 * 10
online.rankedWaitSeconds = 10
online.rankedResultFrames = 60 * 4

-- The screen after a ranked set, in a netplay session's menus (start.lua)
-- and after a command-line ranked match (main.lua). The two games run these
-- menus in step, frame by frame on each other's inputs, so the screen ends
-- on what both games know: each game raises its ready bit
-- (nakama.setReady) once it has its final answer about the set (the
-- server's answer to its claim, or the server's notification; at once when
-- it sent no claim), and the screen waits until the first frame on which
-- both bits are up (nakama.ready), or rankedWaitFrames frames. Then each
-- game shows its own result, or that it is still being reported, for
-- rankedResultFrames frames. If the other player leaves the session
-- meanwhile, this game waits alone, until its own answer has come or
-- rankedWaitSeconds have passed since the screen began. A result that comes
-- later shows as online.lateResult. Returns true when the result came in
-- time.
function online.f_rankedSetOver()
	local id = online.f_rankedSetId()
	if id == '' or nakama == nil or nakama.setReady == nil then
		return false
	end
	-- A tournament set has its own screen (tournament.lua): the server's
	-- answer is the tournament's, never a ranked result.
	local okSet, rs = pcall(nakama.rankedSet)
	if okSet and type(rs) == 'table' and rs.kind == 'tournament' then
		claims[id] = nil
		screenFor[id] = nil
		if tournament ~= nil and tournament.f_onlineSetOver ~= nil then
			return tournament.f_onlineSetOver()
		end
		return false
	end
	screenFor[id] = true
	local function answered()
		return claims[id] == nil or rankedResults[id] ~= nil
	end
	local function lines(text)
		local last = online.f_lateResultText()
		if last ~= nil and online.lateResult.id ~= id then
			return text .. '\n' .. last
		end
		return text
	end
	pcall(nakama.setReady, false)
	local started = os.clock()
	local frames = 0
	local alone = false
	local how = 'timeout'
	while true do
		local _, running = nakama.sessionFrame()
		if not running and not alone then
			alone = true
			print('Ranked set ' .. id .. ': the other player left the session; waiting alone')
		end
		if alone then
			if answered() then
				how = 'answer'
				break
			end
			if os.clock() - started >= online.rankedWaitSeconds then
				break
			end
		else
			-- Only the bits of the frame both games run on now, and the
			-- frames counted, decide when the screen ends.
			if nakama.ready() then
				how = 'ready'
				break
			end
			if frames >= online.rankedWaitFrames then
				break
			end
			if answered() then
				pcall(nakama.setReady, true)
			end
		end
		drawStatus(lines(answered() and online.text.ranked_waiting_other or online.text.ranked_reporting))
		frames = frames + 1
	end
	local frame, running = nakama.sessionFrame()
	print(string.format('Ranked set %s: the wait ended (%s%s) after %d frames, at session frame %d',
		id, how, alone and ', alone' or '', frames, frame))
	pcall(nakama.setReady, false)
	for _ = 1, online.rankedResultFrames do
		local text = online.f_rankedResultText(id)
		if text ~= nil then
			shownResults[id] = true
		end
		drawStatus(lines(text or online.text.ranked_pending))
	end
	if online.lateResult ~= nil and online.lateResult.id ~= id then
		-- Shown on this screen.
		online.lateResult = nil
	end
	screenFor[id] = nil
	if rankedResults[id] == nil then
		print('Ranked set ' .. id .. ': no result yet; it shows when it arrives')
	end
	return rankedResults[id] ~= nil
end

-- The most lines of a late result under the menu (the screen's bottom
-- edge leaves room for three): the result, the level and the tier (or
-- title) line.
online.menuLateLines = 3

-- The first n lines of text.
function online.f_firstLines(text, n)
	local lines = {}
	for line in (text .. '\n'):gmatch('(.-)\n') do
		if #lines >= n then
			break
		end
		table.insert(lines, line)
	end
	return table.concat(lines, '\n')
end

-- Where the late result goes on the menu with the online items, and how
-- many lines it may use: the screenpack's connecting.late.offset and
-- connecting.late.lines, or, when they are 0, the connecting text's x at 86%
-- of the screen height and online.menuLateLines.
function online.f_lateLinePlace(c, lc)
	local x, y = c.offset[1], math.floor(lc[2] * 0.86)
	local n = online.menuLateLines
	local late = type(c.late) == 'table' and c.late or {}
	local o = type(late.offset) == 'table' and late.offset or {}
	local ox, oy = tonumber(o[1]) or 0, tonumber(o[2]) or 0
	if ox ~= 0 or oy ~= 0 then
		x, y = ox, oy
	end
	local lines = tonumber(late.lines) or 0
	if lines > 0 then
		n = math.floor(lines)
	end
	return x, y, n
end

-- The line of a late result on the menu with the online items.
local onlineItems = {onlinematch = true, onlineranked = true, onlinelobby = true, onlinerankings = true,
	onlinetournaments = true}
hook.add('main.f_menuCommonDraw', 'online', function(t)
	local text = online.f_lateResultText()
	if text == nil or type(t) ~= 'table' or motif == nil or motif.title_info == nil then
		return
	end
	local found = false
	for _, item in ipairs(t) do
		if onlineItems[item.itemname] then
			found = true
			break
		end
	end
	if not found then
		return
	end
	local c = motif.title_info.connecting
	local lc = (motif.info and motif.info.localcoord) or {320, 240}
	local x, y, n = online.f_lateLinePlace(c, lc)
	text = online.f_firstLines(text, n)
	textImgReset(c.TextSpriteData)
	textImgSetText(c.TextSpriteData, text)
	textImgSetPos(c.TextSpriteData, x, y)
	textImgDraw(c.TextSpriteData)
	-- textImgSetPos also changes the position textImgReset goes back to, so
	-- put the screenpack's back for the connecting text (drawStatus).
	textImgSetPos(c.TextSpriteData, c.offset[1], c.offset[2])
	textImgReset(c.TextSpriteData)
end)

-- The fight screen shows each player's online name in place of the name of
-- the character they play as (nakama.setMatchNames). The names are read
-- from the server; the matchmaker pairing's host starts on side 1, and a
-- ranked set that switches sides moves the names with the players.
--
-- The names are per side, so they show in a fight between the two players,
-- one on each side. A co-op fight has both players on side 1 and the CPU on
-- side 2; its fight screen keeps the characters' names (online.f_fightNames).
--
-- The reply can arrive after the session has ended: namesRequest tells the
-- current request from earlier ones, and online.f_clearMatchNames ends it,
-- so that a late reply cannot set names for a later match.
local namesRequest = 0

-- The session's names and user IDs for sides 1 and 2, once they arrived.
local matchNames = nil

-- Whether the fight about to start is between the two players, one on each
-- side (not a co-op mode or a fight against the CPU).
local function versusFight()
	return not main.coop and not main.cpuSide[1] and not main.cpuSide[2]
end

-- Just before each fight of a matchmade session (hook start.f_game): the
-- players' names for a fight between them, the characters' names otherwise.
function online.f_fightNames()
	if matchNames == nil or nakama.setMatchNames == nil then
		return
	end
	if versusFight() then
		pcall(nakama.setMatchNames, matchNames[1], matchNames[2], matchNames[3], matchNames[4])
	else
		pcall(nakama.setMatchNames)
	end
end

function online.f_setMatchNames()
	if nakama.getUsers == nil or nakama.setMatchNames == nil then
		return
	end
	local st = status()
	local me = nakama.userId()
	local peer = st.peer or ''
	if peer == '' or me == '' then
		return
	end
	local p1, p2 = peer, me
	if st.host then
		p1, p2 = me, peer
	end
	namesRequest = namesRequest + 1
	local request = namesRequest
	-- The match replays of the session name the accounts (replay.lua).
	local ctx = {kind = 'match', ranked = online.matchMode == 'ranked', accounts = {}, users = {p1, p2}}
	replay.context = ctx
	nakama.on('users', function(_, ev)
		if request ~= namesRequest or ev.error ~= nil or type(ev.payload) ~= 'table' then
			return
		end
		local names = {}
		for _, u in ipairs(ev.payload.users or {}) do
			names[u.user_id] = u.display_name or ''
			ctx.accounts[u.user_id] = {username = u.username or '', display_name = u.display_name or ''}
		end
		matchNames = {names[p1] or '', names[p2] or '', p1, p2}
		pcall(nakama.setMatchNames, matchNames[1], matchNames[2], p1, p2)
	end, 'online')
	pcall(nakama.getUsers, {p1, p2})
end

-- A member's tag: four digits from the account ID (the lobby module's
-- tag_of), which tell players with the same name apart.
function online.f_tag(userId)
	local n = tonumber((tostring(userId or ''):gsub('-', ''):sub(1, 8)), 16)
	if n == nil then
		return ''
	end
	return string.format('%04d', n % 10000)
end

-- Clears the fight screen's online names, and ends a request for them that
-- has not been answered yet.
function online.f_clearMatchNames()
	namesRequest = namesRequest + 1
	matchNames = nil
	if nakama.setMatchNames ~= nil then
		pcall(nakama.setMatchNames)
	end
end

-- Ends what a matchmade session told its match replays.
function online.f_clearMatchContext()
	online.f_clearMatchNames()
	if replay.context ~= nil and replay.context.kind == 'match' then
		replay.context = nil
	end
end

-- The rules a matchmade session is played by, for setNetplayMatchRules
-- before synchronize(): a quick match's, from both players' tickets
-- (status().match_rules; an empty table plays by the host's options).
-- fallback is used when the pairing has none (a ranked session, whose
-- server rules apply anyway).
function online.f_sessionRules(fallback)
	local r = status().match_rules
	if type(r) == 'table' then
		return r
	end
	return fallback or {}
end

-- Title menu item: matchmaking, then the same netplay menu Host Game and
-- Join Game lead to. enterMenu and showWarning are main.lua's local helpers.
-- A quick match ('unranked') first shows the match settings
-- (lobby.f_matchSettings): the rules the player searches with; going back
-- from them returns to the menu. A ranked match plays by the server's rules;
-- its screen has only the matching scope (near my level or open). A -menu
-- start skips the screen and searches with its last choices.
function online.f_menuMatch(mode, t, item, enterMenu, showWarning)
	main.f_waitForPreloads(true)
	local doneSnd = motif[main.group].cursor.done.snd[t[item].itemname] or motif[main.group].cursor.done.snd.default
	sndPlay(motif.Snd, doneSnd[1], doneSnd[2])
	hook.run("main.t_itemname", t, item)
	-- Test AI (-netplay-ai) is never used in ranked play: nothing is sent.
	if mode == 'ranked' and online.f_testAI() ~= nil then
		main.f_warning(online.f_reasonText('test_ai_ranked'), motif[main.group], motif[main.background])
		esc(false)
		return nil
	end
	-- The server picker, when the screenpack has it; then, before a ranked
	-- search on a server the player added, what its ranking is.
	local itemname = t[item].itemname
	if not online.f_pickServer(mode, itemname) then
		esc(false)
		return nil
	end
	if mode == 'ranked' and not online.f_rankedNotice(not menuPathAt(itemname)) then
		esc(false)
		return nil
	end
	local rules, search = nil, nil
	if lobby ~= nil and lobby.f_matchSettings ~= nil then
		local settings = mode == 'ranked' and 'ranked' or 'quickmatch'
		if main.f_menuPathSelected(t[item].itemname) then
			-- -menu starts at once, with the screen's last choices.
			rules, search = lobby.f_savedMatchSettings(settings)
		else
			rules, search = lobby.f_matchSettings(settings)
			if rules == nil then
				esc(false)
				return nil
			end
		end
	end
	local ok, reason = online.f_connect(mode, true, rules, search)
	if ok then
		online.f_setMatchNames()
		if mode ~= 'ranked' and setNetplayMatchRules ~= nil then
			setNetplayMatchRules(online.f_sessionRules(), 'quick match')
		end
		if synchronize() then
			enterMenu()
		end
		replayStop()
		exitNetPlay()
		exitReplay()
		online.f_clearMatchContext()
		showWarning()
	elseif reason ~= 'cancel' then
		main.f_warning(online.f_reasonText(reason), motif[main.group], motif[main.background])
	end
	online.f_leave()
	esc(false)
	return nil
end

hook.add('start.f_game', 'online', online.f_fightNames)

return online
