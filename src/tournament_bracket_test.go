package main

import "testing"

// The bracket screen (T.f_bracket), driven frame by frame over real views
// from the tournament core (runChartLua's prelude).

// tournamentBracketMotif: the screen's elements, with the numbers the
// screen computes with set (auto() answers a table for anything else, and
// draws nothing). drawn records what T.drawChart drew last: the page's
// kind and pool, the selected box or cell. setActions records the sets an
// organiser's confirm opened (T.f_setActions stubbed).
const tournamentBracketMotif = `
local tr = motif.lobby_info.tournament
tr.bracket = auto()
tr.bracket.window, tr.bracket.margin = {6, 26, 313, 214}, {4, 12}
tr.bracket.size, tr.bracket.spacing, tr.bracket.linewidth = {64, 15}, {12, 4}, 1
tr.bracket.left, tr.bracket.right = {key = {'L'}}, {key = {'R'}}
tr.bracket.bye, tr.bracket.tbd, tr.bracket.from = {text = 'BYE'}, {text = ''}, {text = 'LOSER %s'}
tr.bracket.dq, tr.bracket.noshow = {text = 'DQ'}, {text = 'NS'}
tr.pools = auto()
tr.pools.window, tr.pools.margin, tr.pools.namewidth, tr.pools.cell = {6, 26, 313, 214}, {0, 12}, 70, {size = {22, 12}}
for k, v in pairs({win = '%d-%d', loss = '%d-%d', pending = '-', won = 'W', lost = 'L', bye = 'BYE', swisswin = 'W%d', swissloss = 'L%d'}) do
	tr.pools[k] = {text = v}
end
tr.board = auto()
tr.board.pagetime, tr.board.bracketpages = 600, 3
tr.board.live.visibleitems, tr.board.next.visibleitems = 6, 6
online.f_ensureConnected = function() return true end
drawn = nil
local drawChart = T.drawChart
T.drawChart = function(ch, cam, sel, gsel)
	drawn = {page = ch.page and ch.page.kind, n = ch.page and ch.page.n, sel = sel, gsel = gsel, cam = cam}
	return drawChart(ch, cam, sel, gsel)
end
setActions = {}
T.f_setActions = function(id, view, s)
	table.insert(setActions, s.id)
	return nil
end
-- floorAnswer: what the board's floor answers; viewAnswer: get's.
floorAnswer = {on_setups = {}, since = 'f1'}
viewAnswer = nil
autoReply = function(id, p)
	if id == 'ikemen_tournament_floor' then
		return floorAnswer
	elseif id == 'ikemen_tournament_get' then
		return viewAnswer or {unchanged = true, since = p.since}
	end
	return {}
end
function entrantOf(t, name)
	for _, e in ipairs(t.entrants) do
		if e.name == name then return e.id end
	end
end
`

// An organiser's screen: right follows the bracket, left goes back to the
// feeder, a held down repeats after 20 frames every 4, confirm opens the
// highlighted set's actions, cancel leaves.
func TestTournamentBracketScreenOrganiser(t *testing.T) {
	runChartLua(t, tournamentBracketMotif+`
		local tt = started('single', 32)
		local v = viewOf(tt, true, nil)
		local frames = {}
		frameNo = 0
		onFrame = {
			[20] = function() frames.first = drawn.sel; inputs['-1:R'] = true end,
			[26] = function() frames.right = drawn.sel; inputs['-1:a'] = true end,
			[50] = function() inputs['-1:L'] = true end,
			[56] = function() frames.left = drawn.sel; inputs['-1:D'] = true; held['-1:D'] = 56 end,
			[70] = function() frames.early = drawn.sel end,
			[85] = function() held['-1:D'] = nil; frames.held = drawn.sel end,
			[90] = function() inputs['-1:a'] = true end,
			[110] = function() inputs['-1:s'] = true end,
			[116] = function() frames.extra = drawn.sel end,
			[120] = function() inputs['-1:m'] = true end,
		}
		local r = T.f_bracket('t1', v, nil)
		check(r == nil and frameNo >= 120 and frameNo < 125, 'cancel did not leave: ' .. frameNo)
		check(drawn.page == 'bracket', 'page ' .. tostring(drawn.page))
		check(frames.first == 'W1-1', 'first selection ' .. tostring(frames.first))
		check(frames.right == 'W2-1', 'right: ' .. tostring(frames.right))
		check(frames.left == 'W1-1', 'left: ' .. tostring(frames.left))
		check(frames.early == 'W1-2', 'held 14 frames: ' .. tostring(frames.early))
		check(frames.held == 'W1-5', 'held down repeats: ' .. tostring(frames.held))
		check(frames.extra == 'W1-5', 'one page: extra moved ' .. tostring(frames.extra))
		check(table.concat(setActions, ' ') == 'W2-1 W1-5', 'set actions: ' .. table.concat(setActions, ' '))
		-- The screen polled the board's floor.
		local floors = 0
		for _, c in ipairs(rpcs) do
			if c.id == 'ikemen_tournament_floor' then
				floors = floors + 1
				check(c.payload.as == 'board' and c.payload.id == 't1', 'floor as board')
			end
		end
		check(floors >= 1, 'no floor poll')
	`)
}

// A player in double elimination: the screen opens on the losers' page at
// their set; the extra key turns the pages round; confirm goes back.
// Their set called (a set of theirs on a setup, or the called
// notification) takes them back to the event screen, which shows it; a
// call they had already seen does not.
func TestTournamentBracketScreenPlayer(t *testing.T) {
	runChartLua(t, tournamentBracketMotif+`
		local tt = started('double', 8)
		playUntil(tt, function(t)
			for _, s in ipairs(t.sets) do
				if s.round == 1 and s.bracket == 'W' and s.status ~= 'done' then return false end
			end
			return true
		end)
		local p8 = entrantOf(tt, 'P8')
		local v = viewOf(tt, false, p8)
		local mine
		for _, s in ipairs(v.sets) do
			if s.bracket == 'L' and (s.a == p8 or s.b == p8) then mine = s.id end
		end
		check(mine ~= nil, 'no losers set for P8')
		local pages = {}
		frameNo = 0
		onFrame = {
			[20] = function() pages[1] = drawn.page; frames = drawn.sel; inputs['-1:s'] = true end,
			[26] = function() pages[2] = drawn.page; inputs['-1:s'] = true end,
			[32] = function() pages[3] = drawn.page; inputs['-1:s'] = true end,
			[38] = function() pages[4] = drawn.page; inputs['-1:a'] = true end,
		}
		check(T.f_bracket('t1', v, nil) == nil and frameNo < 45, 'confirm did not go back: ' .. frameNo)
		check(frames == mine, 'selection ' .. tostring(frames) .. ', want ' .. mine)
		check(table.concat(pages, ' ') == 'losers finals winners losers', 'pages ' .. table.concat(pages, ' '))
		check(#setActions == 0, 'a player opened set actions')
		-- Called: the board's floor shows P8's set on a setup.
		frameNo = 0
		onFrame = {
			[30] = function()
				floorAnswer = {on_setups = {{set = mine, number = 2, state = 'called'}}, since = 'f2'}
				T.nudge['t1'] = true
			end,
			[200] = function() inputs['-1:m'] = true end,
		}
		check(T.f_bracket('t1', v, nil) == 'called' and frameNo < 40, 'call on a setup: ' .. frameNo)
		-- The same call, already seen on the event screen: the screen stays.
		frameNo = 0
		onFrame = {[60] = function() inputs['-1:m'] = true end}
		check(T.f_bracket('t1', v, {call = {set = mine}}) == nil and frameNo >= 60, 'a known call left the screen: ' .. frameNo)
		-- The notification: back at once, and the notice is left for the
		-- event screen.
		floorAnswer = {on_setups = {}, since = 'f3'}
		frameNo = 0
		onFrame = {
			[25] = function() handlers.notification('notification', {payload = {subject = 'ikemen_tournament_called', content = {id = 't1', set = mine}}}) end,
			[200] = function() inputs['-1:m'] = true end,
		}
		check(T.f_bracket('t1', v, nil) == 'called' and frameNo < 30, 'notice: ' .. frameNo)
		check(T.notice ~= nil and T.notice.subject == 'ikemen_tournament_called', 'the notice was taken')
		T.notice = nil
	`)
}

// Organisers' confirm does nothing on the draw preview, a bye or a pool
// grid's diagonal; it opens a pool cell's set. Pools open on the player's
// pool, and down moves along the rows.
func TestTournamentBracketScreenNoActions(t *testing.T) {
	runChartLua(t, tournamentBracketMotif+`
		-- The draw preview (open, bracket draft): nothing to act on.
		local tt = make('single', 6)
		must(core.place(tt))
		local v = viewOf(tt, true, nil)
		check(v.state == 'open' and C.pages(v)[1] ~= nil and C.pages(v)[1].kind == 'preview', 'no preview page')
		frameNo = 0
		onFrame = {[20] = function() inputs['-1:a'] = true end, [40] = function() inputs['-1:m'] = true end}
		T.f_bracket('t1', v, nil)
		check(drawn.page == 'preview' and #setActions == 0, 'preview: ' .. #setActions)
		-- A bye (5 players in a bracket of 8): W1-1 is P1's bye.
		tt = started('single', 5)
		v = viewOf(tt, true, nil)
		local bye
		for _, s in ipairs(v.sets) do
			if s.kind == 'bye' and bye == nil then bye = s.id end
		end
		check(bye == 'W1-1', 'bye ' .. tostring(bye))
		frameNo = 0
		onFrame = {
			[15] = function() inputs['-1:U'] = true end,
			[20] = function() frames = drawn.sel; inputs['-1:a'] = true end,
			[40] = function() inputs['-1:m'] = true end,
		}
		T.f_bracket('t1', v, nil)
		check(frames == 'W1-1' and #setActions == 0, 'bye: ' .. tostring(frames) .. ' ' .. #setActions)
		-- Pools: the player's pool; the diagonal does nothing, a cell opens
		-- its set.
		tt = started('pools', 12, {pools = 2})
		local you = viewOf(tt, true, nil).pools[2][3]
		v = viewOf(tt, true, you)
		check(you ~= nil and v.pools[2][3] == you, 'pool member')
		local cells = {}
		frameNo = 0
		onFrame = {
			[20] = function()
				cells[1] = drawn.page .. drawn.n .. ':' .. drawn.gsel.row .. ',' .. drawn.gsel.col
				inputs['-1:R'] = true
			end,
			[26] = function() cells[2] = drawn.gsel.row .. ',' .. drawn.gsel.col; inputs['-1:R'] = true end,
			[32] = function() cells[3] = drawn.gsel.row .. ',' .. drawn.gsel.col; inputs['-1:a'] = true end,
			[50] = function() inputs['-1:D'] = true end,
			[56] = function() cells[4] = drawn.gsel.row .. ',' .. drawn.gsel.col; inputs['-1:a'] = true end,
			[80] = function() inputs['-1:m'] = true end,
		}
		T.f_bracket('t1', v, nil)
		-- Row 3, its first set to play (column 1); right to 2, right to 3
		-- (the diagonal: nothing), down to row 4 (P4 vs P3's set).
		check(table.concat(cells, ' ') == 'pool2:3,1 3,2 3,3 4,3', 'cells ' .. table.concat(cells, ' '))
		check(#setActions == 1, 'pool actions: ' .. table.concat(setActions, ' '))
		local s = C.poolGrid(v, 2, TXT).rows[4].cells[3].set
		check(setActions[1] == s, 'cell set ' .. tostring(setActions[1]) .. ', want ' .. tostring(s))
	`)
}
