package main

import "testing"

// tournamentPanelTexts gives the online and claim panels' texts (the
// default screenpack's) to the Lua stand-ins.
const tournamentPanelTexts = `
local tr = motif.lobby_info.tournament
local function line(text)
	return {offset = {0, 0}, text = text}
end
tr.online = {title = line('YOUR SET IS CALLED'), ready = line('PRESS CONFIRM WHEN READY'), here = line('READY'),
	waiting = line('WAITING FOR %s'), late = line('NO-SHOW IN %d MIN %02d'), joining = line('JOINING THE SET...'),
	failed = line('CANNOT CONNECT. PRESS CONFIRM TO TRY AGAIN'), setup = {text = 'ONLINE'}}
tr.claim = {theirs = line('OPPONENT CLAIMED A WIN %d-%d'), theirslost = line('OPPONENT CLAIMED A LOSS %d-%d'),
	counts = line('COUNTS IN %d SECONDS'), waiting = line('WAITING FOR YOUR OPPONENT'), recorded = line('RECORDED'),
	disputed = line('DISPUTED, THE ORGANISER DECIDES'), saved = line('SAVED, WILL SEND'), conflict = line('THE SERVER HAS ANOTHER RESULT')}
tr.hidden = {text = '???'}
tr.board = {games = {text = '%d-%d'}}
tr.event.next.round = line('SET %s  %s')
tr.event.next.opponent = line('VS %s')
-- An online call of set W1-1 for player a (ANNA) against BEN.
function onlineFloor(fields)
	local c = {online = true, set = 'W1-1', gen = 2, side = 'a', host = true, peer = 'them', state = 'called',
		round = {key = 'winners', n = 1}, best_of = 3, opponent = {name = 'BEN'}, here = {mine = false, theirs = false},
		waited = 65, noshow_seconds = 300, attempts = 0, rules = {}, sides = {}, test_ai = {}}
	for k, v in pairs(fields or {}) do
		c[k] = v
	end
	return {you = {entrant = 'e1', name = 'ANNA'}, call = c}
end
function lineKeys(p)
	local out = {}
	for _, l in ipairs(p.lines) do
		table.insert(out, l.group .. '.' .. l.key)
	end
	return table.concat(out, ' ')
end
`

// The online call panel's lines for each state of the call, and the claim
// panel's.
func TestTournamentOnlinePanelLines(t *testing.T) {
	runTournamentLua(t, tournamentPanelTexts+`
		check(T.onlinePanel({call = {set = 'W1-1', setup = {number = 1}}}, {}) == nil, 'a setup call has no online panel')
		local p = T.onlinePanel(onlineFloor(), {polled = 5})
		check(p.title == 'YOUR SET IS CALLED' and p.round == 'SET W1-1  WINNERS ROUND 1  BEST OF 3' and p.opponent == 'VS BEN', 'header: ' .. p.round)
		check(lineKeys(p) == 'online.ready online.late', 'not ready: ' .. lineKeys(p))
		check(p.lines[2].text == 'NO-SHOW IN 3 MIN 50', 'countdown: ' .. p.lines[2].text)
		p = T.onlinePanel(onlineFloor({here = {mine = true, theirs = false}}), {})
		check(lineKeys(p) == 'online.waiting online.late' and p.lines[1].text == 'WAITING FOR BEN', 'waiting: ' .. p.lines[1].text)
		p = T.onlinePanel(onlineFloor({here = {mine = true, theirs = true}}), {})
		check(lineKeys(p) == 'online.here', 'both ready: ' .. lineKeys(p))
		p = T.onlinePanel(onlineFloor({here = {mine = true, theirs = true}, session = 's1', state = 'playing'}), {})
		check(lineKeys(p) == 'online.joining', 'session: ' .. lineKeys(p))
		p = T.onlinePanel(onlineFloor(), {failed = true})
		check(lineKeys(p) == 'online.failed online.late', 'failed: ' .. lineKeys(p))
		-- After a failed session the server's timer started again: no
		-- countdown.
		p = T.onlinePanel(onlineFloor({attempts = 1}), {})
		check(lineKeys(p) == 'online.ready', 'countdown after a failed session')
		-- No timer, no countdown; late: 0 left.
		check(lineKeys(T.onlinePanel(onlineFloor({noshow_seconds = 0}), {})) == 'online.ready', 'no timer')
		p = T.onlinePanel(onlineFloor({waited = 400}), {})
		check(p.lines[2].text == 'NO-SHOW IN 0 MIN 00', 'late: ' .. p.lines[2].text)
		-- The opponent (b) claimed a win 2-1: their games first.
		local f = onlineFloor({state = 'playing', session = 's1', here = {mine = true, theirs = true}})
		f.claim = {theirs = {winner = 'b', scores = {1, 2}}, confirm_in = 120.4}
		p = T.onlinePanel(f, {})
		check(lineKeys(p) == 'claim.theirs claim.counts', 'claim: ' .. lineKeys(p))
		check(p.lines[1].text == 'OPPONENT CLAIMED A WIN 2-1' and p.lines[2].text == 'COUNTS IN 120 SECONDS', 'claim: ' .. p.lines[1].text)
		f.claim = {theirs = {winner = 'a', scores = {2, 0}}}
		p = T.onlinePanel(f, {})
		check(lineKeys(p) == 'claim.theirslost' and p.lines[1].text == 'OPPONENT CLAIMED A LOSS 0-2', 'loss: ' .. p.lines[1].text)
		f.claim = {theirs = {winner = 'b'}}
		check(T.onlinePanel(f, {}).lines[1].text == 'OPPONENT CLAIMED A WIN', 'no score: ' .. T.onlinePanel(f, {}).lines[1].text)
		-- This game claimed: waiting for the other.
		f.claim = {mine = {winner = 'a'}}
		check(lineKeys(T.onlinePanel(f, {})) == 'claim.waiting', 'mine')
		f.claim = nil
		check(lineKeys(T.onlinePanel(f, {played = true})) == 'claim.waiting', 'played, claim on its way')
		-- Player b sees a's claim in their own order.
		f = onlineFloor({side = 'b'})
		f.claim = {theirs = {winner = 'a', scores = {2, 1}}}
		check(T.onlinePanel(f, {}).lines[1].text == 'OPPONENT CLAIMED A WIN 2-1', 'b: ' .. T.onlinePanel(f, {}).lines[1].text)
	`)
}

// CONFIRM and REPORT A PROBLEM show only while the opponent's claim waits
// for this player; the status line, the hidden draw and online setups'
// labels.
func TestTournamentOnlineEventItems(t *testing.T) {
	runTournamentLua(t, tournamentPanelTexts+`
		local view = {state = 'running', options = {}}
		local f = onlineFloor()
		local shown = T.eventItems(view, f)
		check(not shown.confirmclaim and not shown.problem, 'claim items without a claim')
		f.claim = {theirs = {winner = 'b', scores = {1, 2}}}
		shown = T.eventItems(view, f)
		check(shown.confirmclaim and shown.problem, 'claim items not shown')
		f.claim = {theirs = {winner = 'b'}, mine = {winner = 'b'}}
		check(not T.eventItems(view, f).confirmclaim, 'claim items after this player claimed')
		-- A setup call's claims are the setup's.
		check(not T.eventItems(view, {call = {set = 'W1-1'}, claim = {theirs = {winner = 'a'}}}).problem, 'setup call')
		-- The status line.
		check(T.eventStatus(view, onlineFloor()) == 'online', 'online status')
		check(T.eventStatus(view, onlineFloor({state = 'playing'})) == 'playing', 'playing status')
		-- The next set's hidden opponent.
		local n = T.nextSetLines({you = {entrant = 'e1'}, next = {set = 'W2-1', round = {key = 'winners', n = 2}, status = 'pending', hidden = true}})
		check(n.opponent == '???' and n.line == '', 'hidden next: ' .. tostring(n.opponent) .. ' ' .. tostring(n.line))
		check(T.nextSetLines(onlineFloor()).line == '', 'online call line')
		local rows = T.setRows({sets = {{id = 'W2-1', status = 'pending', hidden = true, round_info = {key = 'winners', n = 2}}}, entrants = {}}, 'all', nil)
		check(rows[1].p1 == '???' and rows[1].p2 == '???', 'hidden set row')
		-- ONLINE in place of a setup.
		check(T.setupLabel({online = true}) == 'ONLINE' and T.setupLabel({number = 2, setup = {online = true}}) == 'ONLINE', 'online label')
		check(T.setupLabel({id = 's1', number = 2, name = '', online = true}) == 'SETUP 2', 'a setup that polls is not online play')
		local board = T.boardPages({on_setups = {}, up_next = {{set = 'W2-1', round = {key = 'winners', n = 2}, hidden = true}}, recent = {}}, {live = 6, next = 6, recent = 6, standings = 8})
		check(board[1].next[1].p1 == '???', 'hidden board row')
	`)
}

// CONFIRM claims the opponent's result as it is; REPORT A PROBLEM sends
// the set to the organiser (disputed), naming the other winner.
func TestTournamentOnlineClaimAnswers(t *testing.T) {
	runTournamentLua(t, tournamentPanelTexts+`
		local warned = {}
		main.f_warning = function(text) table.insert(warned, text) end
		autoReply = function(id, p)
			if p.disputed then
				return {result = 'disputed', set = p.set, gen = p.gen}
			end
			return {result = 'recorded', set = p.set, gen = p.gen}
		end
		local f = onlineFloor({state = 'playing', session = 's1'})
		f.claim = {theirs = {winner = 'b', scores = {1, 2}}}
		T.f_answerClaim('t1', f, false)
		local p = rpcs[#rpcs].payload
		check(rpcs[#rpcs].id == 'ikemen_tournament_claim' and p.id == 't1' and p.set == 'W1-1' and p.gen == 2, 'confirm claim')
		check(p.winner == 'b' and p.scores[1] == 1 and p.scores[2] == 2 and p.disputed == nil, 'confirm sent another result')
		check(warned[#warned] == 'RECORDED', 'answer: ' .. tostring(warned[#warned]))
		T.f_answerClaim('t1', f, true)
		p = rpcs[#rpcs].payload
		check(p.disputed == true and p.winner == 'a' and p.scores == nil, 'problem payload')
		check(warned[#warned] == 'DISPUTED, THE ORGANISER DECIDES', 'problem answer')
	`)
}

// tournamentEventStubs runs T.f_event against a fake server: floorAnswer
// is the player's floor, getAnswer the view, readyAnswer and claimAnswer
// (functions of the payload) the answers; T.f_rules, T.f_ask and
// T.f_playOnline are stand-ins that record their calls. keys sets the
// event menu's keys.
const tournamentEventStubs = `
local tr = motif.lobby_info.tournament
local function el(text)
	return {offset = {0, 0}, text = text}
end
tr.event.panel = {}
tr.event.name, tr.event.phase, tr.event.entrants = el('%s'), el('%s, %s'), el('%d')
tr.event.status.offset = {0, 0}
tr.event.next.pos = {0, 0}
tr.event.next.bg, tr.event.next.title, tr.event.next.setup = {}, el(''), el('')
tr.info = {text = {}}
function keys(done, cancel, extra)
	tr.menu.done.key, tr.menu.cancel.key, tr.menu.extra.key = done, cancel, extra
end
tr.menu.itemname = {confirmclaim = 'CONFIRM', problem = 'REPORT A PROBLEM', sets = 'SETS', back = 'BACK'}
tr.menu.itemname_order = {'confirmclaim', 'problem', 'sets', 'back'}
tr.menu.window = {visibleitems = 10}
main.f_menuSnap = function() end
main.f_menuCommonDraw = function() end
main.f_menuCommonCalc = function(t, item, y, mt) return y, mt, item end
main.f_warning = function(text) table.insert(warned, text) end
warned = {}
online.f_ensureConnected = function() return true end
online.f_reasonText = function(r) return r end
online.f_testAI = function() return testAI end
testAI = nil
getAnswer = {id = 't1', state = 'running', options = {}, entrants = {}, sets = {}}
readyAnswer = function(p) return {result = 'ok'} end
claimAnswer = function(p) return {result = 'recorded'} end
autoReply = function(id, p)
	if id == 'ikemen_tournament_get' then
		return getAnswer
	elseif id == 'ikemen_tournament_floor' then
		return floorAnswer
	elseif id == 'ikemen_tournament_ready' then
		return readyAnswer(p)
	elseif id == 'ikemen_tournament_claim' then
		return claimAnswer(p)
	end
	return {}
end
rulesOpened, asked, played = 0, {}, {}
T.f_rules = function() rulesOpened = rulesOpened + 1 end
T.f_ask = function(key) table.insert(asked, key) return 'yes' end
T.f_playOnline = function(id, c) table.insert(played, c.session) return 'played' end
function sent(rpc)
	local out = {}
	for _, r in ipairs(rpcs) do
		if r.id == 'ikemen_tournament_' .. rpc then
			table.insert(out, r.payload)
		end
	end
	return out
end
-- press[frame] = '<key>' presses key on any controller on that frame;
-- the screen ends on the frame given to leave (a cancel key press).
function run(press, leave)
	frameNo = 0
	tick = function()
		if press[frameNo] ~= nil then
			inputs['-1:' .. press[frameNo]] = true
		end
		if frameNo == leave then
			esc(true)
		end
	end
	T.f_event('t1')
	tick = nil
end
`

// HDBZ keys on the online call panel: Taunt (s) opens RULES and never says
// READY; Start (m) and the punches say READY; kicks leave.
func TestTournamentOnlineHDBZKeys(t *testing.T) {
	runTournamentLua(t, tournamentPanelTexts+tournamentEventStubs+`
		keys({'x', 'y', 'z', 'm'}, {'a', 'b', 'c'}, {'s'})
		floorAnswer = onlineFloor()
		run({[20] = 's', [40] = 'm'}, 400)
		check(rulesOpened == 1, 'taunt did not open RULES')
		local r = sent('ready')
		check(#r == 1 and r[1].here == true and r[1].set == 'W1-1' and r[1].gen == 2 and r[1].test_ai == nil, 'ready: ' .. #r)
		-- Ready: confirm takes it back.
		rpcs = {}
		floorAnswer = onlineFloor({here = {mine = true, theirs = false}})
		run({[20] = 'x'}, 100)
		r = sent('ready')
		check(#r == 1 and r[1].here == false, 'not ready again')
		-- A kick leaves the screen.
		rpcs = {}
		frameNo = 0
		tick = function()
			if frameNo == 20 then
				inputs['-1:b'] = true
			end
		end
		T.f_event('t1')
		tick = nil
		check(frameNo < 100 and #sent('ready') == 0, 'kick did not leave, or said ready')
		-- The claim panel: Taunt asks, then reports a problem; it never
		-- confirms.
		rpcs = {}
		floorAnswer = onlineFloor({state = 'playing', session = 'sess1', here = {mine = true, theirs = true}})
		floorAnswer.claim = {theirs = {winner = 'b', scores = {1, 2}}}
		run({[20] = 's'}, 100)
		local c = sent('claim')
		check(#c == 1 and c[1].disputed == true and asked[#asked] == 'sendset', 'taunt on the claim panel')
		check(#played == 0, 'joined the session while the claim waits')
		-- Start on CONFIRM (the first item) claims the same result.
		rpcs = {}
		run({[20] = 'm'}, 100)
		c = sent('claim')
		check(#c == 1 and c[1].disputed == nil and c[1].winner == 'b' and c[1].scores[2] == 2, 'confirm on the claim panel')
	`)
}

// With -netplay-ai the game says READY by itself, only when the
// tournament allows test AI, and stops when the server refuses the
// account; a session the server made is joined once.
func TestTournamentOnlineAutoReadyAndJoin(t *testing.T) {
	runTournamentLua(t, tournamentPanelTexts+tournamentEventStubs+`
		keys({'a'}, {'m'}, {'s'})
		testAI = 4
		testAIAsked = 0
		nakama.checkTestAI = function() testAIAsked = testAIAsked + 1 end
		floorAnswer = onlineFloor()
		-- Not allowed by the tournament: nothing.
		run({}, 300)
		check(#sent('ready') == 0, 'auto ready without the option')
		-- Allowed: READY with the level.
		getAnswer.options = {test_ai = true}
		rpcs = {}
		run({}, 100)
		local r = sent('ready')
		check(#r >= 1 and r[1].here == true and r[1].test_ai == 4, 'auto ready: ' .. #r)
		-- Auto READY also asks ikemen_test_ai, whose answer keeps the
		-- account ID for the refusal screen.
		check(testAIAsked == 1, 'test AI check: ' .. tostring(testAIAsked))
		handlers.test_ai('test_ai', {payload = {enabled = true, allowed = false, user_id = 'u-me'}})
		check(online.testAIUser == 'u-me', 'account ID: ' .. tostring(online.testAIUser))
		-- Refused (code 7): sent once, then never again.
		readyAnswer = function() return nil, 'not allowed', 7 end
		rpcs = {}
		warned = {}
		run({}, 800)
		check(#sent('ready') == 1, 'auto ready after a refusal: ' .. #sent('ready'))
		check(warned[1] == 'test_ai_denied', 'refusal not shown')
		-- Without -netplay-ai nothing is sent by itself.
		testAI = nil
		readyAnswer = function() return {result = 'ok'} end
		rpcs = {}
		run({}, 300)
		check(#sent('ready') == 0, 'auto ready without test AI')
		-- The session: joined once, though the floor keeps it.
		floorAnswer = onlineFloor({state = 'playing', session = 'sess1', here = {mine = true, theirs = true}})
		played = {}
		run({}, 800)
		check(#played == 1 and played[1] == 'sess1', 'joins: ' .. #played)
		-- Not ready (an old floor): not joined.
		floorAnswer = onlineFloor({state = 'playing', session = 'sess2', here = {mine = false, theirs = true}})
		played = {}
		run({}, 200)
		check(#played == 0, 'joined without READY')
	`)
}

// The organiser's online rows: calls, attention, and what their actions
// send.
func TestTournamentOrganiserOnline(t *testing.T) {
	runTournamentLua(t, tournamentPanelTexts+`
		local tr = motif.lobby_info.tournament
		tr.organiser.row = {text = {upnext = 'UP NEXT', onsetups = 'ON SETUPS', call = '%s ON %s %s VS %s', late = 'LATE %s ON %s', none = 'NOTHING'}}
		tr.organiser.attention = {text = {claimed = '%s CLAIMED SET %s', noconnect = 'SET %s CANNOT CONNECT', noresult = 'SET %s ENDED WITH NO RESULT',
			conflict = 'SET %s HAS A LATE CLAIM', unlinked = '%s HAS NO ACCOUNT'}}
		tr.organiser.action = {text = {confirmclaim = 'CONFIRM CLAIM', report = 'REPORT', resetsession = 'RESET SESSION', noshowp1 = 'NO-SHOW %s',
			noshowp2 = 'NO-SHOW %s', undo = 'UNDO', override = 'OVERRIDE', dismiss = 'DISMISS', link = 'LINK TO %s', call = 'CALL TO %s'}}
		tr.organiser.valuename.minutes = '%d MIN'
		tr.organiser.valuename.online = 'ONLINE'
		tr.organiser.valuename.offline = 'OFFLINE'
		tr.sets.state.text.playing = 'PLAYING'
		local desk = {
			calls = {
				{set = 'W1-1', online = true, a = {name = 'ANNA'}, b = {name = 'BEN'}, state = 'called', here = {a = true, b = false}, present = {a = true, b = false}},
				{set = 'W1-2', online = true, a = {name = 'CAL'}, b = {name = 'DEE'}, state = 'playing', games = {1, 0}},
			},
			attention = {
				{kind = 'claimed', online = true, set = 'W1-3', a = {id = 'e5', name = 'EVA'}, b = {id = 'e6', name = 'FIN'}, claims = {b = {winner = 'b', scores = {0, 2}}}},
				{kind = 'noconnect', set = 'W1-1', a = {id = 'e1', name = 'ANNA'}, b = {id = 'e2', name = 'BEN'}},
				{kind = 'noresult', set = 'W1-2', a = {id = 'e3', name = 'CAL'}, b = {id = 'e4', name = 'DEE'}},
				{kind = 'conflict', set = 'W1-4', waited = 130},
				{kind = 'unlinked', set = 'W1-5', a = {id = 'e7', name = 'GUS'}, b = {id = 'e8', name = 'HAL'}, missing = {'b'}},
				{kind = 'late', online = true, set = 'W1-1', missing = {'b'}, waited = 300},
				{kind = 'request', user_id = 'u9', name = 'ZED'},
			},
		}
		local q = T.queueRows(desk)
		check(q[3].text == 'W1-1 ON ONLINE ANNA VS BEN' and q[3].value == 'READY OFFLINE', 'online call row: ' .. q[3].text .. ' / ' .. q[3].value)
		check(q[4].value == 'PLAYING 1-0', 'live score: ' .. q[4].value)
		local a = T.attentionRows(desk)
		check(a[1].text == 'FIN CLAIMED SET W1-3', 'claimed: ' .. a[1].text)
		check(a[2].text == 'SET W1-1 CANNOT CONNECT' and a[3].text == 'SET W1-2 ENDED WITH NO RESULT', 'noconnect, noresult')
		check(a[4].text == 'SET W1-4 HAS A LATE CLAIM' and a[4].value == '2 MIN', 'conflict')
		check(a[5].text == 'HAL HAS NO ACCOUNT' and a[6].text == 'LATE W1-1 ON ONLINE', 'unlinked, late: ' .. a[6].text)
		-- The actions offered.
		local org = {id = 't1', desk = desk, view = {sets = {{id = 'W1-3', best_of = 3}}}}
		local function names(item)
			local out = {}
			for _, r in ipairs(T.onlineAttentionRows(org, item)) do
				table.insert(out, r.name)
			end
			return table.concat(out, ' ')
		end
		check(names(desk.attention[1]) == 'confirmclaim report', 'claimed actions')
		check(names(desk.attention[2]) == 'resetsession report noshowp1 noshowp2', 'noconnect actions')
		check(names(desk.attention[3]) == 'report resetsession', 'noresult actions')
		check(names(desk.attention[4]) == 'undo override dismiss', 'conflict actions')
		check(names(desk.attention[5]) == 'link:b:u9 report', 'unlinked actions: ' .. names(desk.attention[5]))
		-- What they send.
		autoReply = function() return {} end
		T.f_ask = function() return 'yes' end
		local function last()
			return rpcs[#rpcs].id, rpcs[#rpcs].payload
		end
		T.f_onlineAttentionAct(org, desk.attention[1], 'confirmclaim')
		local id, p = last()
		check(id == 'ikemen_tournament_report' and p.set == 'W1-3' and p.winner == 'b' and p.scores[2] == 2, 'confirm claim')
		T.f_onlineAttentionAct(org, desk.attention[2], 'resetsession')
		id, p = last()
		check(id == 'ikemen_tournament_call' and p.action == 'reset_session' and p.set == 'W1-1', 'reset session')
		T.f_onlineAttentionAct(org, desk.attention[2], 'noshowp2')
		id, p = last()
		check(p.action == 'no_show' and p.absent == 'b' and p.set == 'W1-1', 'no-show')
		T.f_onlineAttentionAct(org, desk.attention[4], 'dismiss')
		id, p = last()
		check(id == 'ikemen_tournament_call' and p.action == 'dismiss' and p.conflict == 'W1-4', 'dismiss')
		T.f_onlineAttentionAct(org, desk.attention[4], 'undo')
		id, p = last()
		check(id == 'ikemen_tournament_report' and p.undo == true and p.set == 'W1-4', 'undo')
		local rows = T.onlineAttentionRows(org, desk.attention[5])
		T.f_onlineAttentionAct(org, desk.attention[5], 'link:b:u9', rows)
		id, p = last()
		check(id == 'ikemen_tournament_update' and p.requests[1].user_id == 'u9' and p.requests[1].action == 'link' and p.requests[1].entrant == 'e8', 'link')
		T.f_orgAction('t1', 'callonline', {set = 'W2-1'})
		id, p = last()
		check(id == 'ikemen_tournament_call' and p.action == 'call' and p.online == true and p.set == 'W2-1' and p.setup == nil, 'call online')
		T.f_orgAction(nil, 'create', {name = 'FRIDAY', format = 'single', options = {}, venue = {online_calls = 'all'}})
		id, p = last()
		check(id == 'ikemen_tournament_create' and p.venue.online_calls == 'all', 'create with PLAY')
	`)
}

// The online event settings: PLAY, HOST, the side rules any time; the
// options only while open; TEST AI only when the server allows this
// account; SAVE sends them all.
func TestTournamentOnlineEventSettings(t *testing.T) {
	runTournamentLua(t, `
		local tr = motif.lobby_info.tournament
		tr.organiser.setting = {text = {}}
		tr.organiser.valuename = {any = 'ANY', off = 'OFF', on = 'ON', bestof = 'BEST OF %d', minutes = '%d MIN', number = 'SETUP %d',
			play = {off = 'VENUE', all = 'ONLINE', overflow = 'SETUPS FIRST'}, host = {a = 'TOP', b = 'BOTTOM'}}
		local s = {open = true, format = 'single', options = {signup = 'closed', redraw = true}, rules = {}, settings = {}}
		local function row(name)
			for _, r in ipairs(T.eventSettingRows(s)) do
				if r.name == name then
					return r.value
				end
			end
			return nil
		end
		check(row('play') == 'VENUE' and row('host') == 'TOP', 'venue defaults')
		check(row('autoconfirm') == '3 MIN' and row('autonoshow') == 'OFF' and row('hideopponents') == 'ON', 'option defaults')
		check(row('testai') == nil, 'TEST AI shown before the server allowed it')
		T.testAIAllowed = true
		check(row('testai') == 'OFF', 'TEST AI not shown')
		for _, n in ipairs({'play', 'play', 'host', 'autoconfirm', 'autonoshow', 'testai', 'hideopponents', 'gfbestof', 'gfbestof', 'switchsides', 'winnerkeeps'}) do
			T.cycleEventSetting(s, n)
		end
		check(row('play') == 'SETUPS FIRST' and row('host') == 'BOTTOM' and row('autoconfirm') == '5 MIN', 'cycled: ' .. row('play'))
		check(s.options.auto_no_show == true and s.options.test_ai == true and s.options.hide_opponents == false, 'options')
		check(s.options.gf_best_of == 3 and s.rules.switch_sides == true and s.rules.winner_keeps_selection == true, 'gf, sides')
		T.cycleEventSetting(s, 'autoconfirm')
		check(s.options.confirm_seconds == 0 and row('autoconfirm') == 'OFF', 'auto confirm off')
		-- Swiss has no grand final.
		s.format = 'pools'
		T.cycleEventSetting(s, 'format')
		check(s.format == 'swiss' and s.options.gf_best_of == nil and row('gfbestof') == nil, 'swiss gf')
		autoReply = function() return {} end
		check(T.f_saveEventSettings('t1', s) == true, 'save')
		local u, c = rpcs[#rpcs - 1], rpcs[#rpcs]
		check(u.payload.options.auto_no_show == true and u.payload.options.confirm_seconds == 0 and u.payload.rules.switch_sides == true, 'update payload')
		check(c.payload.settings.online_calls == 'overflow' and c.payload.settings.host == 'b', 'venue payload')
		-- Running: no options.
		local r = {open = false, format = 'single', options = {test_ai = true}, rules = {}, settings = {online_calls = 'all'}}
		local names = {}
		for _, x in ipairs(T.eventSettingRows(r)) do
			table.insert(names, x.name)
		end
		check(table.concat(names, ' ') == 'rounds time life speed guardbreak dizzy redlife draws switchsides winnerkeeps noshow setupmode streamtakes play host save back', table.concat(names, ' '))
		T.testAIAllowed = nil
	`)
}
