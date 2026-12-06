-- Tournament charts: the layout of brackets, round-robin pool grids and
-- the Swiss chart, from a tournament server view (the `get` RPC's answer,
-- ikemen_tournament_core.lua's view plus `you`).
--
-- This module is pure: it draws nothing, reads no input and uses no
-- globals. Texts come in through a `txt` table, so tests pass plain stubs:
--   round(round_info)  a column header (T.roundText)
--   name(id)           an entrant's name
--   hidden()           a hidden opponent (T.hiddenText)
--   setup(c)           a setup's label (T.setupLabel), for live sets
--   bye, tbd, from, dq, noshow, dead      bracket slot texts (from: '%s'
--                                         takes the feeding set's id)
--   win, loss, won, lost, pending, swisswin, swissloss   grid cell texts
--   fmt(pattern, ...)  optional: the screen's formatter
--
-- Coordinates are chart pixels: x grows right from the first column, y
-- down from the top of the chart. Every position is a whole number, so
-- boxes and lines never land on half pixels.

local C = {}

local function fmtDefault(pattern, ...)
	if type(pattern) ~= 'string' then
		return ''
	end
	local ok, out = pcall(string.format, pattern, ...)
	return ok and out or pattern
end

local function textOf(txt, key)
	local v = txt and txt[key]
	if type(v) == 'function' then
		return v()
	end
	return v or ''
end

local function fmtOf(txt)
	return (txt and txt.fmt) or fmtDefault
end

local function undecided(s)
	return s.status ~= 'done' and s.status ~= 'dead'
end

-- ---------------------------------------------------------------------------
-- Pages

-- Whether the view's bracket stage is double elimination.
local function isDouble(view)
	if view.format == 'double' then
		return true
	end
	if view.format == 'pools' then
		for _, s in ipairs(view.sets or {}) do
			if s.phase == 'bracket' and (s.bracket == 'L' or s.bracket == 'GF') then
				return true
			end
		end
		return (view.options or {}).bracket == 'double'
	end
	return false
end

local function hasSets(view, phase, bracket)
	for _, s in ipairs(view.sets or {}) do
		if s.phase == phase and s.bracket == bracket then
			return true
		end
	end
	return false
end

-- pages lists the chart pages of view, in order: {kind, n}. kind is
-- preview, pool (n: the pool), bracket, winners, losers, finals or swiss.
-- Pages with no sets are left out (a 2-player double elimination has no
-- losers' bracket); an empty list means there is nothing to chart yet.
function C.pages(view)
	local out = {}
	if type(view) ~= 'table' then
		return out
	end
	if view.state == 'open' then
		local d = view.draft
		if type(d) ~= 'table' then
			return out
		end
		if d.kind == 'bracket' and type(d.slots) == 'table' and #d.slots >= 2 then
			table.insert(out, {kind = 'preview'})
		elseif d.kind == 'pools' then
			for p = 1, #(d.pools or {}) do
				table.insert(out, {kind = 'pool', n = p})
			end
		end
		return out
	end
	if view.format == 'swiss' then
		if hasSets(view, 'swiss', 'S') then
			table.insert(out, {kind = 'swiss'})
		end
		return out
	end
	if view.format == 'pools' then
		for p = 1, #(view.pools or {}) do
			table.insert(out, {kind = 'pool', n = p})
		end
	end
	if not hasSets(view, 'bracket', 'W') then
		return out
	end
	if isDouble(view) then
		table.insert(out, {kind = 'winners'})
		if hasSets(view, 'bracket', 'L') then
			table.insert(out, {kind = 'losers'})
		end
		if hasSets(view, 'bracket', 'GF') then
			table.insert(out, {kind = 'finals'})
		end
	else
		table.insert(out, {kind = 'bracket'})
	end
	return out
end

local function pageIndex(pages, kind, n)
	for i, p in ipairs(pages) do
		if p.kind == kind and (n == nil or p.n == n) then
			return i
		end
	end
	return nil
end

-- The player's next undecided set: the first ready one, else the first
-- pending one.
local function nextSetOf(view)
	local you = view.you
	if you == nil then
		return nil
	end
	local pending
	for _, s in ipairs(view.sets or {}) do
		if (s.a == you or s.b == you) and undecided(s) then
			if s.status == 'ready' then
				return s
			end
			pending = pending or s
		end
	end
	return pending
end

-- firstPage: the index in pages of the page to open first. In the pools
-- phase, the pool that holds the player (else pool 1); in a double
-- elimination bracket, the page of the player's next set (else winners);
-- else the first bracket page.
function C.firstPage(view, pages)
	if type(pages) ~= 'table' or #pages == 0 then
		return nil
	end
	view = type(view) == 'table' and view or {}
	local inPools = (view.state == 'open' and pages[1].kind == 'pool') or
		(view.format == 'pools' and view.phase == 'pools')
	if inPools then
		local pools = view.state == 'open' and (view.draft or {}).pools or view.pools
		for p, members in ipairs(pools or {}) do
			for _, id in ipairs(members) do
				if id == view.you then
					return pageIndex(pages, 'pool', p) or 1
				end
			end
		end
		return pageIndex(pages, 'pool', 1) or 1
	end
	local s = nextSetOf(view)
	if s ~= nil and s.phase == 'bracket' then
		if s.bracket == 'L' then
			return pageIndex(pages, 'losers') or pageIndex(pages, 'winners') or 1
		elseif s.bracket == 'GF' then
			return pageIndex(pages, 'finals') or 1
		end
	end
	for i, p in ipairs(pages) do
		if p.kind ~= 'pool' then
			return i
		end
	end
	return 1
end

-- ---------------------------------------------------------------------------
-- Sets per page

local ROUNDS_LEFT = {'final', 'semis', 'quarters'}

-- previewSets makes the bracket a draft will start: W1-m takes the draft's
-- slots 2m-1 and 2m ('' is nobody), as the core's build_bracket does, and
-- later rounds are empty, wired with next, so the shape shows. Every set
-- has preview = true: it is not a real set. double names the rounds as
-- the winners' side.
function C.previewSets(draft, double)
	local out = {}
	local slots = type(draft) == 'table' and draft.slots or nil
	if type(slots) ~= 'table' or #slots < 2 then
		return out
	end
	local size = #slots
	local R = 0
	while 2 ^ R < size do
		R = R + 1
	end
	for r = 1, R do
		local count = math.floor(size / 2 ^ r)
		local name = ROUNDS_LEFT[R - r + 1]
		local key = name or 'round'
		if double then
			key = name and ('winners_' .. name) or 'winners'
		end
		for m = 1, count do
			local s = {id = 'W' .. r .. '-' .. m, phase = 'bracket', bracket = 'W', round = r, match = m,
				status = 'pending', preview = true, round_info = {key = key, n = r}}
			if r < R then
				s.next = 'W' .. (r + 1) .. '-' .. math.ceil(m / 2)
				s.next_slot = (m % 2 == 1) and 'a' or 'b'
			end
			if r == 1 then
				local a, b = slots[2 * m - 1], slots[2 * m]
				if a ~= nil and a ~= '' then
					s.a = a
				else
					s.a_dead = true
				end
				if b ~= nil and b ~= '' then
					s.b = b
				else
					s.b_dead = true
				end
				if (s.a == nil) ~= (s.b == nil) then
					-- One player: the bye the draw will give.
					s.kind = 'bye'
				end
			end
			table.insert(out, s)
		end
	end
	return out
end

-- pageSets: the sets of a page (a {kind, n} from pages).
function C.pageSets(view, page)
	local out = {}
	if type(view) ~= 'table' or type(page) ~= 'table' then
		return out
	end
	local kind = page.kind
	if kind == 'preview' then
		return C.previewSets(view.draft, view.format == 'double')
	end
	local sets = view.sets or {}
	if kind == 'bracket' or kind == 'winners' or kind == 'losers' then
		local side = kind == 'losers' and 'L' or 'W'
		for _, s in ipairs(sets) do
			if s.phase == 'bracket' and s.bracket == side then
				table.insert(out, s)
			end
		end
	elseif kind == 'finals' then
		-- The last winners' round, the last losers' round, then the grand
		-- finals.
		local last = {W = 0, L = 0}
		for _, s in ipairs(sets) do
			if s.phase == 'bracket' and last[s.bracket] ~= nil then
				last[s.bracket] = math.max(last[s.bracket], tonumber(s.round) or 0)
			end
		end
		for _, side in ipairs({'W', 'L', 'GF'}) do
			for _, s in ipairs(sets) do
				if s.phase == 'bracket' and s.bracket == side and (side == 'GF' or tonumber(s.round) == last[side]) then
					table.insert(out, s)
				end
			end
		end
	elseif kind == 'pool' then
		for _, s in ipairs(sets) do
			if s.phase == 'pools' and tonumber(s.pool) == page.n then
				table.insert(out, s)
			end
		end
	elseif kind == 'swiss' then
		for _, s in ipairs(sets) do
			if s.phase == 'swiss' then
				table.insert(out, s)
			end
		end
	end
	return out
end

-- ---------------------------------------------------------------------------
-- Bracket layout

-- hides: whether the event hides a redraw group's players before the call
-- (hide_opponents; by default as redraw), as the core's hides.
function C.hides(view)
	local o = type(view) == 'table' and view.options or {}
	o = type(o) == 'table' and o or {}
	if o.hide_opponents ~= nil then
		return o.hide_opponents == true
	end
	return o.redraw == true
end

-- The redraw groups that are drawn: a group is drawn once every set
-- feeding its drawn slots has a result (the core draws it then).
local function drawnGroups(view)
	local byId, open = {}, {}
	for _, s in ipairs(view.sets or {}) do
		byId[s.id] = s
	end
	for _, s in ipairs(view.sets or {}) do
		local nx = s.next and byId[s.next]
		if nx and nx.group ~= nil and string.find(tostring(nx.group_slots or 'ab'), tostring(s.next_slot), 1, true)
			and undecided(s) then
			open[nx.group] = true
		end
	end
	return function(g)
		return not open[g]
	end
end

-- Whether a set's slot is filled by a redraw that has not happened yet:
-- who plays there is not known, whatever next says.
local function undrawnSlot(s, slot, drawn)
	return s.group ~= nil and string.find(tostring(s.group_slots or 'ab'), slot, 1, true) ~= nil and not drawn(s.group)
end

-- Whether the next link from feeder f into s says where f's winner goes:
-- not into a redraw group's drawn slots (the draw places them).
local function linkHolds(f, s)
	return not (s.group ~= nil and string.find(tostring(s.group_slots or 'ab'), tostring(f.next_slot), 1, true))
end

-- bracketLayout lays out a bracket page: g = {w, h, gx, gy} (box size and
-- spacing), floor = the venue floor (as=board: on_setups, for live sets;
-- may be nil), txt = the texts (see the top). boardMode hides a redraw
-- group's players from everyone (the venue board is public, even when it
-- runs on an organiser's account).
--
-- Returns {page, w, h, width, height, boxes, byId, cols, labels, elbows,
-- lines}:
--   boxes   in column order, top to bottom: {id, set, col, k, x, y, w, h,
--           cy, slots = {a, b}, state, mine, hidden, preview, live, setup,
--           games, note}. state is done, dead, disputed, live, ready or
--           pending; slots are {text, score, win}.
--   cols    {x, header, boxes}: header is the column's round name, drawn
--           pinned to the top of the window.
--   labels  extra headers inside the chart: {text, x, y} with y the top of
--           the box they name (the finals page's losers' final).
--   elbows  {from, to, self, rects}: three rects {x1, y1, x2, y2} (x2, y2
--           exclusive) joining a set to its next set on the page.
--   lines   every elbow rect, flat: {x1, y1, x2, y2, self}.
function C.bracketLayout(view, page, g, floor, txt, boardMode)
	view = type(view) == 'table' and view or {}
	txt = txt or {}
	local fmt = fmtOf(txt)
	local w, h = math.floor(g.w or g[1] or 64), math.floor(g.h or g[2] or 15)
	local gx, gy = math.floor(g.gx or g[3] or 12), math.floor(g.gy or g[4] or 4)
	local lw = math.max(1, math.floor(g.lw or 1))
	local unit = h + gy
	local layout = {page = page, w = w, h = h, unit = unit, boxes = {}, byId = {}, cols = {}, labels = {}, elbows = {},
		lines = {}, width = 0, height = 0}
	local sets = C.pageSets(view, page)
	if #sets == 0 then
		return layout
	end
	local all = sets
	if not (type(page) == 'table' and page.kind == 'preview') then
		all = view.sets or {}
	end
	-- Feeders, over every set (a slot fed from another page needs them).
	local feeder, loserFeeder = {}, {}
	for _, s in ipairs(all) do
		if s.next then
			feeder[s.next .. ':' .. tostring(s.next_slot)] = s
		end
		if s.loser_next then
			loserFeeder[s.loser_next .. ':' .. tostring(s.loser_slot)] = s
		end
		if s.reset_next then
			feeder[s.reset_next .. ':reset'] = s
		end
	end
	local onPage = {}
	for _, s in ipairs(sets) do
		onPage[s.id] = s
	end
	-- Columns.
	local colOf = {}
	local finals = type(page) == 'table' and page.kind == 'finals'
	if finals then
		for _, s in ipairs(sets) do
			if s.bracket == 'GF' then
				colOf[s.id] = (tonumber(s.round) or 1) + 1
			else
				colOf[s.id] = 1
			end
		end
	else
		local rounds, seen = {}, {}
		for _, s in ipairs(sets) do
			local r = tonumber(s.round) or 0
			if not seen[r] then
				seen[r] = true
				table.insert(rounds, r)
			end
		end
		table.sort(rounds)
		local index = {}
		for i, r in ipairs(rounds) do
			index[r] = i
		end
		for _, s in ipairs(sets) do
			colOf[s.id] = index[tonumber(s.round) or 0]
		end
	end
	local ncols = 0
	for _, c in pairs(colOf) do
		ncols = math.max(ncols, c)
	end
	-- Fill a missing middle column (GF2 without a GF1 cannot happen, but a
	-- hole must not break the loops).
	for c = 1, ncols do
		layout.cols[c] = {x = (c - 1) * (w + gx), header = '', boxes = {}}
	end
	local order = {}
	for i, s in ipairs(sets) do
		order[s.id] = i
	end
	local inCol = {}
	for c = 1, ncols do
		inCol[c] = {}
	end
	for _, s in ipairs(sets) do
		table.insert(inCol[colOf[s.id]], s)
	end
	for c = 1, ncols do
		table.sort(inCol[c], function(p, q)
			if finals and c == 1 and p.bracket ~= q.bracket then
				return p.bracket == 'W'
			end
			local mp, mq = tonumber(p.match) or 0, tonumber(q.match) or 0
			if mp ~= mq then
				return mp < mq
			end
			return order[p.id] < order[q.id]
		end)
	end
	-- Centres (exact; positions are floored below).
	local centre = {}
	for c = 1, ncols do
		local stacked = 0
		for k, s in ipairs(inCol[c]) do
			local cy
			if c > 1 then
				local sum, n = 0, 0
				for _, slot in ipairs({'a', 'b', 'reset'}) do
					local f = feeder[s.id .. ':' .. slot]
					if f and onPage[f.id] and centre[f.id] then
						sum = sum + centre[f.id]
						n = n + 1
					end
				end
				if n > 0 then
					cy = sum / n
				end
			end
			if cy == nil then
				if finals and c == 1 then
					-- The winners' final on row 1; the losers' final leaves a
					-- row for its own header.
					cy = (k == 1) and (0.5 * unit) or ((2 * k - 0.5) * unit)
				else
					stacked = stacked + 1
					cy = (stacked - 0.5) * unit
				end
			end
			centre[s.id] = cy
		end
	end
	-- Boxes.
	local by = {}
	for _, e in ipairs(view.entrants or {}) do
		by[e.id] = e
	end
	local name = txt.name or function(id)
		local e = by[id]
		return e and e.name or ''
	end
	local onSetup = {}
	for _, c in ipairs(type(floor) == 'table' and floor.on_setups or {}) do
		if type(c) == 'table' and c.set ~= nil then
			onSetup[c.set] = c
		end
	end
	local drawn = drawnGroups(view)
	local hides = C.hides(view)
	local you = view.you
	for c = 1, ncols do
		local col = layout.cols[c]
		for k, s in ipairs(inCol[c]) do
			local top = math.floor(centre[s.id] - h / 2)
			local b = {id = s.id, set = s, col = c, k = k, x = col.x, y = top, w = w, h = h,
				cy = top + math.floor(h / 2), preview = s.preview or nil}
			local hidden = s.hidden == true
			if boardMode and hides and s.group ~= nil and (s.status == 'ready' or s.status == 'pending')
				and onSetup[s.id] == nil then
				hidden = true
			end
			b.hidden = hidden or nil
			b.mine = false
			for _, slot in ipairs({'a', 'b'}) do
				if not hidden and you ~= nil and s[slot] == you and not undrawnSlot(s, slot, drawn) then
					b.mine = true
				end
			end
			-- State.
			local live = onSetup[s.id]
			if s.status == 'done' then
				b.state = 'done'
			elseif s.status == 'dead' then
				b.state = 'dead'
			elseif s.disputed then
				b.state = 'disputed'
			elseif live ~= nil then
				b.state = 'live'
				b.live = live.state == 'playing' and 'playing' or 'called'
				b.setup = txt.setup and txt.setup(live) or nil
				b.games = live.games
			elseif s.status == 'ready' then
				b.state = 'ready'
			else
				b.state = 'pending'
			end
			-- Slots, in this order: hidden; a redraw slot not drawn yet (tbd:
			-- a player the core has put there moves at the draw); the
			-- entrant; a bye or nobody; the set a loser drops from (from);
			-- tbd.
			local bothDead = (s.a == nil and s.b == nil) and ((s.a_dead and s.b_dead) or s.status == 'dead')
			b.slots = {}
			for i, slot in ipairs({'a', 'b'}) do
				local sl = {text = ''}
				local id = s[slot]
				if hidden then
					sl.text = textOf(txt, 'hidden')
				elseif undrawnSlot(s, slot, drawn) then
					sl.text = textOf(txt, 'tbd')
				elseif id ~= nil then
					sl.text = name(id)
					if type(s.scores) == 'table' and s.scores[i] ~= nil then
						sl.score = tostring(s.scores[i])
					end
					sl.win = s.winner ~= nil and s.winner == id or nil
					if s.status == 'done' and s.loser == id then
						if s.kind == 'dq' then
							sl.score = textOf(txt, 'dq')
						elseif s.kind == 'no_show' then
							sl.score = textOf(txt, 'noshow')
						end
					end
				elseif bothDead then
					sl.text = ''
				elseif s[slot .. '_dead'] then
					sl.text = s.kind == 'bye' and textOf(txt, 'bye') or ''
				elseif loserFeeder[s.id .. ':' .. slot] ~= nil then
					sl.text = fmt(textOf(txt, 'from'), loserFeeder[s.id .. ':' .. slot].id)
				else
					sl.text = textOf(txt, 'tbd')
				end
				b.slots[slot] = sl
			end
			if bothDead and not hidden then
				b.note = textOf(txt, 'dead')
			end
			table.insert(col.boxes, b)
			table.insert(layout.boxes, b)
			layout.byId[s.id] = b
			layout.width = math.max(layout.width, b.x + w)
			layout.height = math.max(layout.height, top + h)
		end
		local first = inCol[c][1]
		col.header = first and txt.round and txt.round(first.round_info) or ''
	end
	if finals then
		-- The losers' final names itself, under the winners' final.
		local lf = layout.cols[1] and layout.cols[1].boxes[2]
		if lf ~= nil then
			table.insert(layout.labels, {text = txt.round and txt.round(lf.set.round_info) or '', x = lf.x, y = lf.y, id = lf.id})
		end
	end
	-- Elbows: from (x+w, cy) right to the middle of the gap, along to the
	-- next set's cy, then right to it.
	local function elbow(s, toId)
		local from, to = layout.byId[s.id], layout.byId[toId]
		if from == nil or to == nil then
			return
		end
		local self = you ~= nil and s.winner ~= nil and s.winner == you and not from.hidden or false
		-- GF1's winner goes on to the reset only when it is played (the
		-- winners' side winning GF1 ends the event: GF2 is dead).
		if self and toId == s.reset_next and to.set ~= nil and to.set.status == 'dead' then
			self = false
		end
		local xm = from.x + w + math.floor(gx / 2)
		local y1, y2 = from.cy, to.cy
		local rects = {
			{from.x + w, y1, xm + lw, y1 + lw},
			{xm, math.min(y1, y2), xm + lw, math.max(y1, y2) + lw},
			{xm, y2, to.x, y2 + lw},
		}
		table.insert(layout.elbows, {from = s.id, to = toId, self = self, rects = rects})
		for _, r in ipairs(rects) do
			table.insert(layout.lines, {r[1], r[2], r[3], r[4], self = self})
		end
	end
	for _, b in ipairs(layout.boxes) do
		local s = b.set
		local nx = s.next and onPage[s.next]
		if nx and linkHolds(s, nx) then
			elbow(s, s.next)
		end
		if s.reset_next and onPage[s.reset_next] then
			elbow(s, s.reset_next)
		end
	end
	return layout
end

-- firstSelection: the box to select first: the player's first ready set,
-- then their first pending set, then the first live set, the first
-- undecided set, the first box. nil for an empty layout.
function C.firstSelection(layout, view)
	local boxes = type(layout) == 'table' and layout.boxes or {}
	local tests = {
		function(b) return b.mine and b.set.status == 'ready' end,
		function(b) return b.mine and b.set.status == 'pending' end,
		function(b) return b.state == 'live' end,
		function(b) return undecided(b.set) end,
		function() return true end,
	}
	for _, test in ipairs(tests) do
		for _, b in ipairs(boxes) do
			if test(b) then
				return b.id
			end
		end
	end
	return nil
end

-- ---------------------------------------------------------------------------
-- Grids: round-robin pools and Swiss

local function standingsById(view)
	local out = {}
	for _, r in ipairs(view.standings or {}) do
		if type(r) == 'table' and r.id ~= nil then
			out[r.id] = r
		end
	end
	return out
end

-- poolGrid: pool p's all-play-all grid. Rows are the pool's players in the
-- pool's fixed order (the draft's before the start); columns are the same
-- players. Returns {kind = 'pool', n, rows, cols} with rows {id, num,
-- name, mine, wins, losses, diff, rank, cells}; a cell is {kind, text, set,
-- live}: kind is diag, pending, win, loss or dead, seen from the row's
-- side (its scores first). floor (optional) marks live sets.
function C.poolGrid(view, p, txt, floor)
	view = type(view) == 'table' and view or {}
	txt = txt or {}
	local fmt = fmtOf(txt)
	local grid = {kind = 'pool', n = p, rows = {}, cols = 0}
	local pools = view.pools
	if view.state == 'open' or pools == nil then
		pools = (view.draft or {}).pools
	end
	local members = type(pools) == 'table' and pools[p] or nil
	if type(members) ~= 'table' then
		return grid
	end
	local by = {}
	for _, e in ipairs(view.entrants or {}) do
		by[e.id] = e
	end
	local name = txt.name or function(id)
		local e = by[id]
		return e and e.name or ''
	end
	local onSetup = {}
	for _, c in ipairs(type(floor) == 'table' and floor.on_setups or {}) do
		if type(c) == 'table' and c.set ~= nil then
			onSetup[c.set] = c
		end
	end
	local pair = {}
	for _, s in ipairs(view.sets or {}) do
		if s.phase == 'pools' and tonumber(s.pool) == p and s.a ~= nil and s.b ~= nil then
			pair[s.a .. '\n' .. s.b] = s
			pair[s.b .. '\n' .. s.a] = s
		end
	end
	local st = standingsById(view)
	grid.cols = #members
	for i, id in ipairs(members) do
		local row = {id = id, num = i, name = name(id), mine = view.you ~= nil and id == view.you, wins = 0, losses = 0,
			diff = 0, cells = {}}
		local r = st[id]
		row.rank = r and tonumber(r.pool_rank) or nil
		for j, other in ipairs(members) do
			local cell
			if i == j then
				cell = {kind = 'diag', text = ''}
			else
				local s = pair[id .. '\n' .. other]
				if s == nil then
					cell = {kind = 'pending', text = textOf(txt, 'pending')}
				else
					cell = {set = s.id}
					local mineFirst = s.a == id
					if s.status == 'done' and s.winner ~= nil then
						local won = s.winner == id
						cell.kind = won and 'win' or 'loss'
						if type(s.scores) == 'table' and s.scores[1] ~= nil then
							-- (No x, y = y, x: the engine's Lua gets that swap
							-- wrong.)
							local own, other = 1, 2
							if not mineFirst then
								own = 2
								other = 1
							end
							local x, y = tonumber(s.scores[own]) or 0, tonumber(s.scores[other]) or 0
							cell.text = fmt(textOf(txt, won and 'win' or 'loss'), x, y)
							row.diff = row.diff + x - y
						else
							cell.text = textOf(txt, won and 'won' or 'lost')
						end
						if won then
							row.wins = row.wins + 1
						else
							row.losses = row.losses + 1
						end
					elseif s.status == 'dead' then
						cell.kind = 'dead'
						cell.text = textOf(txt, 'dead')
					else
						cell.kind = 'pending'
						cell.text = textOf(txt, 'pending')
						cell.live = onSetup[s.id] ~= nil or nil
					end
				end
			end
			row.cells[j] = cell
		end
		table.insert(grid.rows, row)
	end
	return grid
end

-- swissGrid: the Swiss chart. Rows are the standings in placement order;
-- columns are rounds 1..view.swiss.round. A cell is {kind, text, set,
-- opponent}: kind is win, loss (text with the opponent's row number), bye,
-- pending, dead or none (the player has no set that round). Rows carry
-- {id, num, name, mine, wins, losses, buchholz, cells}.
function C.swissGrid(view, txt)
	view = type(view) == 'table' and view or {}
	txt = txt or {}
	local fmt = fmtOf(txt)
	local rounds = tonumber((view.swiss or {}).round) or 0
	local grid = {kind = 'swiss', rows = {}, cols = rounds}
	local by = {}
	for _, e in ipairs(view.entrants or {}) do
		by[e.id] = e
	end
	local name = txt.name or function(id)
		local e = by[id]
		return e and e.name or ''
	end
	local rowOf = {}
	for i, r in ipairs(view.standings or {}) do
		if type(r) == 'table' and r.id ~= nil then
			rowOf[r.id] = i
		end
	end
	-- Each player's set of each round.
	local setOf = {}
	for _, s in ipairs(view.sets or {}) do
		if s.phase == 'swiss' then
			local r = tonumber(s.round) or 0
			for _, slot in ipairs({'a', 'b'}) do
				if s[slot] ~= nil then
					setOf[s[slot] .. '\n' .. r] = s
				end
			end
		end
	end
	for i, r in ipairs(view.standings or {}) do
		if type(r) == 'table' and r.id ~= nil then
			local id = r.id
			local row = {id = id, num = i, name = name(id), mine = view.you ~= nil and id == view.you,
				wins = tonumber(r.wins) or 0, losses = tonumber(r.losses) or 0, buchholz = tonumber(r.buchholz) or 0,
				cells = {}}
			for rd = 1, rounds do
				local s = setOf[id .. '\n' .. rd]
				local cell
				if s == nil then
					cell = {kind = 'none', text = ''}
				elseif s.kind == 'bye' or tostring(s.id):match('%-bye$') then
					cell = {kind = 'bye', text = textOf(txt, 'bye'), set = s.id}
				else
					local opp = s.a == id and s.b or s.a
					cell = {set = s.id, opponent = opp}
					if s.status == 'done' and s.winner ~= nil then
						local won = s.winner == id
						cell.kind = won and 'win' or 'loss'
						cell.text = fmt(textOf(txt, won and 'swisswin' or 'swissloss'), rowOf[opp] or 0)
					elseif s.status == 'dead' then
						cell.kind = 'dead'
						cell.text = textOf(txt, 'dead')
					else
						cell.kind = 'pending'
						cell.text = textOf(txt, 'pending')
					end
				end
				row.cells[rd] = cell
			end
			table.insert(grid.rows, row)
		end
	end
	return grid
end

-- ---------------------------------------------------------------------------
-- Navigation and cameras

local function nearestIn(col, cy)
	local best, bestD
	for _, b in ipairs(col and col.boxes or {}) do
		local d = math.abs(b.cy - cy)
		if bestD == nil or d < bestD then
			best, bestD = b, d
		end
	end
	return best
end

-- move: the box id the cursor goes to from selId. dir is up, down, left
-- or right. Up and down step through the column; with wrap, the end of a
-- column goes on to the first box of the next column (down) or the last
-- of the previous one (up), so up and down alone reach every box. Right
-- follows the set's next on the page (else the nearest box in y in the
-- next column); left goes to the feeder of slot a, else of slot b, else
-- the nearest box in y in the previous column. The selection stays when
-- there is nowhere to go.
function C.move(layout, selId, dir, wrap)
	local b = type(layout) == 'table' and layout.byId[selId] or nil
	if b == nil then
		return C.firstSelection(layout, {}) or selId
	end
	local cols = layout.cols
	local col = cols[b.col]
	if dir == 'down' then
		if col.boxes[b.k + 1] then
			return col.boxes[b.k + 1].id
		end
		if wrap ~= false then
			for c = b.col + 1, #cols do
				if cols[c].boxes[1] then
					return cols[c].boxes[1].id
				end
			end
		end
	elseif dir == 'up' then
		if b.k > 1 then
			return col.boxes[b.k - 1].id
		end
		if wrap ~= false then
			for c = b.col - 1, 1, -1 do
				local list = cols[c].boxes
				if list[#list] then
					return list[#list].id
				end
			end
		end
	elseif dir == 'right' then
		local s = b.set
		for _, id in ipairs({s.next, s.reset_next}) do
			local t = layout.byId[id]
			if t ~= nil and t.col > b.col then
				return t.id
			end
		end
		local n = nearestIn(cols[b.col + 1], b.cy)
		if n then
			return n.id
		end
	elseif dir == 'left' then
		local found = {}
		for _, x in ipairs(layout.boxes) do
			local s = x.set
			if x.col < b.col then
				if s.next == selId then
					found[s.next_slot or 'a'] = found[s.next_slot or 'a'] or x
				elseif s.reset_next == selId then
					found.reset = found.reset or x
				end
			end
		end
		local f = found.a or found.b or found.reset
		if f then
			return f.id
		end
		local n = nearestIn(cols[b.col - 1], b.cy)
		if n then
			return n.id
		end
	end
	return selId
end

-- camera: the scroll position {x, y} that keeps the selected box (and 4 px
-- around it) inside a window of winW x winH chart pixels, moving cam as
-- little as it can. Clamped to the chart, so a chart that fits stays at
-- 0, 0.
function C.camera(layout, selId, cam, winW, winH)
	cam = cam or {x = 0, y = 0}
	local x, y = cam.x or 0, cam.y or 0
	local b = type(layout) == 'table' and layout.byId[selId] or nil
	if b ~= nil then
		local pad = 4
		if b.x - pad < x then
			x = b.x - pad
		elseif b.x + b.w + pad > x + winW then
			x = b.x + b.w + pad - winW
		end
		if b.y - pad < y then
			y = b.y - pad
		elseif b.y + b.h + pad > y + winH then
			y = b.y + b.h + pad - winH
		end
	end
	local maxX = math.max(0, (layout and layout.width or 0) - winW)
	local maxY = math.max(0, (layout and layout.height or 0) - winH)
	x = math.max(0, math.min(maxX, math.floor(x)))
	y = math.max(0, math.min(maxY, math.floor(y)))
	return {x = x, y = y}
end

-- boardCameras: the venue board's views of a bracket layout, at most max
-- scroll positions {x, y} of a winW x winH window: from the leftmost
-- column that still has a set to play (or one on a setup), the
-- window-tall tiles, top to bottom, that show such a set. Tiles step by
-- whole rows of the first column, so a box is cut at most at the bottom.
-- A bracket with nothing left to play gives one view: its last column's
-- first box (the final). An empty layout or max 0 gives none.
function C.boardCameras(layout, winW, winH, max)
	local out = {}
	max = math.floor(tonumber(max) or 0)
	if type(layout) ~= 'table' or #(layout.boxes or {}) == 0 or max <= 0 then
		return out
	end
	local function open(b)
		return undecided(b.set) or b.state == 'live'
	end
	local first
	for c, col in ipairs(layout.cols) do
		for _, b in ipairs(col.boxes) do
			if first == nil and open(b) then
				first = c
			end
		end
	end
	local maxX = math.max(0, layout.width - winW)
	local maxY = math.max(0, layout.height - winH)
	if first == nil then
		local last = layout.cols[#layout.cols].boxes[1]
		table.insert(out, C.camera(layout, last.id, {x = maxX, y = 0}, winW, winH))
		return out
	end
	local x = math.max(0, math.min(maxX, layout.cols[first].x))
	local unit = layout.unit or (layout.h + 4)
	local step = math.max(unit, math.floor(winH / unit) * unit)
	local y = 0
	while #out < max do
		local ty = math.min(y, maxY)
		for _, b in ipairs(layout.boxes) do
			if open(b) and b.x + b.w > x and b.x < x + winW and b.y + b.h > ty and b.y < ty + winH then
				table.insert(out, {x = x, y = ty})
				break
			end
		end
		if ty >= maxY then
			break
		end
		y = y + step
	end
	if #out == 0 then
		table.insert(out, {x = x, y = 0})
	end
	return out
end

-- gridMove: the cell {row, col} the cursor goes to in a grid. Up and down
-- move rows (with wrap, the end of a column goes on to the next or
-- previous column); left and right move columns. It stays at the edges.
function C.gridMove(grid, sel, dir, wrap)
	local rows, cols = #(grid and grid.rows or {}), grid and grid.cols or 0
	if rows == 0 or cols == 0 then
		return {row = 1, col = 1}
	end
	local r = math.max(1, math.min(rows, sel and sel.row or 1))
	local c = math.max(1, math.min(cols, sel and sel.col or 1))
	if dir == 'down' then
		if r < rows then
			r = r + 1
		elseif wrap ~= false and c < cols then
			c = c + 1
			r = 1
		end
	elseif dir == 'up' then
		if r > 1 then
			r = r - 1
		elseif wrap ~= false and c > 1 then
			c = c - 1
			r = rows
		end
	elseif dir == 'right' then
		c = math.min(cols, c + 1)
	elseif dir == 'left' then
		c = math.max(1, c - 1)
	end
	return {row = r, col = c}
end

-- gridCamera: the scroll {x, y} of a grid's cells for the cell sel. gg is
-- the geometry {namew, cw, ch, extra}: the name column (which does not
-- scroll), the cell size and the width of the totals after the cells. The
-- window is winW x winH, the name column included. On the last column the
-- camera goes on to the totals (as far as the cell's left edge allows), as
-- the cursor cannot reach them.
function C.gridCamera(grid, sel, cam, gg, winW, winH)
	cam = cam or {x = 0, y = 0}
	local x, y = cam.x or 0, cam.y or 0
	local namew, cw, ch = gg.namew or 0, gg.cw or 22, gg.ch or 12
	local rows, cols = #(grid and grid.rows or {}), grid and grid.cols or 0
	local viewW = math.max(0, winW - namew)
	local contentW = cols * cw + (gg.extra or 0)
	local contentH = rows * ch
	if sel ~= nil and rows > 0 and cols > 0 then
		local cx, cy = (sel.col - 1) * cw, (sel.row - 1) * ch
		if cx < x then
			x = cx
		elseif cx + cw > x + viewW then
			x = cx + cw - viewW
		end
		if sel.col >= cols then
			x = math.max(x, math.min(cx, contentW - viewW))
		end
		if cy < y then
			y = cy
		elseif cy + ch > y + winH then
			y = cy + ch - winH
		end
	end
	x = math.max(0, math.min(math.max(0, contentW - viewW), math.floor(x)))
	y = math.max(0, math.min(math.max(0, contentH - winH), math.floor(y)))
	return {x = x, y = y}
end

-- clip: the rectangle x1, y1, x2, y2 (x2, y2 exclusive) cut to the window
-- win = {x1, y1, x2, y2}; nil when nothing is left.
function C.clip(x1, y1, x2, y2, win)
	if win ~= nil then
		x1 = math.max(x1, win[1])
		y1 = math.max(y1, win[2])
		x2 = math.min(x2, win[3])
		y2 = math.min(y2, win[4])
	end
	if x2 <= x1 or y2 <= y1 then
		return nil
	end
	return x1, y1, x2, y2
end

return C
