package main

import "testing"

// tournamentSetupStubs stands in for the select screen and the engine's
// match setup: selectMode() runs as start.f_selectMode (by default, one
// game won by P1 through tournament.f_afterGame); applied records each
// applyLocalMatchRules call ('rules' or 'nil').
const tournamentSetupStubs = `
tournament = T
applied = {}
applyFails = false
applyLocalMatchRules = function(rules)
	table.insert(applied, rules == nil and 'nil' or 'rules')
	if rules ~= nil and applyFails then
		error('refused during netplay')
	end
	return true
end
main.cpuSide = {}
main.motif = {}
main.selectMenu = {true, false}
main.teamMenu = {{}, {}}
main.matchWins = {}
main.f_clearShuffleTables = function() end
setGameMode = function(m) gameModeSet = m end
textImgSetText = function() end
motif.select_info = {title = {}}
namesSet = {}
nakama.setMatchNames = function(...) matchNames = {...} if select('#', ...) > 0 then namesSet = {...} end end
selectMode = function() T.f_afterGame(1) end
start.f_selectMode = function() selectMode() end
call = {set = 'W1-1', gen = 4, best_of = 3, a = {name = 'ANNA'}, b = {name = 'BEN'}, rules = {rounds = 3, time = 60}, state = 'playing'}
-- The server still has the call (the floor of this setup).
autoReply = function(id, payload)
	if id == 'ikemen_tournament_floor' then
		return {setup = {id = 's1', state = 'ready'}, call = call}
	end
	return {result = 'recorded', set = payload.set, gen = payload.gen}
end
function lastApplied()
	return applied[#applied]
end
`

func runTournamentSetupLua(t *testing.T, body string) {
	t.Helper()
	runTournamentLua(t, tournamentSetupStubs+body)
}

// A set's result as the server's: a on P1 unless the sides were swapped.
func TestTournamentMapResult(t *testing.T) {
	runTournamentSetupLua(t, `
		local w, s = T.mapResult(1, {2, 1}, false)
		check(w == 'a' and s[1] == 2 and s[2] == 1, 'P1 wins, not swapped')
		w, s = T.mapResult(1, {2, 1}, true)
		check(w == 'b' and s[1] == 1 and s[2] == 2, 'P1 wins, swapped: ' .. w)
		w, s = T.mapResult(2, {0, 2}, true)
		check(w == 'a' and s[1] == 2 and s[2] == 0, 'P2 wins, swapped')
		w, s = T.mapResult(2, {1, 2}, false)
		check(w == 'b' and s[1] == 1 and s[2] == 2, 'P2 wins, not swapped')
		-- The names follow the sides.
		local p1, p2 = T.sideNames(call, true)
		check(p1 == 'BEN' and p2 == 'ANNA', 'swapped names')
		local a, b = T.hereFlags({true, false}, true)
		check(a == false and b == true, 'here flags through the swap')
	`)
}

// Games count until a side reaches the best-of's need; draws and quit
// games count nothing.
func TestTournamentRecordGame(t *testing.T) {
	runTournamentSetupLua(t, `
		T.localSet = T.newLocalSet('t1', call, false)
		check(T.localSet.need == 2, 'Bo3 need')
		check(T.f_recordGame(1) == false and T.localSet.wins[1] == 1, 'first game')
		check(T.f_recordGame(0) == false and T.f_recordGame(-1) == false, 'draw or quit decided')
		check(T.localSet.wins[1] == 1 and T.localSet.wins[2] == 0, 'draw or quit counted')
		check(T.f_recordGame(2) == false, 'one-all decided')
		check(T.f_recordGame(1) == true and T.localSet.winnerSide == 1, 'not decided at need')
		check(T.newLocalSet('t1', {set = 'x', gen = 1, best_of = 5}, false).need == 3, 'Bo5 need')
		check(T.newLocalSet('t1', {set = 'x', gen = 1, best_of = 1}, false).need == 1, 'Bo1 need')
	`)
}

// Leaving select keeps the score: the set goes on from it; after each game
// that does not decide the set, a poll checks the call, and a call that is
// gone aborts the set.
func TestTournamentPauseResumeKeepsScore(t *testing.T) {
	runTournamentSetupLua(t, `
		local ls = T.newLocalSet('t1', call, false)
		T.localSet = ls
		check(T.f_playSet(call, ls) == 'paused', 'one game left select')
		check(ls.wins[1] == 1 and ls.wins[2] == 0, 'score after a game')
		check(rpcs[#rpcs].id == 'ikemen_tournament_floor' and rpcs[#rpcs].payload.as == 'setup', 'no poll before the next game')
		check(gameModeSet == 'versus' and main.luaPath == 'external/script/tournament_match.lua', 'match setup')
		check(main.matchWins.single[1] == 3 and main.roundTime == 60, 'rules on the match')
		check(namesSet[1] == 'ANNA' and namesSet[2] == 'BEN' and #matchNames == 0, 'names')
		-- Resumed: the second win decides it (no poll after a deciding game;
		-- only its live score goes out).
		local function floors()
			local n = 0
			for _, r in ipairs(rpcs) do
				if r.id == 'ikemen_tournament_floor' then
					n = n + 1
				end
			end
			return n
		end
		local polls = floors()
		check(T.f_playSet(call, ls) == 'decided', 'resumed set')
		check(ls.wins[1] == 2 and ls.winnerSide == 1 and floors() == polls, 'decided')
		-- The organiser took the set: the poll after a game aborts it.
		autoReply = function() return {setup = {id = 's1'}, ended = {set = 'W1-1', gen = 5, reason = 'organiser'}} end
		ls = T.newLocalSet('t1', call, false)
		T.localSet = ls
		check(T.f_playSet(call, ls) == 'aborted' and ls.ended.reason == 'organiser', 'call gone')
		-- tournament_match.lua's exit: the set decided or aborted.
		check(T.f_afterGame(0) == true, 'aborted set goes on')
	`)
}

// The event's rules are taken back on every way out of a set: decided,
// paused, aborted, a failing match and rules that could not be applied.
func TestTournamentRulesRestoredOnEveryPath(t *testing.T) {
	runTournamentSetupLua(t, `
		local function play(ls)
			applied = {}
			local ok, r = pcall(T.f_playSet, call, ls)
			check(applied[1] == 'rules' and lastApplied() == 'nil', 'rules not restored: ' .. table.concat(applied, ','))
			return ok, r
		end
		local ls = T.newLocalSet('t1', call, false)
		T.localSet = ls
		check(select(2, play(ls)) == 'paused', 'paused')
		check(select(2, play(ls)) == 'decided', 'decided')
		autoReply = function() return {setup = {id = 's1'}} end
		ls = T.newLocalSet('t1', call, false)
		T.localSet = ls
		check(select(2, play(ls)) == 'aborted', 'aborted')
		selectMode = function() error('the fight failed') end
		local ok, err = play(ls)
		check(not ok and tostring(err):find('the fight failed') ~= nil, 'error not passed on')
		check(matchNames ~= nil and #matchNames == 0, 'names not cleared after an error')
		-- Rules refused (a netplay session): the set is played with the
		-- player's options, and restoring still runs.
		selectMode = function() T.f_afterGame(1) end
		applyFails = true
		ok = play(ls)
		check(ok, 'refused rules stopped the set')
	`)
}

// T.playing is true only while a set is played (the select screen's pop-up,
// whose Game Settings would change and save the rules, stays shut), and is
// false again on every way out, errors included.
func TestTournamentPlayingOnlyDuringSet(t *testing.T) {
	runTournamentSetupLua(t, `
		seenPlaying = nil
		selectMode = function()
			seenPlaying = T.playing
			T.f_afterGame(1)
		end
		local ls = T.newLocalSet('t1', call, false)
		T.localSet = ls
		check(not T.playing, 'playing before a set')
		T.f_playSet(call, ls)
		check(seenPlaying == true, 'not playing during the set')
		check(not T.playing, 'playing after the set')
		selectMode = function()
			seenPlaying = T.playing
			error('the fight failed')
		end
		seenPlaying = nil
		check(not pcall(T.f_playSet, call, ls), 'error not passed on')
		check(seenPlaying == true and not T.playing, 'playing after an error')
	`)
}

// The result screen reads P1 and P2 on their own controllers; the extra key
// on either asks to dispute; cancel never confirms.
func TestTournamentResultInput(t *testing.T) {
	runTournamentSetupLua(t, `
		local keys = T.f_prefs and motif.lobby_info.tournament.menu
		local st = {p1 = false, p2 = false}
		inputs['1:x'] = true
		check(T.resultInput(st, keys) == nil and st.p1 and not st.p2, 'P1 confirm')
		-- P1 pressing again does not confirm P2.
		inputs['1:y'] = true
		check(T.resultInput(st, keys) == nil and not st.p2, 'P1 confirmed P2')
		-- Cancel never confirms.
		inputs['2:m'] = true
		check(T.resultInput(st, keys) == nil and not st.p2, 'cancel confirmed')
		inputs = {}
		inputs['2:a'] = true
		check(T.resultInput(st, keys) == 'report' and st.p2, 'P2 confirm')
		-- The extra key on either controller disputes.
		st = {p1 = true, p2 = false}
		inputs['2:s'] = true
		check(T.resultInput(st, keys) == 'dispute', 'extra on P2')
		check(T.decide(true, true, false) == 'report' and T.decide(true, false, false) == nil and T.decide(false, false, true) == 'dispute', 'decide')
		-- The call screen: confirm toggles a player here, the extra key swaps
		-- sides until both are here.
		local cs = {here = {false, false}, swapped = false}
		inputs['1:x'] = true
		check(T.callInput(cs, keys) == 'here' and cs.here[1] and not cs.here[2], 'P1 here')
		inputs['2:s'] = true
		check(T.callInput(cs, keys) == 'swap' and cs.swapped and not cs.here[1] and cs.here[2], 'swap')
		inputs['1:x'] = true
		check(T.callInput(cs, keys) == 'start', 'both here')
		inputs['1:s'] = true
		check(T.callInput(cs, keys) == 'start' and cs.swapped, 'swapped after both were here')
		inputs = {}
		inputs['2:z'] = true
		check(T.callInput(cs, keys) == 'here' and not cs.here[2], 'P2 not taken back')
	`)
}

// Holding to confirm: a done key must be held for the hold frames, a key
// already down when the screen opens counts only after it is let go, and
// letting go early starts the count again.
func TestTournamentResultHold(t *testing.T) {
	runTournamentSetupLua(t, `
		local keys = motif.lobby_info.tournament.menu
		check(T.resultHold() == 60, 'default hold ' .. tostring(T.resultHold()))
		local st = {p1 = false, p2 = false}
		-- P1 mashed into the screen and keeps the key down: never confirms.
		held['1:x'] = true
		for i = 1, 200 do
			check(T.resultInput(st, keys, 10) == nil, 'held from the fight')
		end
		check(not st.p1, 'held from the fight confirmed')
		-- Let go, then hold 9 frames: not yet.
		held = {}
		T.resultInput(st, keys, 10)
		held['1:x'] = true
		for i = 1, 9 do
			T.resultInput(st, keys, 10)
		end
		check(not st.p1 and st.held[1] == 9, 'confirmed early')
		-- Letting go starts again.
		held = {}
		T.resultInput(st, keys, 10)
		check(st.held[1] == 0, 'count kept after letting go')
		held['1:x'] = true
		for i = 1, 10 do
			T.resultInput(st, keys, 10)
		end
		check(st.p1 and not st.p2, 'P1 hold did not confirm')
		-- Taps (press, let go) never add up.
		held = {}
		for i = 1, 30 do
			held['2:a'] = (i % 2 == 1) or nil
			check(T.resultInput(st, keys, 10) == nil, 'taps reported')
		end
		check(not st.p2, 'taps confirmed P2')
		-- P2's hold reports; P1's key does not count for P2.
		held = {['1:x'] = true}
		T.resultInput(st, keys, 10)
		check(st.held[2] == 0, 'P1 key counted for P2')
		held = {['2:a'] = true}
		local d
		for i = 1, 10 do
			d = T.resultInput(st, keys, 10)
		end
		check(d == 'report' and st.p2, 'P2 hold did not report')
		-- The extra key still disputes on a press.
		st = {p1 = false, p2 = false}
		held = {}
		inputs['1:s'] = true
		check(T.resultInput(st, keys, 10) == 'dispute', 'extra did not dispute')
		-- Cancel keys held never confirm.
		st = {p1 = false, p2 = false}
		held = {}
		T.resultInput(st, keys, 10)
		held = {['1:m'] = true}
		for i = 1, 30 do
			T.resultInput(st, keys, 10)
		end
		check(not st.p1, 'cancel held confirmed')
	`)
}

// sets.alert and result.alert: used (at the plain element's place) only
// when the screenpack gives them a font (exitconfirm.lua's test for an
// element's own font).
func TestTournamentAlertFont(t *testing.T) {
	runTournamentSetupLua(t, `
		local s = {state = {offset = {306, 2}}, alert = {}}
		local seen = {}
		local drawText = lobby.ui.drawText
		lobby.ui.drawText = function(el, text, x, y)
			table.insert(seen, {el = el, x = x, y = y})
		end
		T.drawAlert(s.state, s.alert, 'DISPUTED', 10, 20)
		check(#seen == 1 and seen[1].el == s.state and seen[1].x == 10 and seen[1].y == 20, 'unset alert not drawn as state')
		local alert = {TextSpriteData = {}, font = {3, 0, -1}, offset = {300, 1}}
		local el = {offset = {306, 2}}
		seen = {}
		T.drawAlert(el, alert, 'DISPUTED', 10, 20)
		check(#seen == 1 and seen[1].el == alert and seen[1].x == 16 and seen[1].y == 21, 'alert not drawn at the state place')
		-- A font table with -1 (unset in the screenpack) falls back too.
		seen = {}
		T.drawAlert(el, {TextSpriteData = {}, font = {-1, 0, 0}}, 'DISPUTED', 1, 2)
		check(#seen == 1 and seen[1].el == el, 'font -1 used as alert')
		lobby.ui.drawText = drawText
	`)
}

// The title menu item asks the server picker first when the build has
// one: backing out stays in the menu; without a picker it opens.
func TestTournamentMenuServerPicker(t *testing.T) {
	runTournamentSetupLua(t, `
		main = main or {}
		main.f_menuPathSelected = function() return false end
		local items = {{itemname = 'onlinetournaments'}}
		local asked = {}
		online.f_pickServer = function(mode, itemname)
			table.insert(asked, mode .. ':' .. tostring(itemname))
			return false
		end
		check(T.f_menu(items, 1) == nil and asked[1] == 'tournaments:onlinetournaments', 'picker back did not stay')
		online.f_pickServer = function() return true end
		check(type(T.f_menu(items, 1)) == 'function', 'picker yes did not open')
		online.f_pickServer = nil
		check(type(T.f_menu(items, 1)) == 'function', 'no picker did not open')
	`)
}

// HDBZ's keys: punches and Start (x, y, z, m) confirm, kicks (a, b, c) go
// back, s (Taunt) is the extra key.
func TestTournamentHDBZKeys(t *testing.T) {
	runTournamentSetupLua(t, `
		local keys = {next = {key = {'D'}}, previous = {key = {'U'}}, done = {key = {'x', 'y', 'z', 'm'}},
			cancel = {key = {'a', 'b', 'c'}}, extra = {key = {'s'}}}
		local st = {p1 = false, p2 = false}
		inputs['1:b'] = true
		inputs['2:c'] = true
		check(T.resultInput(st, keys) == nil and not st.p1 and not st.p2, 'kicks confirmed')
		inputs = {}
		inputs['1:m'] = true
		check(T.resultInput(st, keys) == nil and st.p1, 'Start did not confirm')
		inputs['2:z'] = true
		check(T.resultInput(st, keys) == 'report', 'punch did not confirm')
		st = {p1 = false, p2 = false}
		inputs['1:s'] = true
		check(T.resultInput(st, keys) == 'dispute', 'Taunt did not dispute')
	`)
}

// The result screen as played: confirms on both controllers queue the
// report, which is sent and answered; the extra key and YES dispute it.
func TestTournamentResultScreen(t *testing.T) {
	runTournamentSetupLua(t, `
		local ls = T.newLocalSet('t1', call, true)
		ls.wins = {2, 1}
		ls.winnerSide = 1
		ls.decided = true
		frameNo = 0
		-- Taps do nothing; both players hold confirm for a second.
		local seen = {}
		onFrame = {
			[13] = function() inputs['1:x'] = true end,
			[14] = function() inputs['1:y'] = true end,
			[15] = function() inputs['2:y'] = true end,
			[20] = function() held['1:x'] = true end,
			[40] = function() held['2:y'] = true end,
		}
		local queue = T.f_queueReport
		T.f_queueReport = function(r)
			seen.at = frameNo
			return queue(r)
		end
		check(T.f_resultScreen(ls, nil) == 'report', 'not reported')
		T.f_queueReport = queue
		check(seen.at ~= nil and seen.at >= 100, 'reported before both held a second: ' .. tostring(seen.at))
		held = {}
		local claim = rpcs[#rpcs]
		check(claim.id == 'ikemen_tournament_claim', 'no claim sent')
		check(claim.payload.winner == 'b' and claim.payload.scores[1] == 1 and claim.payload.scores[2] == 2 and claim.payload.gen == 4, 'claim mapped through the swap')
		check(claim.payload.disputed == nil, 'claim disputed')
		check(#T.pending == 0, 'answered report still pending')
		-- Disputed: extra on P2, then YES (the cursor starts on NO).
		motif.lobby_info.tournament.result.hold = 0
		inputs = {}
		frameNo = 0
		onFrame = {
			[13] = function() inputs['2:s'] = true end,
			[30] = function() inputs['-1:U'] = true end,
			[31] = function() inputs['-1:a'] = true end,
		}
		check(T.f_resultScreen(ls, nil) == 'dispute', 'not disputed')
		check(rpcs[#rpcs].payload.disputed == true, 'dispute not sent')
		check(T.f_reportAnswer({id = 't1', set = 'W1-1', gen = 4}).kind == 'done', 'dispute not answered')
		-- Offline: saved for later.
		inputs = {}
		online.f_status = function() return {connected = false} end
		frameNo = 0
		onFrame = {[13] = function() inputs['1:x'] = true inputs['2:x'] = true end}
		local sent = #rpcs
		check(T.f_resultScreen(ls, nil) == 'report' and #rpcs == sent and #T.pending == 1, 'offline report not kept')
	`)
}

// Setup mode from start to end: joins, both players confirm on the call,
// the set is played (two games won by P1), both confirm the result, the
// report goes out, and the setup leaves setup mode (keeping its
// registration).
func TestTournamentSetupModeFlow(t *testing.T) {
	runTournamentSetupLua(t, `
		-- Press confirms here (hold = 0); holding has its own tests.
		motif.lobby_info.tournament.result.hold = 0
		local called = {set = 'W1-1', gen = 4, best_of = 3, a = {name = 'ANNA'}, b = {name = 'BEN'}, rules = {rounds = 2}, state = 'called', waited = 30}
		local playing = {set = 'W1-1', gen = 4, best_of = 3, a = {name = 'ANNA'}, b = {name = 'BEN'}, rules = {rounds = 2}, state = 'playing'}
		local claimed = false
		local setup = {id = 's1', state = 'ready', number = 1, name = '', check = '1234'}
		autoReply = function(id, p)
			if id == 'ikemen_tournament_setup' then
				return {setup = setup, call = called, joined = true}
			elseif id == 'ikemen_tournament_floor' then
				if claimed then
					return {setup = setup, ended = {set = 'W1-1', gen = 4, reason = 'recorded'}, since = 'x' .. frameNo}
				end
				return {setup = setup, call = playing, since = 'p'}
			elseif id == 'ikemen_tournament_ready' then
				return {result = 'ok', call = p.playing and playing or called}
			elseif id == 'ikemen_tournament_claim' then
				claimed = true
				return {result = 'recorded', set = p.set, gen = p.gen}
			end
			return {}
		end
		selectMode = function()
			T.f_afterGame(1)
			T.f_afterGame(1)
		end
		local steps = {'-1:m', '-1:U', '-1:U', '-1:a'}
		local step = 0
		frameNo = 0
		tick = function()
			if frameNo % 15 ~= 0 then
				return
			end
			if not claimed then
				inputs['1:x'] = true
				inputs['2:x'] = true
			elseif T.localSet == nil and step < #steps then
				step = step + 1
				inputs[steps[step]] = true
			end
		end
		T.f_setupMode('t1')
		tick = nil
		local ids = {}
		for _, r in ipairs(rpcs) do
			ids[r.id] = (ids[r.id] or 0) + 1
		end
		check(rpcs[1].id == 'ikemen_tournament_setup' and rpcs[1].payload.action == 'join', 'no join first')
		local ready
		for _, r in ipairs(rpcs) do
			if r.id == 'ikemen_tournament_ready' and r.payload.playing then
				ready = r
			end
		end
		check(ready ~= nil and ready.payload.a_here and ready.payload.b_here and ready.payload.gen == 4, 'no playing call')
		check(ids.ikemen_tournament_claim == 1, 'claims: ' .. tostring(ids.ikemen_tournament_claim))
		local claim
		for _, r in ipairs(rpcs) do
			if r.id == 'ikemen_tournament_claim' then
				claim = r
			end
		end
		check(claim.payload.winner == 'a' and claim.payload.scores[1] == 2 and claim.payload.scores[2] == 0, 'claim')
		check(lastApplied() == 'nil', 'rules left applied')
		check(files[T.prefsPath].setup.id == 't1', 'setup not remembered')
		check(ids.ikemen_tournament_setup == 1, 'left the registration')
		check(T.localSet == nil and #T.pending == 0, 'set or report left over')
	`)
}

// tournamentLaggedFlow plays one set W1-1 through setup mode with every
// reply arriving lag frames after its call (the server's state as it was
// when the call was sent), then leaves setup mode. The select screen must
// open once: after the report, a floor answered before the claim (the call
// still playing, or still called with both players here) does not start
// the set again.
const tournamentLaggedFlow = `
	local called = {set = 'W1-1', gen = 4, best_of = 3, a = {name = 'ANNA'}, b = {name = 'BEN'}, rules = {rounds = 2}, state = 'called'}
	local playing = {set = 'W1-1', gen = 4, best_of = 3, a = {name = 'ANNA'}, b = {name = 'BEN'}, rules = {rounds = 2}, state = 'playing', a_here = true, b_here = true}
	local claimed = false
	local setup = {id = 's1', state = 'ready', number = 1, name = '', check = '1234'}
	autoReply = function(id, p)
		if id == 'ikemen_tournament_setup' then
			return {setup = setup, call = called, joined = true}
		elseif id == 'ikemen_tournament_floor' then
			if claimed then
				return {setup = setup, ended = {set = 'W1-1', gen = 4, reason = 'recorded'}, since = 'x'}
			end
			return {setup = setup, call = playing, since = 'p'}
		elseif id == 'ikemen_tournament_ready' then
			return {result = 'ok', call = p.playing and playing or called}
		elseif id == 'ikemen_tournament_claim' then
			claimed = true
			return {result = 'recorded', set = p.set, gen = p.gen}
		end
		return {}
	end
	local queue = {}
	nakama.rpc = function(id, payload, tag)
		if rpcRefused ~= nil then
			return false, rpcRefused
		end
		table.insert(rpcs, {id = id, payload = payload, tag = tag})
		local answer, err, code = autoReply(id, payload)
		table.insert(queue, {at = frameNo + lag, ev = {payload = {id = id, tag = tag, code = code or 0, answer = answer}, error = err}})
		return true
	end
	local function deliver()
		local keep = {}
		for _, q in ipairs(queue) do
			if q.at <= frameNo then
				handlers.rpc('rpc', q.ev)
			else
				table.insert(keep, q)
			end
		end
		queue = keep
	end
	selects = 0
	selectMode = function()
		selects = selects + 1
		if selects > 1 then
			error('the select screen opened again for ' .. tostring(T.localSet and T.localSet.set) .. ' with ' .. #(T.pending or {}) .. ' reports pending')
		end
		T.f_afterGame(1)
		T.f_afterGame(1)
	end
	local steps = {'-1:m', '-1:U', '-1:U', '-1:a'}
	local step = 0
	local idle = 0
	frameNo = 0
	tick = function()
		deliver()
		if frameNo % 15 ~= 0 then
			return
		end
		if selects == 0 or T.localSet ~= nil then
			inputs['1:x'] = true
			inputs['2:x'] = true
		elseif idle < 20 then
			-- Five seconds with no input after the set (the last
			-- confirms dropped).
			inputs = {}
			idle = idle + 1
		elseif step < #steps then
			step = step + 1
			inputs[steps[step]] = true
		end
	end
	T.f_setupMode('t1')
	tick = nil
	check(selects == 1, 'selects: ' .. selects)
`

func TestTournamentSetupStaleFloorAfterSet(t *testing.T) {
	for _, lag := range []string{"1", "13", "30"} {
		t.Run("lag"+lag, func(t *testing.T) {
			runTournamentSetupLua(t, "motif.lobby_info.tournament.result.hold = 0\nlag = "+lag+"\n"+tournamentLaggedFlow+`
				local claims = 0
				for _, r in ipairs(rpcs) do
					if r.id == 'ikemen_tournament_claim' then
						claims = claims + 1
					end
				end
				check(claims == 1, 'claims: ' .. claims)
			`)
		})
	}
}

// The server drops after the call: the set is played anyway and its report
// saved; the setup does not start the set again on its own.
func TestTournamentSetupOfflineSetNotReplayed(t *testing.T) {
	runTournamentSetupLua(t, `
		-- Press confirms here (hold = 0); holding has its own tests.
		motif.lobby_info.tournament.result.hold = 0
		lag = 1
		offline = false
		online.f_status = function() return {connected = not offline} end
		online.f_ensureConnected = function() return false end
	`+tournamentOfflineFlow)
}

const tournamentOfflineFlow = `
	local called = {set = 'W1-1', gen = 4, best_of = 3, a = {name = 'ANNA'}, b = {name = 'BEN'}, rules = {rounds = 2}, state = 'called'}
	local setup = {id = 's1', state = 'ready', number = 1, name = '', check = '1234'}
	autoReply = function(id, p)
		if id == 'ikemen_tournament_setup' then
			return {setup = setup, call = called, joined = true}
		end
		return {setup = setup, call = called, since = 'c'}
	end
	selects = 0
	selectMode = function()
		selects = selects + 1
		if selects > 1 then
			error('the select screen opened again with ' .. #(T.pending or {}) .. ' reports pending')
		end
		T.f_afterGame(1)
		T.f_afterGame(1)
	end
	local steps = {'-1:m', '-1:U', '-1:U', '-1:a'}
	local step = 0
	local idle = 0
	frameNo = 0
	tick = function()
		if frameNo % 15 ~= 0 then
			return
		end
		if selects == 0 or T.localSet ~= nil then
			-- The server drops once the players are at the call.
			if frameNo >= 30 then
				offline = true
				rpcRefused = 'not connected'
			end
			inputs['1:x'] = true
			inputs['2:x'] = true
		elseif idle < 20 then
			inputs = {}
			idle = idle + 1
		elseif step < #steps then
			step = step + 1
			inputs[steps[step]] = true
		end
	end
	T.f_setupMode('t1')
	tick = nil
	check(selects == 1, 'selects: ' .. selects)
	check(#T.pending == 1 and T.pending[1].set == 'W1-1', 'report not kept')
`

// A refused report (dropped from the queue) says so on the result screen:
// it is not saved to be sent later.
func TestTournamentResultScreenRefused(t *testing.T) {
	runTournamentSetupLua(t, `
		-- Press confirms here (hold = 0); holding has its own tests.
		motif.lobby_info.tournament.result.hold = 0
		local r = motif.lobby_info.tournament.result
		r.saved = {text = 'SAVED, WILL SEND'}
		r.refused = {text = 'NOT RECORDED, ASK THE ORGANISER'}
		local drawn = {}
		local drawText = lobby.ui.drawText
		lobby.ui.drawText = function(el, text, ...)
			if el == r.hint then
				drawn[tostring(text)] = true
			end
			return drawText(el, text, ...)
		end
		autoReply = function(id, p)
			return nil, 'The tournament is not running', 9
		end
		local ls = T.newLocalSet('t1', call, false)
		ls.wins = {2, 0}
		ls.winnerSide = 1
		ls.decided = true
		frameNo = 0
		onFrame = {[13] = function() inputs['1:x'] = true inputs['2:x'] = true end}
		check(T.f_resultScreen(ls, nil) == 'report', 'not reported')
		check(#T.pending == 0, 'refused report kept')
		check(drawn['NOT RECORDED, ASK THE ORGANISER'] and not drawn['SAVED, WILL SEND'], 'refusal shown as saved')
	`)
}

// The paused screen's extra key asks before it sends the set to the
// organiser: NO stays on the screen, YES sends it disputed.
func TestTournamentPausedScreenAsksBeforeSending(t *testing.T) {
	runTournamentSetupLua(t, `
		local asked = {}
		local ask = T.f_ask
		T.f_ask = function(key, ...)
			table.insert(asked, key)
			return ask(key, ...)
		end
		local ls = T.newLocalSet('t1', call, false)
		ls.wins = {1, 0}
		-- Extra on P2, NO (the cursor starts there), then confirm: resumed.
		frameNo = 0
		onFrame = {
			[13] = function() inputs['2:s'] = true end,
			[30] = function() inputs['-1:a'] = true end,
			[50] = function() inputs['1:x'] = true end,
		}
		check(T.f_pausedScreen(ls, nil, nil) == 'resume', 'NO did not stay')
		check(asked[1] == 'sendset' and #(T.pending or {}) == 0, 'sent without asking')
		-- Extra on P1, then YES.
		inputs = {}
		frameNo = 0
		onFrame = {
			[13] = function() inputs['1:s'] = true end,
			[30] = function() inputs['-1:U'] = true end,
			[31] = function() inputs['-1:a'] = true end,
		}
		check(T.f_pausedScreen(ls, nil, nil) == 'sent', 'YES did not send')
		local claim = rpcs[#rpcs]
		check(claim.id == 'ikemen_tournament_claim' and claim.payload.disputed == true and claim.payload.winner == 'a', 'claim')
	`)
}

// The poll after each game shows the plain loading status, not the joining
// one.
func TestTournamentAfterGameStatus(t *testing.T) {
	runTournamentSetupLua(t, `
		local keys = {}
		local waitFor = lobby.ui.waitFor
		lobby.ui.waitFor = function(key, ...)
			table.insert(keys, key)
			return waitFor(key, ...)
		end
		T.localSet = T.newLocalSet('t1', call, false)
		T.f_afterGame(1)
		check(keys[1] == 'tournament', 'status: ' .. tostring(keys[1]))
	`)
}

// tournamentSetupJoinStubs stands in for the keyboard prompt (asked
// records each lobby.f_input call; typed is what it answers, nil for
// cancel) and the warning box (warned), and answers the join with an idle
// floor (or joinRefused). leaveSetupMode() leaves setup mode with YES.
const tournamentSetupJoinStubs = `
asked = {}
typed = nil
lobby.f_input = function(key, default, limit)
	table.insert(asked, {key = key, default = default, limit = limit})
	return typed
end
warned = {}
lobby.ui.warn = function(text) table.insert(warned, text) end
joinRefused = nil
autoReply = function(id, p)
	if id == 'ikemen_tournament_setup' and joinRefused ~= nil then
		return nil, joinRefused, 3
	end
	return {setup = {id = 's1', state = 'ready', number = 1, name = p.name or ''}}
end
function leaveSetupMode()
	local steps = {'-1:m', '-1:U', '-1:U', '-1:a'}
	local step = 0
	frameNo = 0
	tick = function()
		if frameNo % 15 == 0 and step < #steps then
			step = step + 1
			inputs[steps[step]] = true
		end
	end
end
function joins()
	local out = {}
	for _, r in ipairs(rpcs) do
		if r.id == 'ikemen_tournament_setup' and r.payload.action == 'join' then
			table.insert(out, r.payload)
		end
	end
	return out
end
`

// USE AS SETUP names the setup first: the name goes in the join and is
// remembered; the next time this machine is a setup of the event already
// and is not asked again, and another event starts from the saved name.
func TestTournamentUseAsSetupAsksName(t *testing.T) {
	runTournamentSetupLua(t, tournamentSetupJoinStubs+`
		typed = '  ARCADE 1 '
		leaveSetupMode()
		T.f_useAsSetup('t1')
		tick = nil
		check(#asked == 1 and asked[1].key == 'setupjoin' and asked[1].default == '' and asked[1].limit == 24, 'no prompt')
		local j = joins()
		check(#j == 1 and j[1].name == 'ARCADE 1' and j[1].id == 't1', 'name not sent: ' .. tostring(j[1] and j[1].name))
		check(files[T.prefsPath].setupname == 'ARCADE 1' and files[T.prefsPath].setup.id == 't1', 'name not remembered')
		-- Again on the same event: no prompt, no name (the join is the
		-- same setup).
		leaveSetupMode()
		T.f_useAsSetup('t1')
		tick = nil
		j = joins()
		check(#asked == 1 and #j == 2 and j[2].name == nil, 'asked again')
		-- Another event: asked, starting from the saved name.
		typed = nil
		T.f_useAsSetup('t2')
		check(#asked == 2 and asked[2].default == 'ARCADE 1', 'default: ' .. tostring(asked[2].default))
		check(#joins() == 2, 'cancel joined')
	`)
}

// Cancel joins nothing; an empty name leaves the name to the server.
func TestTournamentUseAsSetupCancelAndEmpty(t *testing.T) {
	runTournamentSetupLua(t, tournamentSetupJoinStubs+`
		typed = nil
		T.f_useAsSetup('t1')
		check(#asked == 1 and #rpcs == 0, 'cancel sent ' .. #rpcs)
		check(files[T.prefsPath] == nil or files[T.prefsPath].setup == nil, 'cancel remembered a setup')
		typed = '   '
		leaveSetupMode()
		T.f_useAsSetup('t1')
		tick = nil
		local j = joins()
		check(#j == 1 and j[1].name == nil, 'empty name sent')
		check(files[T.prefsPath].setupname == '', 'empty name not remembered')
	`)
}

// A machine whose prefs say it is a setup of the event on another server
// is asked; a refused name shows the server's message and joins nothing.
func TestTournamentUseAsSetupRefusedName(t *testing.T) {
	runTournamentSetupLua(t, tournamentSetupJoinStubs+`
		files[T.prefsPath] = {setup = {server = 'other', id = 't1'}, setupname = 'OLD'}
		typed = 'BAD{NAME'
		joinRefused = 'name has characters the game cannot show'
		T.f_useAsSetup('t1')
		check(#asked == 1 and asked[1].default == 'OLD', 'not asked on another server')
		check(joins()[1].name == 'BAD{NAME', 'name not sent')
		check(warned[1] == 'name has characters the game cannot show', 'warned: ' .. tostring(warned[1]))
		check(files[T.prefsPath].setup.server == 'other' and files[T.prefsPath].setupname == 'OLD', 'refused join remembered')
	`)
}

// Booting into setup mode from the prefs asks no name.
func TestTournamentSetupBootAsksNoName(t *testing.T) {
	runTournamentSetupLua(t, tournamentSetupJoinStubs+`
		files[T.prefsPath] = {setup = {server = '', id = 't1'}, setupname = 'ARCADE 1'}
		online.f_ensureConnected = function() return true end
		leaveSetupMode()
		T.f_run(true)
		tick = nil
		local j = joins()
		check(#asked == 0 and #j == 1 and j[1].name == nil, 'boot asked a name')
	`)
}
