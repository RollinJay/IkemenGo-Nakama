package main

import (
	"os"
	"testing"
)

// tournamentLuaSetup loads tournament.lua over the lobby stubs: nakama.rpc
// records each call in rpcs (reply(i, answer, err, code) answers call i
// through the "rpc" handler), the server list's choice is selected, and
// jsonEncode/jsonDecode keep copies in files.
const tournamentLuaSetup = `
rpcs = {}
handlers = {}
nakama.on = function(ev, fn, name) handlers[ev] = fn end
rpcRefused = nil
-- autoReply(id, payload), when set, answers each call at once: answer, or
-- nil, err, code.
autoReply = nil
nakama.rpc = function(id, payload, tag)
	if rpcRefused ~= nil then
		return false, rpcRefused
	end
	table.insert(rpcs, {id = id, payload = payload, tag = tag})
	if autoReply ~= nil then
		local answer, err, code = autoReply(id, payload)
		handlers.rpc('rpc', {payload = {id = id, tag = tag, code = code or 0, answer = answer}, error = err})
	end
	return true
end
selected = ''
nakama.serverList = function() return {servers = {}, selected = selected} end
local function deep(v)
	if type(v) ~= 'table' then
		return v
	end
	local out = {}
	for k, x in pairs(v) do
		out[k] = deep(x)
	end
	return out
end
files = {}
jsonEncode = function(v, path) files[path] = deep(v) end
jsonDecode = function(path)
	if files[path] == nil then
		error('no file ' .. path)
	end
	return deep(files[path])
end
-- inputs['<pn>:<key>'] = true presses key on controller pn (-1: any
-- controller reads every press) for one read.
inputs = {}
getInput = function(pn, keys)
	for _, key in ipairs(keys or {}) do
		for k in pairs(inputs) do
			local kp, kk = k:match('^(%-?%d+):(.*)$')
			if kk == key and (pn == -1 or tonumber(kp) == pn) then
				inputs[k] = nil
				return true
			end
		end
	end
	return false
end
-- held['<pn>:<key>'] = true keeps key down on controller pn until it is
-- cleared (getInputTime answers 1 while it is down, 0 otherwise).
-- held[...] = frameNo instead (the frame it went down) answers the frames
-- it has been held, for hold-repeat.
held = {}
getInputTime = function(pn, keys)
	for _, key in ipairs(keys or {}) do
		local h = held[tostring(pn) .. ':' .. key]
		if type(h) == 'number' then
			return math.max(1, frameNo - h + 1)
		elseif h then
			return 1
		end
	end
	return 0
end
-- The engine's drawing and frames: refresh advances the clock a frame and
-- runs onFrame[frame] (frames counted from 1).
frameNo = 0
onFrame = {}
refresh = function()
	frameNo = frameNo + 1
	now = now + 1 / 60
	if onFrame[frameNo] ~= nil then
		onFrame[frameNo]()
	end
	if tick ~= nil then
		tick()
	end
	if frameNo > 20000 then
		error('the screen never ended')
	end
end
clearColor = function() end
bgDraw = function() end
bgReset = function() end
fadeInInit = function() end
rectDraw = function() end
sndPlay = function() end
motif.lobbybgdef = {bgclearcolor = {0, 0, 0}}
motif.lobby_info.status = {overlay = {}, text = {}}
motif.lobby_info.cursor = {move = {snd = {-1, 0}}, done = {snd = {-1, 0}}}
motif.lobby_info.cancel = {snd = {-1, 0}}
motif.lobby_info.browser = {menu = {cancel = {key = {'esc-key'}}, done = {key = {'done-key'}}}}
motif.lobby_info.fadein = {}
-- Screen elements: any field is a table, but no sprite data, so nothing is
-- drawn.
local noDraw = {TextSpriteData = true, RectData = true, AnimData = true, box = true}
function auto()
	return setmetatable({}, {__index = function(t, k)
		if noDraw[k] then
			return nil
		end
		local v = auto()
		rawset(t, k, v)
		return v
	end})
end
hook.run = function() end
motif.lobby_info.tournament = {
	round = {text = {winners = 'WINNERS ROUND %d', grand_final = 'GRAND FINAL', pool = 'POOL %d'}},
	organiser = {valuename = {number = 'SETUP %d'}},
	bestof = {text = {all = 'BEST OF %d', pools = 'POOLS: BEST OF %d', top = 'TOP %d: BEST OF %d', any = 'ANY SCORE'}},
	format = {text = {single = 'SINGLE ELIMINATION'}},
	phase = {text = {open = 'SIGN-UP', bracket = 'BRACKET', finished = 'FINISHED'}},
	event = {status = {text = {called = 'YOUR SET IS ON %s'}}, next = {text = {called = 'ON %s', ahead = '%d SETS AHEAD',
		waiting = 'WAITING FOR SET %s', eliminated = 'OUT, PLACE %d', champion = 'CHAMPION', none = 'NO SET YET'}}},
	sets = {state = {text = {pending = 'NOT READY', ready = 'READY', called = 'ON %s', playing = 'PLAYING',
		disputed = 'DISPUTED', done = '%d-%d', won = '%s WINS', dead = 'NOT PLAYED'}}},
	menu = {next = {key = {'D'}}, previous = {key = {'U'}}, done = {key = {'a', 'b', 'c', 'x', 'y', 'z'}}, cancel = {key = {'m'}}, extra = {key = {'s'}}},
	call = auto(), result = auto(),
	ask = {text = {}, item = {offset = {160, 124}, spacing = {0, 14}, active = {offset = {0, 0}}}},
}
package.preload['external.script.tournament_chart'] = function() return dofile('../external/script/tournament_chart.lua') end
T = dofile('../external/script/tournament.lua')
function reply(i, answer, err, code)
	handlers.rpc('rpc', {payload = {id = rpcs[i].id, tag = rpcs[i].tag, code = code or 0, answer = answer}, error = err})
end
`

func runTournamentLua(t *testing.T, body string) {
	t.Helper()
	if _, err := os.Stat("../external/script/tournament.lua"); err != nil {
		t.Skip(err)
	}
	runLobbyLua(t, tournamentLuaSetup+body)
}

// The event menu shows sign up, leave, check in and organiser only when
// they apply.
func TestTournamentEventItems(t *testing.T) {
	runTournamentLua(t, `
		local function items(view, floor)
			local shown = T.eventItems(view, floor)
			local out = {}
			for _, k in ipairs({'signup', 'leave', 'checkin', 'sets', 'standings', 'rules', 'setup', 'board', 'organiser', 'back'}) do
				if shown[k] then
					table.insert(out, k)
				end
			end
			return table.concat(out, ' ')
		end
		local always = 'sets standings rules setup board back'
		-- Open with self sign-up, not in it.
		local open = {state = 'open', options = {signup = 'open'}, checkin = {open = false}}
		check(items(open, {signup = {open = true, mode = 'open'}, checkin = {open = false}}) == 'signup ' .. always, 'open: ' .. items(open, {}))
		-- Sign-up closed: no SIGN UP.
		local closed = {state = 'open', options = {signup = 'closed'}, checkin = {open = false}}
		check(items(closed, {}) == always, 'closed: ' .. items(closed, {}))
		-- Requested: LEAVE takes the request back.
		check(items(open, {you = {requested = true}}) == 'leave ' .. always, 'requested: ' .. items(open, {you = {requested = true}}))
		-- Signed up by themselves, check-in open: LEAVE and CHECK IN.
		local ci = {state = 'open', options = {signup = 'open'}, checkin = {open = true}, you = 'e1'}
		local floor = {you = {entrant = 'e1', self = true, checked_in = false}, checkin = {open = true}}
		check(items(ci, floor) == 'leave checkin ' .. always, 'check-in: ' .. items(ci, floor))
		-- Checked in, put in by the organiser: neither.
		floor = {you = {entrant = 'e1', self = false, checked_in = true}, checkin = {open = true}}
		check(items(ci, floor) == always, 'checked in: ' .. items(ci, floor))
		-- Running, organiser: ORGANISER, no sign-up items.
		local running = {state = 'running', options = {signup = 'open'}, organiser = true, checkin = {open = true}}
		check(items(running, {}) == 'sets standings rules setup board organiser back', 'running: ' .. items(running, {}))
		-- Finished: no USE AS SETUP.
		local done = {state = 'finished', options = {signup = 'open'}}
		check(items(done, {}) == 'sets standings rules board back', 'finished: ' .. items(done, {}))
		-- The status line.
		check(T.eventStatus(open, {}) == 'notentered', 'not entered')
		-- Not entered, and nobody can sign up: watching.
		check(T.eventStatus({state = 'open', options = {signup = 'closed'}}, {}) == 'watching', 'closed sign-up')
		check(T.eventStatus({state = 'running', options = {signup = 'open'}}, {}) == 'watching', 'running, not entered')
		check(T.eventStatus(open, {you = {requested = true}}) == 'requested', 'requested status')
		local key, arg = T.eventStatus(running, {you = {entrant = 'e1'}, call = {setup = {number = 3, name = ''}}})
		check(key == 'called' and arg == 'SETUP 3', 'called: ' .. tostring(key) .. ' ' .. tostring(arg))
		key, arg = T.eventStatus({state = 'finished', standings = {{name = 'ANNA'}}}, {})
		check(key == 'finished' and arg == 'ANNA', 'finished status')
		-- The next set panel.
		local n = T.nextSetLines({you = {entrant = 'e1'}, next = {set = 'W2-1', round = {key = 'winners', n = 2}, status = 'ready', ahead = 2, opponent = {name = 'BEN'}}})
		check(n.set == 'W2-1' and n.round == 'WINNERS ROUND 2' and n.opponent == 'BEN' and n.line == '2 SETS AHEAD', 'next: ' .. tostring(n.line))
		n = T.nextSetLines({you = {entrant = 'e1'}, call = {set = 'W2-1', round = {key = 'winners', n = 2}, setup = {number = 4, name = 'TV'}, opponent = {name = 'BEN'}}})
		check(n.line == 'ON TV', 'called line: ' .. tostring(n.line))
		n = T.nextSetLines({you = {entrant = 'e1', eliminated = true, place = 5}})
		check(n.line == 'OUT, PLACE 5', 'eliminated line')
	`)
}

// Round names come from tournament.round.text.<key>, with the number.
func TestTournamentRoundText(t *testing.T) {
	runTournamentLua(t, `
		check(T.roundText({key = 'winners', n = 2}) == 'WINNERS ROUND 2', T.roundText({key = 'winners', n = 2}))
		check(T.roundText({key = 'grand_final', n = 1}) == 'GRAND FINAL', 'grand final')
		check(T.roundText({key = 'pool', n = 3}) == 'POOL 3', 'pool')
		-- A key the screenpack does not name shows as itself; nothing, as nothing.
		check(T.roundText({key = 'mystery', n = 1}) == 'mystery', 'unknown key')
		check(T.roundText(nil) == '', 'nil round')
		-- The character select title names the round; a set without one, by its id.
		motif.lobby_info.tournament.call = {selecttitle = {text = '%s  %d-%d'}, selectset = {text = 'SET %s'}}
		check(T.f_selectTitle({set = 'W1-1', round = {key = 'winners', n = 1}, wins = {1, 0}}) == 'WINNERS ROUND 1  1-0', 'title with a round')
		check(T.f_selectTitle({set = 'GF-1', round = {key = 'grand_final', n = 1}, wins = {0, 2}}) == 'GRAND FINAL  0-2', 'grand final title')
		check(T.f_selectTitle({set = 'W1-1', wins = {0, 0}}) == 'SET W1-1  0-0', 'title without a round')
		-- The sets screen reads round_info (the view's field).
		local rows = T.setRows({sets = {{id = 'W1-1', a = 'e1', b = 'e2', status = 'ready', round_info = {key = 'winners', n = 1}}},
			entrants = {{id = 'e1', name = 'ANNA'}, {id = 'e2', name = 'BEN'}}}, 'all', {on_setups = {{set = 'W1-1', number = 2, name = '', state = 'called'}}})
		check(#rows == 1 and rows[1].round == 'WINNERS ROUND 1' and rows[1].p1 == 'ANNA' and rows[1].state == 'ON SETUP 2', 'set row: ' .. tostring(rows[1] and rows[1].state))
		rows = T.setRows({sets = {{id = 'W1-1', a = 'e1', b = 'e2', status = 'done', winner = 'e1', scores = {2, 1}, round_info = {key = 'winners', n = 1}}},
			entrants = {{id = 'e1', name = 'ANNA'}, {id = 'e2', name = 'BEN'}}}, 'ready', nil)
		check(#rows == 0, 'ready filter kept a done set')
	`)
}

// A report's answer: any success is done; codes 3, 5, 7 and 9 are refused
// (dropped); anything else is sent again.
func TestTournamentClassify(t *testing.T) {
	runTournamentLua(t, `
		check(T.classify({result = 'recorded'}, 0) == 'done', 'recorded')
		check(T.classify({result = 'superseded'}, 0) == 'done', 'superseded')
		check(T.classify({result = 'waiting'}, 0) == 'done', 'waiting')
		for _, c in ipairs({3, 5, 7, 9}) do
			check(T.classify(nil, c) == 'refused', 'code ' .. c)
		end
		for _, c in ipairs({0, -1, 2, 8, 10, 13, 14}) do
			check(T.classify(nil, c) == 'retry', 'code ' .. c)
		end
	`)
}

// Bo3 can end 2-0, 2-1, 0-2 or 1-2; no fixed best-of has no choices.
func TestTournamentScoreChoices(t *testing.T) {
	runTournamentLua(t, `
		local function text(list)
			local out = {}
			for _, s in ipairs(list) do
				table.insert(out, s[1] .. '-' .. s[2])
			end
			return table.concat(out, ' ')
		end
		check(text(T.scoreChoices(3)) == '2-0 2-1 0-2 1-2', text(T.scoreChoices(3)))
		check(text(T.scoreChoices(1)) == '1-0 0-1', text(T.scoreChoices(1)))
		check(text(T.scoreChoices(5)) == '3-0 3-1 3-2 0-3 1-3 2-3', text(T.scoreChoices(5)))
		check(#T.scoreChoices(nil) == 0, 'nil best-of')
	`)
}

// Pending reports survive a restart (the file) and go only to the server
// they were made on, one at a time; a retry waits, a refusal drops.
func TestTournamentPendingRoundTrip(t *testing.T) {
	runTournamentLua(t, `
		selected = 's1'
		T.f_queueReport({id = 't1', set = 'W1-1', gen = 2, winner = 'a', scores = {2, 1}})
		selected = 's2'
		T.f_queueReport({id = 't9', set = 'W1-2', gen = 1, winner = 'b', scores = {0, 2}, disputed = true})
		-- A restart: the queue comes back from the file.
		T.pending = nil
		local p = T.f_loadPending()
		check(#p == 2 and p[1].server == 's1' and p[2].server == 's2' and p[2].disputed == true, 'reloaded')
		-- On s1 only s1's report is sent.
		selected = 's1'
		T.f_flushReports(1000)
		check(#rpcs == 1 and rpcs[1].id == 'ikemen_tournament_claim' and rpcs[1].payload.id == 't1', 'sent s1 report')
		check(rpcs[1].payload.gen == 2 and rpcs[1].payload.winner == 'a' and rpcs[1].payload.scores[2] == 1 and rpcs[1].payload.disputed == nil, 'payload')
		-- One at a time: nothing more until it is answered.
		T.f_flushReports(1001)
		check(#rpcs == 1, 'second send before the answer')
		-- A failure with no code: sent again after 5 s.
		reply(1, nil, 'timeout', 0)
		T.f_flushReports(1002)
		check(#T.pending == 2 and T.pending[1].sends == 1 and T.pending[1].next_at == 1007, 'retry wait: ' .. tostring(T.pending[1].next_at))
		check(#rpcs == 1, 'sent again at once')
		T.f_flushReports(1007)
		check(#rpcs == 2 and rpcs[2].payload.id == 't1', 'not sent again after 5 s')
		reply(2, {result = 'recorded'})
		T.f_flushReports(1008)
		check(#T.pending == 1 and T.pending[1].id == 't9', 'done report kept')
		check(T.f_reportAnswer({id = 't1', set = 'W1-1', gen = 2}).kind == 'done', 'answer kept')
		check(#files[T.pendingPath] == 1, 'file not saved')
		-- s2's report on s2: refused (code 9) and dropped.
		selected = 's2'
		T.f_flushReports(1009)
		check(#rpcs == 3 and rpcs[3].payload.disputed == true, 'disputed report')
		reply(3, nil, 'not running', 9)
		T.f_flushReports(1010)
		check(#T.pending == 0 and T.f_reportAnswer({id = 't9', set = 'W1-2', gen = 1}).kind == 'refused', 'refused report kept')
		-- Dropped after 24 hours.
		T.f_queueReport({id = 't1', set = 'W2-1', gen = 1, winner = 'a', scores = {2, 0}})
		T.pending[1].at = 1000
		T.f_flushReports(1000 + T.dropSeconds + 1)
		check(#T.pending == 0, 'old report kept')
	`)
}

// A claim whose answer never comes (the connection was replaced while it
// was on its way) is sent again after T.requestFrames, and at once after a
// reconnection; its late answer is dropped. Reloading the queue keeps the
// claim on its way (it is not sent twice).
func TestTournamentReportFlightDeadline(t *testing.T) {
	runTournamentLua(t, `
		T.f_queueReport({id = 't1', set = 'W1-1', gen = 2, winner = 'a', scores = {2, 1}})
		T.f_flushReports(1000)
		check(#rpcs == 1, 'not sent')
		T.f_queueReport({id = 't1', set = 'W1-2', gen = 1, winner = 'b', scores = {0, 2}})
		local wait = T.requestFrames / 60
		T.f_flushReports(1000 + wait)
		check(#rpcs == 1, 'sent again before the deadline')
		-- Past the deadline: a retry, and the next report goes out.
		T.f_flushReports(1001 + wait)
		check(T.pending[1].sends == 1 and T.pending[1].next_at == 1001 + wait + T.retrySeconds[1], 'lost claim not counted as a retry')
		check(#rpcs == 2 and rpcs[2].payload.set == 'W1-2', 'next report not sent')
		-- The first claim's late answer is dropped.
		reply(1, {result = 'recorded'})
		reply(2, {result = 'recorded'})
		T.f_flushReports(1002 + wait)
		check(#T.pending == 1 and T.pending[1].set == 'W1-1' and #rpcs == 2, 'late answer taken')
		T.f_flushReports(1001 + wait + T.retrySeconds[1])
		check(#rpcs == 3 and rpcs[3].payload.set == 'W1-1', 'lost claim not sent again')
		-- A reconnection: the claim on its way is sent again at once.
		T.f_reportsReconnected()
		T.f_flushReports(1002 + wait + T.retrySeconds[1])
		check(#rpcs == 4 and rpcs[4].payload.set == 'W1-1' and T.pending[1].sends == 1, 'not sent again after a reconnection')
		reply(3, {result = 'recorded'})
		T.f_flushReports(1003 + wait + T.retrySeconds[1])
		check(#T.pending == 1, 'answer of the replaced client taken')
		-- A reload (T.f_run) while it is on its way: not sent twice, and
		-- the answer still lands.
		T.f_loadPending()
		T.f_flushReports(1004 + wait + T.retrySeconds[1])
		check(#rpcs == 4, 'sent twice after a reload')
		reply(4, {result = 'recorded'})
		T.f_flushReports(1005 + wait + T.retrySeconds[1])
		check(#T.pending == 0, 'answer lost after a reload')
	`)
}

// A blocking call answers answer, err and code; a newer request of the same
// key drops the older one's late answer; a poller keeps its data when the
// server says unchanged.
func TestTournamentRequests(t *testing.T) {
	runTournamentLua(t, `
		T.request('k', 'get', {id = 't1'})
		T.request('k', 'get', {id = 't2'})
		reply(1, {id = 't1'})
		check(T.response('k') == nil, 'late answer taken')
		reply(2, {id = 't2'})
		local a, err, code, came = T.response('k')
		check(came and a.id == 't2' and code == 0, 'answer')
		T.request('k', 'get', {id = 't3'})
		reply(3, nil, 'Tournament not found', 5)
		a, err, code, came = T.response('k')
		check(came and a == nil and code == 5 and err == 'Tournament not found', 'error answer')
		-- A poller.
		local p = T.newPoller('floor', {id = 't1', as = 'board'}, 5, 't1')
		T.pollTick(p, 0)
		check(#rpcs == 4 and rpcs[4].payload.as == 'board' and rpcs[4].payload.since == nil, 'first poll')
		reply(4, {on_setups = {}, since = 'v1'})
		check(T.pollTick(p, 1) == true and p.since == 'v1', 'first data')
		T.pollTick(p, 5)
		check(rpcs[5].payload.since == 'v1', 'since not sent')
		reply(5, {unchanged = true, since = 'v1'})
		check(T.pollTick(p, 6) == false and p.data.on_setups ~= nil, 'unchanged lost the data')
		-- A nudge polls at once.
		handlers.notification('notification', {payload = {subject = 'ikemen_tournament_called', content = {id = 't1', set = 'W1-1'}}})
		T.pollTick(p, 7)
		check(#rpcs == 6 and rpcs[6].payload.since == 'v1', 'nudge did not poll: ' .. #rpcs)
		-- Other subjects are not nudges.
		handlers.notification('notification', {payload = {subject = 'ikemen_ranked_settled', content = {id = 't1'}}})
		check(T.nudge['t1'] == nil, 'ranked notification nudged')
	`)
}

// The title item does nothing on an engine without nakama.rpc.
func TestTournamentMenuNeedsRPC(t *testing.T) {
	runTournamentLua(t, `
		check(type(T.f_menu(nil, nil)) == 'function', 'menu with nakama.rpc')
		local rpc = nakama.rpc
		nakama.rpc = nil
		check(T.f_menu(nil, nil) == nil, 'menu without nakama.rpc')
		nakama.rpc = rpc
		local n = nakama
		nakama = nil
		check(T.f_menu(nil, nil) == nil, 'menu without nakama')
		nakama = n
		-- T.call without an engine call answers at once.
		nakama.rpc = nil
		local a, err, code = T.call('get', {id = 't1'})
		check(a == nil and code == -1 and err ~= nil, 'call without nakama.rpc')
	`)
}

// Scrolling the list asks for a tournament's details only once the row
// stays highlighted (T.detailDelayFrames), and once per tournament, so
// that a fast scroll does not use up the server's read limit.
func TestTournamentListDetailWaits(t *testing.T) {
	runTournamentLua(t, `
		local tr = motif.lobby_info.tournament
		tr.list = auto()
		tr.list.visibleitems = 6
		tr.list.pos = {0, 0}
		tr.list.spacing = {0, 10}
		tr.detail = auto()
		tr.detail.pos = {0, 0}
		tr.title, tr.count, tr.filter, tr.panel = auto(), auto(), auto(), auto()
		for _, el in ipairs({tr.list.row, tr.list.active}) do
			el.offset = {0, 0}
			rawset(el, 'box', {visible = false, coords = {0, 0, 0, 0}})
		end
		rawset(tr.detail, 'box', {visible = false, coords = {0, 0, 0, 0}})
		online.f_ensureConnected = function() return true end
		autoReply = function(id, p)
			if id == 'ikemen_tournament_list' then
				return {tournaments = {{id = 't1', updated = 4}, {id = 't2', updated = 3}, {id = 't3', updated = 2}, {id = 't4', updated = 1}}}
			elseif id == 'ikemen_tournament_get' then
				return {id = p.id, rules = {}, options = {}}
			end
			return {}
		end
		-- Down past NEW TOURNAMENT, t1 and t2 to t3 (one press every 6
		-- frames), wait, up to t2, wait, down to t3 again, then leave.
		frameNo = 0
		onFrame = {
			[13] = function() inputs['-1:D'] = true end,
			[19] = function() inputs['-1:D'] = true end,
			[25] = function() inputs['-1:D'] = true end,
			[100] = function() inputs['-1:U'] = true end,
			[160] = function() inputs['-1:D'] = true end,
			[220] = function() inputs['-1:m'] = true end,
		}
		T.f_list()
		local gets = {}
		for _, r in ipairs(rpcs) do
			if r.id == 'ikemen_tournament_get' then
				table.insert(gets, r.payload.id)
			end
		end
		check(table.concat(gets, ' ') == 't3 t2', 'gets: ' .. table.concat(gets, ' '))
	`)
}

// tournamentTimeTexts sets tournament.time.text and the list's state
// texts as defaultMotif.ini has them, and stubs nakama.localOffset with
// offset (a number, or a function of the epoch).
const tournamentTimeTexts = `
local tr = motif.lobby_info.tournament
tr.time = {text = {date = '{wd} {d} {mon} {hh}:{mi}', short = '{d} {mon}', day = '{wd} {d} {mon}', days = 'IN %dD %dH',
	hours = 'IN %dH %02dM', minutes = 'IN %d MIN', due = 'STARTING', late = 'LATE',
	wday1 = 'SUN', wday2 = 'MON', wday3 = 'TUE', wday4 = 'WED', wday5 = 'THU', wday6 = 'FRI', wday7 = 'SAT',
	mon1 = 'JAN', mon2 = 'FEB', mon3 = 'MAR', mon4 = 'APR', mon5 = 'MAY', mon6 = 'JUN',
	mon7 = 'JUL', mon8 = 'AUG', mon9 = 'SEP', mon10 = 'OCT', mon11 = 'NOV', mon12 = 'DEC'}}
tr.list = {state = {text = {open = 'SIGN-UP', running = 'RUNNING', finished = 'FINISHED', checkin = 'CHECK-IN', you = 'YOU ARE IN'}}}
offset = 0
nakama.localOffset = function(e)
	if type(offset) == 'function' then
		return offset(e)
	end
	return offset
end
`

// Start times (phase 4): the time left by its boundaries, the local date
// and time at a stubbed zone offset with the weekday and month names, and
// T.epochOf back from a local date across a DST change.
func TestTournamentTimeHelpers(t *testing.T) {
	runTournamentLua(t, tournamentTimeTexts+`
		local cases = {{86401, 'IN 1D 0H'}, {86400, 'IN 24H 00M'}, {3601, 'IN 1H 00M'}, {3600, 'IN 60 MIN'}, {61, 'IN 2 MIN'},
			{60, 'IN 1 MIN'}, {1, 'IN 1 MIN'}, {0, 'STARTING'}, {-3599, 'STARTING'}, {-3600, 'LATE'}, {2 * 86400 + 5 * 3600 + 7, 'IN 2D 5H'},
			{3 * 3600 + 5 * 60, 'IN 3H 05M'}}
		for _, c in ipairs(cases) do
			check(T.timeLeft(c[1]) == c[2], c[1] .. ': ' .. T.timeLeft(c[1]))
		end
		-- 2025-12-05 23:46:40 UTC, a Friday.
		local e = 1764978400
		local function text(off)
			offset = off
			return T.timeText('{wd} {d} {mon} {hh}:{mi} {yyyy}', T.timeFields(e))
		end
		check(text(0) == 'FRI 5 DEC 23:46 2025', 'UTC: ' .. text(0))
		check(text(3600) == 'SAT 6 DEC 00:46 2025', '+1: ' .. text(3600))
		check(text(-18000) == 'FRI 5 DEC 18:46 2025', '-5: ' .. text(-18000))
		offset = 0
		local f = T.timeFields(0)
		check(f.year == 1970 and f.month == 1 and f.day == 1 and f.wday == 5 and f.hour == 0, 'epoch 0')
		f = T.timeFields(1835478900)
		check(f.year == 2028 and f.month == 2 and f.day == 29 and f.hour == 23 and f.min == 15 and f.wday == 3, 'leap day')
		check(T.epochOf(2028, 2, 29, 23, 15) == 1835478900, 'leap day back')
		check(T.epochOf(2028, 2, 30, 0, 0) == T.epochOf(2028, 3, 1, 0, 0), 'day past the month')
		-- New York: EST until 2026-03-08 07:00 UTC, EDT from then.
		offset = function(x)
			return x < 1772953200 and -18000 or -14400
		end
		check(T.epochOf(2026, 3, 8, 1, 30) == 1772951400, 'before the change: ' .. T.epochOf(2026, 3, 8, 1, 30))
		check(T.epochOf(2026, 3, 8, 3, 30) == 1772955000, 'after the change: ' .. T.epochOf(2026, 3, 8, 3, 30))
		for _, x in ipairs({{2026, 3, 7, 22, 0}, {2026, 3, 8, 1, 45}, {2026, 3, 8, 3, 0}, {2026, 3, 9, 12, 15}}) do
			local g = T.timeFields(T.epochOf(x[1], x[2], x[3], x[4], x[5]))
			check(g.year == x[1] and g.month == x[2] and g.day == x[3] and g.hour == x[4] and g.min == x[5],
				'round trip ' .. table.concat(x, '-'))
		end
		-- Without the binding (an older engine): UTC.
		nakama.localOffset = nil
		check(T.localOffset(e) == 0 and T.timeText('{hh}', T.timeFields(e)) == '23', 'no binding')
	`)
}

// The list (phase 4): running first, then scheduled events (the soonest
// first), events without a start time, then finished ones; a row's state
// line shows the time left within a day, the date further ahead, LATE an
// hour after the start time, and CHECK-IN and YOU ARE IN before either.
func TestTournamentListSchedule(t *testing.T) {
	runTournamentLua(t, tournamentTimeTexts+`
		local n = 1796552400
		T.clock = {now = n, at = now}
		local rows = T.listRows({tournaments = {
			{id = 'f1', state = 'finished', updated = 9},
			{id = 'u1', state = 'open', updated = 5},
			{id = 's1', state = 'open', starts_at = n + 7200, updated = 1},
			{id = 'u2', state = 'open', updated = 7},
			{id = 's2', state = 'open', starts_at = n + 600, updated = 2},
			{id = 'r1', state = 'running', updated = 3},
		}})
		local ids = {}
		for _, r in ipairs(rows) do
			table.insert(ids, r.id)
		end
		check(table.concat(ids, ' ') == 'r1 s2 s1 u2 u1 f1', 'order: ' .. table.concat(ids, ' '))
		local function st(r)
			return T.rowState(r)
		end
		check(st({state = 'open', starts_at = n + 3 * 3600 + 300}) == 'IN 3H 05M', 'time left: ' .. st({state = 'open', starts_at = n + 3 * 3600 + 300}))
		check(st({state = 'open', starts_at = n + 10 * 86400}) == '16 DEC', 'short date: ' .. st({state = 'open', starts_at = n + 10 * 86400}))
		check(st({state = 'open', starts_at = n - 4000}) == 'LATE', 'late')
		check(st({state = 'open', starts_at = n + 600, checkin = true}) == 'CHECK-IN', 'check-in first')
		check(st({state = 'open', starts_at = n + 600, you = 'entrant'}) == 'YOU ARE IN', 'you first')
		check(st({state = 'open'}) == 'SIGN-UP', 'no start time')
		check(st({state = 'running', starts_at = n - 600}) == 'RUNNING', 'running')
		-- The clock moves on with this game's time.
		now = now + 300
		check(st({state = 'open', starts_at = n + 900}) == 'IN 10 MIN', 'after 5 minutes: ' .. st({state = 'open', starts_at = n + 900}))
		-- Without the server's clock, starts_in counts.
		T.clock = nil
		check(st({state = 'open', starts_at = n, starts_in = 120}) == 'IN 2 MIN', 'starts_in')
		-- An answer with now sets the clock.
		autoReply = function() return {tournaments = {}, now = n} end
		T.call('list', {})
		check(T.clock ~= nil and T.clock.now == n and T.serverNow() == n, 'clock from an answer')
	`)
}

// The list's extra key cycles all, mine and upcoming (only on a server
// with start times), and the list remembers the server's features and
// default rules.
func TestTournamentListFilters(t *testing.T) {
	runTournamentLua(t, `
		check(T.nextFilter('all') == 'mine' and T.nextFilter('mine') == 'all', 'old server')
		T.features = {schedule = true}
		check(T.nextFilter('mine') == 'upcoming' and T.nextFilter('upcoming') == 'all', 'new server')
		local p = T.listPayload('upcoming')
		check(p.upcoming == true and p.mine == nil and p.state == 'all' and p.limit == 100, 'upcoming payload')
		p = T.listPayload('all')
		check(p.upcoming == nil and p.mine == nil, 'all payload')
		T.features = nil
		local tr = motif.lobby_info.tournament
		tr.list = auto()
		tr.list.visibleitems = 6
		tr.list.pos = {0, 0}
		tr.list.spacing = {0, 10}
		tr.detail = auto()
		tr.detail.pos = {0, 0}
		tr.title, tr.count, tr.filter, tr.panel = auto(), auto(), auto(), auto()
		for _, el in ipairs({tr.list.row, tr.list.active}) do
			el.offset = {0, 0}
			rawset(el, 'box', {visible = false, coords = {0, 0, 0, 0}})
		end
		rawset(tr.detail, 'box', {visible = false, coords = {0, 0, 0, 0}})
		online.f_ensureConnected = function() return true end
		autoReply = function(id, p)
			if id == 'ikemen_tournament_list' then
				return {tournaments = {}, features = {schedule = true, series = true, schedule_days = 90}, now = 1796552400,
					default_rules = {rounds = 3, time = 99}, default_best_of = 3}
			end
			return {}
		end
		frameNo = 0
		onFrame = {
			[13] = function() inputs['-1:s'] = true end,
			[30] = function() inputs['-1:s'] = true end,
			[47] = function() inputs['-1:s'] = true end,
			[64] = function() inputs['-1:m'] = true end,
		}
		T.f_list()
		local sent = {}
		for _, r in ipairs(rpcs) do
			if r.id == 'ikemen_tournament_list' then
				table.insert(sent, r.payload.upcoming and 'upcoming' or (r.payload.mine and 'mine' or 'all'))
			end
		end
		check(table.concat(sent, ' ') == 'all mine upcoming all', 'filters: ' .. table.concat(sent, ' '))
		check(T.features.series == true and T.defaults.best_of == 3 and T.defaults.rules.time == 99, 'features and defaults')
		-- An older server's answer clears them.
		T.noteList({tournaments = {}})
		check(T.features == nil and T.defaults == nil, 'old answer kept the features')
	`)
}

// START refused because the host runs another tournament shows
// message.tournamentrunning; other refusals keep the server's text.
func TestTournamentRunningMessage(t *testing.T) {
	runTournamentLua(t, `
		motif.lobby_info.message.tournamentrunning = 'FINISH YOUR RUNNING TOURNAMENT FIRST.'
		local denied = 'You already have a tournament running (FRIDAY). Finish it before you start another'
		check(T.serverError(denied, 9) == 'FINISH YOUR RUNNING TOURNAMENT FIRST.', 'mapped')
		check(T.serverError('Not enough entrants', 9) == 'Not enough entrants', 'other code 9')
		check(T.serverError(denied, 8) == denied, 'other code')
		autoReply = function() return nil, denied, 9 end
		local warned = nil
		main.f_warning = function(text) warned = text end
		T.f_orgAction('t1', 'start')
		check(warned == 'FINISH YOUR RUNNING TOURNAMENT FIRST.', 'start: ' .. tostring(warned))
		-- An admin who is not the host: the host's event, not "your".
		check(T.serverError(denied, 9, {host = true}) == 'FINISH YOUR RUNNING TOURNAMENT FIRST.', 'host')
		check(T.serverError(denied, 9, {host = false}) == denied, 'admin, no key: the server text')
		motif.lobby_info.message.tournamenthostrunning = 'THE HOST MUST FINISH %s FIRST.'
		check(T.serverError(denied, 9, {host = false}) == 'THE HOST MUST FINISH FRIDAY FIRST.', 'admin: '
			.. T.serverError(denied, 9, {host = false}))
		T.f_orgAction('t1', 'start', {host = false})
		check(warned == 'THE HOST MUST FINISH FRIDAY FIRST.', 'admin start: ' .. tostring(warned))
	`)
}

// Code 5 is message.tournamentoff only when it is Nakama's own (an RPC
// the server does not have); the server's NOT_FOUND refusals (No such
// series, a tournament gone, not in it) keep their text. Code 12 is
// always tournamentoff.
func TestTournamentNotFoundMessage(t *testing.T) {
	runTournamentLua(t, `
		motif.lobby_info.message.tournamentoff = 'TOURNAMENTS ARE OFF ON THIS SERVER.'
		local off = 'TOURNAMENTS ARE OFF ON THIS SERVER.'
		check(T.serverError('No such series', 5) == 'No such series', 'series: ' .. T.serverError('No such series', 5))
		check(T.serverError('No such tournament', 5) == 'No such tournament', 'tournament')
		check(T.serverError('You are not in this tournament', 5) == 'You are not in this tournament', 'not in it')
		check(T.serverError('RPC function not found', 5) == off, 'unregistered RPC')
		check(T.serverError(nil, 5) == off and T.serverError('error', 5) == off, 'bare code 5')
		check(T.serverError('No such series', 12) == off, 'code 12')
		check(T.seriesGone('No such series', 5) and not T.seriesGone('No such series', 9)
			and not T.seriesGone('No such tournament', 5), 'seriesGone')
	`)
}

// The event screen (phase 4): the status line says when an open event
// starts until check-in opens, and SERIES shows for a linked event (in a
// game that has the series screen).
func TestTournamentEventSchedule(t *testing.T) {
	runTournamentLua(t, tournamentTimeTexts+`
		local n = 1796552400
		T.clock = {now = n, at = now}
		local view = {state = 'open', options = {signup = 'closed'}, checkin = {open = false}, starts_at = n + 7200}
		local key, arg = T.eventStatus(view, {})
		check(key == 'scheduled' and arg == 'IN 2H 00M', 'watching: ' .. tostring(key) .. ' ' .. tostring(arg))
		view.you = 'e1'
		key, arg = T.eventStatus(view, {you = {entrant = 'e1'}})
		check(key == 'scheduled' and arg == 'IN 2H 00M', 'entrant: ' .. tostring(key))
		view.starts_at = n + 3 * 86400
		key, arg = T.eventStatus(view, {you = {entrant = 'e1'}})
		check(key == 'scheduled' and arg == 'WED 9 DEC 10:20', 'far ahead: ' .. tostring(arg))
		view.checkin = {open = true}
		check(T.eventStatus(view, {you = {entrant = 'e1'}}) == 'checkin', 'check-in open')
		key = T.eventStatus({state = 'open', options = {signup = 'open'}, checkin = {open = false}, starts_at = n + 7200}, {})
		check(key == 'notentered', 'sign-up still asked')
		check(T.eventStatus({state = 'open', options = {}, checkin = {open = false}}, {}) == 'watching', 'no start time')
		-- Past the start time, not started: STARTING, then LATE (not the
		-- start time in full, as the line above says).
		local past = {state = 'open', options = {signup = 'closed'}, checkin = {open = false}, starts_at = n - 600, you = 'e1'}
		key, arg = T.eventStatus(past, {you = {entrant = 'e1'}})
		check(key == 'due' and arg == 'STARTING', 'just past: ' .. tostring(key) .. ' ' .. tostring(arg))
		past.starts_at = n - 5400
		key, arg = T.eventStatus(past, {})
		check(key == 'due' and arg == 'LATE', 'late: ' .. tostring(key) .. ' ' .. tostring(arg))
		past.you = nil
		key, arg = T.eventStatus(past, {})
		check(key == 'due' and arg == 'LATE', 'watching, late: ' .. tostring(key))
		local linked = {state = 'open', options = {}, series = 's1', series_name = 'WINTER'}
		local f_series = T.f_series
		T.f_series = nil
		check(not T.eventItems(linked, {}).series, 'SERIES without the series screen')
		T.f_series = f_series
		check(T.eventItems(linked, {}).series and not T.eventItems({state = 'open', options = {}}, {}).series, 'SERIES')
		check(not T.eventItems({state = 'open', options = {}, series = 's1'}, {}).series, 'SERIES of a deleted series')
	`)
}

// tournamentListScreenStubs lets a test drive T.f_listScreen: D moves
// down a row.
const tournamentListScreenStubs = `
motif.lobby_info.settings = {menu = {window = {visibleitems = 10}}, title = {}, info = {}}
main.f_menuSnap = function() end
main.f_menuCommonDraw = function() end
main.f_menuCommonCalc = function(t, item, y, mt, sec)
	if getInput(-1, {'D'}) and item < #t then
		return y + 1, mt, item + 1
	end
	return y, mt, item
end
-- presses(steps) presses steps[i] at frame 16 * i.
function presses(steps)
	frameNo = 0
	tick = function()
		local i = frameNo / 16
		if steps[i] ~= nil then
			inputs['-1:' .. steps[i]] = true
		end
	end
end
`

// The time picker starts on tomorrow at the next whole hour (the server's
// clock, the player's zone), SAVE gives that time, NO START TIME gives 0,
// cancel nil, and a start time already set comes back as it was.
func TestTournamentPickWhen(t *testing.T) {
	runTournamentLua(t, tournamentTimeTexts+tournamentListScreenStubs+`
		-- 2026-12-06 10:20 UTC.
		T.clock = {now = 1796552400, at = now}
		T.features = {schedule = true, schedule_days = 90}
		presses({'D', 'D', 'D', 'D', 'a'})
		local e = T.f_pickWhen('START TIME', 0)
		-- 2026-12-07 11:00 UTC.
		check(e == 1796641200, 'UTC default: ' .. tostring(e))
		-- New York: 05:20 local, so 06:00 tomorrow, which is 11:00 UTC too.
		offset = -18000
		presses({'D', 'D', 'D', 'D', 'a'})
		e = T.f_pickWhen('START TIME', 0)
		check(e == 1796641200, 'New York default: ' .. tostring(e))
		presses({'D', 'D', 'D', 'a'})
		check(T.f_pickWhen('START TIME', 1796641200) == 0, 'NO START TIME')
		presses({'m'})
		check(T.f_pickWhen('START TIME', 0) == nil, 'cancel')
		local set = 1796641200 + 3 * 86400 + 1800
		presses({'D', 'D', 'D', 'D', 'a'})
		check(T.f_pickWhen('START TIME', set) == set, 'a start time already set')
		-- HOUR: + once, SAVE, then SAVE: an hour later.
		offset = 0
		presses({'D', 'a', 'a', 'D', 'D', 'a', 'D', 'D', 'D', 'a'})
		e = T.f_pickWhen('START TIME', 0)
		tick = nil
		check(e == 1796641200 + 3600, 'hour + 1: ' .. tostring(e))
		-- The range the server takes: from now (10:20) up to the next
		-- quarter hour, to 90 days ahead down to one; a time it has
		-- already is kept as it is.
		local base = 1796552400
		check(T.clampWhen(base - 3600, base, 90, nil) == base + 600, 'earlier today: ' .. T.clampWhen(base - 3600, base, 90, nil))
		check(T.clampWhen(base + 90 * 86400 + 3600, base, 90, nil) == base + 90 * 86400 - 300, 'last day, later')
		check(T.clampWhen(base + 7200, base, 90, nil) == base + 7200, 'in range')
		check(T.clampWhen(base - 3600, base, 90, base - 3600) == base - 3600, 'kept')
		-- The picker: a start time past the last day comes back moved into
		-- the range when saved changed (its DAY is the last).
		presses({'D', 'D', 'D', 'D', 'a'})
		e = T.f_pickWhen('START TIME', base + 95 * 86400 + 3600)
		tick = nil
		check(e == base + 90 * 86400 - 300, 'saved past the last day: ' .. tostring(e))
		-- DAY and MINUTE open on the value the picker has, so confirming
		-- at once keeps it (they used to open on today and on 00).
		local set2 = 1796641200 + 3 * 86400 + 1800
		presses({'a', 'a', 'D', 'D', 'a', 'a', 'D', 'D', 'a'})
		e = T.f_pickWhen('START TIME', set2)
		tick = nil
		check(e == set2, 'DAY and MINUTE kept: ' .. tostring(e))
	`)
}

// tournamentSeriesTexts sets tournament.series as defaultMotif.ini has
// its texts, with the geometry the screens scroll by.
const tournamentSeriesTexts = `
local tr = motif.lobby_info.tournament
tr.series = auto()
tr.series.pos = {0, 48}
tr.series.spacing = {0, 18}
tr.series.visibleitems = 9
for _, el in ipairs({tr.series.row, tr.series.active, tr.series.self}) do
	el.offset = {0, 0}
end
tr.series.text = {new = 'NEW SERIES', organiser = 'ORGANISER', rename = 'RENAME', points = 'POINTS', best = 'COUNT BEST',
	add = 'ADD EVENT', remove = 'REMOVE EVENT', delete = 'DELETE SERIES', points_standard = 'STANDARD', points_flat = 'FLAT',
	points_winner = 'WINNER ONLY', points_custom = 'CUSTOM', best_all = 'ALL', place = '%d', result = '%s/%d', dropped = '(%s)'}
tr.series.eventstate = {text = {open = 'OPEN', running = 'RUNNING', finished = 'FINISHED'}}
tr.series.filter = {text = {standings = 'STANDINGS', events = 'EVENTS', all = 'SHOWING ALL', mine = 'SHOWING MINE'}}
tr.organiser.action = {text = {back = 'BACK'}}
tr.organiser.row = {text = {none = 'NOTHING HERE'}}
-- steps(list, every) presses list[i] at frame every * i (frames counted
-- from now).
function steps(list, every)
	frameNo = 0
	tick = function()
		local i = frameNo / every
		if list[i] ~= nil then
			inputs['-1:' .. list[i]] = true
		end
	end
end
-- sent(id) lists the payloads of the calls of ikemen_tournament_<id>.
function sent(id)
	local out = {}
	for _, r in ipairs(rpcs) do
		if r.id == 'ikemen_tournament_' .. id then
			table.insert(out, r.payload)
		end
	end
	return out
end
`

// Series (phase 4): the list's SERIES row, the POINTS presets, a series'
// rows (ORGANISER for its organisers, standings, events), the highlighted
// player's results and the organiser's rows.
func TestTournamentSeriesRows(t *testing.T) {
	runTournamentLua(t, tournamentTimeTexts+tournamentSeriesTexts+`
		check(table.concat(T.listHead(), ' ') == 'new', 'old server: ' .. table.concat(T.listHead(), ' '))
		T.features = {schedule = true, series = true}
		check(table.concat(T.listHead(), ' ') == 'new series', 'series: ' .. table.concat(T.listHead(), ' '))
		T.features = nil
		check(T.pointsPreset(nil) == 'standard' and T.pointsPreset({}) == 'standard', 'no table')
		for _, p in ipairs(T.seriesPointsOrder) do
			check(T.pointsPreset(T.seriesPoints[p]) == p, p)
		end
		check(T.pointsPreset({{place = 1, points = 100}, {place = 2, points = 70}}) == 'custom', 'custom')
		check(T.pointsPreset({{place = 1, points = 1}}) == 'custom', 'shorter')
		check(T.seriesPoints.standard[14].place == 97 and T.seriesPoints.standard[14].points == 1, 'standard down to 97th')
		local lr = T.seriesListRows({series = {{id = 's1', name = 'WINTER', events = 3, organiser = true}, {id = 's2', name = 'SUMMER'}, {name = 'no id'}}})
		check(#lr == 2 and lr[1].mine and lr[1].events == 3 and not lr[2].mine and lr[2].events == 0, 'series list rows')
		local n = 1796552400
		T.clock = {now = n, at = now}
		local data = {id = 's1', name = 'WINTER', organiser = true,
			events = {{id = 't1', name = 'CUP 1', state = 'finished', winner = 'ANNA'}, {id = 't2', name = 'CUP 2', state = 'running'},
				{id = 't3', name = 'CUP 3', state = 'open', starts_at = n + 7200}, {id = 't4', name = 'CUP 4', state = 'finished'}},
			standings = {
				{rank = 1, name = 'ANNA', tag = 'AA', points = 175, events = 2, you = true,
					results = {{event = 't1', p = 1, points = 100, counted = true}, {event = 't4', p = 2, points = 75, counted = true}}},
				{rank = 2, name = 'BEN', points = 60, events = 2,
					results = {{event = 't1', p = 3, points = 60, counted = true}, {event = 't4', p = 5, points = 40, counted = false}}},
			}}
		local rows = T.seriesRows(data, 'standings')
		check(#rows == 3 and rows[1].kind == 'organiser', 'organiser first')
		check(rows[2].kind == 'standing' and rows[2].rank == 1 and rows[2].name == 'ANNA' and rows[2].tag == 'AA' and rows[2].points == 175
			and rows[2].events == 2 and rows[2].mine, 'standing row')
		check(not rows[3].mine and rows[3].tag == '', 'other row')
		check(T.seriesInfo(rows[2]) == '1/100  2/75', 'info: ' .. T.seriesInfo(rows[2]))
		check(T.seriesInfo(rows[3]) == '3/60  (5/40)', 'dropped: ' .. T.seriesInfo(rows[3]))
		check(T.seriesInfo(rows[1]) == '' and T.seriesInfo(nil) == '', 'organiser info')
		-- A regular of 20 events: the newest that fit, after '...'.
		local many = {}
		for i = 1, 20 do
			table.insert(many, {event = 't' .. i, p = i % 9 + 1, points = 100 - i, counted = true})
		end
		local info = T.seriesInfo({kind = 'standing', results = many})
		check(#info * 4 <= T.seriesInfoWidth and info:sub(1, 5) == '...  ' and info:sub(-4) == '3/80', 'many: ' .. info)
		local shownN = select(2, info:gsub('/', ''))
		check(shownN >= 8 and shownN < 20, 'shown ' .. shownN)
		data.organiser = false
		rows = T.seriesRows(data, 'events')
		check(#rows == 4 and rows[1].kind == 'event', 'no organiser row')
		check(rows[1].when == 'ANNA' and rows[1].state == 'finished', 'winner')
		check(rows[2].when == '' and rows[2].state == 'running', 'running')
		check(rows[3].when == 'IN 2H 00M', 'start time: ' .. rows[3].when)
		check(rows[4].when == '', 'finished without one winner')
		check(T.seriesInfo(rows[3]) == 'SUN 6 DEC 12:20  IN 2H 00M', 'event info: ' .. T.seriesInfo(rows[3]))
		check(#T.seriesRows(nil, 'standings') == 0 and #T.seriesRows({}, 'events') == 0, 'empty')
		local function names(rs)
			local out = {}
			for _, r in ipairs(rs) do
				table.insert(out, r.name .. '=' .. r.value)
			end
			return table.concat(out, ' ')
		end
		local o = names(T.seriesOrganiserRows({name = 'WINTER', points_table = T.seriesPoints.flat, count_best = 0}))
		check(o == 'rename=WINTER points=FLAT best=ALL add= back=', 'organiser rows: ' .. o)
		o = names(T.seriesOrganiserRows({name = 'WINTER', points_table = {{place = 1, points = 3}}, count_best = 4,
			events = {{id = 't1'}}, can_delete = true}))
		check(o == 'rename=WINTER points=CUSTOM best=4 add= remove= delete= back=', 'creator rows: ' .. o)
	`)
}

// The list of series and a series, driven by key presses: the extra key
// shows the player's own series, confirm opens one, the extra key swaps
// standings and events, confirm on an event opens it, and back leaves.
// The tournament list opens the list of series from its SERIES row.
func TestTournamentSeriesScreens(t *testing.T) {
	runTournamentLua(t, tournamentTimeTexts+tournamentSeriesTexts+`
		online.f_ensureConnected = function() return true end
		local opened = {}
		T.f_event = function(id) table.insert(opened, id) end
		autoReply = function(id, p)
			if id == 'ikemen_tournament_series_list' then
				return {series = {{id = 's1', name = 'WINTER', events = 2, organiser = true}, {id = 's2', name = 'SUMMER', events = 0}},
					features = {schedule = true, series = true}, now = 1796552400}
			elseif id == 'ikemen_tournament_series_get' and p.since ~= nil then
				return {unchanged = true, since = p.since}
			elseif id == 'ikemen_tournament_series_get' then
				return {id = p.id, name = 'WINTER', organiser = false, since = 'v1',
					events = {{id = 't1', name = 'CUP 1', state = 'finished', winner = 'ANNA'}, {id = 't2', name = 'CUP 2', state = 'open'}},
					standings = {{rank = 1, name = 'ANNA', points = 100, events = 1, results = {{event = 't1', p = 1, points = 100, counted = true}}}}}
			end
			return {}
		end
		-- Rows: NEW SERIES, WINTER, SUMMER. Mine, down to WINTER, open it,
		-- events, down to CUP 2, open it, back, back.
		steps({'s', 'D', 'a', 's', 'D', 'a', 'm', 'm'}, 24)
		T.f_seriesList()
		tick = nil
		local lists = sent('series_list')
		check(#lists == 3 and not lists[1].mine and lists[2].mine and lists[3].mine and lists[1].limit == 100, 'series_list calls: ' .. #lists)
		-- The series, then a poll with since once the event screen closed.
		local gets = sent('series_get')
		check(#gets == 2 and gets[1].id == 's1' and gets[1].since == nil and gets[2].id == 's1' and gets[2].since == 'v1',
			'series_get calls: ' .. #gets)
		check(table.concat(opened, ' ') == 't2', 'events opened: ' .. table.concat(opened, ' '))
		check(#sent('series_save') == 0, 'nothing saved')

		-- The tournament list's SERIES row, under NEW TOURNAMENT once the
		-- list answer says the server has series.
		local tr = motif.lobby_info.tournament
		tr.list = auto()
		tr.list.visibleitems = 6
		tr.list.pos = {0, 0}
		tr.list.spacing = {0, 10}
		tr.detail = auto()
		tr.detail.pos = {0, 0}
		tr.title, tr.count, tr.filter, tr.panel = auto(), auto(), auto(), auto()
		for _, el in ipairs({tr.list.row, tr.list.active}) do
			el.offset = {0, 0}
			rawset(el, 'box', {visible = false, coords = {0, 0, 0, 0}})
		end
		rawset(tr.detail, 'box', {visible = false, coords = {0, 0, 0, 0}})
		autoReply = function(id)
			if id == 'ikemen_tournament_list' then
				return {tournaments = {{id = 't1', state = 'open'}}, features = {schedule = true, series = true}}
			end
			return {}
		end
		-- A table, not a local: gopher-lua closes the upvalues of every
		-- closure when an error is raised, even inside a pcall (T.f_list).
		local seriesOpened = {n = 0}
		T.f_seriesList = function() seriesOpened.n = seriesOpened.n + 1 end
		steps({'D', 'a', 'm'}, 24)
		T.f_list()
		tick = nil
		check(seriesOpened.n == 1, 'SERIES row: ' .. seriesOpened.n)
		check(#sent('get') == 0, 'the SERIES row asked for details')
	`)
}

// A series' ORGANISER menu: POINTS, COUNT BEST, RENAME, ADD EVENT (the
// player's events in no series, linked by the tournament's own update),
// REMOVE EVENT and DELETE SERIES (asked twice), with the payloads they
// send.
func TestTournamentSeriesOrganiser(t *testing.T) {
	runTournamentLua(t, tournamentTimeTexts+tournamentListScreenStubs+tournamentSeriesTexts+`
		online.f_ensureConnected = function() return true end
		local warned = nil
		main.f_warning = function(text) warned = text end
		lobby.f_input = function(key, value) return 'SPRING' end
		autoReply = function(id, p)
			if id == 'ikemen_tournament_series_save' then
				return {id = p.id, name = p.name, points_table = p.points_table, count_best = p.count_best, organiser = true,
					can_delete = true, events = {{id = 't1', name = 'CUP 1', state = 'finished'}}, since = 'v2'}
			elseif id == 'ikemen_tournament_series_delete' then
				return {deleted = p.id}
			elseif id == 'ikemen_tournament_series_get' then
				return {unchanged = true, since = p.since}
			elseif id == 'ikemen_tournament_list' then
				-- t0 the player only entered (an older server that ignores
				-- organiser answers it too): left out.
				return {tournaments = {{id = 't0', name = 'CUP 0', state = 'open', organiser = false, you = 'entrant'},
					{id = 't5', name = 'CUP 5', state = 'open', organiser = true, you = 'organiser'},
					{id = 't6', name = 'CUP 6', state = 'open', series = 's9', organiser = true}}}
			elseif id == 'ikemen_tournament_update' then
				return {id = p.id}
			end
			return {}
		end
		local function newSp()
			local sp = T.newPoller('series_get', {id = 's1'}, 10, nil)
			sp.data = {id = 's1', name = 'WINTER', organiser = true, can_delete = true, points_table = T.seriesPoints.standard,
				count_best = 0, events = {{id = 't1', name = 'CUP 1', state = 'finished'}}}
			sp.at = now + 600
			return sp
		end
		local function last(id)
			local s = sent(id)
			return s[#s]
		end
		-- Rows: RENAME, POINTS, COUNT BEST, ADD EVENT, REMOVE EVENT, DELETE
		-- SERIES, BACK.
		local sp = newSp()
		steps({'D', 'a', 'D', 'a', 'm'}, 24)
		check(T.f_seriesOrganiser(sp) == nil, 'points: closed')
		local p = last('series_save')
		check(p ~= nil and p.id == 's1' and p.name == 'WINTER' and p.count_best == 0 and p.points_table[1].points == 10
			and #p.points_table == 5 and p.admins == nil, 'points payload')
		check(sp.data.points_table[1].points == 10 and sp.since == 'v2', 'the answer is the data')
		check(T.seriesOrganiserRows(sp.data)[2].value == 'FLAT', 'POINTS shows FLAT')

		sp = newSp()
		steps({'D', 'D', 'a', 'D', 'D', 'a', 'm'}, 24)
		T.f_seriesOrganiser(sp)
		p = last('series_save')
		check(p.count_best == 3 and p.name == 'WINTER' and p.points_table[1].points == 100, 'count best payload: ' .. tostring(p.count_best))

		sp = newSp()
		steps({'a', 'm'}, 24)
		T.f_seriesOrganiser(sp)
		check(last('series_save').name == 'SPRING', 'rename')

		sp = newSp()
		steps({'D', 'D', 'D', 'a', 'a', 'm'}, 24)
		T.f_seriesOrganiser(sp)
		local l = last('list')
		check(l.organiser == true and l.mine == nil and l.state == 'all', 'add: the events the player organises')
		local u = last('update')
		check(u ~= nil and u.id == 't5' and u.series == 's1', 'add: linked by the tournament update')

		local saves = #sent('series_save')
		sp = newSp()
		steps({'D', 'D', 'D', 'D', 'a', 'a', 'm'}, 24)
		T.f_seriesOrganiser(sp)
		p = last('series_save')
		check(#sent('series_save') == saves + 1 and p.remove ~= nil and p.remove[1] == 't1' and #p.remove == 1, 'remove payload')

		-- DELETE SERIES: no at the first question keeps it.
		sp = newSp()
		steps({'D', 'D', 'D', 'D', 'D', 'a', 'a', 'm'}, 24)
		check(T.f_seriesOrganiser(sp) == nil and #sent('series_delete') == 0, 'delete: no')
		sp = newSp()
		steps({'D', 'D', 'D', 'D', 'D', 'a', 'D', 'a', 'D', 'a'}, 24)
		check(T.f_seriesOrganiser(sp) == 'deleted', 'delete: yes, yes')
		check(#sent('series_delete') == 1 and last('series_delete').id == 's1', 'delete payload')
		tick = nil
		check(warned == nil, 'warned: ' .. tostring(warned))
	`)
}

// A series deleted while it shows: opening it, a change in its ORGANISER
// menu, or its poll answers No such series (code 5), which shows as the
// server's text (not TOURNAMENTS ARE OFF), and the series screens close.
func TestTournamentSeriesGone(t *testing.T) {
	runTournamentLua(t, tournamentTimeTexts+tournamentListScreenStubs+tournamentSeriesTexts+`
		online.f_ensureConnected = function() return true end
		motif.lobby_info.message.tournamentoff = 'TOURNAMENTS ARE OFF ON THIS SERVER.'
		-- A table, not a local: gopher-lua closes upvalues when an error is
		-- raised, even inside a pcall (T.f_list).
		local W = {list = {}}
		main.f_warning = function(text) table.insert(W.list, text) end
		lobby.f_input = function(key, value) return 'SPRING' end
		T.f_event = function() end
		local gone = {get = false}
		autoReply = function(id, p)
			if id == 'ikemen_tournament_series_get' and (gone.get or p.since ~= nil) then
				return nil, 'No such series', 5
			elseif id == 'ikemen_tournament_series_get' then
				return {id = p.id, name = 'WINTER', organiser = false, since = 'v1',
					events = {{id = 't1', name = 'CUP 1', state = 'open'}}, standings = {}}
			elseif id == 'ikemen_tournament_series_save' then
				return nil, 'No such series', 5
			end
			return {}
		end
		-- Opening it.
		gone.get = true
		T.f_series('s1')
		check(#W.list == 1 and W.list[1] == 'No such series', 'open: ' .. tostring(W.list[1]))
		-- Its poll, after an event screen: events, open CUP 1; the poll
		-- answers No such series and the screen closes by itself (the
		-- back press at step 8 is never needed).
		gone.get = false
		W.list = {}
		steps({'s', 'a', nil, nil, nil, nil, nil, 'm'}, 24)
		T.f_series('s1')
		local at = frameNo
		tick = nil
		check(#W.list == 1 and W.list[1] == 'No such series', 'poll: ' .. table.concat(W.list, ' | '))
		check(at < 24 * 8, 'closed by itself at frame ' .. at)
		-- RENAME in the ORGANISER menu: the menu reports it gone.
		W.list = {}
		local sp = T.newPoller('series_get', {id = 's1'}, 10, nil)
		sp.data = {id = 's1', name = 'WINTER', organiser = true, points_table = T.seriesPoints.standard, count_best = 0}
		sp.at = now + 600
		steps({'a', nil, nil, nil, 'm'}, 24)
		check(T.f_seriesOrganiser(sp) == 'deleted', 'organiser menu')
		tick = nil
		check(#W.list == 1 and W.list[1] == 'No such series' and sp.gone, 'rename: ' .. table.concat(W.list, ' | '))
	`)
}
