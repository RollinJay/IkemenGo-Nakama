-- Tournaments: the tournament screens of the title menu item
-- onlinetournaments.
--
-- The tournaments themselves live on the Nakama server
-- (nakama/modules/ikemen_tournament.lua, nakama/README.md, Tournaments);
-- this script shows them and acts on them through nakama.rpc, which calls
-- only the server's ikemen_tournament_* RPCs:
--   * the list of the server's tournaments (all, or the player's own) and
--     NEW TOURNAMENT;
--   * an event: sign up, leave, check in, its sets, standings and rules,
--     the player's next set, and a way into the screens below;
--   * setup mode (USE AS SETUP): this machine runs the sets the organiser
--     calls to it, as local versus between two controllers, under the
--     event's match rules, and reports each result once both players have
--     confirmed it on their own controllers;
--   * the venue board, read only, for a screen at the venue;
--   * the organiser (TO) menu;
--   * series (phase 4): the list of series, a series' standings and
--     events, and its organiser's menu.
-- On a server with phase 4 (its answers carry features), an event can
-- have a start time, shown in the player's own zone and counted down from
-- the server's clock (nothing starts by itself: the organiser presses
-- START), with a check-in window that opens by itself before it; it can
-- be linked to a series; and its creator can delete it from the TO menu.
-- A host runs one tournament at a time: START while another of theirs
-- runs shows message.tournamentrunning.
-- Screens poll the server (the floor RPC) every few seconds, and at once
-- when a tournament notification nudges them; notifications are only
-- nudges, the poll is the truth. A setup's reports wait in a file
-- (T.pendingPath) until the server has answered them, across restarts.
--
-- Every element comes from [Lobby Info] tournament.* (nakama/
-- lobby-screenpack.md) and [LobbyBgDef]; the drawing, menu and input
-- helpers are the lobby's (lobby.ui). Screens move with up/down only:
-- tournament.menu's next, previous, done, cancel and extra keys (the
-- bracket screen also follows the bracket with tournament.bracket's left
-- and right keys, which a screenpack may empty).

local T = {}

-- Where this machine's choices are kept: {server, last_id, setup =
-- {server, id}} (a setup that boots into setup mode with -menu),
-- setupname (the name USE AS SETUP last joined with).
T.prefsPath = 'save/tournament.json'
-- Setup reports not answered yet (T.f_queueReport).
T.pendingPath = 'save/tournament_pending.json'
-- Seconds between polls, per screen (the server's poll limit is 90 a
-- minute per account); online: the event screen while the player's
-- online call is live; series: a series' screen (phase 4).
T.pollSeconds = {setup = 5, board = 5, organiser = 3, event = 10, online = 3, series = 10}
-- How long a blocking request waits for its answer, in frames.
T.requestFrames = 60 * 12
-- A pending report is sent again 5 s, then 15 s after a failure, then
-- every 60 s, and dropped after 24 hours.
T.retrySeconds = {5, 15, 60}
T.dropSeconds = 24 * 60 * 60
-- Seconds between reconnection attempts after the connection dropped.
T.reconnectSeconds = {2, 4, 8, 16, 30}
-- Input ignored when a screen opens, in frames.
T.inputGuardFrames = 12
-- How long the result screen waits for the server's answer to a report,
-- in seconds, before it says the report will be sent later.
T.reportWaitSeconds = 6
-- How long a row of the tournament list stays highlighted before the list
-- asks for its details, in frames (a fast scroll asks for none).
T.detailDelayFrames = 20

local RPC_PREFIX = 'ikemen_tournament_'

local ui = lobby ~= nil and lobby.ui or {}
-- Bracket, pool and Swiss chart layouts (pure: the screens below draw them).
local C = require('external.script.tournament_chart')

local function info()
	return ui.info()
end

local function ti()
	return ui.info().tournament
end

local fmt = function(pattern, ...)
	return ui.fmt(pattern, ...)
end

local function copy(t)
	local out = {}
	for k, v in pairs(t or {}) do
		out[k] = v
	end
	return out
end

local function hasKeys(keys)
	return type(keys) == 'table' and #keys > 0
end

-- Keys of every tournament screen (tournament.menu's).
local function menuKeys()
	return ti().menu
end

local function pressedKeys(keys, pn)
	return hasKeys(keys) and getInput(pn or -1, keys)
end

local function status()
	return online.f_status()
end

local function now()
	return os.clock()
end

-- ---------------------------------------------------------------------------
-- Calls to the server

-- Replies by tag (nakama.rpc's third argument), for the tags awaited.
T.replies = {}
local awaiting = {}
local tagCounter = 0
-- Nudges: T.nudge[tournament id] once a tournament notification arrived.
T.nudge = {}
-- The last tournament notification: {subject, content}.
T.notice = nil
-- The server's clock: {now (the server's Unix time in an answer), at
-- (this game's now() when that answer came)}, from the last answer that
-- carried now (phase 4 servers' get, list and series answers); nil until
-- one did. Start times are the server's Unix times, so the screens count
-- from the server's clock, never the device's (T.serverNow).
T.clock = nil
-- What the server answered in its last list (phase 4): features
-- ({schedule, series, running, schedule_days}; nil on an older server,
-- which hides every schedule, series and delete screen) and defaults
-- ({rules, best_of}: the rules a new event gets when NEW TOURNAMENT
-- leaves them out, the server's ranked rules; nil on a server without
-- them).
T.features = nil
T.defaults = nil

-- Takes the server's clock from an answer that carries now.
function T.noteClock(answer)
	if type(answer) == 'table' and tonumber(answer.now) ~= nil then
		T.clock = {now = tonumber(answer.now), at = now()}
	end
end

if nakama ~= nil and nakama.on ~= nil then
	nakama.on('rpc', function(_, ev)
		local p = ev.payload
		if type(p) ~= 'table' or type(p.tag) ~= 'string' or not awaiting[p.tag] then
			return
		end
		awaiting[p.tag] = nil
		T.replies[p.tag] = {answer = p.answer, err = ev.error, code = tonumber(p.code) or 0}
		T.noteClock(p.answer)
	end, 'tournament')
	nakama.on('notification', function(_, ev)
		local p = ev.payload
		if type(p) ~= 'table' or type(p.subject) ~= 'string' or p.subject:sub(1, #RPC_PREFIX) ~= RPC_PREFIX then
			return
		end
		local c = type(p.content) == 'table' and p.content or {}
		if c.id ~= nil then
			T.nudge[tostring(c.id)] = true
		end
		T.notice = {subject = p.subject, content = c}
	end, 'tournament')
end

-- Whether a tournament notification nudged id since the last call.
function T.nudged(id)
	if id ~= nil and T.nudge[id] then
		T.nudge[id] = nil
		return true
	end
	return false
end

-- Sends ikemen_tournament_<rpc> with payload; returns its tag, or nil and
-- why it was not sent.
function T.send(rpc, payload)
	if nakama == nil or nakama.rpc == nil then
		return nil, 'no tournament calls in this engine'
	end
	tagCounter = tagCounter + 1
	local tag = 'tournament:' .. tagCounter
	awaiting[tag] = true
	local ok, sent, err = pcall(nakama.rpc, RPC_PREFIX .. rpc, payload or {}, tag)
	if not ok or sent ~= true then
		awaiting[tag] = nil
		return nil, tostring(ok and err or sent)
	end
	return tag
end

-- The reply of tag once it came: {answer, err, code}, taken once.
function T.take(tag)
	local r = T.replies[tag]
	if r ~= nil then
		T.replies[tag] = nil
	end
	return r
end

-- Forgets a tag: its late reply is dropped.
function T.drop(tag)
	if tag ~= nil then
		awaiting[tag] = nil
		T.replies[tag] = nil
	end
end

-- The parts of a reply: answer (nil unless it succeeded), err, code.
local function replyParts(r)
	if r == nil then
		return nil, 'no answer', -1
	end
	if r.err ~= nil or (r.code or 0) ~= 0 then
		return nil, r.err or 'error', r.code or 0
	end
	return type(r.answer) == 'table' and r.answer or {}, nil, 0
end

-- A blocking call: waits for the answer while drawing status.text.<key>
-- (tournamentsend by default) over draw(); the player can cancel. Returns
-- answer | nil, err, code (code -1: no answer at all).
function T.call(rpc, payload, draw, key)
	local tag, err = T.send(rpc, payload)
	if tag == nil then
		return nil, err, -1
	end
	local r = ui.waitFor(key or 'tournamentsend', nil, T.requestFrames, function()
		if T.replies[tag] ~= nil then
			return true
		end
		if not status().connected then
			return false
		end
	end, draw)
	local reply = T.take(tag)
	if reply == nil then
		T.drop(tag)
		if r == 'cancel' then
			return nil, 'cancel', -1
		end
		return nil, r == 'timeout' and 'The server did not answer.' or 'disconnected', -1
	end
	return replyParts(reply)
end

-- Asynchronous requests by key: a newer request of the same key drops the
-- older one's late answer.
local requests = {}

function T.request(key, rpc, payload)
	T.drop(requests[key])
	local tag, err = T.send(rpc, payload)
	requests[key] = tag
	return tag ~= nil, err
end

-- Forgets the request of key: its late answer is dropped.
function T.forget(key)
	T.drop(requests[key])
	requests[key] = nil
end

-- The answer of the request of key once it came: answer | nil, err, code,
-- and true; nothing while it is on its way.
function T.response(key)
	local tag = requests[key]
	if tag == nil then
		return nil
	end
	local reply = T.take(tag)
	if reply == nil then
		return nil
	end
	requests[key] = nil
	local answer, err, code = replyParts(reply)
	return answer, err, code, true
end

-- A poller: asks rpc with payload every seconds (and at once when id is
-- nudged), sending the last since so that an unchanged answer keeps the
-- data it has. T.pollTick(p) returns true when p.data changed. p.seq
-- counts the polls sent, p.answered is the number of the last one answered
-- (so that p.answered > n means a poll sent after the n-th has answered).
local pollers = 0

function T.newPoller(rpc, payload, seconds, id)
	pollers = pollers + 1
	return {rpc = rpc, payload = payload, seconds = seconds, id = id, at = 0, key = 'poll' .. pollers,
		data = nil, since = nil, err = nil, code = 0, busy = false, sentAt = 0, seq = 0, sentSeq = 0, answered = 0}
end

function T.pollTick(p, t)
	t = t or now()
	local changed = false
	if p.busy then
		local answer, err, code, came = T.response(p.key)
		if came then
			p.busy = false
			if answer ~= nil then
				p.err, p.code = nil, 0
				p.answered = p.sentSeq
				if answer.unchanged then
					p.since = answer.since or p.since
				else
					p.data = answer
					p.since = answer.since
					changed = true
				end
			else
				p.err, p.code = err, code
			end
		elseif t - p.sentAt > T.requestFrames / 60 then
			p.busy = false
		end
	end
	if not p.busy and (t >= p.at or T.nudged(p.id)) then
		local payload = copy(p.payload)
		payload.since = p.since
		if T.request(p.key, p.rpc, payload) then
			p.busy = true
			p.sentAt = t
			p.seq = p.seq + 1
			p.sentSeq = p.seq
		end
		p.at = t + p.seconds
	end
	return changed
end

-- Polls again at once.
function T.pollNow(p)
	p.at = 0
end

-- Keeps the connection: when it dropped, tries again after 2, 4, 8, 16,
-- then every 30 seconds; once back, flushes the pending reports. Returns
-- whether the game is connected. state keeps the attempts.
function T.f_keepConnected(state, draw)
	if status().connected then
		state.failures = 0
		return true
	end
	local t = now()
	if t < (state.nextAt or 0) then
		return false
	end
	if online.f_ensureConnected(false, draw) then
		state.failures = 0
		state.reconnected = true
		T.f_reportsReconnected()
		T.f_flushReports()
		return true
	end
	state.failures = (state.failures or 0) + 1
	state.nextAt = t + T.reconnectSeconds[math.min(state.failures, #T.reconnectSeconds)]
	return false
end

-- ---------------------------------------------------------------------------
-- This machine's choices and the server it is on

-- The server the game is on: the server list's choice ('' with a single
-- server).
function T.serverKey()
	if nakama ~= nil and nakama.serverList ~= nil then
		local ok, sl = pcall(nakama.serverList)
		if ok and type(sl) == 'table' and type(sl.selected) == 'string' then
			return sl.selected
		end
	end
	return ''
end

local prefs = nil

function T.f_prefs()
	if prefs == nil then
		prefs = {}
		local ok, t = pcall(jsonDecode, T.prefsPath)
		if ok and type(t) == 'table' then
			prefs = t
		end
	end
	return prefs
end

function T.f_savePrefs()
	local ok, err = pcall(jsonEncode, T.f_prefs(), T.prefsPath)
	if not ok then
		print('Tournament: ' .. tostring(err))
	end
end

-- ---------------------------------------------------------------------------
-- Pending setup reports

-- The reports a setup has not had answered: {server, id, set, gen,
-- winner, scores, disputed, at, sends, next_at} (at and next_at: os.time()).
T.pending = nil
-- The report on its way: {entry, tag}.
-- The report on its way: {entry, deadline (os.time())}.
local flight = nil
-- Answers to reports, by tournament id .. '/' .. set .. '/' .. gen:
-- {kind = 'done'|'refused', answer, err}.
T.reportAnswers = {}

local function reportKey(r)
	return tostring(r.id) .. '/' .. tostring(r.set) .. '/' .. tostring(r.gen)
end

local function validEntry(e)
	return type(e) == 'table' and type(e.id) == 'string' and type(e.set) == 'string' and tonumber(e.gen) ~= nil
		and (e.winner == 'a' or e.winner == 'b')
end

function T.f_loadPending()
	T.pending = {}
	local ok, t = pcall(jsonDecode, T.pendingPath)
	if ok and type(t) == 'table' then
		for _, e in ipairs(t) do
			if validEntry(e) then
				e.server = tostring(e.server or '')
				e.sends = tonumber(e.sends) or 0
				e.next_at = tonumber(e.next_at) or 0
				e.at = tonumber(e.at) or os.time()
				table.insert(T.pending, e)
			end
		end
	end
	-- The report on its way stays on its way (its answer is taken for the
	-- entry read again), so that it is not sent twice.
	if flight ~= nil then
		local k = reportKey(flight.entry)
		local found = nil
		for _, e in ipairs(T.pending) do
			if e.server == flight.entry.server and reportKey(e) == k then
				found = e
				break
			end
		end
		if found ~= nil then
			flight.entry = found
		else
			T.forget('report')
			flight = nil
		end
	end
	return T.pending
end

function T.f_savePending()
	local ok, err = pcall(jsonEncode, T.pending or {}, T.pendingPath)
	if not ok then
		print('Tournament: ' .. tostring(err))
	end
end

-- Queues a setup's report {id, set, gen, winner, scores, disputed} for the
-- connected server and saves the queue. Returns the entry.
function T.f_queueReport(r)
	if T.pending == nil then
		T.f_loadPending()
	end
	local e = {server = T.serverKey(), id = r.id, set = r.set, gen = r.gen, winner = r.winner, scores = r.scores,
		disputed = r.disputed == true or nil, at = os.time(), sends = 0, next_at = 0}
	table.insert(T.pending, e)
	T.reportAnswers[reportKey(e)] = nil
	T.f_savePending()
	return e
end

-- What to do with a report's answer: 'done' (any success answer: recorded,
-- disputed, waiting, superseded), 'refused' (codes 3, 5, 7, 9: dropped)
-- or 'retry' (any other failure, or no answer).
function T.classify(answer, code)
	code = tonumber(code) or 0
	if answer ~= nil and code == 0 then
		return 'done'
	end
	if code == 3 or code == 5 or code == 7 or code == 9 then
		return 'refused'
	end
	return 'retry'
end

local function removeEntry(e)
	for i, x in ipairs(T.pending or {}) do
		if x == e then
			table.remove(T.pending, i)
			return
		end
	end
end

-- A reconnection: the answer of the report on its way would come to the
-- client that was replaced, so the report is due again at once.
function T.f_reportsReconnected()
	if flight ~= nil then
		T.forget('report')
		flight = nil
	end
end

-- Sends the oldest report due for the connected server, one at a time,
-- and takes the answer of the one on its way. A report whose answer has
-- not come after T.requestFrames is sent again later, as after a failure.
-- t: os.time().
function T.f_flushReports(t)
	t = t or os.time()
	if T.pending == nil then
		T.f_loadPending()
	end
	if flight ~= nil then
		local answer, err, code, came = T.response('report')
		if not came then
			if t <= flight.deadline then
				return
			end
			T.forget('report')
			answer, err, code = nil, 'The server did not answer.', -1
		end
		local e = flight.entry
		flight = nil
		local kind = T.classify(answer, code)
		if kind == 'retry' then
			e.sends = e.sends + 1
			e.next_at = t + T.retrySeconds[math.min(e.sends, #T.retrySeconds)]
			print(string.format('Tournament: report of set %s will be sent again: %s', e.set, tostring(err)))
		else
			removeEntry(e)
			T.reportAnswers[reportKey(e)] = {kind = kind, answer = answer, err = err}
			if kind == 'refused' then
				print(string.format('Tournament: report of set %s refused (%s): %s', e.set, tostring(code), tostring(err)))
			end
		end
		T.f_savePending()
	end
	local server = T.serverKey()
	local changed = false
	for i = #T.pending, 1, -1 do
		if t - (T.pending[i].at or t) > T.dropSeconds then
			print('Tournament: report of set ' .. tostring(T.pending[i].set) .. ' dropped after 24 hours')
			table.remove(T.pending, i)
			changed = true
		end
	end
	if changed then
		T.f_savePending()
	end
	if not status().connected then
		return
	end
	for _, e in ipairs(T.pending) do
		if e.server == server and (e.next_at or 0) <= t then
			local payload = {id = e.id, set = e.set, gen = tonumber(e.gen), winner = e.winner, scores = e.scores}
			if e.disputed then
				payload.disputed = true
			end
			if T.request('report', 'claim', payload) then
				flight = {entry = e, deadline = t + T.requestFrames / 60}
			else
				e.sends = e.sends + 1
				e.next_at = t + T.retrySeconds[math.min(e.sends, #T.retrySeconds)]
			end
			return
		end
	end
end

-- The answer to report r once the server gave it: {kind, answer, err}.
function T.f_reportAnswer(r)
	return T.reportAnswers[reportKey(r)]
end

-- Whether this machine reported set (id, set, gen): a report waits for
-- the connected server, or the server answered one.
function T.f_reported(id, set, gen)
	local k = reportKey({id = id, set = set, gen = tonumber(gen)})
	if T.reportAnswers[k] ~= nil then
		return true
	end
	local server = T.serverKey()
	for _, e in ipairs(T.pending or {}) do
		if e.server == server and reportKey({id = e.id, set = e.set, gen = tonumber(e.gen)}) == k then
			return true
		end
	end
	return false
end

-- ---------------------------------------------------------------------------
-- Texts

-- A round's name ({key, n}, the server's round_info) from
-- tournament.round.text.<key>.
function T.roundText(round)
	if type(round) ~= 'table' or round.key == nil then
		return ''
	end
	local text = (ti().round.text or {})[round.key]
	if text == nil or text == '' then
		return tostring(round.key)
	end
	return fmt(text, tonumber(round.n) or 0)
end

-- The scores a best-of set can end with, the winner's first: Bo3 gives
-- {2,0}, {2,1}, {0,2}, {1,2}. nil (no fixed best-of) gives none.
function T.scoreChoices(bestOf)
	local bo = tonumber(bestOf)
	if bo == nil or bo < 1 then
		return {}
	end
	local need = math.floor(bo / 2) + 1
	local out = {}
	for l = 0, need - 1 do
		table.insert(out, {need, l})
	end
	for l = 0, need - 1 do
		table.insert(out, {l, need})
	end
	return out
end

local function formatText(format)
	local t = ti().format.text or {}
	return t[format or ''] or tostring(format or '')
end

local function phaseText(state, phase)
	local t = ti().phase.text or {}
	if state == 'finished' then
		return t.finished or ''
	elseif state == 'open' then
		return t.open or ''
	end
	return t[phase or ''] or tostring(phase or '')
end

-- Best-of per stage, as lines (tournament.bestof.text.*).
function T.bestOfLines(options)
	local o = options or {}
	local b = ti().bestof.text or {}
	local lines = {}
	if tonumber(o.best_of) ~= nil then
		table.insert(lines, fmt(b.all, o.best_of))
	else
		table.insert(lines, b.any or '')
	end
	if tonumber(o.pools_best_of) ~= nil then
		table.insert(lines, fmt(b.pools, o.pools_best_of))
	end
	if (tonumber(o.top_size) or 0) > 0 and tonumber(o.top_best_of) ~= nil then
		table.insert(lines, fmt(b.top, o.top_size, o.top_best_of))
	end
	return lines
end

-- The event's match rules as lines (lobby.f_ruleText), in the match
-- settings' order.
T.ruleOrder = {'rounds', 'time', 'life', 'game_speed', 'max_draw_games', 'auto_guard', 'guard_break', 'dizzy', 'red_life'}
local ruleItem = {rounds = 'rounds', time = 'time', life = 'life', game_speed = 'speed', max_draw_games = 'draws',
	auto_guard = 'autoguard', guard_break = 'guardbreak', dizzy = 'dizzy', red_life = 'redlife'}

function T.ruleLines(rules)
	local lines = {}
	local names = (info().matchsettings and info().matchsettings.menu and info().matchsettings.menu.itemname) or {}
	for _, key in ipairs(T.ruleOrder) do
		local v = type(rules) == 'table' and rules[key] or nil
		if v ~= nil then
			local name = names[ruleItem[key]] or key
			table.insert(lines, name .. '  ' .. lobby.f_ruleText(key, v))
		end
	end
	return lines
end

-- The rules on one line (the list's detail and a setup's call).
function T.rulesSummary(rules)
	local parts = {}
	for _, line in ipairs(T.ruleLines(rules)) do
		table.insert(parts, line)
	end
	return table.concat(parts, ', ')
end

-- A setup's name, or SETUP n when it has none. An online set's place
-- ({online = true} without a setup id, or a board row whose setup is that)
-- is tournament.online.setup.text (ONLINE). A setup's own online field
-- says whether it polls, so it is not read here.
function T.onlineMark(s)
	return type(s) == 'table' and ((s.online == true and s.id == nil) or (type(s.setup) == 'table' and s.setup.online == true))
end

function T.setupLabel(s)
	if type(s) ~= 'table' then
		return ''
	end
	if T.onlineMark(s) then
		return ((ti().online or {}).setup or {}).text or ''
	end
	if type(s.name) == 'string' and s.name ~= '' then
		return s.name
	end
	return fmt((ti().organiser.valuename or {}).number, tonumber(s.number) or 0)
end

local function message(key)
	local m = info().message or {}
	return m[key] or key
end

-- A hidden opponent's name (a redraw event's draw before the call).
function T.hiddenText()
	return (ti().hidden or {}).text or '???'
end

-- ---------------------------------------------------------------------------
-- Start times (phase 4)
--
-- A start time is the server's Unix time (starts_at). The screens show it
-- in the player's own zone, at the offset nakama.localOffset gives (the
-- device zone's UTC offset at that time, which time.Local or, on Android,
-- the device's named zone knows), and count down to it from the server's
-- clock (T.serverNow), so a device whose clock or zone is wrong still
-- shows the right time left. The dates are worked out here in plain Lua
-- (days from the civil date and back), not with os.date and os.time,
-- whose %a, %x and local time are not to be trusted in every engine.

-- The device zone's UTC offset in seconds at epoch (0 without the
-- binding).
function T.localOffset(epoch)
	if nakama == nil or nakama.localOffset == nil then
		return 0
	end
	local ok, off = pcall(nakama.localOffset, math.floor(tonumber(epoch) or 0))
	return ok and tonumber(off) or 0
end

-- The server's Unix time now: the last answer's now plus the time since
-- it came (nil before an answer carried one).
function T.serverNow()
	if T.clock == nil then
		return nil
	end
	return T.clock.now + (now() - T.clock.at)
end

-- Seconds from now to x.starts_at (x: a view, a list row), by the
-- server's clock; x.starts_in (the seconds the answer gave) when no answer
-- carried the clock. nil without a start time.
function T.secondsTo(x)
	if type(x) ~= 'table' or tonumber(x.starts_at) == nil or tonumber(x.starts_at) <= 0 then
		return nil
	end
	local n = T.serverNow()
	if n ~= nil then
		return tonumber(x.starts_at) - n
	end
	return tonumber(x.starts_in)
end

-- Days since 1970-01-01 of the civil date y-m-d (any d: day 0 or 32
-- rolls into the month next to it), and back (Howard Hinnant's
-- algorithms).
local function daysFromCivil(y, m, d)
	if m <= 2 then
		y = y - 1
	end
	local era = math.floor(y / 400)
	local yoe = y - era * 400
	local mp = (m + 9) % 12
	local doy = math.floor((153 * mp + 2) / 5) + d - 1
	local doe = yoe * 365 + math.floor(yoe / 4) - math.floor(yoe / 100) + doy
	return era * 146097 + doe - 719468
end

local function civilFromDays(z)
	z = z + 719468
	local era = math.floor(z / 146097)
	local doe = z - era * 146097
	local yoe = math.floor((doe - math.floor(doe / 1460) + math.floor(doe / 36524) - math.floor(doe / 146096)) / 365)
	local doy = doe - (365 * yoe + math.floor(yoe / 4) - math.floor(yoe / 100))
	local mp = math.floor((5 * doy + 2) / 153)
	local d = doy - math.floor((153 * mp + 2) / 5) + 1
	local m = mp < 10 and mp + 3 or mp - 9
	local y = yoe + era * 400
	if m <= 2 then
		y = y + 1
	end
	return y, m, d
end

-- The local date and time of epoch: {year, month, day, hour, min, sec,
-- wday (1: Sunday), days (days since 1970-01-01, local)}.
function T.timeFields(epoch)
	local e = math.floor(tonumber(epoch) or 0)
	local l = e + T.localOffset(e)
	local days = math.floor(l / 86400)
	local secs = l - days * 86400
	local y, m, d = civilFromDays(days)
	return {year = y, month = m, day = d, hour = math.floor(secs / 3600), min = math.floor(secs % 3600 / 60), sec = secs % 60,
		wday = (days + 4) % 7 + 1, days = days}
end

-- The Unix time of the local date and time y-m-d hh:mi (d and hh may
-- run over: day 32, hour 24). The offset is taken at the time it gives
-- and once more there, which settles a time near a DST change.
function T.epochOf(y, m, d, hh, mi)
	local u = daysFromCivil(y, m, d) * 86400 + (hh or 0) * 3600 + (mi or 0) * 60
	local e = u - T.localOffset(u)
	return u - T.localOffset(e)
end

-- fmt (tournament.time.text.date, short, day) with the tokens {wd} {d}
-- {mon} {hh} {mi} {yyyy} filled from f (T.timeFields); the names come
-- from tournament.time.text.wday1..7 and mon1..12.
function T.timeText(format, f)
	local tt = (ti().time or {}).text or {}
	local values = {
		wd = tt['wday' .. f.wday] or '', d = tostring(f.day), mon = tt['mon' .. f.month] or tostring(f.month),
		hh = string.format('%02d', f.hour), mi = string.format('%02d', f.min), yyyy = tostring(f.year),
	}
	return (string.gsub(format or '', '{(%w+)}', function(k)
		return values[k]
	end))
end

-- The time left to a start, secs from now: IN 2D 5H, IN 3H 05M, IN 12
-- MIN (rounded up), then STARTING from the start time to an hour after
-- it, and LATE after that (tournament.time.text.days, hours, minutes,
-- due, late).
function T.timeLeft(secs)
	local tt = (ti().time or {}).text or {}
	secs = tonumber(secs) or 0
	if secs > 86400 then
		return fmt(tt.days, math.floor(secs / 86400), math.floor(secs % 86400 / 3600))
	elseif secs > 3600 then
		return fmt(tt.hours, math.floor(secs / 3600), math.floor(secs % 3600 / 60))
	elseif secs > 0 then
		return fmt(tt.minutes, math.ceil(secs / 60))
	elseif secs > -3600 then
		return tt.due or ''
	end
	return tt.late or ''
end

-- x's start time in full (tournament.time.text.date), with the time
-- left after it; '' without a start time.
function T.whenText(x)
	local secs = T.secondsTo(x)
	if secs == nil then
		return ''
	end
	local text = T.timeText(((ti().time or {}).text or {}).date, T.timeFields(x.starts_at))
	local left = T.timeLeft(secs)
	if left ~= '' then
		text = text .. '  ' .. left
	end
	return text
end

-- x's start time short: the time left within a day of it (and after
-- it), the date (tournament.time.text.short) further ahead.
function T.whenShort(x)
	local secs = T.secondsTo(x)
	if secs == nil then
		return ''
	end
	if secs <= 86400 then
		return T.timeLeft(secs)
	end
	return T.timeText(((ti().time or {}).text or {}).short, T.timeFields(x.starts_at))
end

-- ---------------------------------------------------------------------------
-- Screens: shared parts

local function frame(draw)
	ui.drawBackground()
	draw()
	ui.drawForeground()
	refresh()
end

local function warn(text)
	ui.warn(text)
end

-- The server refuses START (code 9) while the event's host has another
-- tournament running (phase 4); it is the only code 9 refusal that starts
-- with these words. Other code 9 refusals show the server's own text.
T.runningDenied = 'You already have a tournament running'

-- The starts of the server's own NOT_FOUND (code 5) refusals: a record
-- that is gone (No such series, tournament, set or setup) or an account
-- that is not in the event. Any other code 5 is Nakama's answer for an RPC
-- the server does not have (its tournament modules are not loaded), shown
-- as message.tournamentoff, as is code 12.
T.notFoundTexts = {'No such ', 'No entrant of this tournament', 'You are not in this tournament',
	'This account is not a setup', 'requests '}

function T.serverRefusal(err)
	if type(err) ~= 'string' then
		return false
	end
	for _, prefix in ipairs(T.notFoundTexts) do
		if err:sub(1, #prefix) == prefix then
			return true
		end
	end
	return false
end

-- A series that is gone (deleted while a screen showed it).
function T.seriesGone(err, code)
	return code == 5 and type(err) == 'string' and err:sub(1, 14) == 'No such series'
end

-- The text of a refusal (err, code). opts.host false: the player is not
-- the event's host (an admin), so a running refusal names the host's
-- event (message.tournamenthostrunning, %s) rather than saying "your".
local function serverError(err, code, opts)
	if code == 12 or (code == 5 and not T.serverRefusal(err)) then
		return message('tournamentoff')
	end
	if code == 9 and type(err) == 'string' and string.find(err, T.runningDenied, 1, true) ~= nil then
		if type(opts) == 'table' and opts.host == false then
			local m = (info().message or {}).tournamenthostrunning
			local name = string.match(err, '%((.*)%)')
			if m ~= nil and name ~= nil then
				return fmt(m, name)
			end
			return tostring(err)
		end
		return message('tournamentrunning')
	end
	return tostring(err or '')
end

T.serverError = serverError

-- A yes/no question (tournament.ask.text.<key>); choices are other answers
-- (their texts tournament.ask.text.<choice>). Starts on the last choice
-- (no); cancel answers 'no'. drawBehind draws the screen behind it.
function T.f_ask(key, choices, drawBehind)
	choices = choices or {'yes', 'no'}
	local a = ti().ask
	local m = menuKeys()
	local sel = #choices
	local guard = T.inputGuardFrames
	resetKey()
	while true do
		if guard > 0 then
			guard = guard - 1
		elseif ui.cancelPressed(m) then
			ui.snd(info().cancel.snd)
			return 'no'
		elseif pressedKeys(m.next.key) then
			sel = sel % #choices + 1
			ui.snd(info().cursor.move.snd)
		elseif pressedKeys(m.previous.key) then
			sel = (sel - 2) % #choices + 1
			ui.snd(info().cursor.move.snd)
		elseif pressedKeys(m.done.key) then
			ui.snd(info().cursor.done.snd)
			resetKey()
			return choices[sel]
		end
		frame(function()
			if drawBehind ~= nil then
				drawBehind()
			end
			if a.overlay ~= nil and a.overlay.RectData ~= nil then
				rectDraw(a.overlay.RectData)
			end
			local texts = a.text or {}
			ui.drawText(a, texts[key] or key)
			local it = a.item
			for i, c in ipairs(choices) do
				local el = i == sel and it.active or it
				local x = it.offset[1] - el.offset[1] + (i - 1) * it.spacing[1]
				local y = it.offset[2] - el.offset[2] + (i - 1) * it.spacing[2]
				ui.drawText(el, texts[c] or c, x, y)
			end
		end)
	end
end

-- A list screen in the settings.* style (the organiser's screens, the
-- event settings and NEW TOURNAMENT): o.items() returns {name, text,
-- value} rows, read again when o.tick() returns true (new data) or after
-- o.select(name), which returns 'back' to close the screen, 'done' to
-- close it with true, or nil. There are no left/right keys: confirm acts.
-- o.title, o.info(name). o.start: the item the cursor starts on (by
-- name; the first item without it or when there is none such).
function T.f_listScreen(o)
	local si = info().settings
	local menu = copy(si.menu)
	menu.add, menu.subtract = {}, {}
	local keys = menuKeys()
	menu.next, menu.previous = keys.next, keys.previous
	menu.done, menu.cancel = keys.done, keys.cancel
	local m = ui.newMenu(menu)
	local function rebuild()
		local rows = o.items()
		menu.itemname, menu.itemname_order = {}, {}
		local values = {}
		for _, r in ipairs(rows) do
			menu.itemname[r.name] = r.text
			table.insert(menu.itemname_order, r.name)
			values[r.name] = r.value
		end
		ui.setMenuItems(m, ui.menuItems(menu))
		for _, it in ipairs(m.items) do
			it.vardisplay = values[it.itemname]
		end
	end
	rebuild()
	if o.start ~= nil and ui.selectMenuItem ~= nil then
		ui.selectMenuItem(m, o.start)
	end
	main.f_menuSnap(m.sec)
	local guard = T.inputGuardFrames
	resetKey()
	while true do
		if o.tick ~= nil then
			local r = o.tick()
			if r == 'close' then
				return nil
			elseif r then
				rebuild()
			end
		end
		local name = m.items[m.item] and m.items[m.item].itemname or ''
		if guard > 0 then
			guard = guard - 1
		elseif ui.cancelPressed(keys) then
			ui.snd(info().cancel.snd)
			return nil
		elseif o.extra ~= nil and pressedKeys(keys.extra.key) then
			if o.extra(name) then
				rebuild()
			end
		elseif pressedKeys(keys.done.key) then
			ui.snd(info().cursor.done.snd)
			local r = o.select(name)
			if r == 'back' then
				return nil
			elseif r == 'done' then
				return true
			end
			rebuild()
			guard = T.inputGuardFrames
		else
			ui.menuMove(m)
		end
		frame(function()
			ui.drawPanels(si.panel)
			ui.drawText(si.title, o.title or '')
			ui.menuDraw(m)
			local n = m.items[m.item] and m.items[m.item].itemname or ''
			ui.drawText(si.info, o.info ~= nil and o.info(n) or '')
		end)
	end
end

-- The player's entrant in a view, and entrants by id.
local function entrantsById(view)
	local by = {}
	for _, e in ipairs(view and view.entrants or {}) do
		by[e.id] = e
	end
	return by
end

local function nameOf(by, id)
	local e = id and by[id]
	return e and e.name or ''
end

-- ---------------------------------------------------------------------------
-- The list of tournaments

local stateOrder = {running = 1, open = 2, finished = 3}

-- A row's group in the list: running, open with a start time, open
-- without one, finished.
local function listGroup(x)
	local g = stateOrder[x.state] or 4
	if g == 1 then
		return 1
	elseif g == 2 then
		return (tonumber(x.starts_at) or 0) > 0 and 2 or 3
	end
	return g + 1
end

-- The list's rows from a list answer: running first, then open events
-- with a start time (the soonest first), open events without one, then
-- finished ones (the newest first in the other groups).
function T.listRows(answer)
	local rows = {}
	for _, x in ipairs(type(answer) == 'table' and answer.tournaments or {}) do
		if type(x) == 'table' and type(x.id) == 'string' then
			table.insert(rows, x)
		end
	end
	table.sort(rows, function(a, b)
		local sa, sb = listGroup(a), listGroup(b)
		if sa ~= sb then
			return sa < sb
		end
		if sa == 2 and tonumber(a.starts_at) ~= tonumber(b.starts_at) then
			return tonumber(a.starts_at) < tonumber(b.starts_at)
		end
		local ua, ub = tonumber(a.updated or a.created) or 0, tonumber(b.updated or b.created) or 0
		if ua ~= ub then
			return ua > ub
		end
		return a.id < b.id
	end)
	return rows
end

-- A list row's state line: YOU ARE IN when the player is in it, else
-- CHECK-IN while check-in is open (when the list knows it), else, for an
-- open event with a start time, the time left within a day of it or its
-- date further ahead (T.whenShort), else its state.
local function rowState(r)
	local st = ti().list.state.text or {}
	if r.you ~= nil and st.you ~= nil and r.state ~= 'finished' then
		return st.you
	end
	if r.state == 'open' and r.checkin == true then
		return st.checkin or ''
	end
	if r.state == 'open' then
		local when = T.whenShort(r)
		if when ~= '' then
			return when
		end
	end
	return st[r.state or ''] or ''
end

T.rowState = rowState

-- The rows above the tournaments: NEW TOURNAMENT (when the game has the
-- create screen) and, under it, SERIES (on a server with series, phase 4,
-- when the game has the series screens).
function T.listHead()
	local head = {}
	if T.f_create ~= nil then
		table.insert(head, 'new')
	end
	if T.f_seriesList ~= nil and type(T.features) == 'table' and T.features.series == true then
		table.insert(head, 'series')
	end
	return head
end

local function drawList(rows, sel, top, filter, head, detail)
	local tr = ti()
	local li = tr.list
	ui.drawPanels(tr.panel)
	ui.drawText(tr.title, tr.title.text)
	ui.drawText(tr.count, fmt(tr.count.text, #rows))
	ui.drawText(tr.filter, (tr.filter.text or {})[filter] or '')
	local visible = math.max(1, li.visibleitems or 6)
	ui.drawBox(li.box, li.pos[1], li.pos[2])
	local total = #rows + #head
	if total == 0 then
		ui.drawText(li.empty, li.empty.text, li.pos[1], li.pos[2])
	end
	for row = 1, visible do
		local i = top + row - 1
		if i > total then
			break
		end
		local x = li.pos[1] + (row - 1) * li.spacing[1]
		local y = li.pos[2] + (row - 1) * li.spacing[2]
		local rowEl = i == sel and li.active or li.row
		ui.drawElement(rowEl, x, y, '')
		if head[i] == 'new' then
			ui.drawText(li.new, li.new.text, x, y)
		elseif head[i] == 'series' then
			local el = li.series ~= nil and li.series or li.new
			ui.drawText(el, li.series ~= nil and li.series.text or 'SERIES', x, y)
		else
			local r = rows[i - #head]
			local c = rowEl.box.coords
			local window = rowEl.box.visible and {x + c[1], y + c[2], x + c[3], y + c[4] + 1} or nil
			ui.drawText(li.name, fmt(li.name.text, r.name or ''), x, y, window)
			ui.drawText(li.format, fmt(li.format.text, formatText(r.format)), x, y, window)
			ui.drawText(li.entrants, fmt(li.entrants.text, tonumber(r.entrants) or 0), x, y)
			ui.drawText(li.state, rowState(r), x, y)
		end
	end
	if top > 1 and li.arrow.up.AnimData ~= nil then
		main.f_animPosDraw(li.arrow.up.AnimData)
	end
	if top + visible - 1 < total and li.arrow.down.AnimData ~= nil then
		main.f_animPosDraw(li.arrow.down.AnimData)
	end
	local r = rows[sel - #head]
	if r ~= nil then
		local d = tr.detail
		local x, y = d.pos[1], d.pos[2]
		ui.drawBox(d.box, x, y)
		local c = d.box.coords
		local window = d.box.visible and {x + c[1], y + c[2], x + c[3], y + c[4] + 1} or nil
		ui.drawText(d.name, fmt(d.name.text, r.name or ''), x, y, window)
		ui.drawText(d.format, fmt(d.format.text, formatText(r.format) .. '  ' .. phaseText(r.state, r.phase)), x, y, window)
		ui.drawText(d.you, (d.you.text or {})[r.you or ''] or '', x, y, window)
		-- The start time of an open event and the series (phase 4), from
		-- the row, or from the details once they came.
		local dx = (detail ~= nil and detail.id == r.id) and detail or r
		if d.when ~= nil and r.state == 'open' then
			ui.drawText(d.when, fmt(d.when.text, T.whenText(dx)), x, y, window)
		end
		local series = dx.series_name or r.series_name
		if d.series ~= nil and type(series) == 'string' and series ~= '' then
			ui.drawText(d.series, fmt(d.series.text, series), x, y, window)
		end
		if detail ~= nil and detail.id == r.id then
			ui.drawText(d.rules, fmt(d.rules.text, table.concat(T.ruleLines(detail.rules), '\n')), x, y, window)
			ui.drawText(d.bestof, fmt(d.bestof.text, table.concat(T.bestOfLines(detail.options), '\n')), x, y, window)
		end
	end
end

-- The list's filters, in the order the extra key cycles them: all, the
-- player's own (mine), and open or running events (upcoming, only on a
-- server with start times: an older one would ignore the filter).
function T.nextFilter(filter)
	if filter == 'all' then
		return 'mine'
	elseif filter == 'mine' and type(T.features) == 'table' and T.features.schedule then
		return 'upcoming'
	end
	return 'all'
end

-- The list's payload for filter.
function T.listPayload(filter)
	local payload = {state = 'all', limit = 100}
	if filter == 'mine' then
		payload.mine = true
	elseif filter == 'upcoming' then
		payload.upcoming = true
	end
	return payload
end

-- Takes what a list answer says of the server: its features and the
-- rules a new event gets (T.features, T.defaults); an answer without them
-- (an older server, or one without ranked rules) clears them.
function T.noteList(answer)
	T.features = type(answer.features) == 'table' and answer.features or nil
	if type(answer.default_rules) == 'table' or tonumber(answer.default_best_of) ~= nil then
		T.defaults = {rules = type(answer.default_rules) == 'table' and answer.default_rules or nil,
			best_of = tonumber(answer.default_best_of)}
	else
		T.defaults = nil
	end
end

-- The list screen. Returns when the player backs out.
--
-- What load changes is kept in st, a table, not in locals: gopher-lua
-- closes every open upvalue whenever an error is raised, even one a pcall
-- catches (a screenpack text that is no format for ui.fmt, a file that is
-- not there), after which load would no longer share the loop's locals
-- (it kept reading the first filter, and the loop never saw the rows a
-- reload gave: TestTournamentListFilters). A table's fields stay shared.
function T.f_list()
	local st = {filter = 'all', rows = {}, details = {}, detailFor = nil}
	local sel, top = 1, 1
	local detail = nil
	local detailWait = 0
	-- Details by tournament id (st.details), read once per load of the
	-- list.
	local function load()
		local answer, err, code = T.call('list', T.listPayload(st.filter), function()
			drawList(st.rows, sel, top, st.filter, T.listHead(), detail)
		end, 'tournaments')
		if answer == nil then
			if err ~= 'cancel' then
				warn(serverError(err, code))
			end
			return false
		end
		T.noteList(answer)
		st.rows = T.listRows(answer)
		st.details = {}
		st.detailFor = nil
		return true
	end
	if not load() then
		return
	end
	local guard = T.inputGuardFrames
	local conn = {}
	local m = menuKeys()
	local li = ti().list
	local nextKeys = hasKeys(li.next.key) and li.next.key or m.next.key
	local previousKeys = hasKeys(li.previous.key) and li.previous.key or m.previous.key
	while true do
		local rows = st.rows
		-- NEW TOURNAMENT and SERIES (once the list said the server has
		-- series).
		local head = T.listHead()
		local visible = math.max(1, li.visibleitems or 6)
		local total = #rows + #head
		if not T.f_keepConnected(conn) then
			warn(online.f_reasonText('service'))
			return
		end
		-- The highlighted tournament's rules and best-of: a get, once per
		-- tournament, after the row stayed highlighted T.detailDelayFrames.
		local r = rows[sel - #head]
		local rid = r and r.id or nil
		if rid ~= st.detailFor then
			st.detailFor = rid
			detailWait = T.detailDelayFrames
		end
		if rid ~= nil and st.details[rid] ~= nil then
			detail = st.details[rid]
		elseif rid ~= nil then
			if detailWait > 0 then
				detailWait = detailWait - 1
			elseif detailWait == 0 then
				detailWait = -1
				T.request('detail', 'get', {id = rid})
			end
		end
		local answer = T.response('detail')
		if answer ~= nil and answer.id ~= nil then
			st.details[answer.id] = answer
			detail = answer
		end
		if guard > 0 then
			guard = guard - 1
		elseif ui.cancelPressed(m) then
			ui.snd(info().cancel.snd)
			return
		elseif pressedKeys(m.extra.key) then
			st.filter = T.nextFilter(st.filter)
			ui.snd(info().cursor.move.snd)
			sel, top = 1, 1
			if not load() then
				return
			end
			guard = T.inputGuardFrames
		elseif pressedKeys(nextKeys) then
			if sel < total then
				sel = sel + 1
				ui.snd(info().cursor.move.snd)
			end
		elseif pressedKeys(previousKeys) then
			if sel > 1 then
				sel = sel - 1
				ui.snd(info().cursor.move.snd)
			end
		elseif pressedKeys(m.done.key) and total > 0 then
			ui.snd(info().cursor.done.snd)
			local id
			if head[sel] == 'new' then
				id = T.f_create()
			elseif head[sel] == 'series' then
				T.f_seriesList()
			elseif r ~= nil then
				id = r.id
			end
			if id ~= nil then
				T.f_prefs().last_id = id
				T.f_savePrefs()
				T.f_event(id)
			end
			if not status().connected or not load() then
				return
			end
			guard = T.inputGuardFrames
		end
		rows = st.rows
		head = T.listHead()
		total = #rows + #head
		if sel > total then
			sel = math.max(1, total)
		end
		if sel < top then
			top = sel
		elseif sel > top + visible - 1 then
			top = sel - visible + 1
		end
		frame(function()
			drawList(rows, sel, top, st.filter, head, detail)
		end)
	end
end

-- ---------------------------------------------------------------------------
-- The event screen

-- The player's online call in floor (the player's floor answer), or nil.
function T.onlineCall(floor)
	local c = type(floor) == 'table' and floor.call or nil
	if type(c) == 'table' and c.online == true then
		return c
	end
	return nil
end

-- Whether the opponent's claim of the player's online set waits for this
-- player: CONFIRM or REPORT A PROBLEM.
function T.claimWaiting(floor)
	local cl = type(floor) == 'table' and floor.claim or nil
	return T.onlineCall(floor) ~= nil and type(cl) == 'table' and cl.theirs ~= nil and cl.mine == nil
end

-- The event menu's items that apply (tournament.menu.itemname.* names) for
-- view (the get answer) and floor (the player's floor answer): a set of
-- names.
function T.eventItems(view, floor)
	view = view or {}
	floor = floor or {}
	local you = type(floor.you) == 'table' and floor.you or nil
	local linked = view.you ~= nil or (you ~= nil and you.entrant ~= nil)
	local requested = view.requested == true or (you ~= nil and you.requested == true)
	local open = view.state == 'open'
	local signup = type(view.options) == 'table' and view.options.signup or 'closed'
	if type(floor.signup) == 'table' and floor.signup.mode ~= nil then
		signup = floor.signup.mode
	end
	local checkedIn = you ~= nil and you.checked_in == true
	if not checkedIn and view.you ~= nil then
		for _, e in ipairs(view.entrants or {}) do
			if e.id == view.you and e.checked_in then
				checkedIn = true
			end
		end
	end
	local checkinOpen = type(view.checkin) == 'table' and view.checkin.open == true
	if type(floor.checkin) == 'table' and floor.checkin.open ~= nil then
		checkinOpen = floor.checkin.open == true
	end
	local claim = T.claimWaiting(floor)
	return {
		confirmclaim = claim,
		problem = claim,
		signup = open and signup ~= 'closed' and not linked and not requested,
		leave = open and ((you ~= nil and you.self == true) or requested),
		checkin = linked and checkinOpen and not checkedIn and open,
		sets = true,
		standings = true,
		bracket = true,
		-- The series the event counts toward (phase 4), in a game that has
		-- the series screen.
		series = T.f_series ~= nil and type(view.series) == 'string' and view.series ~= ''
			and type(view.series_name) == 'string' and view.series_name ~= '',
		rules = true,
		setup = view.state ~= 'finished',
		board = true,
		organiser = view.organiser == true,
		back = true,
	}
end

-- The status line's key and argument for view and floor ('online': the
-- player's online call, not started yet). An open event with a start time
-- says when it starts (scheduled: the time left within a day of it, else
-- its start time in full) to a player who is in it or watches, until
-- check-in opens; once its start time has passed (nothing starts by
-- itself) it says so (due: STARTING or LATE, as tournament.time.text).
function T.eventStatus(view, floor)
	view = view or {}
	floor = floor or {}
	local you = type(floor.you) == 'table' and floor.you or {}
	if view.state == 'finished' then
		local first = type(view.standings) == 'table' and view.standings[1] or nil
		return 'finished', first and first.name or ''
	end
	local checkinOpen = type(view.checkin) == 'table' and view.checkin.open == true
	local secs = view.state == 'open' and not checkinOpen and T.secondsTo(view) or nil
	local scheduled, schedKey = nil, 'scheduled'
	if secs ~= nil then
		if secs <= 0 then
			scheduled, schedKey = T.timeLeft(secs), 'due'
		elseif secs <= 86400 then
			scheduled = T.timeLeft(secs)
		else
			scheduled = T.timeText(((ti().time or {}).text or {}).date, T.timeFields(view.starts_at))
		end
	end
	if type(floor.call) == 'table' then
		if floor.call.state == 'playing' then
			return 'playing'
		end
		if floor.call.online then
			return 'online'
		end
		return 'called', T.setupLabel(floor.call.setup)
	end
	if you.requested then
		return 'requested'
	end
	if you.entrant == nil and view.you == nil then
		-- SIGN UP TO PLAY only while players can sign up; otherwise this
		-- account watches.
		local o = type(view.options) == 'table' and view.options or {}
		if view.state == 'open' and o.signup ~= nil and o.signup ~= 'closed' then
			return 'notentered'
		end
		if scheduled ~= nil then
			return schedKey, scheduled
		end
		return 'watching'
	end
	if you.eliminated then
		return 'eliminated'
	end
	if view.state == 'open' then
		if you.checked_in then
			return 'checkedin'
		elseif checkinOpen then
			return 'checkin'
		elseif scheduled ~= nil then
			return schedKey, scheduled
		end
	end
	return 'waiting'
end

-- The next set panel's lines: {round, opponent, line}. A hidden opponent
-- (hide_opponents) shows as tournament.hidden.text.
function T.nextSetLines(floor)
	local n = ti().event.next.text or {}
	floor = floor or {}
	local you = type(floor.you) == 'table' and floor.you or {}
	local c = floor.call
	if type(c) == 'table' then
		local line = fmt(n.called, T.setupLabel(c.setup))
		if c.online then
			line = ''
		end
		return {set = c.set, round = T.roundText(c.round), opponent = c.opponent and c.opponent.name or '', line = line}
	end
	if you.eliminated then
		if tonumber(you.place) == 1 then
			return {line = n.champion or ''}
		end
		return {line = fmt(n.eliminated, tonumber(you.place) or 0)}
	end
	local x = floor.next
	if type(x) == 'table' then
		local line
		if x.status == 'ready' and tonumber(x.ahead) ~= nil then
			line = fmt(n.ahead, tonumber(x.ahead))
		elseif x.opponent == nil and not x.hidden then
			line = fmt(n.waiting, x.set or '')
		else
			line = ''
		end
		local opponent = x.opponent and x.opponent.name or ''
		if x.hidden then
			opponent = T.hiddenText()
		end
		return {set = x.set, round = T.roundText(x.round), opponent = opponent, line = line}
	end
	if you.entrant ~= nil and you.place ~= nil and tonumber(you.place) == 1 then
		return {line = n.champion or ''}
	end
	return {line = you.entrant ~= nil and (n.none or '') or ''}
end

-- A claim's line for this player: the games of the claimer first.
local function claimLine(text, games)
	if games == nil then
		return (string.gsub(text or '', '%s*%%d%-%%d', ''))
	end
	return fmt(text, games[1], games[2])
end

-- The online call panel's lines for floor (the player's floor answer), or
-- nil when the player has no online call: {title, round, opponent, lines},
-- each line {group ('online' or 'claim'), key, text}, drawn with
-- tournament.<group>.<key>. st is this game's state of the call: joining
-- (T.f_playOnline is joining it), failed (its last session did not
-- start), played (this game played its session) and polled (seconds since
-- floor came, for the no-show countdown).
function T.onlinePanel(floor, st)
	local c = T.onlineCall(floor)
	if c == nil then
		return nil
	end
	st = st or {}
	local on = ti().online or {}
	local cl = ti().claim or {}
	local nx = ti().event.next
	local function text(group, key)
		local el = (group == 'online' and on or cl)[key]
		return type(el) == 'table' and el.text or ''
	end
	local opponent = type(c.opponent) == 'table' and c.opponent.name or ''
	local round = T.roundText(c.round)
	local bo = tonumber(c.best_of)
	if bo ~= nil then
		round = round .. '  ' .. fmt((ti().bestof.text or {}).all, bo)
	end
	local p = {title = (on.title or {}).text or '', round = fmt(nx.round.text, c.set or '', round),
		opponent = opponent ~= '' and fmt(nx.opponent.text, opponent) or '', lines = {}}
	local function add(group, key, value)
		table.insert(p.lines, {group = group, key = key, text = value or text(group, key)})
	end
	local here = type(c.here) == 'table' and c.here or {}
	local claim = type(floor.claim) == 'table' and floor.claim or {}
	local side = c.side == 'b' and 'b' or 'a'
	local other = side == 'a' and 'b' or 'a'
	local idx = {a = 1, b = 2}
	if claim.theirs ~= nil and claim.mine == nil then
		local th = claim.theirs
		local games = nil
		if type(th.scores) == 'table' and th.scores[1] ~= nil then
			games = {tonumber(th.scores[idx[other]]) or 0, tonumber(th.scores[idx[side]]) or 0}
		end
		local key = th.winner == other and 'theirs' or 'theirslost'
		add('claim', key, claimLine(text('claim', key), games))
		if tonumber(claim.confirm_in) ~= nil then
			add('claim', 'counts', fmt(text('claim', 'counts'), math.max(0, math.floor(tonumber(claim.confirm_in)))))
		end
		return p
	end
	if claim.mine ~= nil or st.played then
		add('claim', 'waiting')
		return p
	end
	if st.joining or (c.session ~= nil and here.mine) then
		add('online', 'joining')
	elseif st.failed and not here.mine then
		add('online', 'failed')
	elseif here.mine and here.theirs then
		add('online', 'here')
	elseif here.mine then
		add('online', 'waiting', fmt(text('online', 'waiting'), opponent))
	else
		add('online', 'ready')
	end
	-- The no-show countdown while a player is not ready. After a session
	-- failed the server's timer started again, which the floor does not
	-- show: no countdown then.
	local limit = tonumber(c.noshow_seconds) or 0
	if c.state == 'called' and limit > 0 and not (here.mine and here.theirs) and (tonumber(c.attempts) or 0) == 0 then
		local left = math.max(0, math.floor(limit - (tonumber(c.waited) or 0) - (tonumber(st.polled) or 0)))
		add('online', 'late', fmt(text('online', 'late'), math.floor(left / 60), left % 60))
	end
	return p
end

local function drawOnlinePanel(p)
	local nx = ti().event.next
	local x, y = nx.pos[1], nx.pos[2]
	ui.drawElement(nx.bg, x, y, '')
	ui.drawText((ti().online or {}).title, p.title, x, y)
	ui.drawText(nx.round, p.round, x, y)
	if p.opponent ~= '' then
		ui.drawText(nx.opponent, p.opponent, x, y)
	end
	for _, l in ipairs(p.lines) do
		local el = (ti()[l.group] or {})[l.key]
		if el ~= nil then
			ui.drawText(el, l.text, x, y)
		end
	end
end

local function drawEvent(m, view, floor, st)
	local tr = ti()
	local ev = tr.event
	ui.drawPanels(ev.panel)
	if view ~= nil then
		ui.drawText(ev.name, fmt(ev.name.text, view.name or ''))
		ui.drawText(ev.phase, fmt(ev.phase.text, formatText(view.format), phaseText(view.state, view.phase)))
		-- The start time under the phase while the event is open with one.
		if ev.when ~= nil and view.state == 'open' and T.secondsTo(view) ~= nil then
			ui.drawText(ev.when, fmt(ev.when.text, T.whenText(view)))
		end
		ui.drawText(ev.entrants, fmt(ev.entrants.text, #(view.entrants or {})))
		local key, arg = T.eventStatus(view, floor)
		local text = (ev.status.text or {})[key]
		if text == nil and key == 'online' then
			text = ((tr.online or {}).title or {}).text
		elseif text == nil and key == 'due' then
			-- A screenpack from before the key: the time left alone.
			text = '%s'
		end
		ui.drawText(ev.status, fmt(text or '', arg or ''))
	end
	local nx = ev.next
	local panel = T.onlinePanel(floor, st)
	local lines = T.nextSetLines(floor)
	if panel ~= nil then
		drawOnlinePanel(panel)
	elseif lines.set ~= nil or (lines.line or '') ~= '' then
		ui.drawElement(nx.bg, nx.pos[1], nx.pos[2], '')
		ui.drawText(nx.title, nx.title.text, nx.pos[1], nx.pos[2])
		if lines.set ~= nil then
			ui.drawText(nx.round, fmt(nx.round.text, lines.set, lines.round or ''), nx.pos[1], nx.pos[2])
			if (lines.opponent or '') ~= '' then
				ui.drawText(nx.opponent, fmt(nx.opponent.text, lines.opponent), nx.pos[1], nx.pos[2])
			end
		end
		ui.drawText(nx.setup, lines.line or '', nx.pos[1], nx.pos[2])
	end
	ui.menuDraw(m)
	local name = m.items[m.item] and m.items[m.item].itemname or ''
	ui.drawText(tr.info, (tr.info.text or {})[name] or '')
end

-- A tournament's view: get, as a poller.
local function viewPoller(id)
	return T.newPoller('get', {id = id}, T.pollSeconds.event, nil)
end

-- Whether this game says READY by itself for an online call: a game
-- launched with -netplay-ai (unattended tests), in a tournament that
-- allows test AI. The server still checks the account (ready answers
-- code 7 when it may not).
function T.autoReady(view)
	local level = online.f_testAI ~= nil and online.f_testAI() or nil
	return level ~= nil and type(view) == 'table' and type(view.options) == 'table' and view.options.test_ai == true
end

-- ready {here} for online call c of tournament id, with this game's test
-- AI level when it has one (sent as a request: its answer comes later).
function T.f_sendReady(id, c, here)
	local p = {id = id, set = c.set, gen = c.gen, here = here}
	local level = online.f_testAI ~= nil and online.f_testAI() or nil
	if here and level ~= nil then
		p.test_ai = level
	end
	return T.request('ready', 'ready', p)
end

-- CONFIRM on the claim panel: this game claims the same result as the
-- opponent. REPORT A PROBLEM (after a yes): the set goes to the organiser
-- (claim {disputed}, naming the other winner). Each shows the answer.
function T.f_answerClaim(id, floor, dispute, draw)
	local c = T.onlineCall(floor)
	local th = type(floor.claim) == 'table' and floor.claim.theirs or nil
	if c == nil or th == nil then
		return nil
	end
	local p = {id = id, set = c.set, gen = c.gen, winner = th.winner, scores = th.scores}
	if dispute then
		p.winner = th.winner == 'a' and 'b' or 'a'
		p.scores = nil
		p.disputed = true
	end
	local a, e, code = T.call('claim', p, draw)
	if a ~= nil then
		local el = (ti().claim or {})[T.claimKey({status = a.result})]
		if el ~= nil and (el.text or '') ~= '' then
			warn(el.text)
		end
	elseif e ~= 'cancel' then
		warn(serverError(e, code))
	end
	return a
end

-- The event screen of tournament id. Returns when the player backs out.
--
-- While the player's online call is live the screen polls every
-- T.pollSeconds.online seconds and shows the online call panel: confirm
-- (any item) toggles READY, the extra key opens RULES, and once the
-- server has made the set's session the game joins it at once
-- (T.f_playOnline). When the opponent's claim waits for this player the
-- panel shows it, with CONFIRM and REPORT A PROBLEM as menu items; the
-- extra key is REPORT A PROBLEM then. The extra key never confirms.
function T.f_event(id)
	local m = ui.newMenu(menuKeys())
	local view, floor = nil, nil
	local claimShown = false
	local function rebuild()
		local shown = T.eventItems(view, floor)
		-- The cursor goes to CONFIRM when the opponent's claim comes.
		if shown.confirmclaim and not claimShown then
			m.items, m.item = {}, 1
		end
		claimShown = shown.confirmclaim == true
		ui.setMenuItems(m, ui.menuItems(menuKeys(), function(name)
			return shown[name] == true
		end))
	end
	local answer, err, code = T.call('get', {id = id}, function() end, 'tournament')
	if answer == nil then
		if err ~= 'cancel' then
			warn(serverError(err, code))
		end
		return
	end
	view = answer
	local vp = viewPoller(id)
	vp.data, vp.since = view, view.since
	vp.at = now() + vp.seconds
	local fp = T.newPoller('floor', {id = id, as = 'player'}, T.pollSeconds.event, id)
	rebuild()
	main.f_menuSnap(m.sec)
	local guard = T.inputGuardFrames
	local conn = {}
	-- This game's state of online calls: sessions it joined, calls whose
	-- session failed, calls whose READY the server refused (test AI), when
	-- it last said READY by itself, and when the floor came.
	local ol = {joined = {}, failed = {}, refused = {}, autoAt = -math.huge, polledAt = now()}
	local function callKey(c)
		return tostring(c.set) .. ':' .. tostring(c.gen)
	end
	local function st()
		local c = T.onlineCall(floor)
		local k = c and callKey(c) or ''
		return {joining = T.onlineJoining ~= nil, failed = ol.failed[k] == true, played = c ~= nil and c.session ~= nil and ol.joined[c.session] == true,
			polled = now() - ol.polledAt}
	end
	local function draw()
		drawEvent(m, view, floor, st())
	end
	local function refreshAll()
		T.pollNow(vp)
		T.pollNow(fp)
	end
	while true do
		if not T.f_keepConnected(conn) then
			warn(online.f_reasonText('service'))
			return
		end
		if conn.reconnected then
			conn.reconnected = false
			refreshAll()
		end
		local changed = false
		if T.pollTick(vp) then
			view = vp.data
			changed = true
		end
		-- 4111: the player's set was called to a setup (an online call
		-- shows in the panel).
		local n = T.notice
		if n ~= nil and n.subject == 'ikemen_tournament_called' and tostring(n.content.id) == id then
			T.notice = nil
			T.pollNow(fp)
			if not n.content.online then
				warn(fmt((ti().event.status.text or {}).called or '', T.setupLabel(n.content.setup)))
				guard = T.inputGuardFrames
			end
		end
		if T.pollTick(fp) then
			floor = fp.data
			ol.polledAt = now()
			-- A nudge for this tournament polls the view too.
			T.pollNow(vp)
			changed = true
		end
		local oc = T.onlineCall(floor)
		fp.seconds = oc ~= nil and T.pollSeconds.online or T.pollSeconds.event
		-- The answer to READY: the call as the server has it now.
		local ra, re, rc, rcame = T.response('ready')
		if rcame then
			if ra ~= nil then
				if type(ra.call) == 'table' and floor ~= nil and oc ~= nil and ra.call.set == oc.set then
					floor.call = ra.call
					ol.polledAt = now()
					changed = true
				end
				T.pollNow(fp)
			elseif rc == 7 and oc ~= nil then
				ol.refused[callKey(oc)] = true
				warn(online.f_reasonText('test_ai_denied'))
				guard = T.inputGuardFrames
			elseif re ~= nil then
				warn(serverError(re, rc))
				guard = T.inputGuardFrames
			end
		end
		oc = T.onlineCall(floor)
		if changed then
			rebuild()
		end
		local here = oc ~= nil and type(oc.here) == 'table' and oc.here or {}
		-- Test AI (-netplay-ai): READY by itself, when allowed.
		if oc ~= nil and oc.state == 'called' and not here.mine and T.autoReady(view) and not ol.refused[callKey(oc)]
			and now() - ol.autoAt >= T.pollSeconds.online then
			ol.autoAt = now()
			-- The account ID for the refusal screen, if the server says no.
			T.f_checkTestAIAllowed()
			T.f_sendReady(id, oc, true)
		end
		-- The set's session is made: join it at once.
		if oc ~= nil and oc.session ~= nil and here.mine and not ol.joined[oc.session] and not T.claimWaiting(floor)
			and not (type(floor.claim) == 'table' and floor.claim.mine ~= nil) then
			ol.joined[oc.session] = true
			local r = T.f_playOnline(id, oc, floor.you, draw)
			if r == 'service' then
				warn(online.f_reasonText('service'))
				return
			elseif r ~= 'played' then
				ol.failed[callKey(oc)] = true
				if r ~= 'cancel' then
					warn(online.f_reasonText(r))
				end
			end
			refreshAll()
			resetKey()
			guard = T.inputGuardFrames
		end
		local name = m.items[m.item] and m.items[m.item].itemname or ''
		local claimPanel = T.claimWaiting(floor)
		if guard > 0 then
			guard = guard - 1
		elseif ui.cancelPressed(menuKeys()) then
			ui.snd(info().cancel.snd)
			return
		elseif oc ~= nil and pressedKeys(menuKeys().extra.key) then
			-- The extra key (an HDBZ taunt) never confirms.
			ui.snd(info().cursor.done.snd)
			if claimPanel then
				if T.f_ask('sendset', nil, draw) == 'yes' then
					T.f_answerClaim(id, floor, true, draw)
				end
			else
				T.f_rules(view)
			end
			refreshAll()
			guard = T.inputGuardFrames
		elseif oc ~= nil and not claimPanel and oc.state == 'called' and pressedKeys(menuKeys().done.key) then
			ui.snd(info().cursor.done.snd)
			ol.failed[callKey(oc)] = nil
			T.f_sendReady(id, oc, not here.mine)
		elseif pressedKeys(menuKeys().done.key) then
			ui.snd(info().cursor.done.snd)
			if name == 'back' then
				return
			elseif name == 'confirmclaim' then
				T.f_answerClaim(id, floor, false, draw)
			elseif name == 'problem' then
				if T.f_ask('sendset', nil, draw) == 'yes' then
					T.f_answerClaim(id, floor, true, draw)
				end
			elseif name == 'signup' then
				local a, e, c = T.call('join', {id = id}, draw)
				if a ~= nil then
					if a.result == 'joined' or a.result == 'already' then
						warn(message('tournamentjoined'))
					elseif a.result == 'requested' then
						warn(message('tournamentrequested'))
					end
				elseif c == 8 then
					warn(message('tournamentfull'))
				elseif c == 9 and type(view.options) == 'table' and view.options.signup == 'closed' then
					warn(message('tournamentclosed'))
				elseif e ~= 'cancel' then
					warn(serverError(e, c))
				end
			elseif name == 'leave' then
				if T.f_ask('leave', nil, draw) == 'yes' then
					local a, e, c = T.call('leave', {id = id}, draw)
					if a == nil and e ~= 'cancel' then
						warn(serverError(e, c))
					end
				end
			elseif name == 'checkin' then
				-- The tag and team this machine keeps (save/tournament.json's
				-- tag and team), when it keeps them.
				local p = {id = id}
				local pr = T.f_prefs()
				if type(pr.tag) == 'string' and pr.tag ~= '' then
					p.tag = pr.tag
				end
				if type(pr.team) == 'string' and pr.team ~= '' then
					p.team = pr.team
				end
				local a, e, c = T.call('checkin', p, draw)
				if a ~= nil then
					view = a
				elseif e ~= 'cancel' then
					warn(serverError(e, c))
				end
			elseif name == 'sets' then
				T.f_sets(id, view)
			elseif name == 'standings' then
				T.f_standings(view)
			elseif name == 'bracket' then
				T.f_bracket(id, view, floor)
			elseif name == 'series' and T.f_series ~= nil then
				T.f_series(view.series)
			elseif name == 'rules' then
				T.f_rules(view)
			elseif name == 'setup' then
				if T.f_ask('setup', nil, draw) == 'yes' then
					T.f_useAsSetup(id)
				end
			elseif name == 'board' then
				T.f_board(id)
			elseif name == 'organiser' then
				-- DELETE in the TO menu: the event is gone, back to the list.
				if T.f_organiser(id) == 'deleted' then
					return
				end
			end
			if not status().connected then
				warn(online.f_reasonText('service'))
				return
			end
			refreshAll()
			guard = T.inputGuardFrames
		else
			ui.menuMove(m)
		end
		frame(draw)
	end
end

-- ---------------------------------------------------------------------------
-- Sets, standings and rules

-- The sets screen's rows for view, by filter ('all', 'ready', 'mine'),
-- with board (the board's floor: what is on the setups). Each row: {set,
-- id, round, p1, p2, state, mine}.
function T.setRows(view, filter, board)
	local by = entrantsById(view)
	local st = ti().sets.state.text or {}
	local onSetup = {}
	for _, c in ipairs(type(board) == 'table' and board.on_setups or {}) do
		onSetup[c.set] = c
	end
	local rows = {}
	for _, s in ipairs(view and view.sets or {}) do
		local mine = view.you ~= nil and (s.a == view.you or s.b == view.you)
		local keep = filter == 'all' or (filter == 'ready' and s.status == 'ready') or (filter == 'mine' and mine)
		if keep and s.kind ~= 'bye' then
			local state
			local c = onSetup[s.id]
			if s.status == 'done' then
				if type(s.scores) == 'table' and s.scores[1] ~= nil then
					state = fmt(st.done, tonumber(s.scores[1]) or 0, tonumber(s.scores[2]) or 0)
				else
					state = fmt(st.won, nameOf(by, s.winner))
				end
			elseif s.status == 'dead' then
				state = st.dead or ''
			elseif s.disputed then
				state = st.disputed or ''
			elseif c ~= nil and c.state == 'playing' then
				state = st.playing or ''
				local games = T.gamesText(c.games)
				if games ~= nil then
					state = state .. ' ' .. games
				end
			elseif c ~= nil then
				state = fmt(st.called, T.setupLabel(c))
			else
				state = st[s.status or ''] or ''
			end
			local p1, p2 = nameOf(by, s.a), nameOf(by, s.b)
			if s.hidden then
				p1, p2 = T.hiddenText(), T.hiddenText()
			end
			table.insert(rows, {set = s, id = s.id, round = T.roundText(s.round_info or s.round), p1 = p1,
				p2 = p2, state = state, mine = mine,
				alert = s.status ~= 'done' and s.status ~= 'dead' and s.disputed == true or nil})
		end
	end
	return rows
end

local function drawRows(title, filterText, rows, sel, top, drawRow, emptyEl, panel)
	local s = ti().sets
	ui.drawPanels(panel)
	ui.drawText(title, title.text)
	if filterText ~= nil then
		ui.drawText(s.filter, filterText)
	end
	local x0, y0 = s.pos[1], s.pos[2]
	ui.drawBox(s.box, x0, y0)
	if #rows == 0 then
		ui.drawText(emptyEl, emptyEl.text, x0, y0)
	end
	local visible = math.max(1, s.visibleitems or 9)
	for row = 1, visible do
		local i = top + row - 1
		local r = rows[i]
		if r == nil then
			break
		end
		local x = x0 + (row - 1) * s.spacing[1]
		local y = y0 + (row - 1) * s.spacing[2]
		local el = s.row
		if i == sel and sel > 0 then
			el = s.active
		elseif r.mine then
			el = s.self
		end
		ui.drawElement(el, x, y, '')
		drawRow(r, x, y)
	end
end

-- Whether a text element has a font of its own (font[1] is -1 when unset).
local function hasFont(el)
	return type(el) == 'table' and el.TextSpriteData ~= nil and type(el.font) == 'table'
		and (tonumber(el.font[1]) or -1) >= 0
end

-- Draws text with alert's font at el's place when alert has a font, else
-- with el.
function T.drawAlert(el, alert, text, x, y)
	if not hasFont(alert) then
		ui.drawText(el, text, x, y)
		return
	end
	local eo, ao = el.offset or {0, 0}, alert.offset or {0, 0}
	ui.drawText(alert, text, (x or 0) + (eo[1] or 0) - (ao[1] or 0), (y or 0) + (eo[2] or 0) - (ao[2] or 0))
end

local function drawSetRow(r, x, y)
	local s = ti().sets
	ui.drawText(s.id, fmt(s.id.text, r.id), x, y)
	ui.drawText(s.round, fmt(s.round.text, r.round), x, y)
	ui.drawText(s.p1, fmt(s.p1.text, r.p1), x, y)
	if r.p1 ~= '' or r.p2 ~= '' then
		ui.drawText(s.vs, s.vs.text, x, y)
	end
	ui.drawText(s.p2, fmt(s.p2.text, r.p2), x, y)
	if r.alert then
		T.drawAlert(s.state, s.alert, r.state, x, y)
	else
		ui.drawText(s.state, r.state, x, y)
	end
end

-- A scrolling list screen over rows: draw(sel, top), select(row) when
-- confirm is pressed on a row (only when select is given; 'close' closes
-- the screen), extra() when the extra key is pressed, tick() each frame
-- (true: rows changed; rows() gives them again; 'close' closes the
-- screen). o.geometry is the
-- element whose visibleitems it scrolls by (tournament.sets by default).
local function scrollScreen(o)
	local m = menuKeys()
	local s = o.geometry or ti().sets
	local sel, top = 1, 1
	local rows = o.rows()
	local guard = T.inputGuardFrames
	local conn = {}
	resetKey()
	while true do
		if not T.f_keepConnected(conn) then
			return
		end
		if o.tick ~= nil then
			local r = o.tick()
			if r == 'close' then
				return
			elseif r then
				rows = o.rows()
			end
		end
		local visible = math.max(1, s.visibleitems or 9)
		if guard > 0 then
			guard = guard - 1
		elseif ui.cancelPressed(m) then
			ui.snd(info().cancel.snd)
			return
		elseif o.extra ~= nil and pressedKeys(m.extra.key) then
			ui.snd(info().cursor.move.snd)
			o.extra()
			rows = o.rows()
			sel, top = 1, 1
		elseif pressedKeys(m.next.key) then
			if sel < #rows then
				sel = sel + 1
				ui.snd(info().cursor.move.snd)
			end
		elseif pressedKeys(m.previous.key) then
			if sel > 1 then
				sel = sel - 1
				ui.snd(info().cursor.move.snd)
			end
		elseif pressedKeys(m.done.key) then
			if o.select ~= nil and rows[sel] ~= nil then
				ui.snd(info().cursor.done.snd)
				if o.select(rows[sel]) == 'close' then
					return
				end
				rows = o.rows()
				guard = T.inputGuardFrames
			else
				ui.snd(info().cancel.snd)
				return
			end
		end
		if sel > #rows then
			sel = math.max(1, #rows)
		end
		if sel < top then
			top = sel
		elseif sel > top + visible - 1 then
			top = sel - visible + 1
		end
		frame(function()
			o.draw(rows, o.select ~= nil and sel or 0, top)
		end)
	end
end

local setFilters = {'all', 'ready', 'mine'}

-- The sets screen. Organisers act on a set with confirm (T.f_setActions).
function T.f_sets(id, view)
	local filter = 'all'
	local vp = viewPoller(id)
	vp.data, vp.since = view, view.since
	vp.at = now() + vp.seconds
	local bp = T.newPoller('floor', {id = id, as = 'board'}, T.pollSeconds.event, id)
	local s = ti().sets
	scrollScreen({
		rows = function()
			return T.setRows(vp.data, filter, bp.data)
		end,
		tick = function()
			local a = T.pollTick(vp)
			local b = T.pollTick(bp)
			return a or b
		end,
		extra = function()
			for i, f in ipairs(setFilters) do
				if f == filter then
					filter = setFilters[i % #setFilters + 1]
					break
				end
			end
		end,
		select = (view.organiser and T.f_setActions ~= nil) and function(r)
			local v = T.f_setActions(id, vp.data, r.set)
			if v ~= nil then
				vp.data = v
			end
			T.pollNow(vp)
		end or nil,
		draw = function(rows, sel, top)
			drawRows(s.title, (s.filter.text or {})[filter], rows, sel, top, drawSetRow, s.empty, s.panel)
		end,
	})
end

-- The standings rows of view: {place, name, tag, wins, losses, mine}.
function T.standingRows(view)
	local rows = {}
	for i, r in ipairs(view and view.standings or {}) do
		table.insert(rows, {place = tonumber(r.placement or r.seed_rank) or i, name = r.name or '', tag = r.tag or '',
			wins = tonumber(r.wins), losses = tonumber(r.losses), mine = view.you ~= nil and r.id == view.you})
	end
	return rows
end

function T.f_standings(view)
	local st = ti().standings
	scrollScreen({
		rows = function()
			return T.standingRows(view)
		end,
		draw = function(rows, sel, top)
			drawRows(st.title, nil, rows, 0, top, function(r, x, y)
				ui.drawText(st.place, fmt(st.place.text, r.place), x, y)
				ui.drawText(st.name, fmt(st.name.text, r.name), x, y)
				ui.drawText(st.tag, fmt(st.tag.text, r.tag), x, y)
				if r.wins ~= nil then
					ui.drawText(st.record, fmt(st.record.text, r.wins, r.losses or 0), x, y)
				end
			end, st.empty, st.panel)
		end,
	})
end

-- ---------------------------------------------------------------------------
-- Charts: the bracket screen and the board's bracket pages
--
-- tournament_chart.lua lays brackets, pool grids and the Swiss chart out
-- from the get view; these functions draw them in tournament.bracket's
-- and tournament.pools' window, as filled rectangles (lines included) and
-- texts, each clipped to the window.

-- Frames a held move key waits before it repeats, then frames a step.
T.repeatFrames = {20, 4}

-- Whether a move key steps this frame: when it is pressed, then, once
-- held T.repeatFrames[1] frames, every T.repeatFrames[2] frames. A column
-- of 128 sets (256 entrants) is crossed by holding a key.
function T.stepPressed(keys)
	if not hasKeys(keys) then
		return false
	end
	local t = tonumber(getInputTime(-1, keys)) or 0
	local delay, rate = T.repeatFrames[1], T.repeatFrames[2]
	if t >= delay then
		return (t - delay) % rate == 0
	end
	-- The engine repeats a held direction by itself too: only its first
	-- frame counts here.
	return getInput(-1, keys) == true and t <= 1
end

-- The chart texts tournament_chart.lua takes: the bracket's (grid false)
-- or the grids' (grid true: short texts that fit a cell).
local function chartTexts(grid)
	local bt, po = ti().bracket or {}, ti().pools or {}
	local st = ti().sets.state.text or {}
	local function text(el)
		return type(el) == 'table' and el.text or ''
	end
	return {
		round = T.roundText, hidden = T.hiddenText, setup = T.setupLabel, fmt = fmt,
		bye = grid and text(po.bye) or text(bt.bye), tbd = text(bt.tbd), from = text(bt.from), dq = text(bt.dq),
		noshow = text(bt.noshow), dead = grid and '' or (st.dead or ''),
		win = text(po.win), loss = text(po.loss), won = text(po.won), lost = text(po.lost), pending = text(po.pending),
		swisswin = text(po.swisswin), swissloss = text(po.swissloss),
	}
end

-- A chart window from el (tournament.bracket or tournament.pools): win
-- (x1, y1, x2, y2), the chart's origin (ox, oy) and the size inside the
-- margin.
local function chartWindow(el)
	local w = type(el) == 'table' and el.window or nil
	if type(w) ~= 'table' or tonumber(w[4]) == nil then
		w = {6, 26, 313, 214}
	end
	local x1, y1, x2, y2 = tonumber(w[1]) or 0, tonumber(w[2]) or 0, tonumber(w[3]) or 0, tonumber(w[4]) or 0
	local m = type(el) == 'table' and el.margin or nil
	local mx, my = tonumber(m and m[1]) or 0, tonumber(m and m[2]) or 0
	return {win = {x1, y1, x2, y2}, ox = x1 + mx, oy = y1 + my, innerW = x2 - x1 - mx, innerH = y2 - y1 - my}
end

local function bracketGeometry()
	local bt = ti().bracket or {}
	local size = type(bt.size) == 'table' and bt.size or {}
	local sp = type(bt.spacing) == 'table' and bt.spacing or {}
	return {w = tonumber(size[1]) or 64, h = tonumber(size[2]) or 15, gx = tonumber(sp[1]) or 12, gy = tonumber(sp[2]) or 4,
		lw = tonumber(bt.linewidth) or 1}
end

-- The pool grid's geometry for C.gridCamera.
local function gridGeometry()
	local po = ti().pools or {}
	local cs = type(po.cell) == 'table' and type(po.cell.size) == 'table' and po.cell.size or {}
	local extra = 0
	for _, el in ipairs({po.record, po.rank, po.buchholz}) do
		if type(el) == 'table' and type(el.offset) == 'table' then
			extra = math.max(extra, (tonumber(el.offset[1]) or 0) + 8)
		end
	end
	return {namew = tonumber(po.namewidth) or 70, cw = tonumber(cs[1]) or 22, ch = tonumber(cs[2]) or 12, extra = extra}
end

-- The chart of a page ({kind, n} from C.pages) of view: {page, layout}
-- for a bracket, {page, grid} for a pool or the Swiss chart, {} for none.
-- floor: the board's floor (live sets); board: the venue board's chart
-- (a redraw's players stay hidden until the call).
local function buildChart(view, page, floor, board)
	if page == nil then
		return {}
	end
	if page.kind == 'pool' then
		return {page = page, grid = C.poolGrid(view, page.n, chartTexts(true), floor)}
	elseif page.kind == 'swiss' then
		return {page = page, grid = C.swissGrid(view, chartTexts(true))}
	end
	return {page = page, layout = C.bracketLayout(view, page, bracketGeometry(), floor, chartTexts(false), board)}
end

-- x1, y1, x2, y2 of rectangle a cut to b, or nil.
local function meet(a, b)
	local x1, y1, x2, y2 = C.clip(a[1], a[2], a[3], a[4], b)
	if x1 == nil then
		return nil
	end
	return {x1, y1, x2, y2}
end

-- Fills x1, y1, x2, y2 (x2, y2 exclusive) with box (a LobbyBoxProperties),
-- clipped to win. A box's pulse moves once a frame however often it is
-- drawn (updated: the boxes drawn this frame).
local function drawRectAt(box, x1, y1, x2, y2, win, updated)
	if type(box) ~= 'table' or not box.visible or box.RectData == nil then
		return
	end
	local a, b, c, d = C.clip(x1, y1, x2, y2, win)
	if a == nil then
		return
	end
	rectSetWindow(box.RectData, a, b, c, d)
	if updated == nil or not updated[box] then
		rectUpdate(box.RectData)
		if updated ~= nil then
			updated[box] = true
		end
	end
	rectDraw(box.RectData)
end

-- Draws box over x, y, w, h, its coords moving the edges.
local function drawBoxOver(box, x, y, w, h, win, updated)
	if type(box) ~= 'table' then
		return
	end
	local c = type(box.coords) == 'table' and box.coords or {}
	drawRectAt(box, x + (tonumber(c[1]) or 0), y + (tonumber(c[2]) or 0), x + w + (tonumber(c[3]) or 0),
		y + h + (tonumber(c[4]) or 0), win, updated)
end

-- Draws text with font's font at el's place when font has one, else with
-- el (as T.drawAlert), clipped to win.
local function drawTextAs(el, font, text, x, y, win)
	if text == nil or text == '' then
		return
	end
	if not hasFont(font) then
		ui.drawText(el, text, x, y, win)
		return
	end
	local eo, fo = el.offset or {}, font.offset or {}
	ui.drawText(font, text, x + (tonumber(eo[1]) or 0) - (tonumber(fo[1]) or 0), y + (tonumber(eo[2]) or 0) - (tonumber(fo[2]) or 0), win)
end

-- The left edge of text drawn with el at x (its offset and alignment).
local function textLeft(el, text, x)
	local ox = (type(el.offset) == 'table' and tonumber(el.offset[1])) or 0
	local align = (type(el.font) == 'table' and tonumber(el.font[3])) or 1
	local w = ui.textWidth(el, text)
	if align < 0 then
		return x + ox - w
	elseif align == 0 then
		return x + ox - w / 2
	end
	return x + ox
end

-- A box's style: the cursor's, then disputed, live, the player's, never
-- played, any set.
local function boxStyle(bt, b, selId)
	if selId ~= nil and b.id == selId then
		return bt.active
	elseif b.state == 'disputed' then
		return bt.disputed
	elseif b.state == 'live' then
		return bt.live
	elseif b.mine then
		return bt.self
	elseif b.state == 'dead' then
		return bt.dead
	end
	return bt.set
end

-- A box's players and scores at x, y, clipped to the box (and the window):
-- a name stops where its score starts.
local function drawSlots(bt, b, x, y, clip)
	if b.note ~= nil and b.note ~= '' then
		drawTextAs(bt.p1, bt.loser, b.note, x, y, clip)
		return
	end
	for i, key in ipairs({'a', 'b'}) do
		local sl = b.slots[key] or {text = ''}
		local nameEl = i == 1 and bt.p1 or bt.p2
		local scoreEl = i == 1 and bt.score1 or bt.score2
		local nameClip = clip
		if sl.score ~= nil and sl.score ~= '' then
			ui.drawText(scoreEl, sl.score, x, y, clip)
			nameClip = meet({clip[1], clip[2], textLeft(scoreEl, sl.score, x) - 2, clip[4]}, clip)
		end
		local font
		if b.state == 'disputed' then
			font = bt.alert
		elseif sl.win then
			font = bt.winner
		elseif b.state == 'done' then
			font = bt.loser
		end
		if nameClip ~= nil then
			drawTextAs(nameEl, font, sl.text, x, y, nameClip)
		end
	end
end

-- Draws a bracket layout scrolled to cam, selId highlighted (nil: no
-- cursor): the lines, the boxes, their players, then the round names
-- pinned to the window's top.
local function drawBracket(layout, cam, selId)
	local bt = ti().bracket
	local cw = chartWindow(bt)
	local win = cw.win
	local body = {win[1], cw.oy, win[3], win[4]}
	local ox, oy = cw.ox - cam.x, cw.oy - cam.y
	local updated = {}
	local line = bt.line or {}
	for _, ln in ipairs(layout.lines) do
		drawRectAt(ln.self and line.self or line, ox + ln[1], oy + ln[2], ox + ln[3], oy + ln[4], body, updated)
	end
	for _, b in ipairs(layout.boxes) do
		local x, y = ox + b.x, oy + b.y
		local clip = meet({x, y, x + b.w, y + b.h}, body)
		if clip ~= nil then
			local el = boxStyle(bt, b, selId)
			if type(el) == 'table' then
				drawBoxOver(el.box, x, y, b.w, b.h, body, updated)
			end
			drawSlots(bt, b, x, y, clip)
			if b.state == 'live' and type(bt.live) == 'table' and (bt.live.text or '') ~= '' then
				ui.drawText(bt.live, fmt(bt.live.text, b.setup or ''), x, y, clip)
			end
		end
	end
	local top = {win[1], win[2], win[3], cw.oy}
	local pitch = layout.w + bracketGeometry().gx
	for _, col in ipairs(layout.cols) do
		local x = ox + col.x
		local clip = meet({x, win[2], x + pitch - 4, cw.oy}, top)
		if clip ~= nil then
			ui.drawText(bt.header, col.header, x, cw.oy, clip)
		end
	end
	for _, lb in ipairs(layout.labels or {}) do
		local x, y = ox + lb.x, oy + lb.y
		local clip = meet({x, y - 12, x + pitch - 4, y}, body)
		if clip ~= nil then
			ui.drawText(bt.header, lb.text, x, y, clip)
		end
	end
end

-- Draws a pool grid or the Swiss chart scrolled to cam (x: the cells;
-- the names stay), sel ({row, col}) highlighted (nil: no cursor).
local function drawGrid(grid, cam, sel)
	local po = ti().pools
	local gg = gridGeometry()
	local cw = chartWindow(po)
	local win = cw.win
	local body = {win[1], cw.oy, win[3], win[4]}
	local cellsLeft = cw.ox + gg.namew
	local x0, y0 = cellsLeft - cam.x, cw.oy - cam.y
	local updated = {}
	local hdr = po.header or {}
	local pattern = (hdr.text ~= nil and hdr.text ~= '') and hdr.text or '%d'
	for j = 1, grid.cols do
		local x = x0 + (j - 1) * gg.cw
		local clip = meet({x, win[2], x + gg.cw, cw.oy}, {cellsLeft, win[2], win[3], cw.oy})
		if clip ~= nil then
			local text = grid.kind == 'swiss' and fmt((po.round or {}).text, j) or fmt(pattern, j)
			ui.drawText(hdr, text, x, cw.oy, clip)
		end
	end
	for i, r in ipairs(grid.rows) do
		local y = y0 + (i - 1) * gg.ch
		local rowClip = meet({win[1], y, win[3], y + gg.ch}, body)
		if rowClip ~= nil then
			local el = po.row
			if sel ~= nil and sel.row == i then
				el = po.active
			elseif r.mine then
				el = po.self
			end
			if type(el) == 'table' then
				drawBoxOver(el.box, win[1], y, win[3] - win[1], gg.ch, body, updated)
			end
			local nameClip = meet({win[1], y, cellsLeft, y + gg.ch}, body)
			if nameClip ~= nil then
				ui.drawText(po.num, fmt(po.num.text, r.num), cw.ox, y, nameClip)
				ui.drawText(po.name, fmt(po.name.text, r.name), cw.ox, y, nameClip)
			end
			local cells = meet({cellsLeft, y, win[3], y + gg.ch}, body)
			if cells ~= nil then
				for j = 1, grid.cols do
					local cell = r.cells[j] or {kind = 'none', text = ''}
					local x = x0 + (j - 1) * gg.cw
					local clip = meet({x, y, x + gg.cw, y + gg.ch}, cells)
					if clip ~= nil then
						if cell.kind == 'diag' then
							drawBoxOver(po.diagonal, x, y, gg.cw, gg.ch, cells, updated)
						end
						if sel ~= nil and sel.row == i and sel.col == j then
							drawBoxOver(po.cursor, x, y, gg.cw, gg.ch, cells, updated)
						end
						local tel = po.pending
						if cell.kind == 'win' then
							tel = po.win
						elseif cell.kind == 'loss' then
							tel = po.loss
						end
						ui.drawText(tel, cell.text, x, y, clip)
					end
				end
				local tx = x0 + grid.cols * gg.cw
				ui.drawText(po.record, fmt(po.record.text, r.wins or 0, r.losses or 0), tx, y, cells)
				if grid.kind == 'swiss' then
					ui.drawText(po.buchholz, fmt(po.buchholz.text, r.buchholz or 0), tx, y, cells)
				else
					ui.drawText(po.rank, r.rank ~= nil and fmt(po.rank.text, r.rank) or '-', tx, y, cells)
				end
			end
		end
	end
end

-- Draws a chart ({page, layout | grid}) with its page name (pageText, when
-- given, in its place: the lobby room's chart names its own pages); an
-- empty one as tournament.bracket.empty (tournament.pools.empty for a
-- grid).
function T.drawChart(ch, cam, sel, gsel, pageText)
	local bt, po = ti().bracket, ti().pools
	cam = cam or {x = 0, y = 0}
	local page = ch and ch.page
	if pageText ~= nil then
		ui.drawText(bt.page, pageText)
	elseif page ~= nil then
		ui.drawText(bt.page, fmt((bt.page.text or {})[page.kind], page.n or 0))
	end
	if ch == nil or (ch.layout == nil and ch.grid == nil) then
		ui.drawText(bt.empty, bt.empty.text)
	elseif ch.layout ~= nil then
		if #ch.layout.boxes == 0 then
			ui.drawText(bt.empty, bt.empty.text)
		else
			drawBracket(ch.layout, cam, sel)
		end
	elseif #ch.grid.rows == 0 then
		ui.drawText(po.empty, po.empty.text)
	else
		drawGrid(ch.grid, cam, gsel)
	end
end

-- The view's set id, or nil.
local function viewSet(view, id)
	for _, s in ipairs(type(view) == 'table' and view.sets or {}) do
		if s.id == id then
			return s
		end
	end
	return nil
end

-- The highlighted set of a chart, when it is a real set an organiser can
-- act on (not a box of the draw preview, a bye or a grid's diagonal).
local function chartSet(view, ch, sel, gsel)
	local id
	if ch.layout ~= nil then
		local b = ch.layout.byId[sel]
		if b == nil or b.preview or b.set.preview or b.set.kind == 'bye' then
			return nil
		end
		id = b.id
	elseif ch.grid ~= nil and gsel ~= nil then
		local r = ch.grid.rows[gsel.row]
		local cell = r and r.cells[gsel.col]
		if cell == nil or cell.set == nil or cell.kind == 'diag' or cell.kind == 'bye' or cell.kind == 'none' then
			return nil
		end
		id = cell.set
	end
	local s = id and viewSet(view, id)
	if s == nil or s.kind == 'bye' then
		return nil
	end
	return s
end

-- The line under the chart for set id: its ID, round and state (as the
-- sets screen's row), and whether it is disputed; nil when there is none.
function T.chartDetail(view, floor, id)
	if id == nil then
		return nil
	end
	for _, r in ipairs(T.setRows(view, 'all', floor)) do
		if r.id == id then
			local parts = {}
			for _, p in ipairs({r.id, r.round, r.state}) do
				if p ~= nil and p ~= '' then
					table.insert(parts, p)
				end
			end
			return {text = table.concat(parts, '  '), alert = r.alert == true}
		end
	end
	return nil
end

-- A grid's first cell: the player's row (else the first), at its first
-- set still to play (else its first set).
local function firstCell(grid)
	local row = 1
	for i, r in ipairs(grid.rows) do
		if r.mine then
			row = i
		end
	end
	local r = grid.rows[row]
	local first
	for j, cell in ipairs(r and r.cells or {}) do
		if cell.kind == 'pending' and cell.set ~= nil then
			return {row = row, col = j}
		end
		if first == nil and cell.kind ~= 'diag' and cell.kind ~= 'none' then
			first = j
		end
	end
	return {row = row, col = first or 1}
end

-- The chart pieces the lobby room's chart (external/script/lobby.lua) draws
-- with: the layouts (tournament_chart.lua), the texts, geometry and
-- windows of tournament.bracket and tournament.pools, a grid's first cell.
T.chart = {
	C = C,
	texts = chartTexts,
	window = function(grid)
		return chartWindow(grid and ti().pools or ti().bracket)
	end,
	bracketGeometry = bracketGeometry,
	gridGeometry = gridGeometry,
	firstCell = firstCell,
}

-- The bracket screen of tournament id (BRACKET on the event menu), from
-- view (the get answer) and floor (the player's floor answer: the call
-- the player has seen). Pages of C.pages: the extra key turns them; up
-- and down step through a column and on to the next; left and right
-- (tournament.bracket.left/right.key) follow the bracket; a held key
-- repeats. An organiser's confirm on a set opens its actions
-- (T.f_setActions); anyone else's goes back. The screen polls the view
-- and the board's floor (the sets on the setups), as the sets screen, and
-- returns 'called' when the player's set is called (a notification, or a
-- set of theirs on a setup that was not when the screen opened), so that
-- the event screen shows the call.
function T.f_bracket(id, view, floor)
	local bt = ti().bracket
	local keys = menuKeys()
	local vp = viewPoller(id)
	vp.data, vp.since = view, view.since
	vp.at = now() + vp.seconds
	local bp = T.newPoller('floor', {id = id, as = 'board'}, T.pollSeconds.event, id)
	local known = {}
	if type(floor) == 'table' and type(floor.call) == 'table' and floor.call.set ~= nil then
		known[floor.call.set] = true
	end
	-- The screen's state, in one table: this gopher-lua loses a write to a
	-- local made outside the closures that capture it.
	local S = {pages = {}, pi = nil, ch = {}, sel = nil, gsel = nil, cam = {x = 0, y = 0}, detail = nil}
	local function focus()
		if S.ch.layout ~= nil then
			local cw = chartWindow(bt)
			S.cam = C.camera(S.ch.layout, S.sel, S.cam, cw.innerW, cw.innerH)
			S.detail = T.chartDetail(vp.data, bp.data, S.sel)
		elseif S.ch.grid ~= nil then
			local cw = chartWindow(ti().pools)
			S.cam = C.gridCamera(S.ch.grid, S.gsel, S.cam, gridGeometry(), cw.innerW, cw.innerH)
			local r = S.ch.grid.rows[S.gsel and S.gsel.row or 0]
			local cell = r and r.cells[S.gsel.col]
			S.detail = T.chartDetail(vp.data, bp.data, cell and cell.set)
		else
			S.detail = nil
		end
	end
	-- Builds the chart again from the latest view: the same page and
	-- selection when they still exist (keep), else the page and the set
	-- that matter to the player.
	local function rebuild(keep)
		local v = vp.data
		local old = S.ch.page
		S.pages = C.pages(v)
		local found = nil
		if keep and old ~= nil then
			for i, p in ipairs(S.pages) do
				if p.kind == old.kind and p.n == old.n then
					found = i
				end
			end
		end
		if found == nil then
			S.pi = C.firstPage(v, S.pages)
			S.sel, S.gsel, S.cam = nil, nil, {x = 0, y = 0}
		else
			S.pi = found
		end
		S.ch = buildChart(v, S.pi and S.pages[S.pi] or nil, bp.data, false)
		if S.ch.layout ~= nil then
			if S.sel == nil or S.ch.layout.byId[S.sel] == nil then
				S.sel = C.firstSelection(S.ch.layout, v)
				S.cam = {x = 0, y = 0}
			end
		elseif S.ch.grid ~= nil then
			if S.gsel == nil or S.ch.grid.rows[S.gsel.row] == nil or S.gsel.col > S.ch.grid.cols then
				S.gsel = firstCell(S.ch.grid)
				S.cam = {x = 0, y = 0}
			end
		end
		focus()
	end
	local function turnPage()
		S.pi = S.pi % #S.pages + 1
		S.ch = {page = S.pages[S.pi]}
		S.sel, S.gsel = nil, nil
		rebuild(true)
	end
	-- Whether the player's set was called since the screen opened.
	local function called()
		local n = T.notice
		if n ~= nil and n.subject == 'ikemen_tournament_called' and type(n.content) == 'table' and tostring(n.content.id) == id then
			return true
		end
		local v = vp.data
		if v == nil or v.you == nil or type(bp.data) ~= 'table' then
			return false
		end
		for _, c in ipairs(bp.data.on_setups or {}) do
			local s = type(c) == 'table' and not known[c.set] and viewSet(v, c.set) or nil
			if s ~= nil and (s.a == v.you or s.b == v.you) then
				return true
			end
		end
		return false
	end
	local function draw()
		ui.drawPanels(bt.panel)
		ui.drawText(bt.title, bt.title.text)
		ui.drawText(bt.hint, bt.hint.text)
		T.drawChart(S.ch, S.cam, S.sel, S.gsel)
		if S.detail ~= nil then
			if S.detail.alert then
				T.drawAlert(bt.detail, bt.alert, S.detail.text)
			else
				ui.drawText(bt.detail, S.detail.text)
			end
		end
	end
	rebuild(false)
	local guard = T.inputGuardFrames
	local conn = {}
	resetKey()
	while true do
		if not T.f_keepConnected(conn) then
			return
		end
		if conn.reconnected then
			conn.reconnected = false
			T.pollNow(vp)
			T.pollNow(bp)
		end
		local a = T.pollTick(vp)
		local b = T.pollTick(bp)
		if a or b then
			rebuild(true)
		end
		if called() then
			return 'called'
		end
		if guard > 0 then
			guard = guard - 1
		elseif ui.cancelPressed(keys) then
			ui.snd(info().cancel.snd)
			return
		elseif pressedKeys(keys.extra.key) then
			if #S.pages > 1 then
				ui.snd(info().cursor.move.snd)
				turnPage()
			end
		elseif pressedKeys(keys.done.key) then
			if vp.data.organiser == true then
				local s = chartSet(vp.data, S.ch, S.sel, S.gsel)
				if s ~= nil and T.f_setActions ~= nil then
					ui.snd(info().cursor.done.snd)
					local nv = T.f_setActions(id, vp.data, s)
					if nv ~= nil then
						vp.data = nv
					end
					T.pollNow(vp)
					rebuild(true)
					guard = T.inputGuardFrames
				end
			else
				ui.snd(info().cancel.snd)
				return
			end
		else
			local dir
			if T.stepPressed(keys.next.key) then
				dir = 'down'
			elseif T.stepPressed(keys.previous.key) then
				dir = 'up'
			elseif T.stepPressed((bt.right or {}).key) then
				dir = 'right'
			elseif T.stepPressed((bt.left or {}).key) then
				dir = 'left'
			end
			if dir ~= nil then
				local moved = false
				if S.ch.layout ~= nil and S.sel ~= nil then
					local to = C.move(S.ch.layout, S.sel, dir)
					moved = to ~= S.sel
					S.sel = to
				elseif S.ch.grid ~= nil and S.gsel ~= nil then
					local to = C.gridMove(S.ch.grid, S.gsel, dir)
					moved = to.row ~= S.gsel.row or to.col ~= S.gsel.col
					S.gsel = to
				end
				if moved then
					ui.snd(info().cursor.move.snd)
					focus()
				end
			end
		end
		frame(draw)
	end
end

-- The rules screen's lines: {kind = 'header'|'line', text}.
function T.rulesLines(view)
	local rt = ti().rules.text or {}
	local out = {}
	table.insert(out, {kind = 'header', text = rt.bestof or ''})
	for _, line in ipairs(T.bestOfLines(view and view.options)) do
		table.insert(out, {kind = 'line', text = line})
	end
	table.insert(out, {kind = 'header', text = rt.match or ''})
	local rules = T.ruleLines(view and view.rules)
	if #rules == 0 then
		table.insert(out, {kind = 'line', text = rt.none or ''})
	end
	for _, line in ipairs(rules) do
		table.insert(out, {kind = 'line', text = line})
	end
	local notes = view and view.rules_text or ''
	if notes ~= '' then
		table.insert(out, {kind = 'header', text = rt.notes or ''})
		local r = ti().rules
		local width = 320 - 2 * r.pos[1]
		for _, line in ipairs(ui.wrapText(r.line, notes, width)) do
			table.insert(out, {kind = 'line', text = line})
		end
	end
	return out
end

function T.f_rules(view)
	local r = ti().rules
	local lines = T.rulesLines(view)
	local visible = math.max(1, r.visibleitems or 16)
	local top = 1
	local m = menuKeys()
	local guard = T.inputGuardFrames
	resetKey()
	while true do
		if guard > 0 then
			guard = guard - 1
		elseif ui.cancelPressed(m) or pressedKeys(m.done.key) then
			ui.snd(info().cancel.snd)
			return
		elseif pressedKeys(m.next.key) then
			if top + visible <= #lines then
				top = top + visible
				ui.snd(info().cursor.move.snd)
			end
		elseif pressedKeys(m.previous.key) then
			if top > 1 then
				top = math.max(1, top - visible)
				ui.snd(info().cursor.move.snd)
			end
		end
		frame(function()
			ui.drawPanels(r.panel)
			ui.drawText(r.title, r.title.text)
			for i = top, math.min(#lines, top + visible - 1) do
				local l = lines[i]
				local el = l.kind == 'header' and r.header or r.line
				ui.drawText(el, l.text, r.pos[1] + (i - top) * r.spacing[1], r.pos[2] + (i - top) * r.spacing[2])
			end
		end)
	end
end

-- ---------------------------------------------------------------------------

-- ---------------------------------------------------------------------------
-- Setup mode: local sets

-- The local result of a set: winnerSide (1 or 2, the controller side) and
-- wins ({P1's games, P2's games}) as the server's winner ('a' or 'b') and
-- scores ({a's games, b's games}). Player a is on P1 unless swapped.
function T.mapResult(winnerSide, wins, swapped)
	local aSide = swapped and 2 or 1
	local winner = winnerSide == aSide and 'a' or 'b'
	local scores = nil
	if type(wins) == 'table' then
		scores = {tonumber(wins[aSide]) or 0, tonumber(wins[3 - aSide]) or 0}
	end
	return winner, scores
end

-- What the result screen does: 'dispute' when the extra key was pressed
-- (taunt), 'report' once both players confirmed, nil while it waits.
function T.decide(p1, p2, taunt)
	if taunt then
		return 'dispute'
	end
	if p1 and p2 then
		return 'report'
	end
	return nil
end

-- The names on P1 and P2 for a call: a on P1 unless swapped.
function T.sideNames(call, swapped)
	local a = type(call.a) == 'table' and call.a.name or ''
	local b = type(call.b) == 'table' and call.b.name or ''
	if swapped then
		return b, a
	end
	return a, b
end

-- The side rules of a setup's set: the event's switch_sides and
-- winner_keeps_selection (in the call's rules).
function T.localSideRules(call)
	local r = type(call) == 'table' and type(call.rules) == 'table' and call.rules or {}
	return r.switch_sides == true, r.winner_keeps_selection == true
end

-- The set a setup plays: {id, set, gen, wins = {P1, P2}, need, swapped,
-- decided, winnerSide, aborted, ended, switchSides, winnerKeeps, games}.
-- P1 and P2 are the two controllers (seats): a sits at P1 unless
-- swapped. With switch sides on, the players change sides on screen, not
-- seats, so wins and the result screen stay by seat. games lists the
-- winners so far ('a' or 'b'), to put the sides back after a pause.
function T.newLocalSet(id, call, swapped)
	local bo = tonumber(call.best_of) or 3
	local switchSides, winnerKeeps = T.localSideRules(call)
	return {id = id, set = call.set, round = call.round, gen = tonumber(call.gen), wins = {0, 0}, need = math.floor(bo / 2) + 1,
		bestOf = bo, swapped = swapped == true, decided = false, aborted = false, names = {T.sideNames(call, swapped)},
		switchSides = switchSides, winnerKeeps = winnerKeeps, games = {}}
end

-- Swaps the controllers of each pair of players (1 and 2, 3 and 4, ...),
-- as start.f_game does after a ranked side switch.
local function swapRemap()
	local players = tonumber(gameOption('Config.Players')) or 2
	for pn = 1, math.max(2, players) - 1, 2 do
		local a = getRemapInput(pn)
		local b = getRemapInput(pn + 1)
		remapInput(pn, b)
		remapInput(pn + 1, a)
	end
end

-- Whether the players of local set ls sit on the other sides from their
-- seats now (a switch sides set after an odd number of switches).
function T.localFlipped(ls)
	if ls == nil or not ls.ranked or nakama == nil or nakama.rankedSet == nil then
		return false
	end
	local ok, rs = pcall(nakama.rankedSet)
	if not ok or type(rs) ~= 'table' or not rs.active or rs.kind ~= 'tournament' then
		return false
	end
	return tonumber(rs.p1_side) ~= (ls.swapped and 2 or 1)
end

-- Begins the engine's ranked set for local set ls when the event switches
-- sides or lets the winner keep their pick (nakama.beginSet, local: no
-- session, never claimed). start.lua then switches sides and keeps the
-- winner's pick by itself, as in a ranked set. After a pause the games so
-- far are recorded again, so the sides are where they were, and the
-- controllers follow them. Returns whether the ranked set is on. Without
-- the side rules, or on an engine without beginSet, nothing changes.
function T.f_beginLocalSides(ls)
	ls.ranked = false
	if not (ls.switchSides or ls.winnerKeeps) or nakama == nil or nakama.beginSet == nil
		or nakama.rankedSet == nil or nakama.rankedSetRecordMatch == nil then
		return false
	end
	local ok, began, why = pcall(nakama.beginSet, {kind = 'tournament', ['local'] = true, id = ls.id, set = ls.set,
		gen = ls.gen, players = {'a', 'b'}, host = ls.swapped and 'b' or 'a', best_of = ls.bestOf,
		switch_sides = ls.switchSides == true, winner_keeps = ls.winnerKeeps == true})
	if not ok or began ~= true then
		print('Tournament: the side rules are off for this set: ' .. tostring(ok and why or began))
		return false
	end
	ls.ranked = true
	for _, g in ipairs(ls.games or {}) do
		local rs = nakama.rankedSet()
		nakama.rankedSetRecordMatch(g == 'a' and rs.p1_side or rs.p2_side)
	end
	if T.localFlipped(ls) then
		swapRemap()
	end
	return true
end

-- Ends the ranked set of local set ls and gives each controller its own
-- player again. exitNetPlay only resets the ranked set here: a setup has
-- no netplay session.
function T.f_endLocalSides(ls)
	if ls == nil or not ls.ranked then
		return
	end
	ls.ranked = false
	pcall(exitNetPlay)
	resetRemapInput()
end

-- Just before each game of the local set (tournament_match.lua): notes
-- whether the players are on the other sides from their seats, and puts
-- the names in side order.
function T.f_beforeGame()
	local ls = T.localSet
	if ls == nil then
		return
	end
	ls.flipped = T.localFlipped(ls)
	if ls.ranked and nakama ~= nil and nakama.setMatchNames ~= nil then
		local i, j = 1, 2
		if ls.flipped then
			i, j = 2, 1
		end
		pcall(nakama.setMatchNames, ls.names[i] or '', ls.names[j] or '')
	end
end

-- The seat (controller) of the winner side of the game just played
-- (side: 1 or 2; 0 and -1 stay as they are).
function T.f_seatOf(side)
	local ls = T.localSet
	if ls ~= nil and ls.flipped and (side == 1 or side == 2) then
		return 3 - side
	end
	return side
end

-- One game of the local set ended (tournament_match.lua): 1 or 2 add a
-- game to that seat; 0 (a draw) and -1 (quit) count nothing, so the game
-- is played again. Returns whether the set is decided.
function T.f_recordGame(winner)
	local ls = T.localSet
	if ls == nil then
		return false
	end
	if winner == 1 or winner == 2 then
		ls.games = ls.games or {}
		table.insert(ls.games, winner == (ls.swapped and 2 or 1) and 'a' or 'b')
		ls.wins[winner] = ls.wins[winner] + 1
		if ls.wins[winner] >= ls.need then
			ls.decided = true
			ls.winnerSide = winner
		end
	end
	return ls.decided
end

-- The select screen's title: the set's round (WINNERS ROUND 1  1-0), or
-- SET W2-1  1-0 when the set has no round name, the games of the player
-- on side 1 first.
function T.selectTitleLabel(ls)
	local round = T.roundText(ls.round)
	if round ~= '' then
		return round
	end
	return fmt((ti().call.selectset or {}).text or 'SET %s', ls.set or '')
end

function T.f_selectTitle(ls)
	-- Two plain assignments: gopher-lua can get a, b = b, a wrong.
	local w1, w2 = ls.wins[1], ls.wins[2]
	if T.localFlipped(ls) then
		w1 = ls.wins[2]
		w2 = ls.wins[1]
	end
	local text = fmt((ti().call.selecttitle or {}).text, T.selectTitleLabel(ls), w1, w2)
	if motif.select_info ~= nil and motif.select_info.title ~= nil and motif.select_info.title.TextSpriteData ~= nil then
		textImgSetText(motif.select_info.title.TextSpriteData, text)
		-- A long round name (WINNERS QUARTER FINALS  1-0) in a big title
		-- font is drawn smaller rather than off the screen.
		if textImgFitWidth ~= nil then
			textImgFitWidth(motif.select_info.title.TextSpriteData)
		end
	end
	return text
end

-- Versus between the two controllers of this machine, under the event's
-- rules, one game at a time (external/script/tournament_match.lua).
function T.f_setupMatch(call, ls)
	main.f_default()
	main.cpuSide[2] = false
	main.motif.vsscreen = true
	main.motif.victoryscreen = true
	main.selectMenu[2] = true
	main.stageMenu = true
	for side = 1, 2 do
		main.teamMenu[side].single = true
		main.teamMenu[side].simul = false
		main.teamMenu[side].tag = false
		main.teamMenu[side].turns = false
	end
	local rules = type(call.rules) == 'table' and call.rules or {}
	local rounds = tonumber(rules.rounds) or 0
	if rounds > 0 then
		main.matchWins.single = {rounds, rounds}
	end
	local time = tonumber(rules.time) or 0
	if time ~= 0 then
		main.roundTime = time
	end
	setGameMode('versus')
	T.f_selectTitle(ls)
	if nakama ~= nil and nakama.setMatchNames ~= nil then
		pcall(nakama.setMatchNames, ls.names[1] or '', ls.names[2] or '')
	end
	main.luaPath = 'external/script/tournament_match.lua'
	hook.run('tournament.f_setupMatch', call)
end

-- Sends the live score of set (scores: {a's games, b's games}) with
-- ready, for the board and the organiser's desk. It does not wait: the
-- answer is dropped, and a newer score of the same key drops the older
-- one's answer. A lost score only leaves the board a game behind. An
-- online set's score names its session (session): once both games sent
-- one, the server knows a game was played in it.
function T.f_sendScore(key, id, set, gen, scores, session)
	if id == nil or set == nil or type(scores) ~= 'table' or not status().connected then
		return false
	end
	return (T.request(key, 'ready', {id = id, set = set, gen = tonumber(gen), score = {scores[1], scores[2]}, session = session}))
end

-- After each game (tournament_match.lua): counts it, sends the live score
-- when the game counted, and, while the set is not decided, asks the
-- server whether the call is still there; a call that is gone (the
-- organiser changed the set) aborts the set. Returns whether the select
-- loop should end.
function T.f_afterGame(winner)
	local ls = T.localSet
	if ls == nil then
		return true
	end
	T.f_recordGame(winner)
	if winner == 1 or winner == 2 then
		local _, scores = T.mapResult(1, ls.wins, ls.swapped)
		T.f_sendScore('setupscore', ls.id, ls.set, ls.gen, scores)
	end
	if not ls.decided and status().connected then
		local answer, _, code = T.call('floor', {id = ls.id, as = 'setup'}, nil, 'tournament')
		if answer ~= nil then
			local c = answer.call
			if type(c) ~= 'table' or c.set ~= ls.set or tonumber(c.gen) ~= ls.gen then
				ls.aborted = true
				ls.ended = answer.ended or {set = ls.set, reason = 'changed'}
			end
		elseif code == 7 then
			ls.aborted = true
			ls.ended = {set = ls.set, reason = 'removed'}
		end
	end
	T.f_selectTitle(ls)
	return ls.decided or ls.aborted
end

-- Plays the set ls of call until it is decided, aborted, or the players
-- leave the select screen ('decided', 'aborted' or 'paused'). The event's
-- rules apply only meanwhile: they are taken back on every way out, errors
-- included, and nothing saves the options while they apply (Config.Save
-- writes the options file, which the rules never touch). T.playing is true
-- meanwhile: the select screen's pop-up stays shut, so that its Game
-- Settings can neither change the rules mid-set nor save them.
function T.f_playSet(call, ls)
	ls.aborted = false
	T.playing = true
	local ok, err = pcall(function()
		if applyLocalMatchRules ~= nil and type(call.rules) == 'table' then
			local applied, why = pcall(applyLocalMatchRules, call.rules)
			if not applied then
				print('Tournament: the event rules were not applied: ' .. tostring(why))
			end
		end
		if main.f_clearShuffleTables ~= nil then
			main.f_clearShuffleTables()
		end
		T.f_setupMatch(call, ls)
		if T.f_beginLocalSides(ls) then
			T.f_selectTitle(ls)
		end
		start.f_selectMode()
	end)
	T.f_endLocalSides(ls)
	if applyLocalMatchRules ~= nil then
		local restored, why = pcall(applyLocalMatchRules, nil)
		if not restored then
			print('Tournament: the options were not restored: ' .. tostring(why))
		end
	end
	T.playing = false
	if nakama ~= nil and nakama.setMatchNames ~= nil then
		pcall(nakama.setMatchNames)
	end
	if not ok then
		error(err, 0)
	end
	if ls.decided then
		return 'decided'
	elseif ls.aborted then
		return 'aborted'
	end
	return 'paused'
end

-- The draw function of a reconnection over draw.
local function connectDraw(draw)
	return function()
		ui.drawBackground()
		draw()
		ui.drawStatus('connecting')
		ui.drawForeground()
		refresh()
	end
end

local function backToLobby()
	bgReset(motif.lobbybgdef.BGDef)
	fadeInInit(info().fadein.FadeData)
	ui.playMusic(true)
	esc(false)
	resetKey()
end

-- The keys of the setup screens.
local function setupKeys()
	return menuKeys()
end

local function extraOnEither(keys)
	return pressedKeys(keys.extra.key, 1) or pressedKeys(keys.extra.key, 2)
end

-- Whether a done key is down on controller pn (any hold time).
local function doneDown(keys, pn)
	return hasKeys(keys) and (tonumber(getInputTime(pn, keys)) or 0) > 0
end

-- Frames a done key must be held on the result screen
-- (tournament.result.hold; 0: a press confirms).
function T.resultHold()
	local r = ti().result or {}
	return math.max(math.floor(tonumber(r.hold) or 60), 0)
end

-- One frame of the result screen's input: confirms on each controller
-- (state.p1, state.p2; a confirm stays confirmed) and the extra key on
-- either. Cancel keys do nothing here. Returns T.decide's answer.
--
-- With hold > 0 a player confirms by holding a done key for hold frames
-- in a row (state.held[pn] counts them). A key must be seen up on this
-- screen first (state.armed[pn]), so a button still held or mashed from
-- the fight never confirms by itself.
function T.resultInput(state, keys, hold)
	hold = tonumber(hold) or 0
	if extraOnEither(keys) then
		return T.decide(state.p1, state.p2, true)
	end
	state.held = state.held or {0, 0}
	state.armed = state.armed or {false, false}
	for pn = 1, 2 do
		local k = 'p' .. pn
		if not state[k] then
			if hold <= 0 then
				if pressedKeys(keys.done.key, pn) then
					state[k] = true
				end
			elseif not doneDown(keys.done.key, pn) then
				state.armed[pn] = true
				state.held[pn] = 0
			elseif state.armed[pn] then
				state.held[pn] = state.held[pn] + 1
				if state.held[pn] >= hold then
					state[k] = true
					state.held[pn] = 0
				end
			end
		end
	end
	return T.decide(state.p1, state.p2, false)
end

-- One frame of the call screen's input: confirm on a controller toggles
-- that player here, the extra key on either swaps sides while not both
-- are here. Returns 'here' (a player's state changed), 'swap', 'start'
-- (both here) or nil.
function T.callInput(state, keys)
	if not (state.here[1] and state.here[2]) and extraOnEither(keys) then
		state.swapped = not state.swapped
		state.here = {state.here[2], state.here[1]}
		return 'swap'
	end
	local changed = false
	for pn = 1, 2 do
		if pressedKeys(keys.done.key, pn) then
			state.here[pn] = not state.here[pn]
			changed = true
		end
	end
	if state.here[1] and state.here[2] then
		return 'start'
	end
	return changed and 'here' or nil
end

-- The a_here and b_here of the players here on P1 and P2.
function T.hereFlags(here, swapped)
	if swapped then
		return here[2] == true, here[1] == true
	end
	return here[1] == true, here[2] == true
end

-- Draws box filled from its x1 towards x2 by fill (0-1); nothing at 0.
function T.drawFill(box, fill)
	if type(box) ~= 'table' or not box.visible or box.RectData == nil or fill <= 0 then
		return
	end
	local c = box.coords
	local x2 = c[1] + (c[3] - c[1]) * math.min(fill, 1)
	rectSetWindow(box.RectData, c[1], c[2], x2 + 1, c[4] + 1)
	rectUpdate(box.RectData)
	rectDraw(box.RectData)
end

local function drawSetupHeader(setup)
	local c = ti().call
	ui.drawPanels(c.panel)
	if type(setup) == 'table' then
		ui.drawText(c.setup, fmt(c.setup.text, T.setupLabel(setup)))
		if setup.stream then
			ui.drawText(c.stream, c.stream.text)
		end
	end
end

-- The result screen of a decided set: each player confirms on their own
-- controller, the extra key asks whether to dispute; then the report is
-- queued and sent. Returns once it is answered (or saved for later), or
-- when poll shows the call gone.
function T.f_resultScreen(ls, poll)
	local r = ti().result
	local keys = setupKeys()
	local hold = T.resultHold()
	local state = {p1 = false, p2 = false, held = {0, 0}, armed = {false, false}}
	local winnerName = ls.names[ls.winnerSide] or ''
	local w, l = ls.wins[ls.winnerSide], ls.wins[3 - ls.winnerSide]
	local function stateText(pn)
		local st = r.state.text or {}
		if state['p' .. pn] then
			return st.confirmed
		elseif state.held[pn] > 0 and st.holding ~= nil and st.holding ~= '' then
			return st.holding
		end
		return st.waiting
	end
	local function draw(line)
		ui.drawPanels(r.panel)
		ui.drawText(r.title, fmt(r.title.text, winnerName, w, l))
		ui.drawText(r.p1, fmt(r.p1.text, ls.names[1] or ''))
		ui.drawText(r.p2, fmt(r.p2.text, ls.names[2] or ''))
		ui.drawText(r.p1state, stateText(1))
		ui.drawText(r.p2state, stateText(2))
		if hold > 0 then
			for pn, bar in ipairs({r.p1bar, r.p2bar}) do
				local fill = state['p' .. pn] and 1 or state.held[pn] / hold
				T.drawFill(bar, fill)
			end
		end
		if line ~= nil and state.alert then
			T.drawAlert(r.hint, r.alert, line)
		else
			ui.drawText(r.hint, line or r.hint.text)
		end
	end
	local guard = T.inputGuardFrames
	local decision = nil
	resetKey()
	while decision == nil do
		if poll ~= nil and poll() == 'gone' then
			return 'ended'
		end
		if esc() then
			esc(false)
		end
		if guard > 0 then
			guard = guard - 1
		else
			local d = T.resultInput(state, keys, hold)
			if d == 'dispute' then
				ui.snd(info().cursor.done.snd)
				if T.f_ask('dispute', nil, function() draw() end) == 'yes' then
					decision = 'dispute'
				end
				-- The key that answered the question must be let go first.
				state.held, state.armed = {0, 0}, {false, false}
				guard = T.inputGuardFrames
			elseif d == 'report' then
				ui.snd(info().cursor.done.snd)
				decision = 'report'
			end
		end
		frame(function()
			draw()
		end)
	end
	local winner, scores = T.mapResult(ls.winnerSide, ls.wins, ls.swapped)
	local report = {id = ls.id, set = ls.set, gen = ls.gen, winner = winner, scores = scores,
		disputed = decision == 'dispute' or nil}
	T.f_queueReport(report)
	T.f_flushReports()
	local line = r.sent.text
	local deadline = now() + T.reportWaitSeconds
	local shown = nil
	while true do
		T.f_flushReports()
		local a = T.f_reportAnswer(report)
		if shown == nil then
			if a ~= nil and a.kind == 'done' and type(a.answer) == 'table' then
				local res = a.answer.result
				if res == 'disputed' then
					line = r.disputed.text
					state.alert = true
				elseif res == 'superseded' then
					line = fmt((ti().call.ended.text or {})[a.answer.reason or 'changed'], ls.set)
				else
					line = r.recorded.text
				end
				shown = now()
			elseif a ~= nil and a.kind == 'refused' then
				-- Dropped from the queue: it will not be sent.
				line = r.refused.text
				state.alert = true
				shown = now()
			elseif now() >= deadline or not status().connected then
				line = r.saved.text
				shown = now()
			end
		elseif now() - shown >= 2 then
			return decision
		end
		frame(function()
			draw(line)
		end)
	end
end

-- The paused set: the players left the select screen before the set was
-- decided. Confirm goes on; the extra key asks whether to send the set to
-- the organiser as a disputed claim with the leader as the winner (not
-- with a level score); cancel leaves setup mode (the score is kept for when it comes
-- back). Returns 'resume', 'sent', 'leave' or 'ended' (poll shows the call
-- gone).
function T.f_pausedScreen(ls, poll, setup)
	local c = ti().call
	local keys = setupKeys()
	local level = ls.wins[1] == ls.wins[2]
	local guard = T.inputGuardFrames
	resetKey()
	local function draw()
		drawSetupHeader(setup)
		ui.drawText(c.set, fmt(c.set.text, ls.set or '', ''))
		ui.drawText(c.p1, fmt(c.p1.text, ls.names[1] or ''))
		ui.drawText(c.vs, c.vs.text)
		ui.drawText(c.p2, fmt(c.p2.text, ls.names[2] or ''))
		ui.drawText(c.paused, fmt(c.paused.text, ls.wins[1], ls.wins[2]))
		ui.drawText(c.resume, (c.resume.text or {})[level and 'level' or 'both'] or '')
	end
	while true do
		if poll ~= nil and poll() == 'gone' then
			return 'ended'
		end
		if guard > 0 then
			guard = guard - 1
		elseif ui.cancelPressed(keys) then
			ui.snd(info().cancel.snd)
			if T.f_ask('leavesetup', nil, draw) == 'yes' then
				return 'leave'
			end
			guard = T.inputGuardFrames
		elseif extraOnEither(keys) then
			if not level then
				ui.snd(info().cursor.done.snd)
				if T.f_ask('sendset', nil, draw) == 'yes' then
					local side = ls.wins[1] > ls.wins[2] and 1 or 2
					local winner, scores = T.mapResult(side, ls.wins, ls.swapped)
					T.f_queueReport({id = ls.id, set = ls.set, gen = ls.gen, winner = winner, scores = scores, disputed = true})
					T.f_flushReports()
					return 'sent'
				end
				guard = T.inputGuardFrames
			end
		elseif pressedKeys(keys.done.key, 1) or pressedKeys(keys.done.key, 2) then
			ui.snd(info().cursor.done.snd)
			return 'resume'
		end
		frame(draw)
	end
end

-- Whether this machine's prefs say it is a setup of tournament id on the
-- connected server.
function T.isSetupOf(id)
	local p = T.f_prefs().setup
	return type(p) == 'table' and p.id ~= nil and tostring(p.id) == tostring(id)
		and tostring(p.server or '') == T.serverKey()
end

-- USE AS SETUP: a machine that is not a setup of id yet names the setup
-- first (textinput.text.setupjoin, starting from the name it joined with
-- last); cancel goes back without joining, and an empty name leaves the
-- name to the server (the account name).
function T.f_useAsSetup(id)
	local name = nil
	if not T.isSetupOf(id) then
		local last = T.f_prefs().setupname
		name = lobby.f_input('setupjoin', type(last) == 'string' and last or '', 24)
		if name == nil then
			return
		end
		name = tostring(name):match('^%s*(.-)%s*$')
	end
	T.f_setupMode(id, name)
end

-- Setup mode for tournament id: joins as a setup (S0), waits for a call
-- (S1), shows the call until both players are here (S2), plays the set
-- (S3) and reports it (S4). name, when given, is the setup's name for the
-- join ('': the server's default); a machine that is a setup already
-- joins without one.
function T.f_setupMode(id, name)
	local keys = setupKeys()
	local c = ti().call
	local st = {floor = nil, callKey = nil, here = {false, false}, swapped = false, endedKey = nil, ended = nil,
		polledAt = now(), sentHere = nil, spent = nil}
	local fp = nil
	-- The floor's call, unless this machine is done with it: it reported
	-- the set, or it just left the set (st.spent) and no poll sent after
	-- that has answered yet. A floor from before the report (the call
	-- still playing, or called with both players here) must not start the
	-- set again.
	local function liveCall()
		local call = st.floor and st.floor.call
		if type(call) ~= 'table' then
			return nil
		end
		if T.f_reported(id, call.set, call.gen) then
			return nil
		end
		if st.spent ~= nil and st.spent.key == tostring(call.set) .. '/' .. tostring(call.gen) then
			return nil
		end
		return call
	end
	local function drawCurrent()
		local f = st.floor or {}
		drawSetupHeader(f.setup)
		local s = f.setup or {}
		local call = liveCall()
		if s.state == 'pending' then
			ui.drawText(c.wait, c.wait.text)
			ui.drawText(c.check, fmt(c.check.text, s.check or ''))
		elseif type(call) ~= 'table' then
			ui.drawText(c.idle, c.idle.text)
		else
			local p1, p2 = T.sideNames(call, st.swapped)
			ui.drawText(c.title, c.title.text)
			ui.drawText(c.set, fmt(c.set.text, call.set or '', T.roundText(call.round)))
			ui.drawText(c.p1, fmt(c.p1.text, p1))
			ui.drawText(c.vs, c.vs.text)
			ui.drawText(c.p2, fmt(c.p2.text, p2))
			local t1, t2 = c.p1state.text or {}, c.p2state.text or {}
			ui.drawText(c.p1state, st.here[1] and t1.ready or t1.waiting)
			ui.drawText(c.p2state, st.here[2] and t2.ready or t2.waiting)
			ui.drawText(c.bestof, fmt(c.bestof.text, tonumber(call.best_of) or 3))
			ui.drawText(c.rules, fmt(c.rules.text, T.rulesSummary(call.rules)))
			local waited = math.floor((tonumber(call.waited) or 0) + now() - st.polledAt)
			ui.drawText(c.timer, fmt(c.timer.text, math.floor(waited / 60), waited % 60))
			if not (st.here[1] and st.here[2]) then
				ui.drawText(c.swap, c.swap.text)
			end
			ui.drawText(c.hint, c.hint.text)
		end
		if st.ended ~= nil then
			ui.drawText(c.ended, fmt((c.ended.text or {})[st.ended.reason or ''] or '', st.ended.set or ''))
		end
	end
	local join = {id = id, action = 'join'}
	if type(name) == 'string' and name ~= '' then
		join.name = name
	end
	local answer, err, code = T.call('setup', join, drawCurrent, 'tournamentsetup')
	if answer == nil then
		if err ~= 'cancel' then
			warn(serverError(err, code))
		end
		return
	end
	local pr = T.f_prefs()
	pr.setup = {server = T.serverKey(), id = id}
	if type(name) == 'string' then
		pr.setupname = name
	end
	T.f_savePrefs()
	st.floor = answer
	fp = T.newPoller('floor', {id = id, as = 'setup'}, T.pollSeconds.setup, id)
	fp.data = answer
	fp.at = now() + fp.seconds
	local conn = {}
	local guard = T.inputGuardFrames
	local function takeFloor(f)
		st.floor = f
		st.polledAt = now()
		local e = f.ended
		if type(e) == 'table' then
			local k = tostring(e.set) .. '/' .. tostring(e.gen) .. '/' .. tostring(e.reason)
			if k ~= st.endedKey then
				st.endedKey = k
				st.ended = e
			end
		end
	end
	takeFloor(answer)
	-- Whether the call of ls is gone (a poll for the paused and result
	-- screens): 'gone' or nil.
	local function pollFor(ls)
		return function()
			T.f_keepConnected(conn, connectDraw(drawCurrent))
			T.f_flushReports()
			if T.pollTick(fp) then
				takeFloor(fp.data)
			end
			if fp.code == 7 then
				return 'gone'
			end
			local call = st.floor and st.floor.call
			if type(call) ~= 'table' or call.set ~= ls.set or tonumber(call.gen) ~= ls.gen then
				return 'gone'
			end
			return nil
		end
	end
	local function playCall(call)
		local ls = T.localSet
		if ls == nil or ls.id ~= id or ls.set ~= call.set or ls.gen ~= tonumber(call.gen) then
			ls = T.newLocalSet(id, call, st.swapped)
			T.localSet = ls
		end
		while true do
			local r = T.f_playSet(call, ls)
			backToLobby()
			if r == 'decided' then
				T.f_resultScreen(ls, pollFor(ls))
				T.localSet = nil
				break
			elseif r == 'aborted' then
				T.localSet = nil
				st.ended = ls.ended
				break
			end
			local p = T.f_pausedScreen(ls, pollFor(ls), st.floor and st.floor.setup)
			if p == 'sent' or p == 'ended' then
				T.localSet = nil
				break
			elseif p == 'leave' then
				return 'leave'
			end
		end
		-- Done with this call: it waits for a poll sent from now on, and
		-- the players start again from not here.
		st.spent = {key = tostring(call.set) .. '/' .. tostring(call.gen), after = fp.seq}
		st.callKey = nil
		st.here = {false, false}
		st.swapped = false
		T.pollNow(fp)
		guard = T.inputGuardFrames
		return nil
	end
	backToLobby()
	while true do
		if not T.f_keepConnected(conn, connectDraw(drawCurrent)) then
			-- Offline: the screen stays; reports wait in the file.
		elseif conn.reconnected then
			conn.reconnected = false
			T.pollNow(fp)
		end
		T.f_flushReports()
		if T.pollTick(fp) then
			takeFloor(fp.data)
		end
		if st.spent ~= nil and fp.answered > st.spent.after then
			-- A poll sent after the set answered: its floor is the truth.
			st.spent = nil
			if fp.data ~= nil then
				takeFloor(fp.data)
			end
		end
		if fp.code == 7 then
			-- This machine is no longer a setup of the tournament.
			st.ended = {reason = 'removed'}
			pr.setup = nil
			T.f_savePrefs()
			for _ = 1, 120 do
				frame(drawCurrent)
			end
			return
		end
		local f = st.floor or {}
		local call = liveCall()
		local key = call and (tostring(call.set) .. '/' .. tostring(call.gen)) or nil
		if key ~= st.callKey then
			st.callKey = key
			if call ~= nil then
				local ls = T.localSet
				st.swapped = ls ~= nil and ls.set == call.set and ls.gen == tonumber(call.gen) and ls.swapped or false
				local a, b = call.a_here == true, call.b_here == true
				st.here = st.swapped and {b, a} or {a, b}
				st.ended = nil
			end
		end
		-- The ready answer of a player's state.
		local ra = T.response('ready')
		if ra ~= nil and ra.result == 'superseded' then
			T.pollNow(fp)
		end
		if guard > 0 then
			guard = guard - 1
		elseif ui.cancelPressed(keys) then
			ui.snd(info().cancel.snd)
			local a = T.f_ask('leavesetup', {'yes', 'unregister', 'no'}, drawCurrent)
			if a == 'yes' then
				return
			elseif a == 'unregister' then
				local left, e2, c2 = T.call('setup', {id = id, action = 'leave'}, drawCurrent)
				if left ~= nil or c2 == 7 then
					pr.setup = nil
					T.f_savePrefs()
					return
				elseif e2 ~= 'cancel' then
					warn(serverError(e2, c2))
				end
			end
			guard = T.inputGuardFrames
		elseif call ~= nil and call.state == 'playing' then
			-- A set already being played (this machine restarted, or the
			-- players went on): straight to the game.
			if playCall(call) == 'leave' then
				return
			end
		elseif call ~= nil and f.setup ~= nil and f.setup.state ~= 'pending' then
			local r = T.callInput(st, keys)
			if r == 'here' or r == 'swap' then
				ui.snd(info().cursor.move.snd)
				local ah, bh = T.hereFlags(st.here, st.swapped)
				T.request('ready', 'ready', {id = id, set = call.set, gen = tonumber(call.gen), a_here = ah, b_here = bh})
			elseif r == 'start' then
				ui.snd(info().cursor.done.snd)
				local a, e2, c2 = T.call('ready', {id = id, set = call.set, gen = tonumber(call.gen), a_here = true,
					b_here = true, playing = true}, drawCurrent)
				if a ~= nil and a.result == 'ok' then
					if playCall(type(a.call) == 'table' and a.call or call) == 'leave' then
						return
					end
				elseif a ~= nil then
					-- superseded: the call is gone.
					st.ended = {set = call.set, reason = a.reason or 'changed'}
					T.pollNow(fp)
				elseif c2 == -1 and e2 ~= 'cancel' then
					-- No answer: the set is played anyway, and its report waits.
					if playCall(call) == 'leave' then
						return
					end
				else
					st.here = {false, false}
					if e2 ~= 'cancel' then
						warn(serverError(e2, c2))
					end
				end
				guard = T.inputGuardFrames
			end
		end
		frame(drawCurrent)
	end
end

-- ---------------------------------------------------------------------------
-- The venue board

local function personName(p)
	return type(p) == 'table' and (p.name or '') or ''
end

-- The live score of a set being played (games: {a's games, b's games},
-- from the server's call) as tournament.board.games.text (2-1), or nil.
function T.gamesText(games)
	if type(games) ~= 'table' or games[1] == nil then
		return nil
	end
	local text = ((ti().board or {}).games or {}).text or '%d-%d'
	return fmt(text, tonumber(games[1]) or 0, tonumber(games[2]) or 0)
end

-- The most bracket pages the board shows (tournament.board.bracketpages;
-- 0: none, and the board does not ask for the event).
function T.boardBracketPages()
	local n = tonumber((ti().board or {}).bracketpages)
	if n == nil then
		return 3
	end
	return math.max(0, math.floor(n))
end

-- Whether pool n has a set still to play (before the start: it is drawn).
local function poolOpen(view, n)
	if view.state == 'open' then
		return true
	end
	for _, s in ipairs(view.sets or {}) do
		if s.phase == 'pools' and tonumber(s.pool) == n and s.status ~= 'done' and s.status ~= 'dead' then
			return true
		end
	end
	return false
end

-- The board's bracket pages from view (the get answer) and board (the
-- floor as board: what is on the setups), at most max: {kind = 'chart',
-- chart, cam}. Brackets give C.boardCameras' tiles (double elimination:
-- winners, losers, and finals while a grand final is ready or on a setup,
-- or once the event is over); pools that still have sets to play give
-- their grid; Swiss gives the top of its chart (a grid wider than the
-- window gives a second tile with its right end). Each chart page gets its
-- first tile before any gets a second. The board is public: nobody's own
-- sets stand out, and a redraw's players stay hidden until the call.
function T.boardChartPages(view, board, max)
	local out = {}
	max = math.floor(tonumber(max) or 0)
	if type(view) ~= 'table' or max <= 0 then
		return out
	end
	local v = copy(view)
	v.you = nil
	local onSetup = {}
	for _, c in ipairs(type(board) == 'table' and board.on_setups or {}) do
		if type(c) == 'table' and c.set ~= nil then
			onSetup[c.set] = true
		end
	end
	local cw = chartWindow(ti().bracket)
	local groups = {}
	for _, p in ipairs(C.pages(v)) do
		local ch = buildChart(v, p, board, true)
		local tiles = {}
		if ch.layout ~= nil then
			local show = true
			if p.kind == 'finals' and v.state ~= 'finished' then
				show = false
				for _, s in ipairs(C.pageSets(v, p)) do
					if s.bracket == 'GF' and (s.status == 'ready' or onSetup[s.id]) then
						show = true
					end
				end
			end
			if show then
				tiles = C.boardCameras(ch.layout, cw.innerW, cw.innerH, max)
			end
		elseif ch.grid ~= nil and #ch.grid.rows > 0 then
			if p.kind == 'swiss' or poolOpen(v, p.n) then
				-- A grid wider than the window gets a second tile at its
				-- right end, where the totals are.
				local gw = chartWindow(ti().pools)
				local last = C.gridCamera(ch.grid, {row = 1, col = ch.grid.cols}, nil, gridGeometry(), gw.innerW, gw.innerH)
				tiles = {{x = 0, y = 0}}
				if last.x > 0 then
					table.insert(tiles, {x = last.x, y = 0})
				end
			end
		end
		table.insert(groups, {chart = ch, tiles = tiles, take = 0})
	end
	local taken = 0
	for round = 1, max do
		for _, g in ipairs(groups) do
			if taken < max and g.tiles[round] ~= nil then
				g.take = round
				taken = taken + 1
			end
		end
	end
	for _, g in ipairs(groups) do
		for i = 1, g.take do
			table.insert(out, {kind = 'chart', chart = g.chart, cam = g.tiles[i], rows = {}, next = {}})
		end
	end
	return out
end

-- The board's pages from a board answer (the floor as board): rows gives
-- the rows a page shows ({live, next, recent, standings}; the screenpack's
-- visibleitems by default). Pages, in order: ON THE SETUPS with UP NEXT
-- (more pages when the setups do not fit), RECENT RESULTS, bracket pages
-- (with view, the get answer: T.boardChartPages), and STANDINGS (pools,
-- Swiss or finished); a page with nothing to show is left out, and an
-- empty board has one empty page. Each page: {kind, rows, next}.
function T.boardPages(board, rows, view)
	board = type(board) == 'table' and board or {}
	rows = rows or {}
	local bd = ti().board
	local liveRows = math.max(1, rows.live or bd.live.visibleitems or 6)
	local nextRows = math.max(1, rows.next or bd.next.visibleitems or 6)
	local recentRows = math.max(1, rows.recent or liveRows)
	local standingRows = math.max(1, rows.standings or liveRows)
	local pages = {}
	local live = {}
	for _, x in ipairs(board.on_setups or {}) do
		table.insert(live, {setup = T.setupLabel(x), round = T.roundText(x.round), p1 = personName(x.a), p2 = personName(x.b),
			state = x.state, waited = tonumber(x.waited) or 0, stream = x.stream == true, set = x.set,
			games = T.gamesText(x.state == 'playing' and x.games or nil)})
	end
	local upNext = {}
	for i, x in ipairs(board.up_next or {}) do
		if i > nextRows then
			break
		end
		local p1, p2 = personName(x.a), personName(x.b)
		if x.hidden then
			p1, p2 = T.hiddenText(), T.hiddenText()
		end
		table.insert(upNext, {round = T.roundText(x.round), p1 = p1, p2 = p2, set = x.set})
	end
	if #live > 0 or #upNext > 0 then
		local i = 1
		repeat
			local page = {kind = 'live', rows = {}, next = upNext}
			for k = i, math.min(#live, i + liveRows - 1) do
				table.insert(page.rows, live[k])
			end
			table.insert(pages, page)
			i = i + liveRows
		until i > #live
	end
	local recent = {}
	for i, x in ipairs(board.recent or {}) do
		if i > recentRows then
			break
		end
		local winner = x.winner == 'b' and personName(x.b) or personName(x.a)
		table.insert(recent, {round = T.roundText(x.round), p1 = personName(x.a), p2 = personName(x.b), winner = winner,
			scores = type(x.scores) == 'table' and x.scores[1] ~= nil and x.scores or nil, set = x.set,
			setup = x.setup and T.setupLabel(x.setup) or ''})
	end
	if #recent > 0 then
		table.insert(pages, {kind = 'recent', rows = recent, next = {}})
	end
	if view ~= nil then
		for _, p in ipairs(T.boardChartPages(view, board, T.boardBracketPages())) do
			table.insert(pages, p)
		end
	end
	local standings = {}
	for i, x in ipairs(board.standings or {}) do
		if i > standingRows then
			break
		end
		table.insert(standings, {place = tonumber(x.place) or i, name = x.name or '', tag = x.tag or ''})
	end
	if #standings > 0 then
		table.insert(pages, {kind = 'standings', rows = standings, next = {}})
	end
	if #pages == 0 then
		table.insert(pages, {kind = 'empty', rows = {}, next = {}})
	end
	return pages
end

-- The board of tournament id as a state: {poller, view, pages, page,
-- frames}. T.boardTick polls and builds the pages again when an answer
-- changed (an unchanged answer keeps what is drawn), and turns the page
-- every tournament.board.pagetime frames. With bracket pages the board
-- also polls the event (get, the server's read class: 12 a minute of its
-- 60), and at once when the floor changed.
function T.newBoard(id)
	local b = {poller = T.newPoller('floor', {id = id, as = 'board'}, T.pollSeconds.board, id), page = 1, frames = 0}
	if T.boardBracketPages() > 0 then
		b.view = T.newPoller('get', {id = id}, T.pollSeconds.board, id)
	end
	b.pages = T.boardPages(nil)
	return b
end

function T.boardTurn(b)
	b.page = b.page % #b.pages + 1
	b.frames = 0
end

function T.boardTick(b, t)
	local changed = T.pollTick(b.poller, t)
	if changed and b.view ~= nil then
		T.pollNow(b.view)
	end
	if b.view ~= nil and T.pollTick(b.view, t) then
		changed = true
	end
	if changed then
		b.pages = T.boardPages(b.poller.data, nil, b.view and b.view.data)
		if b.page > #b.pages then
			b.page = 1
		end
	end
	b.frames = b.frames + 1
	local pagetime = tonumber(ti().board.pagetime) or 600
	if pagetime > 0 and b.frames >= pagetime then
		T.boardTurn(b)
	end
end

local function drawBoard(b)
	local bd = ti().board
	local f = b.poller.data or {}
	ui.drawPanels(bd.panel)
	ui.drawText(bd.title, fmt(bd.title.text, f.name or ''))
	ui.drawText(bd.phase, fmt(bd.phase.text, phaseText(f.state, f.phase)))
	local page = b.pages[b.page] or {kind = 'empty', rows = {}, next = {}}
	local lv = bd.live
	local function rowPos(pos, i)
		return pos[1] + (i - 1) * lv.spacing[1], pos[2] + (i - 1) * lv.spacing[2]
	end
	if page.kind == 'empty' then
		ui.drawText(bd.empty, bd.empty.text)
	elseif page.kind == 'live' then
		ui.drawText(lv.header, lv.header.text)
		for i, r in ipairs(page.rows) do
			local x, y = rowPos(lv.pos, i)
			ui.drawElement(lv.row, x, y, '')
			ui.drawText(lv.setup, fmt(lv.setup.text, r.setup), x, y)
			ui.drawText(lv.p1, fmt(lv.p1.text, r.p1), x, y)
			ui.drawText(lv.vs, lv.vs.text, x, y)
			ui.drawText(lv.p2, fmt(lv.p2.text, r.p2), x, y)
			if r.games ~= nil then
				ui.drawText(lv.score, r.games, x, y)
			elseif r.state ~= 'playing' then
				ui.drawText(lv.score, fmt((bd.waiting or {}).text, math.floor(r.waited / 60)), x, y)
			end
		end
		local nx = bd.next
		if #page.next > 0 then
			ui.drawText(nx.header, nx.header.text)
			for i, r in ipairs(page.next) do
				local x = nx.pos[1] + (i - 1) * nx.spacing[1]
				local y = nx.pos[2] + (i - 1) * nx.spacing[2]
				ui.drawText(nx.round, fmt(nx.round.text, r.round), x, y)
				ui.drawText(nx.pair, fmt(nx.pair.text, r.p1, r.p2), x, y)
			end
		end
	elseif page.kind == 'recent' then
		local rc = bd.recent
		ui.drawText(rc.header, rc.header.text)
		for i, r in ipairs(page.rows) do
			local x, y = rowPos(rc.pos, i)
			ui.drawElement(lv.row, x, y, '')
			ui.drawText(lv.setup, fmt(lv.setup.text, r.round), x, y)
			ui.drawText(lv.p1, fmt(lv.p1.text, r.p1), x, y)
			ui.drawText(lv.vs, lv.vs.text, x, y)
			ui.drawText(lv.p2, fmt(lv.p2.text, r.p2), x, y)
			if r.scores ~= nil then
				ui.drawText(lv.score, fmt(lv.score.text, tonumber(r.scores[1]) or 0, tonumber(r.scores[2]) or 0), x, y)
			else
				ui.drawText(lv.score, fmt((ti().sets.state.text or {}).won, r.winner), x, y)
			end
		end
	elseif page.kind == 'chart' then
		T.drawChart(page.chart, page.cam, nil, nil)
	elseif page.kind == 'standings' then
		local sd = bd.standings
		ui.drawText(sd.header, sd.header.text)
		for i, r in ipairs(page.rows) do
			local x, y = rowPos(sd.pos, i)
			ui.drawText(sd.place, fmt(sd.place.text, r.place), x, y)
			ui.drawText(sd.name, fmt(sd.name.text, r.name), x, y)
			ui.drawText(sd.tag, fmt(sd.tag.text, r.tag), x, y)
		end
	end
end

-- The venue board of tournament id: read only; cancel leaves, the extra
-- key turns the page.
function T.f_board(id)
	local b = T.newBoard(id)
	local keys = menuKeys()
	local conn = {}
	local guard = T.inputGuardFrames
	resetKey()
	while true do
		if not T.f_keepConnected(conn, connectDraw(function()
			drawBoard(b)
		end)) then
			-- Offline: the board keeps what it shows.
		elseif conn.reconnected then
			conn.reconnected = false
			T.pollNow(b.poller)
			if b.view ~= nil then
				T.pollNow(b.view)
			end
		end
		T.boardTick(b)
		if guard > 0 then
			guard = guard - 1
		elseif ui.cancelPressed(keys) then
			ui.snd(info().cancel.snd)
			return
		elseif pressedKeys(keys.extra.key) then
			ui.snd(info().cursor.move.snd)
			T.boardTurn(b)
		end
		frame(function()
			drawBoard(b)
		end)
	end
end

-- ---------------------------------------------------------------------------
-- Online sets (phase 3)
--
-- An online call (the organiser's venue setting PLAY ONLINE or SETUPS
-- FIRST) is played between the two players' own games. Each player says
-- READY on the event screen; once both are ready the server makes the
-- set's session (ikemen_session, mode tournament). Each game then joins it,
-- begins a tournament set in the engine's ranked set (nakama.beginSet),
-- opens the P2P session and plays the set through the ranked flow
-- (start.lua). When the set is decided, each game claims its result
-- through the engine's claim queue (nakama.submitRankedSet), and the screen
-- after the set (T.f_onlineSetOver) shows the server's answer.

-- The reasons a session did not come up that the server takes (ready
-- {failed}); any other is sent as p2p.
local failReasons = {p2p = true, p2p_old = true, session_failed = true, cancel = true}

-- The answers to this game's tournament claims, by claim id
-- ("t:<id>:<set>:<gen>"): {status, final, answer}. The engine's claim
-- queue (src/nakama_ranked_queue.go) sends them: recorded, disputed or
-- superseded (final), waiting (sent again), refused, error (no answer) or
-- expired.
T.claimAnswers = {}

if nakama ~= nil and nakama.on ~= nil then
	nakama.on('tournament_result', function(_, ev)
		local p = type(ev.payload) == 'table' and ev.payload or {}
		local key = tostring(p.set_id or '')
		if key == '' then
			return
		end
		local st = tostring(p.status or '')
		print('Tournament set ' .. key .. ' claim: ' .. st .. (ev.error ~= nil and (': ' .. tostring(ev.error)) or ''))
		-- A failed send does not hide an answer that came before it.
		local had = T.claimAnswers[key]
		if st == 'error' and had ~= nil and had.status ~= 'error' then
			return
		end
		T.claimAnswers[key] = {status = st, final = p.final == true, answer = p.answer}
	end, 'tournament')
end

-- The online set being played: {id, set, gen}, or nil.
T.onlineSet = nil
-- The online call this game is joining ("<id>:<set>:<gen>"), or nil.
T.onlineJoining = nil

-- The two sides of an online call for this game: the user ids by side
-- ({a = ..., b = ...}), the host's side and the guest's side. me is this
-- account's user id; call.peer is the other player's.
function T.onlineSides(call, me)
	local side = call.side == 'b' and 'b' or 'a'
	local other = side == 'a' and 'b' or 'a'
	local users = {[side] = me, [other] = call.peer or ''}
	local host = call.host == true and side or other
	return users, host, host == 'a' and 'b' or 'a'
end

-- Calls step() each frame until it answers true or false (returned), the
-- player cancels ('cancel') or frames pass ('timeout'). draw() draws a
-- frame.
function T.waitFrames(frames, step, draw)
	local n = 0
	while frames == nil or n < frames do
		local r = step()
		if r ~= nil then
			return r
		end
		if esc() or ui.cancelPressed(menuKeys()) then
			esc(false)
			ui.snd(info().cancel.snd)
			return 'cancel'
		end
		draw()
		n = n + 1
	end
	return 'timeout'
end

-- The select screen's title of the online set: SET W2-1  1-0, the games
-- of a, then of b (the ranked set keeps players in that order).
function T.f_onlineSelectTitle()
	local os_ = T.onlineSet
	if os_ == nil then
		return
	end
	local wins = {0, 0}
	if nakama ~= nil and nakama.rankedSet ~= nil then
		local ok, rs = pcall(nakama.rankedSet)
		if ok and type(rs) == 'table' and rs.kind == 'tournament' then
			wins = {tonumber(rs.p1_wins) or 0, tonumber(rs.p2_wins) or 0}
		end
	end
	T.f_selectTitle({set = os_.set, round = os_.round, wins = wins})
end

if hook ~= nil and hook.add ~= nil then
	hook.add('start.f_selectReset', 'tournament', T.f_onlineSelectTitle)
end

-- After each game of the online set: sends the ranked set's score (the
-- games of a, then of b) when a game counted since the last one sent,
-- with the session's id. Both games send it; the server keeps the last,
-- and both games' scores are its evidence that a game was played.
function T.f_onlineScore()
	local os_ = T.onlineSet
	if os_ == nil or nakama == nil or nakama.rankedSet == nil then
		return false
	end
	local ok, rs = pcall(nakama.rankedSet)
	if not ok or type(rs) ~= 'table' or rs.kind ~= 'tournament' then
		return false
	end
	local scores = {tonumber(rs.p1_wins) or 0, tonumber(rs.p2_wins) or 0}
	local last = os_.sent or {0, 0}
	if scores[1] == last[1] and scores[2] == last[2] then
		return false
	end
	os_.sent = scores
	return T.f_sendScore('onlinescore', os_.id, os_.set, os_.gen, scores, os_.session)
end

-- Versus between the two games of an online set, one character a side,
-- as the netplay menu's versus (the mode ik_rematch's online menu runs
-- in). The match rules are the call's: the host plays by the ranked set's
-- rules and the guest checks them (nakama.beginSet).
function T.f_setupOnlineSet(call)
	main.f_default()
	main.cpuSide[2] = false
	main.motif.vsscreen = true
	main.motif.victoryscreen = true
	main.orderSelect[1] = true
	main.orderSelect[2] = true
	main.pauseMenu = false
	main.selectMenu[2] = true
	main.stageMenu = true
	for side = 1, 2 do
		main.teamMenu[side].single = true
		main.teamMenu[side].simul = false
		main.teamMenu[side].tag = false
		main.teamMenu[side].turns = false
	end
	setGameMode('netplayversus')
	setHomeTeam(1)
	T.f_onlineSelectTitle()
	hook.run('tournament.f_setupOnlineSet', call)
end

-- Whether the netplay session with the other game broke, rather than
-- ended by this player's choice: its menus no longer run in step
-- (nakama.sessionFrame) and the engine says why (getSessionWarning: the
-- other player was lost in a fight, or the next game could not
-- synchronize with them). Leaving by this player (Esc) ends the session
-- with no warning; leaving the select screen ends it in both games at
-- once, still running. Returns true and the warning. The warning is
-- taken (the engine's getSessionWarning clears it).
function T.f_onlineSessionBroke()
	if nakama == nil or nakama.sessionFrame == nil or getSessionWarning == nil then
		return false
	end
	local okFrame, _, running = pcall(nakama.sessionFrame)
	if not okFrame or running then
		return false
	end
	local okWarn, warning = pcall(getSessionWarning)
	if not okWarn or type(warning) ~= 'string' or warning == '' then
		return false
	end
	return true, warning
end

-- After the online set's select loop (start.f_selectMode) returned: when
-- the set of call is still undecided after at least one game and the
-- session with the other game broke (T.f_onlineSessionBroke: their game
-- quit, crashed or lost its connection), the other player forfeits the
-- set. This game claims it (no scores: the forfeit decides it, not the
-- games) and shows the screen after the set (WAITING FOR YOUR OPPONENT,
-- RECORDED once the other claim or confirm_seconds count it). Before any
-- game the session just ended (nothing played, the call is called
-- again), and a set already decided was claimed by the ranked flow.
-- Returns whether it claimed.
function T.f_onlineOpponentLeft(call)
	if nakama == nil or nakama.rankedSet == nil or nakama.rankedSetForfeit == nil then
		return false
	end
	local ok, rs = pcall(nakama.rankedSet)
	if not ok or type(rs) ~= 'table' or not rs.active or rs.kind ~= 'tournament' or rs['local'] then
		return false
	end
	local ts = type(rs.tournament) == 'table' and rs.tournament or {}
	if ts.set ~= call.set or tonumber(ts.gen) ~= tonumber(call.gen) or (tonumber(rs.winner) or 0) ~= 0 then
		return false
	end
	local games = tonumber(rs.matches) or ((tonumber(rs.p1_wins) or 0) + (tonumber(rs.p2_wins) or 0))
	if games < 1 then
		return false
	end
	local broke, why = T.f_onlineSessionBroke()
	if not broke then
		return false
	end
	local me = nakama.userId()
	local other = 0
	if rs.p1_id == me then
		other = 2
	elseif rs.p2_id == me then
		other = 1
	end
	if other == 0 or not nakama.rankedSetForfeit(other) then
		print('Tournament set ' .. tostring(call.set) .. ': the other player left, but this game is not in the set')
		return false
	end
	print('Tournament set ' .. tostring(call.set) .. ': the other player left the session (' .. why .. '); claiming the set by forfeit')
	online.f_submitRankedSet()
	if online.f_rankedSetOver ~= nil then
		online.f_rankedSetOver()
	else
		T.f_onlineSetOver()
	end
	return true
end

-- Plays online call (the floor's call, with its session) of tournament
-- id: joins the session, pairs with the other player, begins the set,
-- opens the P2P session and plays the set. you is the floor's you (this
-- player's name). drawBehind draws the event screen while it waits.
-- Returns 'played', or the reason it did not start (sent to the server
-- as ready {failed, session}: the call goes back to called once both
-- games said so, or the session is gone), or 'service'. The session's id
-- goes with it, so a late report cannot end a later attempt. When the
-- other player's game leaves an undecided set after a game, this game
-- claims it by their forfeit (T.f_onlineOpponentLeft).
function T.f_playOnline(id, call, you, drawBehind)
	drawBehind = drawBehind or function() end
	local function draw()
		ui.drawBackground()
		drawBehind()
		ui.drawForeground()
		refresh()
	end
	local function giveUp(reason)
		pcall(exitNetPlay)
		online.f_leave()
		online.f_clearMatchNames()
		replay.context = nil
		T.onlineJoining = nil
		T.request('onlinefailed', 'ready', {id = id, set = call.set, gen = call.gen, failed = reason, session = call.session})
		print('Tournament set ' .. tostring(call.set) .. ': the session did not start (' .. reason .. ')')
		return reason
	end
	if not status().connected and not online.f_ensureConnected(false) then
		return 'service'
	end
	T.onlineJoining = id .. ':' .. tostring(call.set) .. ':' .. tostring(call.gen)
	-- 1. The set's session, by its match id (the server expects only the
	-- two players).
	pcall(nakama.clearError)
	local okJoin = pcall(nakama.joinMatch, call.session)
	if not okJoin then
		return giveUp('session_failed')
	end
	local r = T.waitFrames(T.requestFrames, function()
		local st = status()
		if not st.connected or (st.error ~= nil and st.error ~= '') then
			return false
		end
		if st.match_id == call.session then
			return true
		end
	end, draw)
	if r ~= true then
		return giveUp(r == 'cancel' and 'cancel' or 'session_failed')
	end
	-- 2. The pairing, with the test AI levels the server wrote at READY.
	local me = nakama.userId()
	local users, host, guest = T.onlineSides(call, me)
	local levels = type(call.test_ai) == 'table' and call.test_ai or {}
	pcall(nakama.setPairing, call.peer, call.host == true, {player1 = levels[host], player2 = levels[guest]})
	-- 3. The set: counted, sides switched and the winner's pick kept as in
	-- a ranked set; claimed with the tournament when it is decided.
	local sides = type(call.sides) == 'table' and call.sides or {}
	local okBegin, began, why = pcall(nakama.beginSet, {
		kind = 'tournament', id = id, set = call.set, gen = call.gen, players = {users.a, users.b}, host = host,
		best_of = tonumber(call.best_of) or 3, switch_sides = sides.switch == true, winner_keeps = sides.keep == true,
		rules = type(call.rules) == 'table' and call.rules or {},
	})
	if not okBegin or began ~= true then
		print('Tournament set ' .. tostring(call.set) .. ': ' .. tostring(okBegin and why or began))
		return giveUp('session_failed')
	end
	-- 4. The fight screen's names and the match replays' context.
	local mine = call.side == 'b' and 'b' or 'a'
	local names = {[mine] = type(you) == 'table' and you.name or '',
		[mine == 'a' and 'b' or 'a'] = type(call.opponent) == 'table' and call.opponent.name or ''}
	online.f_clearMatchNames()
	if nakama.setMatchNames ~= nil then
		pcall(nakama.setMatchNames, names[host] or '', names[guest] or '', users[host], users[guest])
	end
	replay.context = {kind = 'tournament', tournament = {id = id, set = call.set}, accounts = {}, users = {users[host], users[guest]}}
	-- 5. The P2P session.
	local ok, reason = online.f_openSession(true, call.host == true, function()
		draw()
	end)
	if not ok then
		return giveUp(failReasons[reason] and reason or 'p2p')
	end
	T.onlineJoining = nil
	-- 6. The set, through the ranked flow.
	T.onlineSet = {id = id, set = call.set, round = call.round, gen = call.gen, session = call.session}
	local okSync, synced = pcall(synchronize)
	if not okSync then
		print('Tournament set ' .. tostring(call.set) .. ': ' .. tostring(synced))
		synced = false
	end
	local okPlay, err = true, nil
	if synced then
		if main.f_clearShuffleTables ~= nil then
			main.f_clearShuffleTables()
		end
		T.f_setupOnlineSet(call)
		-- After each game: the live score from the ranked set (a, then b).
		local game = start.f_game
		start.f_game = function(common)
			local result = game(common)
			T.f_onlineScore()
			return result
		end
		okPlay, err = pcall(start.f_selectMode)
		start.f_game = game
		-- The other player's game left mid-set: a forfeit, claimed here.
		if okPlay then
			local okLeft, why = pcall(T.f_onlineOpponentLeft, call)
			if not okLeft then
				print('Tournament set ' .. tostring(call.set) .. ': ' .. tostring(why))
			end
		end
	end
	-- 7. Back to the event screen.
	T.onlineSet = nil
	replayStop()
	exitNetPlay()
	exitReplay()
	online.f_endSession()
	online.f_leave()
	online.f_clearMatchNames()
	replay.context = nil
	main.f_default()
	backToLobby()
	if not okPlay then
		error(err, 0)
	end
	if not synced then
		T.request('onlinefailed', 'ready', {id = id, set = call.set, gen = call.gen, failed = 'session_failed',
			session = call.session})
		return 'session_failed'
	end
	return 'played'
end

-- How long the screen after an online set waits for the server's answer
-- to the claim, as the ranked screen does (online.lua): in frames of the
-- session, which both games count the same, and in seconds when this
-- game waits alone. Then how long it shows the answer, in frames.
T.onlineWaitFrames = 60 * 10
T.onlineWaitSeconds = 10
T.onlineResultFrames = 60 * 4

-- The claim line (tournament.claim.<key>) for the answer to a claim (from
-- T.claimAnswers), or nil: saved (no answer yet: the queue sends it
-- later), recorded, waiting (the other player has not claimed), disputed,
-- or conflict (the server has another result).
function T.claimKey(answer)
	if answer == nil then
		return 'saved'
	end
	local st = answer.status
	if st == 'recorded' or st == 'waiting' or st == 'disputed' then
		return st
	elseif st == 'superseded' or st == 'refused' then
		return 'conflict'
	end
	return 'saved'
end

local function drawSetOver(set, key)
	local nx = ti().event.next
	local cl = ti().claim or {}
	ui.drawBackground()
	ui.drawElement(nx.bg, nx.pos[1], nx.pos[2], '')
	ui.drawText(nx.round, fmt(nx.round.text, set or '', ''), nx.pos[1], nx.pos[2])
	if key ~= nil and cl[key] ~= nil then
		ui.drawText(cl[key], cl[key].text or '', nx.pos[1], nx.pos[2])
	elseif key == nil then
		ui.drawStatus('tournamentsend')
	end
	ui.drawForeground()
	refresh()
end

-- The screen after an online set (start.lua, through
-- online.f_rankedSetOver): waits for the server's answer to this game's
-- claim, then shows RECORDED, WAITING FOR YOUR OPPONENT, DISPUTED, the
-- server's other result, or SAVED, WILL SEND. The two games run it in
-- step and leave it on the same frame, as the ranked screen: each raises
-- its ready bit (nakama.setReady) once it has its answer, and the screen
-- ends on the first frame both bits are up, or after T.onlineWaitFrames.
-- Alone (the other player left), it waits until its answer came or
-- T.onlineWaitSeconds passed. Returns true when the answer came in time.
function T.f_onlineSetOver()
	if nakama == nil or nakama.rankedSet == nil or nakama.setReady == nil then
		return false
	end
	local rs = nakama.rankedSet()
	if type(rs) ~= 'table' or rs.kind ~= 'tournament' or type(rs.tournament) ~= 'table' then
		return false
	end
	-- A setup's set (side rules only): no claim, nothing to wait for. The
	-- setup's own result screen comes next.
	if rs['local'] then
		return false
	end
	local ts = rs.tournament
	local key = string.format('t:%s:%s:%d', tostring(ts.id or ''), tostring(ts.set or ''), tonumber(ts.gen) or 0)
	local function pending()
		if nakama.tournamentClaims == nil then
			return false
		end
		local ok, list = pcall(nakama.tournamentClaims)
		for _, c in ipairs(ok and type(list) == 'table' and list or {}) do
			if c.set_id == key then
				return true
			end
		end
		return false
	end
	local function answered()
		local a = T.claimAnswers[key]
		if a ~= nil and a.status ~= 'error' then
			return true
		end
		-- No claim on its way: nothing to wait for.
		return a == nil and not pending()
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
		end
		if alone then
			if answered() then
				how = 'answer'
				break
			end
			if os.clock() - started >= T.onlineWaitSeconds then
				break
			end
		else
			if nakama.ready() then
				how = 'ready'
				break
			end
			if frames >= T.onlineWaitFrames then
				break
			end
			if answered() then
				pcall(nakama.setReady, true)
			end
		end
		drawSetOver(ts.set, answered() and 'waiting' or nil)
		frames = frames + 1
	end
	print(string.format('Tournament set %s: the wait ended (%s%s) after %d frames', key, how, alone and ', alone' or '', frames))
	pcall(nakama.setReady, false)
	local answer = T.claimAnswers[key]
	for _ = 1, T.onlineResultFrames do
		drawSetOver(ts.set, T.claimKey(answer))
	end
	return answer ~= nil and answer.status ~= 'error'
end

-- ---------------------------------------------------------------------------
-- The organiser (TO) menu

local function ov()
	return ti().organiser
end

local function actionText(key, ...)
	return fmt(((ov().action or {}).text or {})[key], ...)
end

local function rowText(key, ...)
	return fmt(((ov().row or {}).text or {})[key], ...)
end

local function valueName(key, ...)
	return fmt((ov().valuename or {})[key], ...)
end

-- The TO menu's items that apply (tournament.organiser.menu.itemname.*)
-- for view (the get answer) and desk (the floor as organiser): a set of
-- names. SCHEDULE (while open) and SERIES show only when the server says
-- it has them (view.features, phase 4); DELETE only to whoever may
-- delete the event (view.can_delete: its creator).
function T.organiserItems(view, desk)
	view = view or {}
	local open = view.state == 'open'
	local running = view.state == 'running'
	local live = open or running
	local redraw = type(view.options) == 'table' and view.options.redraw == true
	local features = type(view.features) == 'table' and view.features or {}
	return {
		attention = live,
		calls = running,
		setups = live,
		players = live,
		event = live,
		schedule = open and features.schedule == true,
		series = features.series == true,
		checkin = open,
		autocall = live,
		callnext = running,
		start = open,
		redraw = live and redraw,
		board = true,
		delete = view.can_delete == true,
		back = true,
	}
end

-- Each organiser action as the call it makes: T.orgActions[name](id, a)
-- returns the RPC and its payload.
T.orgActions = {
	report = function(id, a)
		return 'report', {id = id, set = a.set, winner = a.winner, scores = a.scores, override = a.override or nil}
	end,
	confirm = function(id, a)
		return 'report', {id = id, set = a.set, winner = a.winner, scores = a.scores}
	end,
	undo = function(id, a)
		return 'report', {id = id, set = a.set, undo = true}
	end,
	call = function(id, a)
		return 'call', {id = id, action = 'call', set = a.set, setup = a.setup}
	end,
	-- A call to the two players' own games.
	callonline = function(id, a)
		return 'call', {id = id, action = 'call', set = a.set, online = true}
	end,
	-- An online call back to called: nobody ready, no session.
	resetsession = function(id, a)
		return 'call', {id = id, action = 'reset_session', set = a.set}
	end,
	-- Drops the late claims of a set (conflict rows).
	dismiss = function(id, a)
		return 'call', {id = id, action = 'dismiss', conflict = a.set}
	end,
	uncall = function(id, a)
		return 'call', {id = id, action = 'uncall', set = a.set}
	end,
	hold = function(id, a)
		return 'call', {id = id, action = 'hold', set = a.set, on = a.on ~= false}
	end,
	mark = function(id, a)
		return 'call', {id = id, action = 'mark', set = a.set, on = a.on ~= false}
	end,
	restart = function(id, a)
		return 'call', {id = id, action = 'restart_timer', set = a.set}
	end,
	noshow = function(id, a)
		return 'call', {id = id, action = 'no_show', set = a.set, absent = a.absent}
	end,
	run = function(id)
		return 'call', {id = id, action = 'run'}
	end,
	settings = function(id, a)
		return 'call', {id = id, action = 'settings', settings = a.settings}
	end,
	approve = function(id, a)
		return 'setup', {id = id, action = 'approve', setup = a.setup, number = a.number}
	end,
	setupedit = function(id, a)
		return 'setup', {id = id, action = 'edit', setup = a.setup, number = a.number, name = a.name, stream = a.stream,
			paused = a.paused}
	end,
	setupremove = function(id, a)
		return 'setup', {id = id, action = 'remove', setup = a.setup}
	end,
	request = function(id, a)
		return 'update', {id = id, requests = {{user_id = a.user_id, action = a.action, entrant = a.entrant}}}
	end,
	addplayer = function(id, a)
		return 'update', {id = id, add = {{name = a.name}}}
	end,
	rename = function(id, a)
		return 'update', {id = id, edit = {{id = a.entrant, name = a.name}}}
	end,
	seed = function(id, a)
		return 'update', {id = id, edit = {{id = a.entrant, seed = a.seed}}}
	end,
	remove = function(id, a)
		return 'update', {id = id, remove = {a.entrant}}
	end,
	checkin = function(id, a)
		return 'checkin', {id = id, entrant = a.entrant}
	end,
	dq = function(id, a)
		return 'dq', {id = id, entrant = a.entrant}
	end,
	checkinwindow = function(id, a)
		return 'update', {id = id, checkin = a.open and 'open' or 'close'}
	end,
	start = function(id)
		return 'start', {id = id}
	end,
	redraw = function(id)
		return 'redraw', {id = id}
	end,
	save = function(id, a)
		return 'update', {id = id, rules = a.rules, format = a.format, options = a.options}
	end,
	-- The start time (a Unix time; 0 clears it) and the check-in window
	-- that opens by itself before it (minutes; 0: none).
	schedule = function(id, a)
		return 'update', {id = id, starts_at = a.starts_at or 0, checkin_minutes = a.checkin_minutes or 0}
	end,
	-- Links the event to series a.series ('' leaves the series).
	link = function(id, a)
		return 'update', {id = id, series = a.series or ''}
	end,
	delete = function(id)
		return 'delete', {id = id}
	end,
	-- The phase 4 fields go only when they are set, so that a create
	-- without them is the one an older server takes.
	create = function(_, a)
		local p = {name = a.name, format = a.format, options = a.options, venue = a.venue}
		if (tonumber(a.starts_at) or 0) > 0 then
			p.starts_at = tonumber(a.starts_at)
			if (tonumber(a.checkin_minutes) or 0) > 0 then
				p.checkin_minutes = tonumber(a.checkin_minutes)
			end
		end
		if type(a.series) == 'string' and a.series ~= '' then
			p.series = a.series
		end
		if type(a.rules) == 'table' then
			p.rules = a.rules
		end
		return 'create', p
	end,
}

-- Runs organiser action name with a; a refusal shows the server's message
-- (a.host false: the player is not the event's host, see serverError).
-- Returns the answer, err and code.
function T.f_orgAction(id, name, a, draw)
	local rpc, payload = T.orgActions[name](id, a or {})
	local answer, err, code = T.call(rpc, payload, draw)
	if answer == nil and err ~= 'cancel' then
		warn(serverError(err, code, {host = (a or {}).host}))
	end
	return answer, err, code
end

-- Picks one of rows ({name, text, value}), with the cursor starting on
-- the row named start (the first row without it); nil when cancelled.
--
-- What a screen's closures hand back lives in a table (out, below), not
-- in a local: gopher-lua closes every open upvalue when an error is
-- raised, even one a pcall catches, after which a closure's writes to a
-- local of the function that made it are no longer seen there (see
-- T.f_list).
function T.f_choose(title, rows, infoText, start)
	local out = {}
	T.f_listScreen({
		title = title,
		start = start,
		items = function()
			return rows
		end,
		select = function(name)
			out.picked = name
			return 'done'
		end,
		info = function()
			return infoText or ''
		end,
	})
	return out.picked
end

-- A number from lo to hi: confirm on + adds one (back to lo past hi), on
-- - takes one away; SAVE takes it. nil when cancelled.
function T.f_pickNumber(title, value, lo, hi, text)
	local n = {v = tonumber(value) or lo}
	local done = T.f_listScreen({
		title = title,
		items = function()
			return {
				{name = 'up', text = '+', value = fmt(text, n.v)},
				{name = 'down', text = '-', value = fmt(text, n.v)},
				{name = 'save', text = actionText('save'), value = ''},
			}
		end,
		select = function(name)
			if name == 'up' then
				n.v = n.v >= hi and lo or n.v + 1
			elseif name == 'down' then
				n.v = n.v <= lo and hi or n.v - 1
			elseif name == 'save' then
				return 'done'
			end
		end,
	})
	if done then
		return n.v
	end
	return nil
end

-- ---------------------------------------------------------------------------
-- Start times and series links (phase 4): the pickers NEW TOURNAMENT and
-- the TO menu share

-- NEW TOURNAMENT's and SCHEDULE's texts (tournament.create.text.*).
local function createText()
	return (ti().create or {}).text or {}
end

-- The check-in window choices, in minutes before the start time (0: no
-- window; the organiser opens check-in by hand, as without a start time).
T.checkinMinutes = {0, 15, 30, 60}

-- A start time as a value (tournament.time.text.date), or NONE.
function T.whenValue(epoch)
	if (tonumber(epoch) or 0) <= 0 then
		return createText().none or ''
	end
	return T.timeText(((ti().time or {}).text or {}).date, T.timeFields(epoch))
end

-- A check-in window as a value: 30 MIN, or OFF.
function T.checkinValue(minutes)
	if (tonumber(minutes) or 0) <= 0 then
		return (ov().valuename or {}).off or ''
	end
	return valueName('minutes', tonumber(minutes))
end

-- The start times the server takes at base (its clock, whole seconds),
-- with schedule_days ahead: from base, rounded up to the next quarter
-- hour, to base + ahead days, rounded down to one. epoch is moved into
-- that range, unless it is keep (the start time the event has already,
-- which the server takes back as it is even once it has passed).
function T.clampWhen(epoch, base, ahead, keep)
	if epoch == keep then
		return epoch
	end
	local lo = math.ceil(base / 900) * 900
	local hi = math.floor((base + ahead * 86400) / 900) * 900
	return math.max(lo, math.min(hi, epoch))
end

-- The time picker: DAY (today to features.schedule_days ahead, by
-- tournament.time.text.day), HOUR (0 to 23), MINUTE (00, 15, 30, 45),
-- NO START TIME, SAVE and BACK, in the player's own zone. It starts on
-- epoch, or, without one, on tomorrow at the next whole hour, both from
-- the server's clock. A time the server would refuse (earlier today, or
-- later in the day on the last day) is moved to the nearest one it takes
-- (T.clampWhen), which the SAVE row shows. Returns the Unix time picked,
-- 0 for NO START TIME, or nil when cancelled.
function T.f_pickWhen(title, epoch)
	local ct = createText()
	local tt = (ti().time or {}).text or {}
	local base = T.serverNow() or os.time()
	local today = T.timeFields(base)
	local ahead = tonumber(type(T.features) == 'table' and T.features.schedule_days) or 90
	local p
	if (tonumber(epoch) or 0) > 0 then
		local f = T.timeFields(epoch)
		p = {day = math.max(0, math.min(ahead, f.days - today.days)), hour = f.hour, min = f.min}
	else
		p = {day = 1, hour = today.hour + 1, min = 0}
		if p.hour > 23 then
			p.day, p.hour = 2, 0
		end
	end
	local function dayFields(i)
		local y, m, d = civilFromDays(today.days + i)
		return {year = y, month = m, day = d, hour = 0, min = 0, wday = (today.days + i + 4) % 7 + 1}
	end
	local function dayText(i)
		return T.timeText(tt.day, dayFields(i))
	end
	local keep = (tonumber(epoch) or 0) > 0 and tonumber(epoch) or nil
	local function picked()
		local f = dayFields(p.day)
		return T.clampWhen(T.epochOf(f.year, f.month, f.day, p.hour, p.min), T.serverNow() or os.time(), ahead, keep)
	end
	T.f_listScreen({
		title = title,
		items = function()
			return {
				{name = 'day', text = ct.day or 'DAY', value = dayText(p.day)},
				{name = 'hour', text = ct.hour or 'HOUR', value = string.format('%02d', p.hour)},
				{name = 'minute', text = ct.minute or 'MINUTE', value = string.format('%02d', p.min)},
				{name = 'nostart', text = ct.nostart or 'NO START TIME', value = ''},
				{name = 'save', text = ct.save or 'SAVE', value = T.whenValue(picked())},
				{name = 'back', text = ct.back or 'BACK', value = ''},
			}
		end,
		select = function(name)
			if name == 'back' then
				return 'back'
			elseif name == 'nostart' then
				p.result = 0
				return 'done'
			elseif name == 'save' then
				p.result = picked()
				return 'done'
			elseif name == 'day' then
				local rows = {}
				for i = 0, ahead do
					table.insert(rows, {name = 'd' .. i, text = dayText(i), value = ''})
				end
				local d = T.f_choose(ct.day or 'DAY', rows, nil, 'd' .. p.day)
				if d ~= nil then
					p.day = tonumber(d:sub(2)) or p.day
				end
			elseif name == 'hour' then
				local h = T.f_pickNumber(ct.hour or 'HOUR', p.hour, 0, 23, '%02d')
				if h ~= nil then
					p.hour = h
				end
			elseif name == 'minute' then
				local rows = {}
				for _, mi in ipairs({0, 15, 30, 45}) do
					table.insert(rows, {name = 'm' .. mi, text = string.format('%02d', mi), value = ''})
				end
				local mi = T.f_choose(ct.minute or 'MINUTE', rows, nil, 'm' .. p.min)
				if mi ~= nil then
					p.min = tonumber(mi:sub(2)) or p.min
				end
			end
		end,
	})
	return p.result
end

-- Picks one of the series the player organises (series_list {mine}) or
-- NEW SERIES (a name, then series_save makes it), with NONE first when
-- none is true. Returns {id, name}, false for NONE, or nil when
-- cancelled or refused.
function T.f_pickSeries(title, none)
	local ct = createText()
	local answer, err, code = T.call('series_list', {mine = true, limit = 100}, nil, 'tournamentseries')
	if answer == nil then
		if err ~= 'cancel' then
			warn(serverError(err, code))
		end
		return nil
	end
	local rows, by = {}, {}
	if none then
		table.insert(rows, {name = 'none', text = ct.none or 'NONE', value = ''})
	end
	local count = ((ti().series or {}).count or {}).text
	for _, x in ipairs(type(answer.series) == 'table' and answer.series or {}) do
		if type(x) == 'table' and type(x.id) == 'string' and x.organiser ~= false then
			local key = 's:' .. x.id
			by[key] = x
			table.insert(rows, {name = key, text = tostring(x.name or ''), value = fmt(count, tonumber(x.events) or 0)})
		end
	end
	table.insert(rows, {name = 'new', text = ct.newseries or 'NEW SERIES', value = ''})
	local pick = T.f_choose(title, rows)
	if pick == nil then
		return nil
	elseif pick == 'none' then
		return false
	elseif pick == 'new' then
		return T.f_newSeries()
	end
	local x = by[pick]
	return {id = x.id, name = tostring(x.name or '')}
end

-- NEW SERIES: a name (textinput.text.seriesname), then series_save
-- {name} makes the series. Returns {id, name}, or nil when cancelled or
-- refused.
function T.f_newSeries()
	local n = lobby.f_input('seriesname', '', 32)
	if n == nil or n == '' then
		return nil
	end
	local a, e, c = T.call('series_save', {name = n}, nil, 'tournamentsend')
	if a == nil then
		if e ~= 'cancel' then
			warn(serverError(e, c))
		end
		return nil
	end
	if type(a.id) ~= 'string' then
		return nil
	end
	return {id = a.id, name = tostring(a.name or n)}
end

-- The best-of of set id in view (nil: no fixed best-of).
local function bestOfSet(view, id)
	for _, s in ipairs(view and view.sets or {}) do
		if s.id == id then
			return tonumber(s.best_of)
		end
	end
	return nil
end

local function findSet(view, id)
	for _, s in ipairs(view and view.sets or {}) do
		if s.id == id then
			return s
		end
	end
	return nil
end

-- REPORT: the winner, then the score (from T.scoreChoices, or no score).
-- names: {a, b}. Returns the answer or nil.
function T.f_reportFlow(id, set, names, bestOf, override)
	local w = T.f_choose(actionText('report'), {
		{name = 'a', text = actionText('winner', names[1] or ''), value = ''},
		{name = 'b', text = actionText('winner', names[2] or ''), value = ''},
	})
	if w == nil then
		return nil
	end
	local rows = {}
	for i, s in ipairs(T.scoreChoices(bestOf)) do
		if (w == 'a' and s[1] > s[2]) or (w == 'b' and s[2] > s[1]) then
			table.insert(rows, {name = 's' .. i, text = actionText('score', s[1], s[2]), value = '', scores = s})
		end
	end
	table.insert(rows, {name = 'none', text = actionText('noscore'), value = ''})
	local pick = T.f_choose(actionText('report'), rows)
	if pick == nil then
		return nil
	end
	local scores = nil
	for _, r in ipairs(rows) do
		if r.name == pick then
			scores = r.scores
		end
	end
	return T.f_orgAction(id, 'report', {set = set, winner = w, scores = scores, override = override})
end

-- The organiser's actions on a set of the sets screen: REPORT (ready),
-- UNDO and OVERRIDE (done), DQ PLAYER. Returns the new view, if any.
function T.f_setActions(id, view, s)
	local by = entrantsById(view)
	local names = {nameOf(by, s.a), nameOf(by, s.b)}
	local rows = {}
	if s.status == 'ready' then
		table.insert(rows, {name = 'report', text = actionText('report'), value = ''})
	elseif s.status == 'done' and not s.auto then
		table.insert(rows, {name = 'undo', text = actionText('undo'), value = ''})
		table.insert(rows, {name = 'override', text = actionText('override'), value = ''})
	end
	if s.status ~= 'done' and s.status ~= 'dead' then
		if s.a ~= nil then
			table.insert(rows, {name = 'dqa', text = actionText('dq') .. ' ' .. names[1], value = ''})
		end
		if s.b ~= nil then
			table.insert(rows, {name = 'dqb', text = actionText('dq') .. ' ' .. names[2], value = ''})
		end
	end
	if #rows == 0 then
		return nil
	end
	local pick = T.f_choose(fmt((ti().sets.id or {}).text or '%s', s.id), rows)
	if pick == 'report' or pick == 'override' then
		return T.f_reportFlow(id, s.id, names, tonumber(s.best_of), pick == 'override')
	elseif pick == 'undo' then
		if T.f_ask('undo') == 'yes' then
			return T.f_orgAction(id, 'undo', {set = s.id})
		end
	elseif pick == 'dqa' or pick == 'dqb' then
		if T.f_ask('dq') == 'yes' then
			return T.f_orgAction(id, 'dq', {entrant = pick == 'dqa' and s.a or s.b})
		end
	end
	return nil
end

-- The calls screen's rows from desk: UP NEXT, the queue, ON SETUPS, the
-- calls. Each: {name, text, value, kind = 'header'|'queue'|'call', item}.
function T.queueRows(desk)
	desk = desk or {}
	local rows = {{name = 'upnext', text = rowText('upnext'), value = '', kind = 'header'}}
	for i, q in ipairs(desk.queue or {}) do
		local value = ''
		if q.held then
			value = rowText('held')
		elseif q.marked then
			value = rowText('marked')
		end
		table.insert(rows, {name = 'q' .. i, text = rowText('queue', q.set or '', personName(q.a), personName(q.b)), value = value, kind = 'queue', item = q})
	end
	table.insert(rows, {name = 'onsetups', text = rowText('onsetups'), value = '', kind = 'header'})
	for i, c in ipairs(desk.calls or {}) do
		local value
		if c.state == 'playing' then
			value = (ti().sets.state.text or {}).playing or ''
			local games = T.gamesText(c.games)
			if games ~= nil then
				value = value .. ' ' .. games
			end
		elseif c.online then
			value = T.onlinePresence(c)
		else
			value = valueName('minutes', math.floor((tonumber(c.waited) or 0) / 60))
		end
		local where = c.online and T.setupLabel({online = true}) or T.setupLabel(c.setup)
		table.insert(rows, {name = 'c' .. i, text = rowText('call', c.set or '', where, personName(c.a),
			personName(c.b)), value = value, kind = 'call', item = c})
	end
	return rows
end

-- Each player of an online call the organiser's calls screen shows: READY
-- (tournament.online.here.text) once they said so, else ONLINE or OFFLINE
-- (whether their game polled lately).
function T.onlinePresence(c)
	local vn = ov().valuename or {}
	local hereText = ((ti().online or {}).here or {}).text or ''
	local out = {}
	for _, side in ipairs({'a', 'b'}) do
		local mark
		if type(c.here) == 'table' and c.here[side] then
			mark = hereText
		elseif type(c.present) == 'table' and c.present[side] then
			mark = vn.online or ''
		else
			mark = vn.offline or ''
		end
		table.insert(out, mark)
	end
	return table.concat(out, ' ')
end

-- The setups that can take a call: ready, not paused, with no call.
function T.freeSetups(desk)
	local out = {}
	for _, s in ipairs(desk and desk.setups or {}) do
		if s.state == 'ready' and not s.paused and s.call == nil then
			table.insert(out, s)
		end
	end
	return out
end

-- The attention screen's rows from desk.
function T.attentionRows(desk)
	local rows = {}
	local at = (ov().attention or {}).text or {}
	for i, a in ipairs(desk and desk.attention or {}) do
		local text
		if a.kind == 'disputed' then
			text = rowText('disputed', a.set or '', personName(a.a), personName(a.b))
		elseif a.kind == 'claimed' and a.online then
			local claims = type(a.claims) == 'table' and a.claims or {}
			local by = claims.a ~= nil and a.a or a.b
			text = fmt(at.claimed, personName(by), a.set or '')
		elseif a.kind == 'claimed' then
			text = rowText('claimed', a.set or '', personName(a.a), personName(a.b))
		elseif a.kind == 'noconnect' or a.kind == 'noresult' or a.kind == 'conflict' then
			text = fmt(at[a.kind], a.set or '')
		elseif a.kind == 'unlinked' then
			local names = {}
			for _, side in ipairs(a.missing or {}) do
				table.insert(names, personName(a[side]))
			end
			text = fmt(at.unlinked, table.concat(names, ', '))
		elseif a.kind == 'late' then
			text = rowText('late', a.set or '', a.online and T.setupLabel({online = true}) or T.setupLabel(a.setup))
		elseif a.kind == 'offline' then
			text = rowText('offline', T.setupLabel(a.setup), a.set or '')
		elseif a.kind == 'request' then
			text = rowText('request', a.name or '')
		elseif a.kind == 'setup' then
			text = rowText('setuprequest', T.setupLabel(a.setup), a.check or '')
		end
		if text ~= nil then
			local value = ''
			if tonumber(a.waited) ~= nil then
				value = valueName('minutes', math.floor(a.waited / 60))
			end
			table.insert(rows, {name = 'a' .. i, text = text, value = value, item = a})
		end
	end
	if #rows == 0 then
		table.insert(rows, {name = 'none', text = rowText('none'), value = ''})
	end
	return rows
end

-- The highest setup number the server takes.
T.setupNumberMax = 999

-- A number for a setup: the free numbers (and its own), from 1 up to 32
-- past the setups there are (at least 32 free ones), at most
-- T.setupNumberMax.
function T.numberRows(desk, own)
	local taken = {}
	local count = 0
	for _, s in ipairs(desk and desk.setups or {}) do
		local n = tonumber(s.number) or 0
		if n > 0 then
			count = count + 1
			if n ~= tonumber(own) then
				taken[n] = true
			end
		end
	end
	local rows = {}
	for n = 1, math.min(count + 32, T.setupNumberMax) do
		if not taken[n] then
			table.insert(rows, {name = 'n' .. n, text = valueName('number', n), value = '', number = n})
		end
	end
	return rows
end

local function pickSetupNumber(desk, own)
	local rows = T.numberRows(desk, own)
	local pick = T.f_choose(actionText('number'), rows)
	for _, r in ipairs(rows) do
		if r.name == pick then
			return r.number
		end
	end
	return nil
end

-- The sign-up requests of desk (attention rows of kind request).
local function requestsOf(desk)
	local out = {}
	for _, a in ipairs(desk and desk.attention or {}) do
		if a.kind == 'request' then
			table.insert(out, a)
		end
	end
	return out
end

-- The organiser's actions on an online set's attention row (claimed,
-- noconnect, noresult, conflict, unlinked): the rows offered, and what
-- each does. T.onlineAttentionRows(org, a) gives the rows;
-- T.f_onlineAttentionAct(org, a, pick) acts on the one picked.
function T.onlineAttentionRows(org, a)
	local rows = {}
	local function add(name, text)
		table.insert(rows, {name = name, text = text, value = ''})
	end
	if a.kind == 'claimed' then
		add('confirmclaim', actionText('confirmclaim'))
		add('report', actionText('report'))
	elseif a.kind == 'noconnect' then
		add('resetsession', actionText('resetsession'))
		add('report', actionText('report'))
		add('noshowp1', actionText('noshowp1', personName(a.a)))
		add('noshowp2', actionText('noshowp2', personName(a.b)))
	elseif a.kind == 'noresult' then
		add('report', actionText('report'))
		add('resetsession', actionText('resetsession'))
	elseif a.kind == 'conflict' then
		add('undo', actionText('undo'))
		add('override', actionText('override'))
		add('dismiss', actionText('dismiss'))
	elseif a.kind == 'unlinked' then
		-- LINK: a sign-up request's account to the player without one.
		for _, side in ipairs(a.missing or {}) do
			local e = a[side]
			for _, r in ipairs(requestsOf(org.desk)) do
				if type(e) == 'table' and e.id ~= nil then
					table.insert(rows, {name = 'link:' .. side .. ':' .. tostring(r.user_id), text = actionText('link', personName(e)) .. ' (' .. (r.name or '') .. ')',
						value = '', user_id = r.user_id, entrant = e.id})
				end
			end
		end
		add('report', actionText('report'))
	end
	return rows
end

function T.f_onlineAttentionAct(org, a, pick, rows)
	local id = org.id
	local names = {personName(a.a), personName(a.b)}
	if pick == 'confirmclaim' then
		local claims = type(a.claims) == 'table' and a.claims or {}
		local c = claims.a or claims.b
		if c ~= nil then
			return T.f_orgAction(id, 'confirm', {set = a.set, winner = c.winner, scores = c.scores})
		end
	elseif pick == 'report' then
		return T.f_reportFlow(id, a.set, names, bestOfSet(org.view, a.set))
	elseif pick == 'override' then
		return T.f_reportFlow(id, a.set, names, bestOfSet(org.view, a.set), true)
	elseif pick == 'undo' then
		if T.f_ask('undo') == 'yes' then
			return T.f_orgAction(id, 'undo', {set = a.set})
		end
	elseif pick == 'resetsession' or pick == 'dismiss' then
		return T.f_orgAction(id, pick, {set = a.set})
	elseif pick == 'noshowp1' or pick == 'noshowp2' then
		return T.f_orgAction(id, 'noshow', {set = a.set, absent = pick == 'noshowp1' and 'a' or 'b'})
	elseif type(pick) == 'string' and pick:sub(1, 5) == 'link:' then
		for _, r in ipairs(rows or {}) do
			if r.name == pick then
				return T.f_orgAction(id, 'request', {user_id = r.user_id, action = 'link', entrant = r.entrant})
			end
		end
	end
	return nil
end

local onlineKinds = {noconnect = true, noresult = true, conflict = true, unlinked = true}

-- The organiser's actions on an attention row.
local function attentionActions(org, a)
	local id = org.id
	local rows = {}
	if onlineKinds[a.kind] or (a.kind == 'claimed' and a.online) then
		rows = T.onlineAttentionRows(org, a)
		local pick = T.f_choose(a.set or '', rows)
		if pick ~= nil then
			T.f_onlineAttentionAct(org, a, pick, rows)
		end
	elseif a.kind == 'disputed' or a.kind == 'claimed' then
		table.insert(rows, {name = 'report', text = actionText('report'), value = ''})
		local claims = type(a.claims) == 'table' and a.claims or {}
		if claims.a ~= nil then
			table.insert(rows, {name = 'confirm_a', text = actionText('confirm_a', personName(a.a)), value = ''})
		end
		if claims.b ~= nil then
			table.insert(rows, {name = 'confirm_b', text = actionText('confirm_b', personName(a.b)), value = ''})
		end
		local pick = T.f_choose(rowText(a.kind, a.set or '', personName(a.a), personName(a.b)), rows)
		if pick == 'report' then
			T.f_reportFlow(id, a.set, {personName(a.a), personName(a.b)}, bestOfSet(org.view, a.set))
		elseif pick == 'confirm_a' or pick == 'confirm_b' then
			local c = claims[pick == 'confirm_a' and 'a' or 'b']
			T.f_orgAction(id, 'confirm', {set = a.set, winner = c.winner, scores = c.scores})
		end
	elseif a.kind == 'late' or a.kind == 'offline' then
		local call = nil
		for _, c in ipairs(org.desk and org.desk.calls or {}) do
			if c.set == a.set then
				call = c
			end
		end
		local missing = {}
		for _, side in ipairs(a.missing or {}) do
			missing[side] = true
		end
		if call ~= nil and a.kind == 'late' then
			if missing.a then
				table.insert(rows, {name = 'noshowp1', text = actionText('noshowp1', personName(call.a)), value = ''})
			end
			if missing.b then
				table.insert(rows, {name = 'noshowp2', text = actionText('noshowp2', personName(call.b)), value = ''})
			end
			table.insert(rows, {name = 'restart', text = actionText('restart'), value = ''})
		end
		table.insert(rows, {name = 'uncall', text = actionText('uncall'), value = ''})
		local pick = T.f_choose(a.set or '', rows)
		if pick == 'noshowp1' or pick == 'noshowp2' then
			T.f_orgAction(id, 'noshow', {set = a.set, absent = pick == 'noshowp1' and 'a' or 'b'})
		elseif pick == 'restart' then
			T.f_orgAction(id, 'restart', {set = a.set})
		elseif pick == 'uncall' then
			T.f_orgAction(id, 'uncall', {set = a.set})
		end
	elseif a.kind == 'request' then
		table.insert(rows, {name = 'add', text = actionText('add'), value = ''})
		if a.entrant ~= nil then
			table.insert(rows, {name = 'link', text = actionText('link', nameOf(entrantsById(org.view), a.entrant)), value = ''})
		end
		table.insert(rows, {name = 'refuse', text = actionText('refuse'), value = ''})
		local pick = T.f_choose(rowText('request', a.name or ''), rows)
		if pick ~= nil then
			T.f_orgAction(id, 'request', {user_id = a.user_id, action = pick, entrant = pick == 'link' and a.entrant or nil})
		end
	elseif a.kind == 'setup' then
		table.insert(rows, {name = 'approve', text = actionText('approve'), value = ''})
		table.insert(rows, {name = 'remove', text = actionText('remove'), value = ''})
		local sid = type(a.setup) == 'table' and a.setup.id or nil
		local pick = T.f_choose(rowText('setuprequest', T.setupLabel(a.setup), a.check or ''), rows)
		if pick == 'approve' then
			local n = pickSetupNumber(org.desk, nil)
			if n ~= nil then
				T.f_orgAction(id, 'approve', {setup = sid, number = n})
			end
		elseif pick == 'remove' and T.f_ask('remove') == 'yes' then
			T.f_orgAction(id, 'setupremove', {setup = sid})
		end
	end
end

-- The organiser's actions on a calls row.
local function callActions(org, r)
	local id = org.id
	local x = r.item
	local rows = {}
	if r.kind == 'queue' then
		for _, s in ipairs(T.freeSetups(org.desk)) do
			table.insert(rows, {name = 'call:' .. s.id, text = actionText('call', T.setupLabel(s)), value = '', setup = s.id})
		end
		table.insert(rows, {name = 'callonline', text = actionText('call', T.setupLabel({online = true})), value = ''})
		table.insert(rows, x.held and {name = 'unhold', text = actionText('unhold'), value = ''} or
			{name = 'hold', text = actionText('hold'), value = ''})
		table.insert(rows, x.marked and {name = 'unmark', text = actionText('unmark'), value = ''} or
			{name = 'mark', text = actionText('mark'), value = ''})
		local pick = T.f_choose(r.text, rows)
		if pick == nil then
			return
		elseif pick == 'callonline' then
			T.f_orgAction(id, 'callonline', {set = x.set})
		elseif pick:sub(1, 5) == 'call:' then
			T.f_orgAction(id, 'call', {set = x.set, setup = pick:sub(6)})
		elseif pick == 'hold' or pick == 'unhold' then
			T.f_orgAction(id, 'hold', {set = x.set, on = pick == 'hold'})
		else
			T.f_orgAction(id, 'mark', {set = x.set, on = pick == 'mark'})
		end
	elseif r.kind == 'call' then
		rows = {
			{name = 'uncall', text = actionText('uncall'), value = ''},
			{name = 'restart', text = actionText('restart'), value = ''},
			{name = 'noshowp1', text = actionText('noshowp1', personName(x.a)), value = ''},
			{name = 'noshowp2', text = actionText('noshowp2', personName(x.b)), value = ''},
			{name = 'report', text = actionText('report'), value = ''},
		}
		if x.online then
			table.insert(rows, {name = 'resetsession', text = actionText('resetsession'), value = ''})
		end
		local pick = T.f_choose(r.text, rows)
		if pick == 'resetsession' then
			T.f_orgAction(id, 'resetsession', {set = x.set})
		elseif pick == 'uncall' then
			T.f_orgAction(id, 'uncall', {set = x.set})
		elseif pick == 'restart' then
			T.f_orgAction(id, 'restart', {set = x.set})
		elseif pick == 'noshowp1' or pick == 'noshowp2' then
			T.f_orgAction(id, 'noshow', {set = x.set, absent = pick == 'noshowp1' and 'a' or 'b'})
		elseif pick == 'report' then
			T.f_reportFlow(id, x.set, {personName(x.a), personName(x.b)}, bestOfSet(org.view, x.set))
		end
	end
end

-- The setups screen's rows.
function T.setupRows(desk)
	local rows = {}
	local vn = ov().valuename or {}
	for i, s in ipairs(desk and desk.setups or {}) do
		local value
		if s.state == 'pending' then
			value = vn.pending
		else
			value = s.online and vn.online or vn.offline
		end
		table.insert(rows, {name = 's' .. i, text = rowText('setup', T.setupLabel(s), s.check or ''), value = value or '',
			item = s})
	end
	if #rows == 0 then
		table.insert(rows, {name = 'none', text = rowText('none'), value = ''})
	end
	return rows
end

local function setupActions(org, s)
	local id = org.id
	local vn = ov().valuename or {}
	local rows = {}
	if s.state == 'pending' then
		table.insert(rows, {name = 'approve', text = actionText('approve'), value = ''})
	end
	table.insert(rows, {name = 'number', text = actionText('number'), value = valueName('number', tonumber(s.number) or 0)})
	table.insert(rows, {name = 'rename', text = actionText('rename'), value = s.name or ''})
	table.insert(rows, {name = 'stream', text = actionText('stream'), value = s.stream and vn.on or vn.off})
	table.insert(rows, {name = 'pause', text = actionText('pause'), value = s.paused and vn.on or vn.off})
	table.insert(rows, {name = 'remove', text = actionText('remove'), value = ''})
	local pick = T.f_choose(T.setupLabel(s), rows)
	if pick == 'approve' or pick == 'number' then
		local n = pickSetupNumber(org.desk, s.number)
		if n ~= nil then
			T.f_orgAction(id, pick == 'approve' and 'approve' or 'setupedit', {setup = s.id, number = n})
		end
	elseif pick == 'rename' then
		local name = lobby.f_input('setupname', s.name or '', 24)
		if name ~= nil then
			T.f_orgAction(id, 'setupedit', {setup = s.id, name = name})
		end
	elseif pick == 'stream' then
		T.f_orgAction(id, 'setupedit', {setup = s.id, stream = not s.stream})
	elseif pick == 'pause' then
		T.f_orgAction(id, 'setupedit', {setup = s.id, paused = not s.paused})
	elseif pick == 'remove' and T.f_ask('remove') == 'yes' then
		T.f_orgAction(id, 'setupremove', {setup = s.id})
	end
end

-- The players screen's rows: ADD PLAYER (open), REQUESTS (n), then the
-- entrants with their marks.
function T.playerRows(view)
	view = view or {}
	local rows = {}
	if view.state == 'open' then
		table.insert(rows, {name = 'addplayer', text = actionText('addplayer'), value = ''})
		table.insert(rows, {name = 'requests', text = actionText('requests', #(view.requests or {})), value = ''})
	end
	for i, e in ipairs(view.entrants or {}) do
		local marks = {}
		if e.dropped then
			table.insert(marks, rowText('dropped'))
		end
		if e.checked_in then
			table.insert(marks, rowText('checkedin'))
		end
		if e.linked then
			table.insert(marks, rowText('linked'))
		end
		table.insert(rows, {name = 'e' .. i, text = rowText('player', e.name or ''), value = table.concat(marks, ' '), item = e})
	end
	return rows
end

local function playerActions(org, e)
	local id = org.id
	local open = org.view and org.view.state == 'open'
	local rows = {
		{name = 'checkin', text = actionText('checkin'), value = ''},
		{name = 'rename', text = actionText('rename'), value = e.name or ''},
	}
	if open then
		table.insert(rows, {name = 'seed', text = actionText('seed'), value = valueName('seed', tonumber(e.seed) or 0)})
	end
	if not open and not e.dropped then
		table.insert(rows, {name = 'dq', text = actionText('dq'), value = ''})
	end
	if open then
		table.insert(rows, {name = 'remove', text = actionText('remove'), value = ''})
	end
	local pick = T.f_choose(e.name or '', rows)
	if pick == 'checkin' then
		T.f_orgAction(id, 'checkin', {entrant = e.id})
	elseif pick == 'rename' then
		local name = lobby.f_input('entrant', e.name or '', 32)
		if name ~= nil and name ~= '' then
			T.f_orgAction(id, 'rename', {entrant = e.id, name = name})
		end
	elseif pick == 'seed' then
		local n = T.f_pickNumber(actionText('seed'), tonumber(e.seed) or 0, 0, 64, (ov().valuename or {}).seed)
		if n ~= nil then
			T.f_orgAction(id, 'seed', {entrant = e.id, seed = n})
		end
	elseif pick == 'dq' and T.f_ask('dq') == 'yes' then
		T.f_orgAction(id, 'dq', {entrant = e.id})
	elseif pick == 'remove' and T.f_ask('remove') == 'yes' then
		T.f_orgAction(id, 'remove', {entrant = e.id})
	end
end

-- The event settings: the values shown and how confirm cycles them.
T.formats = {'single', 'double', 'pools', 'swiss'}
T.bestOfChoices = {false, 1, 3, 5, 7}
T.topSizes = {0, 4, 8, 16, 32, 64}
T.signupModes = {'closed', 'request', 'open'}
T.noshowMinutes = {0, 3, 5, 10, 15}
T.setupModes = {'approve', 'open'}
T.streamTakes = {'any', 'marked'}
-- PLAY (the venue's online_calls), HOST, and AUTO CONFIRM (seconds; 0:
-- off).
T.playModes = {'off', 'all', 'overflow'}
T.hostSides = {'a', 'b'}
T.confirmSeconds = {0, 60, 180, 300}
-- Whether the server lets this account use test AI (ikemen_test_ai): nil
-- until it answered. TEST AI shows in the event settings only when it does.
T.testAIAllowed = nil

local function cycle(list, v)
	for i, x in ipairs(list) do
		if x == v then
			return list[i % #list + 1]
		end
	end
	return list[1]
end

-- Asks the server once whether this account may use test AI; the answer
-- sets T.testAIAllowed.
function T.f_checkTestAIAllowed()
	if T.testAIAllowed ~= nil or T.testAIAsked or nakama == nil or nakama.checkTestAI == nil or nakama.on == nil then
		return
	end
	T.testAIAsked = true
	nakama.on('test_ai', function(_, ev)
		local p = type(ev.payload) == 'table' and ev.payload or {}
		T.testAIAllowed = ev.error == nil and p.enabled == true and p.allowed == true
		-- The refusal screen shows it (online.f_reasonText 'test_ai_denied').
		if type(p.user_id) == 'string' and p.user_id ~= '' then
			online.testAIUser = p.user_id
		end
	end, 'tournament_test_ai')
	if not pcall(nakama.checkTestAI) then
		T.testAIAllowed = false
	end
end

-- The rows of the event settings for s = {open, format, options, rules,
-- settings}. The options (AUTO CONFIRM, AUTO NO-SHOW, TEST AI, HIDE
-- OPPONENTS, GF BEST OF) change only while the tournament is open, as
-- the format; the side rules (SWITCH SIDES, WINNER KEEPS) and the venue
-- (PLAY, HOST) any time.
function T.eventSettingRows(s)
	local st = (ov().setting or {}).text or {}
	local vn = ov().valuename or {}
	local o = s.options
	local rows = {}
	local function add(name, value)
		table.insert(rows, {name = name, text = st[name] or name, value = value or ''})
	end
	local function bo(v)
		if tonumber(v) == nil then
			return vn.any
		end
		return valueName('bestof', v)
	end
	local function onOff(v)
		return v and vn.on or vn.off
	end
	if s.open then
		add('format', formatText(s.format))
		add('bestof', bo(o.best_of))
		if s.format == 'pools' then
			add('poolsbestof', bo(o.pools_best_of))
		end
		add('topcut', (tonumber(o.top_size) or 0) > 0 and valueName('topcut', o.top_size) or vn.off)
		if (tonumber(o.top_size) or 0) > 0 then
			add('topbestof', bo(o.top_best_of))
		end
		if s.format ~= 'swiss' then
			add('gfbestof', bo(o.gf_best_of))
		end
		add('signup', (vn.signup or {})[o.signup or 'closed'] or o.signup)
		local confirm = tonumber(o.confirm_seconds) or 180
		add('autoconfirm', confirm > 0 and valueName('minutes', math.floor(confirm / 60)) or vn.off)
		add('autonoshow', onOff(o.auto_no_show == true))
		if T.testAIAllowed or o.test_ai == true then
			add('testai', onOff(o.test_ai == true))
		end
		local hide = o.hide_opponents
		if hide == nil then
			hide = o.redraw == true
		end
		add('hideopponents', onOff(hide))
	end
	for _, item in ipairs({'rounds', 'time', 'life', 'speed', 'guardbreak', 'dizzy', 'redlife', 'draws'}) do
		local key = lobby.matchRuleItems[item]
		local v = s.rules[key]
		add(item, v == nil and vn.any or lobby.f_ruleText(key, v))
	end
	add('switchsides', onOff(s.rules.switch_sides == true))
	add('winnerkeeps', onOff(s.rules.winner_keeps_selection == true))
	local secs = tonumber(s.settings.noshow_seconds) or 0
	add('noshow', secs > 0 and valueName('minutes', math.floor(secs / 60)) or vn.off)
	add('setupmode', (vn.setup_mode or {})[s.settings.setup_mode or 'approve'] or s.settings.setup_mode)
	add('streamtakes', (vn.stream_takes or {})[s.settings.stream_takes or 'any'] or s.settings.stream_takes)
	add('play', (vn.play or {})[s.settings.online_calls or 'off'] or s.settings.online_calls)
	add('host', (vn.host or {})[s.settings.host or 'a'] or s.settings.host)
	table.insert(rows, {name = 'save', text = actionText('save'), value = ''})
	table.insert(rows, {name = 'back', text = actionText('back'), value = ''})
	return rows
end

-- Confirm on an event setting: the next value. Returns true when it
-- changed.
function T.cycleEventSetting(s, name)
	local o = s.options
	local function nextBestOf(v)
		local n = cycle(T.bestOfChoices, tonumber(v) or false)
		return n or nil
	end
	if name == 'format' then
		s.format = cycle(T.formats, s.format)
		if s.format ~= 'pools' then
			o.pools_best_of = nil
		end
		if s.format == 'swiss' then
			o.gf_best_of = nil
		end
		if s.format == 'pools' then
			o.redraw = nil
		end
	elseif name == 'bestof' then
		o.best_of = nextBestOf(o.best_of)
	elseif name == 'poolsbestof' then
		o.pools_best_of = nextBestOf(o.pools_best_of)
	elseif name == 'topcut' then
		o.top_size = cycle(T.topSizes, tonumber(o.top_size) or 0)
		if o.top_size == 0 then
			o.top_best_of = nil
		end
	elseif name == 'topbestof' then
		o.top_best_of = nextBestOf(o.top_best_of)
	elseif name == 'gfbestof' then
		o.gf_best_of = nextBestOf(o.gf_best_of)
	elseif name == 'autoconfirm' then
		local v = tonumber(o.confirm_seconds) or 180
		o.confirm_seconds = cycle(T.confirmSeconds, v)
	elseif name == 'autonoshow' then
		o.auto_no_show = not (o.auto_no_show == true)
	elseif name == 'testai' then
		o.test_ai = not (o.test_ai == true)
	elseif name == 'hideopponents' then
		local hide = o.hide_opponents
		if hide == nil then
			hide = o.redraw == true
		end
		o.hide_opponents = not hide
	elseif name == 'switchsides' then
		s.rules.switch_sides = not (s.rules.switch_sides == true)
	elseif name == 'winnerkeeps' then
		s.rules.winner_keeps_selection = not (s.rules.winner_keeps_selection == true)
	elseif name == 'play' then
		s.settings.online_calls = cycle(T.playModes, s.settings.online_calls or 'off')
	elseif name == 'host' then
		s.settings.host = cycle(T.hostSides, s.settings.host or 'a')
	elseif name == 'signup' then
		o.signup = cycle(T.signupModes, o.signup or 'closed')
	elseif name == 'noshow' then
		local m = cycle(T.noshowMinutes, math.floor((tonumber(s.settings.noshow_seconds) or 0) / 60))
		s.settings.noshow_seconds = m * 60
	elseif name == 'setupmode' then
		s.settings.setup_mode = cycle(T.setupModes, s.settings.setup_mode or 'approve')
	elseif name == 'streamtakes' then
		s.settings.stream_takes = cycle(T.streamTakes, s.settings.stream_takes or 'any')
	elseif lobby.matchRuleItems[name] ~= nil then
		return lobby.f_cycleRule(s.rules, lobby.matchRuleItems[name], 1)
	else
		return false
	end
	return true
end

-- SAVE: update {rules (and format and options while open)}, then the
-- venue settings. Returns whether both were taken.
function T.f_saveEventSettings(id, s, draw)
	local a = {rules = s.rules}
	if s.open then
		a.format, a.options = s.format, s.options
	end
	local answer = T.f_orgAction(id, 'save', a, draw)
	if answer == nil then
		return false
	end
	local settings = {noshow_seconds = tonumber(s.settings.noshow_seconds) or 0, setup_mode = s.settings.setup_mode,
		stream_takes = s.settings.stream_takes, online_calls = s.settings.online_calls, host = s.settings.host}
	return T.f_orgAction(id, 'settings', {settings = settings}, draw) ~= nil
end

local function eventSettings(org)
	local view, desk = org.view or {}, org.desk or {}
	local s = {open = view.state == 'open', format = view.format, options = copy(view.options), rules = copy(view.rules),
		settings = copy(desk.settings)}
	T.f_checkTestAIAllowed()
	local allowed = T.testAIAllowed
	T.f_listScreen({
		title = (ov().menu.itemname or {}).event or '',
		items = function()
			return T.eventSettingRows(s)
		end,
		-- TEST AI shows once the server says this account may use it.
		tick = function()
			if T.testAIAllowed ~= allowed then
				allowed = T.testAIAllowed
				return true
			end
			return false
		end,
		select = function(name)
			if name == 'back' then
				return 'back'
			elseif name == 'save' then
				if T.f_saveEventSettings(org.id, s) then
					return 'done'
				end
				return nil
			end
			if T.cycleEventSetting(s, name) then
				ui.snd(info().cursor.move.snd)
			end
		end,
	})
end

-- The organiser's state: the view (get) and the desk (the floor as
-- organiser), polled; tick() polls and answers whether either changed.
local function newOrg(id)
	local org = {id = id}
	org.vp = T.newPoller('get', {id = id}, T.pollSeconds.event, nil)
	org.dp = T.newPoller('floor', {id = id, as = 'organiser'}, T.pollSeconds.organiser, id)
	org.conn = {}
	function org.tick()
		T.f_keepConnected(org.conn)
		local changed = false
		if T.pollTick(org.vp) then
			org.view = org.vp.data
			changed = true
		end
		if T.pollTick(org.dp) then
			org.desk = org.dp.data
			changed = true
		end
		return changed
	end
	function org.refresh()
		T.pollNow(org.vp)
		T.pollNow(org.dp)
	end
	return org
end

-- A screen of org's rows: rows(org) gives them, act(org, row) acts on one.
local function orgRowsScreen(org, title, rows, act)
	T.f_listScreen({
		title = title,
		items = function()
			return rows(org)
		end,
		tick = org.tick,
		select = function(name)
			for _, r in ipairs(rows(org)) do
				if r.name == name then
					act(org, r)
					org.refresh()
					break
				end
			end
		end,
	})
end

-- SCHEDULE's rows for s = {starts_at, checkin_minutes}: START TIME, the
-- CHECK-IN WINDOW (with a start time), SAVE and BACK.
function T.scheduleRows(s)
	local st = (ov().setting or {}).text or {}
	local rows = {{name = 'starts', text = st.starts or 'START TIME', value = T.whenValue(s.starts_at)}}
	if (tonumber(s.starts_at) or 0) > 0 then
		table.insert(rows, {name = 'checkin_minutes', text = st.checkin_minutes or 'CHECK-IN WINDOW',
			value = T.checkinValue(s.checkin_minutes)})
	end
	table.insert(rows, {name = 'save', text = actionText('schedule'), value = ''})
	table.insert(rows, {name = 'back', text = actionText('back'), value = ''})
	return rows
end

-- SCHEDULE: the start time and the check-in window, saved with update
-- {starts_at, checkin_minutes} (0 and 0 take the start time away).
local function scheduleScreen(org)
	local view = org.view or {}
	local s = {starts_at = tonumber(view.starts_at) or 0, checkin_minutes = tonumber(view.checkin_minutes) or 0}
	local st = (ov().setting or {}).text or {}
	T.f_listScreen({
		title = (ov().menu.itemname or {}).schedule or '',
		items = function()
			return T.scheduleRows(s)
		end,
		select = function(name)
			if name == 'back' then
				return 'back'
			elseif name == 'starts' then
				local e = T.f_pickWhen(st.starts or 'START TIME', s.starts_at)
				if e ~= nil then
					s.starts_at = e
					if e == 0 then
						s.checkin_minutes = 0
					end
				end
			elseif name == 'checkin_minutes' then
				s.checkin_minutes = cycle(T.checkinMinutes, tonumber(s.checkin_minutes) or 0)
				ui.snd(info().cursor.move.snd)
			elseif name == 'save' then
				if T.f_orgAction(org.id, 'schedule', s) ~= nil then
					return 'done'
				end
			end
		end,
	})
end

-- SERIES: links the event to one of the player's series (or a new one);
-- a linked event can also move to another series or leave its own.
local function seriesScreen(org)
	local view = org.view or {}
	local title = (ov().menu.itemname or {}).series or ''
	if type(view.series) == 'string' and view.series ~= '' then
		local pick = T.f_choose(title, {
			{name = 'linkseries', text = actionText('linkseries'), value = ''},
			{name = 'leaveseries', text = actionText('leaveseries'), value = view.series_name or ''},
		}, view.series_name)
		if pick == 'leaveseries' then
			if T.f_ask('unlink') == 'yes' then
				T.f_orgAction(org.id, 'link', {series = ''})
			end
			return
		elseif pick ~= 'linkseries' then
			return
		end
	end
	local x = T.f_pickSeries(title, false)
	if type(x) == 'table' then
		T.f_orgAction(org.id, 'link', {series = x.id})
	end
end

-- DELETE: asked twice (tournament.ask.text.delete, then deleteagain),
-- then delete {id}. Returns whether the tournament is gone.
local function deleteEvent(org)
	if T.f_ask('delete') ~= 'yes' or T.f_ask('deleteagain') ~= 'yes' then
		return false
	end
	return T.f_orgAction(org.id, 'delete') ~= nil
end

-- The TO menu of tournament id. Returns 'deleted' once DELETE deleted the
-- tournament (the screens behind it go back to the list).
function T.f_organiser(id)
	local org = newOrg(id)
	local view, err, code = T.call('get', {id = id}, function() end, 'tournament')
	if view == nil then
		if err ~= 'cancel' then
			warn(serverError(err, code))
		end
		return
	end
	org.view = view
	org.vp.data, org.vp.since = view, view.since
	org.vp.at = now() + org.vp.seconds
	org.desk = T.call('floor', {id = id, as = 'organiser'}, function() end, 'tournament') or {}
	org.dp.data, org.dp.since = org.desk, org.desk.since
	org.dp.at = now() + org.dp.seconds
	local mi = ov().menu
	local infoTexts = ov().info.text or {}
	local vn = ov().valuename or {}
	T.f_listScreen({
		title = ov().title.text,
		items = function()
			local shown = T.organiserItems(org.view, org.desk)
			local rows = {}
			for _, name in ipairs(mi.itemname_order or {}) do
				local text = (mi.itemname or {})[name]
				if shown[name] and text ~= nil and text ~= '' then
					local value = ''
					local settings = (org.desk or {}).settings or {}
					if name == 'attention' then
						value = tostring(#((org.desk or {}).attention or {}))
					elseif name == 'checkin' then
						value = (org.view.checkin or {}).open and vn.open or vn.closed
					elseif name == 'autocall' then
						value = settings.auto_call and vn.on or vn.off
					elseif name == 'schedule' then
						value = T.whenShort(org.view)
						if value == '' then
							value = createText().none or ''
						end
					elseif name == 'series' then
						value = org.view.series_name or createText().none or ''
					elseif name == 'start' then
						-- The time left to the start time, when it has one.
						local secs = T.secondsTo(org.view)
						value = secs ~= nil and T.timeLeft(secs) or ''
					end
					table.insert(rows, {name = name, text = text, value = value or ''})
				end
			end
			return rows
		end,
		tick = org.tick,
		info = function(name)
			return infoTexts[name] or ''
		end,
		select = function(name)
			if name == 'back' then
				return 'back'
			elseif name == 'attention' then
				orgRowsScreen(org, mi.itemname.attention, function(o)
					return T.attentionRows(o.desk)
				end, function(o, r)
					if r.item ~= nil then
						attentionActions(o, r.item)
					end
				end)
			elseif name == 'calls' then
				orgRowsScreen(org, mi.itemname.calls, function(o)
					return T.queueRows(o.desk)
				end, function(o, r)
					if r.item ~= nil then
						callActions(o, r)
					end
				end)
			elseif name == 'setups' then
				orgRowsScreen(org, mi.itemname.setups, function(o)
					return T.setupRows(o.desk)
				end, function(o, r)
					if r.item ~= nil then
						setupActions(o, r.item)
					end
				end)
			elseif name == 'players' then
				orgRowsScreen(org, mi.itemname.players, function(o)
					return T.playerRows(o.view)
				end, function(o, r)
					if r.name == 'addplayer' then
						local n = lobby.f_input('entrant', '', 32)
						if n ~= nil and n ~= '' then
							T.f_orgAction(o.id, 'addplayer', {name = n})
						end
					elseif r.name == 'requests' then
						orgRowsScreen(o, actionText('requests', #(o.view.requests or {})), function(o2)
							local rows = {}
							for i, a in ipairs(T.attentionRows(o2.desk)) do
								if a.item ~= nil and a.item.kind == 'request' then
									table.insert(rows, a)
								end
							end
							if #rows == 0 then
								rows = {{name = 'none', text = rowText('none'), value = ''}}
							end
							return rows
						end, function(o2, r2)
							if r2.item ~= nil then
								attentionActions(o2, r2.item)
							end
						end)
					elseif r.item ~= nil then
						playerActions(o, r.item)
					end
				end)
			elseif name == 'event' then
				eventSettings(org)
			elseif name == 'schedule' then
				scheduleScreen(org)
			elseif name == 'series' then
				seriesScreen(org)
			elseif name == 'delete' then
				if deleteEvent(org) then
					org.deleted = true
					return 'back'
				end
			elseif name == 'checkin' then
				T.f_orgAction(id, 'checkinwindow', {open = not (org.view.checkin or {}).open})
			elseif name == 'autocall' then
				local s = copy((org.desk or {}).settings)
				T.f_orgAction(id, 'settings', {settings = {auto_call = not s.auto_call}})
			elseif name == 'callnext' then
				T.f_orgAction(id, 'run')
			elseif name == 'start' then
				if T.f_ask('start') == 'yes' then
					-- can_delete: the creator, whose running slot START takes
					-- (an older server's view has no can_delete: as before).
					T.f_orgAction(id, 'start', {host = org.view.can_delete ~= false})
				end
			elseif name == 'redraw' then
				if T.f_ask('redraw') == 'yes' then
					T.f_orgAction(id, 'redraw')
				end
			elseif name == 'board' then
				T.f_board(id)
			end
			org.refresh()
		end,
	})
	if org.deleted then
		return 'deleted'
	end
	return nil
end

-- ---------------------------------------------------------------------------
-- New tournament

-- NEW TOURNAMENT: the name (keyboard), format, best-of, sign-up and PLAY
-- (VENUE, ONLINE or SETUPS FIRST: the venue's online_calls), then create;
-- the creator lands in the TO menu. Returns the new tournament's id, or
-- nil (also when the TO menu deleted it at once).
--
-- Phase 4 servers add rows, each only when the server has it:
--   * ROUNDS and TIME, filled in with the rules a new event gets when the
--     create leaves them out (T.defaults: the server's ranked rules), and
--     BEST OF filled in with their best-of; rules go in the create only
--     when the organiser changed them, and BEST OF has no ANY then (the
--     server would fill its own in);
--   * START TIME (T.f_pickWhen) and, with one, CHECK-IN (the window that
--     opens by itself before it), when T.features.schedule;
--   * SERIES (T.f_pickSeries: NONE, one of the player's series or a new
--     one), when T.features.series.
-- Without them the create is the one an older server takes.
function T.f_create()
	local ct = ti().create.text or {}
	local vn = ov().valuename or {}
	local features = type(T.features) == 'table' and T.features or {}
	local defaults = type(T.defaults) == 'table' and T.defaults or {}
	local s = {name = ct.default or 'TOURNAMENT', format = 'single', options = {signup = 'closed', best_of = defaults.best_of},
		play = 'off', starts_at = 0, checkin_minutes = 0, series = nil, seriesName = nil, rules = nil, rulesChanged = false,
		created = nil}
	-- A friends' room: everyone in it was invited, and plays from home.
	if lobby.f_inFriendsRoom ~= nil and lobby.f_inFriendsRoom() then
		s.options.signup = 'open'
		s.play = 'all'
	end
	if type(defaults.rules) == 'table' then
		s.rules = copy(defaults.rules)
	end
	-- BEST OF's choices: no ANY when the server fills its default in.
	local bestOfs = T.bestOfChoices
	if defaults.best_of ~= nil then
		bestOfs = {}
		local has = false
		for _, b in ipairs(T.bestOfChoices) do
			if b then
				table.insert(bestOfs, b)
				has = has or b == defaults.best_of
			end
		end
		if not has then
			table.insert(bestOfs, defaults.best_of)
			table.sort(bestOfs)
		end
	end
	local st = (ov().setting or {}).text or {}
	T.f_listScreen({
		title = ct.title or '',
		items = function()
			local bo = tonumber(s.options.best_of)
			local rows = {
				{name = 'name', text = ct.name or 'NAME', value = s.name},
				{name = 'format', text = ct.format or 'FORMAT', value = formatText(s.format)},
				{name = 'bestof', text = ct.bestof or 'BEST OF', value = bo and valueName('bestof', bo) or (vn.any or '')},
			}
			if s.rules ~= nil then
				for _, item in ipairs({'rounds', 'time'}) do
					local key = lobby.matchRuleItems[item]
					local v = s.rules[key]
					table.insert(rows, {name = item, text = st[item] or item, value = v == nil and (vn.any or '') or lobby.f_ruleText(key, v)})
				end
			end
			table.insert(rows, {name = 'signup', text = ct.signup or 'SIGN-UP', value = (vn.signup or {})[s.options.signup] or s.options.signup})
			table.insert(rows, {name = 'play', text = ct.play or 'PLAY', value = (vn.play or {})[s.play] or s.play})
			if features.schedule then
				table.insert(rows, {name = 'starts', text = ct.starts or 'START TIME', value = T.whenValue(s.starts_at)})
				if s.starts_at > 0 then
					table.insert(rows, {name = 'checkin', text = ct.checkin or 'CHECK-IN', value = T.checkinValue(s.checkin_minutes)})
				end
			end
			if features.series then
				table.insert(rows, {name = 'series', text = ct.series or 'SERIES', value = s.seriesName or ct.none or ''})
			end
			table.insert(rows, {name = 'create', text = ct.create or 'CREATE', value = ''})
			table.insert(rows, {name = 'back', text = ct.back or 'BACK', value = ''})
			return rows
		end,
		select = function(name)
			if name == 'back' then
				return 'back'
			elseif name == 'name' then
				local n = lobby.f_input('tournamentname', s.name, 48)
				if n ~= nil and n ~= '' then
					s.name = n
				end
			elseif name == 'format' then
				s.format = cycle(T.formats, s.format)
			elseif name == 'bestof' then
				s.options.best_of = cycle(bestOfs, tonumber(s.options.best_of) or false) or nil
			elseif (name == 'rounds' or name == 'time') and s.rules ~= nil then
				if lobby.f_cycleRule(s.rules, lobby.matchRuleItems[name], 1) then
					s.rulesChanged = true
				end
			elseif name == 'signup' then
				s.options.signup = cycle(T.signupModes, s.options.signup)
			elseif name == 'play' then
				s.play = cycle(T.playModes, s.play)
			elseif name == 'starts' then
				local e = T.f_pickWhen(ct.starts or 'START TIME', s.starts_at)
				if e ~= nil then
					s.starts_at = e
				end
			elseif name == 'checkin' then
				s.checkin_minutes = cycle(T.checkinMinutes, s.checkin_minutes)
			elseif name == 'series' then
				local x = T.f_pickSeries(ct.series or 'SERIES', true)
				if x == false then
					s.series, s.seriesName = nil, nil
				elseif type(x) == 'table' then
					s.series, s.seriesName = x.id, x.name
				end
			elseif name == 'create' then
				local venue = nil
				if s.play ~= 'off' then
					venue = {online_calls = s.play}
				end
				local answer = T.f_orgAction(nil, 'create', {name = s.name, format = s.format, options = s.options, venue = venue,
					starts_at = s.starts_at, checkin_minutes = s.checkin_minutes, series = s.series,
					rules = s.rulesChanged and s.rules or nil})
				if answer ~= nil and type(answer.id) == 'string' then
					s.created = answer.id
					return 'done'
				end
			end
		end,
	})
	if s.created ~= nil and T.f_organiser(s.created) == 'deleted' then
		return nil
	end
	return s.created
end

-- ---------------------------------------------------------------------------
-- Series (phase 4)
--
-- A series is a named, ordered list of tournaments with standings over its
-- finished ones: placement points summed per player, worked out by the
-- server on every read from the points table and COUNT BEST its
-- organisers set (so a change of either scores every event again). A
-- tournament joins or leaves a series only through its own update (the
-- TO menu's SERIES, NEW TOURNAMENT's SERIES, or ADD EVENT below, all
-- update {id, series} or create {series}), so nobody can pull someone
-- else's events into their series. The screens:
--   * the list of series (series_list; the extra key shows all or the
--     player's own), with NEW SERIES first in a game that has NEW
--     TOURNAMENT;
--   * a series (series_get, polled with since every
--     T.pollSeconds.series): its standings (rank, name, tag, events
--     played and points; tournament.series.info shows the highlighted
--     player's results) or its events (name, start time or winner, state;
--     confirm opens the event); the extra key swaps them. Its organisers
--     get ORGANISER first: RENAME, POINTS, COUNT BEST, ADD EVENT, REMOVE
--     EVENT and, for its creator, DELETE SERIES.
-- Every element is tournament.series.* (nakama/lobby-screenpack.md); the
-- screens show only on a server whose answers carry features.series.

local function se()
	return ti().series or {}
end

local function seriesText(key)
	return (se().text or {})[key]
end

-- The POINTS presets: each row's points go to its place and every place
-- after it down to the next row's (tied players share them). STANDARD is
-- the server's default (everyone placed down to 256th scores at least
-- 1), FLAT a short table, WINNER ONLY counts the wins. In the order
-- POINTS shows them.
T.seriesPoints = {
	standard = {{place = 1, points = 100}, {place = 2, points = 75}, {place = 3, points = 60}, {place = 4, points = 50},
		{place = 5, points = 40}, {place = 7, points = 32}, {place = 9, points = 24}, {place = 13, points = 18},
		{place = 17, points = 12}, {place = 25, points = 8}, {place = 33, points = 5}, {place = 49, points = 3},
		{place = 65, points = 2}, {place = 97, points = 1}},
	flat = {{place = 1, points = 10}, {place = 2, points = 7}, {place = 3, points = 5}, {place = 5, points = 3},
		{place = 9, points = 1}},
	winner = {{place = 1, points = 1}, {place = 2, points = 0}},
}
T.seriesPointsOrder = {'standard', 'flat', 'winner'}
-- COUNT BEST: ALL (0: every event counts), or only the best 2 to
-- T.seriesBestMax results.
T.seriesBestMax = 32

-- The preset a points table is ('standard', 'flat' or 'winner'), or
-- 'custom' (a table a tool set); no table is the server's default.
function T.pointsPreset(tbl)
	if type(tbl) ~= 'table' or #tbl == 0 then
		return 'standard'
	end
	for _, name in ipairs(T.seriesPointsOrder) do
		local preset = T.seriesPoints[name]
		local same = #preset == #tbl
		for i = 1, same and #preset or 0 do
			local x = tbl[i]
			if type(x) ~= 'table' or tonumber(x.place) ~= preset[i].place or tonumber(x.points) ~= preset[i].points then
				same = false
				break
			end
		end
		if same then
			return name
		end
	end
	return 'custom'
end

-- The rows of a series_list answer: {kind = 'series', id, name, events
-- (how many), mine (the player organises it)}.
function T.seriesListRows(answer)
	local rows = {}
	for _, x in ipairs(type(answer) == 'table' and type(answer.series) == 'table' and answer.series or {}) do
		if type(x) == 'table' and type(x.id) == 'string' then
			table.insert(rows, {kind = 'series', id = x.id, name = tostring(x.name or ''), events = tonumber(x.events) or 0,
				mine = x.organiser == true})
		end
	end
	return rows
end

-- A series screen's rows for data (the series_get answer) and view
-- ('standings' or 'events'): ORGANISER first for the series' organisers
-- ({kind = 'organiser'}), then the standings ({kind = 'standing', rank,
-- name, tag, points, events, results, mine}: rank as the server gives it,
-- shared by tied players) or the events in the series' order ({kind =
-- 'event', id, name, when, state, event}: when is the winner of a
-- finished event and the start time of an open one, T.whenShort).
function T.seriesRows(data, view)
	data = type(data) == 'table' and data or {}
	local rows = {}
	if data.organiser == true then
		table.insert(rows, {kind = 'organiser'})
	end
	if view == 'events' then
		for _, e in ipairs(type(data.events) == 'table' and data.events or {}) do
			if type(e) == 'table' and type(e.id) == 'string' then
				local when = ''
				if e.state == 'finished' and type(e.winner) == 'string' then
					when = e.winner
				elseif e.state == 'open' then
					when = T.whenShort(e)
				end
				table.insert(rows, {kind = 'event', id = e.id, name = tostring(e.name or ''), when = when, state = e.state, event = e})
			end
		end
		return rows
	end
	for i, r in ipairs(type(data.standings) == 'table' and data.standings or {}) do
		if type(r) == 'table' then
			table.insert(rows, {kind = 'standing', rank = tonumber(r.rank) or i, name = tostring(r.name or ''),
				tag = tostring(r.tag or ''), points = tonumber(r.points) or 0, events = tonumber(r.events) or 0,
				results = type(r.results) == 'table' and r.results or {}, mine = r.you == true})
		end
	end
	return rows
end

-- The widest info line (tournament.series.info), in lobby units: a
-- regular's results past it are left out, oldest first.
T.seriesInfoWidth = 300

-- The width of text as tournament.series.info draws it (about 4 units a
-- character, as f-4x6, where the lobby cannot measure it).
local function seriesInfoWidth(text)
	local w = ui.textWidth ~= nil and ui.textWidth(se().info, text) or 0
	if w > 0 then
		return w
	end
	return #text * 4
end

-- The info line of the highlighted row: a standings row's results in the
-- series' order, each its place (tournament.series.text.place) and points
-- (text.result), a result COUNT BEST leaves out in text.dropped; as many
-- of the newest as fit T.seriesInfoWidth, after '...' when older ones are
-- left out; an open event's start time in full with the time left.
function T.seriesInfo(row)
	if type(row) ~= 'table' then
		return ''
	end
	if row.kind == 'standing' then
		local parts = {}
		for _, x in ipairs(row.results or {}) do
			if type(x) == 'table' then
				local part = fmt(seriesText('result'), fmt(seriesText('place'), tonumber(x.p) or 0), tonumber(x.points) or 0)
				if x.counted == false then
					part = fmt(seriesText('dropped'), part)
				end
				table.insert(parts, part)
			end
		end
		local text = table.concat(parts, '  ')
		if seriesInfoWidth(text) <= T.seriesInfoWidth then
			return text
		end
		local shown = {}
		for i = #parts, 1, -1 do
			table.insert(shown, 1, parts[i])
			if #shown > 1 and seriesInfoWidth('...  ' .. table.concat(shown, '  ')) > T.seriesInfoWidth then
				table.remove(shown, 1)
				break
			end
		end
		return '...  ' .. table.concat(shown, '  ')
	elseif row.kind == 'event' and row.state == 'open' then
		return T.whenText(row.event)
	end
	return ''
end

-- A clip window of el's box at (x, y), or nil without a box.
local function boxWindow(el, x, y)
	local b = type(el) == 'table' and el.box or nil
	if type(b) ~= 'table' or not b.visible or b.coords == nil then
		return nil
	end
	local c = b.coords
	return {x + c[1], y + c[2], x + c[3], y + c[4] + 1}
end

local function drawSeriesRow(r, x, y, window)
	local s = se()
	local function text(el, ...)
		return fmt(type(el) == 'table' and el.text or nil, ...)
	end
	if r.kind == 'new' or r.kind == 'organiser' then
		-- With the row's window like the other kinds: a text sprite keeps the
		-- last window it was given, so drawn without one it would be clipped
		-- to the row drawn before it and vanish.
		ui.drawText(s.eventname, seriesText(r.kind) or '', x, y, window)
	elseif r.kind == 'series' then
		ui.drawText(s.eventname, text(s.eventname, r.name), x, y, window)
		ui.drawText(s.events, text(s.events, r.events), x, y)
	elseif r.kind == 'standing' then
		ui.drawText(s.rank, text(s.rank, r.rank), x, y)
		ui.drawText(s.name, text(s.name, r.name), x, y, window)
		ui.drawText(s.tag, text(s.tag, r.tag), x, y)
		ui.drawText(s.events, text(s.events, r.events), x, y)
		ui.drawText(s.points, text(s.points, r.points), x, y)
	elseif r.kind == 'event' then
		ui.drawText(s.eventname, text(s.eventname, r.name), x, y, window)
		ui.drawText(s.eventwhen, text(s.eventwhen, r.when), x, y)
		ui.drawText(s.eventstate, ((s.eventstate or {}).text or {})[r.state or ''] or '', x, y)
	end
end

-- Draws a series screen: title (%s), count (%d events; nil: none), the
-- filter line, rows from top (sel highlighted), empty.text when empty,
-- and info.
local function drawSeriesRows(title, count, filterText, rows, sel, top, empty, infoText)
	local s = se()
	ui.drawPanels(s.panel)
	ui.drawText(s.title, fmt((s.title or {}).text, title))
	if count ~= nil then
		ui.drawText(s.count, fmt((s.count or {}).text, count))
	end
	ui.drawText(s.filter, filterText or '')
	local pos, spacing = s.pos or {0, 0}, s.spacing or {0, 0}
	ui.drawBox(s.box, pos[1], pos[2])
	if empty then
		ui.drawText(s.empty, (s.empty or {}).text, pos[1], pos[2])
	end
	for row = 1, math.max(1, s.visibleitems or 9) do
		local i = top + row - 1
		local r = rows[i]
		if r == nil then
			break
		end
		local x = pos[1] + (row - 1) * spacing[1]
		local y = pos[2] + (row - 1) * spacing[2]
		local el = s.row
		if i == sel and sel > 0 then
			el = s.active
		elseif r.mine then
			el = s.self
		end
		ui.drawElement(el, x, y, '')
		drawSeriesRow(r, x, y, boxWindow(el, x, y))
	end
	if infoText ~= nil and infoText ~= '' then
		ui.drawText(s.info, fmt((s.info or {}).text, infoText))
	end
end

-- The list of series: NEW SERIES (in a game with NEW TOURNAMENT; the
-- series it makes opens), then the server's series (all, or the
-- player's own: the extra key), each with its number of events; confirm
-- opens one (T.f_series).
--
-- What the closures change lives in st, a table (see T.f_list).
function T.f_seriesList()
	local st = {filter = 'all', rows = {}}
	local function load()
		local payload = {limit = 100}
		if st.filter == 'mine' then
			payload.mine = true
		end
		local answer, err, code = T.call('series_list', payload, nil, 'tournamentseries')
		if answer == nil then
			if err ~= 'cancel' then
				warn(serverError(err, code))
			end
			return false
		end
		st.rows = T.seriesListRows(answer)
		return true
	end
	if not load() then
		return
	end
	local title = (ti().list.series or {}).text or ''
	scrollScreen({
		geometry = se(),
		rows = function()
			local rows = {}
			if T.f_create ~= nil then
				table.insert(rows, {kind = 'new'})
			end
			for _, r in ipairs(st.rows) do
				table.insert(rows, r)
			end
			return rows
		end,
		extra = function()
			st.filter = st.filter == 'all' and 'mine' or 'all'
			load()
		end,
		select = function(r)
			if r.kind == 'new' then
				local x = T.f_newSeries()
				if x ~= nil then
					T.f_series(x.id)
				end
			else
				T.f_series(r.id)
			end
			if not status().connected then
				return 'close'
			end
			load()
		end,
		draw = function(rows, sel, top)
			drawSeriesRows(title, nil, ((se().filter or {}).text or {})[st.filter], rows, sel, top, #st.rows == 0, '')
		end,
	})
end

-- Whether the series of sp (a series_get poller) is gone: deleted while
-- it showed (its poll, or a change, answered No such series). The first
-- time, the server's text is shown; the series screens then close.
function T.noteSeriesGone(sp)
	if not sp.gone and T.seriesGone(sp.err, sp.code) then
		sp.gone = true
		warn(serverError(sp.err, sp.code))
	end
	return sp.gone == true
end

-- series_save over the series sp (a series_get poller) shows: its name,
-- points table and COUNT BEST as they are, with changes over them (so a
-- server that takes only the fields it is given and one that takes them
-- all both keep the rest; admins are never sent: only the creator may
-- change them). The answer (the series as series_get gives it) becomes
-- sp's data. Returns the answer, or nil after a refusal (shown).
local function seriesSave(sp, changes)
	local d = sp.data or {}
	local p = {id = sp.payload.id, name = d.name, points_table = d.points_table, count_best = tonumber(d.count_best) or 0}
	for k, v in pairs(changes) do
		p[k] = v
	end
	local a, e, c = T.call('series_save', p, nil, 'tournamentsend')
	if a == nil then
		if e ~= 'cancel' then
			warn(serverError(e, c))
		end
		sp.gone = sp.gone or T.seriesGone(e, c)
		return nil
	end
	if type(a.id) == 'string' then
		sp.data, sp.since = a, a.since
	end
	T.pollNow(sp)
	return a
end

-- ADD EVENT: one of the tournaments the player organises in no series
-- (list {organiser}; rows the player only entered are left out too, as
-- the server links only an organiser's), linked with the tournament's own
-- update {id, series}.
function T.addSeriesEvent(sp)
	local answer, err, code = T.call('list', {state = 'all', organiser = true, limit = 100}, nil, 'tournaments')
	if answer == nil then
		if err ~= 'cancel' then
			warn(serverError(err, code))
		end
		return
	end
	local states = (se().eventstate or {}).text or {}
	local rows = {}
	for _, r in ipairs(T.listRows(answer)) do
		if r.organiser == true and (type(r.series) ~= 'string' or r.series == '') then
			table.insert(rows, {name = 't:' .. r.id, text = tostring(r.name or ''), value = states[r.state or ''] or ''})
		end
	end
	if #rows == 0 then
		rows = {{name = 'none', text = rowText('none'), value = ''}}
	end
	local pick = T.f_choose(seriesText('add') or 'ADD EVENT', rows)
	if pick ~= nil and pick:sub(1, 2) == 't:' then
		T.f_orgAction(pick:sub(3), 'link', {series = sp.payload.id})
		T.pollNow(sp)
	end
end

-- The rows of a series' ORGANISER menu for data (the series_get answer):
-- RENAME, POINTS (the preset, or CUSTOM), COUNT BEST (ALL or the number),
-- ADD EVENT, REMOVE EVENT (with events), DELETE SERIES (its creator:
-- can_delete) and BACK.
function T.seriesOrganiserRows(data)
	data = type(data) == 'table' and data or {}
	local best = tonumber(data.count_best) or 0
	local rows = {
		{name = 'rename', text = seriesText('rename') or 'RENAME', value = tostring(data.name or '')},
		{name = 'points', text = seriesText('points') or 'POINTS', value = seriesText('points_' .. T.pointsPreset(data.points_table)) or ''},
		{name = 'best', text = seriesText('best') or 'COUNT BEST', value = best > 0 and tostring(best) or (seriesText('best_all') or '')},
		{name = 'add', text = seriesText('add') or 'ADD EVENT', value = ''},
	}
	if type(data.events) == 'table' and #data.events > 0 then
		table.insert(rows, {name = 'remove', text = seriesText('remove') or 'REMOVE EVENT', value = ''})
	end
	if data.can_delete == true then
		table.insert(rows, {name = 'delete', text = seriesText('delete') or 'DELETE SERIES', value = ''})
	end
	table.insert(rows, {name = 'back', text = actionText('back'), value = ''})
	return rows
end

-- The series' ORGANISER menu over sp (the series screen's poller).
-- Returns 'deleted' once DELETE SERIES (asked twice:
-- tournament.ask.text.deleteseries, then deleteagain) deleted it, or the
-- series turned out to be gone (T.noteSeriesGone).
function T.f_seriesOrganiser(sp)
	local out = {}
	T.f_listScreen({
		title = seriesText('organiser') or '',
		items = function()
			return T.seriesOrganiserRows(sp.data)
		end,
		tick = function()
			local changed = T.pollTick(sp)
			if T.noteSeriesGone(sp) then
				return 'close'
			end
			return changed
		end,
		select = function(name)
			local d = sp.data or {}
			if name == 'back' then
				return 'back'
			elseif name == 'rename' then
				local n = lobby.f_input('seriesname', tostring(d.name or ''), 32)
				if n ~= nil and n ~= '' and n ~= d.name then
					seriesSave(sp, {name = n})
				end
			elseif name == 'points' then
				local rows = {}
				for _, p in ipairs(T.seriesPointsOrder) do
					table.insert(rows, {name = p, text = seriesText('points_' .. p) or p, value = ''})
				end
				local pick = T.f_choose(seriesText('points') or 'POINTS', rows)
				if pick ~= nil and pick ~= T.pointsPreset(d.points_table) then
					seriesSave(sp, {points_table = T.seriesPoints[pick]})
				end
			elseif name == 'best' then
				local rows = {{name = 'b0', text = seriesText('best_all') or 'ALL', value = ''}}
				for n = 2, T.seriesBestMax do
					table.insert(rows, {name = 'b' .. n, text = tostring(n), value = ''})
				end
				local pick = T.f_choose(seriesText('best') or 'COUNT BEST', rows)
				local n = pick ~= nil and tonumber(pick:sub(2)) or nil
				if n ~= nil and n ~= (tonumber(d.count_best) or 0) then
					seriesSave(sp, {count_best = n})
				end
			elseif name == 'add' then
				T.addSeriesEvent(sp)
			elseif name == 'remove' then
				local states = (se().eventstate or {}).text or {}
				local rows = {}
				for _, e in ipairs(type(d.events) == 'table' and d.events or {}) do
					if type(e) == 'table' and type(e.id) == 'string' then
						table.insert(rows, {name = 't:' .. e.id, text = tostring(e.name or ''), value = states[e.state or ''] or ''})
					end
				end
				local pick = T.f_choose(seriesText('remove') or 'REMOVE EVENT', rows)
				if pick ~= nil and pick:sub(1, 2) == 't:' then
					seriesSave(sp, {remove = {pick:sub(3)}})
				end
			elseif name == 'delete' then
				if T.f_ask('deleteseries') == 'yes' and T.f_ask('deleteagain') == 'yes' then
					local a, e, c = T.call('series_delete', {id = sp.payload.id}, nil, 'tournamentsend')
					if a ~= nil then
						out.deleted = true
						return 'back'
					elseif e ~= 'cancel' then
						warn(serverError(e, c))
						sp.gone = sp.gone or T.seriesGone(e, c)
					end
				end
			end
		end,
	})
	if out.deleted or sp.gone then
		return 'deleted'
	end
	return nil
end

-- The screen of series id: its standings, or its events (the extra key),
-- with ORGANISER first for its organisers; polled every
-- T.pollSeconds.series with since.
function T.f_series(id)
	if type(id) ~= 'string' or id == '' then
		return
	end
	local answer, err, code = T.call('series_get', {id = id}, nil, 'tournamentseries')
	if answer == nil then
		if err ~= 'cancel' then
			warn(serverError(err, code))
		end
		return
	end
	local st = {view = 'standings'}
	local sp = T.newPoller('series_get', {id = id}, T.pollSeconds.series, nil)
	sp.data, sp.since = answer, answer.since
	sp.at = now() + sp.seconds
	scrollScreen({
		geometry = se(),
		rows = function()
			return T.seriesRows(sp.data, st.view)
		end,
		-- Closes once the series is gone (deleted by another organiser).
		tick = function()
			local changed = T.pollTick(sp)
			if T.noteSeriesGone(sp) then
				return 'close'
			end
			return changed
		end,
		extra = function()
			st.view = st.view == 'standings' and 'events' or 'standings'
		end,
		-- ORGANISER opens the organiser's menu, an event the event screen
		-- (the series is asked again after either); a standings row does
		-- nothing.
		select = function(r)
			if r.kind == 'organiser' then
				if T.f_seriesOrganiser(sp) == 'deleted' then
					return 'close'
				end
				T.pollNow(sp)
			elseif r.kind == 'event' then
				T.f_event(r.id)
				if not status().connected then
					return 'close'
				end
				T.pollNow(sp)
			end
		end,
		draw = function(rows, sel, top)
			local d = sp.data or {}
			local empty = true
			for _, r in ipairs(rows) do
				if r.kind ~= 'organiser' then
					empty = false
					break
				end
			end
			drawSeriesRows(tostring(d.name or ''), type(d.events) == 'table' and #d.events or 0,
				((se().filter or {}).text or {})[st.view], rows, sel, top, empty, T.seriesInfo(rows[sel]))
		end,
	})
end

-- ---------------------------------------------------------------------------
-- Title menu item

-- main.t_itemname.onlinetournaments: returns the function the title menu
-- runs after its fade out, or nil on an engine without nakama.rpc (an
-- older engine: the item does nothing).
function T.f_menu(t, item)
	if nakama == nil or nakama.rpc == nil then
		return nil
	end
	-- -menu ending on this item: a machine that is a setup on this server
	-- goes straight into setup mode.
	local boot = t ~= nil and item ~= nil and t[item] ~= nil and main.f_menuPathSelected(t[item].itemname)
	hook.run('main.t_itemname', t, item)
	-- The server picker (online.f_pickServer, when this build has it and
	-- the screenpack turns it on): back stays in the menu. At the end of a
	-- -menu path it lets the item through at once.
	local itemname = t ~= nil and item ~= nil and t[item] ~= nil and t[item].itemname or nil
	if online ~= nil and online.f_pickServer ~= nil and not online.f_pickServer('tournaments', itemname) then
		return nil
	end
	return function()
		main.f_waitForPreloads(true)
		T.f_run(boot)
		esc(false)
		resetKey()
		bgReset(motif[main.background].BGDef)
		fadeInInit(motif[main.group].fadein.FadeData)
		playBgm({source = 'motif.title', interrupt = true})
	end
end

-- The screens from the title menu: the list, or setup mode when boot and
-- this machine is a setup on the connected server.
function T.f_run(boot)
	if not online.f_ensureConnected(true, function()
		ui.drawBackground()
		ui.drawStatus('connecting')
		ui.drawForeground()
		refresh()
	end) then
		warn(online.f_reasonText('service'))
		return
	end
	bgReset(motif.lobbybgdef.BGDef)
	fadeInInit(info().fadein.FadeData)
	ui.playMusic(false)
	if lobby.f_roomName ~= nil then
		lobby.f_roomName()
	end
	T.f_loadPending()
	T.f_flushReports()
	local p = T.f_prefs()
	if boot and type(p.setup) == 'table' and p.setup.id ~= nil and tostring(p.setup.server or '') == T.serverKey() then
		T.f_setupMode(p.setup.id)
		return
	end
	T.f_list()
end

return T
