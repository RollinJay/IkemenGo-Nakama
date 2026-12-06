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
--               for closed LANs only), stream_takes ("any" | "marked")
--   setups      the machines sets are played on: {id ("s1"), user_id, name,
--               number (0 while pending), state ("pending" | "ready"),
--               stream, paused, joined}
--   calls       at most one per setup and one per set: {set, gen, a, b,
--               setup, at, state ("called" | "playing"), a_here, b_here,
--               started, by ("auto" | "organiser")}
--   holds       set -> gen: kept out of the queue while that gen lasts
--   marks       set -> true: sets for the stream setup
--   ended       setup -> {set, gen, reason, at}: why its last call went
--   recent      the last results of called sets (at most V.RECENT)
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

V.DEFAULT_SETTINGS = { auto_call = true, noshow_seconds = 600, setup_mode = "approve", stream_takes = "any" }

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
    end
    return v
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

-- assign calls the queue's sets to the free setups (ready, not paused,
-- online, without a call), and returns the events: {kind = "call", ...}.
-- online[setup id] tells whether a setup is online; owner_of(entrant id)
-- gives the user an entrant is linked to: a player's own setup never gets
-- their set. Marked sets wait for the stream setup when there is one; it
-- takes other sets when none marked waits (stream_takes = "any").
function V.assign(t, v, now, online, owner_of)
    local events = {}
    if t.state ~= "running" then
        return events
    end
    online = online or {}
    local L = lookups(t)
    owner_of = owner_of or function(id)
        local e = id and L.entrants[id]
        return e and e.user_id ~= "" and e.user_id or nil
    end
    local free, stream_setup, stream = {}, nil, nil
    local has_call = {}
    for _, c in ipairs(v.calls) do
        has_call[c.setup] = true
    end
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
    table.sort(free, function(x, y)
        if x.number ~= y.number then
            return x.number < y.number
        end
        return x.id < y.id
    end)
    if #free == 0 and not stream then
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
    for _, c in ipairs(cands) do
        if c.marked and stream_setup and not owned(stream_setup, c) then
            if stream and not busy[c.a] and not busy[c.b] then
                call(c, stream)
                stream = nil
            else
                waiting_marked = true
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
    if on then
        local where = V.find_setup(v, on.setup)
        return state_err(string.format("set %s is called to %s", s.id, where and setup_label(where) or on.setup))
    end
    for _, c in ipairs(v.calls) do
        for _, p in ipairs({ s.a, s.b }) do
            if c.a == p or c.b == p then
                local where = V.find_setup(v, c.setup)
                return state_err(string.format("%s is playing on %s", name_of(L, p), where and setup_label(where) or c.setup))
            end
        end
    end
    local call = add_call(v, { set = s.id, gen = s.gen, a = s.a, b = s.b }, setup, now, "organiser")
    return call, { call_event(call, setup) }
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
    v.ended[c.setup] = { set = c.set, gen = c.gen, reason = "uncalled", at = now }
    if hold ~= false then
        v.holds[c.set] = c.gen
    end
    return { { kind = "ended", setup = c.setup, user_id = setup and setup.user_id, set = c.set, gen = c.gen,
        reason = "uncalled" } }
end

-- late: how many seconds a called set is past the no-show time, or nil.
function V.late(v, call, now, settings)
    settings = settings or v.settings
    local limit = tonumber(settings.noshow_seconds) or 0
    if call.state ~= "called" or limit <= 0 then
        return nil
    end
    local waited = now - (tonumber(call.at) or now)
    if waited >= limit then
        return waited - limit
    end
    return nil
end

-- ---------------------------------------------------------------------------
-- Reconcile

local function result_of(L, s, call, now)
    return {
        set = s.id, round = L.round(s), a = s.a, b = s.b, winner = (s.winner == s.a) and "a" or "b",
        scores = s.scores and { s.scores[1], s.scores[2] } or nil, setup = call.setup, at = now,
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
        local setup = by_id[call.setup]
        local drop = s == nil or s.gen ~= call.gen or s.status ~= "ready" or s.disputed or setup == nil
            or setup.state ~= "ready" or owner(L, setup, call.a, call.b) ~= nil
        if drop then
            local reason = "changed"
            local done = s ~= nil and s.status == "done" and s.done_gen == call.gen
            if done then
                reason = s.by == "setup" and "recorded" or "organiser"
            elseif s ~= nil and type(s.dispute) == "table" and s.dispute.gen == call.gen then
                reason = "disputed"
            elseif setup == nil then
                reason = "removed"
            end
            v.ended[call.setup] = { set = call.set, gen = call.gen, reason = reason, at = now }
            events[#events + 1] = {
                kind = "ended", setup = call.setup, user_id = setup and setup.user_id or removed[call.setup], set = call.set,
                gen = call.gen, reason = reason,
            }
            if done then
                local r = result_of(L, s, call, now)
                v.recent[#v.recent + 1] = r
                while #v.recent > V.RECENT do
                    table.remove(v.recent, 1)
                end
                events[#events + 1] = { kind = "result", set = s.id, winner = r.winner, scores = r.scores }
            elseif reason == "disputed" then
                events[#events + 1] = { kind = "disputed", set = call.set }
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
    -- What a setup that is gone can no longer read.
    for sid in pairs(v.ended) do
        if not by_id[sid] then
            v.ended[sid] = nil
        end
    end
    return events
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

-- player_view: what a player sees: {you, call, next, last, signup,
-- checkin}. entrant_id is the caller's entrant (or nil); requested, when
-- they have a sign-up request.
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
    table.sort(list, function(x, y)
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
function V.board_view(t, v, now)
    v = v or V.new(t.id)
    local L = lookups(t)
    local by_id = setups_by_id(v)
    local out = { on_setups = {}, up_next = {}, recent = {} }
    for _, c in ipairs(sorted_calls(v, by_id)) do
        local s = by_id[c.setup] or {}
        local set = L.sets[c.set]
        out.on_setups[#out.on_setups + 1] = {
            number = s.number, name = s.name, stream = s.stream == true, set = c.set,
            round = set and L.round(set), a = person(L, c.a), b = person(L, c.b), state = c.state,
            waited = waited(c, now),
        }
    end
    for i, item in ipairs(queue_in(t, v, false, L)) do
        if i > 12 then
            break
        end
        local set = L.sets[item.set]
        out.up_next[#out.up_next + 1] = {
            set = item.set, round = L.round(set), a = person(L, item.a), b = person(L, item.b), marked = item.marked,
        }
    end
    for i = #v.recent, math.max(1, #v.recent - 7), -1 do
        local r = v.recent[i]
        local s = by_id[r.setup]
        out.recent[#out.recent + 1] = {
            set = r.set, round = r.round, a = person(L, r.a), b = person(L, r.b), winner = r.winner, scores = r.scores,
            setup = s and { number = s.number, name = s.name } or nil, ago = math.max(0, now - (tonumber(r.at) or now)),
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
-- setups, queue, calls}. online[setup id] tells which setups are online.
function V.organiser_view(t, v, now, online)
    v = v or V.new(t.id)
    online = online or {}
    local L = lookups(t)
    local by_id = setups_by_id(v)
    local call_of = {}
    for _, c in ipairs(v.calls) do
        call_of[c.setup] = c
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
                by = type(s.dispute) == "table" and "setup" or "players", claims = side_claims(s), dispute = core.copy(s.dispute),
            }
        elseif s.status == "ready" and has_claims(s) and not V.call_for_set(v, s.id) then
            -- One player's claim keeps the set out of the queue until the
            -- other claims too: shown, so that a stall is seen.
            attention[#attention + 1] = {
                kind = "claimed", set = s.id, round = L.round(s), a = player_of(L, s.a), b = player_of(L, s.b),
                claims = side_claims(s),
            }
        end
    end
    local calls = {}
    for _, c in ipairs(sorted_calls(v, by_id)) do
        local set = L.sets[c.set]
        local late = V.late(v, c, now)
        calls[#calls + 1] = {
            set = c.set, gen = c.gen, round = set and L.round(set), a = player_of(L, c.a), b = player_of(L, c.b),
            setup = setup_ref(by_id, c.setup), state = c.state, a_here = c.a_here, b_here = c.b_here, waited = waited(c, now),
            late = late, by = c.by,
        }
        if late then
            local missing_sides = {}
            if not c.a_here then
                missing_sides[#missing_sides + 1] = "a"
            end
            if not c.b_here then
                missing_sides[#missing_sides + 1] = "b"
            end
            attention[#attention + 1] = {
                kind = "late", set = c.set, setup = setup_ref(by_id, c.setup), missing = missing_sides, waited = waited(c, now),
            }
        end
        -- A game cannot poll while its set plays: only a setup with a set
        -- still to start is missed.
        if not online[c.setup] and c.state ~= "playing" then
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
