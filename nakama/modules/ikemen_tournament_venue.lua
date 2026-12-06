-- SPDX-License-Identifier: MIT
-- Tournaments (phase 2): the venue of a tournament, its setups and the
-- calls of sets to them, for the tournament server (ikemen_tournament.lua).
--
-- This file is plain Lua with no Nakama calls (it requires only the core),
-- so that it can be tested offline. The server stores one venue record per
-- tournament (ikemen_tournament_venue/<tournament id>):
--
--   settings    auto_call (true), noshow_seconds (600; 0: no timer),
--               setup_mode ("approve" | "open": joins are approved at once,
--               for closed LANs only), stream_takes ("any" | "marked"),
--               online_calls ("off" | "all": every call is online |
--               "overflow": setups first, then online), host ("a" | "b":
--               the player who hosts an online set's session)
--   setups      the machines sets are played on: {id ("s1"), user_id, name,
--               number (0 while pending), state ("pending" | "ready"),
--               stream, paused, joined}
--   calls       at most one per setup and one per set: {set, gen, a, b,
--               setup, at, state ("called" | "playing"), a_here, b_here,
--               started, by ("auto" | "organiser")}. An online call (the
--               set is played between its players' own games) has no
--               setup and online = true, the rules, best_of, sides and
--               host frozen at the call, test_ai (levels the server
--               allowed), session (the match id) and session_at, since
--               (when it last went back to called), attempts, left
--               ({a, b}: who left the session), played (a game was
--               played in it: the session's first valid rematch choice,
--               or both games' live score from it), scored ({session, a,
--               b}: whose game sent a live score of a game from that
--               session) and games (the live score)
--   holds       set -> gen: kept out of the queue while that gen lasts
--   marks       set -> true: sets for the stream setup
--   ended       setup -> {set, gen, reason, at}: why its last call went;
--               "o:" .. set for an online call (kept an hour)
--   recent      the last results of called sets (at most V.RECENT)
--   conflicts   late claims that differ from a result the server made
--               (by = "auto"): {set, gen, entrant, winner, scores, at},
--               at most V.CONFLICTS, until an organiser dismisses them
--
-- Every call is bound to a set's generation (s.gen, from the core): when
-- the set leaves ready, gets a result or a new gen, reconcile ends the
-- call, so a late report of the setup can never land on a new pairing.
-- Presence (whether a setup is online) is never stored: the server keeps
-- it in its local cache and passes it in.

local core = require("ikemen_tournament_core")

local V = {}

V.VERSION = 1
V.RECENT = 16
V.NAME_CHARS = 24
V.NUMBER_MAX = 999

V.DEFAULT_SETTINGS = {
    auto_call = true, noshow_seconds = 600, setup_mode = "approve", stream_takes = "any", online_calls = "off", host = "a",
}
-- The values of online_calls.
V.ONLINE_MODES = { off = true, all = true, overflow = true }
-- The most online calls at once on the server, over all its tournaments
-- (the server's IKEMEN_TOURNAMENT_ONLINE_CALLS passes its own), the conflicts kept, and the failed sessions of a call
-- before the organisers are asked (noconnect).
V.ONLINE_CALLS = 64
V.CONFLICTS = 16
V.ATTEMPTS = 3
-- How long an online call's ended reason is kept (seconds).
V.ENDED_ONLINE_SECONDS = 3600

-- The reasons a call ended.
V.REASONS = { recorded = true, organiser = true, disputed = true, uncalled = true, removed = true, changed = true }

local function invalid(msg)
    return nil, msg, "invalid"
end

local function state_err(msg)
    return nil, msg, "state"
end

local function missing(msg)
    return nil, msg, "missing"
end

local function is_list(x)
    return type(x) == "table"
end

-- ---------------------------------------------------------------------------
-- The record

function V.new(tid)
    return V.ensure({ v = V.VERSION, tid = tid })
end

-- ensure fills in every table and setting a stored record lacks (storage
-- drops empty tables).
function V.ensure(v)
    v.v = v.v or V.VERSION
    v.settings = is_list(v.settings) and v.settings or {}
    for k, d in pairs(V.DEFAULT_SETTINGS) do
        if v.settings[k] == nil then
            v.settings[k] = d
        end
    end
    v.next_setup = tonumber(v.next_setup) or 1
    v.setups = is_list(v.setups) and v.setups or {}
    v.calls = is_list(v.calls) and v.calls or {}
    v.holds = is_list(v.holds) and v.holds or {}
    v.marks = is_list(v.marks) and v.marks or {}
    v.ended = is_list(v.ended) and v.ended or {}
    v.recent = is_list(v.recent) and v.recent or {}
    v.conflicts = is_list(v.conflicts) and v.conflicts or {}
    for _, s in ipairs(v.setups) do
        s.number = tonumber(s.number) or 0
        s.state = s.state or "pending"
        s.stream = s.stream == true
        s.paused = s.paused == true
    end
    for _, c in ipairs(v.calls) do
        c.a_here = c.a_here == true
        c.b_here = c.b_here == true
        c.state = c.state or "called"
        if c.online then
            c.attempts = tonumber(c.attempts) or 0
            c.played = c.played == true
            c.scored = is_list(c.scored) and c.scored or nil
            c.left = is_list(c.left) and c.left or {}
            c.left.a, c.left.b = c.left.a == true, c.left.b == true
            c.test_ai = is_list(c.test_ai) and c.test_ai or {}
            c.sides = is_list(c.sides) and c.sides or {}
            c.rules = is_list(c.rules) and c.rules or {}
        end
    end
    return v
end

-- ended_key: where v.ended keeps why call went: its setup, or "o:" .. set
-- for an online call.
function V.ended_key(call)
    if call.online then
        return "o:" .. tostring(call.set)
    end
    return call.setup
end

-- check_code: the four digits a setup shows, which the organiser matches
-- to the setup list (never stored).
function V.check_code(tid, user_id)
    return string.format("%04d", core.hash(tostring(user_id) .. ":" .. tostring(tid)) % 10000)
end

-- ---------------------------------------------------------------------------
-- Lookups

function V.setup_of(v, user_id)
    if user_id == nil or user_id == "" then
        return nil
    end
    for i, s in ipairs(v.setups) do
        if s.user_id == user_id then
            return s, i
        end
    end
    return nil
end

function V.find_setup(v, id)
    for i, s in ipairs(v.setups) do
        if s.id == id then
            return s, i
        end
    end
    return nil
end

function V.call_for_set(v, set)
    for i, c in ipairs(v.calls) do
        if c.set == set then
            return c, i
        end
    end
    return nil
end

function V.call_for_setup(v, sid)
    if sid == nil then
        return nil
    end
    for i, c in ipairs(v.calls) do
        if c.setup == sid then
            return c, i
        end
    end
    return nil
end

-- busy: the set of entrant ids in a call.
function V.busy(v)
    local out = {}
    for _, c in ipairs(v.calls) do
        if c.a then
            out[c.a] = true
        end
        if c.b then
            out[c.b] = true
        end
    end
    return out
end

-- lookups: t's sets and entrants by id and its round names, for the many
-- lookups of one queue, call or view. core.find_set, find_entrant and
-- round_info rebuild the indexes on every call, which costs a pass over
-- the whole tournament per row: the venue ensures t once per entry point
-- and looks up here.
local function lookups(t)
    core.ensure(t)
    local sets, entrants = core.index(t)
    return { sets = sets, entrants = entrants, round = core.round_namer(t) }
end

-- owner: the player of entrant ids a or b whose account is setup's, or
-- nil: a player's own setup is never given their set.
local function owner(L, setup, a, b)
    local u = setup and setup.user_id
    if u == nil or u == "" then
        return nil
    end
    for _, id in ipairs({ a or false, b or false }) do
        local e = id and L.entrants[id]
        if e and e.user_id == u then
            return e
        end
    end
    return nil
end

-- setups_by_id: v's setups by id.
local function setups_by_id(v)
    local out = {}
    for _, s in ipairs(v.setups) do
        out[s.id] = s
    end
    return out
end

-- ---------------------------------------------------------------------------
-- Setups

local function clean_name(name)
    local n, err = core.text_field(name, "name", V.NAME_CHARS)
    if n == nil then
        return invalid(err)
    end
    return n
end

local function number_taken(v, number, except)
    for _, s in ipairs(v.setups) do
        if s.id ~= except and s.state == "ready" and s.number == number then
            return s
        end
    end
    return nil
end

-- next_number: the smallest setup number no ready setup has.
function V.next_number(v)
    for n = 1, V.NUMBER_MAX do
        if not number_taken(v, n) then
            return n
        end
    end
    return nil
end

local function clean_number(v, number, except)
    local n, err = core.whole(number, "number", 1, V.NUMBER_MAX)
    if n == nil then
        return invalid(err or "number is missing")
    end
    if number_taken(v, n, except) then
        return state_err(string.format("SETUP %d is taken", n))
    end
    return n
end

-- count_state: how many of v's setups are in state.
local function count_state(v, state)
    local n = 0
    for _, s in ipairs(v.setups) do
        if s.state == state then
            n = n + 1
        end
    end
    return n
end

-- add_setup registers user_id's machine (name: what it calls itself) and
-- returns its setup: the one it has already, if any. approved makes it
-- ready at once, with the next free number. cap is the most ready setups
-- (64 by default) and pending_cap the most pending ones (cap by default):
-- a cap of their own, so that accounts joining and never approved cannot
-- leave the approved setups without room.
function V.add_setup(v, user_id, name, cap, approved, now, pending_cap)
    local have = V.setup_of(v, user_id)
    if have then
        return have
    end
    cap = cap or 64
    if not approved then
        local pending = count_state(v, "pending")
        if pending >= (pending_cap or cap) then
            return nil, string.format("this tournament has %d setups waiting for approval: an organiser approves or removes them",
                pending), "full"
        end
    end
    local clean, err, kind = clean_name(name)
    if clean == nil then
        return nil, err, kind
    end
    local s = {
        id = "s" .. tostring(v.next_setup), user_id = user_id, name = clean, number = 0, state = "pending",
        stream = false, paused = false, joined = now,
    }
    v.next_setup = v.next_setup + 1
    v.setups[#v.setups + 1] = s
    if approved then
        local ok, msg, k = V.approve(v, s.id, nil, clean ~= "" and clean or nil, cap)
        if not ok then
            table.remove(v.setups)
            return nil, msg, k
        end
    end
    return s
end

-- approve makes a pending setup ready, with number (the next free one by
-- default) and name ("SETUP <number>" by default), while fewer than cap
-- (64 by default) setups are ready.
function V.approve(v, sid, number, name, cap)
    local s = V.find_setup(v, sid)
    if not s then
        return missing("no setup " .. tostring(sid))
    end
    if s.state == "ready" then
        return state_err(string.format("%s is approved already", s.name))
    end
    local ready = count_state(v, "ready")
    if ready >= (cap or 64) then
        return nil, string.format("this tournament has %d setups, the most it takes", ready), "full"
    end
    local n, err, kind
    if number == nil then
        n = V.next_number(v)
        if not n then
            return state_err("every setup number is taken")
        end
    else
        n, err, kind = clean_number(v, number, s.id)
        if not n then
            return nil, err, kind
        end
    end
    -- The name the setup joined with stays unless the organiser gives one.
    local clean = s.name or ""
    if name ~= nil then
        clean, err, kind = clean_name(name)
        if clean == nil then
            return nil, err, kind
        end
    end
    s.state = "ready"
    s.number = n
    s.name = clean ~= "" and clean or ("SETUP " .. n)
    return s
end

local EDIT_KEYS = { number = true, name = true, stream = true, paused = true }

-- edit changes a setup's number, name, stream flag (one stream setup:
-- setting it moves the flag) and paused flag.
function V.edit(v, sid, fields)
    local s = V.find_setup(v, sid)
    if not s then
        return missing("no setup " .. tostring(sid))
    end
    if type(fields) ~= "table" then
        return invalid("the changes must be an object")
    end
    for k in pairs(fields) do
        if not EDIT_KEYS[k] then
            return invalid("unknown setup field " .. tostring(k))
        end
    end
    local number, name
    local err, kind
    if fields.number ~= nil then
        if s.state ~= "ready" then
            return state_err("approve the setup first: it gets its number then")
        end
        number, err, kind = clean_number(v, fields.number, s.id)
        if not number then
            return nil, err, kind
        end
    end
    if fields.name ~= nil then
        name, err, kind = clean_name(fields.name)
        if name == nil then
            return nil, err, kind
        end
        if name == "" then
            return invalid("name is empty")
        end
    end
    for _, f in ipairs({ "stream", "paused" }) do
        if fields[f] ~= nil and type(fields[f]) ~= "boolean" then
            return invalid(f .. " must be true or false")
        end
    end
    s.number = number or s.number
    s.name = name or s.name
    if fields.stream ~= nil then
        if fields.stream then
            for _, o in ipairs(v.setups) do
                o.stream = false
            end
        end
        s.stream = fields.stream
    end
    if fields.paused ~= nil then
        s.paused = fields.paused
    end
    return s
end

-- remove takes a setup away; reconcile ends its call ("removed").
function V.remove(v, sid)
    local s, i = V.find_setup(v, sid)
    if not s then
        return missing("no setup " .. tostring(sid))
    end
    table.remove(v.setups, i)
    if V.call_for_setup(v, sid) then
        -- Who to tell, once reconcile ends the call.
        v.removed = is_list(v.removed) and v.removed or {}
        v.removed[sid] = s.user_id
    end
    return s
end

-- ---------------------------------------------------------------------------
-- The queue

local function other_slot(slot)
    return slot == "a" and "b" or "a"
end

-- The sets waiting on s's result: next or loser sets still pending (not in
-- a redraw group still to draw) with a player already in their other slot.
local function holding(t, L, s)
    local n = 0
    for _, p in ipairs({ { s.next, s.next_slot }, { s.loser_next, s.loser_slot } }) do
        local target = p[1] and L.sets[p[1]]
        if target and target.status == "pending" and not (target.group and not t.drawn[target.group])
            and target[other_slot(p[2])] ~= nil then
            n = n + 1
        end
    end
    return n
end

-- The wave of each set: in a bracket, one more than the latest of the sets
-- that feed it (bracket order); in pools and Swiss, its round.
local function waves(t)
    local feeders = core.feeders(t)
    local memo = {}
    local function wave(s, depth)
        if memo[s.id] then
            return memo[s.id]
        end
        local w = 1
        if s.phase ~= "bracket" then
            w = tonumber(s.round) or 1
        elseif depth < 512 then
            for _, f in ipairs(feeders[s.id] or {}) do
                if f.phase == s.phase then
                    w = math.max(w, wave(f, depth + 1) + 1)
                end
            end
        end
        memo[s.id] = w
        return w
    end
    return function(s)
        return wave(s, 0)
    end
end

local function has_claims(s)
    return type(s.claims) == "table" and next(s.claims) ~= nil
end

-- queue: the sets that can be called, in the order they are: wave, then
-- the sets holding up the bracket, then the oldest ready (gen), then the
-- order of t.sets. Each item is {set, gen, a, b, wave, holding, marked,
-- held}. include_held lists the sets on hold too (held = true), for the
-- organiser's desk; the calls never take them.
local function queue_in(t, v, include_held, L)
    local busy = V.busy(v)
    local called = {}
    for _, c in ipairs(v.calls) do
        called[c.set] = true
    end
    local wave = waves(t)
    local items = {}
    for i, s in ipairs(t.sets) do
        if s.status == "ready" and s.gen ~= nil and s.a and s.b and not called[s.id] and not s.disputed
            and not has_claims(s) and not busy[s.a] and not busy[s.b] then
            local held = v.holds[s.id] ~= nil and v.holds[s.id] == s.gen
            if include_held or not held then
                items[#items + 1] = {
                    set = s.id, gen = s.gen, a = s.a, b = s.b, wave = wave(s), holding = holding(t, L, s),
                    marked = v.marks[s.id] == true, held = held or nil, index = i,
                }
            end
        end
    end
    table.sort(items, function(x, y)
        if x.wave ~= y.wave then
            return x.wave < y.wave
        end
        if x.holding ~= y.holding then
            return x.holding > y.holding
        end
        if x.gen ~= y.gen then
            return x.gen < y.gen
        end
        return x.index < y.index
    end)
    return items
end

-- V.queue: queue_in with t's lookups.
function V.queue(t, v, include_held)
    return queue_in(t, v, include_held, lookups(t))
end

-- ---------------------------------------------------------------------------
-- Calls

-- add_call calls queue item c (a set ready at gen) to setup.
local function add_call(v, c, setup, now, by)
    local call = {
        set = c.set, gen = c.gen, a = c.a, b = c.b, setup = setup.id, at = now, state = "called",
        a_here = false, b_here = false, by = by or "auto",
    }
    v.calls[#v.calls + 1] = call
    v.ended[setup.id] = nil
    return call
end

local function call_event(call, setup)
    return {
        kind = "call", setup = setup.id, user_id = setup.user_id, set = call.set, gen = call.gen, a = call.a, b = call.b,
        number = setup.number, name = setup.name,
    }
end

-- The set rules of t.rules (phase 3): not match fields, so they stay out
-- of an online call's frozen rules and go in its sides.
local SET_RULE_KEYS = { switch_sides = true, winner_keeps_selection = true }

-- online_fields: what an online call of set s freezes: the event's match
-- rules, the set's best-of and the side rules (opts.rules, opts.best_of(s)
-- and opts.sides when given, else from t).
local function online_fields(t, s, opts)
    opts = opts or {}
    local rules = opts.rules
    if rules == nil then
        rules = {}
        for k, x in pairs(t.rules or {}) do
            if not SET_RULE_KEYS[k] then
                rules[k] = core.copy(x)
            end
        end
    end
    local best_of
    if opts.best_of then
        best_of = opts.best_of(s)
    else
        best_of = core.set_best_of(t, s)
    end
    local sides = opts.sides or {
        switch = (t.rules or {}).switch_sides == true, keep = (t.rules or {}).winner_keeps_selection == true,
    }
    return core.copy(rules), best_of, { switch = sides.switch == true, keep = sides.keep == true }
end

-- add_online_call calls queue item c (a set ready at gen) to its players'
-- own games.
local function add_online_call(t, v, c, set, now, by, opts)
    local rules, best_of, sides = online_fields(t, set, opts)
    local call = {
        set = c.set, gen = c.gen, a = c.a, b = c.b, online = true, at = now, since = now, state = "called",
        a_here = false, b_here = false, by = by or "auto", rules = rules, best_of = best_of, sides = sides,
        host = v.settings.host == "b" and "b" or "a", test_ai = {}, attempts = 0, left = { a = false, b = false },
        played = false,
    }
    v.calls[#v.calls + 1] = call
    v.ended["o:" .. c.set] = nil
    return call
end

local function online_event(call)
    return { kind = "call", online = true, set = call.set, gen = call.gen, a = call.a, b = call.b }
end

-- online_count: the online calls of v.
local function online_count(v)
    local n = 0
    for _, c in ipairs(v.calls) do
        if c.online then
            n = n + 1
        end
    end
    return n
end

-- elsewhere: the online calls of the server's other tournaments
-- (opts.elsewhere(), a function, as the cap is the server's), 0 without.
local function elsewhere(opts)
    if type(opts.elsewhere) ~= "function" then
        return 0
    end
    return math.max(0, tonumber(opts.elsewhere()) or 0)
end

-- assign calls the queue's sets to the free setups (ready, not paused,
-- online, without a call), and returns the events: {kind = "call", ...}.
-- online[setup id] tells whether a setup is online; owner_of(entrant id)
-- gives the user an entrant is linked to: a player's own setup never gets
-- their set. Marked sets wait for the stream setup when there is one; it
-- takes other sets when none marked waits (stream_takes = "any").
--
-- With online_calls on, a third pass calls the sets left (every set, for
-- "all": setups are not used) to their two players' own games, when both
-- are linked: {kind = "call", online = true, ...}. opts: cap (the most
-- online calls at once on the server, V.ONLINE_CALLS by default; 0:
-- none), elsewhere (a function: the online calls of the server's other
-- tournaments, which count against cap; called at most once, and only
-- when a set could be called online), and rules, best_of(s) and sides
-- for the frozen fields (from t by default).
function V.assign(t, v, now, online, owner_of, opts)
    local events = {}
    if t.state ~= "running" then
        return events
    end
    opts = opts or {}
    online = online or {}
    local L = lookups(t)
    owner_of = owner_of or function(id)
        local e = id and L.entrants[id]
        return e and e.user_id ~= "" and e.user_id or nil
    end
    local mode = v.settings.online_calls
    if not V.ONLINE_MODES[mode] then
        mode = "off"
    end
    local free, stream_setup, stream = {}, nil, nil
    local has_call = {}
    for _, c in ipairs(v.calls) do
        if c.setup then
            has_call[c.setup] = true
        end
    end
    if mode ~= "all" then
        for _, s in ipairs(v.setups) do
            if s.state == "ready" and s.stream then
                stream_setup = s
            end
            if s.state == "ready" and not s.paused and online[s.id] and not has_call[s.id] then
                if s.stream then
                    stream = s
                else
                    free[#free + 1] = s
                end
            end
        end
    end
    table.sort(free, function(x, y)
        if x.number ~= y.number then
            return x.number < y.number
        end
        return x.id < y.id
    end)
    if #free == 0 and not stream and mode == "off" then
        return events
    end
    local busy = V.busy(v)
    local cands = queue_in(t, v, false, L)
    local function owned(setup, c)
        local u = setup.user_id
        if u == nil or u == "" then
            return false
        end
        return owner_of(c.a) == u or owner_of(c.b) == u
    end
    local function call(c, setup)
        local made = add_call(v, c, setup, now, "auto")
        busy[c.a], busy[c.b] = true, true
        events[#events + 1] = call_event(made, setup)
    end
    local waiting_marked = false
    local rest = {}
    local waiting = {}
    if mode == "all" then
        rest = cands
    else
        for _, c in ipairs(cands) do
            if c.marked and stream_setup and not owned(stream_setup, c) then
                if stream and not busy[c.a] and not busy[c.b] then
                    call(c, stream)
                    stream = nil
                else
                    -- It waits for the stream setup, online calls or not.
                    waiting_marked = true
                    waiting[c.set] = true
                end
            else
                -- Unmarked, or marked but the stream setup is one of its
                -- players' own: the other setups take it.
                rest[#rest + 1] = c
            end
        end
        for _, c in ipairs(rest) do
            if #free == 0 and not stream then
                break
            end
            if not busy[c.a] and not busy[c.b] then
                local target, at
                for i, s in ipairs(free) do
                    if not owned(s, c) then
                        target, at = s, i
                        break
                    end
                end
                if target then
                    table.remove(free, at)
                elseif v.settings.stream_takes == "any" and stream and not waiting_marked and not owned(stream, c) then
                    target = stream
                    stream = nil
                end
                if target then
                    call(c, target)
                end
            end
        end
    end
    if mode == "off" then
        return events
    end
    -- Pass 3: online. The cap is the server's: the other tournaments'
    -- online calls count too (asked only when a set could be called).
    local cap = tonumber(opts.cap) or V.ONLINE_CALLS
    local count = online_count(v)
    local asked = false
    for _, c in ipairs(rest) do
        if count >= cap then
            break
        end
        if not busy[c.a] and not busy[c.b] and not waiting[c.set] and owner_of(c.a) and owner_of(c.b) then
            if not asked then
                asked = true
                count = count + elsewhere(opts)
                if count >= cap then
                    break
                end
            end
            local made = add_online_call(t, v, c, L.sets[c.set], now, "auto", opts)
            busy[c.a], busy[c.b] = true, true
            count = count + 1
            events[#events + 1] = online_event(made)
        end
    end
    return events
end

-- name_of: an entrant's name, for messages.
local function name_of(L, id)
    local e = id and L.entrants[id]
    return e and e.name or tostring(id)
end

local function setup_label(s)
    return s.name ~= "" and s.name or ("SETUP " .. tostring(s.number))
end

-- manual_call calls set_id to setup sid (the organiser's): the set must be
-- one the queue could take (holds and the order do not matter), and the
-- setup ready without a call (offline or paused is fine) and not one of
-- the set's players' own. Returns the call and its events.
function V.manual_call(t, v, set_id, sid, now)
    local L = lookups(t)
    local s = L.sets[set_id]
    if not s then
        return missing("no set " .. tostring(set_id))
    end
    if s.status ~= "ready" or s.gen == nil or not s.a or not s.b then
        return state_err(string.format("set %s is not ready", s.id))
    end
    if s.disputed or has_claims(s) then
        return state_err(string.format("set %s has claims or a dispute: report it", s.id))
    end
    local setup = V.find_setup(v, sid)
    if not setup then
        return missing("no setup " .. tostring(sid))
    end
    if setup.state ~= "ready" then
        return state_err(string.format("%s is not approved", setup_label(setup)))
    end
    local own = owner(L, setup, s.a, s.b)
    if own then
        return state_err(string.format("%s is %s's machine", setup_label(setup), own.name))
    end
    if V.call_for_setup(v, sid) then
        return state_err(string.format("%s has a set", setup_label(setup)))
    end
    local on = V.call_for_set(v, s.id)
    if on and on.online then
        return state_err(string.format("set %s is called online", s.id))
    elseif on then
        local where = V.find_setup(v, on.setup)
        return state_err(string.format("set %s is called to %s", s.id, where and setup_label(where) or on.setup))
    end
    for _, c in ipairs(v.calls) do
        for _, p in ipairs({ s.a, s.b }) do
            if c.a == p or c.b == p then
                if c.online then
                    return state_err(string.format("%s is playing set %s online", name_of(L, p), c.set))
                end
                local where = V.find_setup(v, c.setup)
                return state_err(string.format("%s is playing on %s", name_of(L, p), where and setup_label(where) or c.setup))
            end
        end
    end
    local call = add_call(v, { set = s.id, gen = s.gen, a = s.a, b = s.b }, setup, now, "organiser")
    return call, { call_event(call, setup) }
end

-- manual_online_call calls set_id to its players' own games (the
-- organiser's): the set must be one the queue could take (holds and the
-- order do not matter), both players linked and in no other call, and
-- fewer than cap online calls running on the server (with
-- opts.elsewhere). opts as assign's. Returns the call
-- and its events.
function V.manual_online_call(t, v, set_id, now, opts)
    opts = opts or {}
    local L = lookups(t)
    local s = L.sets[set_id]
    if not s then
        return missing("no set " .. tostring(set_id))
    end
    if s.status ~= "ready" or s.gen == nil or not s.a or not s.b then
        return state_err(string.format("set %s is not ready", s.id))
    end
    if s.disputed or has_claims(s) then
        return state_err(string.format("set %s has claims or a dispute: report it", s.id))
    end
    if V.call_for_set(v, s.id) then
        return state_err(string.format("set %s is called already", s.id))
    end
    for _, p in ipairs({ s.a, s.b }) do
        local e = L.entrants[p]
        if not e or (e.user_id or "") == "" then
            return state_err(string.format("%s has no account linked: an online set needs both players' accounts",
                name_of(L, p)))
        end
    end
    local busy = V.busy(v)
    for _, p in ipairs({ s.a, s.b }) do
        if busy[p] then
            return state_err(string.format("%s is in another call", name_of(L, p)))
        end
    end
    local cap = tonumber(opts.cap) or V.ONLINE_CALLS
    if online_count(v) >= cap or online_count(v) + elsewhere(opts) >= cap then
        return nil, string.format("this server runs at most %d online sets at once", cap), "full"
    end
    local call = add_online_call(t, v, { set = s.id, gen = s.gen, a = s.a, b = s.b }, s, now, "organiser", opts)
    return call, { online_event(call) }
end

-- uncall takes a call back ("uncalled"); hold (true by default) keeps the
-- set out of the queue for this gen. Returns the events.
function V.uncall(t, v, set_id, now, hold)
    local c, i = V.call_for_set(v, set_id)
    if not c then
        return state_err(string.format("set %s is not called", tostring(set_id)))
    end
    table.remove(v.calls, i)
    local setup = V.find_setup(v, c.setup)
    v.ended[V.ended_key(c)] = { set = c.set, gen = c.gen, reason = "uncalled", at = now }
    if hold ~= false then
        v.holds[c.set] = c.gen
    end
    return { { kind = "ended", setup = c.setup, user_id = setup and setup.user_id, set = c.set, gen = c.gen,
        reason = "uncalled", online = c.online, a = c.a, b = c.b } }
end

-- back_to_called puts an online call back to called: nobody here, no
-- session (nor its failure reports, nor its evidence that a game was
-- played: the next session plays the set from its start), the no-show
-- timer from now. failed counts an attempt.
function V.back_to_called(call, now, failed)
    call.state = "called"
    call.a_here, call.b_here = false, false
    call.session, call.session_at, call.started = nil, nil, nil
    call.failed = nil
    call.played, call.scored = false, nil
    call.since = now
    call.late_told = nil
    if failed then
        call.attempts = (tonumber(call.attempts) or 0) + 1
    end
end

-- missing_sides: the sides of call not here, as a list.
local function missing_sides(call)
    local out = {}
    if not call.a_here then
        out[#out + 1] = "a"
    end
    if not call.b_here then
        out[#out + 1] = "b"
    end
    return out
end

-- late: how many seconds a called set is past the no-show time, or nil;
-- and the sides not here ({"a"}, {"b"} or {"a", "b"}). An online call is
-- late only while a side is not here, and its timer starts again when it
-- goes back to called (since); restart_timer moves at.
function V.late(v, call, now, settings)
    settings = settings or v.settings
    local limit = tonumber(settings.noshow_seconds) or 0
    if call.state ~= "called" or limit <= 0 then
        return nil
    end
    local missing_list = missing_sides(call)
    if call.online and #missing_list == 0 then
        return nil
    end
    local from = tonumber(call.at) or now
    if call.online then
        from = math.max(from, tonumber(call.since) or from)
    end
    local waited = now - from
    if waited >= limit then
        return waited - limit, missing_list
    end
    return nil
end

-- ---------------------------------------------------------------------------
-- Reconcile

local function result_of(L, s, call, now)
    return {
        set = s.id, round = L.round(s), a = s.a, b = s.b, winner = (s.winner == s.a) and "a" or "b",
        scores = s.scores and { s.scores[1], s.scores[2] } or nil, setup = call.setup, online = call.online, at = now,
    }
end

-- reconcile ends the calls whose set or setup changed (or whose setup is
-- now a player's of the set: an organiser linked it), drops stale holds
-- and marks, and returns the events: {kind = "ended", setup, user_id, set,
-- gen, reason}, {kind = "result", set, ...} and {kind = "disputed", set}.
function V.reconcile(t, v, now)
    local L = lookups(t)
    local by_id = setups_by_id(v)
    local events = {}
    local removed = is_list(v.removed) and v.removed or {}
    local kept = {}
    for _, call in ipairs(v.calls) do
        local s = L.sets[call.set]
        local setup = call.setup and by_id[call.setup]
        local drop = s == nil or s.gen ~= call.gen or s.status ~= "ready" or s.disputed
        if not call.online then
            drop = drop or setup == nil or setup.state ~= "ready" or owner(L, setup, call.a, call.b) ~= nil
        end
        if drop then
            local reason = "changed"
            local done = s ~= nil and s.status == "done" and s.done_gen == call.gen
            if done then
                -- The setup's report, or the players' claims (and the
                -- server's results from them) of an online set.
                local recorded = s.by == "setup" or (call.online and (s.by == "players" or s.by == "auto"))
                reason = recorded and "recorded" or "organiser"
            elseif s ~= nil and type(s.dispute) == "table" and s.dispute.gen == call.gen then
                reason = "disputed"
            elseif setup == nil and not call.online then
                reason = "removed"
            end
            v.ended[V.ended_key(call)] = { set = call.set, gen = call.gen, reason = reason, at = now }
            events[#events + 1] = {
                kind = "ended", setup = call.setup, user_id = setup and setup.user_id or (call.setup and removed[call.setup]),
                set = call.set, gen = call.gen, reason = reason, online = call.online, a = call.a, b = call.b,
            }
            if done then
                local r = result_of(L, s, call, now)
                v.recent[#v.recent + 1] = r
                while #v.recent > V.RECENT do
                    table.remove(v.recent, 1)
                end
                events[#events + 1] = { kind = "result", set = s.id, winner = r.winner, scores = r.scores, online = call.online,
                    a = call.a, b = call.b, by = s.by }
            elseif reason == "disputed" then
                events[#events + 1] = { kind = "disputed", set = call.set, online = call.online, a = call.a, b = call.b }
            end
        else
            kept[#kept + 1] = call
        end
    end
    v.calls = kept
    v.removed = nil
    for set, gen in pairs(v.holds) do
        local s = L.sets[set]
        if not s or s.gen ~= gen then
            v.holds[set] = nil
        end
    end
    for set in pairs(v.marks) do
        local s = L.sets[set]
        if not s or s.status == "done" or s.status == "dead" then
            v.marks[set] = nil
        end
    end
    -- What a setup that is gone can no longer read, and online calls'
    -- reasons once old or their set is gone.
    for key, e in pairs(v.ended) do
        local set = type(key) == "string" and key:match("^o:(.*)$")
        if set then
            if not L.sets[set] or type(e) ~= "table" or now - (tonumber(e.at) or 0) > V.ENDED_ONLINE_SECONDS then
                v.ended[key] = nil
            end
        elseif not by_id[key] then
            v.ended[key] = nil
        end
    end
    -- Conflicts whose set is gone or has another result now.
    local conflicts = {}
    for _, c in ipairs(v.conflicts) do
        local s = L.sets[c.set]
        if s and s.status == "done" and s.done_gen == c.gen then
            conflicts[#conflicts + 1] = c
        end
    end
    v.conflicts = conflicts
    return events
end

-- ---------------------------------------------------------------------------
-- Online calls: conflicts and the server's timers

-- add_conflict keeps a late claim (row {set, gen, entrant, winner,
-- scores, at, disputed}) that differs from a result the server made (by = "auto"):
-- once per entrant and set gen, at most V.CONFLICTS (the oldest go).
-- Returns true when it is new.
function V.add_conflict(v, row)
    for _, c in ipairs(v.conflicts) do
        if c.set == row.set and c.gen == row.gen and c.entrant == row.entrant then
            return false
        end
    end
    v.conflicts[#v.conflicts + 1] = row
    while #v.conflicts > V.CONFLICTS do
        table.remove(v.conflicts, 1)
    end
    return true
end

-- dismiss_conflict drops the conflict rows of set.
function V.dismiss_conflict(v, set)
    local kept, n = {}, 0
    for _, c in ipairs(v.conflicts) do
        if c.set == set then
            n = n + 1
        else
            kept[#kept + 1] = c
        end
    end
    if n == 0 then
        return state_err(string.format("set %s has no conflict", tostring(set)))
    end
    v.conflicts = kept
    return n
end

-- claim_of: the claim of call's side ("a" or "b") on set s, or nil.
local function claim_of(s, call, side)
    local id = call[side]
    return type(s.claims) == "table" and id and s.claims[id] or nil
end

-- confirm_in: the seconds until the one claim on online call's set s
-- counts by itself (auto_confirm_single), or nil when it will not: no
-- single claim, no time on it, the window off, or no game played.
function V.confirm_in(t, s, call, now)
    local seconds = tonumber((t.options or {}).confirm_seconds) or core.CONFIRM_SECONDS
    if not call.online or seconds <= 0 or not call.played or s.disputed then
        return nil
    end
    local ca, cb = claim_of(s, call, "a"), claim_of(s, call, "b")
    local one = (ca and not cb) and ca or ((cb and not ca) and cb or nil)
    if not one or tonumber(one.at) == nil then
        return nil
    end
    return math.max(0, seconds - (now - tonumber(one.at)))
end

-- due: what the server's timers would do now (it changes nothing): a list
-- of {kind, set, gen, ...}:
--   confirm   one claim on an online call, the other side silent, its
--             confirm_seconds over and a game played (core.confirm by auto)
--   no_show   auto_no_show on, exactly one side here and late (absent:
--             the side not here)
--   late      auto_no_show off, exactly one side here and late, and the
--             absent player not told yet (the server tells them once)
--   lost      the call's session is gone (opts.session_alive(id) false),
--             no claim and no game played: the call goes back to called
--   noresult  the same with a game played: for the organisers only
function V.due(t, v, now, opts)
    opts = opts or {}
    local out = {}
    if t.state ~= "running" then
        return out
    end
    local L = lookups(t)
    for _, call in ipairs(v.calls) do
        local s = L.sets[call.set]
        if call.online and s and s.status == "ready" and s.gen == call.gen and not s.disputed then
            local claimed = has_claims(s)
            local wait = V.confirm_in(t, s, call, now)
            if wait ~= nil and wait <= 0 then
                out[#out + 1] = { kind = "confirm", set = call.set, gen = call.gen }
            end
            if not claimed then
                local late, gone = V.late(v, call, now)
                if late and #gone == 1 then
                    if t.options.auto_no_show == true then
                        out[#out + 1] = { kind = "no_show", set = call.set, gen = call.gen, absent = gone[1] }
                    elseif not call.late_told then
                        out[#out + 1] = { kind = "late", set = call.set, gen = call.gen, absent = gone[1] }
                    end
                end
            end
            if call.session and not claimed and opts.session_alive and not opts.session_alive(call.session) then
                out[#out + 1] = { kind = call.played and "noresult" or "lost", set = call.set, gen = call.gen }
            end
        end
    end
    return out
end

-- ---------------------------------------------------------------------------
-- Views (the floor's answers; times are seconds elapsed, never timestamps,
-- and no user ids but the organiser's: its setup list, and its request
-- items, which it answers by user id with update {requests})

-- The other player of set (or call) x than entrant id; nil while that slot
-- is empty ("x.a == id and x.b or x.a" gives id back when x.b is nil).
local function other_of(x, id)
    if x.a == id then
        return x.b
    end
    return x.a
end

local function person(L, id)
    local e = id and L.entrants[id]
    if not e then
        return nil
    end
    return { name = e.name, tag = core.tag_of(e) }
end

local function player_of(L, id)
    local e = id and L.entrants[id]
    if not e then
        return nil
    end
    return { id = e.id, name = e.name, tag = core.tag_of(e), team = core.team_of(e) }
end

local function setup_ref(by_id, sid)
    local s = by_id[sid]
    if not s then
        return { id = sid }
    end
    return { id = s.id, number = s.number, name = s.name }
end

local function waited(call, now)
    return math.max(0, now - (tonumber(call.at) or now))
end

-- setup_view: what a setup shows: {setup, call, ended}.
function V.setup_view(t, v, s, now)
    local out = {
        setup = {
            id = s.id, number = s.number, name = s.name, state = s.state, stream = s.stream, paused = s.paused,
            check = V.check_code(t.id, s.user_id),
        },
    }
    local L = lookups(t)
    local c = V.call_for_setup(v, s.id)
    local set = c and L.sets[c.set]
    if c and set then
        local bo = core.set_best_of(t, set)
        out.call = {
            set = c.set, gen = c.gen, round = L.round(set), phase = set.phase, best_of = bo or 3,
            best_of_default = bo == nil or nil, a = player_of(L, c.a), b = player_of(L, c.b), rules = core.copy(t.rules),
            state = c.state, a_here = c.a_here, b_here = c.b_here, waited = waited(c, now),
            noshow_seconds = v.settings.noshow_seconds, stream = s.stream,
        }
    end
    local e = v.ended[s.id]
    if type(e) == "table" then
        out.ended = { set = e.set, gen = e.gen, reason = e.reason }
    end
    return out
end

-- The set an entrant plays next that is not called: a ready one first
-- (the queue's first), else the first pending one.
local function next_set(L, called, live, positions)
    local best, best_pos
    local pending
    for _, sid in ipairs(live) do
        local s = L.sets[sid]
        if s and not called[sid] then
            if s.status == "ready" then
                local p = positions[sid] or math.huge
                if not best or p < best_pos then
                    best, best_pos = s, p
                end
            elseif not pending then
                pending = s
            end
        end
    end
    return best or pending
end

-- side_claim: a claim as the set's sides see it: {winner = "a" | "b",
-- scores}.
local function side_claim(s, c)
    if not c then
        return nil
    end
    return { winner = c.winner == s.a and "a" or "b", scores = c.scores and { c.scores[1], c.scores[2] } or nil }
end

-- online_call_view: an online call as one of its players (side "a" or
-- "b") sees it. The opponent's user id (peer) is the one user id a player
-- gets: their game needs it to pair with the other, and only the two
-- players of the call get it, while the call lasts.
local function online_call_view(t, v, L, c, side, now)
    local other = side == "a" and "b" or "a"
    local oe = L.entrants[c[other]]
    local late = V.late(v, c, now)
    local levels = {}
    for k, x in pairs(c.test_ai or {}) do
        levels[k] = x
    end
    return {
        online = true, side = side, host = (c.host or "a") == side, peer = oe and oe.user_id or nil,
        here = { mine = c[side .. "_here"] == true, theirs = c[other .. "_here"] == true },
        session = c.session, best_of = c.best_of or 3, best_of_default = c.best_of == nil or nil,
        rules = core.copy(c.rules or {}), sides = core.copy(c.sides or {}), test_ai = levels,
        attempts = c.attempts, games = c.games and { c.games[1], c.games[2] } or nil, late = late,
        noshow_seconds = v.settings.noshow_seconds,
    }
end

-- player_view: what a player sees: {you, call, claim, next, last, signup,
-- checkin}. entrant_id is the caller's entrant (or nil); requested, when
-- they have a sign-up request. An online call adds its fields (see
-- online_call_view) and claim: {mine, theirs, confirm_in}, both claims as
-- {winner = "a" | "b", scores}.
function V.player_view(t, v, entrant_id, requested, now)
    local out = {
        signup = { open = t.state == "open" and (t.options.signup or "closed") ~= "closed", mode = t.options.signup or "closed" },
        checkin = { open = t.checkin.open == true },
    }
    local L = lookups(t)
    local e = entrant_id and L.entrants[entrant_id]
    if not e then
        if requested then
            out.you = { requested = true }
        end
        return out
    end
    local st = core.player_status(t, e.id)
    out.you = {
        entrant = e.id, name = e.name, tag = core.tag_of(e), checked_in = e.checked_in == true, dropped = e.dropped == true,
        eliminated = st.eliminated, place = st.place, self = e.self == true,
    }
    v = v or V.new(t.id)
    local called = {}
    for _, c in ipairs(v.calls) do
        called[c.set] = true
        if not out.call and (c.a == e.id or c.b == e.id) then
            local set = L.sets[c.set]
            local where = V.find_setup(v, c.setup) or {}
            out.call = {
                set = c.set, gen = c.gen, round = set and L.round(set), opponent = person(L, other_of(c, e.id)),
                setup = { number = where.number, name = where.name }, state = c.state, waited = waited(c, now),
            }
            if c.online then
                local side = c.a == e.id and "a" or "b"
                out.call.setup = nil
                for k, x in pairs(online_call_view(t, v, L, c, side, now)) do
                    out.call[k] = x
                end
                if set and has_claims(set) then
                    local other = side == "a" and "b" or "a"
                    out.claim = {
                        mine = side_claim(set, claim_of(set, c, side)), theirs = side_claim(set, claim_of(set, c, other)),
                        confirm_in = V.confirm_in(t, set, c, now),
                    }
                end
            end
        end
    end
    local positions = {}
    for i, item in ipairs(queue_in(t, v, false, L)) do
        positions[item.set] = i - 1
    end
    local s = next_set(L, called, st.live, positions)
    if s then
        local other = other_of(s, e.id)
        out.next = {
            set = s.id, round = L.round(s), opponent = person(L, other),
            status = s.disputed and "disputed" or s.status, ahead = positions[s.id],
        }
        if core.hidden(t, s, called) then
            out.next.opponent, out.next.hidden = nil, true
        end
    end
    local last
    for _, x in ipairs(t.sets) do
        if x.status == "done" and x.kind ~= "bye" and (x.a == e.id or x.b == e.id) then
            if not last or (tonumber(x.done_gen) or 0) >= (tonumber(last.done_gen) or 0) then
                last = x
            end
        end
    end
    if last then
        out.last = {
            set = last.id, won = last.winner == e.id, side = last.a == e.id and "a" or "b",
            scores = last.scores and { last.scores[1], last.scores[2] } or nil, by = last.by,
        }
    end
    return out
end

local function sorted_calls(v, by_id)
    local list = {}
    for _, c in ipairs(v.calls) do
        list[#list + 1] = c
    end
    -- Setups' calls by number, then online calls by set.
    table.sort(list, function(x, y)
        if (x.online == true) ~= (y.online == true) then
            return not x.online
        end
        if x.online then
            return tostring(x.set) < tostring(y.set)
        end
        local sx, sy = by_id[x.setup], by_id[y.setup]
        local nx, ny = sx and sx.number or 0, sy and sy.number or 0
        if nx ~= ny then
            return nx < ny
        end
        return x.setup < y.setup
    end)
    return list
end

-- board_view: the venue board: {on_setups, up_next, recent, standings}.
-- Online calls are rows of on_setups with setup = {online = true}; every
-- row has the live score (games) when there is one.
function V.board_view(t, v, now)
    v = v or V.new(t.id)
    local L = lookups(t)
    local by_id = setups_by_id(v)
    local out = { on_setups = {}, up_next = {}, recent = {} }
    for _, c in ipairs(sorted_calls(v, by_id)) do
        local s = (c.setup and by_id[c.setup]) or {}
        local set = L.sets[c.set]
        out.on_setups[#out.on_setups + 1] = {
            number = s.number, name = s.name, stream = s.stream == true, set = c.set,
            round = set and L.round(set), a = person(L, c.a), b = person(L, c.b), state = c.state,
            waited = waited(c, now), setup = c.online and { online = true } or nil,
            games = c.games and { c.games[1], c.games[2] } or nil,
        }
    end
    for i, item in ipairs(queue_in(t, v, false, L)) do
        if i > 12 then
            break
        end
        local set = L.sets[item.set]
        local row = {
            set = item.set, round = L.round(set), a = person(L, item.a), b = person(L, item.b), marked = item.marked,
        }
        if core.hidden(t, set, nil) then
            row.a, row.b, row.hidden = nil, nil, true
        end
        out.up_next[#out.up_next + 1] = row
    end
    for i = #v.recent, math.max(1, #v.recent - 7), -1 do
        local r = v.recent[i]
        local s = r.setup and by_id[r.setup]
        local where = s and { number = s.number, name = s.name } or nil
        if r.online then
            where = { online = true }
        end
        out.recent[#out.recent + 1] = {
            set = r.set, round = r.round, a = person(L, r.a), b = person(L, r.b), winner = r.winner, scores = r.scores,
            setup = where, ago = math.max(0, now - (tonumber(r.at) or now)),
        }
    end
    if t.state ~= "open" and (t.state == "finished" or t.phase == "pools" or t.phase == "swiss") then
        out.standings = {}
        for i, r in ipairs(core.standings(t)) do
            if i > 8 then
                break
            end
            out.standings[#out.standings + 1] = { place = r.placement or i, name = r.name, tag = r.tag }
        end
    end
    return out
end

local function side_claims(s)
    if type(s.claims) ~= "table" then
        return nil
    end
    local out = {}
    for side, id in pairs({ a = s.a, b = s.b }) do
        local c = id and s.claims[id]
        if c then
            out[side] = { winner = c.winner == s.a and "a" or "b", scores = c.scores }
        end
    end
    return out
end

-- organiser_view: the organiser's desk: {settings, counts, attention,
-- setups, queue, calls}. online[setup id] tells which setups are online;
-- opts.present[entrant id], which players polled lately, and
-- opts.session_alive(match id), whether an online set's session runs.
--
-- Online calls are rows of calls with online = true, here, present,
-- attempts, played, left and games. The attention kinds of online sets:
-- claimed (one claim waiting, with confirm_in), noconnect (V.ATTEMPTS
-- sessions failed), noresult (the session ended after a game, with no
-- claim), conflict (a late claim against the server's result) and
-- unlinked (a ready set with a player without an account, while
-- online_calls is on).
function V.organiser_view(t, v, now, online, opts)
    v = v or V.new(t.id)
    online = online or {}
    opts = opts or {}
    local present = opts.present or {}
    local L = lookups(t)
    local by_id = setups_by_id(v)
    local call_of = {}
    for _, c in ipairs(v.calls) do
        if c.setup then
            call_of[c.setup] = c
        end
    end
    local linked = {}
    local checked = 0
    for _, e in ipairs(t.entrants) do
        if e.user_id ~= nil and e.user_id ~= "" then
            linked[e.user_id] = true
        end
        if e.checked_in then
            checked = checked + 1
        end
    end
    local counts = {
        entrants = #t.entrants, checked_in = checked, ready = 0, called = 0, playing = 0, done = 0, sets = #t.sets,
        requests = #t.requests, pending_setups = 0,
    }
    for _, s in ipairs(t.sets) do
        if s.status == "ready" then
            counts.ready = counts.ready + 1
        elseif s.status == "done" then
            counts.done = counts.done + 1
        end
    end
    for _, c in ipairs(v.calls) do
        if c.state == "playing" then
            counts.playing = counts.playing + 1
        else
            counts.called = counts.called + 1
        end
    end
    local attention = {}
    for _, s in ipairs(t.sets) do
        if s.status == "ready" and s.disputed then
            attention[#attention + 1] = {
                kind = "disputed", set = s.id, round = L.round(s), a = player_of(L, s.a), b = player_of(L, s.b),
                by = type(s.dispute) == "table" and s.dispute.by or "players", claims = side_claims(s), dispute = core.copy(s.dispute),
            }
        elseif s.status == "ready" and has_claims(s) then
            -- One player's claim keeps the set out of the queue until the
            -- other claims too: shown, so that a stall is seen. A setup's
            -- call is the setup's business; an online call's claim is
            -- shown with the time left before it counts.
            local c = V.call_for_set(v, s.id)
            if not c or c.online then
                attention[#attention + 1] = {
                    kind = "claimed", set = s.id, round = L.round(s), a = player_of(L, s.a), b = player_of(L, s.b),
                    claims = side_claims(s), online = c and true or nil,
                    confirm_in = c and c.gen == s.gen and V.confirm_in(t, s, c, now) or nil,
                }
            end
        end
    end
    if v.settings.online_calls ~= "off" then
        for _, item in ipairs(queue_in(t, v, false, L)) do
            local missing_list = {}
            for _, side in ipairs({ "a", "b" }) do
                local e = L.entrants[item[side]]
                if not e or (e.user_id or "") == "" then
                    missing_list[#missing_list + 1] = side
                end
            end
            if #missing_list > 0 then
                local set = L.sets[item.set]
                attention[#attention + 1] = {
                    kind = "unlinked", set = item.set, round = L.round(set), a = player_of(L, item.a),
                    b = player_of(L, item.b), missing = missing_list,
                }
            end
        end
    end
    for _, c in ipairs(v.conflicts) do
        local set = L.sets[c.set]
        attention[#attention + 1] = {
            kind = "conflict", set = c.set, gen = c.gen, round = set and L.round(set), a = set and player_of(L, set.a),
            b = set and player_of(L, set.b), entrant = player_of(L, c.entrant), winner = c.winner,
            scores = c.scores, disputed = c.disputed == true or nil, result = set and { winner = set.winner == set.a and "a" or "b", scores = set.scores },
            waited = math.max(0, now - (tonumber(c.at) or now)),
        }
    end
    local calls = {}
    for _, c in ipairs(sorted_calls(v, by_id)) do
        local set = L.sets[c.set]
        local late, gone = V.late(v, c, now)
        local row = {
            set = c.set, gen = c.gen, round = set and L.round(set), a = player_of(L, c.a), b = player_of(L, c.b),
            setup = c.setup and setup_ref(by_id, c.setup) or nil, state = c.state, a_here = c.a_here, b_here = c.b_here,
            waited = waited(c, now), late = late, by = c.by, games = c.games and { c.games[1], c.games[2] } or nil,
        }
        calls[#calls + 1] = row
        if c.online then
            row.online = true
            row.here = { a = c.a_here == true, b = c.b_here == true }
            row.present = { a = present[c.a] == true, b = present[c.b] == true }
            row.attempts = c.attempts or 0
            row.played = c.played == true
            row.left = { a = (c.left or {}).a == true, b = (c.left or {}).b == true }
            row.session = c.session ~= nil or nil
        end
        if late then
            attention[#attention + 1] = {
                kind = "late", set = c.set, setup = row.setup, online = row.online, missing = gone, waited = waited(c, now),
            }
        end
        if c.online then
            if (tonumber(c.attempts) or 0) >= V.ATTEMPTS and c.state == "called" then
                attention[#attention + 1] = {
                    kind = "noconnect", set = c.set, round = row.round, a = row.a, b = row.b, attempts = c.attempts,
                }
            end
            if c.session and c.played and set and not has_claims(set) and opts.session_alive
                and not opts.session_alive(c.session) then
                attention[#attention + 1] = { kind = "noresult", set = c.set, round = row.round, a = row.a, b = row.b }
            end
        elseif not online[c.setup] and c.state ~= "playing" then
            -- A game cannot poll while its set plays: only a setup with a
            -- set still to start is missed.
            attention[#attention + 1] = { kind = "offline", set = c.set, setup = setup_ref(by_id, c.setup) }
        end
    end
    for _, r in ipairs(t.requests) do
        attention[#attention + 1] = {
            kind = "request", user_id = r.user_id, name = r.name, tag = r.tag, team = r.team, entrant = r.entrant,
            waited = math.max(0, now - (tonumber(r.at) or now)),
        }
    end
    local setups = {}
    for _, s in ipairs(v.setups) do
        local c = call_of[s.id]
        local set = c and L.sets[c.set]
        setups[#setups + 1] = {
            id = s.id, number = s.number, name = s.name, state = s.state, stream = s.stream, paused = s.paused,
            online = online[s.id] == true, check = V.check_code(t.id, s.user_id), is_player = linked[s.user_id] == true,
            user_id = s.user_id, call = c and { set = c.set, round = set and L.round(set), state = c.state } or nil,
        }
        if s.state == "pending" then
            counts.pending_setups = counts.pending_setups + 1
            attention[#attention + 1] = {
                kind = "setup", setup = { id = s.id, name = s.name }, check = V.check_code(t.id, s.user_id),
                waited = math.max(0, now - (tonumber(s.joined) or now)),
            }
        end
    end
    table.sort(setups, function(x, y)
        if (x.number == 0) ~= (y.number == 0) then
            return x.number ~= 0
        end
        if x.number ~= y.number then
            return x.number < y.number
        end
        return x.id < y.id
    end)
    local queue = {}
    for i, item in ipairs(queue_in(t, v, true, L)) do
        if i > 30 then
            break
        end
        local set = L.sets[item.set]
        queue[#queue + 1] = {
            set = item.set, gen = item.gen, round = L.round(set), a = player_of(L, item.a), b = player_of(L, item.b),
            wave = item.wave, holding = item.holding, held = item.held == true, marked = item.marked,
        }
    end
    return {
        settings = core.copy(v.settings), counts = counts, attention = attention, setups = setups, queue = queue,
        calls = calls,
    }
end

return V
