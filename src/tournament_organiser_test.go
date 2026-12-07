package main

import "testing"

// The TO menu shows the items that apply to the tournament's state.
func TestTournamentOrganiserItems(t *testing.T) {
	runTournamentLua(t, `
		local order = {'attention', 'calls', 'setups', 'players', 'event', 'checkin', 'autocall', 'callnext', 'start', 'redraw', 'board', 'back'}
		local function items(view)
			local shown = T.organiserItems(view, {})
			local out = {}
			for _, k in ipairs(order) do
				if shown[k] then
					table.insert(out, k)
				end
			end
			return table.concat(out, ' ')
		end
		local open = items({state = 'open', options = {}})
		check(open == 'attention setups players event checkin autocall start board back', 'open: ' .. open)
		local running = items({state = 'running', options = {}})
		check(running == 'attention calls setups players event autocall callnext board back', 'running: ' .. running)
		local redraw = items({state = 'running', options = {redraw = true}})
		check(redraw == 'attention calls setups players event autocall callnext redraw board back', 'redraw: ' .. redraw)
		local finished = items({state = 'finished', options = {redraw = true}})
		check(finished == 'board back', 'finished: ' .. finished)
	`)
}

// Each organiser action sends its RPC with the right payload.
func TestTournamentOrganiserPayloads(t *testing.T) {
	runTournamentLua(t, `
		autoReply = function() return {} end
		local function last()
			return rpcs[#rpcs].id, rpcs[#rpcs].payload
		end
		T.f_orgAction('t1', 'report', {set = 'W1-1', winner = 'b', scores = {1, 2}})
		local id, p = last()
		check(id == 'ikemen_tournament_report' and p.id == 't1' and p.set == 'W1-1' and p.winner == 'b' and p.scores[1] == 1 and p.scores[2] == 2 and p.override == nil, 'report')
		T.f_orgAction('t1', 'report', {set = 'W1-1', winner = 'a', override = true})
		id, p = last()
		check(p.override == true and p.scores == nil, 'override')
		T.f_orgAction('t1', 'undo', {set = 'W1-1'})
		id, p = last()
		check(id == 'ikemen_tournament_report' and p.undo == true, 'undo')
		T.f_orgAction('t1', 'call', {set = 'W2-1', setup = 's3'})
		id, p = last()
		check(id == 'ikemen_tournament_call' and p.action == 'call' and p.set == 'W2-1' and p.setup == 's3', 'call')
		T.f_orgAction('t1', 'uncall', {set = 'W2-1'})
		id, p = last()
		check(p.action == 'uncall' and p.set == 'W2-1', 'uncall')
		T.f_orgAction('t1', 'noshow', {set = 'W2-1', absent = 'b'})
		id, p = last()
		check(p.action == 'no_show' and p.absent == 'b', 'no_show')
		T.f_orgAction('t1', 'run')
		id, p = last()
		check(id == 'ikemen_tournament_call' and p.action == 'run' and p.id == 't1', 'run')
		T.f_orgAction('t1', 'hold', {set = 'W2-2', on = false})
		id, p = last()
		check(p.action == 'hold' and p.on == false, 'unhold')
		T.f_orgAction('t1', 'restart', {set = 'W2-2'})
		id, p = last()
		check(p.action == 'restart_timer', 'restart')
		T.f_orgAction('t1', 'approve', {setup = 's2', number = 4})
		id, p = last()
		check(id == 'ikemen_tournament_setup' and p.action == 'approve' and p.setup == 's2' and p.number == 4, 'approve')
		T.f_orgAction('t1', 'setupedit', {setup = 's2', paused = true})
		id, p = last()
		check(p.action == 'edit' and p.paused == true and p.name == nil, 'setup edit')
		T.f_orgAction('t1', 'request', {user_id = 'u9', action = 'link', entrant = 'e4'})
		id, p = last()
		check(id == 'ikemen_tournament_update' and p.requests[1].user_id == 'u9' and p.requests[1].action == 'link' and p.requests[1].entrant == 'e4', 'requests')
		T.f_orgAction('t1', 'save', {rules = {rounds = 3}, format = 'double', options = {best_of = 3}})
		id, p = last()
		check(id == 'ikemen_tournament_update' and p.rules.rounds == 3 and p.format == 'double' and p.options.best_of == 3, 'rules')
		T.f_orgAction('t1', 'settings', {settings = {auto_call = true}})
		id, p = last()
		check(id == 'ikemen_tournament_call' and p.action == 'settings' and p.settings.auto_call == true, 'settings')
		T.f_orgAction('t1', 'dq', {entrant = 'e2'})
		id, p = last()
		check(id == 'ikemen_tournament_dq' and p.entrant == 'e2', 'dq')
		T.f_orgAction('t1', 'checkinwindow', {open = true})
		id, p = last()
		check(id == 'ikemen_tournament_update' and p.checkin == 'open', 'check-in window')
		T.f_orgAction(nil, 'create', {name = 'FRIDAY', format = 'single', options = {signup = 'open'}})
		id, p = last()
		check(id == 'ikemen_tournament_create' and p.name == 'FRIDAY' and p.options.signup == 'open' and p.id == nil, 'create')
		-- A refusal shows the server's message.
		autoReply = function() return nil, 'Only organisers can do that', 7 end
		local warned = nil
		main.f_warning = function(text) warned = text end
		local a, err, code = T.f_orgAction('t1', 'run')
		check(a == nil and code == 7 and warned == 'Only organisers can do that', 'refusal: ' .. tostring(warned))
	`)
}

// The event settings: rows for open and running tournaments, confirm
// cycles a value, and SAVE sends update {rules, format, options} and the
// venue settings.
func TestTournamentEventSettings(t *testing.T) {
	runTournamentLua(t, `
		local tr = motif.lobby_info.tournament
		tr.organiser.setting = {text = {}}
		tr.organiser.valuename.any = 'ANY'
		tr.organiser.valuename.off = 'OFF'
		tr.organiser.valuename.bestof = 'BEST OF %d'
		tr.organiser.valuename.minutes = '%d MIN'
		local s = {open = true, format = 'single', options = {signup = 'closed'}, rules = {}, settings = {setup_mode = 'approve'}}
		local function names(rows)
			local out = {}
			for _, r in ipairs(rows) do
				table.insert(out, r.name)
			end
			return table.concat(out, ' ')
		end
		check(names(T.eventSettingRows(s)) == 'format bestof topcut gfbestof signup autoconfirm autonoshow hideopponents rounds time life speed guardbreak dizzy redlife draws switchsides winnerkeeps noshow setupmode streamtakes play host save back', names(T.eventSettingRows(s)))
		T.cycleEventSetting(s, 'format')
		T.cycleEventSetting(s, 'format')
		check(s.format == 'pools' and names(T.eventSettingRows(s)):find('poolsbestof') ~= nil, 'pools best-of')
		T.cycleEventSetting(s, 'bestof')
		T.cycleEventSetting(s, 'bestof')
		check(s.options.best_of == 3, 'best of: ' .. tostring(s.options.best_of))
		T.cycleEventSetting(s, 'topcut')
		check(s.options.top_size == 4 and names(T.eventSettingRows(s)):find('topbestof') ~= nil, 'top cut')
		T.cycleEventSetting(s, 'rounds')
		check(s.rules.rounds == 1, 'rounds')
		T.cycleEventSetting(s, 'noshow')
		check(s.settings.noshow_seconds == 180, 'no-show timer')
		T.cycleEventSetting(s, 'setupmode')
		check(s.settings.setup_mode == 'open', 'setup mode')
		-- Running: only the rules and the venue.
		local r = {open = false, format = 'single', options = {}, rules = {}, settings = {}}
		check(names(T.eventSettingRows(r)) == 'rounds time life speed guardbreak dizzy redlife draws switchsides winnerkeeps noshow setupmode streamtakes play host save back', 'running rows')
		autoReply = function() return {} end
		check(T.f_saveEventSettings('t1', s) == true, 'save')
		local u, c = rpcs[#rpcs - 1], rpcs[#rpcs]
		check(u.id == 'ikemen_tournament_update' and u.payload.rules.rounds == 1 and u.payload.format == 'pools' and u.payload.options.top_size == 4, 'update payload')
		check(c.id == 'ikemen_tournament_call' and c.payload.action == 'settings' and c.payload.settings.noshow_seconds == 180 and c.payload.settings.setup_mode == 'open', 'settings payload')
		T.f_saveEventSettings('t1', r)
		u = rpcs[#rpcs - 1]
		check(u.payload.format == nil and u.payload.options == nil and u.payload.rules ~= nil, 'running save sent options')
	`)
}

// The calls, attention, setups and players rows.
func TestTournamentOrganiserRows(t *testing.T) {
	runTournamentLua(t, `
		local tr = motif.lobby_info.tournament
		tr.organiser.row = {text = {upnext = 'UP NEXT', onsetups = 'ON SETUPS', queue = '%s %s VS %s', call = '%s ON %s %s VS %s',
			held = 'HELD', marked = 'STREAM', disputed = 'DISPUTED %s %s VS %s', claimed = 'ONE CLAIM %s %s VS %s', late = 'LATE %s ON %s', request = 'SIGN-UP %s',
			setuprequest = 'NEW SETUP %s, CHECK %s', offline = '%s IS OFFLINE (SET %s)', none = 'NOTHING', setup = '%s CHECK %s',
			player = '%s', checkedin = 'HERE', linked = 'LINKED', dropped = 'OUT'}}
		tr.organiser.action = {text = {addplayer = 'ADD PLAYER', requests = 'REQUESTS (%d)'}}
		tr.organiser.valuename.minutes = '%d MIN'
		tr.organiser.valuename.online = 'ONLINE'
		tr.organiser.valuename.offline = 'OFFLINE'
		tr.organiser.valuename.pending = 'WAITING'
		local desk = {
			queue = {{set = 'W2-3', a = {name = 'GUS'}, b = {name = 'HAL'}, held = true}, {set = 'L1-2', a = {name = 'IDA'}, b = {name = 'JO'}, marked = true}},
			calls = {{set = 'W2-1', setup = {id = 's1', number = 1, name = ''}, a = {name = 'ANNA'}, b = {name = 'BEN'}, state = 'called', waited = 125}},
			attention = {
				{kind = 'disputed', set = 'W1-4', a = {name = 'CARL'}, b = {name = 'DORA'}},
				{kind = 'late', set = 'W2-1', setup = {id = 's1', number = 1, name = ''}, missing = {'b'}, waited = 400},
				{kind = 'request', user_id = 'u9', name = 'ZED'},
				{kind = 'setup', setup = {id = 's4', name = 'TV'}, check = '4821'},
				{kind = 'claimed', set = 'W1-2', a = {name = 'EVA'}, b = {name = 'FIN'}, claims = {b = {winner = 'b'}}},
			},
			setups = {{id = 's1', number = 1, name = '', state = 'ready', online = true, check = '1111', call = {set = 'W2-1'}},
				{id = 's2', number = 2, name = '', state = 'ready', online = false, check = '2222'},
				{id = 's4', number = 0, name = 'TV', state = 'pending', check = '4821'}},
		}
		local q = T.queueRows(desk)
		check(#q == 5 and q[1].kind == 'header' and q[2].text == 'W2-3 GUS VS HAL' and q[2].value == 'HELD' and q[3].value == 'STREAM', 'queue rows')
		check(q[4].kind == 'header' and q[5].kind == 'call' and q[5].text == 'W2-1 ON SETUP 1 ANNA VS BEN' and q[5].value == '2 MIN', 'call row: ' .. q[5].text)
		local free = T.freeSetups(desk)
		check(#free == 1 and free[1].id == 's2', 'free setups')
		local a = T.attentionRows(desk)
		check(#a == 5 and a[5].text == 'ONE CLAIM W1-2 EVA VS FIN', 'claimed row')
		check(a[1].text == 'DISPUTED W1-4 CARL VS DORA' and a[2].text == 'LATE W2-1 ON SETUP 1' and a[2].value == '6 MIN', 'attention rows')
		check(a[3].text == 'SIGN-UP ZED' and a[4].text == 'NEW SETUP TV, CHECK 4821', 'request rows')
		check(T.attentionRows({})[1].text == 'NOTHING', 'empty attention')
		local s = T.setupRows(desk)
		check(s[1].value == 'ONLINE' and s[2].value == 'OFFLINE' and s[3].value == 'WAITING' and s[3].text == 'TV CHECK 4821', 'setup rows')
		local p = T.playerRows({state = 'open', requests = {{}, {}}, entrants = {{id = 'e1', name = 'ANNA', checked_in = true, linked = true}, {id = 'e2', name = 'BEN', dropped = true}}})
		check(p[1].name == 'addplayer' and p[2].text == 'REQUESTS (2)' and p[3].value == 'HERE LINKED' and p[4].value == 'OUT', 'player rows')
		check(T.playerRows({state = 'running', entrants = {{id = 'e1', name = 'ANNA'}}})[1].name == 'e1', 'running players')
	`)
}

// The TO menu hides an item whose itemname is empty, and acts on its items
// (CALL THE NEXT SETS: call run).
func TestTournamentOrganiserMenu(t *testing.T) {
	runTournamentLua(t, `
		local tr = motif.lobby_info.tournament
		tr.organiser.title = {text = 'ORGANISER'}
		tr.organiser.info = {text = {}}
		tr.organiser.menu = {itemname = {attention = 'ATTENTION', calls = 'CALLS', setups = '', callnext = 'CALL THE NEXT SETS', back = 'BACK'},
			itemname_order = {'attention', 'calls', 'setups', 'callnext', 'back'}}
		tr.organiser.valuename.on = 'ON'
		motif.lobby_info.settings = {menu = {window = {visibleitems = 10}}, title = {}, info = {}}
		local shown = {}
		ui = lobby.ui
		local setMenuItems = ui.setMenuItems
		ui.setMenuItems = function(m, items)
			shown = {}
			for _, it in ipairs(items) do
				table.insert(shown, it.itemname)
			end
			return setMenuItems(m, items)
		end
		main.f_menuSnap = function() end
		main.f_menuCommonCalc = function(t, item, y, mt, sec) return y, mt, item end
		main.f_menuCommonDraw = function() end
		autoReply = function(id, p)
			if id == 'ikemen_tournament_get' then
				return {id = 't1', state = 'running', options = {}, entrants = {}, sets = {}, organiser = true, checkin = {}}
			elseif id == 'ikemen_tournament_floor' then
				return {settings = {}, attention = {}, setups = {}, queue = {}, calls = {}}
			end
			return {}
		end
		-- Down to CALL THE NEXT SETS (the third item: setups is hidden),
		-- confirm, then cancel.
		main.f_menuCommonCalc = function(t, item, y, mt, sec)
			if getInput(-1, {'D'}) and item < #t then
				return y + 1, mt, item + 1
			end
			return y, mt, item
		end
		frameNo = 0
		tick = function()
			if frameNo == 20 or frameNo == 22 then
				inputs['-1:D'] = true
			elseif frameNo == 24 then
				inputs['-1:a'] = true
			elseif frameNo == 60 then
				inputs['-1:m'] = true
			end
		end
		T.f_organiser('t1')
		tick = nil
		check(table.concat(shown, ' ') == 'attention calls callnext back', 'items: ' .. table.concat(shown, ' '))
		local run = false
		for _, r in ipairs(rpcs) do
			if r.id == 'ikemen_tournament_call' and r.payload.action == 'run' then
				run = true
			end
		end
		check(run, 'CALL THE NEXT SETS not sent')
	`)
}

// REPORT from the sets screen's organiser actions: the winner (B), then
// the score (the first of B's: 0-2), sent as report {winner = 'b', scores = {0, 2}}.
func TestTournamentReportFlow(t *testing.T) {
	runTournamentLua(t, `
		motif.lobby_info.settings = {menu = {window = {visibleitems = 10}}, title = {}, info = {}}
		motif.lobby_info.tournament.organiser.action = {text = {winner = 'WINNER: %s', score = '%d-%d', noscore = 'NO SCORE', report = 'REPORT'}}
		main.f_menuSnap = function() end
		main.f_menuCommonDraw = function() end
		main.f_menuCommonCalc = function(t, item, y, mt, sec)
			if getInput(-1, {'D'}) and item < #t then
				return y + 1, mt, item + 1
			end
			return y, mt, item
		end
		autoReply = function() return {result = 'recorded'} end
		-- REPORT, then down to B and confirm, then the first score.
		local steps = {'a', 'D', 'a', 'a'}
		frameNo = 0
		tick = function()
			local i = frameNo / 16
			if steps[i] ~= nil then
				inputs['-1:' .. steps[i]] = true
			end
		end
		local view = {sets = {{id = 'W1-1', a = 'e1', b = 'e2', status = 'ready', best_of = 3}},
			entrants = {{id = 'e1', name = 'ANNA'}, {id = 'e2', name = 'BEN'}}}
		local a = T.f_setActions('t1', view, view.sets[1])
		tick = nil
		local p = rpcs[#rpcs].payload
		check(rpcs[#rpcs].id == 'ikemen_tournament_report' and p.winner == 'b' and p.scores[1] == 0 and p.scores[2] == 2, 'report payload')
		check(a ~= nil and a.result == 'recorded', 'answer')
	`)
}

// The setup numbers offered: the free ones, at least 32 of them, past 32
// once those are taken (the server numbers setups up to 999), and the
// setup's own.
func TestTournamentSetupNumberRows(t *testing.T) {
	runTournamentLua(t, `
		local desk = {setups = {}}
		for n = 1, 40 do
			table.insert(desk.setups, {id = 's' .. n, state = 'ready', number = n})
		end
		table.insert(desk.setups, {id = 'p', state = 'pending', number = 0})
		local rows = T.numberRows(desk, nil)
		check(#rows >= 32 and rows[1].number == 41, 'free numbers: ' .. #rows .. ' from ' .. tostring(rows[1] and rows[1].number))
		local own = T.numberRows(desk, 7)
		check(own[1].number == 7, 'own number not offered')
		check(#T.numberRows({setups = {}}, nil) == 32, 'an empty venue offers 1 to 32')
		local full = {setups = {}}
		for n = 1, 999 do
			table.insert(full.setups, {id = 's' .. n, state = 'ready', number = n})
		end
		check(#T.numberRows(full, nil) == 0 and T.numberRows(full, 999)[1].number == 999, 'numbers past 999')
	`)
}

// Phase 4's TO items: SCHEDULE (open) and SERIES once the server says it
// has them, DELETE for whoever may delete the event.
func TestTournamentOrganiserScheduleItems(t *testing.T) {
	runTournamentLua(t, `
		local order = {'attention', 'calls', 'setups', 'players', 'event', 'schedule', 'series', 'checkin', 'autocall', 'callnext', 'start', 'redraw', 'board', 'site', 'delete', 'back'}
		local function items(view)
			local shown = T.organiserItems(view, {})
			local out = {}
			for _, k in ipairs(order) do
				if shown[k] then
					table.insert(out, k)
				end
			end
			return table.concat(out, ' ')
		end
		local features = {schedule = true, series = true, running = 1, schedule_days = 90}
		local open = items({state = 'open', options = {}, features = features, can_delete = true})
		check(open == 'attention setups players event schedule series checkin autocall start board delete back', 'open: ' .. open)
		local running = items({state = 'running', options = {}, features = features, can_delete = false})
		check(running == 'attention calls setups players event series autocall callnext board back', 'running: ' .. running)
		local finished = items({state = 'finished', options = {}, features = features, can_delete = true})
		check(finished == 'series board delete back', 'finished: ' .. finished)
		-- An older server: none of them.
		check(items({state = 'open', options = {}}) == 'attention setups players event checkin autocall start board back', 'old server')
	`)
}

// Phase 4's payloads: SCHEDULE, the series link and DELETE; a create
// sends starts_at, checkin_minutes, series and rules only when set, so
// that without them it is byte for byte the create of before.
func TestTournamentOrganiserSchedulePayloads(t *testing.T) {
	runTournamentLua(t, `
		autoReply = function() return {} end
		local function last()
			return rpcs[#rpcs].id, rpcs[#rpcs].payload
		end
		local function keys(p)
			local out = {}
			for k in pairs(p) do
				table.insert(out, k)
			end
			table.sort(out)
			return table.concat(out, ' ')
		end
		T.f_orgAction('t1', 'schedule', {starts_at = 1796641200, checkin_minutes = 30})
		local id, p = last()
		check(id == 'ikemen_tournament_update' and keys(p) == 'checkin_minutes id starts_at' and p.starts_at == 1796641200 and p.checkin_minutes == 30, 'schedule: ' .. keys(p))
		T.f_orgAction('t1', 'schedule', {starts_at = 0, checkin_minutes = 0})
		id, p = last()
		check(p.starts_at == 0 and p.checkin_minutes == 0, 'clear')
		T.f_orgAction('t1', 'link', {series = 's9'})
		id, p = last()
		check(id == 'ikemen_tournament_update' and keys(p) == 'id series' and p.series == 's9', 'link')
		T.f_orgAction('t1', 'link', {series = ''})
		id, p = last()
		check(p.series == '', 'leave')
		T.f_orgAction('t1', 'delete')
		id, p = last()
		check(id == 'ikemen_tournament_delete' and keys(p) == 'id' and p.id == 't1', 'delete')
		T.f_orgAction(nil, 'create', {name = 'FRIDAY', format = 'single', options = {signup = 'open'}})
		id, p = last()
		check(id == 'ikemen_tournament_create' and keys(p) == 'format name options', 'old create: ' .. keys(p))
		T.f_orgAction(nil, 'create', {name = 'FRIDAY', format = 'single', options = {signup = 'open'}, starts_at = 0, checkin_minutes = 30, series = ''})
		id, p = last()
		check(keys(p) == 'format name options', 'unset fields sent: ' .. keys(p))
		T.f_orgAction(nil, 'create', {name = 'FRIDAY', format = 'single', options = {signup = 'open'}, venue = {online_calls = 'all'},
			starts_at = 1796641200, checkin_minutes = 30, series = 's9', rules = {rounds = 2, time = 99}})
		id, p = last()
		check(keys(p) == 'checkin_minutes format name options rules series starts_at venue', 'new create: ' .. keys(p))
		check(p.starts_at == 1796641200 and p.checkin_minutes == 30 and p.series == 's9' and p.rules.rounds == 2, 'new create values')
	`)
}

// tournamentFormStubs lets a test drive the TO menu and NEW TOURNAMENT:
// D moves down a row, presses(steps) presses steps[i] at frame 16 * i,
// and shown(name) gives the rows of the last screen named name, with
// their values.
const tournamentFormStubs = `
motif.lobby_info.settings = {menu = {window = {visibleitems = 20}}, title = {}, info = {}}
main.f_menuSnap = function() end
main.f_menuCommonDraw = function() end
main.f_menuCommonCalc = function(t, item, y, mt, sec)
	if getInput(-1, {'D'}) and item < #t then
		return y + 1, mt, item + 1
	end
	return y, mt, item
end
function presses(steps)
	frameNo = 0
	tick = function()
		local i = frameNo / 16
		if steps[i] ~= nil then
			inputs['-1:' .. steps[i]] = true
		end
	end
end
screens = {}
local listScreen = T.f_listScreen
T.f_listScreen = function(o)
	local name = o.title or ''
	screens[name] = o
	return listScreen(o)
end
function shown(title)
	local out = {}
	for _, r in ipairs(screens[title].items()) do
		table.insert(out, r.name .. '=' .. tostring(r.value))
	end
	return table.concat(out, ' ')
end
`

// DELETE asks twice, then deletes the tournament, and the TO menu says
// so (the screens behind it go back to the list); a no sends nothing.
func TestTournamentOrganiserDelete(t *testing.T) {
	runTournamentLua(t, tournamentFormStubs+`
		local tr = motif.lobby_info.tournament
		tr.organiser.title = {text = 'ORGANISER'}
		tr.organiser.info = {text = {}}
		tr.organiser.menu = {itemname = {board = 'VENUE BOARD', delete = 'DELETE', back = 'BACK'}, itemname_order = {'board', 'delete', 'back'}}
		tr.ask.text = {delete = 'DELETE THIS TOURNAMENT?', deleteagain = 'IT CANNOT BE UNDONE. DELETE?'}
		autoReply = function(id, p)
			if id == 'ikemen_tournament_get' then
				return {id = 't1', state = 'finished', options = {}, entrants = {}, sets = {}, organiser = true, checkin = {}, can_delete = true}
			elseif id == 'ikemen_tournament_floor' then
				return {settings = {}, attention = {}, setups = {}, queue = {}, calls = {}}
			elseif id == 'ikemen_tournament_delete' then
				return {deleted = p.id}
			end
			return {}
		end
		local function deletes()
			local n = 0
			for _, r in ipairs(rpcs) do
				if r.id == 'ikemen_tournament_delete' then
					n = n + 1
				end
			end
			return n
		end
		-- Down to DELETE, confirm; yes (D then confirm) to the first
		-- question, no (confirm) to the second, then back.
		presses({'D', 'a', 'D', 'a', 'a', 'm'})
		check(T.f_organiser('t1') == nil and deletes() == 0, 'deleted after a no')
		presses({'D', 'a', 'D', 'a', 'D', 'a'})
		local r = T.f_organiser('t1')
		tick = nil
		check(r == 'deleted' and deletes() == 1 and rpcs[#rpcs].payload.id == 't1', 'not deleted: ' .. tostring(r))
	`)
}

// NEW TOURNAMENT on a phase 4 server: BEST OF, ROUNDS and TIME come
// filled in with the server's defaults (sent only when changed), START
// TIME, CHECK-IN and SERIES show, and the create carries the start time.
func TestTournamentCreateSchedule(t *testing.T) {
	runTournamentLua(t, tournamentTimeTexts+tournamentFormStubs+`
		local tr = motif.lobby_info.tournament
		tr.create = {text = {title = 'NEW TOURNAMENT', starts = 'START TIME', checkin = 'CHECK-IN', series = 'SERIES', none = 'NONE'}}
		tr.organiser.valuename = {number = 'SETUP %d', any = 'ANY', off = 'OFF', bestof = 'BEST OF %d', minutes = '%d MIN'}
		tr.organiser.setting = {text = {rounds = 'ROUNDS', time = 'TIME'}}
		tr.organiser.title = {text = 'ORGANISER'}
		tr.organiser.info = {text = {}}
		tr.organiser.menu = {itemname = {back = 'BACK'}, itemname_order = {'back'}}
		lobby.f_ruleText = function(key, v) return tostring(v) end
		T.clock = {now = 1796552400, at = now}
		T.features = {schedule = true, series = true, schedule_days = 90}
		T.defaults = {rules = {rounds = 3, time = 99}, best_of = 3}
		autoReply = function(id, p)
			if id == 'ikemen_tournament_create' then
				return {id = 't9'}
			elseif id == 'ikemen_tournament_get' then
				return {id = 't9', state = 'open', options = {}, entrants = {}, sets = {}, organiser = true, checkin = {}}
			elseif id == 'ikemen_tournament_floor' then
				return {settings = {}}
			end
			return {}
		end
		-- START TIME (the 8th row): SAVE on the picker's default; CHECK-IN
		-- (now the 9th) once: 15 MIN; down to CREATE (the 11th); then
		-- back out of the TO menu.
		local steps = {}
		local function add(...)
			for _, k in ipairs({...}) do
				table.insert(steps, k)
			end
		end
		add('D', 'D', 'D', 'D', 'D', 'D', 'D', 'a')
		add('D', 'D', 'D', 'D', 'a')
		add('D', 'a', 'D', 'D', 'a', 'm')
		presses(steps)
		local id = T.f_create()
		tick = nil
		check(id == 't9', 'created: ' .. tostring(id))
		local rows = shown('NEW TOURNAMENT')
		check(rows:find('bestof=BEST OF 3 rounds=3 time=99 ', 1, true) ~= nil, 'defaults: ' .. rows)
		check(rows:find('starts=MON 7 DEC 11:00 checkin=15 MIN series=NONE create=', 1, true) ~= nil, 'schedule rows: ' .. rows)
		local p
		for _, r in ipairs(rpcs) do
			if r.id == 'ikemen_tournament_create' then
				p = r.payload
			end
		end
		check(p ~= nil and p.starts_at == 1796641200 and p.checkin_minutes == 15 and p.series == nil, 'create payload')
		check(p.options.best_of == 3 and p.rules == nil, 'defaults sent: ' .. tostring(p.rules))
	`)
}

// The series picker: NONE (when asked for), the player's series, and NEW
// SERIES, which names one and makes it with series_save.
func TestTournamentPickSeries(t *testing.T) {
	runTournamentLua(t, tournamentFormStubs+`
		local tr = motif.lobby_info.tournament
		tr.create = {text = {none = 'NONE', newseries = 'NEW SERIES'}}
		tr.series = {count = {text = '%d EVENTS'}}
		autoReply = function(id, p)
			if id == 'ikemen_tournament_series_list' then
				return {series = {{id = 's1', name = 'WINTER', events = 3, organiser = true}, {id = 's3', name = 'NOT MINE', organiser = false}}}
			elseif id == 'ikemen_tournament_series_save' then
				return {id = 's2', name = p.name}
			end
			return {}
		end
		presses({'a'})
		check(T.f_pickSeries('SERIES', true) == false, 'NONE')
		check(shown('SERIES') == 'none= s:s1=3 EVENTS new=', 'rows: ' .. shown('SERIES'))
		check(rpcs[1].id == 'ikemen_tournament_series_list' and rpcs[1].payload.mine == true, 'list payload')
		presses({'a'})
		local x = T.f_pickSeries('SERIES', false)
		check(type(x) == 'table' and x.id == 's1' and x.name == 'WINTER', 'a series')
		lobby.f_input = function(key, default, limit)
			check(key == 'seriesname', 'text input ' .. key)
			return 'SPRING'
		end
		presses({'D', 'a'})
		x = T.f_pickSeries('SERIES', false)
		tick = nil
		check(type(x) == 'table' and x.id == 's2' and x.name == 'SPRING', 'new series')
		check(rpcs[#rpcs].id == 'ikemen_tournament_series_save' and rpcs[#rpcs].payload.name == 'SPRING', 'save payload')
	`)
}
