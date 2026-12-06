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
