package main

import "testing"

// A sample board answer (ikemen_tournament_floor as board).
const tournamentBoardSample = `
board = {
	name = 'FRIDAY', state = 'running', phase = 'bracket', since = 'v1',
	on_setups = {
		{number = 1, name = '', set = 'W2-1', round = {key = 'winners', n = 2}, a = {name = 'ANNA'}, b = {name = 'BEN'}, state = 'playing', waited = 300},
		{number = 2, name = 'STREAM', stream = true, set = 'W2-2', round = {key = 'winners', n = 2}, a = {name = 'CARL'}, b = {name = 'DORA'}, state = 'called', waited = 130},
		{number = 3, name = '', set = 'L1-1', round = {key = 'losers', n = 1}, a = {name = 'EVE'}, b = {name = 'FINN'}, state = 'called', waited = 10},
	},
	up_next = {
		{set = 'W2-3', round = {key = 'winners', n = 2}, a = {name = 'GUS'}, b = {name = 'HAL'}},
		{set = 'L1-2', round = {key = 'losers', n = 1}, a = {name = 'IDA'}, b = {name = 'JO'}},
	},
	recent = {
		{set = 'W1-1', round = {key = 'winners', n = 1}, a = {name = 'ANNA'}, b = {name = 'KIM'}, winner = 'a', scores = {2, 0}, setup = {number = 1, name = ''}},
		{set = 'W1-2', round = {key = 'winners', n = 1}, a = {name = 'LEO'}, b = {name = 'BEN'}, winner = 'b'},
	},
}
`

// The board's pages: the setups (two pages when they do not fit) with up
// next, recent results, standings when the answer has them, and one empty
// page for an empty board.
func TestTournamentBoardPages(t *testing.T) {
	runTournamentLua(t, tournamentBoardSample+`
		motif.lobby_info.tournament.board = {pagetime = 600, live = {visibleitems = 6}, next = {visibleitems = 6}}
		motif.lobby_info.tournament.round.text.losers = 'LOSERS ROUND %d'
		local pages = T.boardPages(board, {live = 2, next = 1})
		check(#pages == 3, 'pages: ' .. #pages)
		check(pages[1].kind == 'live' and #pages[1].rows == 2 and pages[2].kind == 'live' and #pages[2].rows == 1, 'live pages')
		check(pages[3].kind == 'recent' and #pages[3].rows == 2, 'recent page')
		local r = pages[1].rows[1]
		check(r.setup == 'SETUP 1' and r.p1 == 'ANNA' and r.p2 == 'BEN' and r.round == 'WINNERS ROUND 2' and r.state == 'playing', 'live row')
		check(pages[1].rows[2].setup == 'STREAM' and pages[1].rows[2].stream, 'named setup')
		check(pages[2].rows[1].round == 'LOSERS ROUND 1', 'losers round')
		check(#pages[1].next == 1 and pages[1].next[1].p1 == 'GUS' and pages[2].next[1].p2 == 'HAL', 'up next on every live page')
		local rr = pages[3].rows
		check(rr[1].scores[1] == 2 and rr[1].winner == 'ANNA', 'recent with scores')
		check(rr[2].scores == nil and rr[2].winner == 'BEN', 'recent without scores')
		-- Standings when the answer has them; the screenpack's row counts by default.
		board.standings = {{place = 1, name = 'ANNA', tag = '0042'}, {place = 2, name = 'BEN', tag = '1234'}}
		pages = T.boardPages(board)
		check(#pages == 3 and pages[1].kind == 'live' and #pages[1].rows == 3 and pages[3].kind == 'standings', 'default pages')
		check(pages[3].rows[1].name == 'ANNA' and pages[3].rows[2].place == 2 and pages[3].rows[1].tag == '0042', 'standings rows')
		-- Nothing at all: one empty page.
		pages = T.boardPages({on_setups = {}, up_next = {}, recent = {}})
		check(#pages == 1 and pages[1].kind == 'empty', 'empty board')
		-- Only up next: a live page without setups.
		pages = T.boardPages({up_next = board.up_next})
		check(#pages == 1 and pages[1].kind == 'live' and #pages[1].rows == 0 and #pages[1].next == 2, 'up next only')
	`)
}

// lastRPC(id) is the index of the last call of ikemen_tournament_<id>;
// replyLast(id, answer) answers it. The board polls two RPCs (floor, and
// get for its bracket pages), so tests find calls by id, not by index.
const tournamentLastRPC = `
function lastRPC(id)
	local found = nil
	for i, r in ipairs(rpcs) do
		if r.id == 'ikemen_tournament_' .. id then
			found = i
		end
	end
	return found
end
function countRPC(id)
	local n = 0
	for _, r in ipairs(rpcs) do
		if r.id == 'ikemen_tournament_' .. id then
			n = n + 1
		end
	end
	return n
end
function replyLast(id, answer, err, code)
	reply(must(lastRPC(id), 'no ' .. id .. ' call'), answer, err, code)
end
function must(v, msg)
	if v == nil then error(tostring(msg), 2) end
	return v
end
`

// The board polls as board (and the event, for its bracket pages); an
// unchanged answer keeps the pages drawn, a changed one builds them again;
// pages turn every pagetime frames and with the extra key. With
// bracketpages 0 it does not ask for the event at all.
func TestTournamentBoardKeepsUnchanged(t *testing.T) {
	runTournamentLua(t, tournamentBoardSample+tournamentLastRPC+`
		motif.lobby_info.tournament.board = {pagetime = 3, bracketpages = 3, live = {visibleitems = 6}, next = {visibleitems = 6}}
		local b = T.newBoard('t1')
		T.boardTick(b, 0)
		local f = must(lastRPC('floor'), 'no floor poll')
		check(rpcs[f].payload.as == 'board' and rpcs[f].payload.id == 't1', 'board poll')
		local g = must(lastRPC('get'), 'no get poll')
		check(rpcs[g].payload.id == 't1', 'get poll')
		replyLast('floor', board)
		T.boardTick(b, 1)
		local drawn = b.pages
		check(#drawn == 2 and drawn[1].kind == 'live', 'pages from the answer')
		T.boardTick(b, T.pollSeconds.board + 1)
		check(countRPC('floor') == 2 and rpcs[lastRPC('floor')].payload.since == 'v1', 'since')
		replyLast('floor', {unchanged = true, since = 'v1'})
		T.boardTick(b, T.pollSeconds.board + 2)
		check(b.pages == drawn and b.poller.data.name == 'FRIDAY', 'unchanged answer dropped the pages')
		-- Page turns: pagetime 3 frames (four ticks so far).
		check(b.page == 2, 'page after 3 frames: ' .. b.page)
		T.boardTurn(b)
		check(b.page == 1 and b.frames == 0, 'extra key turn')
		-- A changed answer with fewer pages keeps the page in range.
		b.page = 2
		T.boardTick(b, 2 * T.pollSeconds.board + 3)
		replyLast('floor', {on_setups = {}, up_next = {}, recent = {}, since = 'v2'})
		T.boardTick(b, 2 * T.pollSeconds.board + 4)
		check(#b.pages == 1 and b.page == 1 and b.pages[1].kind == 'empty', 'changed answer')
		-- The get poll runs every pollSeconds.board, not faster.
		local gets = countRPC('get')
		check(gets >= 1 and gets <= 4, 'gets: ' .. gets)
		-- bracketpages 0: no get at all.
		rpcs = {}
		motif.lobby_info.tournament.board.bracketpages = 0
		b = T.newBoard('t1')
		for i = 0, 3 * T.pollSeconds.board do
			T.boardTick(b, i)
			if lastRPC('floor') then replyLast('floor', board) end
		end
		check(lastRPC('get') == nil and b.view == nil, 'bracketpages 0 asked for the event')
	`)
}

// The board screen draws its pages (turning every 20 frames) and leaves
// with cancel.
func TestTournamentBoardScreen(t *testing.T) {
	runTournamentLua(t, tournamentBoardSample+tournamentLastRPC+`
		local bd = auto()
		bd.pagetime = 20
		bd.live.pos, bd.live.spacing, bd.live.row, bd.live.visibleitems = {14, 50}, {0, 16}, {}, 2
		bd.next.pos, bd.next.spacing, bd.next.visibleitems = {14, 164}, {0, 11}, 6
		bd.recent.pos, bd.standings.pos = {14, 50}, {14, 50}
		motif.lobby_info.tournament.board = bd
		board.standings = {{place = 1, name = 'ANNA', tag = '0042'}}
		autoReply = function() return board end
		frameNo = 0
		tick = function()
			if frameNo == 200 then
				inputs['-1:m'] = true
			end
		end
		T.f_board('t1')
		tick = nil
		check(frameNo >= 200 and frameNo < 260, 'cancel did not leave: ' .. frameNo)
		check(rpcs[must(lastRPC('floor'), 'no floor poll')].payload.as == 'board', 'board poll')
	`)
}
