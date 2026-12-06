package main

import "testing"

// scoreRPCs (Lua) lists the ready payloads that carry a live score.
const tournamentScoreHelpers = `
function scoreRPCs()
	local out = {}
	for _, r in ipairs(rpcs) do
		if r.id == 'ikemen_tournament_ready' and r.payload.score ~= nil then
			table.insert(out, r.payload)
		end
	end
	return out
end
`

// A setup sends the live score with ready after each game that counted,
// in a/b order (through a swap too), the deciding game included; draws
// and quit games send nothing, and nothing goes out while offline.
func TestTournamentSetupSendsScore(t *testing.T) {
	runTournamentSetupLua(t, tournamentScoreHelpers+`
		local ls = T.newLocalSet('t1', call, false)
		T.localSet = ls
		T.f_afterGame(1)
		local sent = scoreRPCs()
		check(#sent == 1 and sent[1].id == 't1' and sent[1].set == 'W1-1' and sent[1].gen == 4, 'first score: ' .. #sent)
		check(sent[1].score[1] == 1 and sent[1].score[2] == 0, 'score 1-0')
		check(sent[1].a_here == nil and sent[1].playing == nil and sent[1].here == nil, 'score sent with other fields')
		T.f_afterGame(0)
		T.f_afterGame(-1)
		check(#scoreRPCs() == 1, 'a draw or a quit game sent a score')
		T.f_afterGame(2)
		T.f_afterGame(1)
		sent = scoreRPCs()
		check(#sent == 3 and sent[3].score[1] == 2 and sent[3].score[2] == 1, 'deciding game score')
		-- Swapped: a is on P2, so a P1 win is b's game.
		ls = T.newLocalSet('t1', call, true)
		T.localSet = ls
		T.f_afterGame(1)
		sent = scoreRPCs()
		check(sent[4].score[1] == 0 and sent[4].score[2] == 1, 'swapped score')
		-- Offline: no score, and the set still counts.
		local base = online.f_status
		online.f_status = function() return {connected = false} end
		T.f_afterGame(2)
		online.f_status = base
		check(#scoreRPCs() == 4 and ls.wins[2] == 1, 'offline')
	`)
}

// An online set sends the ranked set's score (a, then b) with its session
// after each game that counted, and start.f_game is the engine's again
// after the set, errors included.
func TestTournamentOnlineSendsScore(t *testing.T) {
	runTournamentOnlineLua(t, tournamentScoreHelpers+`
		local engineGame = function() return 1 end
		start.f_game = engineGame
		rs = {active = true, kind = 'tournament', p1_wins = 0, p2_wins = 0}
		nakama.rankedSet = function() return rs end
		-- Three games: b wins, a draw (nothing counts), then a wins.
		local results = {{0, 1}, {0, 1}, {1, 1}}
		start.f_selectMode = function()
			step('selectMode')
			for _, w in ipairs(results) do
				local game = start.f_game
				rs.p1_wins, rs.p2_wins = w[1], w[2]
				game({})
			end
		end
		check(T.f_playOnline('t1', call, {name = 'ANNA'}) == 'played', 'set')
		local sent = scoreRPCs()
		check(#sent == 2, 'scores sent: ' .. #sent)
		check(sent[1].id == 't1' and sent[1].set == 'W1-1' and sent[1].gen == 3, 'score ids')
		check(sent[1].session == 'sess1' and sent[2].session == 'sess1', 'the session not sent with the score: ' .. tostring(sent[1].session))
		check(sent[1].score[1] == 0 and sent[1].score[2] == 1, 'first score')
		check(sent[2].score[1] == 1 and sent[2].score[2] == 1, 'second score')
		check(sent[1].failed == nil and sent[1].here == nil, 'score sent with other fields')
		check(start.f_game == engineGame, 'start.f_game not restored')
		-- A ranked set (not a tournament one) sends nothing.
		rs = {active = true, kind = 'ranked', p1_wins = 1, p2_wins = 0}
		T.onlineSet = {id = 't1', set = 'W1-1', gen = 3}
		check(T.f_onlineScore() == false, 'ranked set score')
		T.onlineSet = nil
		-- A failing set restores start.f_game too.
		start.f_selectMode = function() error('the fight failed') end
		check(not pcall(T.f_playOnline, 't1', call, {}), 'error not passed on')
		check(start.f_game == engineGame, 'start.f_game not restored after an error')
	`)
}

// The board shows the live score of a set being played; the organiser's
// calls and the sets screen show it next to PLAYING.
func TestTournamentLiveScoreShown(t *testing.T) {
	runTournamentLua(t, tournamentBoardSample+`
		local tr = motif.lobby_info.tournament
		tr.board = {pagetime = 600, live = {visibleitems = 6}, next = {visibleitems = 6}, games = {text = '%d-%d'}}
		board.on_setups[1].games = {2, 1}
		board.on_setups[2].games = {1, 0}
		local rows = T.boardPages(board)[1].rows
		check(rows[1].games == '2-1', 'playing row: ' .. tostring(rows[1].games))
		check(rows[2].games == nil, 'a called row shows a score')
		check(rows[3].games == nil, 'a row with no score')
		check(T.gamesText(nil) == nil and T.gamesText({}) == nil, 'no games')
		-- The organiser's calls.
		tr.sets.state.text.playing = 'PLAYING'
		tr.organiser.row = {text = {call = '%s %s %s %s', upnext = 'UP NEXT', onsetups = 'ON THE SETUPS'}}
		local desk = {calls = {{set = 'W2-1', setup = {number = 1}, a = {name = 'ANNA'}, b = {name = 'BEN'}, state = 'playing', games = {2, 1}},
			{set = 'W2-2', online = true, a = {name = 'CAL'}, b = {name = 'DEE'}, state = 'playing'}}}
		local q = T.queueRows(desk)
		check(q[3].value == 'PLAYING 2-1', 'desk: ' .. tostring(q[3].value))
		check(q[4].value == 'PLAYING', 'desk without a score: ' .. tostring(q[4].value))
		-- The sets screen, from the board's rows.
		local view = {entrants = {{id = 'e1', name = 'ANNA'}, {id = 'e2', name = 'BEN'}},
			sets = {{id = 'W2-1', a = 'e1', b = 'e2', status = 'ready', round = {key = 'winners', n = 2}}}}
		local sr = T.setRows(view, 'all', board)
		check(sr[1].state == 'PLAYING 2-1', 'sets screen: ' .. tostring(sr[1].state))
	`)
}
