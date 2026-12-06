package main

import "testing"

// The lobby room's tournament chart (external/script/lobby.lua): a round
// robin or bracket lobby's lobby_state (tournament.schedule, .rounds,
// entrants as indices; ikemen_lobby.lua add_chart) as a tournament view
// for tournament_chart.lua, the chart screen, and the select title.

// lobbyChartStates: lobby_state payloads as the server sends them
// (through JSON), for players me, b, c, d and e.
const lobbyChartStates = `
names = {'ME', 'BEE', 'CEE', 'DEE', 'EVE'}
ids = {'me', 'b', 'c', 'd', 'e'}
-- A round robin of me, b, c, d: me beat b, c beat me (2 of 6 played),
-- me and d play now.
function rrState()
	return jsonRoundTrip({
		phase = 'playing', settings = {format = 'round_robin'}, members = {},
		current = {player1 = 'me', player2 = 'd', seq = 3},
		tournament = {started = true, finished = false, round = 1, match_index = 1,
			entrants = {'me', 'b', 'c', 'd'}, entrant_names = {'ME', 'BEE', 'CEE', 'DEE'},
			schedule_index = 3,
			schedule = {{a = 1, b = 2, winner = 1}, {a = 1, b = 3, winner = 3}, {a = 1, b = 4},
				{a = 2, b = 3}, {a = 2, b = 4}, {a = 3, b = 4}}},
	})
end
-- A bracket of five: round 1 (me-b, c-d, e's bye) is over, round 2's first
-- match (me-d) is being played.
function bracketState()
	return jsonRoundTrip({
		phase = 'playing', settings = {format = 'bracket'}, members = {},
		current = {player1 = 'me', player2 = 'd', seq = 3},
		tournament = {started = true, finished = false, round = 2, match_index = 1,
			entrants = ids, entrant_names = names,
			rounds = {{{a = 1, b = 2, winner = 1}, {a = 3, b = 4, winner = 4}, {a = 5, winner = 5}},
				{{a = 1, b = 4}, {a = 5}}}},
	})
end
function cellText(grid, i, j)
	return grid.rows[i].cells[j].kind .. ':' .. grid.rows[i].cells[j].text
end
`

// A round robin's view: one pool in entry order, results from the row's
// side, places by sets won, the match being played marked live.
func TestLobbyChartRoundRobin(t *testing.T) {
	runChartLua(t, lobbyChartStates+`
		local view, floor = lobby.f_chartView(rrState(), 'me')
		check(view ~= nil, 'no view')
		local pages = C.pages(view)
		check(#pages == 1 and pages[1].kind == 'pool' and pages[1].n == 1, 'pages')
		local grid = C.poolGrid(view, 1, {won = 'W', lost = 'L', pending = '-'}, floor)
		check(#grid.rows == 4 and grid.cols == 4, 'grid size')
		check(grid.rows[1].mine and grid.rows[1].name == 'ME', 'own row')
		check(cellText(grid, 1, 2) == 'win:W' and cellText(grid, 2, 1) == 'loss:L', 'me-b: ' .. cellText(grid, 1, 2))
		check(cellText(grid, 1, 3) == 'loss:L' and cellText(grid, 3, 1) == 'win:W', 'me-c')
		check(cellText(grid, 1, 4) == 'pending:-' and grid.rows[1].cells[4].live, 'me-d is played')
		check(cellText(grid, 2, 3) == 'pending:-' and grid.rows[2].cells[3].live == nil, 'b-c is not played yet')
		check(grid.rows[1].wins == 1 and grid.rows[1].losses == 1, 'my record')
		check(grid.rows[1].rank == 1 and grid.rows[3].rank == 1 and grid.rows[2].rank == 3, 'places ' ..
			tostring(grid.rows[1].rank) .. tostring(grid.rows[2].rank) .. tostring(grid.rows[3].rank))
		-- A skipped match is not played; a finished round robin's undecided
		-- matches neither.
		local s = rrState()
		s.tournament.schedule[6].skipped = true
		view = lobby.f_chartView(s, 'me')
		check(view.sets[6].status == 'dead' and view.sets[5].status == 'pending' and view.sets[3].status == 'ready', 'skipped')
		s.tournament.finished = true
		view = lobby.f_chartView(s, 'me')
		check(view.sets[3].status == 'dead' and view.state == 'finished', 'finished')
		-- Before a result, no places.
		s = rrState()
		s.tournament.schedule[1].winner = nil
		s.tournament.schedule[2].winner = nil
		grid = C.poolGrid(lobby.f_chartView(s, 'me'), 1, {}, nil)
		check(grid.rows[1].rank == nil, 'a place before any result')
	`)
}

// A bracket of five: rounds named from the last (QUARTER-FINALS, SEMI-
// FINALS, FINAL), the bye, winners followed to the next round's draw, the
// later rounds empty, the match being played live.
func TestLobbyChartBracket(t *testing.T) {
	runChartLua(t, lobbyChartStates+`
		motif.lobby_info.tournament.round.text.quarters = 'QUARTERS'
		motif.lobby_info.tournament.round.text.semis = 'SEMIS'
		motif.lobby_info.tournament.round.text.final = 'FINAL'
		local view, floor = lobby.f_chartView(bracketState(), 'me')
		check(view ~= nil, 'no view')
		local pages = C.pages(view)
		check(#pages == 1 and pages[1].kind == 'bracket', 'pages')
		local txt = {round = lobby.f_roundText, bye = 'BYE', tbd = ''}
		local l = C.bracketLayout(view, pages[1], {w = 64, h = 15, gx = 12, gy = 4}, floor, txt)
		check(#l.cols == 3 and #l.cols[1].boxes == 3 and #l.cols[2].boxes == 2 and #l.cols[3].boxes == 1, 'columns')
		check(l.cols[1].header == 'QUARTERS' and l.cols[2].header == 'SEMIS' and l.cols[3].header == 'FINAL',
			'headers ' .. l.cols[1].header .. ' ' .. l.cols[2].header .. ' ' .. l.cols[3].header)
		local bye = l.byId['W1-3']
		check(bye.slots.a.text == 'EVE' and bye.slots.a.win and bye.slots.b.text == 'BYE' and bye.state == 'done', 'bye')
		check(l.byId['W1-1'].state == 'done' and l.byId['W1-1'].slots.a.win and l.byId['W1-1'].mine, 'my win')
		-- c-d's winner d went to slot b of W2-1; e's bye to W2-2.
		check(view.sets[2].next == 'W2-1' and view.sets[2].next_slot == 'b', 'd followed')
		check(view.sets[3].next == 'W2-2' and view.sets[3].next_slot == 'a', 'e followed')
		check(l.byId['W2-1'].state == 'live' and l.byId['W2-1'].slots.b.text == 'DEE', 'live: ' .. l.byId['W2-1'].state)
		check(l.byId['W3-1'].state == 'pending' and l.byId['W3-1'].slots.a.text == '', 'final not drawn yet')
		-- Every match but the final has an elbow; my winning path is mine.
		check(#l.elbows == 5, 'elbows ' .. #l.elbows)
		local selfs = 0
		for _, e in ipairs(l.elbows) do
			if e.self then selfs = selfs + 1 end
		end
		check(selfs == 1, 'own path ' .. selfs)
		check(C.firstSelection(l, view) == 'W2-1', 'first selection')
		-- Both entrants of a match left: not played.
		local s = bracketState()
		s.tournament.rounds[1][2].winner = nil
		view = lobby.f_chartView(s, 'me')
		check(view.sets[2].status == 'dead' and view.sets[2].next == 'W2-1', 'both left')
	`)
}

// An older server (no schedule, no rounds) gives no chart and no menu item;
// a queue lobby neither; the select title still names a bracket's round
// from its entrants.
func TestLobbyChartOldServer(t *testing.T) {
	runChartLua(t, lobbyChartStates+`
		tournament = T
		local s = bracketState()
		s.tournament.rounds, s.tournament.entrant_names = nil, nil
		check(lobby.f_chartView(s, 'me') == nil, 'a chart without rounds')
		L.state = s
		check(not lobby.f_chartAvailable(), 'offered without rounds')
		s = rrState()
		s.tournament.schedule, s.tournament.schedule_index = nil, nil
		check(lobby.f_chartView(s, 'me') == nil, 'a chart without a schedule')
		L.state = s
		check(not lobby.f_chartAvailable(), 'offered without a schedule')
		L.state = {settings = {format = 'queue'}, members = {}}
		check(not lobby.f_chartAvailable() and lobby.f_chartView(L.state, 'me') == nil, 'a queue lobby')
		L.state = bracketState()
		check(lobby.f_chartAvailable(), 'not offered')
		tournament = nil
		check(not lobby.f_chartAvailable(), 'offered without the tournament screens')

		motif.lobby_info.room.selecttitle = {text = {bracket = '%s', roundrobin = 'MATCH %d OF %d'}}
		motif.lobby_info.tournament.round.text.semis = 'SEMI-FINALS'
		check(lobby.f_selectTitleText(bracketState()) == 'SEMI-FINALS', 'bracket title ' .. tostring(lobby.f_selectTitleText(bracketState())))
		check(lobby.f_selectTitleText(rrState()) == 'MATCH 3 OF 6', 'round robin title')
		s = bracketState()
		s.tournament.rounds = nil
		check(lobby.f_selectTitleText(s) == 'SEMI-FINALS', 'an older server: from the entrants')
		s = rrState()
		s.tournament.schedule_index = nil
		check(lobby.f_selectTitleText(s) == nil, 'an older round robin')
		check(lobby.f_selectTitleText({settings = {format = 'queue'}}) == nil, 'a queue lobby')
		-- Round names count back from the final: 2 entrants play the final,
		-- 8 or 6 play quarter-finals first, 9 a ROUND 1.
		local function first(n)
			local e = {}
			for i = 1, n do e[i] = 'p' .. i end
			return lobby.f_roundInfo(1, #lobby.f_bracketCounts({entrants = e})).key
		end
		check(first(2) == 'final' and first(3) == 'semis' and first(6) == 'quarters' and first(8) == 'quarters' and first(9) == 'round',
			'first rounds ' .. first(2) .. first(3) .. first(6) .. first(8) .. first(9))
	`)
}

// The chart screen: it opens on the match being played, down steps to the
// next box, the screen follows the lobby (a result), it closes when tick
// says so (this player's match, the room closing) and on cancel.
func TestLobbyChartScreen(t *testing.T) {
	runChartLua(t, tournamentBracketMotif+lobbyChartStates+`
		tournament = T
		motif.lobby_info.room.menu = {next = {key = {'D'}}, previous = {key = {'U'}}, done = {key = {'a'}}, cancel = {key = {'m'}}}
		L.state = bracketState()
		local frames = {}
		frameNo = 0
		local stop = false
		onFrame = {
			[20] = function() frames.first = drawn.sel; inputs['-1:D'] = true end,
			[24] = function() frames.down = drawn.sel
				local s = bracketState()
				s.tournament.rounds[2][1].winner = 1
				s.tournament.match_index = 2
				s.current = nil
				L.state = s
			end,
			[28] = function() frames.after = drawn.sel; frames.state = drawn.layoutState end,
			[30] = function() stop = true end,
		}
		local layoutOf = T.drawChart
		T.drawChart = function(ch, cam, sel, gsel, pageText)
			layoutOf(ch, cam, sel, gsel, pageText)
			drawn.layoutState = ch.layout and ch.layout.byId['W2-1'] and ch.layout.byId['W2-1'].state
			drawn.pageText = pageText
		end
		lobby.f_chart(function() return stop end)
		check(frameNo >= 30 and frameNo < 33, 'tick did not close it: ' .. frameNo)
		check(frames.first == 'W2-1', 'first ' .. tostring(frames.first))
		check(frames.down == 'W2-2', 'down ' .. tostring(frames.down))
		check(frames.after == 'W2-2' and frames.state == 'done', 'after the result: ' .. tostring(frames.after) .. ' ' .. tostring(frames.state))
		check(drawn.pageText == '', 'the tournament page name drawn')

		-- A round robin's grid; cancel leaves.
		L.state = rrState()
		frameNo = 0
		onFrame = {
			[20] = function() frames.cell = drawn.gsel; inputs['-1:m'] = true end,
		}
		lobby.f_chart(function() return false end)
		check(frameNo >= 20 and frameNo < 23, 'cancel did not leave: ' .. frameNo)
		check(frames.cell.row == 1 and frames.cell.col == 4, 'first cell ' .. frames.cell.row .. ',' .. frames.cell.col)
	`)
}

// A tournament lobby's match sets the select title to its round, shrunk to
// fit; another lobby's keeps the screenpack's netplaylobby title.
func TestLobbySetupMatchTitle(t *testing.T) {
	runChartLua(t, lobbyChartStates+`
		motif.select_info = {title = {TextSpriteData = 'title', text = {netplaylobby = 'ONLINE LOBBY'}}}
		motif.lobby_info.room.selecttitle = {text = {bracket = '%s', roundrobin = 'MATCH %d OF %d'}}
		motif.lobby_info.tournament.round.text.semis = 'SEMI-FINALS'
		local title, fitted = nil, 0
		textImgSetText = function(ts, text) title = text end
		textImgFitWidth = function(ts) fitted = fitted + 1 return 1 end
		setGameMode = function() end
		setHomeTeam = function() end
		main.cpuSide, main.motif, main.orderSelect = {}, {}, {}
		main.teamMenu, main.matchWins, main.selectMenu = {{}, {}}, {}, {}
		L.state = bracketState()
		lobby.f_setupMatch({stage = 'select', teams = 'any'})
		check(title == 'SEMI-FINALS' and fitted == 1, 'bracket: ' .. tostring(title) .. ' ' .. fitted)
		L.state = rrState()
		lobby.f_setupMatch({stage = 'select', teams = 'any'})
		check(title == 'MATCH 3 OF 6' and fitted == 2, 'round robin: ' .. tostring(title))
		L.state = {settings = {format = 'queue'}, members = {}}
		lobby.f_setupMatch({stage = 'select', teams = 'any'})
		check(title == 'ONLINE LOBBY' and fitted == 2, 'queue: ' .. tostring(title))
	`)
}

// The default screenpack has the room chart's menu item and texts, and the
// tournament lobby select titles.
func TestLobbyChartDefaults(t *testing.T) {
	r := defaultLobbyInfo(t).Room
	if r.Menu.Itemname["chart"] == "" || r.Menu.Valuename["roundrobin"] == "" {
		t.Errorf("room.menu chart item %q, valuename.roundrobin %q", r.Menu.Itemname["chart"], r.Menu.Valuename["roundrobin"])
	}
	for _, key := range []string{"bracket", "roundrobin"} {
		if r.Chart.Title.Text[key] == "" || r.Chart.Status.Text[key] == "" || r.SelectTitle.Text[key] == "" {
			t.Errorf("room.chart.title/status or room.selecttitle text.%s is missing", key)
		}
	}
	if r.Chart.Status.Text["finished"] == "" {
		t.Error("room.chart.status.text.finished is missing")
	}
}

// The room menu offers BRACKET (ROUND ROBIN in a round robin) once the
// lobby sends a chart, and its confirm leaves the chart request for the
// room loop.
func TestLobbyChartMenuItem(t *testing.T) {
	runChartLua(t, lobbyChartStates+`
		tournament = T
		main.f_menuCommonCalc = function(items, item, posY, moveTxt) return posY, moveTxt, item end
		fadeActive = function() return false end
		local menu = {itemname_order = {'ready', 'chart', 'leave'},
			itemname = {ready = 'READY', chart = 'BRACKET', leave = 'LEAVE'}, valuename = {roundrobin = 'ROUND ROBIN'},
			window = {visibleitems = 8}, next = {key = {'D'}}, previous = {key = {'U'}}, done = {key = {'a'}}, cancel = {key = {'m'}}}
		motif.lobby_info.room.menu = menu
		motif.lobby_info.room.playermenu = menu
		local function names(rs)
			local out = {}
			for _, it in ipairs(rs.m.items) do table.insert(out, it.displayname) end
			return table.concat(out, ' ')
		end
		-- Watching: a bracket match of others.
		local s = bracketState()
		s.current = {player1 = 'b', player2 = 'd', seq = 3}
		setState(s)
		local rs = lobby.newRoomState()
		rs.guard = 0
		lobby.roomTick(rs)
		check(names(rs) == 'READY BRACKET LEAVE', 'bracket menu: ' .. names(rs))
		rs.m.item = 2
		inputs['-1:a'] = true
		lobby.roomTick(rs)
		check(rs.request ~= nil and rs.request.kind == 'chart', 'no chart request')

		s = rrState()
		s.current = {player1 = 'b', player2 = 'd', seq = 3}
		setState(s)
		rs = lobby.newRoomState()
		rs.guard = 0
		lobby.roomTick(rs)
		check(names(rs) == 'READY ROUND ROBIN LEAVE', 'round robin menu: ' .. names(rs))

		-- An older server: no item.
		s.tournament.schedule = nil
		setState(s)
		lobby.roomTick(rs)
		check(names(rs) == 'READY LEAVE', 'older server menu: ' .. names(rs))
	`)
}
