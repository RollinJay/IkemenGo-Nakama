-- SPDX-License-Identifier: MIT
-- Tournaments: the tournament server's records and RPCs.
--
-- The brackets, seeding, separation, results and standings are in
-- ikemen_tournament_core.lua, and a tournament's venue (its setups and the
-- calls of sets to them) in ikemen_tournament_venue.lua (both plain Lua,
-- tested offline); this file stores tournaments and their venues and lets
-- organisers, setups and players change them. Phase 1 is the tournament
-- itself (create, entrants, check-in, start, results, export); phase 2 adds
-- self sign-up (join, leave), the event's match rules, setups (setup), the
-- call queue (call), the floor every screen polls (floor: a setup, a
-- player, the venue board or the organiser desk) and the setups' reports
-- (ready, claim). Phase 3 adds online sets: the venue calls a set to its
-- two players' own games (venue setting online_calls), both players say
-- they are ready (ready), the server makes an ikemen_session match in
-- mode "tournament" for them, and both games claim the result (claim).
-- The server's timers (one claim alone counts after confirm_seconds, an
-- automatic no-show, a lost session) run on the next write or poll.
-- There is no bracket-site sync yet: the export keeps stable ids so that
-- a later sync can map entrants, sets, rounds and scores to start.gg or
-- Challonge. Phase 4 adds start times: an open tournament may have one
-- (starts_at; a scheduled event) and a check-in window before it
-- (checkin_minutes). Nothing starts by itself: an organiser presses START
-- as ever. The window opens check-in by itself: reads show it open from
-- when it is due (core.window_due, with no write), and the tournament's
-- next write (update_both, or a floor poll) opens it for real. Phase 4
-- also adds series: a named, ordered list of up to core.SERIES_EVENTS
-- tournaments (series_save, series_delete, series_get, series_list),
-- whose standings add up placement points over its finished events
-- (core.series_standings, worked out on every read). A tournament joins
-- or leaves a series only through its own create or update (series),
-- by someone who organises both; a linked tournament's placement
-- snapshot (core.places) is written with it whenever it is written
-- finished, so finishes never write the series record. Series points are
-- not a rating.
--
-- Tournament results never change ranked ratings, and there is no
-- tournament rating: nothing here writes outside the ikemen_tournament
-- collections. The only other collection read is ikemen_rating, when an
-- organiser asks for entrants' ratings as their points (use_ratings).
-- An event created without match rules or a best-of gets the server's
-- ranked rules for its game (IKEMEN_RANKED_RULES, read through
-- ikemen_match_rules.lua; nothing when the server does not set it).
--
-- Storage (system-owned, refused to players' own writes by
-- ikemen_storage_guard.lua, and never readable by them through the storage
-- API: they read through ikemen_tournament_get):
--   ikemen_tournament         <id>       the tournament (the core's table)
--   ikemen_tournament_index   <id>       a small summary, for the list
--   ikemen_tournament_owners  <user id>  the host's tournaments: {open (the
--                                        open or running ones), running,
--                                        seq (one more on every write)}
--                             server     every open or running tournament
--                             series:<user id>  the series the account
--                                        made: {ids, seq}
--                             series:server  every series: {ids, seq}
--   ikemen_tournament_venue   <id>       the tournament's venue
--   ikemen_tournament_series  <id>       a series: {v, id, name, creator,
--                                        admins, created, updated, seq,
--                                        events (tournament ids, in order),
--                                        points_table, count_best}
--   ikemen_tournament_places  <id>       a finished linked tournament's
--                                        placement snapshot (core.places)
-- Changes read the tournament and its venue, change copies and write them
-- over the versions read (with its summary, in the same write); another
-- writer in between makes the change start again, at most 8 times.
--
-- Roles: the creator and the admins the creator names are the tournament's
-- organisers. A call with the server's runtime http_key (no player session)
-- is an organiser of every tournament. Players read tournaments, check in
-- for the entrant an organiser linked to their user ID, and claim the
-- results of their own sets: when both players' claims agree the result is
-- recorded; organisers record, confirm or override results. A setup (an
-- account an organiser approved) plays the sets called to it and reports
-- them; its report counts at once, and a dispute goes to the organisers.
--
-- runtime.env (Nakama needs a restart to read it):
--   IKEMEN_TOURNAMENT              on (default) | off | list: off refuses
--                                  every call; list lets only the users of
--                                  IKEMEN_TOURNAMENT_ORGANISERS (and the
--                                  http_key) create tournaments. Any other
--                                  value is off, with a warning.
--   IKEMEN_TOURNAMENT_ORGANISERS   comma-separated user IDs (list mode)
--   IKEMEN_TOURNAMENT_PER_ORGANISER  open (scheduled or not) or running
--                                  tournaments one host may have (10; 0:
--                                  no limit)
--   IKEMEN_TOURNAMENT_RUNNING      running tournaments one host may have
--                                  (1; 0 to 100; 0: no limit). The host is
--                                  the creator: admins help run an event
--                                  but hold no slot, and the http_key's
--                                  own events are exempt
--   IKEMEN_TOURNAMENT_MAX          open (scheduled or not) or running
--                                  tournaments on the server (100; 0: no
--                                  limit)
--   IKEMEN_TOURNAMENT_SCHEDULE_DAYS  how far ahead a start time may be, in
--                                  days (90; 1 to 366)
--   IKEMEN_TOURNAMENT_SERIES_PER_ORGANISER  series one account may create
--                                  (10; 0: no limit; the http_key has none)
--   IKEMEN_TOURNAMENT_SERIES_MAX   series on the server (200; 0: no limit)
--   IKEMEN_TOURNAMENT_ENTRANTS     entrants per tournament (256; 2-1024)
--   IKEMEN_TOURNAMENT_REQUEST_BYTES  the largest request (131072; 1024 to
--                                  2097152)
--   IKEMEN_TOURNAMENT_PER_MINUTE   changes per player and minute (30; 0:
--                                  no limit)
--   IKEMEN_TOURNAMENT_READS_PER_MINUTE  reads per player and minute (60)
--   IKEMEN_TOURNAMENT_REQUESTS     sign-up requests a tournament keeps (64;
--                                  0 to 1024)
--   IKEMEN_TOURNAMENT_SETUPS       approved setups a tournament takes (64;
--                                  1 to 256)
--   IKEMEN_TOURNAMENT_PENDING_SETUPS  setups waiting for approval a
--                                  tournament keeps besides (8; 1 to 64)
--   IKEMEN_TOURNAMENT_POLLS_PER_MINUTE  floor polls per player and minute
--                                  (90; 0: no limit)
--   IKEMEN_TOURNAMENT_SETUP_SEEN_SECONDS  a setup is online while it polled
--                                  in the last this many seconds (30; 10 to
--                                  600). Presence is kept in the node's
--                                  local cache: one Nakama node, as
--                                  ikemen-host, the server kit and the
--                                  HDBZ servers run.
--   IKEMEN_TOURNAMENT_ONLINE_CALLS online sets running at once on the
--                                  server, over all its tournaments (64; 0
--                                  to 1024; 0: no online sets on this
--                                  server; the local cache, as setups)
--   IKEMEN_TOURNAMENT_PLAYER_SEEN_SECONDS  a player is present while they
--                                  polled in the last this many seconds
--                                  (30; 10 to 600; the local cache, as
--                                  setups)

local nk = require("nakama")
local limits = require("ikemen_limits")
local core = require("ikemen_tournament_core")
local match_rules = require("ikemen_match_rules")
local venue = require("ikemen_tournament_venue")
local test_ai = require("ikemen_test_ai")

local M = {}

M.COLLECTION = "ikemen_tournament"
M.INDEX = "ikemen_tournament_index"
M.OWNERS = "ikemen_tournament_owners"
M.VENUE = "ikemen_tournament_venue"
M.SERIES = "ikemen_tournament_series"
M.PLACES = "ikemen_tournament_places"
M.SERVER_KEY = "server"
-- The owners keys of series: "series:" .. the creator's user id, and every
-- series of the server's.
M.SERIES_OWNER_PREFIX = "series:"
M.SERIES_SERVER_KEY = "series:server"
-- The owner of system-owned storage objects.
M.SYSTEM_USER = "00000000-0000-0000-0000-000000000000"

M.OFF = "Tournaments are off on this server"
M.NOT_ORGANISER = "Only the tournament's organisers can do that"
M.CREATE_DENIED = "Only the server's organisers can create tournaments on this server"
M.NOT_LINKED = "No entrant of this tournament is linked to your account: ask an organiser"
-- The running slot's refusal (code 9), with the name of the host's other
-- running event (at most 32 characters). No colon or apostrophe: some
-- games' fonts have neither, and the game shows the text as it comes. New
-- clients match the text before " (".
M.RUNNING_DENIED = "You already have a tournament running (%s). Finish it before you start another"
-- The pending cap's refusal (code 8), with the count.
M.PER_ORGANISER_DENIED = "You have %d tournaments scheduled or running, the most this server allows. Finish or delete one first"
-- Series' refusals, with no colon or apostrophe either.
M.NO_SERIES = "No such series"
M.NOT_SERIES_ORGANISER = "Only the organisers of the series can do that"
M.SERIES_CREATE_DENIED = "Only the server organisers can create series on this server"
M.SERIES_FULL = "This series has %d events, the most it takes"
M.SERIES_PER_ORGANISER_DENIED = "You have %d series, the most this server allows"
M.SERIES_MAX_DENIED = "This server has %d series, the most it allows"

-- Storage pages one list call reads at most.
local LIST_PAGES = 20
local RETRIES = 8

-- gRPC codes (Nakama's runtime errors).
local INVALID_ARGUMENT = 3
local NOT_FOUND = 5
local PERMISSION_DENIED = 7
local RESOURCE_EXHAUSTED = 8
local FAILED_PRECONDITION = 9
local ABORTED = 10

local KIND_CODE = { invalid = INVALID_ARGUMENT, state = FAILED_PRECONDITION, missing = NOT_FOUND, full = RESOURCE_EXHAUSTED }

local function env_of(context)
    return (context and context.env) or {}
end

local function fail(msg, code)
    error({ msg, code or INVALID_ARGUMENT })
end

-- must returns v, or raises the core's message with the code of its kind.
local function must(v, msg, kind)
    if v == nil then
        fail(tostring(msg), KIND_CODE[kind] or INVALID_ARGUMENT)
    end
    return v
end

-- The values of IKEMEN_TOURNAMENT: anything else turns tournaments off
-- (with a warning in the server's log), so that a typo never leaves them on.
local MODES = {
    [""] = "on", on = "on", ["true"] = "on", ["1"] = "on", yes = "on",
    off = "off", ["false"] = "off", ["0"] = "off", no = "off",
    list = "list",
}

-- One log line per value, remembered in the node's local cache: not in a
-- module-level table, which Nakama shares between its Lua runtimes (two
-- writes to one table at once crash the server).
local function warn_once(key, text)
    local name = "ikemen_tournament_warned:" .. key
    if limits.cache_get(name) ~= nil then
        return
    end
    limits.cache_put(name, true, 0)
    nk.logger_warn(text)
end

-- mode: "on", "off" or "list".
function M.mode(context)
    local raw = env_of(context).IKEMEN_TOURNAMENT
    local v = string.lower((tostring(raw or "on"):gsub("%s+", "")))
    local mode = MODES[v]
    if mode == nil then
        warn_once("bad:" .. v, string.format(
            "ikemen tournament: IKEMEN_TOURNAMENT=%q is not on, off or list: tournaments are off", string.sub(v, 1, 32)))
        return "off"
    end
    return mode
end

-- The user IDs of IKEMEN_TOURNAMENT_ORGANISERS, as a set.
local function listed_organisers(context)
    local set = {}
    for id in string.gmatch(tostring(env_of(context).IKEMEN_TOURNAMENT_ORGANISERS or ""), "[^,]+") do
        id = id:gsub("%s+", "")
        if id ~= "" then
            set[id] = true
        end
    end
    return set
end

-- may_create reports whether the caller (user_id "" for the http_key) may
-- create tournaments.
function M.may_create(context, user_id)
    local mode = M.mode(context)
    if mode == "off" then
        return false
    end
    if user_id == "" or mode == "on" then
        return true
    end
    return listed_organisers(context)[user_id] == true
end

local function number_setting(context, name, default, minimum, maximum)
    return math.min(limits.env_number(context, name, default, minimum), maximum)
end

-- settings: the caps of runtime.env, with their defaults.
function M.settings(context)
    return {
        per_organiser = number_setting(context, "IKEMEN_TOURNAMENT_PER_ORGANISER", 10, 0, 1000),
        running = number_setting(context, "IKEMEN_TOURNAMENT_RUNNING", 1, 0, 100),
        max = number_setting(context, "IKEMEN_TOURNAMENT_MAX", 100, 0, 100000),
        schedule_days = number_setting(context, "IKEMEN_TOURNAMENT_SCHEDULE_DAYS", 90, 1, 366),
        series_per_organiser = number_setting(context, "IKEMEN_TOURNAMENT_SERIES_PER_ORGANISER", 10, 0, 1000),
        series_max = number_setting(context, "IKEMEN_TOURNAMENT_SERIES_MAX", 200, 0, 100000),
        entrants = number_setting(context, "IKEMEN_TOURNAMENT_ENTRANTS", 256, 2, core.MAX_ENTRANTS),
        request_bytes = number_setting(context, "IKEMEN_TOURNAMENT_REQUEST_BYTES", 128 * 1024, 1024, 2 * 1024 * 1024),
        per_minute = number_setting(context, "IKEMEN_TOURNAMENT_PER_MINUTE", 30, 0, 100000),
        reads_per_minute = number_setting(context, "IKEMEN_TOURNAMENT_READS_PER_MINUTE", 60, 0, 100000),
        requests = number_setting(context, "IKEMEN_TOURNAMENT_REQUESTS", 64, 0, 1024),
        setups = number_setting(context, "IKEMEN_TOURNAMENT_SETUPS", 64, 1, 256),
        pending_setups = number_setting(context, "IKEMEN_TOURNAMENT_PENDING_SETUPS", 8, 1, 64),
        polls_per_minute = number_setting(context, "IKEMEN_TOURNAMENT_POLLS_PER_MINUTE", 90, 0, 100000),
        seen_seconds = number_setting(context, "IKEMEN_TOURNAMENT_SETUP_SEEN_SECONDS", 30, 10, 600),
        online_calls = number_setting(context, "IKEMEN_TOURNAMENT_ONLINE_CALLS", venue.ONLINE_CALLS, 0, 1024),
        player_seen_seconds = number_setting(context, "IKEMEN_TOURNAMENT_PLAYER_SEEN_SECONDS", 30, 10, 600),
    }
end

-- The settings of the RPC (or session note) running now: update_both's
-- online call cap. Nakama runs one call at a time in a Lua runtime.
local active

local function active_settings()
    if active == nil then
        active = M.settings(nil)
    end
    return active
end

local function now()
    return math.floor(nk.time() / 1000)
end

local function decode(payload)
    if payload == nil or payload == "" then
        return {}
    end
    local ok, data = pcall(nk.json_decode, payload)
    if not ok or type(data) ~= "table" then
        fail("the payload must be a JSON object")
    end
    return data
end

-- The answers' lists, which Nakama would encode as {} when empty.
local LISTS = { "entrants", "sets", "standings", "tournaments", "admins", "keep_apart", "broken", "relaxed", "pairs",
    "pools", "seeds", "order", "slots", "notes", "redrawn", "requests", "setups", "calls", "queue", "attention",
    "on_setups", "up_next", "recent", "live", "series", "events", "results", "points_table" }

local LIST_SET = {}
for _, name in ipairs(LISTS) do
    LIST_SET[name] = true
end

-- encode: out as JSON, its empty lists as [], in one pass over the text (a
-- pass per name costs much on a big view).
local function encode(out)
    local text = string.gsub(nk.json_encode(out), '"([%w_]+)":{}', function(name)
        if LIST_SET[name] then
            return '"' .. name .. '":[]'
        end
        return nil
    end)
    return text
end

local function user_of(context)
    return (context and context.user_id) or ""
end

local function valid_id(id, label)
    if type(id) ~= "string" or id == "" or #id > 64 or not id:match("^[%w%-]+$") then
        fail(label .. " must be an id")
    end
    return id
end

-- ---------------------------------------------------------------------------
-- Storage

local function read(id)
    valid_id(id, "id")
    local records = nk.storage_read({ { collection = M.COLLECTION, key = id } })
    if #records == 0 or type(records[1].value) ~= "table" then
        fail("No such tournament", NOT_FOUND)
    end
    return core.ensure(records[1].value), records[1].version
end

-- summary: the index row of t. members (the linked user ids) lets the list
-- find a player's tournaments; the list never answers it. The schedule's
-- fields (starts_at, checkin_minutes, checkin_open and checkin_auto_at)
-- let the list show a start time and an open check-in, its window's too
-- (core.window_due over the row), with no read of the tournament; series
-- (the series id) lets it filter and name a series. A row written before
-- them reads as unscheduled and in no series until the next write.
local function summary(t)
    local members = {}
    for _, e in ipairs(t.entrants) do
        if e.user_id ~= nil and e.user_id ~= "" then
            members[#members + 1] = e.user_id
        end
    end
    return {
        id = t.id, name = t.name, game = t.game, format = t.format, state = t.state, phase = t.phase,
        creator = t.creator, admins = t.admins, entrants = #t.entrants, created = t.created,
        started = t.started, finished = t.finished, updated = t.updated, members = members,
        starts_at = t.starts_at, checkin_minutes = t.checkin_minutes, checkin_open = t.checkin.open == true,
        checkin_auto_at = t.checkin.auto_at, series = t.series,
    }
end

-- The storage objects that write t (over version) and its summary.
local function objects(t, version)
    return {
        { collection = M.COLLECTION, key = t.id, value = t, version = version, permission_read = 0, permission_write = 0 },
        { collection = M.INDEX, key = t.id, value = summary(t), permission_read = 0, permission_write = 0 },
    }
end

-- stamp notes when the tournament changed, started and finished.
local function stamp(t)
    local n = now()
    t.updated = n
    if t.state ~= "open" and t.started == nil then
        t.started = n
    end
    if t.state == "finished" and t.finished == nil then
        t.finished = n
    elseif t.state ~= "finished" then
        t.finished = nil
    end
end

-- read_venue: tournament id's venue record and its version, or nil, nil.
local function read_venue(id)
    local records = nk.storage_read({ { collection = M.VENUE, key = id } })
    if #records == 0 or type(records[1].value) ~= "table" then
        return nil, nil
    end
    return venue.ensure(records[1].value), records[1].version
end

M.read_venue = read_venue

-- Presence: a setup is online while it polled in the last seen_seconds
-- (the node's local cache; never stored).
local function presence_key(tid, sid)
    return "ikemen_tsetup:" .. tostring(tid) .. ":" .. tostring(sid)
end

local function seen(tid, sid, seen_seconds)
    limits.cache_put(presence_key(tid, sid), now(), seen_seconds)
end

local function online_map(tid, v)
    local out = {}
    for _, s in ipairs(v.setups) do
        out[s.id] = limits.cache_get(presence_key(tid, s.id)) ~= nil
    end
    return out
end

-- Players' presence (shown to organisers; online calls never wait for it).
local function player_key(tid, entrant_id)
    return "ikemen_tplayer:" .. tostring(tid) .. ":" .. tostring(entrant_id)
end

local function player_seen(tid, entrant_id, seen_seconds)
    if entrant_id then
        limits.cache_put(player_key(tid, entrant_id), now(), seen_seconds)
    end
end

-- present_map: the entrants of v's online calls who polled lately.
local function present_map(tid, v)
    local out = {}
    for _, c in ipairs(v.calls) do
        if c.online then
            for _, id in ipairs({ c.a or false, c.b or false }) do
                if id then
                    out[id] = limits.cache_get(player_key(tid, id)) ~= nil
                end
            end
        end
    end
    return out
end

-- session_alive: whether match id still runs (nk.match_get), cached for
-- 5 seconds per id.
local function session_alive(id)
    local key = "ikemen_tsession:" .. tostring(id)
    local cached = limits.cache_get(key)
    if cached ~= nil then
        return cached == "yes"
    end
    local ok, match = pcall(nk.match_get, id)
    local alive = ok and match ~= nil
    limits.cache_put(key, alive and "yes" or "no", 5)
    return alive
end

M.session_alive = session_alive

-- The online call cap (IKEMEN_TOURNAMENT_ONLINE_CALLS) is the server's:
-- every open tournament's online calls count. Each venue's count is kept
-- in the node's local cache (one node, as presence), written with each
-- write or read of the venue in update_both, and read from storage when
-- it is missing. Two tournaments calling sets in the same moment may
-- pass the cap by a few.
local ONLINE_TTL = 60

local function online_key(tid)
    return "ikemen_tonline:" .. tostring(tid)
end

local function count_online(v)
    local n = 0
    local calls = type(v) == "table" and type(v.calls) == "table" and v.calls or {}
    for _, c in ipairs(calls) do
        if type(c) == "table" and c.online then
            n = n + 1
        end
    end
    return n
end

local function note_online(tid, v)
    limits.cache_put(online_key(tid), tostring(count_online(v)), ONLINE_TTL)
end

-- online_elsewhere: the online calls of the server's open tournaments
-- other than tid (the server's list of open tournaments).
local function online_elsewhere(tid)
    local records = nk.storage_read({ { collection = M.OWNERS, key = M.SERVER_KEY } })
    local list = #records > 0 and type(records[1].value) == "table" and records[1].value.open
    local n, reads = 0, {}
    for _, id in ipairs(type(list) == "table" and list or {}) do
        if type(id) == "string" and id ~= tid then
            local cached = tonumber(limits.cache_get(online_key(id)))
            if cached then
                n = n + cached
            else
                reads[#reads + 1] = { collection = M.VENUE, key = id }
            end
        end
    end
    if #reads > 0 then
        local found = {}
        for _, o in ipairs(nk.storage_read(reads)) do
            local k = count_online(o.value)
            found[o.key] = true
            n = n + k
            limits.cache_put(online_key(o.key), tostring(k), ONLINE_TTL)
        end
        for _, r in ipairs(reads) do
            if not found[r.key] then
                limits.cache_put(online_key(r.key), "0", ONLINE_TTL)
            end
        end
    end
    return n
end

M.online_elsewhere = online_elsewhere

-- The kinds of venue.due the server acts on (noresult is for the
-- organisers only).
local DUE_ACTS = { confirm = true, no_show = true, lost = true, late = true }

-- apply_due runs the server's timers on t and v (venue.due): a single
-- claim confirmed by auto, an automatic no-show, a lost session's call
-- back to called, a late player told once. Returns t_changed, v_changed
-- and adds the events.
local function apply_due(t, v, n, events)
    local t_changed, v_changed = false, false
    for _, d in ipairs(venue.due(t, v, n, { session_alive = session_alive })) do
        local c = venue.call_for_set(v, d.set)
        if DUE_ACTS[d.kind] and c and c.gen == d.gen then
            if d.kind == "confirm" then
                local ok = core.confirm(t, d.set, "auto")
                if ok then
                    t_changed = true
                    nk.logger_info(string.format("ikemen tournament: %s: set %s gen %d confirmed by auto (one claim)", t.id,
                        d.set, d.gen))
                end
            elseif d.kind == "no_show" then
                local winner = d.absent == "a" and "b" or "a"
                local ok = core.report(t, d.set, { winner = winner, no_show = true }, "auto")
                if ok then
                    t_changed = true
                    events[#events + 1] = { kind = "late", set = d.set, gen = d.gen, entrant = c[d.absent], auto = true }
                    nk.logger_info(string.format("ikemen tournament: %s: set %s gen %d: no-show of %s by auto", t.id, d.set,
                        d.gen, tostring(c[d.absent])))
                end
            elseif d.kind == "lost" then
                venue.back_to_called(c, n, false)
                v_changed = true
                nk.logger_info(string.format("ikemen tournament: %s: set %s gen %d: the session ended unplayed", t.id, d.set,
                    d.gen))
            elseif d.kind == "late" then
                c.late_told = true
                v_changed = true
                events[#events + 1] = { kind = "late", set = d.set, gen = d.gen, entrant = c[d.absent], auto = false }
            end
        end
    end
    return t_changed, v_changed
end

-- owner_of(t)(entrant id): the user an entrant is linked to, or nil (from
-- t's index: core.find_entrant would rebuild it on every call).
local function owner_of(t)
    local _, entrants = core.index(t)
    return function(id)
        local e = id and entrants[id]
        if e and e.user_id ~= nil and e.user_id ~= "" then
            return e.user_id
        end
        return nil
    end
end

local send_notifications
local claim_running

-- update_both changes tournament id and its venue together: fn(t, v, ctl)
-- gets the tournament and the venue (nil when there is none yet) and
-- returns result, t_changed, v_changed and v_new (a venue it made); it may
-- set ctl.force (assign even with auto_call off), add ctl.events, and add
-- storage writes of its own to ctl.writes (other records that must change
-- with this one, each over the version it read). (fn
-- returns its values rather than setting a variable: gopher-lua, like
-- Nakama's runtime, can lose a local that a closure changed.) Raising an
-- error writes nothing. Then the venue is reconciled with the tournament
-- and, while it runs with auto_call on, the free setups are called, and
-- everything changed goes in one storage write (Nakama's is atomic), over
-- the versions read. While a venue exists every write of the tournament
-- rewrites it too, so a venue-only write made against a stale tournament
-- fails its version check and starts again, at most 8 times. The
-- server's timers (apply_due) run in the same write. Returns t, result and
-- v; the notifications of the events go out once written.
--
-- The state's transitions are watched here, whatever path made them, so
-- that no RPC can forget a rule: a host's tournament going into running
-- (a start, or an undo that takes a finished event back) claims the
-- host's running slot (claim_running), whose owners write goes in the
-- same storage write, over the version read. A tournament of a series
-- written finished (as it finishes, when it is linked finished, or when a
-- result of its final is corrected) writes its placement snapshot
-- (core.places, in ikemen_tournament_places) in the same write, without a
-- version: the tournament's own version check guards it, and the series
-- record is never written by a finish, so linked finishes never contend
-- on it. A snapshot an undo leaves behind is stale, not wrong: the
-- standings count only events whose index row says finished, and the
-- next finish writes it again.
--
-- A check-in window that is due (core.window_due) opens before fn sees the
-- tournament, and is written with it: a player's checkin or join, or a
-- start, finds check-in open as the reads showed it, and an organiser's
-- close or off in the same write (or any later one) stands, as the window
-- opens once per start time. ctl.unopened is then the check-in as it was
-- before the window opened (nil when no window opened in this call): an
-- organiser's update that moves or takes off the start time puts it back
-- (rearm_window), as nobody can have used a window that never was written.
function M.update_both(id, fn)
    for _ = 1, RETRIES do
        local t, tv = read(id)
        local before = t.state
        local window = false
        local unopened
        if t.state == "open" and core.window_due(t, now()) then
            unopened = {}
            for k, val in pairs(type(t.checkin) == "table" and t.checkin or {}) do
                unopened[k] = val
            end
            core.apply_window(t, now())
            window = true
        end
        local v, vv = read_venue(id)
        local ctl = { events = {}, writes = {}, unopened = unopened }
        local result, t_changed, v_changed, v_new = fn(t, v, ctl)
        t_changed = t_changed or window
        if v_new then
            v = v_new
            v_changed = true
        end
        local events = {}
        for _, e in ipairs(ctl.events) do
            events[#events + 1] = e
        end
        if v then
            local n = now()
            if t.state == "running" then
                local tc, vc = apply_due(t, v, n, events)
                t_changed = t_changed or tc
                v_changed = v_changed or vc
            end
            for _, e in ipairs(venue.reconcile(t, v, n)) do
                events[#events + 1] = e
            end
            if (t.state == "running" and v.settings.auto_call) or ctl.force then
                local opts = { cap = active_settings().online_calls, elsewhere = function()
                    return online_elsewhere(id)
                end }
                for _, e in ipairs(venue.assign(t, v, n, online_map(t.id, v), owner_of(t), opts)) do
                    events[#events + 1] = e
                end
            end
        end
        -- The transition hook: a host's event going into running claims
        -- the host's slot (refused, raising, when a start finds it taken).
        local hook_writes = {}
        if t_changed and type(t.creator) == "string" and t.creator ~= "" and t.state == "running"
            and before ~= "running" then
            hook_writes[#hook_writes + 1] = claim_running(t, before)
        end
        local writes = {}
        if t_changed then
            stamp(t)
            writes = objects(t, tv)
            -- After stamp, so the snapshot has the time it finished.
            if t.series ~= nil and t.state == "finished" then
                writes[#writes + 1] = { collection = M.PLACES, key = t.id, value = core.places(t), permission_read = 0,
                    permission_write = 0 }
            end
        end
        if v and (t_changed or v_changed or #events > 0 or vv == nil) then
            writes[#writes + 1] = { collection = M.VENUE, key = id, value = v, version = vv or "*", permission_read = 0,
                permission_write = 0 }
        end
        for _, w in ipairs(ctl.writes) do
            writes[#writes + 1] = w
        end
        for _, w in ipairs(hook_writes) do
            writes[#writes + 1] = w
        end
        if #writes == 0 then
            if v then
                note_online(id, v)
            end
            return t, result, v
        end
        if pcall(nk.storage_write, writes) then
            if v then
                note_online(id, v)
            end
            send_notifications(t, v, events)
            return t, result, v
        end
    end
    nk.logger_warn("ikemen tournament: " .. tostring(id) .. " kept changing; a change was dropped")
    fail("The tournament kept changing; try again", ABORTED)
end

-- update changes tournament id: fn(t, ctl) changes it (raising an error
-- writes nothing) and returns what the RPC answers, which update returns
-- after t; ctl is update_both's (ctl.writes: other records written with
-- it). It goes through update_both, so the venue follows every change (a
-- start calls the first sets in the same write) and the transition hook
-- sees every change of state.
function M.update(id, fn)
    return M.update_both(id, function(t, _, ctl)
        return fn(t, ctl), true
    end)
end

-- ---------------------------------------------------------------------------
-- Roles

local function is_organiser(t, user_id)
    if user_id == "" or user_id == t.creator then
        return true
    end
    for _, a in ipairs(t.admins) do
        if a == user_id then
            return true
        end
    end
    return false
end

M.is_organiser = is_organiser

local function need_organiser(t, user_id)
    if not is_organiser(t, user_id) then
        fail(M.NOT_ORGANISER, PERMISSION_DENIED)
    end
end

-- The entrant linked to user_id, or nil.
local function linked_entrant(t, user_id)
    if user_id == "" then
        return nil
    end
    for _, e in ipairs(t.entrants) do
        if e.user_id == user_id then
            return e
        end
    end
    return nil
end

-- clean_admins: list (user IDs) without creator and doubles, at most
-- core.MAX_ADMINS; what names the record in the refusal ("a tournament"
-- by default, or "a series").
local function clean_admins(list, creator, what)
    if type(list) ~= "table" then
        fail("admins must be a list of user IDs")
    end
    if #list > core.MAX_ADMINS then
        fail(string.format("%s has at most %d admins", what or "a tournament", core.MAX_ADMINS))
    end
    local out, seen = {}, {}
    for _, id in ipairs(list) do
        valid_id(id, "an admin")
        if not seen[id] and id ~= creator then
            seen[id] = true
            out[#out + 1] = id
        end
    end
    return out
end

-- ---------------------------------------------------------------------------
-- The event's match rules

-- The match rule fields (the lobby's), the set fields that are the
-- tournament's options, and the set rules kept with the match rules
-- (switch_sides and winner_keeps_selection: online sets play them through
-- the ranked set's flow).
local RULE_FIELDS = {}
for _, f in ipairs(match_rules.FIELDS) do
    RULE_FIELDS[f.name] = true
end
local SET_RULES = {
    best_of = "best_of is an option of the tournament (options.best_of, pools_best_of, top_best_of and gf_best_of)",
}
local SIDE_RULES = { switch_sides = true, winner_keeps_selection = true }

-- clean_rules checks the event's match rules: the lobby's match fields,
-- clamped to their ranges (match_rules.normalize_lobby), and the set rules
-- switch_sides and winner_keeps_selection (true or false); best_of,
-- unknown fields and values that are no value of their field are refused.
local function clean_rules(input)
    if type(input) ~= "table" then
        fail("rules must be an object of match rules")
    end
    local match_input = {}
    for k, x in pairs(input) do
        if type(k) ~= "string" then
            fail("rules must be an object of match rules")
        end
        if SET_RULES[k] then
            fail(SET_RULES[k])
        end
        if SIDE_RULES[k] then
            if type(x) ~= "boolean" then
                fail(string.format("rules.%s must be true or false", k))
            end
        elseif k ~= "v" and not RULE_FIELDS[k] then
            fail("unknown rule " .. k)
        else
            match_input[k] = x
        end
    end
    local out = match_rules.normalize_lobby(match_input) or {}
    for k in pairs(match_input) do
        if k ~= "v" and out[k] == nil then
            fail(string.format("rules.%s is not a value of that rule", k))
        end
    end
    for k in pairs(SIDE_RULES) do
        if input[k] ~= nil then
            out[k] = input[k]
        end
    end
    return out
end

-- default_rules: the rules and best-of a new event of game gets when its
-- create leaves them out, which are the server's ranked rules for that
-- game (match_rules.ranked: IKEMEN_RANKED_RULES, its games entry or its
-- default, with the built-in rules under what an entry leaves out). The
-- rules are the fields clean_rules takes (the match fields and the set
-- rules switch_sides and winner_keeps_selection, checked by clean_rules
-- itself); best_of is the event's options.best_of. Returns nil when the
-- server has no IKEMEN_RANKED_RULES: then an event created without rules
-- has none (each setup or host plays its own) and one without best_of has
-- no fixed score, as before these defaults. A value that is not JSON
-- still counts as set: ranked sets then play the built-in rules, and so
-- do new events.
local function default_rules(context, game)
    local text = ((context and context.env) or {}).IKEMEN_RANKED_RULES
    if type(text) ~= "string" or not string.find(text, "%S") then
        return nil
    end
    local ranked = match_rules.ranked(context, game)
    local input = {}
    for k, x in pairs(ranked) do
        if k ~= "best_of" then
            input[k] = x
        end
    end
    -- parse_ranked has clamped every value, so clean_rules takes them all;
    -- a refusal here would be a bug, and must not break create, get or
    -- list.
    local ok, rules = pcall(clean_rules, input)
    if not ok then
        nk.logger_warn("ikemen tournament: the ranked rules are no event rules: " .. tostring(rules))
        return nil
    end
    return rules, match_rules.normalize_best_of(ranked.best_of)
end

-- ---------------------------------------------------------------------------
-- Series records

-- The id lists of a stored object (an owners object, a series' events),
-- without anything that is not an id.
local function id_list(list)
    local out = {}
    for _, id in ipairs(type(list) == "table" and list or {}) do
        if type(id) == "string" and id ~= "" then
            out[#out + 1] = id
        end
    end
    return out
end

-- drop_id: list without id, and whether it held it.
local function drop_id(list, id)
    local out, found = {}, false
    for _, x in ipairs(list) do
        if x == id then
            found = true
        else
            out[#out + 1] = x
        end
    end
    return out, found
end

local function has_id(list, id)
    for _, x in ipairs(list) do
        if x == id then
            return true
        end
    end
    return false
end

-- ensure_series: a stored series record with every field (one a later
-- version adds is kept). Its points_table is a checked copy (the default,
-- core.SERIES_POINTS, when it has none or a broken one: never the shared
-- table itself, which every Lua runtime of the server shares).
local function ensure_series(rec)
    rec.name = type(rec.name) == "string" and rec.name or ""
    rec.creator = type(rec.creator) == "string" and rec.creator or ""
    rec.admins = id_list(rec.admins)
    rec.events = id_list(rec.events)
    rec.count_best = tonumber(rec.count_best) or 0
    rec.seq = tonumber(rec.seq) or 0
    rec.points_table = (rec.points_table ~= nil and core.clean_points(rec.points_table))
        or core.clean_points(core.SERIES_POINTS)
    return rec
end

-- read_series: series sid's record and its version, or nil, nil.
local function read_series(sid)
    local records = nk.storage_read({ { collection = M.SERIES, key = sid } })
    if #records == 0 or type(records[1].value) ~= "table" then
        return nil, nil
    end
    return ensure_series(records[1].value), records[1].version
end

-- A series' organisers: its creator, its admins and the http_key.
local function is_series_organiser(rec, user_id)
    if user_id == "" or user_id == rec.creator then
        return true
    end
    return has_id(rec.admins, user_id)
end

-- series_object: the write of series record rec over version, with seq
-- one more (as the owners objects', so that every write moves the
-- version) and updated now.
local function series_object(rec, version)
    rec.seq = (tonumber(rec.seq) or 0) + 1
    rec.updated = now()
    return { collection = M.SERIES, key = rec.id, value = rec, version = version, permission_read = 0,
        permission_write = 0 }
end

-- link_series(t, sid, user_id, ctl): t joins series sid, or leaves its
-- series (sid ""), inside an update of t (ctl: update_both's). The only
-- way a tournament joins or leaves a series, so that nobody can pull
-- someone else's events into their series:
--   join   the caller organises t (need_organiser) and the series
--          (is_series_organiser); the series exists (5, M.NO_SERIES) and
--          has room (8, M.SERIES_FULL: core.SERIES_EVENTS events). t goes
--          at the end of its events; a t already there stays where it is.
--          A t in another series leaves that one in the same write.
--   leave  organising t or its series is enough. A series that is gone
--          (deleted) is only forgotten.
-- The series records changed are written over the versions read, through
-- ctl.writes, in the same storage write as t: another writer in between
-- makes update_both start the whole change again. Returns whether t
-- changed. Linking a finished t writes its placement snapshot too
-- (update_both, as t is written finished).
local function link_series(t, sid, user_id, ctl)
    if type(sid) ~= "string" then
        fail('series must be a series id, or "" to leave the series')
    end
    local old = t.series
    if sid == "" then
        local rec, version
        if old ~= nil then
            rec, version = read_series(old)
        end
        if not is_organiser(t, user_id) and not (rec and is_series_organiser(rec, user_id)) then
            fail(M.NOT_ORGANISER, PERMISSION_DENIED)
        end
        if old == nil then
            return false
        end
        t.series = nil
        if rec then
            local kept, found = drop_id(rec.events, t.id)
            if found then
                rec.events = kept
                ctl.writes[#ctl.writes + 1] = series_object(rec, version)
            end
        end
        return true
    end
    valid_id(sid, "series")
    need_organiser(t, user_id)
    local rec, version = read_series(sid)
    if rec == nil then
        fail(M.NO_SERIES, NOT_FOUND)
    end
    if not is_series_organiser(rec, user_id) then
        fail(M.NOT_SERIES_ORGANISER, PERMISSION_DENIED)
    end
    local listed = has_id(rec.events, t.id)
    if old == sid and listed then
        return false
    end
    if not listed then
        if #rec.events >= core.SERIES_EVENTS then
            fail(string.format(M.SERIES_FULL, core.SERIES_EVENTS), RESOURCE_EXHAUSTED)
        end
        rec.events[#rec.events + 1] = t.id
        ctl.writes[#ctl.writes + 1] = series_object(rec, version)
    end
    if old ~= nil and old ~= sid then
        local prev, prev_version = read_series(old)
        if prev then
            local kept, found = drop_id(prev.events, t.id)
            if found then
                prev.events = kept
                ctl.writes[#ctl.writes + 1] = series_object(prev, prev_version)
            end
        end
    end
    t.series = sid
    return true
end

-- forget_series_event takes tournament tid off series sid's events, over
-- the version read: best effort (a write that keeps failing is logged),
-- for a tournament that is gone. Readers never need it: series_get hides
-- an event whose index row is gone.
local function forget_series_event(sid, tid)
    for _ = 1, RETRIES do
        local rec, version = read_series(sid)
        if rec == nil then
            return
        end
        local kept, found = drop_id(rec.events, tid)
        if not found then
            return
        end
        rec.events = kept
        if pcall(nk.storage_write, { series_object(rec, version) }) then
            return
        end
    end
    nk.logger_warn(string.format("ikemen tournament: %s: could not take it off series %s", tostring(tid), tostring(sid)))
end

-- ---------------------------------------------------------------------------
-- The view a caller gets

-- The caller's own sign-up request (and its place in t.requests), or nil.
local function own_request(t, user_id)
    if user_id == "" then
        return nil
    end
    for i, r in ipairs(t.requests) do
        if r.user_id == user_id then
            return r, i
        end
    end
    return nil
end

-- called_sets: the set ids the venue of t has called (a set), for the
-- hidden draw; nil when t's draw is not hidden.
local function called_sets(t)
    if not core.hides(t) then
        return nil
    end
    local out = {}
    local v = read_venue(t.id)
    for _, c in ipairs(v and v.calls or {}) do
        out[c.set] = true
    end
    return out
end

-- features: what this server's tournaments do beyond 49cf9e8d's, for a
-- game to show only what the server takes (an older server's create drops
-- the new fields without a word, and its update refuses them): schedule
-- (starts_at, starts_in and checkin_minutes, and delete in the game),
-- series (the series RPCs, and series in create and update), the running
-- slots a host has (IKEMEN_TOURNAMENT_RUNNING, 0: no limit) and how far
-- ahead a start time may be (schedule_days).
local function features()
    local s = active_settings()
    return { schedule = true, series = true, running = s.running, schedule_days = s.schedule_days }
end

-- view: the core's view of t for user_id (core.view, the check-in window
-- shown open from when it is due), with you (their entrant), requested,
-- starts_in (seconds to the start time, from the server's clock: negative
-- once it has passed, so a game needs no clock of its own), can_delete
-- (the creator, or the http_key), features and now (the server's time),
-- series_name (the name of t's series; none when the series is gone) and
-- the fields of extra. series_rec is t's series record when the caller
-- has read it already (false: it is gone), else nil.
local function view(t, user_id, extra, series_rec)
    local organiser = is_organiser(t, user_id)
    local n = now()
    local v = core.view(t, organiser, { called = not organiser and called_sets(t) or nil, now = n })
    local e = linked_entrant(t, user_id)
    v.you = e and e.id or nil
    if not organiser and own_request(t, user_id) then
        v.requested = true
    end
    if type(t.starts_at) == "number" then
        v.starts_in = t.starts_at - n
    end
    v.can_delete = user_id == "" or user_id == t.creator
    if t.series ~= nil then
        if series_rec == nil then
            series_rec = read_series(t.series) or false
        end
        v.series_name = series_rec and series_rec.name or nil
    end
    v.features = features()
    v.now = n
    for k, x in pairs(extra or {}) do
        v[k] = x
    end
    return v
end

-- ---------------------------------------------------------------------------
-- Open tournaments per organiser and on the server

-- The ids of record (an owners object) whose tournaments are still open or
-- running.
local function prune(ids)
    if type(ids) ~= "table" or #ids == 0 then
        return {}
    end
    local reads = {}
    for _, id in ipairs(ids) do
        reads[#reads + 1] = { collection = M.INDEX, key = id }
    end
    local open = {}
    for _, o in ipairs(nk.storage_read(reads)) do
        if type(o.value) == "table" and o.value.state ~= "finished" then
            open[o.key] = true
        end
    end
    local out = {}
    for _, id in ipairs(ids) do
        if open[id] then
            out[#out + 1] = id
        end
    end
    return out
end

-- owners_record: a copy of the whole owners object of key ({open,
-- running, seq}, and any field a later version adds, which every write
-- keeps) and its version, or {open = {}}, "*". An object stored before the
-- running slot has only open: it reads as no running list and seq 0.
local function owners_record(key)
    local records = nk.storage_read({ { collection = M.OWNERS, key = key } })
    if #records == 0 or type(records[1].value) ~= "table" then
        return { open = {} }, "*"
    end
    local rec = {}
    for k, x in pairs(records[1].value) do
        rec[k] = x
    end
    if type(rec.open) ~= "table" then
        rec.open = {}
    end
    return rec, records[1].version
end

-- cut: s at most n characters (UTF-8: never half a character).
local function cut(s, n)
    s = tostring(s or "")
    local chars, i = 0, 1
    while i <= #s do
        local b = s:byte(i)
        if b < 0x80 or b >= 0xC0 then
            chars = chars + 1
            if chars > n then
                return s:sub(1, i - 1)
            end
        end
        i = i + 1
    end
    return s
end

-- claim_running(t, before): the running slot of t's host (t.creator, never
-- "": the http_key's own events are exempt), for t going into running from
-- before. Called by update_both's transition hook, inside its retry loop.
--
-- The host's tournaments are the ids of their owners object's running and
-- open lists (open too: every create put its id there, so an event that
-- was running before the slot existed is found, and counts), read in one
-- batch from their index rows (a row that is gone, a deleted event, is
-- skipped). A start (before "open") is refused (code 9, M.RUNNING_DENIED)
-- when IKEMEN_TOURNAMENT_RUNNING of them other than t already run; an undo
-- that takes a finished event back to running is never refused (results
-- must always be correctable), and is registered all the same, so that the
-- host's next start waits until it finishes again. Admins never hold a
-- slot, and whoever presses START (an admin, the http_key) is bound by the
-- host's.
--
-- Returns the owners write: the object kept whole, open pruned of finished
-- events (as prune) with t added, running set to those still running and
-- t, and seq one more, over the version read. seq is what makes the
-- version move: Nakama's version is a hash of the value, so a write that
-- left the value as it was (an undo whose lists come out the same) would
-- keep the version, and another start that read the same version would
-- pass its check. With seq, every claim moves it, so of two claims that
-- read the same version only the first is written; the other's whole
-- write fails, update_both starts it again, and it sees the first.
claim_running = function(t, before)
    local rec, version = owners_record(t.creator)
    local candidates, seen = {}, {}
    for _, list in ipairs({ id_list(rec.open), id_list(rec.running) }) do
        for _, id in ipairs(list) do
            if not seen[id] then
                seen[id] = true
                candidates[#candidates + 1] = id
            end
        end
    end
    local reads = {}
    for _, id in ipairs(candidates) do
        if id ~= t.id then
            reads[#reads + 1] = { collection = M.INDEX, key = id }
        end
    end
    local rows = {}
    if #reads > 0 then
        for _, o in ipairs(nk.storage_read(reads)) do
            if type(o.value) == "table" then
                rows[o.key] = o.value
            end
        end
    end
    -- In the order of the lists, t kept in its place (so that a claim that
    -- changes nothing else leaves the lists as they were: only seq moves).
    local busy, kept_open, has_t = {}, {}, false
    for _, id in ipairs(candidates) do
        local row = rows[id]
        if id == t.id then
            kept_open[#kept_open + 1] = id
            has_t = true
        elseif row ~= nil and row.state ~= "finished" then
            kept_open[#kept_open + 1] = id
            if row.state == "running" then
                busy[#busy + 1] = id
            end
        end
    end
    local s = active_settings()
    if before == "open" and s.running > 0 and #busy >= s.running then
        fail(string.format(M.RUNNING_DENIED, cut(rows[busy[1]].name, 32)), FAILED_PRECONDITION)
    end
    if not has_t then
        kept_open[#kept_open + 1] = t.id
    end
    busy[#busy + 1] = t.id
    rec.open = kept_open
    rec.running = busy
    rec.seq = (tonumber(rec.seq) or 0) + 1
    return { collection = M.OWNERS, key = t.creator, value = rec, version = version, permission_read = 0,
        permission_write = 0 }
end

-- forget_owned takes tournament id off the owners object key (open and
-- running), seq one more, over the version read: best effort, a write that
-- keeps failing is logged. Nothing is written when key does not list id.
local function forget_owned(key, id)
    for _ = 1, RETRIES do
        local rec, version = owners_record(key)
        if version == "*" then
            return
        end
        local found = false
        for _, field in ipairs({ "open", "running" }) do
            if type(rec[field]) == "table" then
                local kept = {}
                for _, x in ipairs(rec[field]) do
                    if x == id then
                        found = true
                    else
                        kept[#kept + 1] = x
                    end
                end
                rec[field] = kept
            end
        end
        if not found then
            return
        end
        rec.seq = (tonumber(rec.seq) or 0) + 1
        if pcall(nk.storage_write, { { collection = M.OWNERS, key = key, value = rec, version = version,
            permission_read = 0, permission_write = 0 } }) then
            return
        end
    end
    nk.logger_warn(string.format("ikemen tournament: %s: could not take it off the owners of %s", tostring(id),
        tostring(key)))
end

-- ---------------------------------------------------------------------------
-- RPCs

-- The rate classes: changes, reads and the floor's polls, each with its
-- own limit per player and minute (the http_key has none).
local RATE_CLASSES = {
    write = { key = "tournament:", setting = "per_minute" },
    read = { key = "tournament_read:", setting = "reads_per_minute" },
    poll = { key = "tournament_poll:", setting = "polls_per_minute" },
}

-- rpc wraps an RPC: the server switch, the request size, the rate limit
-- of its class ("write", "read" or "poll"; true is write, false read) and
-- the payload's decoding.
local function rpc(fn, class)
    if class == true then
        class = "write"
    elseif class == false then
        class = "read"
    end
    local rate = RATE_CLASSES[class]
    return function(context, payload)
        context = context or {}
        if M.mode(context) == "off" then
            fail(M.OFF, FAILED_PRECONDITION)
        end
        local s = M.settings(context)
        active = s
        if payload ~= nil and #payload > s.request_bytes then
            fail(string.format("the request is larger than this server takes (%d bytes)", s.request_bytes))
        end
        local user_id = user_of(context)
        if user_id ~= "" then
            if not limits.allow(rate.key .. user_id, s[rate.setting], 60) then
                fail("Too many requests", RESOURCE_EXHAUSTED)
            end
        end
        return encode(fn(context, decode(payload), s, user_id))
    end
end

local clean_venue_settings

-- schedule_of: the start time data asks for at n, for core.set_schedule:
-- starts_at as it is (nil: no change; false or 0: none), or starts_in
-- (seconds from the server's now, for tools: now plus starts_in, rounded to
-- the minute; false or 0: none). Not both.
local function schedule_of(data, n)
    if data.starts_at ~= nil and data.starts_in ~= nil then
        fail("give starts_at or starts_in, not both")
    end
    local x = data.starts_in
    if x == nil then
        return data.starts_at
    end
    if x == false or x == 0 then
        return false
    end
    if type(x) ~= "number" or x ~= x or x ~= math.floor(x) then
        fail("starts_in must be whole seconds from now, or 0 for no start time")
    end
    return math.floor((n + x + 30) / 60) * 60
end

-- create {name, game, format, options, rules_text, rules, admins, entrants,
-- venue, starts_at, starts_in, checkin_minutes, series} -> the tournament's
-- view.
-- venue ({online_calls, host}) makes the venue record at once, so an
-- online event has its settings from the start. Without rules, or
-- options.best_of, the event gets the server's ranked rules for its game
-- (default_rules). starts_at (or starts_in) and checkin_minutes schedule
-- it, as update does; a scheduled event counts toward the caps as any open
-- one. series (a series id; "" is none) links it to a series the caller
-- organises, in the same write (as link_series: the series must exist and
-- have room). Unknown fields are ignored, as ever (an older game's create
-- works on any server).
function M.create(context, data, s, user_id)
    if not M.may_create(context, user_id) then
        fail(M.CREATE_DENIED, PERMISSION_DENIED)
    end
    local made_venue
    if data.venue ~= nil then
        if type(data.venue) ~= "table" then
            fail("venue must be an object: {online_calls, host}")
        end
        for k in pairs(data.venue) do
            if k ~= "online_calls" and k ~= "host" then
                fail("venue takes online_calls and host")
            end
        end
    end
    local t = must(core.new({
        id = nk.uuid_v4(), name = data.name, game = data.game, format = data.format, options = data.options,
        rules_text = data.rules_text, creator = user_id, created = now(), max_entrants = s.entrants,
    }))
    if data.admins ~= nil then
        t.admins = clean_admins(data.admins, user_id)
    end
    -- What the create leaves out comes from the server's ranked rules for
    -- the event's game (default_rules; nothing when the server has none):
    -- the match rules when it has no rules (rules {} is a choice: none),
    -- and options.best_of when its options have none. An organiser's own
    -- choice always wins, and both change later with update as ever.
    local rules_default, best_of_default = default_rules(context, t.game)
    if data.rules ~= nil then
        t.rules = clean_rules(data.rules)
    elseif rules_default ~= nil then
        t.rules = rules_default
    end
    if best_of_default ~= nil and t.options.best_of == nil then
        t.options.best_of = best_of_default
    end
    local n = now()
    must(core.set_schedule(t, schedule_of(data, n), data.checkin_minutes, n, s.schedule_days))
    if data.series ~= nil and type(data.series) ~= "string" then
        fail('series must be a series id, or "" for none')
    elseif data.series ~= nil and data.series ~= "" then
        t.series = valid_id(data.series, "series")
    end
    if data.entrants ~= nil then
        if type(data.entrants) ~= "table" then
            fail("entrants must be a list")
        end
        for i, e in ipairs(data.entrants) do
            local _, msg, kind = core.add_entrant(t, e)
            if msg then
                must(nil, string.format("entrant %d: %s", i, msg), kind)
            end
        end
    end
    core.refresh(t)
    stamp(t)
    if data.venue ~= nil then
        made_venue = venue.new(t.id)
        clean_venue_settings(made_venue, data.venue)
    end
    for _ = 1, RETRIES do
        local writes = objects(t, "*")
        if made_venue then
            writes[#writes + 1] = { collection = M.VENUE, key = t.id, value = made_venue, version = "*", permission_read = 0,
                permission_write = 0 }
        end
        -- Its series, read again on every pass, gets it at the end of its
        -- events, over the version read.
        if t.series ~= nil then
            local rec, series_version = read_series(t.series)
            if rec == nil then
                fail(M.NO_SERIES, NOT_FOUND)
            end
            if not is_series_organiser(rec, user_id) then
                fail(M.NOT_SERIES_ORGANISER, PERMISSION_DENIED)
            end
            if #rec.events >= core.SERIES_EVENTS then
                fail(string.format(M.SERIES_FULL, core.SERIES_EVENTS), RESOURCE_EXHAUSTED)
            end
            rec.events[#rec.events + 1] = t.id
            writes[#writes + 1] = series_object(rec, series_version)
        end
        -- The owners objects are written whole (running, seq and any other
        -- field kept; only open changes), with seq one more.
        if user_id ~= "" then
            local rec, own_version = owners_record(user_id)
            local own = prune(rec.open)
            if s.per_organiser > 0 and #own >= s.per_organiser then
                fail(string.format(M.PER_ORGANISER_DENIED, #own), RESOURCE_EXHAUSTED)
            end
            own[#own + 1] = t.id
            rec.open = own
            rec.seq = (tonumber(rec.seq) or 0) + 1
            writes[#writes + 1] = { collection = M.OWNERS, key = user_id, value = rec, version = own_version,
                permission_read = 0, permission_write = 0 }
        end
        local server_rec, all_version = owners_record(M.SERVER_KEY)
        local all = prune(server_rec.open)
        if s.max > 0 and #all >= s.max then
            fail(string.format("this server has %d tournaments open or running, the most it allows", #all), RESOURCE_EXHAUSTED)
        end
        all[#all + 1] = t.id
        server_rec.open = all
        server_rec.seq = (tonumber(server_rec.seq) or 0) + 1
        writes[#writes + 1] = { collection = M.OWNERS, key = M.SERVER_KEY, value = server_rec, version = all_version,
            permission_read = 0, permission_write = 0 }
        if pcall(nk.storage_write, writes) then
            nk.logger_info(string.format("ikemen tournament: %s (%s) created by %s", t.id, t.name,
                user_id ~= "" and user_id or "the server"))
            return view(t, user_id)
        end
    end
    fail("Too many tournaments are being created at once; try again", ABORTED)
end

-- get {id, since} -> the tournament's view (organisers see more), with
-- since (the stored version; with the series record's for a tournament of
-- a series, whose name the view carries) and default_rules and
-- default_best_of (the server's defaults for its game, when it has some);
-- {unchanged, since} when since is still the stored version.
function M.get(context, data, s, user_id)
    local t, version = read(data.id)
    -- With the draw hidden, a call (a venue write) shows a set to its
    -- players: since follows the venue too.
    if core.hides(t) and not is_organiser(t, user_id) then
        local _, vv = read_venue(data.id)
        version = tostring(version) .. "/" .. tostring(vv or "-")
    end
    -- A check-in window that is due shows open with no write: since moves
    -- once, so a game polling with since sees it open.
    if core.window_due(t, now()) then
        version = tostring(version) .. "/w"
    end
    -- A renamed series renames it in the view: since follows the series.
    local series_rec
    if t.series ~= nil then
        local series_version
        series_rec, series_version = read_series(t.series)
        version = tostring(version) .. "/s" .. tostring(series_version or "-")
        series_rec = series_rec or false
    end
    if data.since ~= nil and data.since == version then
        return { unchanged = true, since = version }
    end
    -- The rules a new event of this game would get (default_rules), so a
    -- newer game can show them, as a reset to the server's rules; older
    -- games ignore them.
    local rules_default, best_of_default = default_rules(context, t.game)
    return view(t, user_id, { since = version, default_rules = rules_default, default_best_of = best_of_default },
        series_rec)
end

local STATES = { open = true, running = true, finished = true, all = true }

-- list {state, limit, cursor, organiser, mine, upcoming, series} ->
-- {tournaments, cursor, features, now, default_rules, default_best_of}
-- (the last two only on a server with IKEMEN_RANKED_RULES).
-- organiser keeps the caller's tournaments as an organiser; mine, those
-- they organise or are an entrant of; upcoming, the open and running ones;
-- series, those of one series (an older server ignores both). Each row's
-- you is "organiser", "entrant" or nil; starts_at and starts_in (from the
-- server's now) are its start time, checkin is whether check-in is open,
-- its window's too, and series and series_name its series (one read of
-- the page's series records; no series_name when the series is gone).
function M.list(context, data, s, user_id)
    local state = data.state or "all"
    if type(state) ~= "string" or not STATES[state] then
        fail("state must be open, running, finished or all")
    end
    local limit = core.whole(data.limit, "limit", 1, 100)
    if data.limit ~= nil and limit == nil then
        fail("limit must be a whole number from 1 to 100")
    end
    limit = limit or 20
    local cursor = data.cursor or ""
    if type(cursor) ~= "string" or #cursor > 1024 then
        fail("cursor must be the cursor of the previous page")
    end
    local organised = data.organiser == true
    local mine = data.mine == true
    local upcoming = data.upcoming == true
    local series = data.series
    if series ~= nil then
        valid_id(series, "series")
    end
    local n = now()
    local out = {}
    for _ = 1, LIST_PAGES do
        local objects_, next_cursor = nk.storage_list(M.SYSTEM_USER, M.INDEX, limit - #out, cursor)
        for _, o in ipairs(objects_ or {}) do
            local v = o.value
            if (o.user_id == nil or o.user_id == "" or o.user_id == M.SYSTEM_USER) and type(v) == "table"
                and (state == "all" or v.state == state)
                and (not upcoming or v.state == "open" or v.state == "running")
                and (series == nil or v.series == series) then
                local organiser = is_organiser({ creator = v.creator, admins = type(v.admins) == "table" and v.admins or {} },
                    user_id)
                local member = false
                if user_id ~= "" and type(v.members) == "table" then
                    for _, m in ipairs(v.members) do
                        if m == user_id then
                            member = true
                        end
                    end
                end
                local you = organiser and "organiser" or (member and "entrant" or nil)
                if (not organised or organiser) and (not mine or you ~= nil) then
                    local starts_at = tonumber(v.starts_at)
                    local due = core.window_due({ state = v.state, starts_at = starts_at,
                        checkin_minutes = v.checkin_minutes, checkin = { auto_at = v.checkin_auto_at } }, n)
                    out[#out + 1] = {
                        id = v.id, name = v.name, game = v.game, format = v.format, state = v.state, phase = v.phase,
                        entrants = v.entrants, created = v.created, started = v.started, finished = v.finished,
                        updated = v.updated, organiser = organiser, you = you, starts_at = starts_at,
                        starts_in = starts_at and starts_at - n or nil, checkin = v.checkin_open == true or due,
                        series = (type(v.series) == "string" and v.series ~= "") and v.series or nil,
                    }
                end
            end
        end
        cursor = next_cursor or ""
        if cursor == "" or #out >= limit then
            break
        end
    end
    local reads, asked = {}, {}
    for _, r in ipairs(out) do
        if r.series ~= nil and not asked[r.series] then
            asked[r.series] = true
            reads[#reads + 1] = { collection = M.SERIES, key = r.series }
        end
    end
    if #reads > 0 then
        local names = {}
        for _, o in ipairs(nk.storage_read(reads)) do
            if type(o.value) == "table" and type(o.value.name) == "string" then
                names[o.key] = o.value.name
            end
        end
        for _, r in ipairs(out) do
            r.series_name = r.series and names[r.series] or nil
        end
    end
    -- The rules a new event gets when its create leaves them out
    -- (default_rules, for the game the create form sends: none, so the
    -- ranked rules' default entry), so a newer game's NEW TOURNAMENT shows
    -- them filled in; older games ignore them, and a server without
    -- IKEMEN_RANKED_RULES answers neither.
    local rules_default, best_of_default = default_rules(context, "")
    return { tournaments = out, cursor = cursor, features = features(), now = n, default_rules = rules_default,
        default_best_of = best_of_default }
end

-- Fills the points of linked entrants from their ranked rating in the
-- tournament's game (a read: tournaments never write ratings).
local function use_ratings(t)
    if t.game == "" then
        fail("the tournament has no game, so there is no rating to read")
    end
    local reads, by_user = {}, {}
    for _, e in ipairs(t.entrants) do
        if e.user_id ~= nil and e.user_id ~= "" then
            reads[#reads + 1] = { collection = "ikemen_rating", key = t.game, user_id = e.user_id }
            by_user[e.user_id] = e
        end
    end
    local n = 0
    if #reads > 0 then
        for _, o in ipairs(nk.storage_read(reads)) do
            local e = by_user[o.user_id]
            local r = type(o.value) == "table" and tonumber(o.value.rating) or nil
            if e and r then
                must(core.edit_entrant(t, e.id, { points = math.floor(r + 0.5) }))
                n = n + 1
            end
        end
    end
    return n
end

local CHECKIN = { open = true, close = true, off = true }

local UPDATE_KEYS = {
    id = true, name = true, game = true, rules_text = true, format = true, options = true, admins = true,
    add = true, remove = true, edit = true, import = true, replace = true, keep_apart = true, checkin = true,
    use_ratings = true, swap = true, rules = true, requests = true, starts_at = true, starts_in = true,
    checkin_minutes = true, series = true,
}

local REQUEST_ACTION_KEYS = { user_id = true, action = true, entrant = true }

-- make_own gives an entrant a signed-up player's tag and team (as their
-- profile's: the organiser's entries win) and checks them in when check-in
-- is open: a player who joins while it is open is there.
local function make_own(t, e, tag, team)
    e.profile_tag = (tag ~= nil and tag ~= "") and tag or nil
    e.profile_team = (team ~= nil and team ~= "") and team or nil
    if t.checkin.open then
        must(core.checkin(t, e.id, {}))
    end
end

-- handle_requests adds, links or refuses sign-up requests (organisers).
local function handle_requests(t, list)
    if t.state ~= "open" then
        fail("sign-up requests are handled only before the tournament starts", FAILED_PRECONDITION)
    end
    if type(list) ~= "table" then
        fail("requests must be a list of {user_id, action, entrant}")
    end
    for i, item in ipairs(list) do
        if type(item) ~= "table" then
            fail(string.format("requests %d is not an object", i))
        end
        for k in pairs(item) do
            if type(k) ~= "string" or not REQUEST_ACTION_KEYS[k] then
                fail(string.format("requests %d: unknown field %s", i, tostring(k)))
            end
        end
        if type(item.user_id) ~= "string" then
            fail(string.format("requests %d: user_id is missing", i))
        end
        local req, at = own_request(t, item.user_id)
        if not req then
            fail(string.format("requests %d: that user has no request", i), NOT_FOUND)
        end
        if item.action == "add" then
            local e, msg, kind = core.add_entrant(t, { name = req.name, user_id = req.user_id })
            if not e then
                must(nil, string.format("requests %d: %s", i, msg), kind)
            end
            -- The player signed up: their own entry, which they may leave.
            e.self = true
            make_own(t, e, req.tag, req.team)
        elseif item.action == "link" then
            local id = item.entrant or req.entrant
            if type(id) ~= "string" then
                fail(string.format("requests %d: link needs the entrant to link", i))
            end
            local e, msg, kind = core.edit_entrant(t, id, { user_id = req.user_id })
            if not e then
                must(nil, string.format("requests %d: %s", i, msg), kind)
            end
            make_own(t, e, req.tag, req.team)
        elseif item.action ~= "refuse" then
            fail(string.format("requests %d: action must be add, link or refuse", i))
        end
        table.remove(t.requests, at)
    end
end

-- rearm_window: after an update moved t's start time or window (at n), a
-- window that opened only because this same call read t (update_both's
-- ctl.unopened) is put back as it was, and opens again only when the new
-- schedule is due too. So postponing an event during its window arms the
-- window for the new time, and taking the start time off leaves check-in
-- as it was, rather than open and used (which would make START drop
-- everyone who had not checked in).
local function rearm_window(t, ctl, n)
    if type(ctl) ~= "table" or type(ctl.unopened) ~= "table" then
        return
    end
    t.checkin = ctl.unopened
    ctl.unopened = nil
    if core.window_due(t, n) then
        core.apply_window(t, n)
    end
end

-- update {id, name, game, rules_text, format, options, admins, add, remove,
-- edit, import, replace, keep_apart, checkin, use_ratings, swap, rules,
-- requests, starts_at, starts_in, checkin_minutes, series} -> the view,
-- with notes. Every change of one call is made, or none. rules (the
-- event's match rules) change in any state; requests ({user_id, action =
-- add, link or refuse, entrant}) and the schedule (starts_at or starts_in,
-- and checkin_minutes: core.set_schedule; null is no change, 0 or false
-- takes the start time off) only while open. series (a series id, or ""
-- to leave its series: link_series) changes in any state; an update of
-- only {id, series = ""} may come from an organiser of the series who
-- does not organise the tournament.
function M.update_rpc(context, data, s, user_id)
    local unlink_only = data.series == ""
    for k in pairs(data) do
        if type(k) ~= "string" or not UPDATE_KEYS[k] then
            fail("unknown field " .. tostring(k))
        end
        if k ~= "id" and k ~= "series" then
            unlink_only = false
        end
    end
    local t, notes = M.update(data.id, function(t, ctl)
        if not unlink_only then
            need_organiser(t, user_id)
        end
        local notes = {}
        if data.name ~= nil then
            t.name = must(core.text_field(data.name, "name", core.TITLE_CHARS, true))
        end
        if data.rules_text ~= nil then
            t.rules_text = must(core.text_field(data.rules_text, "rules_text", core.RULES_TEXT_CHARS, false,
                core.RULES_TEXT_CHARS * 4))
        end
        if data.game ~= nil then
            if t.state ~= "open" then
                fail("the game can change only before the tournament starts", FAILED_PRECONDITION)
            end
            t.game = must(core.text_field(data.game, "game", core.GAME_CHARS))
        end
        if data.rules ~= nil then
            t.rules = clean_rules(data.rules)
        end
        if data.format ~= nil or data.options ~= nil then
            must(core.set_options(t, data.format, data.options or t.options))
        end
        if data.admins ~= nil then
            if user_id ~= "" and user_id ~= t.creator then
                fail("Only the tournament's creator can change its admins", PERMISSION_DENIED)
            end
            t.admins = clean_admins(data.admins, t.creator)
        end
        if data.remove ~= nil then
            if type(data.remove) ~= "table" then
                fail("remove must be a list of entrant ids")
            end
            for _, id in ipairs(data.remove) do
                must(core.remove_entrant(t, id))
            end
        end
        if data.edit ~= nil then
            if type(data.edit) ~= "table" then
                fail("edit must be a list of entrants with their ids")
            end
            for i, fields in ipairs(data.edit) do
                if type(fields) ~= "table" then
                    fail(string.format("edit %d is not an object", i))
                end
                local _, msg, kind = core.edit_entrant(t, fields.id, fields)
                if msg then
                    must(nil, string.format("edit %d: %s", i, msg), kind)
                end
            end
        end
        if data.add ~= nil then
            if type(data.add) ~= "table" then
                fail("add must be a list of entrants")
            end
            for i, fields in ipairs(data.add) do
                local _, msg, kind = core.add_entrant(t, fields)
                if msg then
                    must(nil, string.format("add %d: %s", i, msg), kind)
                end
            end
        end
        if data.import ~= nil then
            local imp = data.import
            if type(imp) ~= "table" or (imp.csv == nil) == (imp.json == nil) then
                fail("import must be {csv = text} or {json = a list of entrants}")
            end
            local n = must(core.import(t, imp.csv ~= nil and "csv" or "json", imp.csv or imp.json, data.replace == true))
            notes[#notes + 1] = string.format("%d entrant(s) imported", n)
        elseif data.replace ~= nil then
            fail("replace goes with import")
        end
        if data.requests ~= nil then
            handle_requests(t, data.requests)
        end
        if data.keep_apart ~= nil then
            must(core.set_keep_apart(t, data.keep_apart))
        end
        if data.starts_at ~= nil or data.starts_in ~= nil or data.checkin_minutes ~= nil then
            local n = now()
            local at, minutes = t.starts_at, t.checkin_minutes
            must(core.set_schedule(t, schedule_of(data, n), data.checkin_minutes, n, s.schedule_days))
            if t.starts_at ~= at or t.checkin_minutes ~= minutes then
                rearm_window(t, ctl, n)
            end
        end
        if data.checkin ~= nil then
            if type(data.checkin) ~= "string" or not CHECKIN[data.checkin] then
                fail("checkin must be open, close or off")
            end
            if t.state ~= "open" then
                fail("check-in is over: the tournament has started", FAILED_PRECONDITION)
            end
            if data.checkin == "open" then
                t.checkin.open = true
                t.checkin.used = true
            elseif data.checkin == "close" then
                t.checkin.open = false
            else
                t.checkin.open = false
                t.checkin.used = false
            end
        end
        if data.use_ratings == true then
            if t.state ~= "open" then
                fail("points can change only before the tournament starts", FAILED_PRECONDITION)
            end
            notes[#notes + 1] = string.format("%d rating(s) used as points", use_ratings(t))
        elseif data.use_ratings ~= nil and data.use_ratings ~= false then
            fail("use_ratings must be true or false")
        end
        local note = core.refresh(t)
        if note then
            notes[#notes + 1] = note
        end
        if data.swap ~= nil then
            local list = data.swap
            if type(list) ~= "table" then
                fail("swap must be a list of pairs of entrant ids")
            end
            if type(list[1]) == "string" then
                list = { list }
            end
            for i, p in ipairs(list) do
                if type(p) ~= "table" or type(p[1]) ~= "string" or type(p[2]) ~= "string" then
                    fail(string.format("swap %d must be a pair of entrant ids", i))
                end
                must(core.swap(t, p[1], p[2]))
            end
        end
        if data.series ~= nil then
            link_series(t, data.series, user_id, ctl)
        end
        return notes
    end)
    return view(t, user_id, { notes = notes })
end

-- checkin {id, entrant, tag, team} -> the view. A player checks in the
-- entrant linked to them, while check-in is open, with their own tag and
-- team (an organiser's entry for the entrant wins). An organiser checks in
-- any entrant (entrant: its id), open window or not.
function M.checkin(context, data, s, user_id)
    local t = M.update(data.id, function(t)
        local id = data.entrant
        if id ~= nil and is_organiser(t, user_id) then
            if type(id) ~= "string" then
                fail("entrant must be an entrant id")
            end
        else
            if user_id == "" then
                fail("entrant is missing")
            end
            local e = linked_entrant(t, user_id)
            if not e then
                fail(M.NOT_LINKED, NOT_FOUND)
            end
            if id ~= nil and id ~= e.id then
                fail(M.NOT_ORGANISER, PERMISSION_DENIED)
            end
            if t.state == "open" and not t.checkin.open then
                fail("Check-in is not open", FAILED_PRECONDITION)
            end
            id = e.id
        end
        must(core.checkin(t, id, { tag = data.tag, team = data.team }))
        core.refresh(t)
    end)
    return view(t, user_id)
end

-- start {id} -> the view, with notes: locks the bracket and makes the
-- first sets.
function M.start(context, data, s, user_id)
    local t, notes = M.update(data.id, function(t)
        need_organiser(t, user_id)
        return must(core.start(t))
    end)
    nk.logger_info(string.format("ikemen tournament: %s started", t.id))
    return view(t, user_id, { notes = notes })
end

local REPORT_KEYS = { id = true, set = true, winner = true, scores = true, dq = true, no_show = true, override = true,
    undo = true, confirm = true, claim = true }

-- report {id, set, winner, scores, dq, no_show, override, undo, confirm,
-- claim} -> the view, with result: "recorded", "waiting", "disputed" or
-- "undone". Organisers record results (override replaces one), confirm
-- the players' claims or undo a result; players (and an organiser playing
-- the set, with claim = true) claim the results of their own sets.
function M.report(context, data, s, user_id)
    for k in pairs(data) do
        if type(k) ~= "string" or not REPORT_KEYS[k] then
            fail("unknown field " .. tostring(k))
        end
    end
    if type(data.set) ~= "string" or data.set == "" or #data.set > 32 then
        fail("set must be a set id")
    end
    local t, result = M.update(data.id, function(t)
        local organiser = is_organiser(t, user_id)
        if organiser and data.claim ~= true then
            if data.undo == true then
                must(core.undo(t, data.set))
                return "undone"
            elseif data.confirm == true then
                must(core.confirm(t, data.set))
                return "recorded"
            end
            must(core.report(t, data.set, {
                winner = data.winner, scores = data.scores, dq = data.dq, no_show = data.no_show,
                override = data.override,
            }, user_id ~= "" and "organiser" or "server"))
            return "recorded"
        end
        if data.undo ~= nil or data.confirm ~= nil or data.override ~= nil or data.dq ~= nil or data.no_show ~= nil then
            fail("only organisers undo, confirm or override results, and record disqualifications and no-shows",
                PERMISSION_DENIED)
        end
        local e = linked_entrant(t, user_id)
        if not e then
            fail(organiser and M.NOT_LINKED or M.NOT_ORGANISER, PERMISSION_DENIED)
        end
        local set = core.find_set(t, data.set)
        if set and set.a ~= e.id and set.b ~= e.id then
            fail("only the set's players can claim its result", PERMISSION_DENIED)
        end
        return must(core.claim(t, data.set, e.id, { winner = data.winner, scores = data.scores }, now()))
    end)
    return view(t, user_id, { result = result })
end

-- dq {id, entrant} -> the view.
function M.dq(context, data, s, user_id)
    local t = M.update(data.id, function(t)
        need_organiser(t, user_id)
        must(core.dq(t, data.entrant))
        core.refresh(t)
    end)
    return view(t, user_id)
end

-- redraw {id} -> the view, with redrawn: before the start, the bracket is
-- placed again; once running, with the redraw option, the drawn rounds not
-- played yet are drawn again.
function M.redraw(context, data, s, user_id)
    local t, redrawn = M.update(data.id, function(t)
        need_organiser(t, user_id)
        return must(core.redraw(t))
    end)
    return view(t, user_id, { redrawn = redrawn })
end

-- The name of an account: its display name, else its username ("" when
-- it has neither or cannot be read).
local function account_name(user_id)
    local ok, users = pcall(nk.users_get_id, { user_id })
    if ok and type(users) == "table" and type(users[1]) == "table" then
        local u = users[1]
        if type(u.display_name) == "string" and u.display_name ~= "" then
            return u.display_name
        end
        if type(u.username) == "string" then
            return u.username
        end
    end
    return ""
end

local JOIN_KEYS = { id = true, name = true, tag = true, team = true }

local function check_keys(data, allowed)
    for k in pairs(data) do
        if type(k) ~= "string" or not allowed[k] then
            fail("unknown field " .. tostring(k))
        end
    end
end

-- check_join raises why nobody can sign up to t now, if anything.
local function check_join(t)
    if t.state ~= "open" then
        fail("The tournament has started", FAILED_PRECONDITION)
    end
    if (t.options.signup or "closed") == "closed" then
        fail("Sign-up is closed: ask an organiser", FAILED_PRECONDITION)
    end
end

-- join {id, name, tag, team} -> {result = "joined", you} | {result =
-- "requested"} | {result = "already", you}. A player signs up: in open
-- mode they join at once (and are checked in while check-in is open); in
-- request mode, or when an entrant has their name, an organiser decides
-- (update requests). name defaults to the account's display name, then
-- its username.
function M.join(context, data, s, user_id)
    check_keys(data, JOIN_KEYS)
    if user_id == "" then
        fail("the http_key has no account to sign up: organisers add entrants with ikemen_tournament_update")
    end
    local tag = must(core.text_field(data.tag, "tag", core.TAG_CHARS))
    local team = must(core.text_field(data.team, "team", core.TEAM_CHARS))
    -- The refusals that need no write (and an entrant already linked).
    local first = read(data.id)
    check_join(first)
    local linked = linked_entrant(first, user_id)
    if linked then
        return { result = "already", you = linked.id }
    end
    local raw = data.name
    if raw == nil or raw == "" then
        raw = account_name(user_id)
        if raw == "" then
            fail("name is missing, and the account has no name to use")
        end
    end
    local name = must(core.text_field(raw, "name", core.NAME_CHARS, true))
    local _, result = M.update(data.id, function(t)
        check_join(t)
        local e = linked_entrant(t, user_id)
        if e then
            return { result = "already", you = e.id }
        end
        if #t.entrants >= t.max_entrants then
            fail("The tournament is full", RESOURCE_EXHAUSTED)
        end
        local taken = core.name_taken(t, name)
        local req, at = own_request(t, user_id)
        if t.options.signup == "open" and not taken then
            e = must(core.add_entrant(t, { name = name, user_id = user_id }))
            e.self = true
            make_own(t, e, tag, team)
            if req then
                table.remove(t.requests, at)
            end
            core.refresh(t)
            return { result = "joined", you = e.id }
        end
        local holder
        if taken then
            for _, x in ipairs(t.entrants) do
                if string.lower(x.name) == string.lower(name) then
                    holder = x.id
                end
            end
        end
        if not req then
            if #t.requests >= s.requests then
                fail("The sign-up list is full: ask an organiser", RESOURCE_EXHAUSTED)
            end
            req = { user_id = user_id }
            t.requests[#t.requests + 1] = req
        end
        req.name, req.tag, req.team, req.at, req.entrant = name, tag, team, now(), holder
        return { result = "requested" }
    end)
    if result.result == "joined" or result.result == "requested" then
        nk.logger_info(string.format("ikemen tournament: %s: %s %s", tostring(data.id), user_id, result.result))
    end
    return result
end

-- leave {id} -> {result = "left"} | {result = "withdrawn"}: a player
-- leaves their own sign-up (an entrant they made themselves) or withdraws
-- their request, while the tournament is open. An entrant an organiser
-- entered stays: the organiser removes it.
function M.leave(context, data, s, user_id)
    check_keys(data, { id = true })
    if user_id == "" then
        fail("the http_key has no account: organisers remove entrants with ikemen_tournament_update")
    end
    local _, result = M.update(data.id, function(t)
        if t.state ~= "open" then
            fail("The tournament has started: ask an organiser", FAILED_PRECONDITION)
        end
        local e = linked_entrant(t, user_id)
        if e then
            if not e.self then
                fail("An organiser entered you: ask an organiser", PERMISSION_DENIED)
            end
            must(core.remove_entrant(t, e.id))
            core.refresh(t)
            return { result = "left" }
        end
        local _, at = own_request(t, user_id)
        if at then
            table.remove(t.requests, at)
            return { result = "withdrawn" }
        end
        fail("You are not in this tournament", NOT_FOUND)
    end)
    return result
end

M.HIDDEN_DRAW = "The organiser keeps the draw hidden"

-- export {id, format} -> {json} (format "json", the default: the export
-- table) or {entrants, sets, standings} (format "csv": three CSV texts).
-- No user IDs. While a running event hides its draw, only organisers.
function M.export(context, data, s, user_id)
    local t = read(data.id)
    if t.state == "running" and core.hides(t) and not is_organiser(t, user_id) then
        fail(M.HIDDEN_DRAW, PERMISSION_DENIED)
    end
    local format = data.format or "json"
    if format == "csv" then
        return core.export_csv(t)
    elseif format == "json" then
        return { json = core.export(t) }
    end
    fail("format must be json or csv")
end

-- delete {id} -> {deleted}. The creator (or the http_key) only. The venue
-- and its placement snapshot go too. Then, best effort (each over the
-- version read, a failure logged), the id leaves its host's owners object
-- (open and running: a deleted running event frees the host's running
-- slot at once), the server's, and its series' events. Readers never need
-- it: prune, claim_running and series_get skip an id whose index row is
-- gone.
function M.delete(context, data, s, user_id)
    local t = read(data.id)
    if user_id ~= "" and user_id ~= t.creator then
        fail("Only the tournament's creator can delete it", PERMISSION_DENIED)
    end
    nk.storage_delete({ { collection = M.COLLECTION, key = t.id }, { collection = M.INDEX, key = t.id },
        { collection = M.VENUE, key = t.id }, { collection = M.PLACES, key = t.id } })
    if type(t.creator) == "string" and t.creator ~= "" then
        forget_owned(t.creator, t.id)
    end
    forget_owned(M.SERVER_KEY, t.id)
    if t.series ~= nil then
        forget_series_event(t.series, t.id)
    end
    -- Its online calls no longer count against the server's cap.
    limits.cache_put(online_key(t.id), "0", ONLINE_TTL)
    nk.logger_info(string.format("ikemen tournament: %s deleted by %s", t.id, user_id ~= "" and user_id or "the server"))
    return { deleted = t.id }
end

-- ---------------------------------------------------------------------------
-- Series RPCs

-- series_owners: a copy of the series owners object of key ({ids, seq},
-- and any field a later version adds, which every write keeps) and its
-- version, or {ids = {}}, "*".
local function series_owners(key)
    local records = nk.storage_read({ { collection = M.OWNERS, key = key } })
    if #records == 0 or type(records[1].value) ~= "table" then
        return { ids = {} }, "*"
    end
    local rec = {}
    for k, x in pairs(records[1].value) do
        rec[k] = x
    end
    rec.ids = id_list(rec.ids)
    return rec, records[1].version
end

-- prune_series: the ids of ids whose series record still exists (in one
-- read).
local function prune_series(ids)
    if #ids == 0 then
        return {}
    end
    local reads = {}
    for _, id in ipairs(ids) do
        reads[#reads + 1] = { collection = M.SERIES, key = id }
    end
    local found = {}
    for _, o in ipairs(nk.storage_read(reads)) do
        if type(o.value) == "table" then
            found[o.key] = true
        end
    end
    local out = {}
    for _, id in ipairs(ids) do
        if found[id] then
            out[#out + 1] = id
        end
    end
    return out
end

-- forget_series_owned takes series sid off the series owners object key,
-- seq one more, over the version read: best effort, as forget_owned.
local function forget_series_owned(key, sid)
    for _ = 1, RETRIES do
        local rec, version = series_owners(key)
        if version == "*" then
            return
        end
        local kept, found = drop_id(rec.ids, sid)
        if not found then
            return
        end
        rec.ids = kept
        rec.seq = (tonumber(rec.seq) or 0) + 1
        if pcall(nk.storage_write, { { collection = M.OWNERS, key = key, value = rec, version = version,
            permission_read = 0, permission_write = 0 } }) then
            return
        end
    end
    nk.logger_warn(string.format("ikemen tournament: series %s: could not take it off the owners of %s", tostring(sid),
        tostring(key)))
end

local SERIES_SAVE_KEYS = { id = true, name = true, admins = true, points_table = true, count_best = true, remove = true }
-- The most tournaments one series_save takes off its series.
local SERIES_REMOVE = 8

-- set_series_fields changes series record rec by data's name, admins,
-- points_table and count_best (those it has; a new series needs a name),
-- and reports whether it changed anything. Admins change only by the
-- creator or the http_key.
local function set_series_fields(rec, data, user_id, creating)
    local changed = false
    if creating or data.name ~= nil then
        rec.name = must(core.text_field(data.name, "name", core.NAME_CHARS, true))
        changed = true
    end
    if data.admins ~= nil then
        if user_id ~= "" and user_id ~= rec.creator then
            fail("Only the creator of the series can change its admins", PERMISSION_DENIED)
        end
        rec.admins = clean_admins(data.admins, rec.creator, "a series")
        changed = true
    end
    if data.points_table ~= nil then
        rec.points_table = must(core.clean_points(data.points_table))
        changed = true
    end
    if data.count_best ~= nil then
        local n = type(data.count_best) == "number" and core.whole(data.count_best, "count_best", 0, core.SERIES_EVENTS)
        if not n then
            fail(string.format("count_best must be a whole number from 0 to %d (0: every event counts)", core.SERIES_EVENTS))
        end
        rec.count_best = n
        changed = true
    end
    return changed
end

-- take_off_series takes tournament tid off series sid (series_save's
-- remove), in one write of both (update_both): the series' events lose
-- it, and the tournament its link when it names sid. A tournament that is
-- gone only leaves the events.
local function take_off_series(sid, tid)
    local ok, err = pcall(M.update_both, tid, function(t, _, ctl)
        local rec, version = read_series(sid)
        if rec then
            local kept, found = drop_id(rec.events, t.id)
            if found then
                rec.events = kept
                ctl.writes[#ctl.writes + 1] = series_object(rec, version)
            end
        end
        if t.series == sid then
            t.series = nil
            return nil, true
        end
        return nil, false
    end)
    if not ok then
        if type(err) == "table" and err[2] == NOT_FOUND then
            forget_series_event(sid, tid)
            return
        end
        error(err, 0)
    end
end

-- series_get {id, since} -> {id, name, organiser, can_delete, admins
-- (organisers only), created, updated, points_table, count_best, events,
-- standings, features, now, since}, or {unchanged, since} while since is
-- the same. events are the linked tournaments in the series' order, from
-- their index rows ({id, name, state, starts_at, starts_in, started,
-- finished, entrants, winner}: winner is the name of the one player placed
-- first, once finished), without those whose row is gone (a deleted
-- tournament). standings come from the placement snapshots of the
-- finished ones (core.series_standings, worked out on every read): the
-- caller's own row has you, and no row carries a user id. since is the
-- series record's version and a hash of the shown events' index row
-- versions, so any write of an event (a finish, an undo, a rename) or of
-- the series moves it. The record is read first, then the index rows and
-- snapshots of its events in one read (at most 128 objects).
function M.series_get(context, data, s, user_id)
    local sid = valid_id(data.id, "id")
    local rec, version = read_series(sid)
    if rec == nil then
        fail(M.NO_SERIES, NOT_FOUND)
    end
    local reads = {}
    for _, tid in ipairs(rec.events) do
        reads[#reads + 1] = { collection = M.INDEX, key = tid }
        reads[#reads + 1] = { collection = M.PLACES, key = tid }
    end
    local index, places, versions = {}, {}, {}
    if #reads > 0 then
        for _, o in ipairs(nk.storage_read(reads)) do
            if type(o.value) == "table" then
                if o.collection == M.INDEX then
                    index[o.key] = o.value
                    versions[o.key] = o.version
                else
                    places[o.key] = o.value
                end
            end
        end
    end
    -- The versions of the events' index rows, in order (each tournament
    -- write rewrites its row, and a snapshot is written only with one).
    local parts = {}
    for _, tid in ipairs(rec.events) do
        if index[tid] then
            parts[#parts + 1] = tid .. "=" .. tostring(versions[tid])
        end
    end
    -- (Nakama's sha256_hash refuses an empty string, and a series with no
    -- events has no parts, so the input always starts with a prefix.)
    local since = tostring(version) .. "/" .. string.sub(nk.sha256_hash("events:" .. table.concat(parts, ",")), 1, 16)
    if data.since ~= nil and data.since == since then
        return { unchanged = true, since = since }
    end
    local n = now()
    local events = {}
    for _, tid in ipairs(rec.events) do
        local row = index[tid]
        if row then
            local starts_at = tonumber(row.starts_at)
            local winner
            local snap = places[tid]
            if row.state == "finished" and snap and type(snap.rows) == "table" then
                local firsts = {}
                for _, r in ipairs(snap.rows) do
                    if type(r) == "table" and tonumber(r.p) == 1 then
                        firsts[#firsts + 1] = r
                    end
                end
                if #firsts == 1 and type(firsts[1].n) == "string" then
                    winner = firsts[1].n
                end
            end
            events[#events + 1] = {
                id = tid, name = row.name, state = row.state, starts_at = starts_at,
                starts_in = starts_at and starts_at - n or nil, started = row.started, finished = row.finished,
                entrants = row.entrants, winner = winner,
            }
        end
    end
    local organiser = is_series_organiser(rec, user_id)
    return {
        id = rec.id, name = rec.name, organiser = organiser, can_delete = user_id == "" or user_id == rec.creator,
        admins = organiser and rec.admins or nil, created = rec.created, updated = rec.updated,
        points_table = rec.points_table, count_best = rec.count_best, events = events,
        standings = core.series_standings(rec, places, index, user_id), features = features(), now = n, since = since,
    }
end

-- series_save {id, name, admins, points_table, count_best, remove} -> the
-- series (as series_get). Without id it creates a series: the caller must
-- be allowed to create tournaments (may_create), name is needed, and
-- points_table defaults to core.SERIES_POINTS and count_best to 0 (every
-- event counts). The caps (IKEMEN_TOURNAMENT_SERIES_PER_ORGANISER, which
-- the http_key has not, and IKEMEN_TOURNAMENT_SERIES_MAX) count the series
-- that still exist in the owners objects series:<user id> and
-- series:server, which the create writes over the versions read, with the
-- record, in one write. With id, a series organiser changes the fields
-- given (admins: the creator or the http_key only), and remove (at most 8
-- tournament ids) takes tournaments off it, each in a write of its own
-- with the series (take_off_series): the record's change is made first,
-- then each removal, so a refusal part way keeps what was done. The
-- events themselves join only through a tournament's create or update
-- (series). Unknown fields are refused.
function M.series_save(context, data, s, user_id)
    check_keys(data, SERIES_SAVE_KEYS)
    local remove = {}
    if data.remove ~= nil then
        if type(data.remove) ~= "table" or #data.remove > SERIES_REMOVE then
            fail(string.format("remove must be a list of at most %d tournament ids", SERIES_REMOVE))
        end
        for _, tid in ipairs(data.remove) do
            remove[#remove + 1] = valid_id(tid, "a tournament to remove")
        end
    end
    if data.id == nil then
        if not M.may_create(context, user_id) then
            fail(M.SERIES_CREATE_DENIED, PERMISSION_DENIED)
        end
        if #remove > 0 then
            fail("remove needs the series id")
        end
        local rec = { v = 1, id = nk.uuid_v4(), creator = user_id, admins = {}, created = now(), events = {},
            count_best = 0, seq = 0 }
        set_series_fields(rec, data, user_id, true)
        if rec.points_table == nil then
            rec.points_table = core.clean_points(core.SERIES_POINTS)
        end
        local record = series_object(rec, "*")
        for _ = 1, RETRIES do
            local writes = { record }
            if user_id ~= "" then
                local key = M.SERIES_OWNER_PREFIX .. user_id
                local own, own_version = series_owners(key)
                local ids = prune_series(own.ids)
                if s.series_per_organiser > 0 and #ids >= s.series_per_organiser then
                    fail(string.format(M.SERIES_PER_ORGANISER_DENIED, #ids), RESOURCE_EXHAUSTED)
                end
                ids[#ids + 1] = rec.id
                own.ids = ids
                own.seq = (tonumber(own.seq) or 0) + 1
                writes[#writes + 1] = { collection = M.OWNERS, key = key, value = own, version = own_version,
                    permission_read = 0, permission_write = 0 }
            end
            local all, all_version = series_owners(M.SERIES_SERVER_KEY)
            local ids = prune_series(all.ids)
            if s.series_max > 0 and #ids >= s.series_max then
                fail(string.format(M.SERIES_MAX_DENIED, #ids), RESOURCE_EXHAUSTED)
            end
            ids[#ids + 1] = rec.id
            all.ids = ids
            all.seq = (tonumber(all.seq) or 0) + 1
            writes[#writes + 1] = { collection = M.OWNERS, key = M.SERIES_SERVER_KEY, value = all, version = all_version,
                permission_read = 0, permission_write = 0 }
            if pcall(nk.storage_write, writes) then
                nk.logger_info(string.format("ikemen tournament: series %s (%s) created by %s", rec.id, rec.name,
                    user_id ~= "" and user_id or "the server"))
                return M.series_get(context, { id = rec.id }, s, user_id)
            end
        end
        fail("Too many series are being created at once; try again", ABORTED)
    end
    local sid = valid_id(data.id, "id")
    local done = false
    for _ = 1, RETRIES do
        local rec, version = read_series(sid)
        if rec == nil then
            fail(M.NO_SERIES, NOT_FOUND)
        end
        if not is_series_organiser(rec, user_id) then
            fail(M.NOT_SERIES_ORGANISER, PERMISSION_DENIED)
        end
        if not set_series_fields(rec, data, user_id, false) or pcall(nk.storage_write, { series_object(rec, version) }) then
            done = true
            break
        end
    end
    if not done then
        fail("The series kept changing; try again", ABORTED)
    end
    for _, tid in ipairs(remove) do
        take_off_series(sid, tid)
    end
    return M.series_get(context, { id = sid }, s, user_id)
end

-- series_delete {id} -> {deleted}. The creator (or the http_key) only. The
-- record goes (over the version read); then, best effort, the id leaves
-- the owners objects, and its tournaments (at most core.SERIES_EVENTS)
-- lose their link, each in a write of its own. A tournament that still
-- names a series that is gone is harmless: its view has no series_name,
-- and update {series = ""} clears it.
function M.series_delete(context, data, s, user_id)
    check_keys(data, { id = true })
    local sid = valid_id(data.id, "id")
    for _ = 1, RETRIES do
        local rec, version = read_series(sid)
        if rec == nil then
            fail(M.NO_SERIES, NOT_FOUND)
        end
        if user_id ~= "" and user_id ~= rec.creator then
            fail("Only the creator of the series can delete it", PERMISSION_DENIED)
        end
        if pcall(nk.storage_delete, { { collection = M.SERIES, key = sid, version = version } }) then
            if rec.creator ~= "" then
                forget_series_owned(M.SERIES_OWNER_PREFIX .. rec.creator, sid)
            end
            forget_series_owned(M.SERIES_SERVER_KEY, sid)
            for i, tid in ipairs(rec.events) do
                if i > core.SERIES_EVENTS then
                    break
                end
                local ok, err = pcall(M.update_both, tid, function(t)
                    if t.series ~= sid then
                        return nil, false
                    end
                    t.series = nil
                    return nil, true
                end)
                if not ok and not (type(err) == "table" and err[2] == NOT_FOUND) then
                    nk.logger_warn(string.format("ikemen tournament: series %s: could not unlink %s: %s", sid, tid,
                        tostring(type(err) == "table" and err[1] or err)))
                end
            end
            nk.logger_info(string.format("ikemen tournament: series %s deleted by %s", sid,
                user_id ~= "" and user_id or "the server"))
            return { deleted = sid }
        end
    end
    fail("The series kept changing; try again", ABORTED)
end

-- series_list {mine, limit, cursor} -> {series, cursor, features, now}:
-- the server's series, a page at a time (limit 1 to 100, 20 by default;
-- cursor: the previous answer's, "" after the last), each {id, name,
-- events (how many), organiser, updated}; mine keeps those the caller
-- organises.
function M.series_list(context, data, s, user_id)
    local limit = core.whole(data.limit, "limit", 1, 100)
    if data.limit ~= nil and limit == nil then
        fail("limit must be a whole number from 1 to 100")
    end
    limit = limit or 20
    local cursor = data.cursor or ""
    if type(cursor) ~= "string" or #cursor > 1024 then
        fail("cursor must be the cursor of the previous page")
    end
    local mine = data.mine == true
    local out = {}
    for _ = 1, LIST_PAGES do
        local objects_, next_cursor = nk.storage_list(M.SYSTEM_USER, M.SERIES, limit - #out, cursor)
        for _, o in ipairs(objects_ or {}) do
            local v = o.value
            if (o.user_id == nil or o.user_id == "" or o.user_id == M.SYSTEM_USER) and type(v) == "table" then
                local organiser = is_series_organiser({ creator = type(v.creator) == "string" and v.creator or "",
                    admins = id_list(v.admins) }, user_id)
                if not mine or organiser then
                    out[#out + 1] = {
                        id = v.id, name = v.name, events = #id_list(v.events), organiser = organiser, updated = v.updated,
                    }
                end
            end
        end
        cursor = next_cursor or ""
        if cursor == "" or #out >= limit then
            break
        end
    end
    return { series = out, cursor = cursor, features = features(), now = now() }
end

-- ---------------------------------------------------------------------------
-- The venue: setups, calls and the floor

-- Notifications: only nudges ("poll now": a client cannot list the ones
-- it missed, so the floor is the truth), sent once a change is written,
-- with ids and small fields and never a user id. 4115-4118 are online
-- sets' (phase 3); 4119 is kept for the bracket sites' sync.
M.NOTIFY = {
    call = { code = 4110, subject = "ikemen_tournament_call" },
    called = { code = 4111, subject = "ikemen_tournament_called" },
    ended = { code = 4112, subject = "ikemen_tournament_ended" },
    disputed = { code = 4113, subject = "ikemen_tournament_disputed" },
    setup = { code = 4114, subject = "ikemen_tournament_setup" },
    session = { code = 4115, subject = "ikemen_tournament_session" },
    claimed = { code = 4116, subject = "ikemen_tournament_claimed" },
    result = { code = 4117, subject = "ikemen_tournament_result" },
    late = { code = 4118, subject = "ikemen_tournament_late" },
    site = { code = 4119, subject = "ikemen_tournament_site" },
}

local function notify(user_id, what, content)
    if type(user_id) ~= "string" or user_id == "" then
        return
    end
    local n = M.NOTIFY[what]
    local ok, err = pcall(nk.notification_send, user_id, n.subject, content, n.code, nil, false)
    if not ok then
        nk.logger_error(string.format("ikemen tournament: cannot send %s to %s: %s", n.subject, user_id, tostring(err)))
    end
end

-- The organisers to tell: the creator and the admins (at most 17).
local function organisers(t)
    local out = {}
    if t.creator ~= nil and t.creator ~= "" then
        out[#out + 1] = t.creator
    end
    for _, a in ipairs(t.admins) do
        if #out < core.MAX_ADMINS + 1 then
            out[#out + 1] = a
        end
    end
    return out
end

send_notifications = function(t, v, events)
    local _, entrants = core.index(t)
    -- The user an entrant is linked to, or nil.
    local function user(id)
        local e = id and entrants[id]
        return e and e.user_id ~= "" and e.user_id or nil
    end
    for _, e in ipairs(events) do
        if e.kind == "call" then
            if not e.online then
                notify(e.user_id, "call", { id = t.id, set = e.set, gen = e.gen })
            end
            for _, pair in ipairs({ { e.a, e.b }, { e.b, e.a } }) do
                local p = pair[1] and entrants[pair[1]]
                local o = pair[2] and entrants[pair[2]]
                if p and p.user_id ~= "" then
                    if e.online then
                        notify(p.user_id, "called", { id = t.id, set = e.set, gen = e.gen, online = true,
                            opponent = o and o.name or nil })
                    else
                        notify(p.user_id, "called", { id = t.id, set = e.set, setup = { number = e.number, name = e.name },
                            opponent = o and o.name or nil })
                    end
                end
            end
        elseif e.kind == "ended" then
            notify(e.user_id, "ended", { id = t.id, set = e.set, gen = e.gen, reason = e.reason })
        elseif e.kind == "result" and e.online then
            for _, id in ipairs({ e.a or false, e.b or false }) do
                notify(user(id), "result", { id = t.id, set = e.set, result = "recorded", by = e.by })
            end
        elseif e.kind == "disputed" then
            for _, u in ipairs(organisers(t)) do
                notify(u, "disputed", { id = t.id, set = e.set })
            end
            if e.online then
                for _, id in ipairs({ e.a or false, e.b or false }) do
                    notify(user(id), "result", { id = t.id, set = e.set, result = "disputed" })
                end
            end
        elseif e.kind == "conflict" then
            for _, u in ipairs(organisers(t)) do
                notify(u, "disputed", { id = t.id, set = e.set, conflict = true })
            end
        elseif e.kind == "session" then
            for _, id in ipairs({ e.a or false, e.b or false }) do
                notify(user(id), "session", { id = t.id, set = e.set, gen = e.gen })
            end
        elseif e.kind == "claimed" then
            notify(user(e.entrant), "claimed", { id = t.id, set = e.set, gen = e.gen, confirm_in = e.confirm_in })
        elseif e.kind == "late" then
            notify(user(e.entrant), "late", { id = t.id, set = e.set, gen = e.gen, auto = e.auto == true })
        elseif e.kind == "setup" then
            for _, u in ipairs(organisers(t)) do
                notify(u, "setup", { id = t.id, setup = e.setup, check = e.check })
            end
        end
    end
end

-- The floor's answer for as ("setup", "player", "board" or "organiser"):
-- {id, since, name, state, phase, as} and the view.
local function floor_view(t, v, as, user_id, since, extra)
    local n = now()
    local out = { id = t.id, since = since, name = t.name, state = t.state, phase = t.phase, as = as }
    local body
    if as == "setup" then
        body = venue.setup_view(t, v, venue.setup_of(v, user_id), n)
    elseif as == "organiser" then
        body = venue.organiser_view(t, v, n, v and online_map(t.id, v) or {},
            { present = v and present_map(t.id, v) or {}, session_alive = session_alive })
    elseif as == "player" then
        local e = linked_entrant(t, user_id)
        body = venue.player_view(t, v, e and e.id or nil, own_request(t, user_id) ~= nil, n)
    else
        body = venue.board_view(t, v, n)
    end
    for k, x in pairs(body) do
        out[k] = x
    end
    for k, x in pairs(extra or {}) do
        out[k] = x
    end
    return out
end

-- The venue of an update_both, made when there is none yet: v, and v_new
-- (the venue to return as fn's v_new, or nil).
local function venue_of(t, v)
    if v then
        return v, nil
    end
    local made = venue.new(t.id)
    return made, made
end

local function setup_label(setup)
    return setup.name ~= "" and setup.name or setup.id
end

local SETUP_KEYS = { id = true, action = true, setup = true, name = true, number = true, stream = true, paused = true,
    user_id = true }

-- setup {id, action, setup, name, number, stream, paused, user_id}: a
-- setup joins (any signed-in account; pending until an organiser approves
-- it, unless the venue's setup_mode is open) or leaves; organisers approve,
-- edit, remove and add setups (add: a ready setup for user_id, for LAN
-- scripts; the http_key too). join answers the setup's floor, leave
-- {left}, the organisers' actions the organiser's floor.
function M.setup(context, data, s, user_id)
    check_keys(data, SETUP_KEYS)
    local action = data.action
    if action == "join" then
        if user_id == "" then
            fail("the http_key has no account to be a setup: organisers use add")
        end
        local raw = data.name
        if raw == nil then
            raw = account_name(user_id)
            -- An account name too long for a setup is left out.
            if core.text_field(raw, "name", venue.NAME_CHARS) == nil then
                raw = ""
            end
        end
        -- The organisers hear of an account's joins once an hour (one
        -- account joining and leaving again and again is no flood).
        local told_key = "ikemen_tsetupjoin:" .. tostring(data.id) .. ":" .. user_id
        local tell = limits.cache_get(told_key) == nil
        local t, created, v = M.update_both(data.id, function(t, v, ctl)
            if t.state == "finished" then
                fail("The tournament is over", FAILED_PRECONDITION)
            end
            local v_new
            v, v_new = venue_of(t, v)
            if venue.setup_of(v, user_id) then
                return false, false, false, v_new
            end
            local setup = must(venue.add_setup(v, user_id, raw, s.setups, v.settings.setup_mode == "open", now(),
                s.pending_setups))
            if tell then
                ctl.events[#ctl.events + 1] = { kind = "setup", setup = setup.id, check = venue.check_code(t.id, user_id) }
            end
            return true, false, true, v_new
        end)
        local setup = venue.setup_of(v, user_id)
        if created and tell then
            limits.cache_put(told_key, now(), 3600)
        end
        seen(t.id, setup.id, s.seen_seconds)
        if created then
            nk.logger_info(string.format("ikemen tournament: %s: setup %s joined (%s, %s)", t.id, setup.id, user_id,
                setup.state))
        end
        return floor_view(t, v, "setup", user_id, nil, { joined = created or nil })
    elseif action == "leave" then
        local t = M.update_both(data.id, function(t, v)
            local setup = v and venue.setup_of(v, user_id)
            if not setup then
                fail("This account is not a setup of this tournament", NOT_FOUND)
            end
            must(venue.remove(v, setup.id))
            return nil, false, true
        end)
        nk.logger_info(string.format("ikemen tournament: %s: %s left as a setup", t.id, user_id))
        return { left = true }
    end
    local t, _, v = M.update_both(data.id, function(t, v)
        need_organiser(t, user_id)
        if action == "add" then
            local uid = valid_id(data.user_id, "user_id")
            local v_new
            v, v_new = venue_of(t, v)
            -- Pending for a moment only: approved in this write, or nothing
            -- is written.
            local setup = must(venue.add_setup(v, uid, data.name or "", s.setups, false, now(), math.huge))
            if setup.state == "pending" then
                must(venue.approve(v, setup.id, data.number, data.name, s.setups))
            end
            return nil, false, true, v_new
        end
        if type(data.setup) ~= "string" then
            fail("setup must be a setup id")
        end
        if not v or not venue.find_setup(v, data.setup) then
            fail("No such setup", NOT_FOUND)
        end
        if action == "approve" then
            must(venue.approve(v, data.setup, data.number, data.name, s.setups))
        elseif action == "edit" then
            local fields = {}
            for _, k in ipairs({ "number", "name", "stream", "paused" }) do
                if data[k] ~= nil then
                    fields[k] = data[k]
                end
            end
            must(venue.edit(v, data.setup, fields))
        elseif action == "remove" then
            must(venue.remove(v, data.setup))
        else
            fail("action must be join, leave, approve, edit, remove or add")
        end
        return nil, false, true
    end)
    return floor_view(t, v, "organiser", user_id)
end

local CALL_KEYS = { id = true, action = true, set = true, setup = true, on = true, absent = true, settings = true, hold = true,
    online = true, conflict = true }
local VENUE_SETTINGS = {
    auto_call = true, noshow_seconds = true, setup_mode = true, stream_takes = true, online_calls = true, host = true,
}

clean_venue_settings = function(v, input)
    if type(input) ~= "table" then
        fail("settings must be an object")
    end
    for k in pairs(input) do
        if type(k) ~= "string" or not VENUE_SETTINGS[k] then
            fail("unknown setting " .. tostring(k))
        end
    end
    if input.auto_call ~= nil and type(input.auto_call) ~= "boolean" then
        fail("auto_call must be true or false")
    end
    if input.noshow_seconds ~= nil then
        local n = core.whole(input.noshow_seconds, "noshow_seconds", 0, 3600)
        if n == nil or (n > 0 and n < 60) then
            fail("noshow_seconds must be 0 (no timer) or from 60 to 3600")
        end
        v.settings.noshow_seconds = n
    end
    if input.setup_mode ~= nil and input.setup_mode ~= "approve" and input.setup_mode ~= "open" then
        fail("setup_mode must be approve or open")
    end
    if input.stream_takes ~= nil and input.stream_takes ~= "any" and input.stream_takes ~= "marked" then
        fail("stream_takes must be any or marked")
    end
    if input.online_calls ~= nil and (type(input.online_calls) ~= "string" or not venue.ONLINE_MODES[input.online_calls]) then
        fail("online_calls must be off, all or overflow")
    end
    if input.host ~= nil and input.host ~= "a" and input.host ~= "b" then
        fail("host must be a or b")
    end
    for _, k in ipairs({ "auto_call", "setup_mode", "stream_takes", "online_calls", "host" }) do
        if input[k] ~= nil then
            v.settings[k] = input[k]
        end
    end
end

local function need_set(t, id)
    if type(id) ~= "string" or id == "" or #id > 32 then
        fail("set must be a set id")
    end
    local set = core.find_set(t, id)
    if not set then
        fail("No such set", NOT_FOUND)
    end
    return set
end

-- call {id, action, set, setup, on, absent, settings, hold, online,
-- conflict}: the organisers' calls: call (a set to a setup, or online =
-- true: to its players' own games), uncall (hold: true by default), hold,
-- mark (for the stream setup), restart_timer, no_show (absent: "a" or
-- "b"), reset_session (an online call back to called), dismiss (conflict:
-- the set whose conflict rows go), settings and run (call the next sets
-- now, even with auto_call off). Answers the organiser's floor.
function M.call(context, data, s, user_id)
    check_keys(data, CALL_KEYS)
    local action = data.action
    local t, _, v = M.update_both(data.id, function(t, v, ctl)
        need_organiser(t, user_id)
        local v_new
        v, v_new = venue_of(t, v)
        local on = data.on ~= false
        if data.on ~= nil and type(data.on) ~= "boolean" then
            fail("on must be true or false")
        end
        if data.online ~= nil and type(data.online) ~= "boolean" then
            fail("online must be true or false")
        end
        if action == "call" and data.online == true then
            need_set(t, data.set)
            if data.setup ~= nil then
                fail("an online call has no setup")
            end
            local made, events, kind = venue.manual_online_call(t, v, data.set, now(), { cap = s.online_calls,
                elsewhere = function()
                    return online_elsewhere(data.id)
                end })
            must(made, events, kind)
            for _, e in ipairs(events) do
                ctl.events[#ctl.events + 1] = e
            end
        elseif action == "call" then
            need_set(t, data.set)
            if type(data.setup) ~= "string" then
                fail("setup must be a setup id")
            end
            local made, events, kind = venue.manual_call(t, v, data.set, data.setup, now())
            must(made, events, kind)
            for _, e in ipairs(events) do
                ctl.events[#ctl.events + 1] = e
            end
        elseif action == "uncall" then
            if data.hold ~= nil and type(data.hold) ~= "boolean" then
                fail("hold must be true or false")
            end
            for _, e in ipairs(must(venue.uncall(t, v, data.set, now(), data.hold))) do
                ctl.events[#ctl.events + 1] = e
            end
        elseif action == "hold" then
            local set = need_set(t, data.set)
            if on then
                if set.status ~= "ready" or set.gen == nil then
                    fail(string.format("set %s is not ready", set.id), FAILED_PRECONDITION)
                end
                v.holds[set.id] = set.gen
            else
                v.holds[set.id] = nil
            end
        elseif action == "mark" then
            local set = need_set(t, data.set)
            if on then
                if set.status == "done" or set.status == "dead" then
                    fail(string.format("set %s is over", set.id), FAILED_PRECONDITION)
                end
                v.marks[set.id] = true
            else
                v.marks[set.id] = nil
            end
        elseif action == "restart_timer" then
            local c = venue.call_for_set(v, data.set)
            if not c then
                fail(string.format("set %s is not called", tostring(data.set)), FAILED_PRECONDITION)
            end
            c.at = now()
        elseif action == "no_show" then
            local set = need_set(t, data.set)
            if data.absent ~= "a" and data.absent ~= "b" then
                fail("absent must be a or b")
            end
            must(core.report(t, set.id, { winner = data.absent == "a" and "b" or "a", no_show = true },
                user_id ~= "" and "organiser" or "server"))
            return nil, true, true, v_new
        elseif action == "reset_session" then
            local c = venue.call_for_set(v, data.set)
            if not c or not c.online then
                fail(string.format("set %s has no online call", tostring(data.set)), FAILED_PRECONDITION)
            end
            -- A fresh start: the failed attempts are forgotten too.
            venue.back_to_called(c, now(), false)
            c.attempts = 0
            nk.logger_info(string.format("ikemen tournament: %s: set %s: session reset by %s", t.id, tostring(c.set),
                user_id ~= "" and user_id or "the server"))
        elseif action == "dismiss" then
            if type(data.conflict) ~= "string" or data.conflict == "" or #data.conflict > 32 then
                fail("conflict must be a set id")
            end
            must(venue.dismiss_conflict(v, data.conflict))
        elseif action == "settings" then
            clean_venue_settings(v, data.settings)
        elseif action == "run" then
            if t.state ~= "running" then
                fail("The tournament is not running", FAILED_PRECONDITION)
            end
            ctl.force = true
        else
            fail("action must be call, uncall, hold, mark, restart_timer, no_show, reset_session, dismiss, settings or run")
        end
        return nil, false, true, v_new
    end)
    return floor_view(t, v, "organiser", user_id)
end

local READY_KEYS = {
    id = true, set = true, gen = true, a_here = true, b_here = true, playing = true, here = true, test_ai = true,
    failed = true, session = true, score = true,
}
local SETUP_READY_KEYS = { a_here = true, b_here = true, playing = true }
local PLAYER_READY_KEYS = { here = true, test_ai = true, failed = true, session = true }
-- Why an online set's session did not come up (the games' words).
local FAILED = { p2p = true, p2p_old = true, session_failed = true, cancel = true }

-- The caller's ready setup, or a refusal.
local function need_ready_setup(v, user_id)
    local setup = v and venue.setup_of(v, user_id)
    if not setup or setup.state ~= "ready" then
        fail("Only an approved setup of this tournament can do that", PERMISSION_DENIED)
    end
    return setup
end

-- Why a setup's call of (set, gen) is over: its ended reason, or changed.
local function over_reason(v, setup, set, gen)
    local e = v.ended[setup.id]
    if type(e) == "table" and e.set == set and e.gen == gen then
        return e.reason
    end
    return "changed"
end

-- Why the online call of (set, gen) is over: its ended reason, or changed.
local function online_over_reason(v, set, gen)
    local e = v and v.ended["o:" .. tostring(set)]
    if type(e) == "table" and e.set == set and e.gen == gen then
        return e.reason
    end
    return "changed"
end

local function check_set_gen(data)
    if type(data.set) ~= "string" or data.set == "" or #data.set > 32 then
        fail("set must be a set id")
    end
    if type(data.gen) ~= "number" or core.whole(data.gen, "gen", 1, 2 ^ 53) == nil then
        fail("gen must be a whole number, at least 1")
    end
end

-- clean_score: a live score {a's games, b's games}, or nil.
local function clean_score(value)
    if value == nil then
        return nil
    end
    if type(value) ~= "table" or #value ~= 2 or core.whole(value[1], "a score", 0, core.SCORE_MAX) == nil
        or core.whole(value[2], "a score", 0, core.SCORE_MAX) == nil then
        fail("score must be two whole numbers: the games of a, then of b")
    end
    return { value[1], value[2] }
end

-- set_score writes the live score of set and its call (while called or
-- playing). Returns whether it changed.
local function set_score(t, c, score)
    if score == nil or (c.state ~= "called" and c.state ~= "playing") then
        return false
    end
    local set = core.find_set(t, c.set)
    if not set then
        return false
    end
    local same = type(c.games) == "table" and c.games[1] == score[1] and c.games[2] == score[2]
    c.games = { score[1], score[2] }
    set.games = { score[1], score[2] }
    return not same
end

-- The user name of an account, for a session's expected users ("" when
-- it cannot be read).
local function username_of(user_id)
    local ok, users = pcall(nk.users_get_id, { user_id })
    if ok and type(users) == "table" and type(users[1]) == "table" and type(users[1].username) == "string" then
        return users[1].username
    end
    return ""
end

-- make_session makes the ikemen_session match of online call c of
-- tournament t (mode "tournament", the two players expected, the host
-- first) and returns its id.
local function make_session(t, c)
    local owner = owner_of(t)
    local host = c.host == "b" and "b" or "a"
    local guest = host == "a" and "b" or "a"
    local users = {}
    for _, side in ipairs({ host, guest }) do
        local uid = owner(c[side]) or ""
        users[#users + 1] = { presence = { user_id = uid, username = username_of(uid) } }
    end
    local any_ai = false
    for _, side in ipairs({ "a", "b" }) do
        if type(c.test_ai) == "table" and c.test_ai[side] ~= nil then
            any_ai = true
        end
    end
    local sides = type(c.sides) == "table" and c.sides or {}
    return nk.match_create("ikemen_session", {
        mode = "tournament",
        tournament = { id = t.id, set = c.set, gen = c.gen },
        game = t.game or "",
        ranked_best_of = tostring(c.best_of or 3),
        ranked_switch_sides = sides.switch and "true" or "false",
        ranked_winner_keeps_selection = sides.keep and "true" or "false",
        ranked_rules = core.copy(c.rules or {}),
        test_ai = any_ai or nil,
        expected_users = users,
    })
end

-- ready_player: the player path of ready (inside update_both): entrant e
-- of online call (set, gen). Returns the result, t_changed, v_changed.
local function ready_player(context, t, v, e, data, score, user_id)
    local c = v and venue.call_for_set(v, data.set)
    if not c or not c.online or c.gen ~= data.gen or (c.a ~= e.id and c.b ~= e.id) then
        return { result = "superseded", reason = online_over_reason(v, data.set, data.gen) }, false, false
    end
    local side = c.a == e.id and "a" or "b"
    local changed, t_changed = false, false
    if data.test_ai ~= nil then
        local level = test_ai.level(data.test_ai)
        if level == nil then
            fail("test_ai must be a level from 0 to " .. tostring(test_ai.MAX_LEVEL))
        end
        if not t.options.test_ai or not test_ai.allowed(context, user_id) then
            fail(test_ai.DENIED, PERMISSION_DENIED)
        end
    end
    if data.here ~= nil and c.state == "called" then
        local key = side .. "_here"
        if c[key] ~= data.here then
            c[key] = data.here
            changed = true
        end
        -- The levels are the server's: written with each READY, cleared
        -- by a READY without one.
        c.test_ai = type(c.test_ai) == "table" and c.test_ai or {}
        local level = data.here and data.test_ai ~= nil and test_ai.level(data.test_ai) or nil
        if c.test_ai[side] ~= level then
            c.test_ai[side] = level
            changed = true
        end
    end
    -- A failed session: only the session in place now (a late report of
    -- an earlier attempt changes nothing), and only once both players
    -- said so, or the session is gone. One player alone cannot end a
    -- session the other is still playing in.
    if data.failed ~= nil and c.state == "playing" and c.session ~= nil and data.session == c.session then
        local set = core.find_set(t, c.set)
        local claimed = set and type(set.claims) == "table" and next(set.claims) ~= nil
        if not claimed then
            local failed = type(c.failed) == "table" and c.failed.session == c.session and c.failed
                or { session = c.session }
            if failed[side] ~= true then
                failed[side] = true
                c.failed = failed
                changed = true
            end
            if (failed.a and failed.b) or not session_alive(c.session) then
                venue.back_to_called(c, now(), true)
                changed = true
                nk.logger_info(string.format("ikemen tournament: %s: set %s gen %d: session failed (%s), attempt %d", t.id,
                    c.set, c.gen, data.failed, c.attempts))
            end
        end
    end
    -- A game was played in the session in place once both players' games
    -- sent a live score of at least one game from it (between the games
    -- of a set the games go straight back to character select: no
    -- rematch choice tells the session). One game's word alone, or a
    -- score from an earlier session, is no evidence.
    if score ~= nil and c.state == "playing" and c.session ~= nil and data.session == c.session
        and score[1] + score[2] >= 1 then
        local scored = type(c.scored) == "table" and c.scored.session == c.session and c.scored
            or { session = c.session }
        if scored[side] ~= true then
            scored[side] = true
            c.scored = scored
            changed = true
        end
        if scored.a and scored.b and not c.played then
            c.played = true
            changed = true
            nk.logger_info(string.format("ikemen tournament: %s: set %s gen %d: played (both games sent a score)", t.id,
                c.set, c.gen))
        end
    end
    if set_score(t, c, score) then
        changed, t_changed = true, true
    end
    local make = c.state == "called" and c.a_here and c.b_here and c.session == nil
    return { result = "ok", entrant = e.id, make_session = make or nil }, t_changed, changed
end

-- ready {id, set, gen, a_here, b_here, playing, here, test_ai, failed,
-- session, score}. A setup holding the call of (set, gen) marks its players here
-- (a_here, b_here, while called), starts the set (playing: both must be
-- here) and sends the live score (score: {a's games, b's games}). A
-- player of the online call of (set, gen) says they are ready (here),
-- with the test AI level their game will use (test_ai: only when the
-- tournament and the server allow it), that the session failed (failed:
-- p2p, p2p_old, session_failed or cancel, with session: its id; the call
-- goes back to called once both players said so for the call's current
-- session, or that session is gone) and the live score (with session:
-- the id of the session it is from; once both games sent a score of at
-- least one game from the call's current session, a game was played in
-- it). Once both players are ready the server makes the
-- set's session (ikemen_session, mode "tournament"). Answers {result =
-- "ok", call} or, when that call is over, {result = "superseded", reason}
-- (a final answer, not an error).
function M.ready(context, data, s, user_id)
    check_keys(data, READY_KEYS)
    check_set_gen(data)
    for _, k in ipairs({ "a_here", "b_here", "playing", "here" }) do
        if data[k] ~= nil and type(data[k]) ~= "boolean" then
            fail(k .. " must be true or false")
        end
    end
    if data.failed ~= nil and (type(data.failed) ~= "string" or not FAILED[data.failed]) then
        fail("failed must be p2p, p2p_old, session_failed or cancel")
    end
    if (data.failed ~= nil and data.session == nil) or (data.session ~= nil and data.failed == nil and data.score == nil) then
        fail("failed and session go together: session is the id of the session that failed (or that a score is from)")
    end
    if data.session ~= nil and (type(data.session) ~= "string" or data.session == "" or #data.session > 128) then
        fail("session must be the id of the session that failed")
    end
    local score = clean_score(data.score)
    if user_id == "" then
        fail("Only an approved setup of this tournament can do that", PERMISSION_DENIED)
    end
    local t, result, v = M.update_both(data.id, function(t, v)
        local mine = v and venue.setup_of(v, user_id)
        if not (mine and mine.state == "ready") then
            local e = linked_entrant(t, user_id)
            if not e then
                need_ready_setup(v, user_id)
            end
            for k in pairs(SETUP_READY_KEYS) do
                if data[k] ~= nil then
                    fail("unknown field " .. k .. " (a player sends here)")
                end
            end
            player_seen(t.id, e.id, s.player_seen_seconds)
            return ready_player(context, t, v, e, data, score, user_id)
        end
        for k in pairs(PLAYER_READY_KEYS) do
            if data[k] ~= nil then
                fail("unknown field " .. k .. " (a setup sends a_here, b_here and playing)")
            end
        end
        local setup = need_ready_setup(v, user_id)
        -- Online before this write's calls go out.
        seen(t.id, setup.id, s.seen_seconds)
        local c = venue.call_for_set(v, data.set)
        if not c or c.gen ~= data.gen or c.setup ~= setup.id then
            return { result = "superseded", reason = over_reason(v, setup, data.set, data.gen), setup = setup.id }, false, false
        end
        local changed = false
        if c.state == "called" then
            for _, k in ipairs({ "a_here", "b_here" }) do
                if data[k] ~= nil and c[k] ~= data[k] then
                    c[k] = data[k]
                    changed = true
                end
            end
            if data.playing == true then
                if not (c.a_here and c.b_here) then
                    fail("Both players must be here first", FAILED_PRECONDITION)
                end
                c.state = "playing"
                c.started = now()
                changed = true
            end
        end
        local t_changed = set_score(t, c, score)
        return { result = "ok", setup = setup.id }, t_changed, changed or t_changed
    end)
    if result.make_session then
        -- Outside the write: making a match is a side effect. A second
        -- write stores it only if the call still waits for one; another
        -- request's match, made first, wins, and this one ends by itself
        -- after 60 seconds empty.
        local c = venue.call_for_set(v, data.set)
        local id = make_session(t, c)
        local after_t, _, after_v = M.update_both(data.id, function(t2, v2, ctl)
            local c2 = v2 and venue.call_for_set(v2, data.set)
            if not c2 or not c2.online or c2.gen ~= data.gen or c2.session ~= nil or c2.state ~= "called"
                or not (c2.a_here and c2.b_here) then
                return nil, false, false
            end
            local n = now()
            c2.session, c2.session_at, c2.state, c2.started = id, n, "playing", n
            ctl.events[#ctl.events + 1] = { kind = "session", set = c2.set, gen = c2.gen, a = c2.a, b = c2.b }
            nk.logger_info(string.format("ikemen tournament: %s: set %s gen %d: session %s", t2.id, c2.set, c2.gen, id))
            return nil, false, true
        end)
        t, v = after_t, after_v
    end
    local out = { result = result.result, reason = result.reason, set = data.set, gen = data.gen }
    if result.result == "ok" and result.entrant then
        out.call = venue.player_view(t, v, result.entrant, false, now()).call
    elseif result.result == "ok" then
        local view = venue.setup_view(t, v, venue.find_setup(v, result.setup), now())
        out.call = view.call
    end
    return out
end

local CLAIM_KEYS = { id = true, set = true, gen = true, winner = true, scores = true, disputed = true }

local function same_scores(a, b)
    if a == nil then
        return true
    end
    return type(b) == "table" and a[1] == b[1] and a[2] == b[2]
end

-- claim {id, set, gen, winner ("a" | "b"), scores, disputed}: the setup
-- that holds the call of (set, gen) reports its result (it counts at once)
-- or disputes it (the organisers decide); a set's players may claim it
-- (both claims must agree), and a player of an online call may dispute it
-- (REPORT A PROBLEM). Idempotent: a repeat answers what the first did; a
-- claim of a call that is over answers superseded (with the reason, and
-- the result recorded when there is one). A player's late claim against a
-- result the server made (by auto) also goes to the organisers as a
-- conflict. Every answer is {result, set, gen, ...}, without a view.
function M.claim(context, data, s, user_id)
    check_keys(data, CLAIM_KEYS)
    check_set_gen(data)
    if data.winner ~= "a" and data.winner ~= "b" then
        fail("winner must be a or b")
    end
    local scores
    if data.scores ~= nil then
        local sc = data.scores
        if type(sc) ~= "table" or #sc ~= 2 or core.whole(sc[1], "a score", 0, core.SCORE_MAX) == nil
            or core.whole(sc[2], "a score", 0, core.SCORE_MAX) == nil then
            fail("scores must be two whole numbers: the games of a, then of b")
        end
        scores = { sc[1], sc[2] }
    end
    if data.disputed ~= nil and type(data.disputed) ~= "boolean" then
        fail("disputed must be true or false")
    end
    if user_id == "" then
        fail("organisers use ikemen_tournament_report", PERMISSION_DENIED)
    end
    local gen = data.gen
    local t, result = M.update_both(data.id, function(t, v, ctl)
        local set = core.find_set(t, data.set)
        local setup = v and venue.setup_of(v, user_id)
        local sid = setup and setup.id or nil
        if setup then
            -- Online before this write's calls go out: a set often lasts
            -- longer than the presence window, as a game cannot poll while
            -- it plays.
            seen(t.id, sid, s.seen_seconds)
        end
        local me = linked_entrant(t, user_id)
        if me then
            player_seen(t.id, me.id, s.player_seen_seconds)
        end
        if not set then
            return { result = "superseded", reason = "changed", setup = sid }, false, false
        end
        if set.status == "done" and set.done_gen == gen then
            local side = set.winner == set.a and "a" or "b"
            if side == data.winner and same_scores(scores, set.scores) then
                return { result = "recorded", already = true, setup = sid }, false, false
            end
            local answer = { result = "superseded", reason = "recorded", winner = side, scores = set.scores, setup = sid }
            -- The safety net of auto_confirm_single: a player's claim of
            -- the other winner, after the server counted one claim alone.
            -- REPORT A PROBLEM that came too late counts too: it names the
            -- other winner (disputed: the organisers see it was a dispute).
            if set.by == "auto" and side ~= data.winner and v and me and not setup and (set.a == me.id or set.b == me.id) then
                local fresh = venue.add_conflict(v, {
                    set = set.id, gen = gen, entrant = me.id, winner = data.winner, scores = scores, at = now(),
                    disputed = data.disputed == true or nil,
                })
                if fresh then
                    ctl.events[#ctl.events + 1] = { kind = "conflict", set = set.id }
                    nk.logger_info(string.format("ikemen tournament: %s: set %s gen %d: late claim by %s against the auto result",
                        t.id, set.id, gen, me.id))
                    return answer, false, true
                end
            end
            return answer, false, false
        end
        if set.disputed and type(set.dispute) == "table" and set.dispute.gen == gen and sid ~= nil
            and set.dispute.setup == sid then
            return { result = "disputed", already = true, setup = sid }, false, false
        end
        if set.disputed and type(set.dispute) == "table" and set.dispute.gen == gen and set.dispute.by == "player"
            and me and set.dispute.entrant == me.id and data.disputed then
            return { result = "disputed", already = true }, false, false
        end
        if set.gen ~= gen or set.status ~= "ready" then
            return { result = "superseded", reason = "changed", setup = sid }, false, false
        end
        if t.state ~= "running" then
            fail("The tournament is not running", FAILED_PRECONDITION)
        end
        if setup and setup.state == "ready" then
            local c = venue.call_for_set(v, set.id)
            if c and c.gen == gen and c.setup == sid then
                local what
                if data.disputed then
                    must(core.flag_dispute(t, set.id, { setup = sid, winner = data.winner, scores = scores }))
                    what = "disputed"
                else
                    must(core.report(t, set.id, { winner = data.winner, scores = scores }, "setup"))
                    what = "recorded"
                end
                nk.logger_info(string.format("ikemen tournament: %s: set %s gen %d %s by setup %d %s (%s): %s %s",
                    t.id, set.id, gen, what, setup.number, setup.name, user_id, data.winner,
                    scores and (scores[1] .. "-" .. scores[2]) or "no score"))
                return { result = what, setup = sid }, true
            end
        end
        if setup then
            return { result = "superseded", reason = "uncalled", setup = sid }, false, false
        end
        local e = me
        if e and (set.a == e.id or set.b == e.id) then
            local c = v and venue.call_for_set(v, set.id)
            local online = c and c.online and c.gen == gen
            if data.disputed then
                if not online then
                    fail("players claim a result; organisers settle disputes")
                end
                must(core.flag_dispute(t, set.id, { by = "player", entrant = e.id, winner = data.winner, scores = scores }))
                nk.logger_info(string.format("ikemen tournament: %s: set %s gen %d disputed by player %s", t.id, set.id, gen,
                    e.id))
                return { result = "disputed" }, true
            end
            local winner = data.winner == "a" and set.a or set.b
            local mine = type(set.claims) == "table" and set.claims[e.id]
            if mine and mine.winner == winner and same_scores(scores, mine.scores) and same_scores(mine.scores, scores) then
                return { result = set.disputed and "disputed" or "waiting", already = true }, false, false
            end
            local what = must(core.claim(t, set.id, e.id, { winner = winner, scores = scores }, now()))
            if what == "waiting" and online then
                -- The other player is asked: CONFIRM or REPORT A PROBLEM.
                ctl.events[#ctl.events + 1] = {
                    kind = "claimed", set = set.id, gen = gen, entrant = set.a == e.id and set.b or set.a,
                    confirm_in = venue.confirm_in(t, set, c, now()),
                }
            end
            return { result = what }, true
        end
        fail("Only the setup holding this set's call, or its players, can claim its result", PERMISSION_DENIED)
    end)
    return {
        result = result.result, already = result.already, reason = result.reason, winner = result.winner,
        scores = result.scores, set = data.set, gen = gen,
    }
end

-- note_session: what a tournament session (ikemen_session.lua, mode
-- "tournament", match_id) saw of online set (set, gen) of tournament tid:
-- what = "played" (a game was played: auto_confirm_single may count one
-- claim) or "left" (user_id left the other player before the set was
-- decided). Written on the online call when it still has this gen and
-- this session; anything else is ignored. Errors are raised (the session
-- logs them).
function M.note_session(context, tid, set, gen, what, user_id, match_id)
    if what ~= "played" and what ~= "left" then
        return false
    end
    active = M.settings(context)
    local _, noted = M.update_both(tid, function(t, v)
        local c = v and venue.call_for_set(v, set)
        if not c or not c.online or c.gen ~= gen or c.session == nil or c.session ~= match_id then
            return false, false, false
        end
        if what == "played" then
            if c.played then
                return false, false, false
            end
            c.played = true
        else
            local owner = owner_of(t)
            local side
            if owner(c.a) == user_id then
                side = "a"
            elseif owner(c.b) == user_id then
                side = "b"
            end
            c.left = type(c.left) == "table" and c.left or {}
            if not side or c.left[side] then
                return false, false, false
            end
            c.left[side] = true
        end
        nk.logger_info(string.format("ikemen tournament: %s: set %s gen %d: %s %s", tostring(tid), tostring(set), gen,
            what, tostring(user_id)))
        return true, false, true
    end)
    return noted
end

local FLOOR_AS = { setup = true, player = true, board = true, organiser = true }

-- floor {id, as, since}: what a setup, a player, the venue board or an
-- organiser shows (as: by default organiser, else setup, else player,
-- else board), with since: {unchanged, since} while nothing changed. A
-- setup's poll is its heartbeat, and a player's poll their presence; a
-- setup's or organiser's poll calls the next sets when a free online
-- setup and a set to call wait (an organiser's also when online calls
-- are on, for the sets the server's online call cap held back), and any
-- poll runs the server's timers when one is due (venue.due) (a write
-- only then: free setups polling an empty queue never write).
function M.floor(context, data, s, user_id)
    check_keys(data, { id = true, as = true, since = true })
    local t, tv = read(data.id)
    local v, vv = read_venue(data.id)
    local organiser = is_organiser(t, user_id)
    local mine = v and venue.setup_of(v, user_id)
    local as = data.as
    if as == nil then
        if organiser then
            as = "organiser"
        elseif mine then
            as = "setup"
        elseif linked_entrant(t, user_id) or own_request(t, user_id) then
            as = "player"
        else
            as = "board"
        end
    elseif type(as) ~= "string" or not FLOOR_AS[as] then
        fail("as must be setup, player, board or organiser")
    elseif as == "organiser" and not organiser then
        fail(M.NOT_ORGANISER, PERMISSION_DENIED)
    elseif as == "setup" and not mine then
        fail("This account is not a setup of this tournament", PERMISSION_DENIED)
    end
    if as == "setup" then
        seen(t.id, mine.id, s.seen_seconds)
    elseif as == "player" then
        local e = linked_entrant(t, user_id)
        if e then
            player_seen(t.id, e.id, s.player_seen_seconds)
        end
    end
    local n = now()
    -- A check-in window that is due opens on the first poll (a write, as the
    -- server's timers below), so the floor's views and since follow it.
    if t.state == "open" and core.window_due(t, n) then
        M.update_both(data.id, function()
            return nil, false, false
        end)
        t, tv = read(data.id)
        v, vv = read_venue(data.id)
    end
    local copy
    if v then
        copy = venue.ensure(core.copy(v))
        venue.reconcile(t, copy, n)
    end
    local due = false
    if copy and t.state == "running" then
        for _, d in ipairs(venue.due(t, copy, n, { session_alive = session_alive })) do
            if DUE_ACTS[d.kind] then
                due = true
            end
        end
    end
    if copy and t.state == "running" and (due or ((as == "setup" or as == "organiser") and copy.settings.auto_call)) then
        local online = online_map(t.id, copy)
        local free = false
        for _, x in ipairs(copy.setups) do
            if x.state == "ready" and not x.paused and online[x.id] and not venue.call_for_setup(copy, x.id) then
                free = true
            end
        end
        -- The organiser's desk also retries the online calls the server's
        -- cap held back: another tournament's call may have ended.
        local online_room = as == "organiser" and copy.settings.auto_call and copy.settings.online_calls ~= "off"
        if due or ((free or online_room) and #venue.queue(t, copy) > 0) then
            M.update_both(data.id, function()
                return nil, false, false
            end)
            t, tv = read(data.id)
            v, vv = read_venue(data.id)
            copy = venue.ensure(core.copy(v))
            venue.reconcile(t, copy, n)
        end
    end
    local since = tostring(tv) .. "/" .. tostring(vv or "-")
    if as == "organiser" then
        since = since .. "/" .. tostring(math.floor(n / 10))
    end
    if data.since ~= nil and data.since == since then
        return { unchanged = true, since = since }
    end
    return floor_view(t, copy, as, user_id, since)
end

M.rpcs = {
    ikemen_tournament_create = rpc(M.create, true),
    ikemen_tournament_get = rpc(M.get, false),
    ikemen_tournament_list = rpc(M.list, false),
    ikemen_tournament_update = rpc(M.update_rpc, true),
    ikemen_tournament_checkin = rpc(M.checkin, true),
    ikemen_tournament_start = rpc(M.start, true),
    ikemen_tournament_report = rpc(M.report, true),
    ikemen_tournament_dq = rpc(M.dq, true),
    ikemen_tournament_redraw = rpc(M.redraw, true),
    ikemen_tournament_export = rpc(M.export, false),
    ikemen_tournament_delete = rpc(M.delete, true),
    ikemen_tournament_join = rpc(M.join, true),
    ikemen_tournament_leave = rpc(M.leave, true),
    ikemen_tournament_setup = rpc(M.setup, "write"),
    ikemen_tournament_call = rpc(M.call, "write"),
    ikemen_tournament_floor = rpc(M.floor, "poll"),
    ikemen_tournament_ready = rpc(M.ready, "write"),
    ikemen_tournament_claim = rpc(M.claim, "write"),
    ikemen_tournament_series_save = rpc(M.series_save, "write"),
    ikemen_tournament_series_delete = rpc(M.series_delete, "write"),
    ikemen_tournament_series_get = rpc(M.series_get, "read"),
    ikemen_tournament_series_list = rpc(M.series_list, "read"),
}

for _, id in ipairs({ "create", "get", "list", "update", "checkin", "start", "report", "dq", "redraw", "export", "delete",
    "join", "leave", "setup", "call", "floor", "ready", "claim", "series_save", "series_delete", "series_get",
    "series_list" }) do
    nk.register_rpc(M.rpcs["ikemen_tournament_" .. id], "ikemen_tournament_" .. id)
end

return M
