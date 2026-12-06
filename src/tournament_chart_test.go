package main

import (
	"bytes"
	"encoding/json"
	"os"
	"testing"

	lua "github.com/yuin/gopher-lua"
)

// The tournament charts (external/script/tournament_chart.lua): bracket
// layouts, pool and Swiss grids, navigation and cameras, from real views
// made by the tournament core (ikemen_tournament_core.lua) and passed
// through JSON, as the get RPC sends them.

const tournamentChartSetup = `
core = dofile('../nakama/modules/ikemen_tournament_core.lua')
C = require('external.script.tournament_chart')

function must(v, msg)
	if v == nil then error(tostring(msg), 2) end
	return v
end

-- make: a tournament of n entrants P1..Pn (the better seed first).
function make(format, n, options)
	local t = must(core.new({id = 't1', name = 'Cup', format = format, options = options or {}}))
	for i = 1, n do
		must(core.add_entrant(t, {name = 'P' .. i}))
	end
	return t
end

function started(format, n, options)
	local t = make(format, n, options)
	must(core.start(t))
	return t
end

-- viewOf: the view a client gets (through JSON), with you set as the RPC
-- does.
function viewOf(t, organiser, you, opts)
	local v = jsonRoundTrip(core.view(t, organiser, opts))
	v.you = you
	return v
end

function readySets(t)
	local out = {}
	for _, s in ipairs(t.sets) do
		if s.status == 'ready' then out[#out + 1] = s end
	end
	return out
end

function seedOf(t, id) return core.find_entrant(t, id).final_seed end

-- playUntil reports ready sets (the better seed wins, or pick(t, s)) until
-- stop(t) holds or nothing is ready.
function playUntil(t, stop, pick, scores)
	pick = pick or function(t, s) return seedOf(t, s.a) < seedOf(t, s.b) and s.a or s.b end
	for _ = 1, 5000 do
		if stop and stop(t) then return t end
		local list = readySets(t)
		if #list == 0 then return t end
		local s = list[1]
		local w = pick(t, s)
		local result = {winner = w}
		if scores then result.scores = scores(t, s, w) end
		must(core.report(t, s.id, result))
	end
	return t
end

function setOf(t, id) return core.find_set(t, id) end

G = {w = 64, h = 15, gx = 12, gy = 4}
UNIT = G.h + G.gy
TXT = {
	round = function(ri) return type(ri) == 'table' and (tostring(ri.key) .. ':' .. tostring(ri.n)) or '' end,
	hidden = function() return '???' end,
	setup = function(c) return 'SETUP ' .. tostring(c.number) end,
	bye = 'BYE', tbd = '', from = 'LOSER %s', dq = 'DQ', noshow = 'NS', dead = 'NOT PLAYED',
	win = '%d-%d', loss = '%d-%d', won = 'W', lost = 'L', pending = '-', swisswin = 'W%d', swissloss = 'L%d',
}

function pageKinds(pages)
	local out = {}
	for _, p in ipairs(pages) do out[#out + 1] = p.kind .. (p.n and tostring(p.n) or '') end
	return table.concat(out, ' ')
end

function pageOf(pages, kind)
	for _, p in ipairs(pages) do if p.kind == kind then return p end end
end

-- The closed form of a box's top: centre (m - 0.5) * 2^k * unit.
function topFor(m, k)
	return math.floor((m - 0.5) * 2 ^ k * UNIT - G.h / 2)
end
`

// runChartLua runs body over the tournament harness with jsonRoundTrip(v):
// v encoded to JSON and decoded again, as the server sends it.
func runChartLua(t *testing.T, body string) {
	t.Helper()
	for _, path := range []string{"../external/script/lobby.lua", "../external/script/tournament.lua",
		"../external/script/tournament_chart.lua", "../nakama/modules/ikemen_tournament_core.lua"} {
		if _, err := os.Stat(path); err != nil {
			t.Skip(err)
		}
	}
	l := lua.NewState()
	defer l.Close()
	l.SetGlobal("jsonRoundTrip", l.NewFunction(func(l *lua.LState) int {
		v, err := luaToJsonValue(l.Get(1), nil)
		if err != nil {
			l.RaiseError("jsonRoundTrip: %v", err)
		}
		b, err := json.Marshal(v)
		if err != nil {
			l.RaiseError("jsonRoundTrip: %v", err)
		}
		back, err := jsonToLuaValue(l, bytes.NewReader(b))
		if err != nil {
			l.RaiseError("jsonRoundTrip: %v", err)
		}
		l.Push(back)
		return 1
	}))
	if err := l.DoString(lobbyLuaStubs + lobbyLuaNakama + tournamentLuaSetup + tournamentChartSetup + body); err != nil {
		t.Fatal(err)
	}
}

// Single elimination with 8 entrants: three columns of 4, 2 and 1 sets,
// each later set centred on its feeders, an elbow per set but the final,
// and round names as column headers.
func TestTournamentChartSingle8(t *testing.T) {
	runChartLua(t, `
		local tt = started('single', 8)
		local v = viewOf(tt, false, nil)
		local pages = C.pages(v)
		check(pageKinds(pages) == 'bracket', 'pages: ' .. pageKinds(pages))
		check(C.firstPage(v, pages) == 1, 'first page')
		local L = C.bracketLayout(v, pages[1], G, nil, TXT)
		check(#L.cols == 3, 'cols ' .. #L.cols)
		check(#L.cols[1].boxes == 4 and #L.cols[2].boxes == 2 and #L.cols[3].boxes == 1, 'column sizes')
		local b11, b12, b21 = L.byId['W1-1'], L.byId['W1-2'], L.byId['W2-1']
		check(b21.y == math.floor((b11.y + b12.y) / 2), 'W2-1 centred: ' .. b21.y .. ' from ' .. b11.y .. ', ' .. b12.y)
		check(b21.cy == b21.y + 7 and b11.cy == b11.y + 7, 'cy is the middle row')
		check(#L.elbows == 6 and #L.lines == 18, 'elbows ' .. #L.elbows .. ', lines ' .. #L.lines)
		check(L.cols[1].header == 'quarters:1' and L.cols[2].header == 'semis:2' and L.cols[3].header == 'final:3',
			'headers ' .. L.cols[1].header .. ' ' .. L.cols[2].header .. ' ' .. L.cols[3].header)
		check(L.width == 3 * 76 - 12 and L.height == 4 * UNIT - 2, 'size ' .. L.width .. 'x' .. L.height)
		-- Every position is whole.
		for _, b in ipairs(L.boxes) do
			check(b.y == math.floor(b.y) and b.cy == math.floor(b.cy) and b.x == math.floor(b.x), 'half pixel at ' .. b.id)
			check(b.w == 64 and b.h == 15, 'box size')
		end
		for _, r in ipairs(L.lines) do
			for i = 1, 4 do check(r[i] == math.floor(r[i]), 'half pixel line') end
		end
		-- Names, seeds 1 and 8 first; nobody's set is "mine" without you.
		check(L.byId['W1-1'].slots.a.text == 'P1' and L.byId['W1-1'].slots.b.text == 'P8', 'W1-1 names')
		check(L.byId['W1-1'].state == 'ready' and L.byId['W2-1'].state == 'pending', 'states')
		-- A result: scores, the winner, the player's path in line.self.
		must(core.report(tt, 'W1-1', {winner = 'a', scores = {2, 1}}))
		v = viewOf(tt, false, setOf(tt, 'W1-1').a)
		L = C.bracketLayout(v, pages[1], G, nil, TXT)
		local b = L.byId['W1-1']
		check(b.state == 'done' and b.mine and b.slots.a.score == '2' and b.slots.b.score == '1' and b.slots.a.win and not b.slots.b.win,
			'result box')
		check(L.byId['W2-1'].slots.a.text == 'P1', 'winner moved on')
		local selfLines = 0
		for _, e in ipairs(L.elbows) do
			if e.self then
				selfLines = selfLines + 1
				check(e.from == 'W1-1' and e.to == 'W2-1', 'self elbow ' .. e.from)
			end
		end
		check(selfLines == 1, 'self elbows ' .. selfLines)
		check(C.firstSelection(L, v) == 'W2-1', "selection: the player's next set: " .. tostring(C.firstSelection(L, v)))
		-- A live set (on a setup) is selected first by others.
		v = viewOf(tt, false, nil)
		L = C.bracketLayout(v, pages[1], G, {on_setups = {{set = 'W1-3', number = 2, state = 'playing', games = {1, 0}}}}, TXT)
		check(L.byId['W1-3'].state == 'live' and L.byId['W1-3'].live == 'playing' and L.byId['W1-3'].setup == 'SETUP 2', 'live box')
		check(C.firstSelection(L, v) == 'W1-3', 'live selection')
	`)
}

// Every size from 2 to 256, single and double: each set on exactly one
// page (the finals page repeats the last winners' and losers' sets), no
// boxes overlapping, centres on the closed forms, an elbow for each next
// link on the page.
func TestTournamentChartShapes(t *testing.T) {
	runChartLua(t, `
		for _, format in ipairs({'single', 'double'}) do
			for _, n in ipairs({2, 3, 4, 5, 8, 16, 32, 64, 128, 256}) do
				local tag = format .. ' ' .. n
				local tt = started(format, n)
				local v = viewOf(tt, false, nil)
				local pages = C.pages(v)
				if format == 'single' then
					check(pageKinds(pages) == 'bracket', tag .. ': ' .. pageKinds(pages))
				elseif n == 2 then
					check(pageKinds(pages) == 'winners finals', tag .. ': ' .. pageKinds(pages))
				else
					check(pageKinds(pages) == 'winners losers finals', tag .. ': ' .. pageKinds(pages))
				end
				local seen, finalsDup = {}, {}
				for _, page in ipairs(pages) do
					local L = C.bracketLayout(v, page, G, nil, TXT)
					local onPage = {}
					for _, b in ipairs(L.boxes) do
						onPage[b.id] = true
						seen[b.id] = (seen[b.id] or 0) + 1
						if page.kind == 'finals' and b.set.bracket ~= 'GF' then
							finalsDup[b.id] = true
						end
					end
					for c, col in ipairs(L.cols) do
						for k = 2, #col.boxes do
							check(col.boxes[k - 1].y + G.h <= col.boxes[k].y, tag .. ' ' .. page.kind .. ': overlap in column ' .. c)
						end
					end
					for _, b in ipairs(L.boxes) do
						local s = b.set
						local m = tonumber(s.match)
						if page.kind ~= 'finals' then
							local k
							if s.bracket == 'W' then
								k = s.round - 1
							else
								k = math.floor((s.round - 1) / 2)
							end
							check(b.y == topFor(m, k), string.format('%s: %s top %d, want %d', tag, b.id, b.y, topFor(m, k)))
							check(b.x == (b.col - 1) * 76 and b.col == s.round, tag .. ': column of ' .. b.id)
						end
					end
					local elbows = {}
					for _, e in ipairs(L.elbows) do
						elbows[e.from .. '>' .. e.to] = true
						check(#e.rects == 3, 'three rects')
					end
					for _, b in ipairs(L.boxes) do
						local s = b.set
						if s.next and onPage[s.next] then
							check(elbows[s.id .. '>' .. s.next], tag .. ': no elbow ' .. s.id .. ' > ' .. s.next)
						end
						if s.reset_next and onPage[s.reset_next] then
							check(elbows[s.id .. '>' .. s.reset_next], tag .. ': no reset elbow')
						end
					end
					if page.kind == 'finals' then
						local wf = L.cols[1].boxes[1]
						local lf = L.cols[1].boxes[2]
						local gf1, gf2 = L.byId['GF1'], L.byId['GF2']
						check(wf.set.bracket == 'W' and L.cols[2].boxes[1] == gf1 and L.cols[3].boxes[1] == gf2, tag .. ': finals columns')
						check(gf2.y == gf1.y, tag .. ': GF2 level with GF1')
						if lf then
							check(lf.set.bracket == 'L' and lf.y >= wf.y + G.h + UNIT, tag .. ': room for the losers final header')
							check(gf1.y == math.floor(((wf.y + 7.5) + (lf.y + 7.5)) / 2 - 7.5), tag .. ': GF1 between the finals')
							check(#L.labels == 1 and L.labels[1].id == lf.id and L.labels[1].y == lf.y, tag .. ': losers final label')
							check(L.cols[1].header:match('^winners_final') and L.labels[1].text:match('^losers_final'), tag .. ': finals headers')
						else
							check(n == 2 and gf1.y == wf.y, tag .. ': GF1 level with the only final')
						end
					end
				end
				for _, s in ipairs(v.sets) do
					local want = finalsDup[s.id] and 2 or 1
					check(seen[s.id] == want, string.format('%s: %s on %s pages', tag, s.id, tostring(seen[s.id])))
				end
			end
		end
	`)
}

// Byes: the bye text in the empty slot; a set with nobody in it keeps its
// place, drawn dead, with no names.
func TestTournamentChartByes(t *testing.T) {
	runChartLua(t, `
		local tt = started('single', 5)
		local v = viewOf(tt, false, nil)
		local L = C.bracketLayout(v, C.pages(v)[1], G, nil, TXT)
		local byes = 0
		for _, b in ipairs(L.cols[1].boxes) do
			local s = b.set
			if s.kind == 'bye' then
				byes = byes + 1
				local dead = s.a_dead and 'a' or 'b'
				local other = dead == 'a' and 'b' or 'a'
				check(b.slots[dead].text == 'BYE' and b.slots[other].text:match('^P%d$'), 'bye box ' .. b.id)
			end
		end
		check(byes == 3, 'byes ' .. byes)
		tt = started('double', 5)
		v = viewOf(tt, false, nil)
		local pages = C.pages(v)
		L = C.bracketLayout(v, pageOf(pages, 'losers'), G, nil, TXT)
		local empty = 0
		for _, b in ipairs(L.boxes) do
			local s = b.set
			if s.a == nil and s.b == nil and s.a_dead and s.b_dead then
				empty = empty + 1
				check(b.state == 'dead' and b.slots.a.text == '' and b.slots.b.text == '' and b.note == 'NOT PLAYED', 'empty box ' .. b.id)
			end
		end
		check(empty >= 1, 'no set with nobody in it')
	`)
}

// Double elimination: an empty losers' slot names the set its loser drops
// from; the grand-final reset is dead after a winners' side win of the
// first grand final, and played after a losers' side win.
func TestTournamentChartDouble(t *testing.T) {
	runChartLua(t, `
		local tt = started('double', 8)
		local v = viewOf(tt, false, nil)
		local pages = C.pages(v)
		local L = C.bracketLayout(v, pageOf(pages, 'losers'), G, nil, TXT)
		local drops = {}
		for _, s in ipairs(v.sets) do
			if s.loser_next then drops[s.loser_next .. ':' .. s.loser_slot] = s.id end
		end
		local checked = 0
		for _, b in ipairs(L.boxes) do
			if b.set.round == 2 then
				check(b.slots.b.text == 'LOSER ' .. drops[b.id .. ':b'] and b.slots.b.text:match('^LOSER W2%-%d$'), 'drop text ' .. b.slots.b.text)
				checked = checked + 1
			end
		end
		check(checked == 2, 'losers round 2 sets ' .. checked)
		-- No elbow for drops: L1 > L2 > L3 > L4 only (L4 goes on to GF1).
		check(#L.elbows == 5, 'losers elbows ' .. #L.elbows)
		-- The finals page waits on its feeders.
		L = C.bracketLayout(v, pageOf(pages, 'finals'), G, nil, TXT)
		check(L.byId['GF1'].slots.a.text == '' and L.byId['GF2'].state == 'pending', 'grand finals waiting')
		-- The winners' side wins GF1: GF2 is not needed.
		playUntil(tt, function(t) return setOf(t, 'GF1').status ~= 'pending' and setOf(t, 'GF1').status ~= 'ready' end)
		check(setOf(tt, 'GF1').status == 'done' and setOf(tt, 'GF2').status == 'dead', 'GF2 dead in the core')
		v = viewOf(tt, false, nil)
		L = C.bracketLayout(v, pageOf(C.pages(v), 'finals'), G, nil, TXT)
		local gf2 = L.byId['GF2']
		check(gf2.state == 'dead' and gf2.slots.a.text == '' and gf2.slots.b.text == '' and gf2.note == 'NOT PLAYED', 'GF2 dead box')
		-- The champion's path does not run on into the dead reset.
		local champ = setOf(tt, 'GF1').winner
		L = C.bracketLayout(viewOf(tt, false, champ), pageOf(C.pages(v), 'finals'), G, nil, TXT)
		local resetElbow
		for _, e in ipairs(L.elbows) do
			if e.from == 'GF1' and e.to == 'GF2' then resetElbow = e end
		end
		check(resetElbow ~= nil and not resetElbow.self, 'dead reset elbow is not self')
		-- The losers' side wins GF1: the reset is played.
		tt = started('double', 8)
		playUntil(tt, function(t) return setOf(t, 'GF1').status == 'ready' end)
		local gf1 = setOf(tt, 'GF1')
		must(core.report(tt, 'GF1', {winner = gf1.b}))
		check(setOf(tt, 'GF2').status == 'ready', 'GF2 ready in the core')
		v = viewOf(tt, false, gf1.b)
		pages = C.pages(v)
		check(pages[C.firstPage(v, pages)].kind == 'finals', 'a grand finalist opens the finals')
		L = C.bracketLayout(v, pageOf(pages, 'finals'), G, {on_setups = {{set = 'GF2', number = 1, state = 'called'}}}, TXT)
		gf2 = L.byId['GF2']
		check(gf2.state == 'live' and gf2.live == 'called' and gf2.mine and gf2.slots.a.text ~= '' and gf2.slots.b.text ~= '', 'GF2 live')
		check(C.firstSelection(L, v) == 'GF2', 'GF2 selected')
		local played
		for _, e in ipairs(L.elbows) do
			if e.from == 'GF1' and e.to == 'GF2' then played = e end
		end
		check(played ~= nil and played.self, 'played reset elbow is self')
		-- A player whose next set is in the losers' bracket opens that page.
		tt = started('double', 8)
		must(core.report(tt, 'W1-1', {winner = 'a'}))
		v = viewOf(tt, false, setOf(tt, 'W1-1').b)
		pages = C.pages(v)
		check(pages[C.firstPage(v, pages)].kind == 'losers', 'a dropped player opens losers')
	`)
}

// Redraw ("mystery") events: hidden players show the hidden text; the
// venue board hides them even in an organiser's view; slots the draw has
// not filled yet are tbd, and no elbow claims where a winner goes.
func TestTournamentChartRedraw(t *testing.T) {
	runChartLua(t, `
		local tt = started('single', 8, {redraw = true})
		must(core.report(tt, 'W1-1', {winner = 'a'}))
		must(core.report(tt, 'W1-2', {winner = 'a'}))
		must(core.report(tt, 'W1-3', {winner = 'a'}))
		local w11 = setOf(tt, 'W1-1').a
		-- A player's view: W2 is not drawn yet.
		local v = viewOf(tt, false, w11)
		local page = C.pages(v)[1]
		local L = C.bracketLayout(v, page, G, nil, TXT)
		check(#L.elbows == 0, 'elbows into a redraw ' .. #L.elbows)
		local w21 = L.byId['W2-1']
		check(w21.slots.a.text == '???' and w21.hidden and not w21.mine, 'hidden for players: ' .. w21.slots.a.text)
		-- The organiser sees the core's slots, but not before the draw.
		v = viewOf(tt, true, nil)
		L = C.bracketLayout(v, page, G, nil, TXT)
		w21 = L.byId['W2-1']
		check(setOf(tt, 'W2-1').a ~= nil, 'the core filled W2-1 a')
		check(w21.slots.a.text == '' and not w21.hidden, 'undrawn slot: ' .. w21.slots.a.text)
		-- The round is drawn: the organiser sees names, the board does not.
		must(core.report(tt, 'W1-4', {winner = 'a'}))
		v = viewOf(tt, true, nil)
		L = C.bracketLayout(v, page, G, nil, TXT)
		check(L.byId['W2-1'].slots.a.text:match('^P%d$') and L.byId['W2-2'].slots.b.text:match('^P%d$'), 'drawn, organiser')
		L = C.bracketLayout(v, page, G, {on_setups = {{set = 'W2-2', number = 1}}}, TXT, true)
		check(L.byId['W2-1'].slots.a.text == '???' and L.byId['W2-1'].hidden, 'board hides')
		check(L.byId['W2-2'].slots.a.text:match('^P%d$') and not L.byId['W2-2'].hidden, 'board shows a called set')
		check(#L.elbows == 0, 'drawn: still no elbows')
		-- Players see the hidden text in every slot of an uncalled set.
		v = viewOf(tt, false, nil)
		L = C.bracketLayout(v, page, G, nil, TXT)
		check(L.byId['W2-1'].slots.a.text == '???' and L.byId['W2-1'].slots.b.text == '???', 'players: hidden')
		-- Double elimination with redraws: an undrawn losers' slot is tbd,
		-- not the set a drop comes from.
		tt = started('double', 8, {redraw = true})
		v = viewOf(tt, true, nil)
		L = C.bracketLayout(v, pageOf(C.pages(v), 'losers'), G, nil, TXT)
		local l21 = L.byId['L2-1']
		check(l21.slots.a.text == '' and l21.slots.b.text:match('^LOSER W2'), 'L2-1: ' .. l21.slots.a.text .. ' / ' .. l21.slots.b.text)
	`)
}

// Before the start: the draw preview's first round follows the draft's
// slots, byes included, with the later rounds empty.
func TestTournamentChartPreview(t *testing.T) {
	runChartLua(t, `
		local tt = make('single', 6)
		must(core.place(tt))
		local v = viewOf(tt, true, nil)
		check(v.state == 'open' and v.draft.kind == 'bracket', 'open with a draft')
		local pages = C.pages(v)
		check(pageKinds(pages) == 'preview', 'pages: ' .. pageKinds(pages))
		local L = C.bracketLayout(v, pages[1], G, nil, TXT)
		check(#L.cols == 3 and #L.elbows == 6, 'preview shape')
		local names = {}
		for _, e in ipairs(v.entrants) do names[e.id] = e.name end
		for m = 1, 4 do
			local b = L.byId['W1-' .. m]
			for i, slot in ipairs({'a', 'b'}) do
				local id = v.draft.slots[2 * m - 2 + i]
				local want = id ~= '' and names[id] or 'BYE'
				check(b.slots[slot].text == want, string.format('W1-%d %s: %q, want %q', m, slot, b.slots[slot].text, want))
			end
			check(b.preview, 'preview box')
		end
		check(L.byId['W2-1'].slots.a.text == '' and L.cols[3].header == 'final:3', 'later rounds empty')
		-- Nothing to chart: no draft, or an open Swiss.
		check(#C.pages({state = 'open'}) == 0, 'no draft')
		tt = make('swiss', 6)
		must(core.place(tt))
		check(#C.pages(viewOf(tt, true, nil)) == 0, 'open swiss')
		-- An open pools event shows its pools.
		tt = make('pools', 12, {pools = 2})
		must(core.place(tt))
		v = viewOf(tt, true, tt.draft.pools[2][1])
		pages = C.pages(v)
		check(pageKinds(pages) == 'pool1 pool2', 'open pools: ' .. pageKinds(pages))
		check(C.firstPage(v, pages) == 2, "the player's pool")
		local grid = C.poolGrid(v, 2, TXT)
		check(#grid.rows == 6 and grid.rows[1].mine and grid.rows[1].cells[2].kind == 'pending', 'open pool grid')
	`)
}

// Pools: each cell is the mirror of its opposite, the totals and ranks
// match the standings, and the bracket follows once the pools are done.
func TestTournamentChartPools(t *testing.T) {
	runChartLua(t, `
		local tt = started('pools', 12, {pools = 2, best_of = 3})
		local function scores(t, s, w)
			return w == s.a and {2, 1} or {0, 2}
		end
		local n = 0
		playUntil(tt, function() n = n + 1; return n > 20 end, nil, scores)
		local v = viewOf(tt, false, nil)
		local pages = C.pages(v)
		check(pageKinds(pages) == 'pool1 pool2', 'pages ' .. pageKinds(pages))
		local st = {}
		for _, r in ipairs(v.standings) do st[r.id] = r end
		local wins, pending = 0, 0
		for p = 1, 2 do
			local grid = C.poolGrid(v, p, TXT)
			check(#grid.rows == 6 and grid.cols == 6, 'grid size')
			for i, row in ipairs(grid.rows) do
				check(row.id == v.pools[p][i] and row.num == i, 'row order')
				for j, cell in ipairs(row.cells) do
					local opp = grid.rows[j].cells[i]
					if i == j then
						check(cell.kind == 'diag', 'diagonal')
					elseif cell.kind == 'win' then
						wins = wins + 1
						local x, y = cell.text:match('^(%d+)%-(%d+)$')
						check(opp.kind == 'loss' and opp.text == y .. '-' .. x, 'mirror ' .. cell.text .. ' / ' .. opp.text)
					elseif cell.kind == 'loss' then
						check(opp.kind == 'win', 'loss mirror')
					else
						pending = pending + 1
						check(cell.kind == 'pending' and opp.kind == 'pending' and cell.text == '-', 'pending mirror')
					end
				end
				local r = st[row.id]
				check(row.wins == r.wins and row.losses == r.losses and row.diff == r.game_diff,
					string.format('totals %s: %d-%d %d, standings %d-%d %d', row.id, row.wins, row.losses, row.diff, r.wins, r.losses, r.game_diff))
				check(row.rank == r.pool_rank, 'rank')
			end
		end
		check(wins == 20 and pending > 0, 'wins ' .. wins .. ', pending ' .. pending)
		-- Finished pools: the bracket page follows.
		playUntil(tt, function(t) return t.phase == 'bracket' end, nil, scores)
		v = viewOf(tt, false, nil)
		pages = C.pages(v)
		check(pageKinds(pages) == 'pool1 pool2 bracket', 'bracket stage pages ' .. pageKinds(pages))
		check(pages[C.firstPage(v, pages)].kind == 'bracket', 'opens the bracket')
		tt = started('pools', 12, {pools = 2, bracket = 'double'})
		playUntil(tt, function(t) return t.phase == 'bracket' end)
		check(pageKinds(C.pages(viewOf(tt, false, nil))) == 'pool1 pool2 winners losers finals', 'double bracket after pools')
	`)
}

// Swiss with an odd count: the bye cell, and wins and losses naming the
// opponent's row.
func TestTournamentChartSwiss(t *testing.T) {
	runChartLua(t, `
		local tt = started('swiss', 5)
		playUntil(tt, function(t) return t.swiss.round >= 2 end)
		local v = viewOf(tt, false, nil)
		check(pageKinds(C.pages(v)) == 'swiss', 'pages')
		local grid = C.swissGrid(v, TXT)
		check(grid.cols == 2 and #grid.rows == 5, 'grid ' .. grid.cols .. 'x' .. #grid.rows)
		local rowOf = {}
		for i, r in ipairs(grid.rows) do rowOf[r.id] = i end
		local byes = {0, 0}
		for i, row in ipairs(grid.rows) do
			check(row.id == v.standings[i].id and row.wins == v.standings[i].wins and row.buchholz == v.standings[i].buchholz, 'row ' .. i)
			for r = 1, 2 do
				local cell = row.cells[r]
				if cell.kind == 'bye' then
					byes[r] = byes[r] + 1
					check(cell.text == 'BYE', 'bye text')
				elseif cell.kind == 'win' or cell.kind == 'loss' then
					check(r == 1, 'round 2 played already')
					local opp = grid.rows[rowOf[cell.opponent]].cells[r]
					check(cell.text == (cell.kind == 'win' and 'W' or 'L') .. rowOf[cell.opponent], 'opponent number ' .. cell.text)
					check(opp.kind == (cell.kind == 'win' and 'loss' or 'win') and opp.opponent == row.id, 'swiss mirror')
				else
					check(r == 2 and cell.kind == 'pending' and cell.text == '-', 'round 2 pending: ' .. cell.kind)
				end
			end
		end
		check(byes[1] == 1 and byes[2] == 1, 'one bye a round')
	`)
}

// Navigation: right follows next, left the feeders, up and down wrap
// across columns; the camera keeps the selection in the window and stays
// put when the chart fits.
func TestTournamentChartNavigation(t *testing.T) {
	runChartLua(t, `
		local tt = started('single', 8)
		local v = viewOf(tt, false, nil)
		local L = C.bracketLayout(v, C.pages(v)[1], G, nil, TXT)
		check(C.move(L, 'W1-1', 'right') == 'W2-1' and C.move(L, 'W1-4', 'right') == 'W2-2', 'right follows next')
		check(C.move(L, 'W2-2', 'left') == 'W1-3' and C.move(L, 'W3-1', 'left') == 'W2-1', 'left: slot a feeder')
		check(C.move(L, 'W1-1', 'left') == 'W1-1' and C.move(L, 'W3-1', 'right') == 'W3-1', 'edges stay')
		check(C.move(L, 'W1-1', 'down') == 'W1-2' and C.move(L, 'W1-4', 'down') == 'W2-1', 'down wraps to the next column')
		check(C.move(L, 'W2-1', 'up') == 'W1-4' and C.move(L, 'W1-1', 'up') == 'W1-1', 'up wraps back')
		check(C.move(L, 'W3-1', 'down') == 'W3-1', 'the last box stays')
		check(C.move(L, 'W1-4', 'down', false) == 'W1-4', 'no wrap')
		-- Down alone visits every box once.
		local id, visited = 'W1-1', 1
		while true do
			local nx = C.move(L, id, 'down')
			if nx == id then break end
			id, visited = nx, visited + 1
		end
		check(visited == #L.boxes, 'down visits ' .. visited)
		-- Finals: GF1 left to the winners' final, right to the reset.
		tt = started('double', 8)
		v = viewOf(tt, false, nil)
		L = C.bracketLayout(v, pageOf(C.pages(v), 'finals'), G, nil, TXT)
		check(C.move(L, 'GF1', 'left') == 'W3-1' and C.move(L, 'GF1', 'right') == 'GF2' and C.move(L, 'GF2', 'left') == 'GF1', 'finals moves')
		check(C.move(L, 'W3-1', 'down') == 'L4-1' and C.move(L, 'L4-1', 'right') == 'GF1', 'finals column')
		-- A 16-player bracket fits the default window: the camera stays.
		local winW, winH = 303, 176
		tt = started('single', 16)
		v = viewOf(tt, false, nil)
		L = C.bracketLayout(v, C.pages(v)[1], G, nil, TXT)
		check(L.width <= winW and L.height <= winH, '16 fits: ' .. L.width .. 'x' .. L.height)
		for _, b in ipairs(L.boxes) do
			local cam = C.camera(L, b.id, {x = 0, y = 0}, winW, winH)
			check(cam.x == 0 and cam.y == 0, 'camera moved for ' .. b.id)
		end
		-- 256: every selected box inside the window, walking down and back.
		for _, format in ipairs({'single', 'double'}) do
			tt = started(format, 256)
			v = viewOf(tt, false, nil)
			for _, page in ipairs(C.pages(v)) do
				L = C.bracketLayout(v, page, G, nil, TXT)
				local cam = {x = 0, y = 0}
				local function inside(id)
					local b = L.byId[id]
					cam = C.camera(L, id, cam, winW, winH)
					check(b.x >= cam.x and b.x + b.w <= cam.x + winW and b.y >= cam.y and b.y + b.h <= cam.y + winH,
						string.format('%s %s outside: box %d,%d cam %d,%d', format, id, b.x, b.y, cam.x, cam.y))
					check(cam.x >= 0 and cam.y >= 0 and cam.x <= math.max(0, L.width - winW) and cam.y <= math.max(0, L.height - winH), 'clamped')
				end
				local id = L.boxes[1].id
				inside(id)
				for _ = 1, #L.boxes do
					id = C.move(L, id, 'down')
					inside(id)
				end
				for _ = 1, 40 do
					id = C.move(L, id, 'left')
					inside(id)
					id = C.move(L, id, 'up')
					inside(id)
				end
			end
		end
		-- Grids: moves and the camera.
		local grid = {rows = {{}, {}, {}}, cols = 12}
		local sel = C.gridMove(grid, {row = 3, col = 1}, 'down')
		check(sel.row == 1 and sel.col == 2, 'grid down wraps')
		sel = C.gridMove(grid, {row = 1, col = 2}, 'up')
		check(sel.row == 3 and sel.col == 1, 'grid up wraps')
		sel = C.gridMove(grid, {row = 2, col = 12}, 'right')
		check(sel.row == 2 and sel.col == 12, 'grid right edge')
		sel = C.gridMove(grid, {row = 2, col = 5}, 'left')
		check(sel.col == 4, 'grid left')
		local gg = {namew = 70, cw = 22, ch = 12, extra = 42}
		local cam = C.gridCamera(grid, {row = 1, col = 11}, {x = 0, y = 0}, gg, 307, 176)
		check(cam.x == 11 * 22 - (307 - 70) and cam.y == 0, 'grid camera x ' .. cam.x)
		-- The last column scrolls on to the totals, which the cursor
		-- cannot reach.
		cam = C.gridCamera(grid, {row = 1, col = 12}, cam, gg, 307, 176)
		check(cam.x == 12 * 22 + 42 - (307 - 70), 'grid camera shows the totals: ' .. cam.x)
		cam = C.gridCamera(grid, {row = 1, col = 1}, cam, gg, 307, 176)
		check(cam.x == 0, 'grid camera back')
		-- Totals wider than the window: the last cell stays in view.
		cam = C.gridCamera(grid, {row = 1, col = 12}, nil, {namew = 70, cw = 22, ch = 12, extra = 300}, 307, 176)
		check(cam.x == 11 * 22, 'last cell kept in view: ' .. cam.x)
		-- A grid that fits does not scroll.
		cam = C.gridCamera({rows = {{}, {}}, cols = 4}, {row = 1, col = 4}, nil, gg, 307, 176)
		check(cam.x == 0, 'narrow grid: ' .. cam.x)
		-- clip.
		local x1, y1, x2, y2 = C.clip(0, 0, 10, 10, {5, 5, 20, 20})
		check(x1 == 5 and y1 == 5 and x2 == 10 and y2 == 10, 'clip')
		check(C.clip(0, 0, 4, 4, {5, 5, 20, 20}) == nil, 'clip empty')
	`)
}
