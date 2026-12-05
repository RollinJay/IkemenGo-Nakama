-- SPDX-License-Identifier: MIT
-- Tournaments (phase 1): the tournament server's records and RPCs.
--
-- The brackets, seeding, separation, results and standings are in
-- ikemen_tournament_core.lua (plain Lua, tested offline); this file stores
-- tournaments and lets organisers and players change them. There is no
-- in-game organiser screen yet, no calls of matches to setups and no
-- bracket-site sync: organisers use these RPCs (with curl, or a tool of
-- their own), and the export keeps stable ids so that a later sync can map
-- entrants, sets, rounds and scores to start.gg or Challonge.
--
-- Tournament results never change ranked ratings, and there is no
-- tournament rating: nothing here writes outside the ikemen_tournament
-- collections. The only other collection read is ikemen_rating, when an
-- organiser asks for entrants' ratings as their points (use_ratings).
--
-- Storage (system-owned, refused to players' own writes by
-- ikemen_storage_guard.lua, and never readable by them through the storage
-- API: they read through ikemen_tournament_get):
--   ikemen_tournament         <id>       the tournament (the core's table)
--   ikemen_tournament_index   <id>       a small summary, for the list
--   ikemen_tournament_owners  <user id>  the organiser's open tournaments
--                             server     every open tournament
-- Changes read the tournament, change a copy and write it over the version
-- read (with its summary, in the same write); another writer in between
-- makes the change start again, at most 8 times.
--
-- Roles: the creator and the admins the creator names are the tournament's
-- organisers. A call with the server's runtime http_key (no player session)
-- is an organiser of every tournament. Players read tournaments, check in
-- for the entrant an organiser linked to their user ID, and claim the
-- results of their own sets: when both players' claims agree the result is
-- recorded; organisers record, confirm or override results.
--
-- runtime.env (Nakama needs a restart to read it):
--   IKEMEN_TOURNAMENT              on (default) | off | list: off refuses
--                                  every call; list lets only the users of
--                                  IKEMEN_TOURNAMENT_ORGANISERS (and the
--                                  http_key) create tournaments. Any other
--                                  value is off, with a warning.
--   IKEMEN_TOURNAMENT_ORGANISERS   comma-separated user IDs (list mode)
--   IKEMEN_TOURNAMENT_PER_ORGANISER  open or running tournaments one
--                                  organiser may have (3; 0: no limit)
--   IKEMEN_TOURNAMENT_MAX          open or running tournaments on the
--                                  server (100; 0: no limit)
--   IKEMEN_TOURNAMENT_ENTRANTS     entrants per tournament (256; 2-1024)
--   IKEMEN_TOURNAMENT_REQUEST_BYTES  the largest request (131072; 1024 to
--                                  2097152)
--   IKEMEN_TOURNAMENT_PER_MINUTE   changes per player and minute (30; 0:
--                                  no limit)
--   IKEMEN_TOURNAMENT_READS_PER_MINUTE  reads per player and minute (60)
--   IKEMEN_TOURNAMENT_REQUESTS     sign-up requests a tournament keeps (64;
--                                  0 to 1024)

local nk = require("nakama")
local limits = require("ikemen_limits")
local core = require("ikemen_tournament_core")
local match_rules = require("ikemen_match_rules")

local M = {}

M.COLLECTION = "ikemen_tournament"
M.INDEX = "ikemen_tournament_index"
M.OWNERS = "ikemen_tournament_owners"
M.SERVER_KEY = "server"
-- The owner of system-owned storage objects.
M.SYSTEM_USER = "00000000-0000-0000-0000-000000000000"

M.OFF = "Tournaments are off on this server"
M.NOT_ORGANISER = "Only the tournament's organisers can do that"
M.CREATE_DENIED = "Only the server's organisers can create tournaments on this server"
M.NOT_LINKED = "No entrant of this tournament is linked to your account: ask an organiser"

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

local KIND_CODE = { invalid = INVALID_ARGUMENT, state = FAILED_PRECONDITION, missing = NOT_FOUND }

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

local warned = {}

local function warn_once(key, text)
    if warned[key] then
        return
    end
    warned[key] = true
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
        per_organiser = number_setting(context, "IKEMEN_TOURNAMENT_PER_ORGANISER", 3, 0, 1000),
        max = number_setting(context, "IKEMEN_TOURNAMENT_MAX", 100, 0, 100000),
        entrants = number_setting(context, "IKEMEN_TOURNAMENT_ENTRANTS", 256, 2, core.MAX_ENTRANTS),
        request_bytes = number_setting(context, "IKEMEN_TOURNAMENT_REQUEST_BYTES", 128 * 1024, 1024, 2 * 1024 * 1024),
        per_minute = number_setting(context, "IKEMEN_TOURNAMENT_PER_MINUTE", 30, 0, 100000),
        reads_per_minute = number_setting(context, "IKEMEN_TOURNAMENT_READS_PER_MINUTE", 60, 0, 100000),
        requests = number_setting(context, "IKEMEN_TOURNAMENT_REQUESTS", 64, 0, 1024),
    }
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
    "pools", "seeds", "order", "slots", "notes", "redrawn", "requests" }

local function encode(out)
    local text = nk.json_encode(out)
    for _, name in ipairs(LISTS) do
        text = string.gsub(text, '"' .. name .. '":{}', '"' .. name .. '":[]')
    end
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
-- find a player's tournaments; the list never answers it.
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

-- update changes tournament id: fn(t) changes it (raising an error writes
-- nothing) and returns what the RPC answers, which update returns after t.
-- (Results come back this way, not through a variable fn sets: gopher-lua,
-- like Nakama's runtime, can lose a local that a closure changed.) Another writer between the
-- read and the write makes it start again.
function M.update(id, fn)
    for _ = 1, RETRIES do
        local t, version = read(id)
        local result = fn(t)
        stamp(t)
        if pcall(nk.storage_write, objects(t, version)) then
            return t, result
        end
    end
    nk.logger_warn("ikemen tournament: " .. tostring(id) .. " kept changing; a change was dropped")
    fail("The tournament kept changing; try again", ABORTED)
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

local function clean_admins(list, creator)
    if type(list) ~= "table" then
        fail("admins must be a list of user IDs")
    end
    if #list > core.MAX_ADMINS then
        fail(string.format("a tournament has at most %d admins", core.MAX_ADMINS))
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

-- The match rule fields (the lobby's), and the set fields, which are the
-- tournament's options or come later.
local RULE_FIELDS = {}
for _, f in ipairs(match_rules.FIELDS) do
    RULE_FIELDS[f.name] = true
end
local SET_RULES = {
    best_of = "best_of is an option of the tournament (options.best_of, pools_best_of and top_best_of)",
    switch_sides = "switch_sides on setups comes in phase 3",
    winner_keeps_selection = "winner_keeps_selection on setups comes in phase 3",
}

-- clean_rules checks the event's match rules: the lobby's match fields,
-- clamped to their ranges (match_rules.normalize_lobby); set fields,
-- unknown fields and values that are no value of their field are refused.
local function clean_rules(input)
    if type(input) ~= "table" then
        fail("rules must be an object of match rules")
    end
    for k in pairs(input) do
        if type(k) ~= "string" then
            fail("rules must be an object of match rules")
        end
        if SET_RULES[k] then
            fail(SET_RULES[k])
        end
        if k ~= "v" and not RULE_FIELDS[k] then
            fail("unknown rule " .. k)
        end
    end
    local out = match_rules.normalize_lobby(input) or {}
    for k in pairs(input) do
        if k ~= "v" and out[k] == nil then
            fail(string.format("rules.%s is not a value of that rule", k))
        end
    end
    return out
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

local function view(t, user_id, extra)
    local organiser = is_organiser(t, user_id)
    local v = core.view(t, organiser)
    local e = linked_entrant(t, user_id)
    v.you = e and e.id or nil
    if not organiser and own_request(t, user_id) then
        v.requested = true
    end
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

local function owners_object(key)
    local records = nk.storage_read({ { collection = M.OWNERS, key = key } })
    if #records == 0 or type(records[1].value) ~= "table" then
        return {}, "*"
    end
    return records[1].value.open or {}, records[1].version
end

-- ---------------------------------------------------------------------------
-- RPCs

-- rpc wraps an RPC: the server switch, the request size, the rate limit
-- (writes or reads) and the payload's decoding.
local function rpc(fn, write)
    return function(context, payload)
        context = context or {}
        if M.mode(context) == "off" then
            fail(M.OFF, FAILED_PRECONDITION)
        end
        local s = M.settings(context)
        if payload ~= nil and #payload > s.request_bytes then
            fail(string.format("the request is larger than this server takes (%d bytes)", s.request_bytes))
        end
        local user_id = user_of(context)
        if user_id ~= "" then
            local key = (write and "tournament:" or "tournament_read:") .. user_id
            if not limits.allow(key, write and s.per_minute or s.reads_per_minute, 60) then
                fail("Too many requests", RESOURCE_EXHAUSTED)
            end
        end
        return encode(fn(context, decode(payload), s, user_id))
    end
end

-- create {name, game, format, options, rules_text, rules, admins, entrants}
-- -> the tournament's view.
function M.create(context, data, s, user_id)
    if not M.may_create(context, user_id) then
        fail(M.CREATE_DENIED, PERMISSION_DENIED)
    end
    local t = must(core.new({
        id = nk.uuid_v4(), name = data.name, game = data.game, format = data.format, options = data.options,
        rules_text = data.rules_text, creator = user_id, created = now(), max_entrants = s.entrants,
    }))
    if data.admins ~= nil then
        t.admins = clean_admins(data.admins, user_id)
    end
    if data.rules ~= nil then
        t.rules = clean_rules(data.rules)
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
    for _ = 1, RETRIES do
        local writes = objects(t, "*")
        if user_id ~= "" then
            local own, own_version = owners_object(user_id)
            own = prune(own)
            if s.per_organiser > 0 and #own >= s.per_organiser then
                fail(string.format("you have %d tournaments open or running, the most this server allows: finish or delete one first",
                    #own), RESOURCE_EXHAUSTED)
            end
            own[#own + 1] = t.id
            writes[#writes + 1] = { collection = M.OWNERS, key = user_id, value = { open = own }, version = own_version,
                permission_read = 0, permission_write = 0 }
        end
        local all, all_version = owners_object(M.SERVER_KEY)
        all = prune(all)
        if s.max > 0 and #all >= s.max then
            fail(string.format("this server has %d tournaments open or running, the most it allows", #all), RESOURCE_EXHAUSTED)
        end
        all[#all + 1] = t.id
        writes[#writes + 1] = { collection = M.OWNERS, key = M.SERVER_KEY, value = { open = all }, version = all_version,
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
-- since (the stored version); {unchanged, since} when since is still the
-- stored version.
function M.get(context, data, s, user_id)
    local t, version = read(data.id)
    if data.since ~= nil and data.since == version then
        return { unchanged = true, since = version }
    end
    return view(t, user_id, { since = version })
end

local STATES = { open = true, running = true, finished = true, all = true }

-- list {state, limit, cursor, organiser, mine} -> {tournaments, cursor}.
-- organiser keeps the caller's tournaments as an organiser; mine, those
-- they organise or are an entrant of. Each row's you is "organiser",
-- "entrant" or nil.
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
    local out = {}
    for _ = 1, LIST_PAGES do
        local objects_, next_cursor = nk.storage_list(M.SYSTEM_USER, M.INDEX, limit - #out, cursor)
        for _, o in ipairs(objects_ or {}) do
            local v = o.value
            if (o.user_id == nil or o.user_id == "" or o.user_id == M.SYSTEM_USER) and type(v) == "table"
                and (state == "all" or v.state == state) then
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
                    out[#out + 1] = {
                        id = v.id, name = v.name, game = v.game, format = v.format, state = v.state, phase = v.phase,
                        entrants = v.entrants, created = v.created, started = v.started, finished = v.finished,
                        updated = v.updated, organiser = organiser, you = you,
                    }
                end
            end
        end
        cursor = next_cursor or ""
        if cursor == "" or #out >= limit then
            break
        end
    end
    return { tournaments = out, cursor = cursor }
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
    use_ratings = true, swap = true, rules = true, requests = true,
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

-- update {id, name, game, rules_text, format, options, admins, add, remove,
-- edit, import, replace, keep_apart, checkin, use_ratings, swap, rules,
-- requests} -> the view, with notes. Every change of one call is made, or
-- none. rules (the event's match rules) change in any state; requests
-- ({user_id, action = add, link or refuse, entrant}) only while open.
function M.update_rpc(context, data, s, user_id)
    for k in pairs(data) do
        if type(k) ~= "string" or not UPDATE_KEYS[k] then
            fail("unknown field " .. tostring(k))
        end
    end
    local t, notes = M.update(data.id, function(t)
        need_organiser(t, user_id)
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
        return must(core.claim(t, data.set, e.id, { winner = data.winner, scores = data.scores }))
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

-- export {id, format} -> {json} (format "json", the default: the export
-- table) or {entrants, sets, standings} (format "csv": three CSV texts).
-- No user IDs.
function M.export(context, data, s, user_id)
    local t = read(data.id)
    local format = data.format or "json"
    if format == "csv" then
        return core.export_csv(t)
    elseif format == "json" then
        return { json = core.export(t) }
    end
    fail("format must be json or csv")
end

-- delete {id} -> {deleted}. The creator (or the http_key) only.
function M.delete(context, data, s, user_id)
    local t = read(data.id)
    if user_id ~= "" and user_id ~= t.creator then
        fail("Only the tournament's creator can delete it", PERMISSION_DENIED)
    end
    nk.storage_delete({ { collection = M.COLLECTION, key = t.id }, { collection = M.INDEX, key = t.id } })
    nk.logger_info(string.format("ikemen tournament: %s deleted by %s", t.id, user_id ~= "" and user_id or "the server"))
    return { deleted = t.id }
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
}

for _, id in ipairs({ "create", "get", "list", "update", "checkin", "start", "report", "dq", "redraw", "export", "delete",
    "join", "leave" }) do
    nk.register_rpc(M.rpcs["ikemen_tournament_" .. id], "ikemen_tournament_" .. id)
end

return M
