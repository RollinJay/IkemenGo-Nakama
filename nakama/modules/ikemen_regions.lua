local nk = require("nakama")
local limits = require("ikemen_limits")

-- IKEMEN GO region priority for quick match and ranked searches.
--
-- A search first looks for players in the player's own region, then in the
-- own and nearby regions, then worldwide. The player may instead choose an
-- OPEN search, worldwide from the first second. Nakama's Lua runtime cannot
-- change a ticket after it is added, nor see how old it is (the matchmaker
-- override is Go only), so the game runs the stages: it removes its ticket
-- and adds a wider one when a stage starts, saying which stage it asks for.
-- This module writes the region terms of every ticket (the game writes
-- none) and sets the rules: how long each stage lasts and whether OPEN is
-- allowed are the server runner's (IKEMEN_REGION_MATCHING, below).
--
-- What a game sends (string properties, never in its query):
--   region            the player's region id (today's games send it too,
--                     with +properties.region:<id> in their query)
--   region_client     "1": the game knows region priority
--   region_search     "priority" (MY REGION FIRST) or "open" (OPEN)
--   region_stage      "own", "near" or "world": the stage it asks for
--   region_search_id  16 hex characters, the same on every ticket of one search
--
-- What the server writes (apply, from before_matchmaker_add in
-- ikemen_matchmaker.lua). Every other region_* property and every
-- properties.region* clause of the ticket is deleted first, so a game can
-- neither forge a lock or a flag nor keep today's +properties.region term.
--   own stage    region_lock = code(region) (a number) and +properties.region:<id>
--   near stage   region_no_<key> = "1" for every table region outside the
--                own and nearby regions, and region_no_custom = "1"; the
--                query has -properties.region_is_<key>:1 for each of them
--                and -properties.region_is_custom:1
--   world stage  nothing more (also every OPEN search)
-- and on every ticket, whatever its stage, region_is_<group> = "1" (group:
-- the region's key, or "custom" for a region outside the table, "" too) and
-- the clauses -properties.region_lock:<c -properties.region_lock:>c
-- -properties.region_no_<group>:1 (c = code(region)).
--
-- So the pairing is MUTUAL, whichever ticket's query Nakama checks: a ticket
-- in its own stage asks for its own region, and every other ticket refuses
-- it unless its lock is their own code (the same region); a ticket in its
-- nearby stage refuses regions outside its set, and every ticket of those
-- regions refuses it (region_no_<their group>). A "-" clause never excludes
-- a ticket that lacks the property, so a worldwide or OPEN ticket meets
-- anyone whose own stage allows it, and never pulls a MY REGION FIRST
-- player out of their region before that player's own wait runs out.
-- Nearby regions are the symmetric closure of the table's neighbours, so
-- that "nearby" means the same seen from both sides.
--
-- Older games (no region_client: every game released before this) search
-- worldwide by default, or only their own region (old_games "region"); they
-- carry the mutual clauses either way. A ticket with no region (a server
-- the player added, which has none) searches worldwide in group custom.
--
-- Settings: IKEMEN_REGION_MATCHING in Nakama's runtime.env, a JSON object:
--
--   {"own_seconds": 20, "nearby_seconds": 20, "open": "allowed", "old_games": "open"}
--
--   own_seconds     seconds of own region only, 0 to 300 (20); 0 starts
--                   at the nearby regions
--   nearby_seconds  seconds of own and nearby regions, 0 to 300 (20); 0 goes
--                   straight to worldwide. Worldwide starts at own + nearby.
--   open            "allowed": the player chooses; "off": OPEN searches run
--                   as MY REGION FIRST and the server times every search
--                   itself; "only": every search is worldwide from the start
--   old_games       "open": older games meet anyone; "region": they meet
--                   only their own region, as before
-- A number is floored and clamped, a wrong type, an unknown field or value
-- gives that field's default, and the server's log says so when it starts.
-- A value that is not JSON gives the defaults.
--
-- With "allowed" or "only" the server keeps no state: it trusts the stage a
-- game asks for, because widening early is no more than choosing OPEN. With
-- "off" it keeps when each player's search started (local cache, key
-- ikemen_region_search:<user id>) and never allows a stage before its time
-- (5 s of grace for latency). If that entry is lost, the next ticket
-- restarts at the own region. That holds tickets of games with region
-- priority that have a region: a ticket without a region, or without
-- region_client while old_games is "open", searches worldwide whatever
-- "open" says (decide, below), so a server runner who needs "off" to hold
-- every player also sets old_games "region". Such a ticket still meets only
-- players whose own stage allows it: the mutual clauses hold.
--
-- Nakama's matchmaker.interval_sec (15 s by default) quantises the stages:
-- with the default waits the nearby stage pairs from about 21-36 s and
-- worldwide from about 41-56 s. A server runner may lower interval_sec.
--
-- The table below is a copy of nakama/hostproto/regions.go, which a test
-- keeps equal. It is game-neutral.

local M = {}

M.VERSION = 1

M.REGIONS = {
    { id = "us-west", label = "NA West", neighbours = { "us-east", "latam", "oce" } },
    { id = "us-east", label = "NA East", neighbours = { "us-west", "latam", "eu" } },
    { id = "latam", label = "Central America", neighbours = { "us-east", "us-west", "sa" } },
    { id = "sa", label = "South America", neighbours = { "latam", "us-east" } },
    { id = "eu", label = "Europe", neighbours = { "me", "af", "us-east" } },
    { id = "me", label = "Middle East", neighbours = { "eu", "sas", "af" } },
    { id = "af", label = "Africa", neighbours = { "eu", "me" } },
    { id = "sas", label = "South Asia", neighbours = { "me", "sea" } },
    { id = "sea", label = "Southeast Asia", neighbours = { "asia", "sas", "oce" } },
    { id = "asia", label = "East Asia", neighbours = { "sea", "oce", "us-west" } },
    { id = "oce", label = "Oceania", neighbours = { "sea", "us-west", "asia" } },
}

local BY_ID = {}
for _, r in ipairs(M.REGIONS) do
    BY_ID[r.id] = r
end

-- The region of the table with id, or nil.
function M.find(id)
    return BY_ID[id]
end

-- The default label of a table region, "" for a custom id.
function M.label(id)
    local r = BY_ID[id]
    return r and r.label or ""
end

-- The regions searched after id's own, in table order: the symmetric closure
-- of the neighbours (k when id lists k or k lists id). Empty for a custom id.
function M.nearby(id)
    local self = BY_ID[id]
    if self == nil then
        return {}
    end
    local near = {}
    for _, n in ipairs(self.neighbours) do
        near[n] = true
    end
    for _, r in ipairs(M.REGIONS) do
        for _, n in ipairs(r.neighbours) do
            if n == id then
                near[r.id] = true
            end
        end
    end
    local out = {}
    for _, r in ipairs(M.REGIONS) do
        if r.id ~= id and near[r.id] then
            out[#out + 1] = r.id
        end
    end
    return out
end

-- The property-safe key of a region id ("us-west" -> "us_west").
function M.key(id)
    return (string.gsub(id, "-", "_"))
end

-- The group of a region: its key in the table, else "custom" ("" too).
function M.group(id)
    if BY_ID[id] ~= nil then
        return M.key(id)
    end
    return "custom"
end

-- A number that depends only on the id's text (exact in doubles, no bit
-- operations): the value of region_lock. Two custom ids that share one only
-- meet early, which is harmless; the table's ids never collide (a test).
function M.code(id)
    local h = 7
    for i = 1, #id do
        h = (h * 31 + string.byte(id, i)) % 16777213
    end
    return h + 1
end

-- Settings ---------------------------------------------------------------

M.DEFAULTS = { own_seconds = 20, nearby_seconds = 20, open = "allowed", old_games = "open" }
local MAX_SECONDS = 300
local ENUMS = {
    open = { allowed = true, off = true, only = true },
    old_games = { open = true, region = true },
}

local function defaults()
    local s = {}
    for k, v in pairs(M.DEFAULTS) do
        s[k] = v
    end
    return s
end

-- The settings of an IKEMEN_REGION_MATCHING value, and what was wrong with it.
function M.parse(text)
    local s = defaults()
    local problems = {}
    if text == nil or text == "" then
        return s, problems
    end
    local ok, value = pcall(nk.json_decode, tostring(text))
    local object = ok and type(value) == "table"
    if object then
        for k in pairs(value) do
            if type(k) ~= "string" then
                object = false -- an array
            end
        end
    end
    if not object then
        problems[#problems + 1] = "not a JSON object: the defaults"
        return s, problems, true
    end
    local keys = {}
    for k in pairs(value) do
        keys[#keys + 1] = tostring(k)
    end
    table.sort(keys)
    for _, k in ipairs(keys) do
        local v = value[k]
        if k == "own_seconds" or k == "nearby_seconds" then
            if type(v) ~= "number" or v ~= v then
                problems[#problems + 1] = string.format("%s is not a number: %d", k, M.DEFAULTS[k])
            else
                local n = math.floor(v)
                if n < 0 then n = 0 end
                if n > MAX_SECONDS then n = MAX_SECONDS end
                if n ~= v then
                    problems[#problems + 1] = string.format("%s %s is not a whole number from 0 to %d: %d", k, tostring(v), MAX_SECONDS, n)
                end
                s[k] = n
            end
        elseif ENUMS[k] ~= nil then
            if type(v) ~= "string" or not ENUMS[k][v] then
                problems[#problems + 1] = string.format("%s %s is not a known value: %s", k, tostring(v), M.DEFAULTS[k])
            else
                s[k] = v
            end
        else
            problems[#problems + 1] = string.format("unknown field %s is left out", k)
        end
    end
    return s, problems
end

local cached_text, cached = nil, nil

-- The server's region settings (IKEMEN_REGION_MATCHING of context.env),
-- cached by their text: the value depends only on the text, so it is the
-- same in every Lua runtime.
function M.settings(context)
    local env = (context and context.env) or {}
    local text = env.IKEMEN_REGION_MATCHING or ""
    if text ~= cached_text then
        cached = M.parse(text)
        cached_text = text
    end
    return cached
end

-- What the settings are, for the server's log.
function M.describe(s)
    local stages
    if s.open == "only" then
        stages = "every search worldwide from the start"
    else
        local parts = {}
        if s.own_seconds > 0 then
            parts[#parts + 1] = string.format("own region %d s", s.own_seconds)
        end
        if s.nearby_seconds > 0 then
            parts[#parts + 1] = string.format("%s %d s", #parts == 0 and "own and nearby regions" or "nearby", s.nearby_seconds)
        end
        parts[#parts + 1] = "worldwide"
        stages = table.concat(parts, ", then ")
        if s.open == "allowed" then
            stages = stages .. "; OPEN allowed"
        else
            stages = stages .. "; OPEN off (the server times every search)"
        end
    end
    local old = s.old_games == "open" and "older games meet anyone" or "older games stay in their own region"
    return stages .. "; " .. old
end

-- When the server starts (ikemen_levels.lua's run_once calls this).
function M.log_settings(context)
    local text = ((context and context.env) or {}).IKEMEN_REGION_MATCHING
    local s, problems, fatal = M.parse(text)
    for _, p in ipairs(problems) do
        if fatal then
            nk.logger_error("ikemen regions: IKEMEN_REGION_MATCHING is " .. p)
        else
            nk.logger_warn("ikemen regions: IKEMEN_REGION_MATCHING: " .. p)
        end
    end
    local source = (text == nil or text == "") and " (IKEMEN_REGION_MATCHING is not set)" or ""
    nk.logger_info("ikemen regions: " .. M.describe(s) .. source)
end

-- Terms -------------------------------------------------------------------

local STAGE_RANK = { own = 1, near = 2, world = 3 }
local RANK_STAGE = { "own", "near", "world" }

-- The inputs a game may send; every other region_* property is the server's.
local INPUTS = { region = true, region_client = true, region_search = true, region_stage = true, region_search_id = true }

-- A region id as the server uses it: an id of the validation rule, else ""
-- (a value that is not an id is treated as no region).
local function clean_region(v)
    if type(v) ~= "string" or #v > 16 or not v:match("^[a-z0-9%-]+$") then
        return ""
    end
    return v
end

-- The region terms of a ticket of region at stage: string properties,
-- numeric properties and query clauses.
function M.terms(region, stage)
    local strings, numbers, clauses = {}, {}, {}
    local group = M.group(region)
    local c = M.code(region)
    if stage == "own" then
        numbers.region_lock = c
        clauses[#clauses + 1] = "+properties.region:" .. region
    elseif stage == "near" then
        local allowed = { [region] = true }
        for _, k in ipairs(M.nearby(region)) do
            allowed[k] = true
        end
        for _, r in ipairs(M.REGIONS) do
            if not allowed[r.id] then
                local key = M.key(r.id)
                strings["region_no_" .. key] = "1"
                clauses[#clauses + 1] = "-properties.region_is_" .. key .. ":1"
            end
        end
        strings.region_no_custom = "1"
        clauses[#clauses + 1] = "-properties.region_is_custom:1"
    end
    strings["region_is_" .. group] = "1"
    clauses[#clauses + 1] = string.format("-properties.region_lock:<%d", c)
    clauses[#clauses + 1] = string.format("-properties.region_lock:>%d", c)
    clauses[#clauses + 1] = "-properties.region_no_" .. group .. ":1"
    return strings, numbers, clauses
end

local function tidy(query)
    query = tostring(query or "")
    return (query:gsub("%s+", " "):gsub("^ ", ""):gsub(" $", ""))
end

-- A ticket's properties and query without what only the server writes:
-- copies of the string and numeric properties without region_* (the inputs
-- stay), and the query without any properties.region* clause.
function M.strip(add)
    local strings, numbers = {}, {}
    for k, v in pairs(add.string_properties or {}) do
        if string.sub(k, 1, 7) ~= "region_" or INPUTS[k] then
            strings[k] = v
        end
    end
    for k, v in pairs(add.numeric_properties or {}) do
        if string.sub(k, 1, 6) ~= "region" then
            numbers[k] = v
        end
    end
    local query = tostring(add.query or ""):gsub("[%+%-]?properties%.region[%w_]*:%S*", "")
    return strings, numbers, tidy(query)
end

-- Under open "off": the latest stage the clock allows this user's search.
local function clock_stage(s, user_id, search_id)
    local key = "ikemen_region_search:" .. tostring(user_id or "")
    local now = nk.time()
    local first = nil
    if search_id ~= "" then
        local stored = limits.cache_get(key)
        if type(stored) == "string" then
            local id, ms = stored:match("^([^|]*)|(%d+)$")
            if id == search_id then
                first = tonumber(ms)
            end
        end
    end
    if first == nil then
        first = now
        limits.cache_put(key, search_id .. "|" .. string.format("%d", now), s.own_seconds + s.nearby_seconds + 120)
    end
    local elapsed = now - first
    if elapsed < s.own_seconds * 1000 - 5000 then
        return "own"
    elseif elapsed < (s.own_seconds + s.nearby_seconds) * 1000 - 5000 then
        return "near"
    end
    return "world"
end

-- The stage and the search a ticket gets (§ the top of this file), from its
-- inputs and the server's settings.
function M.decide(context, strings)
    local s = M.settings(context)
    local region = clean_region(strings.region)
    local search = strings.region_search == "open" and "open" or "priority"
    local asked = STAGE_RANK[strings.region_stage] and strings.region_stage or "own"
    local stage
    if region == "" then
        return region, "world", "open"
    elseif strings.region_client ~= "1" then
        if s.old_games == "region" then
            return region, "own", "priority"
        end
        return region, "world", "open"
    elseif s.open == "only" then
        return region, "world", "open"
    elseif s.open == "off" then
        search = "priority"
        local id = strings.region_search_id
        if type(id) ~= "string" or not id:match("^%x+$") or #id ~= 16 then
            id = ""
        end
        local allowed = clock_stage(s, context and context.user_id, id)
        stage = RANK_STAGE[math.min(STAGE_RANK[asked], STAGE_RANK[allowed])]
    elseif search == "open" then
        return region, "world", "open"
    else
        stage = asked
    end
    if stage == "near" and M.find(region) == nil then
        stage = "own"
    end
    return region, stage, search
end

-- The ticket with the server's region terms: everything is computed first,
-- and the ticket changes only when nothing failed.
function M.plan(context, add)
    local strings, numbers, query = M.strip(add)
    local region, stage, search = M.decide(context, strings)
    local ts, tn, clauses = M.terms(region, stage)
    for k, v in pairs(ts) do
        strings[k] = v
    end
    for k, v in pairs(tn) do
        numbers[k] = v
    end
    strings.region_client = nil
    strings.region_stage = stage
    strings.region_search = search
    query = tidy(query .. " " .. table.concat(clauses, " "))
    return { strings = strings, numbers = numbers, query = query, stage = stage, search = search }
end

local function replace(t, with)
    for k in pairs(t) do
        t[k] = nil
    end
    for k, v in pairs(with) do
        t[k] = v
    end
end

-- Writes the region terms into a MatchmakerAdd ticket (add). On an error the
-- ticket stays as the game sent it (today's behaviour) and the log says so:
-- a search never fails over regions. Returns true when the terms were written.
function M.apply(context, add)
    local ok, plan = pcall(M.plan, context, add)
    if not ok then
        nk.logger_warn("ikemen regions: the ticket keeps the game's own region terms: " .. tostring(plan))
        return false
    end
    add.string_properties = add.string_properties or {}
    add.numeric_properties = add.numeric_properties or {}
    replace(add.string_properties, plan.strings)
    replace(add.numeric_properties, plan.numbers)
    add.query = plan.query
    return true
end

-- A matched pair: forget both players' search clocks (open "off") and log
-- the pair's regions and stages.
function M.matched(context, matched_users)
    local regions, stages = {}, {}
    for i, user in ipairs(matched_users) do
        local presence = user.presence or {}
        local props = user.properties or {}
        local key = "ikemen_region_search:" .. tostring(presence.user_id or "")
        if type(nk.localcache_delete) == "function" then
            pcall(nk.localcache_delete, key)
        else
            limits.cache_put(key, "", 1)
        end
        regions[i] = tostring(props.region or "")
        stages[i] = tostring(props.region_stage or "")
    end
    nk.logger_info(string.format("ikemen matchmaker: pair regions %s stages %s",
        table.concat(regions, "/"), table.concat(stages, "/")))
end

-- RPC ikemen_region_info: the rules a game times its search by and shows.
-- Pairing is never decided from it.
local PERMISSION_DENIED = 7
local RESOURCE_EXHAUSTED = 8
M.RPC_PER_MINUTE = 30

local function rpc_region_info(context, payload)
    local user_id = context and context.user_id or ""
    if user_id == "" then
        error({ "A player's session is needed", PERMISSION_DENIED })
    end
    if not limits.allow("region_info:" .. user_id, M.RPC_PER_MINUTE, 60) then
        error({ "Too many requests", RESOURCE_EXHAUSTED })
    end
    local s = M.settings(context)
    return nk.json_encode({
        version = M.VERSION,
        own_seconds = s.own_seconds,
        nearby_seconds = s.nearby_seconds,
        open = s.open,
        enforced = s.open == "off",
    })
end

M.rpc = rpc_region_info

nk.register_rpc(rpc_region_info, "ikemen_region_info")

return M
