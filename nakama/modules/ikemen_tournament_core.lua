-- SPDX-License-Identifier: MIT
-- Tournaments: entrants, seeding, separation, brackets, results and
-- standings, for the tournament server (ikemen_tournament.lua).
--
-- This file is plain Lua with no Nakama calls, so that it can be tested
-- offline: every random choice comes from a small seeded generator of its
-- own (never math.random), so the same tournament and the same actions give
-- the same brackets on every server and in every test. It registers nothing.
--
-- A tournament is one table, which the server stores as it is (JSON): lists
-- are arrays without holes, maps have string keys. The functions here change
-- it in place. A function that fails returns nil, a message and a kind
-- ("invalid": the input is wrong; "state": not now; "missing": no such
-- entrant or set), and may have changed the table already, so a caller works
-- on a copy it can drop (the server reads the stored record again).
--
-- Formats:
--   single   single elimination
--   double   double elimination, with a grand-final reset unless
--            grand_final_reset is false
--   pools    round-robin pools (snake seeded), then the top `advance` of
--            each pool go to a single or double elimination bracket
--            (`bracket`), placed by pool rank so pool winners meet late
--   swiss    rounds of players with equal records (`swiss_rounds`, by
--            default ceil(log2 n)): no rematch when one can be avoided, at
--            most one bye per player, to the lowest-ranked player without one
-- The redraw option (the "mystery" option) pairs the survivors again at
-- random after each round, in single elimination and Swiss; in double
-- elimination it shuffles the players within the same round only (where a
-- loser drops to is fixed by the bracket).
--
-- Seeding: the organiser's seeds first, then points (the order the caller
-- supplies, for example ranked ratings), then entry order. The bracket is
-- the standard one (1 plays the lowest seed, and so on), with the byes to
-- the top seeds. Separation rules, in priority order: the organiser's
-- keep-apart pairs, the top seeds in different sections, players of the
-- same pool (in the bracket after pools), the same team and the same region.
-- Each keeps two players from meeting while more than `until` players are
-- left (for example 8: not before the top 8). Placement starts from standard
-- seeding and swaps players within a seed tier until every rule holds; when
-- the rules cannot all hold, it relaxes the lowest-priority rule still
-- broken and reports it, with the pairs that break it.
--
-- A tournament may have a start time (starts_at, whole seconds since 1970,
-- UTC) and a check-in window (checkin_minutes): nothing starts by itself at
-- that time, but check-in opens by itself checkin_minutes before it. The
-- window is lazy: window_due tells when it should be open, view shows it
-- open from then on (with no write), and the server opens it for real
-- (apply_window) on the tournament's next write.
--
-- A tournament may belong to a series (t.series, the series id): a named,
-- ordered list of up to SERIES_EVENTS tournaments whose standings add up
-- placement points over its finished events. places takes a finished
-- tournament's snapshot (who placed where, keyed by account or by name),
-- and series_standings adds the snapshots up with a points table
-- (clean_points, series_points; SERIES_POINTS by default). The server
-- stores the series and the snapshots; standings are worked out on every
-- read and never stored, so a new points table scores every event again.
-- Series points are not a rating.
--
-- Tournament results never touch ratings: nothing here reads or writes them.

local M = {}

M.FORMAT_VERSION = 1
M.FORMATS = { single = true, double = true, pools = true, swiss = true }
M.MAX_ENTRANTS = 1024
M.MAX_KEEP_APART = 256
M.MAX_ADMINS = 16
M.NAME_CHARS = 32
M.TAG_CHARS = 16
M.TEAM_CHARS = 32
M.REGION_CHARS = 16
M.TITLE_CHARS = 64
M.GAME_CHARS = 64
M.RULES_TEXT_CHARS = 4000
M.SEED_MAX = 9999
-- The longest check-in window before a start time, in minutes, and how far
-- in the past a new start time may be (a client's clock or a slow call).
M.CHECKIN_MINUTES_MAX = 240
M.SCHEDULE_SLACK = 60
M.POINTS_MAX = 1000000000
-- Series: the most tournaments in one, the most rows (and the worst
-- placement) a tournament's placement snapshot keeps, and the limits of a
-- points table (rows, places, points).
M.SERIES_EVENTS = 64
M.SERIES_PLACES = 256
M.POINTS_ROWS = 32
M.POINTS_PLACE_MAX = 1024
M.POINTS_VALUE_MAX = 10000
-- The default points table: a placement scores the points of the last row
-- whose place is at or above it (so 3rd and 4th score 60, 5th to 6th 40,
-- and so on), and everyone placed down to 256th scores at least 1. It
-- rewards turning up at grassroots sizes as well as winning.
M.SERIES_POINTS = {
    { place = 1, points = 100 }, { place = 2, points = 75 }, { place = 3, points = 60 },
    { place = 4, points = 50 }, { place = 5, points = 40 }, { place = 7, points = 32 },
    { place = 9, points = 24 }, { place = 13, points = 18 }, { place = 17, points = 12 },
    { place = 25, points = 8 }, { place = 33, points = 5 }, { place = 49, points = 3 },
    { place = 65, points = 2 }, { place = 97, points = 1 },
}
M.SCORE_MAX = 99
M.CSV_MAX_BYTES = 1024 * 1024
-- The most separation pairs placement looks at (a rule with more is relaxed).
M.MAX_CONSTRAINTS = 20000

-- The separation rules, highest priority first.
M.RULES = { "keep_apart", "top_seeds", "same_pool", "same_team", "same_region" }
local PRIO = {}
for i, r in ipairs(M.RULES) do
    PRIO[r] = i
end

local function invalid(msg)
    return nil, msg, "invalid"
end

local function state_err(msg)
    return nil, msg, "state"
end

local function missing(msg)
    return nil, msg, "missing"
end

-- ---------------------------------------------------------------------------
-- The random generator: Park and Miller's minimal standard (x * 48271 mod
-- 2^31 - 1). Every value stays below 2^53, so Lua 5.1's doubles and 5.3's
-- integers give the same numbers.

local MOD = 2147483647
local MUL = 48271

-- hash turns text into a generator seed (djb2 kept below the modulus).
function M.hash(text)
    local h = 5381
    text = tostring(text)
    for i = 1, #text do
        h = (h * 33 + string.byte(text, i)) % MOD
    end
    if h == 0 then
        h = 1
    end
    return h
end

function M.rng(seed)
    local s
    if type(seed) == "number" and seed == math.floor(seed) then
        s = seed % MOD
    else
        s = M.hash(seed)
    end
    if s <= 0 then
        s = 1
    end
    return { state = s }
end

function M.rng_next(r)
    r.state = (r.state * MUL) % MOD
    return r.state
end

-- A whole number from 1 to n.
function M.rng_int(r, n)
    return (M.rng_next(r) - 1) % n + 1
end

function M.shuffle(r, list)
    for i = #list, 2, -1 do
        local j = M.rng_int(r, i)
        list[i], list[j] = list[j], list[i]
    end
    return list
end

-- ---------------------------------------------------------------------------
-- Text and numbers

-- Longer input cannot be a field, even with surrounding spaces; refusing it
-- before trimming keeps the trim cheap (Lua's patterns take time quadratic
-- in a long run of spaces).
local RAW_MAX = 1024

-- The number of characters of s when it is valid UTF-8 without control
-- characters (C0, DEL, C1); nil otherwise.
local function text_length(s)
    local n, i, len = 0, 1, #s
    while i <= len do
        local c = s:byte(i)
        local size, lo, hi = 1, 0x80, 0xBF
        if c < 0x80 then
            size = 1
        elseif c >= 0xC2 and c <= 0xDF then
            size = 2
        elseif c >= 0xE0 and c <= 0xEF then
            size = 3
            if c == 0xE0 then
                lo = 0xA0
            elseif c == 0xED then
                hi = 0x9F
            end
        elseif c >= 0xF0 and c <= 0xF4 then
            size = 4
            if c == 0xF0 then
                lo = 0x90
            elseif c == 0xF4 then
                hi = 0x8F
            end
        else
            return nil
        end
        if i + size - 1 > len then
            return nil
        end
        for k = i + 1, i + size - 1 do
            local cc = s:byte(k)
            if k == i + 1 and (cc < lo or cc > hi) then
                return nil
            end
            if cc < 0x80 or cc > 0xBF then
                return nil
            end
        end
        if c < 0x20 or c == 0x7F or (c == 0xC2 and s:byte(i + 1) < 0xA0) then
            return nil
        end
        n = n + 1
        i = i + size
    end
    return n
end

local function is_space(b)
    return b == 32 or (b >= 9 and b <= 13)
end

-- trim removes surrounding spaces in linear time.
local function trim(s)
    local i, j = 1, #s
    while i <= j and is_space(s:byte(i)) do
        i = i + 1
    end
    while j >= i and is_space(s:byte(j)) do
        j = j - 1
    end
    return s:sub(i, j)
end

-- A text field: nil or "" gives "" (unless required); returns the trimmed
-- text, or nil and a message.
local function text_field(value, label, max, required, raw_max)
    if value == nil then
        if required then
            return nil, label .. " is missing"
        end
        return ""
    end
    if type(value) == "number" then
        value = tostring(value)
    end
    if type(value) ~= "string" then
        return nil, label .. " must be text"
    end
    if #value > (raw_max or RAW_MAX) then
        return nil, string.format("%s has more than %d characters", label, max)
    end
    local plain = string.gsub(value, "[\t\r\n]", " ")
    if plain ~= value and max <= M.TITLE_CHARS then
        return nil, label .. " has control characters"
    end
    value = trim(value)
    if required and value == "" then
        return nil, label .. " is empty"
    end
    local n
    if max > M.TITLE_CHARS then
        -- Long texts (the rules) may have line breaks and tabs.
        n = text_length((string.gsub(value, "[\t\r\n]", " ")))
    else
        n = text_length(value)
    end
    if n == nil then
        return nil, label .. " has control characters or is not UTF-8"
    end
    if n > max then
        return nil, string.format("%s has more than %d characters", label, max)
    end
    return value
end

M.text_field = text_field

-- A whole number from lo to hi: nil (and no message) when value is nil or
-- "", the number, or nil and a message.
local function whole(value, label, lo, hi)
    if value == nil or value == "" then
        return nil
    end
    if type(value) == "string" then
        if #value > 32 then
            return nil, string.format("%s must be a whole number from %d to %d", label, lo, hi)
        end
        value = tonumber(trim(value))
    end
    if type(value) ~= "number" or value ~= value or value ~= math.floor(value) or value < lo or value > hi then
        return nil, string.format("%s must be a whole number from %d to %d", label, lo, hi)
    end
    return value
end

M.whole = whole

local function number_field(value, label, max)
    if value == nil or value == "" then
        return nil
    end
    if type(value) == "string" then
        if #value > 32 then
            return nil, label .. " must be a number"
        end
        value = tonumber(trim(value))
    end
    if type(value) ~= "number" or value ~= value or value < -max or value > max then
        return nil, string.format("%s must be a number from %d to %d", label, -max, max)
    end
    return value
end

local function is_pow2(n)
    if n < 1 then
        return false
    end
    while n > 1 do
        if n % 2 ~= 0 then
            return false
        end
        n = n / 2
    end
    return true
end

local function pow2_at_least(n)
    local p = 1
    while p < n do
        p = p * 2
    end
    return p
end

local function pow2_at_most(n)
    local p = 1
    while p * 2 <= n do
        p = p * 2
    end
    return p
end

local function log2(p)
    local r = 0
    while p > 1 do
        p = p / 2
        r = r + 1
    end
    return r
end

local function lower(s)
    return string.lower(s or "")
end

local function copy(v)
    if type(v) ~= "table" then
        return v
    end
    local out = {}
    for k, x in pairs(v) do
        out[k] = copy(x)
    end
    return out
end

M.copy = copy

-- ---------------------------------------------------------------------------
-- Indexes of a tournament's sets and entrants, kept in the table's own
-- metatable (never stored: storage and JSON ignore metatables): ensure
-- builds them. Not in a module-level table: Nakama shares a module's
-- upvalues between all its Lua runtimes, which run requests at the same
-- time, and two writes to one Lua table at once crash the whole server
-- ("concurrent map writes"). A tournament table belongs to one request.

local function indexes(t)
    local mt = getmetatable(t)
    if mt == nil then
        mt = {}
        setmetatable(t, mt)
    end
    return mt
end

local function sets_of(t)
    local mt = getmetatable(t)
    return mt and mt.ikemen_sets
end

local function entrants_of(t)
    local mt = getmetatable(t)
    return mt and mt.ikemen_entrants
end

local function reindex(t)
    local s, e = {}, {}
    for _, set in ipairs(t.sets) do
        s[set.id] = set
    end
    for _, ent in ipairs(t.entrants) do
        e[ent.id] = ent
    end
    local mt = indexes(t)
    mt.ikemen_sets, mt.ikemen_entrants = s, e
end

-- ensure fills in the tables a stored record lacks (storage drops empty
-- ones) and builds the indexes.
local function ensure(t)
    t.entrants = type(t.entrants) == "table" and t.entrants or {}
    t.sets = type(t.sets) == "table" and t.sets or {}
    t.keep_apart = type(t.keep_apart) == "table" and t.keep_apart or {}
    t.admins = type(t.admins) == "table" and t.admins or {}
    t.drawn = type(t.drawn) == "table" and t.drawn or {}
    t.draws = type(t.draws) == "table" and t.draws or {}
    t.checkin = type(t.checkin) == "table" and t.checkin or {}
    t.options = type(t.options) == "table" and t.options or {}
    t.options.separation = type(t.options.separation) == "table" and t.options.separation or {}
    -- Phase 3's options, for a record made before them.
    if t.options.test_ai == nil then
        t.options.test_ai = false
    end
    if t.options.auto_no_show == nil then
        t.options.auto_no_show = false
    end
    if t.options.confirm_seconds == nil then
        t.options.confirm_seconds = M.CONFIRM_SECONDS
    end
    t.rules = type(t.rules) == "table" and t.rules or {}
    t.requests = type(t.requests) == "table" and t.requests or {}
    -- The schedule, for a record made before it: no start time and no
    -- check-in window.
    t.starts_at = tonumber(t.starts_at)
    t.checkin_minutes = tonumber(t.checkin_minutes) or 0
    -- The series, for a record made before series: none ("" is none too).
    if type(t.series) ~= "string" or t.series == "" then
        t.series = nil
    end
    -- A record from before set generations (or one such code changed
    -- since): its ready sets without one get theirs in the order of
    -- t.sets, so that a read and a later write agree.
    t.next_gen = tonumber(t.next_gen) or 1
    for _, s in ipairs(t.sets) do
        if s.status == "ready" and s.gen == nil then
            s.gen = t.next_gen
            t.next_gen = t.next_gen + 1
        end
    end
    reindex(t)
    return t
end

M.ensure = ensure

local function entrant(t, id)
    return entrants_of(t)[id]
end

local function find_set(t, id)
    return sets_of(t)[id]
end

function M.find_set(t, id)
    ensure(t)
    return find_set(t, id)
end

function M.find_entrant(t, id)
    ensure(t)
    return entrant(t, id)
end

-- index: the id -> set and id -> entrant maps of t that the last ensure
-- built (the core keeps them current as it adds and removes sets and
-- entrants), built now when t has none. find_set and find_entrant run
-- ensure on every call: a caller with many ids to look up runs ensure
-- once and uses these.
function M.index(t)
    if sets_of(t) == nil then
        ensure(t)
    end
    return sets_of(t), entrants_of(t)
end

local function add_set(t, s)
    t.sets[#t.sets + 1] = s
    sets_of(t)[s.id] = s
    return s
end

local function dropped(t, id)
    local e = entrant(t, id)
    return e ~= nil and e.dropped == true
end

-- The team and tag used: the organiser's entry wins over the player's
-- profile.
local function team_of(e)
    if e.team ~= nil and e.team ~= "" then
        return e.team
    end
    return e.profile_team or ""
end

local function tag_of(e)
    if e.tag ~= nil and e.tag ~= "" then
        return e.tag
    end
    return e.profile_tag or ""
end

M.team_of = team_of
M.tag_of = tag_of

-- ---------------------------------------------------------------------------
-- Options

local OPTION_KEYS = {
    grand_final_reset = true, pools = true, pool_size = true, advance = true, bracket = true,
    swiss_rounds = true, redraw = true, best_of = true, separation = true, seed = true,
    signup = true, pools_best_of = true, top_size = true, top_best_of = true,
    gf_best_of = true, hide_opponents = true, test_ai = true, confirm_seconds = true, auto_no_show = true,
}
-- The self sign-up modes: closed (organisers enter everyone), request
-- (players ask, organisers add them), open (players join at once).
M.SIGNUP = { closed = true, request = true, open = true }
-- How long one player's claim of an online set waits for the other's
-- before it counts (auto_confirm_single), by default; 0 turns it off.
M.CONFIRM_SECONDS = 180
-- The sizes of the top cut (0: none).
M.TOP_SIZES = { [0] = true, [4] = true, [8] = true, [16] = true, [32] = true, [64] = true }
local SEPARATION_KEYS = {
    team_until = true, region_until = true, top_apart = true, pool_until = true, keep_apart_until = true,
}
local SEPARATION_DEFAULTS = { team_until = 0, region_until = 0, top_apart = 0, pool_until = 2, keep_apart_until = 2 }

local function until_value(value, label, allow_zero)
    local n, err = whole(value, label, 0, 1024)
    if err then
        return nil, err
    end
    if n == nil then
        return nil
    end
    if n == 0 and allow_zero then
        return 0
    end
    if n < 2 or not is_pow2(n) then
        return nil, label .. " must be " .. (allow_zero and "0 (off) or " or "") ..
            "the number of players left, a power of two from 2 to 1024 (for example 8: not before the top 8)"
    end
    return n
end

M.until_value = until_value

-- normalize_options checks a format and its options, and returns the
-- options with every default filled in.
function M.normalize_options(format, options)
    if type(format) ~= "string" or not M.FORMATS[format] then
        return invalid("format must be single, double, pools or swiss")
    end
    if options == nil then
        options = {}
    end
    if type(options) ~= "table" then
        return invalid("options must be an object")
    end
    for k in pairs(options) do
        if type(k) ~= "string" or not OPTION_KEYS[k] then
            return invalid("unknown option " .. tostring(k))
        end
    end
    local o = {}
    local err
    if options.grand_final_reset == nil then
        o.grand_final_reset = true
    elseif type(options.grand_final_reset) == "boolean" then
        o.grand_final_reset = options.grand_final_reset
    else
        return invalid("grand_final_reset must be true or false")
    end
    o.pools, err = whole(options.pools, "pools", 2, 128)
    if err then
        return invalid(err)
    end
    o.pool_size, err = whole(options.pool_size, "pool_size", 3, 32)
    if err then
        return invalid(err)
    end
    o.pool_size = o.pool_size or 6
    o.advance, err = whole(options.advance, "advance", 1, 16)
    if err then
        return invalid(err)
    end
    o.advance = o.advance or 2
    o.bracket = options.bracket or "single"
    if o.bracket ~= "single" and o.bracket ~= "double" then
        return invalid("bracket must be single or double")
    end
    o.swiss_rounds, err = whole(options.swiss_rounds, "swiss_rounds", 1, 30)
    if err then
        return invalid(err)
    end
    if options.redraw == nil then
        o.redraw = false
    elseif type(options.redraw) == "boolean" then
        o.redraw = options.redraw
    else
        return invalid("redraw must be true or false")
    end
    if o.redraw and format == "pools" then
        return invalid("redraw works with single, double and swiss")
    end
    o.best_of, err = whole(options.best_of, "best_of", 1, 99)
    if err then
        return invalid(err)
    end
    if o.best_of and o.best_of % 2 == 0 then
        return invalid("best_of must be odd")
    end
    if options.signup == nil then
        o.signup = "closed"
    elseif type(options.signup) == "string" and M.SIGNUP[options.signup] then
        o.signup = options.signup
    else
        return invalid("signup must be closed, request or open")
    end
    o.pools_best_of, err = whole(options.pools_best_of, "pools_best_of", 1, 99)
    if err then
        return invalid(err)
    end
    if o.pools_best_of and o.pools_best_of % 2 == 0 then
        return invalid("pools_best_of must be odd")
    end
    if o.pools_best_of and format ~= "pools" then
        return invalid("pools_best_of works with the pools format only")
    end
    o.top_size, err = whole(options.top_size, "top_size", 0, 64)
    if err or (o.top_size ~= nil and not M.TOP_SIZES[o.top_size]) then
        return invalid("top_size must be 0 (off), 4, 8, 16, 32 or 64")
    end
    o.top_size = o.top_size or 0
    o.top_best_of, err = whole(options.top_best_of, "top_best_of", 1, 99)
    if err then
        return invalid(err)
    end
    if o.top_best_of and o.top_best_of % 2 == 0 then
        return invalid("top_best_of must be odd")
    end
    if o.top_best_of and o.top_size == 0 then
        return invalid("top_best_of needs top_size")
    end
    o.gf_best_of, err = whole(options.gf_best_of, "gf_best_of", 1, 99)
    if err then
        return invalid(err)
    end
    if o.gf_best_of and o.gf_best_of % 2 == 0 then
        return invalid("gf_best_of must be odd")
    end
    -- Single and double elimination, and the bracket after pools. Only a
    -- double-elimination bracket has grand finals (GF1, GF2).
    if o.gf_best_of and format == "swiss" then
        return invalid("gf_best_of needs a bracket")
    end
    for _, k in ipairs({ "hide_opponents", "test_ai", "auto_no_show" }) do
        if options[k] ~= nil and type(options[k]) ~= "boolean" then
            return invalid(k .. " must be true or false")
        end
    end
    -- hide_opponents stays nil when not given: it then follows redraw.
    o.hide_opponents = options.hide_opponents
    o.test_ai = options.test_ai == true
    o.auto_no_show = options.auto_no_show == true
    if options.confirm_seconds == nil then
        o.confirm_seconds = M.CONFIRM_SECONDS
    else
        o.confirm_seconds, err = whole(options.confirm_seconds, "confirm_seconds", 0, 3600)
        if err or o.confirm_seconds == nil or (o.confirm_seconds > 0 and o.confirm_seconds < 30) then
            return invalid("confirm_seconds must be 0 (off) or from 30 to 3600")
        end
    end
    if options.seed ~= nil then
        if type(options.seed) == "number" then
            o.seed, err = whole(options.seed, "seed", 0, 2147483646)
            if err then
                return invalid(err)
            end
        else
            o.seed, err = text_field(options.seed, "seed", 64)
            if err then
                return invalid(err)
            end
            if o.seed == "" then
                o.seed = nil
            end
        end
    end
    local sep = options.separation
    if sep == nil then
        sep = {}
    end
    if type(sep) ~= "table" then
        return invalid("separation must be an object")
    end
    for k in pairs(sep) do
        if type(k) ~= "string" or not SEPARATION_KEYS[k] then
            return invalid("unknown separation rule " .. tostring(k))
        end
    end
    o.separation = {}
    for _, k in ipairs({ "team_until", "region_until", "pool_until" }) do
        local v
        v, err = until_value(sep[k], k, true)
        if err then
            return invalid(err)
        end
        o.separation[k] = v or SEPARATION_DEFAULTS[k]
    end
    local v
    v, err = until_value(sep.keep_apart_until, "keep_apart_until", false)
    if err then
        return invalid(err)
    end
    o.separation.keep_apart_until = v or SEPARATION_DEFAULTS.keep_apart_until
    v, err = whole(sep.top_apart, "top_apart", 0, 64)
    if err then
        return invalid(err)
    end
    if v == 1 then
        return invalid("top_apart must be 0 (off) or from 2 to 64")
    end
    o.separation.top_apart = v or 0
    return o
end

-- ---------------------------------------------------------------------------
-- Tournaments and entrants

-- new makes a tournament: info has id, name, game, format, options,
-- rules_text, creator, created and max_entrants.
function M.new(info)
    if type(info) ~= "table" then
        return invalid("the tournament must be an object")
    end
    local name, err = text_field(info.name, "name", M.TITLE_CHARS, true)
    if err then
        return invalid(err)
    end
    local game
    game, err = text_field(info.game, "game", M.GAME_CHARS)
    if err then
        return invalid(err)
    end
    local rules_text
    rules_text, err = text_field(info.rules_text, "rules_text", M.RULES_TEXT_CHARS, false, M.RULES_TEXT_CHARS * 4)
    if err then
        return invalid(err)
    end
    local format = info.format or "single"
    local options, msg, kind = M.normalize_options(format, info.options)
    if not options then
        return nil, msg, kind
    end
    local t = {
        v = M.FORMAT_VERSION,
        id = tostring(info.id or ""),
        name = name,
        game = game,
        format = format,
        options = options,
        rules_text = rules_text,
        creator = tostring(info.creator or ""),
        created = info.created,
        state = "open",
        entrants = {},
        next_entrant = 0,
        keep_apart = {},
        admins = {},
        sets = {},
        drawn = {},
        draws = {},
        checkin = { open = false, used = false },
        next_gen = 1,
        rules = {},
        requests = {},
        max_entrants = math.min(tonumber(info.max_entrants) or M.MAX_ENTRANTS, M.MAX_ENTRANTS),
    }
    ensure(t)
    return t
end

-- The random seed of everything the tournament draws.
local function seed_text(t)
    if t.options.seed ~= nil then
        return tostring(t.options.seed)
    end
    return t.id
end

-- The draft (the bracket before it locks) must be placed again.
local function changed(t)
    t.draft_stale = true
end

local ENTRANT_KEYS = { name = true, tag = true, team = true, crew = true, region = true, seed = true,
    points = true, rating = true, user_id = true }

-- clean_entrant checks fields: in strict mode (organisers' own lists) an
-- unknown field is an error; imports ignore other columns. With partial,
-- only the fields given are checked, and "" or false clears a seed or
-- points. Returns the clean fields (absent ones absent) and a set of the
-- fields to clear.
local function clean_entrant(fields, strict, partial, edit)
    if type(fields) ~= "table" then
        return nil, "an entrant must be an object"
    end
    if strict then
        for k in pairs(fields) do
            if type(k) ~= "string" or not (ENTRANT_KEYS[k] or (edit and k == "id")) then
                return nil, "unknown entrant field " .. tostring(k)
            end
        end
    end
    local out, clear = {}, {}
    local err
    if not partial or fields.name ~= nil then
        out.name, err = text_field(fields.name, "name", M.NAME_CHARS, true)
        if err then
            return nil, err
        end
    end
    for _, f in ipairs({ { "tag", "tag", M.TAG_CHARS }, { "team", "team", M.TEAM_CHARS },
        { "crew", "team", M.TEAM_CHARS }, { "region", "region", M.REGION_CHARS } }) do
        local v = fields[f[1]]
        if v ~= nil then
            out[f[2]], err = text_field(v, f[1], f[3])
            if err then
                return nil, err
            end
        end
    end
    local seed_v = fields.seed
    if seed_v ~= nil then
        if partial and (seed_v == "" or seed_v == false) then
            clear.seed = true
        else
            out.seed, err = whole(seed_v, "seed", 1, M.SEED_MAX)
            if err then
                return nil, err
            end
        end
    end
    local points_v = fields.points
    if points_v == nil then
        points_v = fields.rating
    end
    if points_v ~= nil then
        if partial and (points_v == "" or points_v == false) then
            clear.points = true
        else
            out.points, err = number_field(points_v, "points", M.POINTS_MAX)
            if err then
                return nil, err
            end
        end
    end
    if fields.user_id ~= nil then
        local u = fields.user_id
        if u == false then
            u = ""
        end
        if type(u) ~= "string" or #u > 64 or (u ~= "" and not u:match("^[%w%-]+$")) then
            return nil, "user_id must be a Nakama user ID"
        end
        out.user_id = u
    end
    return out, clear
end

local function name_taken(t, name, except)
    local key = lower(name)
    for _, e in ipairs(t.entrants) do
        if e.id ~= except and lower(e.name) == key then
            return true
        end
    end
    return false
end

-- name_taken reports whether an entrant (other than except) has the name,
-- compared without regard to case.
function M.name_taken(t, name, except)
    ensure(t)
    return name_taken(t, name, except)
end

local function user_taken(t, user_id, except)
    if user_id == nil or user_id == "" then
        return false
    end
    for _, e in ipairs(t.entrants) do
        if e.id ~= except and e.user_id == user_id then
            return true
        end
    end
    return false
end

local function push_entrant(t, c)
    t.next_entrant = (tonumber(t.next_entrant) or 0) + 1
    local e = {
        id = "e" .. tostring(t.next_entrant),
        order = t.next_entrant,
        name = c.name,
        tag = c.tag or "",
        team = c.team or "",
        region = c.region or "",
        seed = c.seed,
        points = c.points,
        user_id = c.user_id or "",
    }
    t.entrants[#t.entrants + 1] = e
    entrants_of(t)[e.id] = e
    changed(t)
    return e
end

function M.add_entrant(t, fields, strict)
    ensure(t)
    if t.state ~= "open" then
        return state_err("entrants can be added only before the tournament starts")
    end
    if #t.entrants >= t.max_entrants then
        return invalid(string.format("a tournament has at most %d entrants", t.max_entrants))
    end
    local c, err = clean_entrant(fields, strict ~= false)
    if not c then
        return invalid(err)
    end
    if name_taken(t, c.name) then
        return invalid(string.format("an entrant is already named %q", c.name))
    end
    if user_taken(t, c.user_id) then
        return invalid("another entrant is already linked to that user")
    end
    return push_entrant(t, c)
end

-- The fields an organiser may change once the tournament has started.
local LATE_FIELDS = { name = true, tag = true, team = true, region = true, user_id = true }

function M.edit_entrant(t, id, fields)
    ensure(t)
    local e = entrant(t, id)
    if not e then
        return missing("no entrant " .. tostring(id))
    end
    local c, clear = clean_entrant(fields, true, true, true)
    if not c then
        return invalid(clear)
    end
    if t.state ~= "open" then
        for k in pairs(c) do
            if not LATE_FIELDS[k] then
                return state_err("only names, tags, teams, regions and linked users can change once the tournament has started")
            end
        end
        if next(clear) ~= nil then
            return state_err("seeds and points cannot change once the tournament has started")
        end
    end
    if c.name and name_taken(t, c.name, id) then
        return invalid(string.format("an entrant is already named %q", c.name))
    end
    if c.user_id and user_taken(t, c.user_id, id) then
        return invalid("another entrant is already linked to that user")
    end
    local relinked = c.user_id ~= nil and c.user_id ~= e.user_id
    for k, v in pairs(c) do
        e[k] = v
    end
    for k in pairs(clear) do
        e[k] = nil
    end
    if c.user_id ~= nil then
        -- A new link: what the old player checked in with does not carry over.
        e.checked_in = nil
        e.profile_tag = nil
        e.profile_team = nil
    end
    if relinked then
        -- self (the server's mark of a player's own sign-up, which they
        -- may leave) was the old account's.
        e.self = nil
    end
    if t.state == "open" then
        changed(t)
    end
    return e
end

function M.remove_entrant(t, id)
    ensure(t)
    if t.state ~= "open" then
        return state_err("entrants can be removed only before the tournament starts (disqualify them instead)")
    end
    local e = entrant(t, id)
    if not e then
        return missing("no entrant " .. tostring(id))
    end
    for i, x in ipairs(t.entrants) do
        if x == e then
            table.remove(t.entrants, i)
            break
        end
    end
    entrants_of(t)[id] = nil
    local kept = {}
    for _, p in ipairs(t.keep_apart) do
        if p.a ~= id and p.b ~= id then
            kept[#kept + 1] = p
        end
    end
    t.keep_apart = kept
    changed(t)
    return e
end

-- ---------------------------------------------------------------------------
-- Import: CSV with a header row, or JSON (a list of entrants, or an object
-- with an entrants list, as the export writes).

-- parse_csv reads RFC 4180 CSV (quotes, doubled quotes, CRLF or LF) into a
-- list of rows of fields.
function M.parse_csv(text)
    if type(text) ~= "string" then
        return nil, "the CSV must be text"
    end
    if #text > M.CSV_MAX_BYTES then
        return nil, "the CSV is too large"
    end
    local rows, row, field = {}, {}, {}
    local i, n = 1, #text
    local quoted, line, quote_line, row_line = false, 1, 1, 1
    -- A UTF-8 byte order mark.
    if text:sub(1, 3) == "\239\187\191" then
        i = 4
    end
    local function end_field()
        row[#row + 1] = table.concat(field)
        field = {}
    end
    local function end_row()
        end_field()
        rows[#rows + 1] = { fields = row, line = row_line }
        row = {}
    end
    while i <= n do
        local c = text:sub(i, i)
        if quoted then
            if c == '"' then
                if text:sub(i + 1, i + 1) == '"' then
                    field[#field + 1] = '"'
                    i = i + 1
                else
                    quoted = false
                end
            else
                if c == "\n" then
                    line = line + 1
                end
                field[#field + 1] = c
            end
        elseif c == '"' then
            if #field > 0 then
                return nil, string.format("line %d: a quote inside a field that does not start with one", line)
            end
            quoted = true
            quote_line = line
        elseif c == "," then
            end_field()
        elseif c == "\r" and text:sub(i + 1, i + 1) == "\n" then
            end_row()
            line = line + 1
            row_line = line
            i = i + 1
        elseif c == "\n" or c == "\r" then
            end_row()
            line = line + 1
            row_line = line
        else
            field[#field + 1] = c
        end
        i = i + 1
    end
    if quoted then
        return nil, string.format("line %d: a quoted field does not end", quote_line)
    end
    if #field > 0 or #row > 0 then
        end_row()
    end
    -- Leave out empty lines.
    local out = {}
    for _, r in ipairs(rows) do
        if not (#r.fields == 1 and r.fields[1] == "") then
            out[#out + 1] = r
        end
    end
    return out
end

-- A cell the export protected from spreadsheet formulas ('=..., '+..., ...).
local function unprotect(v)
    if type(v) == "string" and v:match("^'[=+%-@]") then
        return v:sub(2)
    end
    return v
end

local CSV_COLUMNS = { name = "name", tag = "tag", team = "team", crew = "team", region = "region",
    seed = "seed", points = "points", rating = "points" }

-- import_rows reads entrants from text (CSV) or a decoded JSON value.
function M.import_rows(kind, value)
    local list = {}
    if kind == "csv" then
        local rows, err = M.parse_csv(value)
        if not rows then
            return nil, err
        end
        if #rows == 0 then
            return nil, "the CSV has no header row"
        end
        local cols, has_name = {}, false
        for i, h in ipairs(rows[1].fields) do
            local key = CSV_COLUMNS[lower(trim(h))]
            if key then
                cols[i] = key
                has_name = has_name or key == "name"
            end
        end
        if not has_name then
            return nil, "the CSV header has no name column"
        end
        for r = 2, #rows do
            local fields = {}
            for i, v in ipairs(rows[r].fields) do
                if cols[i] then
                    fields[cols[i]] = unprotect(v)
                end
            end
            list[#list + 1] = { fields = fields, where = string.format("line %d", rows[r].line) }
        end
    elseif kind == "json" then
        local entries = value
        if type(entries) == "table" and type(entries.entrants) == "table" then
            entries = entries.entrants
        end
        if type(entries) ~= "table" then
            return nil, "the JSON must be a list of entrants, or an object with an entrants list"
        end
        for i, x in ipairs(entries) do
            if type(x) ~= "table" then
                return nil, string.format("entrant %d is not an object", i)
            end
            local fields = {}
            for k, v in pairs(x) do
                if type(k) == "string" and CSV_COLUMNS[k] then
                    fields[CSV_COLUMNS[k]] = v
                end
            end
            list[#list + 1] = { fields = fields, where = string.format("entrant %d", i) }
        end
    else
        return nil, "import must be csv or json"
    end
    return list
end

-- import adds the entrants of a CSV text or a JSON value, all or none.
-- replace removes the current entrants first.
function M.import(t, kind, value, replace)
    ensure(t)
    if t.state ~= "open" then
        return state_err("entrants can be imported only before the tournament starts")
    end
    local list, err = M.import_rows(kind, value)
    if not list then
        return invalid(err)
    end
    local keep = replace and {} or t.entrants
    if #keep + #list > t.max_entrants then
        return invalid(string.format("a tournament has at most %d entrants", t.max_entrants))
    end
    local names = {}
    for _, e in ipairs(keep) do
        names[lower(e.name)] = true
    end
    local clean = {}
    for _, item in ipairs(list) do
        local c, msg = clean_entrant(item.fields, false)
        if not c then
            return invalid(item.where .. ": " .. msg)
        end
        if names[lower(c.name)] then
            return invalid(string.format("%s: an entrant is already named %q", item.where, c.name))
        end
        names[lower(c.name)] = true
        clean[#clean + 1] = c
    end
    if replace then
        t.entrants = {}
        t.keep_apart = {}
        reindex(t)
    end
    for _, c in ipairs(clean) do
        push_entrant(t, c)
    end
    changed(t)
    return #clean
end

-- set_keep_apart replaces the organiser's keep-apart pairs: a list of
-- {a, b, until} (entrant ids; until optional, players left).
function M.set_keep_apart(t, list)
    ensure(t)
    if t.state ~= "open" then
        return state_err("keep-apart pairs can change only before the tournament starts")
    end
    if type(list) ~= "table" then
        return invalid("keep_apart must be a list of {a, b, until}")
    end
    if #list > M.MAX_KEEP_APART then
        return invalid(string.format("at most %d keep-apart pairs", M.MAX_KEEP_APART))
    end
    local out, seen = {}, {}
    for i, p in ipairs(list) do
        if type(p) ~= "table" then
            return invalid(string.format("keep_apart %d is not an object", i))
        end
        local a, b = p.a, p.b
        if type(a) ~= "string" or not entrant(t, a) or type(b) ~= "string" or not entrant(t, b) then
            return invalid(string.format("keep_apart %d: a and b must be entrant ids", i))
        end
        if a == b then
            return invalid(string.format("keep_apart %d: an entrant cannot be kept apart from themselves", i))
        end
        local u, err = until_value(p["until"], "until", false)
        if err then
            return invalid(string.format("keep_apart %d: %s", i, err))
        end
        local key = a < b and (a .. "|" .. b) or (b .. "|" .. a)
        if not seen[key] then
            seen[key] = true
            out[#out + 1] = { a = a, b = b, ["until"] = u }
        end
    end
    t.keep_apart = out
    changed(t)
    return out
end

function M.set_options(t, format, options)
    ensure(t)
    if t.state ~= "open" then
        return state_err("the format and options can change only before the tournament starts")
    end
    local o, msg, kind = M.normalize_options(format or t.format, options)
    if not o then
        return nil, msg, kind
    end
    t.format = format or t.format
    t.options = o
    changed(t)
    return o
end

-- checkin checks an entrant in, with the player's profile tag and team
-- (kept apart from the organiser's, which win). A tag or team left out
-- (nil) keeps the one given before; "" clears it.
function M.checkin(t, id, profile)
    ensure(t)
    local e = entrant(t, id)
    if not e then
        return missing("no entrant " .. tostring(id))
    end
    if t.state ~= "open" then
        return state_err("check-in is over: the tournament has started")
    end
    if e.dropped then
        return state_err("that entrant is disqualified")
    end
    profile = type(profile) == "table" and profile or {}
    local tag, err = text_field(profile.tag, "tag", M.TAG_CHARS)
    if err then
        return invalid(err)
    end
    local team
    team, err = text_field(profile.team, "team", M.TEAM_CHARS)
    if err then
        return invalid(err)
    end
    local old_team = team_of(e)
    e.checked_in = true
    if profile.tag ~= nil then
        e.profile_tag = tag ~= "" and tag or nil
    end
    if profile.team ~= nil then
        e.profile_team = team ~= "" and team or nil
    end
    -- A new profile team can change the separation; the bracket is placed
    -- again unless the organiser has moved players by hand.
    if team_of(e) ~= old_team and (not t.draft or (t.draft.moves or 0) == 0) then
        changed(t)
    end
    return e
end

-- ---------------------------------------------------------------------------
-- The start time and the check-in window

-- set_schedule sets t's start time and check-in window, as asked at n (the
-- server's time, whole seconds), before the tournament starts. starts_at
-- nil keeps the start time; false or 0 takes it off, and the window with
-- it; a time is whole seconds since 1970 (UTC), from SCHEDULE_SLACK
-- seconds ago to days days ahead (the time t has already is taken as it
-- is, even once it has passed, so a client can send its schedule back
-- unchanged; a time further back is refused as in the past).
-- checkin_minutes nil keeps the window; otherwise it is 0 (no
-- window) to CHECKIN_MINUTES_MAX, and a window needs a start time. Nothing
-- starts by itself at the start time: the window only opens check-in. A
-- new start time arms the window again (window_due). Returns true, or nil,
-- a message and a kind with t unchanged.
function M.set_schedule(t, starts_at, checkin_minutes, n, days)
    if starts_at == nil and checkin_minutes == nil then
        return true
    end
    if t.state ~= "open" then
        return state_err("the start time can change only before the tournament starts")
    end
    local at = tonumber(t.starts_at)
    if starts_at == false or starts_at == 0 then
        at = nil
    elseif starts_at ~= nil then
        if type(starts_at) ~= "number" or starts_at ~= starts_at or starts_at ~= math.floor(starts_at) then
            return invalid("starts_at must be whole seconds since 1970 (UTC), or 0 for no start time")
        end
        if starts_at ~= at and starts_at < n - M.SCHEDULE_SLACK then
            return invalid(string.format("starts_at is in the past: it must be within the next %d days", days))
        end
        if starts_at ~= at and starts_at > n + days * 86400 then
            return invalid(string.format("starts_at must be within the next %d days", days))
        end
        at = starts_at
    end
    local minutes = tonumber(t.checkin_minutes) or 0
    if checkin_minutes ~= nil then
        local v, err = whole(checkin_minutes, "checkin_minutes", 0, M.CHECKIN_MINUTES_MAX)
        if v == nil then
            return invalid(err or string.format("checkin_minutes must be a whole number from 0 to %d",
                M.CHECKIN_MINUTES_MAX))
        end
        minutes = v
    elseif at == nil then
        minutes = 0
    end
    if minutes > 0 and at == nil then
        return invalid("checkin_minutes needs a start time")
    end
    t.starts_at = at
    t.checkin_minutes = minutes
    return true
end

-- window_due reports whether t's check-in window should open at n: t is
-- open, has a start time and a window, n is checkin_minutes or less before
-- the start time (or after it), and the window has not opened for this
-- start time yet (checkin.auto_at, which apply_window sets, is another
-- time). Once it has opened, the organisers' own close or off stands.
function M.window_due(t, n)
    local at = tonumber(t.starts_at)
    local minutes = tonumber(t.checkin_minutes) or 0
    local c = type(t.checkin) == "table" and t.checkin or {}
    return t.state == "open" and at ~= nil and minutes > 0 and type(n) == "number" and tonumber(c.auto_at) ~= at
        and n >= at - 60 * minutes
end

-- apply_window opens t's check-in window (when window_due): check-in opens,
-- and is used (the start leaves out who did not check in), unless it is
-- open already, and checkin.auto_at notes the start time it opened for.
function M.apply_window(t, n)
    t.checkin = type(t.checkin) == "table" and t.checkin or {}
    if not t.checkin.open then
        t.checkin.open = true
        t.checkin.used = true
    end
    t.checkin.auto_at = t.starts_at
end

-- ---------------------------------------------------------------------------
-- Seeding and placement

-- The entrants placed in a draft: those not disqualified and, at the start
-- of a tournament whose check-in was used, checked in.
local function active_ids(t, at_start)
    local out = {}
    for _, e in ipairs(t.entrants) do
        if not e.dropped and not (at_start and t.checkin.used and not e.checked_in) then
            out[#out + 1] = e
        end
    end
    return out
end

-- seed_order: the organiser's seeds first (lowest first), then points
-- (highest first), then entry order.
local function seed_order(list)
    local sorted = {}
    for i, e in ipairs(list) do
        sorted[i] = e
    end
    table.sort(sorted, function(x, y)
        if (x.seed ~= nil) ~= (y.seed ~= nil) then
            return x.seed ~= nil
        end
        if x.seed ~= nil and x.seed ~= y.seed then
            return x.seed < y.seed
        end
        if (x.points ~= nil) ~= (y.points ~= nil) then
            return x.points ~= nil
        end
        if x.points ~= nil and x.points ~= y.points then
            return x.points > y.points
        end
        return x.order < y.order
    end)
    local ids = {}
    for i, e in ipairs(sorted) do
        ids[i] = e.id
    end
    return ids
end

function M.seed_order(t)
    ensure(t)
    return seed_order(active_ids(t, false))
end

-- bracket_order: the seed at each position of a standard bracket of size
-- (a power of two): 1, 8, 4, 5, 2, 7, 3, 6 for 8.
function M.bracket_order(size)
    local order = { 1 }
    local n = 1
    while n < size do
        n = n * 2
        local nxt = {}
        for _, s in ipairs(order) do
            nxt[#nxt + 1] = s
            nxt[#nxt + 1] = n + 1 - s
        end
        order = nxt
    end
    return order
end

-- The seed tier of a seed: 1, 2, then 3-4, 5-8, 9-16 and so on. Swapping
-- two seeds of a tier keeps the bracket balanced.
local function tier_of_seed(s)
    if s <= 2 then
        return s
    end
    local tier, hi = 3, 4
    while s > hi do
        hi = hi * 2
        tier = tier + 1
    end
    return tier
end

M.tier_of_seed = tier_of_seed

-- The round in which bracket positions i and j (from 0) can first meet.
local function meet_round(i, j)
    local r = 1
    while math.floor(i / 2) ~= math.floor(j / 2) do
        i = math.floor(i / 2)
        j = math.floor(j / 2)
        r = r + 1
    end
    return r
end

M.meet_round = meet_round

-- The separation constraints between the entrants of ids: {x, y, rule,
-- prio, left} (left: they may not meet while more than left players are
-- left). pool_of names each entrant's pool in a bracket after pools.
local function build_constraints(t, ids, pool_of)
    local sep = t.options.separation
    local in_list = {}
    for _, id in ipairs(ids) do
        in_list[id] = true
    end
    local list = {}
    -- The largest group each rule keeps apart, and its left: a group
    -- larger than the places it must spread over cannot be kept apart.
    local groups_of = {}
    local forced = {}
    local function add(x, y, rule, left)
        if x ~= y and left and left > 0 then
            list[#list + 1] = { x = x, y = y, rule = rule, prio = PRIO[rule], left = left }
        end
    end
    local function group_size(rule, n, left)
        if left and left > 0 and n >= 2 then
            local g = groups_of[PRIO[rule]]
            if not g or n > g.size then
                groups_of[PRIO[rule]] = { size = n, left = left }
            end
        end
    end
    for _, p in ipairs(t.keep_apart) do
        if in_list[p.a] and in_list[p.b] then
            add(p.a, p.b, "keep_apart", p["until"] or sep.keep_apart_until)
        end
    end
    local top = sep.top_apart or 0
    if top >= 2 then
        local n = math.min(top, #ids)
        local sections = pow2_at_most(top)
        group_size("top_seeds", n, sections)
        for i = 1, n do
            for j = i + 1, n do
                add(ids[i], ids[j], "top_seeds", sections)
            end
        end
    end
    local function groups(key_of, rule, left)
        if not left or left <= 0 then
            return
        end
        local by, keys = {}, {}
        for _, id in ipairs(ids) do
            local k = key_of(id)
            if k ~= nil and k ~= "" then
                if not by[k] then
                    by[k] = {}
                    keys[#keys + 1] = k
                end
                table.insert(by[k], id)
            end
        end
        local total = 0
        for _, k in ipairs(keys) do
            total = total + #by[k] * (#by[k] - 1) / 2
        end
        -- A rule with more pairs than the server can look at in one request
        -- is relaxed at once (only a sample of its pairs is kept, for the
        -- report).
        local sample = #list + total > M.MAX_CONSTRAINTS
        if sample then
            forced[PRIO[rule]] = true
        end
        local kept = 0
        for _, k in ipairs(keys) do
            local g = by[k]
            group_size(rule, #g, left)
            for i = 1, #g do
                for j = i + 1, #g do
                    if not sample or kept < 50 then
                        add(g[i], g[j], rule, left)
                        kept = kept + 1
                    end
                end
            end
        end
    end
    if pool_of then
        groups(function(id) return pool_of[id] and tostring(pool_of[id]) or nil end, "same_pool", sep.pool_until)
    end
    groups(function(id)
        local e = entrant(t, id)
        return e and lower(team_of(e)) or nil
    end, "same_team", sep.team_until)
    groups(function(id)
        local e = entrant(t, id)
        return e and lower(e.region) or nil
    end, "same_region", sep.region_until)
    list.groups = groups_of
    list.forced = forced
    return list
end

-- optimize swaps entrants between positions of the same tier until no
-- constraint is broken, relaxing the lowest-priority rule still broken
-- when no single swap helps. pos maps each id to a position, tier_at a
-- position to its tier, viol(c, pa, pb) tells whether c is broken with
-- its players at pa and pb, and capacity(left) how many players of one
-- group a rule with that left can keep apart (a rule with a larger group
-- is relaxed at once). Returns the relaxed rules: {rule, pairs}, with
-- too_many when the rule had more pairs than M.MAX_CONSTRAINTS (pairs is
-- then only a sample).
M.OPTIMIZE_BUDGET = 3000000

local function optimize(ids, ranks, pos, tier_at, constraints, viol, capacity)
    local nrules = #M.RULES
    local adj = {}
    for _, id in ipairs(ids) do
        adj[id] = {}
    end
    for _, c in ipairs(constraints) do
        if adj[c.x] then
            table.insert(adj[c.x], c)
        end
        if adj[c.y] then
            table.insert(adj[c.y], c)
        end
    end
    local tiers = {}
    for _, id in ipairs(ids) do
        local k = tier_at(pos[id])
        if not tiers[k] then
            tiers[k] = {}
        end
        table.insert(tiers[k], id)
    end
    local active = {}
    for i = 1, nrules do
        active[i] = true
    end
    local relaxed = {}
    for p = nrules, 1, -1 do
        local g = constraints.groups and constraints.groups[p]
        if (capacity and g and g.size > capacity(g.left)) or (constraints.forced and constraints.forced[p]) then
            active[p] = false
            relaxed[#relaxed + 1] = p
        end
    end
    -- The work done (constraints looked at), held to a budget so that a
    -- request never runs long (about two seconds for 256 entrants with
    -- team and region rules): past it, the rules still broken are relaxed.
    local work = 0
    local function delta(e, z)
        local d = {}
        for i = 1, nrules do
            d[i] = 0
        end
        local pe, pz = pos[e], pos[z]
        work = work + #adj[e] + #adj[z]
        for _, c in ipairs(adj[e]) do
            if active[c.prio] then
                local o = c.x == e and c.y or c.x
                if o ~= z then
                    local po = pos[o]
                    d[c.prio] = d[c.prio] + (viol(c, pz, po) and 1 or 0) - (viol(c, pe, po) and 1 or 0)
                end
            end
        end
        for _, c in ipairs(adj[z]) do
            if active[c.prio] then
                local o = c.x == z and c.y or c.x
                if o ~= e then
                    local po = pos[o]
                    d[c.prio] = d[c.prio] + (viol(c, pe, po) and 1 or 0) - (viol(c, pz, po) and 1 or 0)
                end
            end
        end
        return d
    end
    local function cmp(a, b)
        for i = 1, nrules do
            if a[i] ~= b[i] then
                return a[i] < b[i] and -1 or 1
            end
        end
        return 0
    end
    local zero = {}
    for i = 1, nrules do
        zero[i] = 0
    end
    local function broken_order(a, b)
        if a.prio ~= b.prio then
            return a.prio < b.prio
        end
        local la, lb = math.max(ranks[a.x], ranks[a.y]), math.max(ranks[b.x], ranks[b.y])
        if la ~= lb then
            return la < lb
        end
        local sa, sb = math.min(ranks[a.x], ranks[a.y]), math.min(ranks[b.x], ranks[b.y])
        return sa < sb
    end
    -- Which constraints are broken, kept up to date as players move: a swap
    -- changes only the constraints of the two players swapped.
    for k, c in ipairs(constraints) do
        c.k = k
    end
    local broken = {}
    for k, c in ipairs(constraints) do
        broken[k] = viol(c, pos[c.x], pos[c.y]) or nil
    end
    work = work + #constraints
    local function recheck(e)
        for _, c in ipairs(adj[e]) do
            broken[c.k] = viol(c, pos[c.x], pos[c.y]) or nil
        end
        work = work + #adj[e]
    end
    -- The first few broken constraints in broken_order, without sorting
    -- them all.
    local function first_broken(count)
        local found = {}
        for k, c in ipairs(constraints) do
            if broken[k] and active[c.prio] then
                if #found < count then
                    found[#found + 1] = c
                    table.sort(found, broken_order)
                elseif broken_order(c, found[#found]) then
                    found[#found] = c
                    table.sort(found, broken_order)
                end
            end
        end
        work = work + math.floor(#constraints / 8)
        return found
    end
    for _ = 1, 10 * #ids + 50 do
        local found = first_broken(8)
        if #found == 0 then
            break
        end
        if work > M.OPTIMIZE_BUDGET then
            local all = {}
            for k, c in ipairs(constraints) do
                if broken[k] and active[c.prio] then
                    all[#all + 1] = c
                end
            end
            for p = nrules, 1, -1 do
                for _, c in ipairs(all) do
                    if c.prio == p and active[p] then
                        active[p] = false
                        relaxed[#relaxed + 1] = p
                    end
                end
            end
            break
        end
        local improved = false
        for vi = 1, math.min(#found, 8) do
            local c = found[vi]
            -- (gopher-lua, like Nakama's runtime, gets a, b = b, a wrong for
            -- locals: no swaps of locals in this file.)
            local low, high = c.x, c.y
            if ranks[c.x] < ranks[c.y] then
                low = c.y
                high = c.x
            end
            for _, e in ipairs({ low, high }) do
                local best, bestd, bestdist
                for _, z in ipairs(tiers[tier_at(pos[e])]) do
                    if z ~= e then
                        local d = delta(e, z)
                        if cmp(d, zero) < 0 then
                            local dist = math.abs(ranks[z] - ranks[e])
                            local better = best == nil
                            if not better then
                                local k = cmp(d, bestd)
                                better = k < 0 or (k == 0 and (dist < bestdist or (dist == bestdist and ranks[z] < ranks[best])))
                            end
                            if better then
                                best, bestd, bestdist = z, d, dist
                            end
                        end
                    end
                end
                if best then
                    pos[e], pos[best] = pos[best], pos[e]
                    recheck(e)
                    recheck(best)
                    improved = true
                    break
                end
            end
            if improved then
                break
            end
        end
        if not improved then
            -- No single swap helps: give up the lowest-priority rule still
            -- broken.
            local worst = 0
            for k, c in ipairs(constraints) do
                if broken[k] and active[c.prio] and c.prio > worst then
                    worst = c.prio
                end
            end
            active[worst] = false
            relaxed[#relaxed + 1] = worst
        end
    end
    local report = {}
    for _, p in ipairs(relaxed) do
        local pairs_ = {}
        for _, c in ipairs(constraints) do
            if c.prio == p and viol(c, pos[c.x], pos[c.y]) and #pairs_ < 50 then
                pairs_[#pairs_ + 1] = { c.x, c.y }
            end
        end
        if constraints.forced and constraints.forced[p] then
            report[#report + 1] = { rule = M.RULES[p], pairs = pairs_, too_many = true }
        elseif #pairs_ > 0 then
            report[#report + 1] = { rule = M.RULES[p], pairs = pairs_ }
        end
    end
    return report
end

-- In a bracket of size, two players meet while more than left players are
-- left exactly when they are in the same block of size / left positions
-- (a power of two): the same test as meet_round's, without its loop.
local function bracket_viol(size)
    local floor = math.floor
    return function(c, pa, pb)
        local block = size / c.left
        if block < 2 then
            return false
        end
        return floor(pa / block) == floor(pb / block)
    end
end

-- place_bracket places ids (in seed order) in a standard bracket and
-- applies the separation rules. Returns the slots (an entrant id, or ""
-- for a bye, at each position) and the relaxed rules.
local function place_bracket(t, ids, pool_of)
    local size = pow2_at_least(#ids)
    local order = M.bracket_order(size)
    local seed_pos, tier_at_pos = {}, {}
    for p, s in ipairs(order) do
        seed_pos[s] = p - 1
        tier_at_pos[p - 1] = tier_of_seed(s)
    end
    local pos, ranks = {}, {}
    for i, id in ipairs(ids) do
        pos[id] = seed_pos[i]
        ranks[id] = i
    end
    local constraints = build_constraints(t, ids, pool_of)
    local relaxed = optimize(ids, ranks, pos, function(p) return tier_at_pos[p] end, constraints, bracket_viol(size),
        function(left) return left end)
    local slots = {}
    for i = 1, size do
        slots[i] = ""
    end
    for _, id in ipairs(ids) do
        slots[pos[id] + 1] = id
    end
    return slots, relaxed
end

-- The number of pools for n entrants, or nil and a message.
local function pool_count(t, n)
    local o = t.options
    local np = o.pools or math.max(2, math.ceil(n / o.pool_size))
    if np * 2 > n then
        return nil, string.format("%d pools need at least %d entrants (there are %d)", np, np * 2, n)
    end
    local smallest = math.floor(n / np)
    if o.advance >= smallest then
        return nil, string.format("each pool advances %d, so every pool needs more than %d entrants (the smallest has %d)",
            o.advance, o.advance, smallest)
    end
    return np
end

-- place_pools snake-seeds ids into pools and applies the separation rules
-- (every rule keeps its players in different pools; the top seeds too).
local function place_pools(t, ids, np)
    local pos, ranks = {}, {}
    for i, id in ipairs(ids) do
        local row = math.floor((i - 1) / np)
        local k = (i - 1) % np
        local pool = (row % 2 == 0) and k or (np - 1 - k)
        pos[id] = row * np + pool
        ranks[id] = i
    end
    local constraints = build_constraints(t, ids, nil)
    local relaxed = optimize(ids, ranks, pos, function(p) return math.floor(p / np) end, constraints,
        function(_, pa, pb) return pa % np == pb % np end, function() return np end)
    local pools = {}
    for p = 1, np do
        pools[p] = {}
    end
    local placed = {}
    for _, id in ipairs(ids) do
        placed[#placed + 1] = id
    end
    table.sort(placed, function(a, b) return pos[a] < pos[b] end)
    for _, id in ipairs(placed) do
        table.insert(pools[pos[id] % np + 1], id)
    end
    return pools, relaxed
end

-- place computes the draft: the bracket (or pools, or the Swiss order) the
-- tournament will start with. Manual moves made before are dropped.
function M.place(t, at_start)
    ensure(t)
    if t.state ~= "open" then
        return state_err("the bracket is locked: the tournament has started")
    end
    local list = active_ids(t, at_start)
    if #list < 2 then
        return invalid("a tournament needs at least 2 entrants")
    end
    local ids = seed_order(list)
    local draft = { order = ids, moves = 0 }
    if t.format == "single" or t.format == "double" then
        draft.kind = "bracket"
        draft.slots, draft.relaxed = place_bracket(t, ids, nil)
        draft.size = #draft.slots
    elseif t.format == "pools" then
        local np, err = pool_count(t, #ids)
        if not np then
            return invalid(err)
        end
        draft.kind = "pools"
        draft.pools, draft.relaxed = place_pools(t, ids, np)
    else
        local rounds = t.options.swiss_rounds or log2(pow2_at_least(#ids))
        local most = #ids - 1 + (#ids % 2)
        if rounds > most then
            return invalid(string.format("%d entrants can play at most %d Swiss rounds", #ids, most))
        end
        draft.kind = "swiss"
        draft.rounds = rounds
        draft.relaxed = {}
    end
    t.draft = draft
    t.draft_stale = nil
    t.draft_error = nil
    return draft
end

-- refresh places the draft again after a change (when it can), and returns
-- a note when manual moves were dropped.
function M.refresh(t)
    ensure(t)
    if t.state ~= "open" or not t.draft_stale then
        return nil
    end
    local moves = t.draft and t.draft.moves or 0
    local draft, err = M.place(t)
    if not draft then
        t.draft = nil
        t.draft_error = err
        t.draft_stale = nil
    end
    if moves > 0 then
        return string.format("the bracket was placed again: %d manual move(s) dropped", moves)
    end
    return nil
end

-- The positions of the draft's entrants, and how constraints break there.
local function draft_layout(t)
    local d = t.draft
    local ranks = {}
    for i, id in ipairs(d.order) do
        ranks[id] = i
    end
    if d.kind == "bracket" then
        local pos, ids = {}, {}
        for i, id in ipairs(d.slots) do
            if id ~= "" then
                pos[id] = i - 1
                ids[#ids + 1] = id
            end
        end
        return ids, pos, bracket_viol(d.size)
    elseif d.kind == "pools" then
        local pos, ids = {}, {}
        local np = #d.pools
        for p, members in ipairs(d.pools) do
            for row, id in ipairs(members) do
                pos[id] = (row - 1) * np + (p - 1)
                ids[#ids + 1] = id
            end
        end
        return ids, pos, function(_, pa, pb) return pa % np == pb % np end
    end
    return {}, {}, nil
end

-- check lists the separation rules the draft breaks: {rule, pairs}.
function M.check(t)
    ensure(t)
    if not t.draft then
        return {}
    end
    local ids, pos, viol = draft_layout(t)
    if not viol then
        return {}
    end
    local out, by = {}, {}
    local constraints = build_constraints(t, t.draft.order, nil)
    for p in pairs(constraints.forced) do
        by[M.RULES[p]] = { rule = M.RULES[p], pairs = {}, too_many = true }
        out[#out + 1] = by[M.RULES[p]]
    end
    for _, c in ipairs(constraints) do
        if pos[c.x] and pos[c.y] and viol(c, pos[c.x], pos[c.y]) then
            if not by[c.rule] then
                by[c.rule] = { rule = c.rule, pairs = {} }
                out[#out + 1] = by[c.rule]
            end
            if #by[c.rule].pairs < 50 then
                table.insert(by[c.rule].pairs, { c.x, c.y })
            end
        end
    end
    table.sort(out, function(a, b) return PRIO[a.rule] < PRIO[b.rule] end)
    return out
end

-- swap moves two entrants into each other's places in the draft (bracket
-- positions, pools, or the Swiss order), before the bracket locks.
function M.swap(t, a, b)
    ensure(t)
    if t.state ~= "open" then
        return state_err("the bracket is locked: the tournament has started")
    end
    if t.draft_stale or not t.draft then
        local ok, err, kind = M.place(t)
        if not ok then
            return nil, err, kind
        end
    end
    if a == b then
        return invalid("swap needs two different entrants")
    end
    local d = t.draft
    local function swap_in(list)
        local ia, ib
        for i, id in ipairs(list) do
            if id == a then
                ia = i
            elseif id == b then
                ib = i
            end
        end
        return ia, ib
    end
    if d.kind == "bracket" or d.kind == "swiss" then
        local list = d.kind == "bracket" and d.slots or d.order
        local ia, ib = swap_in(list)
        if not ia or not ib then
            return missing("both entrants must be in the bracket")
        end
        list[ia], list[ib] = list[ib], list[ia]
    else
        local pa, ia, pb, ib
        for p, members in ipairs(d.pools) do
            for i, id in ipairs(members) do
                if id == a then
                    pa, ia = p, i
                elseif id == b then
                    pb, ib = p, i
                end
            end
        end
        if not pa or not pb then
            return missing("both entrants must be in the pools")
        end
        d.pools[pa][ia], d.pools[pb][ib] = b, a
    end
    d.moves = (d.moves or 0) + 1
    return M.check(t)
end

-- ---------------------------------------------------------------------------
-- Sets
--
-- A set: id, phase (pools, bracket or swiss), bracket (W, L or GF; P in
-- pools, S in Swiss), round, match, pool, a and b (entrant ids; a_dead or
-- b_dead when nobody will come to that slot), status (pending, ready, done
-- or dead), winner, loser, kind (played, dq, no_show or bye), auto (a
-- result the server made: a bye or a disqualified player's forfeit),
-- scores ({a's, b's}), next and next_slot (where the winner goes),
-- loser_next and loser_slot (where the loser goes, in double elimination),
-- reset_next (the grand final's reset), group and group_slots (the slots a
-- redraw shuffles), claims and disputed (players' claims), by.

local function set_obj(id, phase, bracket, round, match)
    return { id = id, phase = phase, bracket = bracket, round = round, match = match, status = "pending" }
end

-- fill puts an entrant (or false: nobody) in a slot.
local function fill(s, slot, id)
    if id then
        s[slot] = id
        s[slot .. "_dead"] = nil
    else
        s[slot] = nil
        s[slot .. "_dead"] = true
    end
end

-- The losers' rounds of a double-elimination bracket of size: the number
-- of sets of losers' round x.
local function losers_count(size, x)
    return size / 2 ^ (math.floor((x + 1) / 2) + 1)
end

-- build_bracket adds the sets of a single or double elimination bracket
-- from its first-round slots.
local function build_bracket(t, slots, double, phase)
    local size = #slots
    local R = log2(size)
    local redraw = t.options.redraw
    -- The top cut: the rounds with at most top/2 sets (single elimination)
    -- or top/4 sets a side (double elimination), and the grand finals. It
    -- is part of the bracket's shape: byes and redraws never change it.
    local top = tonumber(t.options.top_size) or 0
    local top_sets = double and top / 4 or top / 2
    for r = 1, R do
        local count = size / 2 ^ r
        for m = 1, count do
            local s = set_obj("W" .. r .. "-" .. m, phase, "W", r, m)
            if top > 0 and count <= top_sets then
                s.top = true
            end
            if r < R then
                s.next = "W" .. (r + 1) .. "-" .. math.ceil(m / 2)
                s.next_slot = (m % 2 == 1) and "a" or "b"
            elseif double then
                s.next = "GF1"
                s.next_slot = "a"
            end
            if r == 1 then
                fill(s, "a", slots[2 * m - 1] ~= "" and slots[2 * m - 1] or false)
                fill(s, "b", slots[2 * m] ~= "" and slots[2 * m] or false)
            elseif redraw then
                s.group = "W" .. r
                s.group_slots = "ab"
            end
            add_set(t, s)
        end
    end
    if not double then
        return
    end
    local LR = 2 * R - 2
    for x = 1, LR do
        local count = losers_count(size, x)
        for m = 1, count do
            local s = set_obj("L" .. x .. "-" .. m, phase, "L", x, m)
            if top > 0 and count <= top_sets then
                s.top = true
            end
            if x < LR then
                if x % 2 == 1 then
                    -- The next round takes this round's winners and the
                    -- losers dropping from the winners' side, one each.
                    s.next = "L" .. (x + 1) .. "-" .. m
                    s.next_slot = "a"
                else
                    s.next = "L" .. (x + 1) .. "-" .. math.ceil(m / 2)
                    s.next_slot = (m % 2 == 1) and "a" or "b"
                end
            else
                s.next = "GF1"
                s.next_slot = "b"
            end
            if redraw and x >= 2 then
                s.group = "L" .. x
                s.group_slots = (x % 2 == 0) and "a" or "ab"
            end
            add_set(t, s)
        end
    end
    -- Where the winners' side losers drop.
    for r = 1, R do
        local count = size / 2 ^ r
        for m = 1, count do
            local s = find_set(t, "W" .. r .. "-" .. m)
            if R == 1 then
                s.loser_next, s.loser_slot = "GF1", "b"
            elseif r == 1 then
                s.loser_next = "L1-" .. math.ceil(m / 2)
                s.loser_slot = (m % 2 == 1) and "a" or "b"
            else
                local x = 2 * (r - 1)
                local target = m
                -- Every other drop round is reversed, so players dropping
                -- do not meet again at once those they met on the way.
                if r % 2 == 0 then
                    target = count - m + 1
                end
                s.loser_next = "L" .. x .. "-" .. target
                s.loser_slot = "b"
            end
        end
    end
    local gf = set_obj("GF1", phase, "GF", 1, 1)
    gf.top = top > 0 or nil
    add_set(t, gf)
    if t.options.grand_final_reset then
        gf.reset_next = "GF2"
        local gf2 = set_obj("GF2", phase, "GF", 2, 1)
        gf2.reset = true
        gf2.top = top > 0 or nil
        add_set(t, gf2)
    end
end

-- ---------------------------------------------------------------------------
-- Redraws (the "mystery" option)

local function group_sets(t, g)
    local out = {}
    for _, s in ipairs(t.sets) do
        if s.group == g then
            out[#out + 1] = s
        end
    end
    return out
end

local function group_feeders(t, g)
    local out = {}
    for _, s in ipairs(t.sets) do
        if s.next then
            local nx = find_set(t, s.next)
            if nx and nx.group == g and string.find(nx.group_slots, s.next_slot, 1, true) then
                out[#out + 1] = s
            end
        end
    end
    return out
end

local function bracket_size(t, phase)
    local n = 0
    for _, s in ipairs(t.sets) do
        if s.phase == phase and s.bracket == "W" and s.round == 1 then
            n = n + 2
        end
    end
    return n
end

-- try_draw draws group g once every set feeding it has a result: its
-- players are shuffled among its slots, then the separation rules are
-- applied among them. Returns whether it drew.
local function try_draw(t, g)
    local feeders = group_feeders(t, g)
    for _, f in ipairs(feeders) do
        if f.status ~= "done" and f.status ~= "dead" then
            return false
        end
    end
    local sets = group_sets(t, g)
    local both = sets[1] and sets[1].group_slots == "ab"
    local slots, contents = {}, {}
    for i, s in ipairs(sets) do
        slots[#slots + 1] = { s = s, slot = "a", pos = 2 * (i - 1) }
        if both then
            slots[#slots + 1] = { s = s, slot = "b", pos = 2 * (i - 1) + 1 }
        end
    end
    local dead = 0
    for i, sl in ipairs(slots) do
        local id = sl.s[sl.slot]
        if id == nil then
            dead = dead + 1
            id = "#" .. dead
        end
        contents[i] = id
    end
    t.draws[g] = (tonumber(t.draws[g]) or 0) + 1
    M.shuffle(M.rng(seed_text(t) .. ":draw:" .. g .. ":" .. t.draws[g]), contents)
    -- Separation among the group's players (and, where only the a slots
    -- are drawn, against the players already in the b slots).
    local pos, ranks, ids = {}, {}, {}
    local fixed_b = {}
    for i, id in ipairs(contents) do
        pos[id] = slots[i].pos
        ids[#ids + 1] = id
    end
    if not both then
        for i, s in ipairs(sets) do
            if s.b then
                fixed_b[s.b] = true
                pos[s.b] = 2 * (i - 1) + 1
                ids[#ids + 1] = s.b
            end
        end
    end
    local real = {}
    for _, id in ipairs(ids) do
        local e = entrant(t, id)
        ranks[id] = (e and tonumber(e.final_seed)) or (#t.entrants + #ids)
        if e then
            real[#real + 1] = id
        end
    end
    table.sort(real, function(a, b)
        if ranks[a] ~= ranks[b] then
            return ranks[a] < ranks[b]
        end
        return a < b
    end)
    local pool_of = t.bracket and t.bracket.pool_of or nil
    local constraints = build_constraints(t, real, pool_of)
    local side = sets[1] and sets[1].bracket or "W"
    local round = sets[1] and sets[1].round or 1
    local left = bracket_size(t, sets[1] and sets[1].phase or "bracket") / 2 ^ (round - 1)
    local viol = function(c, pa, pb)
        return math.floor(pa / 2) == math.floor(pb / 2) and (side == "L" or left > c.left)
    end
    local relaxed = optimize(ids, ranks, pos, function(p)
        if not both and p % 2 == 1 then
            return "fixed" .. p
        end
        return "draw"
    end, constraints, viol)
    for _, sl in ipairs(slots) do
        sl.s[sl.slot] = nil
        sl.s[sl.slot .. "_dead"] = nil
    end
    local at = {}
    for _, id in ipairs(ids) do
        if not fixed_b[id] then
            at[pos[id]] = id
        end
    end
    for _, sl in ipairs(slots) do
        local id = at[sl.pos]
        fill(sl.s, sl.slot, (id and id:sub(1, 1) ~= "#") and id or false)
    end
    t.drawn[g] = true
    if #relaxed > 0 then
        t.draw_relaxed = type(t.draw_relaxed) == "table" and t.draw_relaxed or {}
        t.draw_relaxed[g] = relaxed
    elseif type(t.draw_relaxed) == "table" then
        t.draw_relaxed[g] = nil
    end
    return true
end

-- ---------------------------------------------------------------------------
-- Results and how they move players on

local reset_set

-- clear_claims drops a set's claims and dispute (the players' claims, and
-- a setup's dispute): the one way they go.
local function clear_claims(s)
    s.claims, s.disputed, s.dispute = nil, nil, nil
    -- The live score of the set's call goes with them.
    s.games = nil
end

-- ready_gen makes a set ready with a new generation: every call, ready and
-- claim of the venue is bound to (set, gen), so a set that leaves ready and
-- comes back is a new one to them.
local function ready_gen(t, s)
    s.status = "ready"
    s.gen = t.next_gen
    t.next_gen = t.next_gen + 1
end

local function dead_set(t, s)
    s.status = "dead"
    if s.next then
        fill(find_set(t, s.next), s.next_slot, false)
    end
    if s.loser_next then
        fill(find_set(t, s.loser_next), s.loser_slot, false)
    end
    if s.reset_next then
        find_set(t, s.reset_next).status = "dead"
    end
end

local function finish(t, s, winner, loser, kind, auto, scores)
    s.status = "done"
    s.winner = winner
    s.loser = loser
    s.kind = kind
    s.auto = auto or nil
    s.scores = scores
    s.done_gen = s.gen
    -- The result replaces the players' claims.
    clear_claims(s)
    if s.next then
        fill(find_set(t, s.next), s.next_slot, winner or false)
    end
    if s.loser_next then
        local l = loser
        if l and dropped(t, l) then
            l = nil
        end
        fill(find_set(t, s.loser_next), s.loser_slot, l or false)
    end
    if s.reset_next then
        local gf2 = find_set(t, s.reset_next)
        if loser and winner == s.b then
            -- The losers' side won the first grand final: the reset.
            gf2.a, gf2.b = s.a, s.b
            gf2.a_dead, gf2.b_dead = nil, nil
        else
            gf2.status = "dead"
        end
    end
end

-- resolve moves the bracket on: sets with both players become ready, a
-- player without an opponent gets a bye, a disqualified player forfeits,
-- and a redraw group is drawn once its round is over.
local function resolve(t)
    local changed_any = true
    local guard = 0
    while changed_any and guard < 10000 do
        changed_any = false
        guard = guard + 1
        for _, s in ipairs(t.sets) do
            if s.status == "pending" or s.status == "ready" then
                local wait = s.group ~= nil and not t.drawn[s.group]
                if wait and try_draw(t, s.group) then
                    wait = false
                    changed_any = true
                end
                if not wait and not s.reset then
                    local ha, hb = s.a ~= nil, s.b ~= nil
                    if (ha or s.a_dead) and (hb or s.b_dead) then
                        if ha and hb then
                            local da, db = dropped(t, s.a), dropped(t, s.b)
                            if da and db then
                                dead_set(t, s)
                                changed_any = true
                            elseif da then
                                finish(t, s, s.b, s.a, "dq", true)
                                changed_any = true
                            elseif db then
                                finish(t, s, s.a, s.b, "dq", true)
                                changed_any = true
                            elseif s.status ~= "ready" then
                                ready_gen(t, s)
                                changed_any = true
                            end
                        elseif ha or hb then
                            local only = ha and s.a or s.b
                            if dropped(t, only) then
                                dead_set(t, s)
                            else
                                finish(t, s, only, nil, "bye", true)
                            end
                            changed_any = true
                        else
                            dead_set(t, s)
                            changed_any = true
                        end
                    end
                elseif s.reset and s.status == "pending" and s.a and s.b then
                    local da, db = dropped(t, s.a), dropped(t, s.b)
                    if da and db then
                        dead_set(t, s)
                    elseif da then
                        finish(t, s, s.b, s.a, "dq", true)
                    elseif db then
                        finish(t, s, s.a, s.b, "dq", true)
                    else
                        ready_gen(t, s)
                    end
                    changed_any = true
                elseif s.reset and s.status == "ready" and (dropped(t, s.a) or dropped(t, s.b)) then
                    if dropped(t, s.a) then
                        finish(t, s, s.b, s.a, "dq", true)
                    else
                        finish(t, s, s.a, s.b, "dq", true)
                    end
                    changed_any = true
                end
            end
        end
    end
end

local function resolved(s)
    return s.status == "done" or s.status == "dead"
end

-- The sets that depend on s's result.
local function downstream(t, s)
    local out = {}
    local function add(id)
        local x = id and find_set(t, id)
        if x then
            out[#out + 1] = x
        end
    end
    add(s.next)
    add(s.loser_next)
    add(s.reset_next)
    local nx = s.next and find_set(t, s.next)
    if nx and nx.group and t.drawn[nx.group] then
        for _, g in ipairs(group_sets(t, nx.group)) do
            out[#out + 1] = g
        end
    end
    return out
end

-- downstream: the sets that depend on s's result (its next sets, and a
-- drawn group after it).
function M.downstream(t, s)
    ensure(t)
    return downstream(t, s)
end

-- feeders: a map from each set id to the list of sets whose next,
-- loser_next or reset_next is that set.
function M.feeders(t)
    ensure(t)
    local out = {}
    for _, s in ipairs(t.sets) do
        for _, id in ipairs({ s.next or false, s.loser_next or false, s.reset_next or false }) do
            if id then
                out[id] = out[id] or {}
                table.insert(out[id], s)
            end
        end
    end
    return out
end

-- The first set after s that has a result an organiser or the players
-- gave (which an undo of s would wipe out), or nil.
local function find_blocker(t, s, seen)
    seen = seen or {}
    for _, d in ipairs(downstream(t, s)) do
        if not seen[d.id] then
            seen[d.id] = true
            if d.status == "done" and not d.auto then
                return d
            end
            if d.status == "done" or d.status == "dead" then
                local b = find_blocker(t, d, seen)
                if b then
                    return b
                end
            end
        end
    end
    return nil
end

-- clear_slot empties a slot; the set's claims go too (they were made
-- against the player who leaves).
local function clear_slot(t, s, slot)
    if s.status == "done" or s.status == "dead" then
        reset_set(t, s)
    elseif s.status == "ready" then
        s.status = "pending"
    end
    s.gen = nil
    s[slot] = nil
    s[slot .. "_dead"] = nil
    clear_claims(s)
end

-- undraw takes back the draw of group g and puts the feeders' results back
-- in their own slots.
local function undraw(t, g)
    t.drawn[g] = nil
    for _, gs in ipairs(group_sets(t, g)) do
        if gs.status == "done" or gs.status == "dead" then
            reset_set(t, gs)
        elseif gs.status == "ready" then
            gs.status = "pending"
        end
        gs.gen = nil
        for slot in string.gmatch(gs.group_slots, ".") do
            gs[slot] = nil
            gs[slot .. "_dead"] = nil
        end
        clear_claims(gs)
    end
    for _, f in ipairs(group_feeders(t, g)) do
        local target = find_set(t, f.next)
        if f.status == "done" then
            fill(target, f.next_slot, f.winner or false)
        elseif f.status == "dead" then
            fill(target, f.next_slot, false)
        end
    end
end

-- reset_set takes a set's result back, and whatever it moved on.
reset_set = function(t, s)
    local was = s.status
    s.status = "pending"
    s.winner, s.loser, s.kind, s.auto, s.scores, s.by = nil, nil, nil, nil, nil, nil
    s.gen, s.done_gen = nil, nil
    clear_claims(s)
    if was ~= "done" and was ~= "dead" then
        return
    end
    local nx = s.next and find_set(t, s.next)
    if nx then
        if nx.group and t.drawn[nx.group] then
            undraw(t, nx.group)
        else
            clear_slot(t, nx, s.next_slot)
        end
    end
    local ln = s.loser_next and find_set(t, s.loser_next)
    if ln then
        clear_slot(t, ln, s.loser_slot)
    end
    local rn = s.reset_next and find_set(t, s.reset_next)
    if rn then
        if rn.status == "done" or rn.status == "dead" then
            reset_set(t, rn)
        end
        rn.status = "pending"
        rn.gen = nil
        rn.a, rn.b, rn.a_dead, rn.b_dead = nil, nil, nil, nil
        clear_claims(rn)
    end
end

-- ---------------------------------------------------------------------------
-- Swiss

local function pair_key(a, b)
    if a < b then
        return a .. "|" .. b
    end
    return b .. "|" .. a
end

-- Each entrant's Swiss score: wins, with a bye counting as a win.
local function swiss_scores(t)
    local score = {}
    for _, e in ipairs(t.entrants) do
        score[e.id] = 0
    end
    for _, s in ipairs(t.sets) do
        if s.phase == "swiss" and s.status == "done" and s.winner then
            score[s.winner] = (score[s.winner] or 0) + 1
        end
    end
    return score
end

-- pair_dfs pairs list (in order) with allowed(p, q), trying each player's
-- opponents in order and backing up when stuck, within the work left in
-- work.left (each player looked at costs one; one work table can be shared
-- by several searches). Iterative: Nakama's Lua call stack is short.
-- Returns the pairs, or nil when there are none or the work runs out
-- (work.left is then below zero).
local function pair_dfs(list, score, allowed, mystery, work)
    local n = #list
    local used, out = {}, {}
    -- The first player not paired yet, from index from on.
    local function next_unused(from)
        for i = from, n do
            if not used[i] then
                work.left = work.left - (i - from + 1)
                return i
            end
        end
        work.left = work.left - (n - from + 1)
        return nil
    end
    local function candidates(i)
        local p = list[i]
        local same, rest = {}, {}
        work.left = work.left - (n - i)
        for j = i + 1, n do
            if not used[j] then
                if score[list[j]] == score[p] then
                    same[#same + 1] = j
                else
                    rest[#rest + 1] = j
                end
            end
        end
        local c = {}
        if mystery then
            for _, j in ipairs(same) do
                c[#c + 1] = j
            end
        else
            -- The top half of a score group plays the bottom half.
            local g = #same + 1
            local h = math.floor(g / 2) + 1
            for k = h, g do
                c[#c + 1] = same[k - 1]
            end
            for k = h - 1, 2, -1 do
                c[#c + 1] = same[k - 1]
            end
        end
        for _, j in ipairs(rest) do
            c[#c + 1] = j
        end
        return c
    end
    local first = next_unused(1)
    if not first then
        return out
    end
    local function frame(i)
        used[i] = true
        return { i = i, cands = candidates(i), k = 1 }
    end
    local stack = { frame(first) }
    while #stack > 0 do
        if work.left < 0 then
            return nil
        end
        local f = stack[#stack]
        if f.chosen then
            used[f.chosen] = false
            out[#out] = nil
            f.chosen = nil
        end
        local placed = false
        while f.k <= #f.cands do
            local j = f.cands[f.k]
            f.k = f.k + 1
            work.left = work.left - 1
            if not used[j] and allowed(list[f.i], list[j]) then
                used[j] = true
                out[#out + 1] = { list[f.i], list[j] }
                f.chosen = j
                placed = true
                break
            end
        end
        if placed then
            -- Everyone before f.i is paired already.
            local nxt = next_unused(f.i + 1)
            if not nxt then
                return out
            end
            stack[#stack + 1] = frame(nxt)
        else
            used[f.i] = false
            stack[#stack] = nil
        end
    end
    return nil
end

M.pair_dfs = pair_dfs

-- The work (players looked at) the pairing of one Swiss round may do at
-- each level of rules, on top of n * n for n players: so that a rule that
-- cannot hold never keeps a request running long. Past it, the level's
-- rules give way, as when they cannot hold. The last level (no rules) needs
-- no limit: it never backs up.
M.SWISS_WORK = 200000

-- crowded tells whether one group of list (group[id], "" for none) holds
-- more than half of it: a rule keeping the group's players apart cannot
-- hold then.
local function crowded(list, group)
    local count = {}
    for _, id in ipairs(list) do
        local g = group[id]
        if g ~= "" then
            count[g] = (count[g] or 0) + 1
            if count[g] * 2 > #list then
                return true
            end
        end
    end
    return false
end

-- swiss_round pairs the next Swiss round.
local function swiss_round(t)
    local r = t.swiss.round + 1
    local score = swiss_scores(t)
    local ranks = {}
    local players = {}
    for _, e in ipairs(t.entrants) do
        if not e.dropped and e.final_seed then
            players[#players + 1] = e.id
            ranks[e.id] = e.final_seed
        end
    end
    table.sort(players, function(a, b)
        if score[a] ~= score[b] then
            return score[a] > score[b]
        end
        return ranks[a] < ranks[b]
    end)
    local mystery = t.options.redraw
    if mystery then
        t.draws["S" .. r] = (tonumber(t.draws["S" .. r]) or 0) + 1
        local rng = M.rng(seed_text(t) .. ":swiss:" .. r .. ":" .. t.draws["S" .. r])
        local i = 1
        while i <= #players do
            local j = i
            while j + 1 <= #players and score[players[j + 1]] == score[players[i]] do
                j = j + 1
            end
            local group = {}
            for k = i, j do
                group[#group + 1] = players[k]
            end
            M.shuffle(rng, group)
            for k = i, j do
                players[k] = group[k - i + 1]
            end
            i = j + 1
        end
    end
    local met, byes = {}, {}
    for _, s in ipairs(t.sets) do
        if s.phase == "swiss" then
            if s.a and s.b then
                met[pair_key(s.a, s.b)] = true
            elseif s.kind == "bye" and s.winner then
                byes[s.winner] = true
            end
        end
    end
    local keep = {}
    for _, p in ipairs(t.keep_apart) do
        keep[pair_key(p.a, p.b)] = true
    end
    local sep = t.options.separation
    local team, region = {}, {}
    for _, id in ipairs(players) do
        local e = entrant(t, id)
        team[id] = sep.team_until > 0 and lower(team_of(e)) or ""
        region[id] = sep.region_until > 0 and lower(e.region) or ""
    end
    local levels = {
        { rematch = true, keep = true, team = true, region = true },
        { rematch = true, keep = true, team = true },
        { rematch = true, keep = true },
        { rematch = true },
        {},
    }
    local pairs_, bye, bye_relaxed
    for li, lv in ipairs(levels) do
        -- One limit for every bye tried at this level.
        local work = { left = li == #levels and math.huge or M.SWISS_WORK + #players * #players }
        local function allowed(p, q)
            if lv.rematch and met[pair_key(p, q)] then
                return false
            end
            if lv.keep and keep[pair_key(p, q)] then
                return false
            end
            if lv.team and team[p] ~= "" and team[p] == team[q] then
                return false
            end
            if lv.region and region[p] ~= "" and region[p] == region[q] then
                return false
            end
            return true
        end
        local options = { false }
        if #players % 2 == 1 then
            -- The bye: the lowest-ranked player without one.
            options = {}
            for k = #players, 1, -1 do
                if not byes[players[k]] and #options < 8 then
                    options[#options + 1] = players[k]
                end
            end
            if #options == 0 then
                options = { players[#players] }
                bye_relaxed = true
            end
        end
        for _, b in ipairs(options) do
            local list = {}
            for _, id in ipairs(players) do
                if id ~= b then
                    list[#list + 1] = id
                end
            end
            -- A team or region holding more than half the players cannot
            -- be kept apart: no search needed.
            if not ((lv.team and crowded(list, team)) or (lv.region and crowded(list, region))) then
                pairs_ = pair_dfs(list, score, allowed, mystery, work)
                if pairs_ then
                    bye = b
                    break
                end
                if work.left < 0 then
                    -- Out of work, not out of pairings: another bye would
                    -- most likely run out too.
                    break
                end
            end
        end
        if pairs_ then
            break
        end
    end
    t.swiss.round = r
    local relaxed = {}
    local broken = { keep_apart = {}, same_team = {}, same_region = {}, rematch = {} }
    for m, p in ipairs(pairs_) do
        local s = set_obj("S" .. r .. "-" .. m, "swiss", "S", r, m)
        s.a, s.b = p[1], p[2]
        add_set(t, s)
        local k = pair_key(p[1], p[2])
        if met[k] then
            table.insert(broken.rematch, { p[1], p[2] })
        end
        if keep[k] then
            table.insert(broken.keep_apart, { p[1], p[2] })
        end
        if team[p[1]] ~= "" and team[p[1]] == team[p[2]] then
            table.insert(broken.same_team, { p[1], p[2] })
        end
        if region[p[1]] ~= "" and region[p[1]] == region[p[2]] then
            table.insert(broken.same_region, { p[1], p[2] })
        end
    end
    for _, rule in ipairs({ "rematch", "keep_apart", "same_team", "same_region" }) do
        if #broken[rule] > 0 then
            relaxed[#relaxed + 1] = { rule = rule, pairs = broken[rule] }
        end
    end
    if bye then
        local s = set_obj("S" .. r .. "-bye", "swiss", "S", r, #pairs_ + 1)
        s.a = bye
        s.b_dead = true
        add_set(t, s)
        if bye_relaxed then
            relaxed[#relaxed + 1] = { rule = "one_bye", pairs = { { bye, bye } } }
        end
    end
    t.swiss.relaxed = type(t.swiss.relaxed) == "table" and t.swiss.relaxed or {}
    t.swiss.relaxed["R" .. r] = #relaxed > 0 and relaxed or nil
end

-- ---------------------------------------------------------------------------
-- Pools

-- The rounds of an all-play-all among ids (the circle method): a list of
-- rounds, each a list of {a, b}.
local function round_robin(ids)
    local list = {}
    for i, id in ipairs(ids) do
        list[i] = id
    end
    if #list % 2 == 1 then
        list[#list + 1] = ""
    end
    local n = #list
    local rounds = {}
    for _ = 1, n - 1 do
        local round = {}
        for i = 1, n / 2 do
            local a, b = list[i], list[n - i + 1]
            if a ~= "" and b ~= "" then
                round[#round + 1] = { a, b }
            end
        end
        rounds[#rounds + 1] = round
        -- Keep the first in place and turn the rest one step.
        local last = list[n]
        for i = n, 3, -1 do
            list[i] = list[i - 1]
        end
        list[2] = last
    end
    return rounds
end

M.round_robin = round_robin

local function build_pools(t, pools)
    t.pools = pools
    for p, members in ipairs(pools) do
        for r, round in ipairs(round_robin(members)) do
            for m, pair in ipairs(round) do
                local s = set_obj("P" .. p .. "-" .. r .. "-" .. m, "pools", "P", r, m)
                s.pool = p
                s.a, s.b = pair[1], pair[2]
                add_set(t, s)
            end
        end
    end
end

-- ---------------------------------------------------------------------------
-- Standings

-- stats counts each entrant's wins, losses, games and opponents in the sets
-- for which include(s) holds.
local function stats(t, include)
    local st = {}
    for _, e in ipairs(t.entrants) do
        st[e.id] = { wins = 0, losses = 0, byes = 0, game_diff = 0, games_won = 0, opponents = {} }
    end
    for _, s in ipairs(t.sets) do
        if s.status == "done" and include(s) and s.winner then
            local w = st[s.winner]
            if s.kind == "bye" then
                w.byes = w.byes + 1
            elseif s.loser then
                local l = st[s.loser]
                w.wins = w.wins + 1
                l.losses = l.losses + 1
                table.insert(w.opponents, s.loser)
                table.insert(l.opponents, s.winner)
                if type(s.scores) == "table" and s.scores[1] and s.scores[2] then
                    local sw, sl = s.scores[1], s.scores[2]
                    if s.winner == s.b then
                        sw = s.scores[2]
                        sl = s.scores[1]
                    end
                    w.game_diff = w.game_diff + sw - sl
                    l.game_diff = l.game_diff + sl - sw
                    w.games_won = w.games_won + sw
                    l.games_won = l.games_won + sl
                end
            end
        end
    end
    return st
end

-- order_table sorts ids by points[id], then head-to-head among those
-- tied, then the list second(id) (compared in order), then rank.
local function order_table(t, ids, points, second, ranks, include)
    local sorted = {}
    for i, id in ipairs(ids) do
        sorted[i] = id
    end
    table.sort(sorted, function(a, b)
        if points[a] ~= points[b] then
            return points[a] > points[b]
        end
        return ranks[a] < ranks[b]
    end)
    local out = {}
    local i = 1
    while i <= #sorted do
        local j = i
        while j + 1 <= #sorted and points[sorted[j + 1]] == points[sorted[i]] do
            j = j + 1
        end
        local group, in_group, h2h = {}, {}, {}
        for k = i, j do
            group[#group + 1] = sorted[k]
            in_group[sorted[k]] = true
            h2h[sorted[k]] = 0
        end
        if #group > 1 then
            for _, s in ipairs(t.sets) do
                if s.status == "done" and include(s) and s.loser and in_group[s.winner] and in_group[s.loser] then
                    h2h[s.winner] = h2h[s.winner] + 1
                end
            end
            table.sort(group, function(a, b)
                if h2h[a] ~= h2h[b] then
                    return h2h[a] > h2h[b]
                end
                local sa, sb = second(a), second(b)
                for k = 1, #sa do
                    if sa[k] ~= sb[k] then
                        return sa[k] > sb[k]
                    end
                end
                return ranks[a] < ranks[b]
            end)
        end
        for _, id in ipairs(group) do
            out[#out + 1] = id
        end
        i = j + 1
    end
    return out
end

local function seed_ranks(t)
    local ranks = {}
    local big = #t.entrants + 1
    for _, e in ipairs(t.entrants) do
        ranks[e.id] = tonumber(e.final_seed) or (big + (tonumber(e.order) or 0))
    end
    return ranks
end

-- The pools' tables: for each pool, its members in order (wins, head to
-- head, game difference, games won, seed).
local function pool_tables(t)
    local st = stats(t, function(s) return s.phase == "pools" end)
    local ranks = seed_ranks(t)
    local out = {}
    for p, members in ipairs(t.pools or {}) do
        local wins = {}
        for _, id in ipairs(members) do
            wins[id] = st[id].wins
        end
        out[p] = order_table(t, members, wins, function(id)
            return { st[id].game_diff, st[id].games_won }
        end, ranks, function(s) return s.phase == "pools" and s.pool == p end)
    end
    return out, st
end

-- The placements of an elimination bracket's players (those knocked out,
-- and the champion once there is one).
local function bracket_places(t, phase, double)
    local size = bracket_size(t, phase)
    local place = {}
    if size < 2 then
        return place
    end
    local R = log2(size)
    local lplace = {}
    if double then
        local better = 2
        for x = 2 * R - 2, 1, -1 do
            lplace[x] = better + 1
            better = better + losers_count(size, x)
        end
    end
    local champion
    for _, s in ipairs(t.sets) do
        if s.phase == phase and s.status == "done" and s.loser and s.kind ~= "bye" then
            local l = s.loser
            if s.bracket == "W" then
                if not double then
                    place[l] = size / 2 ^ s.round + 1
                elseif dropped(t, l) then
                    local target = s.loser_next and find_set(t, s.loser_next)
                    place[l] = (target and target.bracket == "L") and lplace[target.round] or 2
                end
                if not double and s.round == R then
                    champion = s.winner
                end
            elseif s.bracket == "L" then
                place[l] = lplace[s.round]
            elseif s.bracket == "GF" then
                if s.reset_next and s.winner == s.b then
                    -- The reset decides.
                    local gf2 = find_set(t, s.reset_next)
                    if dropped(t, l) and gf2.status ~= "done" then
                        place[l] = 2
                    end
                else
                    place[l] = 2
                    champion = s.winner
                end
            end
        elseif s.phase == phase and s.status == "done" and s.kind == "bye" then
            if (not double and s.bracket == "W" and s.round == R) or (double and s.bracket == "GF") then
                champion = s.winner
            end
        end
    end
    if champion then
        place[champion] = 1
    end
    return place
end

-- standings: the entrants in order, each {id, name, tag, placement, wins,
-- losses, game_diff, and buchholz in Swiss, pool and pool_rank in pools}.
-- placement is left out for players still in an elimination bracket.
function M.standings(t)
    ensure(t)
    local ranks = seed_ranks(t)
    local rows = {}
    local function row(id)
        local e = entrant(t, id)
        return { id = id, name = e.name, tag = tag_of(e), dropped = e.dropped or nil }
    end
    local placed = {}
    for _, e in ipairs(t.entrants) do
        if e.final_seed then
            placed[#placed + 1] = e.id
        end
    end
    if t.state == "open" then
        local order = t.draft and t.draft.order or seed_order(active_ids(t, false))
        for i, id in ipairs(order) do
            local r = row(id)
            r.seed_rank = i
            rows[#rows + 1] = r
        end
        return rows
    end
    local all = stats(t, function() return true end)
    if t.format == "swiss" then
        local st = stats(t, function(s) return s.phase == "swiss" end)
        local score = {}
        for _, id in ipairs(placed) do
            score[id] = st[id].wins + st[id].byes
        end
        local buchholz = {}
        for _, id in ipairs(placed) do
            local b = 0
            for _, o in ipairs(st[id].opponents) do
                b = b + (score[o] or 0)
            end
            buchholz[id] = b
        end
        local order = order_table(t, placed, score, function(id) return { buchholz[id], st[id].game_diff } end,
            ranks, function(s) return s.phase == "swiss" end)
        for i, id in ipairs(order) do
            local r = row(id)
            r.placement = i
            r.wins = score[id]
            r.losses = st[id].losses
            r.game_diff = st[id].game_diff
            r.buchholz = buchholz[id]
            rows[#rows + 1] = r
        end
        return rows
    end
    local double = t.format == "double" or (t.format == "pools" and t.options.bracket == "double")
    local in_bracket, place = {}, {}
    local bracket_ids = {}
    if t.format == "pools" then
        if t.phase == "bracket" and t.bracket then
            for _, id in ipairs(t.bracket.seeds) do
                in_bracket[id] = true
                bracket_ids[#bracket_ids + 1] = id
            end
            place = bracket_places(t, "bracket", double)
        end
    else
        bracket_ids = placed
        for _, id in ipairs(placed) do
            in_bracket[id] = true
        end
        place = bracket_places(t, "bracket", double)
    end
    local worst = 0
    for _, p in pairs(place) do
        worst = math.max(worst, p)
    end
    local function fill_row(r, id)
        r.wins = all[id].wins
        r.losses = all[id].losses
        r.game_diff = all[id].game_diff
    end
    -- The bracket's players: still in first (by seed), then by placement.
    local bracket_rows = {}
    for _, id in ipairs(bracket_ids) do
        bracket_rows[#bracket_rows + 1] = id
    end
    local finished = t.state == "finished"
    table.sort(bracket_rows, function(a, b)
        local pa, pb = place[a], place[b]
        if finished then
            pa = pa or (worst + 1)
            pb = pb or (worst + 1)
        end
        if (pa == nil) ~= (pb == nil) then
            return pa == nil
        end
        if pa ~= pb then
            return pa < pb
        end
        return ranks[a] < ranks[b]
    end)
    local tables = {}
    local pool_of, pool_rank = {}, {}
    if t.format == "pools" then
        tables = pool_tables(t)
        for p, list in ipairs(tables) do
            for k, id in ipairs(list) do
                pool_of[id], pool_rank[id] = p, k
            end
        end
    end
    for _, id in ipairs(bracket_rows) do
        local r = row(id)
        r.placement = place[id] or (finished and worst + 1 or nil)
        fill_row(r, id)
        r.pool, r.pool_rank = pool_of[id], pool_rank[id]
        rows[#rows + 1] = r
    end
    if t.format == "pools" then
        -- Those who did not reach the bracket: by pool rank, then record.
        local rest = {}
        for _, id in ipairs(placed) do
            if not in_bracket[id] then
                rest[#rest + 1] = id
            end
        end
        table.sort(rest, function(a, b)
            local ra, rb = pool_rank[a] or 999, pool_rank[b] or 999
            if ra ~= rb then
                return ra < rb
            end
            if all[a].wins ~= all[b].wins then
                return all[a].wins > all[b].wins
            end
            if all[a].game_diff ~= all[b].game_diff then
                return all[a].game_diff > all[b].game_diff
            end
            return ranks[a] < ranks[b]
        end)
        local base = #bracket_rows
        local by_rank = {}
        for _, id in ipairs(rest) do
            local k = pool_rank[id] or 999
            by_rank[k] = (by_rank[k] or 0) + 1
        end
        for _, id in ipairs(rest) do
            local r = row(id)
            local better = 0
            for k, n in pairs(by_rank) do
                if k < (pool_rank[id] or 999) then
                    better = better + n
                end
            end
            if t.phase == "bracket" then
                r.placement = base + better + 1
            end
            fill_row(r, id)
            r.pool, r.pool_rank = pool_of[id], pool_rank[id]
            rows[#rows + 1] = r
        end
    end
    return rows
end

-- ---------------------------------------------------------------------------
-- Moving the tournament on

local function phase_sets_resolved(t, phase)
    local any = false
    for _, s in ipairs(t.sets) do
        if s.phase == phase then
            any = true
            if not resolved(s) then
                return false
            end
        end
    end
    return any
end

local function build_bracket_stage(t)
    local tables = pool_tables(t)
    -- The top `advance` of each pool still in: the next of the pool takes
    -- the place of a disqualified player.
    local going = {}
    for p = 1, #tables do
        going[p] = {}
        for _, id in ipairs(tables[p]) do
            if #going[p] < t.options.advance and not dropped(t, id) then
                going[p][#going[p] + 1] = id
            end
        end
    end
    local order, pool_of = {}, {}
    for k = 1, t.options.advance do
        for p = 1, #tables do
            local id = going[p][k]
            if id then
                order[#order + 1] = id
                pool_of[id] = p
            end
        end
    end
    t.phase = "bracket"
    if #order < 2 then
        t.bracket = { seeds = order, pool_of = pool_of, relaxed = {} }
        t.state = "finished"
        return
    end
    local slots, relaxed = place_bracket(t, order, pool_of)
    t.bracket = { seeds = order, pool_of = pool_of, relaxed = relaxed, slots = slots }
    build_bracket(t, slots, t.options.bracket == "double", "bracket")
end

local function active_count(t)
    local n = 0
    for _, e in ipairs(t.entrants) do
        if e.final_seed and not e.dropped then
            n = n + 1
        end
    end
    return n
end

-- advance resolves the sets, and starts the next Swiss round or the
-- bracket after pools, or finishes the tournament.
local function advance(t)
    for _ = 1, 64 do
        resolve(t)
        if t.format == "swiss" then
            -- No Swiss set at all (a redraw of round one took them): the
            -- round is made again.
            local any_swiss = false
            for _, s in ipairs(t.sets) do
                if s.phase == "swiss" then
                    any_swiss = true
                    break
                end
            end
            if any_swiss and not phase_sets_resolved(t, "swiss") then
                return
            end
            if t.swiss.round < t.swiss.rounds and active_count(t) >= 2 then
                swiss_round(t)
            else
                t.state = "finished"
                return
            end
        elseif t.phase == "pools" then
            if not phase_sets_resolved(t, "pools") then
                return
            end
            build_bracket_stage(t)
            if t.state == "finished" then
                return
            end
        else
            if phase_sets_resolved(t, "bracket") then
                t.state = "finished"
            end
            return
        end
    end
end

-- start locks the bracket: it places the draft again when it is out of
-- date or names entrants who did not check in, and makes the first sets.
-- Returns a list of notes.
function M.start(t)
    ensure(t)
    if t.state ~= "open" then
        return state_err("the tournament has started already")
    end
    local notes = {}
    local absent = {}
    if t.checkin.used then
        for _, e in ipairs(t.entrants) do
            if not e.dropped and not e.checked_in then
                absent[#absent + 1] = e.id
            end
        end
    end
    local in_draft = {}
    if t.draft and not t.draft_stale then
        for _, id in ipairs(t.draft.order) do
            in_draft[id] = true
        end
        for _, id in ipairs(absent) do
            if in_draft[id] then
                t.draft_stale = true
            end
        end
        for _, e in ipairs(t.entrants) do
            if e.dropped and in_draft[e.id] then
                t.draft_stale = true
            end
        end
    end
    if not t.draft or t.draft_stale then
        local moves = t.draft and t.draft.moves or 0
        local ok, err, kind = M.place(t, true)
        if not ok then
            return nil, err, kind
        end
        if moves > 0 then
            notes[#notes + 1] = string.format("the bracket was placed again: %d manual move(s) dropped", moves)
        end
    end
    for _, id in ipairs(absent) do
        local e = entrant(t, id)
        e.dropped = true
        e.absent = true
    end
    if #absent > 0 then
        notes[#notes + 1] = string.format("%d entrant(s) did not check in and are out", #absent)
    end
    local d = t.draft
    for i, id in ipairs(d.order) do
        entrant(t, id).final_seed = i
    end
    t.sets = {}
    reindex(t)
    t.drawn, t.draws = {}, {}
    t.checkin.open = false
    t.state = "running"
    if d.kind == "bracket" then
        t.phase = "bracket"
        build_bracket(t, d.slots, t.format == "double", "bracket")
    elseif d.kind == "pools" then
        t.phase = "pools"
        build_pools(t, d.pools)
    else
        t.phase = "swiss"
        t.swiss = { rounds = d.rounds, round = 0, relaxed = {} }
        swiss_round(t)
    end
    advance(t)
    return notes
end

-- A result: {winner, scores, dq, no_show}. winner is an entrant id, or
-- "a" or "b"; scores is {a's, b's}.
local function check_result(t, s, result)
    if type(result) ~= "table" then
        return nil, "the result must be an object"
    end
    local w = result.winner
    if w == "a" then
        w = s.a
    elseif w == "b" then
        w = s.b
    end
    if type(w) ~= "string" or (w ~= s.a and w ~= s.b) then
        return nil, string.format("winner must be one of set %s's players (%s or %s)", s.id, tostring(s.a), tostring(s.b))
    end
    local loser = (w == s.a) and s.b or s.a
    local scores
    if result.scores ~= nil then
        local sc = result.scores
        if type(sc) ~= "table" or #sc ~= 2 then
            return nil, "scores must be a list of two numbers: the games of a, then of b"
        end
        local sa, err = whole(sc[1], "a score", 0, M.SCORE_MAX)
        if err or sa == nil then
            return nil, err or "scores must be whole numbers"
        end
        local sb
        sb, err = whole(sc[2], "a score", 0, M.SCORE_MAX)
        if err or sb == nil then
            return nil, err or "scores must be whole numbers"
        end
        scores = { sa, sb }
    end
    local dq = result.dq == true
    local no_show = result.no_show == true
    if (result.dq ~= nil and type(result.dq) ~= "boolean") or (result.no_show ~= nil and type(result.no_show) ~= "boolean") then
        return nil, "dq and no_show must be true or false"
    end
    if dq and no_show then
        return nil, "a result is a disqualification or a no-show, not both"
    end
    if scores and not dq and not no_show then
        local sw, sl = scores[1], scores[2]
        if w == s.b then
            sw = scores[2]
            sl = scores[1]
        end
        if sw <= sl then
            return nil, "the winner must have won more games than the loser"
        end
        local bo = M.set_best_of(t, s)
        if bo then
            local need = (bo + 1) / 2
            if sw ~= need then
                return nil, string.format("in a best of %d the winner wins %d games", bo, need)
            end
        end
    end
    local kind = dq and "dq" or (no_show and "no_show" or "played")
    return { winner = w, loser = loser, scores = scores, kind = kind }
end

local function check_running(t)
    if t.state == "open" then
        return state_err("the tournament has not started")
    end
    return true
end

-- undo takes back the result of a set, when no result since depends on it.
function M.undo(t, set_id)
    ensure(t)
    local ok, err, kind = check_running(t)
    if not ok then
        return nil, err, kind
    end
    local s = find_set(t, set_id)
    if not s then
        return missing("no set " .. tostring(set_id))
    end
    if s.status ~= "done" or s.auto then
        return state_err(string.format("set %s has no result to undo", s.id))
    end
    local blocker = find_blocker(t, s)
    if blocker then
        return state_err(string.format("set %s has a result since that depends on this one: undo set %s first", blocker.id, blocker.id))
    end
    local later = {}
    if s.phase == "swiss" and s.round < t.swiss.round then
        for _, x in ipairs(t.sets) do
            if x.phase == "swiss" and x.round > s.round then
                if x.status == "done" and not x.auto then
                    return state_err(string.format("set %s of a later round has a result: undo it first", x.id))
                end
                later[x.id] = true
            end
        end
    elseif s.phase == "pools" and t.phase == "bracket" then
        for _, x in ipairs(t.sets) do
            if x.phase == "bracket" then
                if x.status == "done" and not x.auto then
                    return state_err(string.format("bracket set %s has a result: undo it first", x.id))
                end
                later[x.id] = true
            end
        end
    end
    if next(later) ~= nil then
        local kept = {}
        for _, x in ipairs(t.sets) do
            if not later[x.id] then
                kept[#kept + 1] = x
            end
        end
        t.sets = kept
        reindex(t)
        if s.phase == "swiss" then
            for r = s.round + 1, t.swiss.round do
                if t.swiss.relaxed then
                    t.swiss.relaxed["R" .. r] = nil
                end
            end
            t.swiss.round = s.round
        end
    end
    if s.phase == "pools" and t.phase == "bracket" then
        -- Back to the pools, even when the bracket had no sets (fewer than
        -- two players went through).
        t.phase = "pools"
        t.bracket = nil
        t.drawn, t.draws = {}, {}
    end
    local loser, was_kind = s.loser, s.kind
    reset_set(t, s)
    if was_kind == "dq" and loser then
        local e = entrant(t, loser)
        if e and e.dropped_by == s.id then
            e.dropped, e.dropped_by = nil, nil
            -- The forfeits the disqualification made come back.
            for _, x in ipairs(t.sets) do
                if x.status == "done" and x.auto and x.kind == "dq" and (x.a == loser or x.b == loser)
                    and not find_blocker(t, x) then
                    reset_set(t, x)
                end
            end
        end
    end
    t.state = "running"
    advance(t)
    return s
end

-- report records a set's result (an organiser's): with override, a set
-- that has one already is undone first.
function M.report(t, set_id, result, by)
    ensure(t)
    local ok, err, kind = check_running(t)
    if not ok then
        return nil, err, kind
    end
    local s = find_set(t, set_id)
    if not s then
        return missing("no set " .. tostring(set_id))
    end
    if s.status == "done" and not s.auto and type(result) == "table" and result.override == true then
        ok, err, kind = M.undo(t, set_id)
        if not ok then
            return nil, err, kind
        end
    end
    if s.status == "done" then
        return state_err(string.format("set %s has a result already (undo it, or override it)", s.id))
    end
    if s.status ~= "ready" then
        return state_err(string.format("set %s is not ready: its players are not both known yet", s.id))
    end
    local r, msg = check_result(t, s, result)
    if not r then
        return invalid(msg)
    end
    if r.kind == "dq" then
        local e = entrant(t, r.loser)
        e.dropped = true
        e.dropped_by = s.id
    end
    finish(t, s, r.winner, r.loser, r.kind, false, r.scores)
    s.by = by or "organiser"
    clear_claims(s)
    advance(t)
    return s
end

-- claim records a player's claim of a set's result ({winner, scores}).
-- When both players' claims agree (the same winner, and the same scores
-- where both gave them) the result is recorded. Returns "recorded",
-- "waiting" or "disputed". now (seconds) is kept as the claim's at.
-- Claims that disagree mark the set disputed by the players, bound to
-- its generation, so the venue ends its call with reason disputed.
function M.claim(t, set_id, entrant_id, result, now)
    ensure(t)
    if t.state ~= "running" then
        return state_err("the tournament is not running")
    end
    local s = find_set(t, set_id)
    if not s then
        return missing("no set " .. tostring(set_id))
    end
    if s.status == "done" then
        return state_err(string.format("set %s has a result already", s.id))
    end
    if s.status ~= "ready" then
        return state_err(string.format("set %s is not ready", s.id))
    end
    if entrant_id ~= s.a and entrant_id ~= s.b then
        return invalid("only the set's players can claim its result")
    end
    if type(result) == "table" and (result.dq ~= nil or result.no_show ~= nil or result.override ~= nil) then
        return invalid("only organisers record disqualifications, no-shows and overrides")
    end
    local r, msg = check_result(t, s, result)
    if not r then
        return invalid(msg)
    end
    s.claims = type(s.claims) == "table" and s.claims or {}
    s.claims[entrant_id] = { winner = r.winner, scores = r.scores, at = now }
    local other = entrant_id == s.a and s.b or s.a
    local oc = s.claims[other]
    if not oc then
        return "waiting"
    end
    local mine = s.claims[entrant_id]
    local agree = mine.winner == oc.winner and (mine.scores == nil or oc.scores == nil or
        (mine.scores[1] == oc.scores[1] and mine.scores[2] == oc.scores[2]))
    if not agree then
        s.disputed = true
        s.dispute = { by = "players", gen = s.gen }
        return "disputed"
    end
    finish(t, s, mine.winner, mine.winner == s.a and s.b or s.a, "played", false, mine.scores or oc.scores)
    s.by = "players"
    clear_claims(s)
    advance(t)
    return "recorded"
end

-- confirm records the players' claim (one claim, or two that agree). by
-- is who confirms it: "organiser" (the default) or "auto" (the server,
-- once auto_confirm_single's window is over).
function M.confirm(t, set_id, by)
    ensure(t)
    local s = find_set(t, set_id)
    if not s then
        return missing("no set " .. tostring(set_id))
    end
    if s.status ~= "ready" then
        return state_err(string.format("set %s is not waiting for a result", s.id))
    end
    local claims = {}
    for _, id in ipairs({ s.a, s.b }) do
        if type(s.claims) == "table" and s.claims[id] then
            claims[#claims + 1] = s.claims[id]
        end
    end
    if #claims == 0 then
        return state_err(string.format("set %s has no claim to confirm", s.id))
    end
    if s.disputed then
        return state_err(string.format("the claims of set %s disagree: report its result", s.id))
    end
    local c = claims[1]
    return M.report(t, set_id, { winner = c.winner, scores = c.scores or (claims[2] and claims[2].scores) }, by or "organiser")
end

-- flag_dispute marks a ready set disputed: d is {by, setup, entrant,
-- winner ("a" or "b"), scores (nil or {a's games, b's games})}. by is
-- "setup" (the default: a setup's players saw this) or "player" (a
-- player of an online set: REPORT A PROBLEM; entrant is theirs). The set
-- stays ready (and out of the venue's queue) until an organiser reports
-- it; the dispute is bound to the set's generation.
function M.flag_dispute(t, set_id, d)
    ensure(t)
    local s = find_set(t, set_id)
    if not s then
        return missing("no set " .. tostring(set_id))
    end
    if s.status ~= "ready" then
        return state_err(string.format("set %s is not waiting for a result", s.id))
    end
    if type(d) ~= "table" or (d.winner ~= "a" and d.winner ~= "b") then
        return invalid("a dispute names the winner the setup saw: a or b")
    end
    local by = d.by or "setup"
    if by ~= "setup" and by ~= "player" then
        return invalid("a dispute is by a setup or a player")
    end
    if by == "player" and d.entrant ~= s.a and d.entrant ~= s.b then
        return invalid("only the set's players can dispute its result")
    end
    local scores
    if d.scores ~= nil then
        if type(d.scores) ~= "table" or #d.scores ~= 2 then
            return invalid("scores must be a list of two numbers: the games of a, then of b")
        end
        local sa, err = whole(d.scores[1], "a score", 0, M.SCORE_MAX)
        local sb, err2 = whole(d.scores[2], "a score", 0, M.SCORE_MAX)
        if sa == nil or sb == nil then
            return invalid(err or err2 or "scores must be whole numbers")
        end
        scores = { sa, sb }
    end
    s.disputed = true
    if by == "player" then
        s.dispute = { by = "player", entrant = d.entrant, gen = s.gen, winner = d.winner, scores = scores }
    else
        s.dispute = { by = "setup", setup = d.setup, gen = s.gen, winner = d.winner, scores = scores }
    end
    return s
end

-- dq disqualifies an entrant: before the start they are left out; after
-- it, they forfeit the set they are in and every set after.
function M.dq(t, entrant_id)
    ensure(t)
    local e = entrant(t, entrant_id)
    if not e then
        return missing("no entrant " .. tostring(entrant_id))
    end
    if e.dropped then
        return state_err("that entrant is out already")
    end
    if t.state == "finished" then
        return state_err("the tournament is over")
    end
    e.dropped = true
    if t.state == "open" then
        changed(t)
        return e
    end
    for _, s in ipairs(t.sets) do
        if s.status == "ready" and (s.a == entrant_id or s.b == entrant_id) then
            local winner = s.a == entrant_id and s.b or s.a
            finish(t, s, winner, entrant_id, "dq", false)
            s.by = "organiser"
            e.dropped_by = s.id
            break
        end
    end
    advance(t)
    return e
end

-- redraw: before the start, places the bracket again (dropping manual
-- moves); once running, with the redraw option, draws again the rounds
-- drawn but not played yet (Swiss: the current round).
function M.redraw(t)
    ensure(t)
    if t.state == "open" then
        local ok, err, kind = M.place(t)
        if not ok then
            return nil, err, kind
        end
        return { "placed" }
    end
    if t.state ~= "running" then
        return state_err("the tournament is over")
    end
    if not t.options.redraw then
        return state_err("this tournament does not redraw: the redraw option was off when it started")
    end
    if t.format == "swiss" then
        local r = t.swiss.round
        local kept = {}
        for _, x in ipairs(t.sets) do
            if x.phase == "swiss" and x.round == r then
                if x.status == "done" and not x.auto then
                    return state_err(string.format("set %s of round %d has a result: nothing to redraw", x.id, r))
                end
            else
                kept[#kept + 1] = x
            end
        end
        t.sets = kept
        reindex(t)
        t.swiss.round = r - 1
        advance(t)
        return { "S" .. r }
    end
    local groups = {}
    for g in pairs(t.drawn) do
        groups[#groups + 1] = g
    end
    table.sort(groups)
    local done = {}
    for _, g in ipairs(groups) do
        local ok = t.drawn[g]
        for _, s in ipairs(group_sets(t, g)) do
            if (s.status == "done" and not s.auto) or find_blocker(t, s) then
                ok = false
            end
        end
        if ok then
            undraw(t, g)
            done[#done + 1] = g
        end
    end
    if #done == 0 then
        return state_err("nothing to redraw: every drawn round has results")
    end
    advance(t)
    return done
end

-- ---------------------------------------------------------------------------
-- Best-of per stage, round names and a player's status

-- set_best_of: the best-of of set s: gf_best_of for the grand finals,
-- top_best_of for the top cut, pools_best_of in pools, else best_of (nil:
-- no fixed score). Options cannot change once the tournament runs, so
-- nothing needs freezing.
function M.set_best_of(t, s)
    local o = t.options or {}
    if s.bracket == "GF" and o.gf_best_of then
        return o.gf_best_of
    end
    if s.top and o.top_best_of then
        return o.top_best_of
    end
    if s.phase == "pools" and o.pools_best_of then
        return o.pools_best_of
    end
    return o.best_of
end

-- The last round of each bracket side in each phase, and which phases are
-- double elimination: what round names count from.
local function round_tables(t)
    local last, double = {}, {}
    for _, s in ipairs(t.sets) do
        local k = tostring(s.phase) .. ":" .. tostring(s.bracket)
        last[k] = math.max(last[k] or 0, tonumber(s.round) or 0)
        if s.bracket == "L" or s.bracket == "GF" then
            double[tostring(s.phase)] = true
        end
    end
    return { last = last, double = double }
end

local ROUNDS_LEFT = { "final", "semis", "quarters" }

local function round_info_in(rt, s)
    if s.phase == "pools" then
        return { key = "pool", n = s.pool }
    end
    if s.phase == "swiss" then
        return { key = "swiss", n = s.round }
    end
    if s.bracket == "GF" then
        return { key = s.reset and "grand_final_reset" or "grand_final", n = s.round }
    end
    local last = rt.last[tostring(s.phase) .. ":" .. tostring(s.bracket)] or s.round
    local name = ROUNDS_LEFT[last - s.round + 1]
    local side = ""
    if s.bracket == "L" then
        side = "losers"
    elseif rt.double[tostring(s.phase)] then
        side = "winners"
    end
    if name then
        return { key = side == "" and name or (side .. "_" .. name), n = s.round }
    end
    return { key = side == "" and "round" or side, n = s.round }
end

-- round_info: the name of set s's round, {key, n}: pool (n: the pool),
-- swiss (n: the round), single elimination final, semis, quarters or
-- round (n), winners_* and losers_* likewise in double elimination, and
-- grand_final and grand_final_reset. Rounds count from the last round of
-- the set's side in its phase.
function M.round_info(t, s)
    ensure(t)
    return round_info_in(round_tables(t), s)
end

-- round_namer: a function(s) that answers round_info(t, s), for many sets
-- of t as it is now (the round tables are built once, at the first call).
function M.round_namer(t)
    local rt
    return function(s)
        rt = rt or round_tables(ensure(t))
        return round_info_in(rt, s)
    end
end

-- player_status: {eliminated, place, live} of an entrant: eliminated when
-- disqualified, knocked out of the current bracket (a lost set that sends
-- the loser nowhere, with no grand-final reset still to come), or left out
-- of the bracket after pools (Swiss never eliminates); place from the
-- standings once the tournament is over (or the player is out); live, the
-- ids of the entrant's sets that are ready or pending.
function M.player_status(t, entrant_id)
    ensure(t)
    local e = entrant(t, entrant_id)
    if not e then
        return missing("no entrant " .. tostring(entrant_id))
    end
    local out = { eliminated = false, live = {} }
    if e.dropped then
        out.eliminated = true
    elseif t.state ~= "open" and t.phase == "bracket" then
        if t.format == "pools" then
            local in_bracket = false
            for _, id in ipairs(t.bracket and t.bracket.seeds or {}) do
                if id == entrant_id then
                    in_bracket = true
                end
            end
            out.eliminated = not in_bracket
        end
        for _, s in ipairs(t.sets) do
            if not out.eliminated and s.phase == "bracket" and s.status == "done" and s.loser == entrant_id
                and s.loser_next == nil then
                local rn = s.reset_next and find_set(t, s.reset_next)
                if not rn or rn.status == "dead" then
                    out.eliminated = true
                end
            end
        end
    end
    for _, s in ipairs(t.sets) do
        if (s.status == "ready" or s.status == "pending") and (s.a == entrant_id or s.b == entrant_id) then
            out.live[#out.live + 1] = s.id
        end
    end
    if t.state == "finished" or (out.eliminated and t.state ~= "open") then
        for _, r in ipairs(M.standings(t)) do
            if r.id == entrant_id then
                out.place = r.placement
            end
        end
    end
    return out
end

-- ---------------------------------------------------------------------------
-- Export

local function signed_round(t, s)
    if s.bracket == "L" then
        return -s.round
    end
    if s.bracket == "GF" then
        local wr = 0
        for _, x in ipairs(t.sets) do
            if x.phase == s.phase and x.bracket == "W" then
                wr = math.max(wr, x.round)
            end
        end
        return wr + s.round
    end
    return s.round
end

-- export: the tournament as a plain table with stable ids, for JSON, and
-- for a later sync with bracket sites (entrant ids, set ids, rounds, with
-- round_signed as those sites number them: losers' rounds negative, grand
-- finals after the winners' rounds, and scores). User ids are left out.
-- starts_at and series (the series id) are there when t has them.
function M.export(t)
    ensure(t)
    local standings = M.standings(t)
    local placement = {}
    for _, r in ipairs(standings) do
        placement[r.id] = r.placement
    end
    local out = {
        format_version = M.FORMAT_VERSION,
        id = t.id,
        name = t.name,
        game = t.game,
        format = t.format,
        state = t.state,
        phase = t.phase,
        options = copy(t.options),
        rules_text = t.rules_text,
        created = t.created,
        started = t.started,
        finished = t.finished,
        starts_at = t.starts_at,
        series = t.series,
        entrants = {},
        sets = {},
        standings = {},
        rules = copy(t.rules),
    }
    local rt = round_tables(t)
    for _, e in ipairs(t.entrants) do
        out.entrants[#out.entrants + 1] = {
            id = e.id,
            name = e.name,
            tag = tag_of(e),
            team = team_of(e),
            region = e.region,
            seed = e.seed,
            points = e.points,
            final_seed = e.final_seed,
            placement = placement[e.id],
            dropped = e.dropped or false,
        }
    end
    for _, s in ipairs(t.sets) do
        out.sets[#out.sets + 1] = {
            id = s.id,
            phase = s.phase,
            bracket = s.bracket,
            round = s.round,
            round_signed = signed_round(t, s),
            pool = s.pool,
            match = s.match,
            a = s.a,
            b = s.b,
            winner = s.winner,
            loser = s.loser,
            scores = s.scores and { s.scores[1], s.scores[2] } or nil,
            status = s.status,
            kind = s.kind,
            best_of = M.set_best_of(t, s),
            round_info = round_info_in(rt, s),
            top = s.top or nil,
        }
    end
    for _, r in ipairs(standings) do
        out.standings[#out.standings + 1] = {
            id = r.id, placement = r.placement, wins = r.wins, losses = r.losses,
            game_diff = r.game_diff, buchholz = r.buchholz, pool = r.pool, pool_rank = r.pool_rank,
        }
    end
    return out
end

local function csv_cell(v, text)
    if v == nil then
        return ""
    end
    if type(v) == "boolean" then
        return v and "true" or "false"
    end
    v = tostring(v)
    if text and v:match("^[=+%-@\t\r]") then
        -- Spreadsheets run cells that start so as formulas.
        v = "'" .. v
    end
    if v:find('[,"\r\n]') or v:match("^%s") or v:match("%s$") then
        v = '"' .. v:gsub('"', '""') .. '"'
    end
    return v
end

local function csv_lines(header, rows)
    local lines = { table.concat(header, ",") }
    for _, r in ipairs(rows) do
        lines[#lines + 1] = table.concat(r, ",")
    end
    return table.concat(lines, "\r\n") .. "\r\n"
end

-- export_csv: the export as three CSV texts: entrants, sets and standings.
function M.export_csv(t)
    local x = M.export(t)
    local names = {}
    local ent = {}
    for _, e in ipairs(x.entrants) do
        names[e.id] = e.name
        ent[#ent + 1] = {
            csv_cell(e.id), csv_cell(e.name, true), csv_cell(e.tag, true), csv_cell(e.team, true),
            csv_cell(e.region, true), csv_cell(e.seed), csv_cell(e.points), csv_cell(e.final_seed),
            csv_cell(e.placement), csv_cell(e.dropped),
        }
    end
    local sets = {}
    for _, s in ipairs(x.sets) do
        sets[#sets + 1] = {
            csv_cell(s.id), csv_cell(s.phase), csv_cell(s.bracket), csv_cell(s.round), csv_cell(s.round_signed),
            csv_cell(s.pool), csv_cell(s.match), csv_cell(s.a), csv_cell(names[s.a], true), csv_cell(s.b),
            csv_cell(names[s.b], true), csv_cell(s.winner), csv_cell(s.scores and s.scores[1]),
            csv_cell(s.scores and s.scores[2]), csv_cell(s.status), csv_cell(s.kind),
        }
    end
    local st = {}
    for _, r in ipairs(x.standings) do
        st[#st + 1] = {
            csv_cell(r.placement), csv_cell(r.id), csv_cell(names[r.id], true), csv_cell(r.wins), csv_cell(r.losses),
            csv_cell(r.game_diff), csv_cell(r.buchholz), csv_cell(r.pool), csv_cell(r.pool_rank),
        }
    end
    return {
        entrants = csv_lines({ "id", "name", "tag", "team", "region", "seed", "points", "final_seed", "placement", "dropped" }, ent),
        sets = csv_lines({ "id", "phase", "bracket", "round", "round_signed", "pool", "match", "a", "a_name", "b", "b_name",
            "winner", "score_a", "score_b", "status", "kind" }, sets),
        standings = csv_lines({ "placement", "id", "name", "wins", "losses", "game_diff", "buchholz", "pool", "pool_rank" }, st),
    }
end

-- ---------------------------------------------------------------------------
-- Series: placement points and standings

-- clean_points checks a series points table: a list of 1 to POINTS_ROWS
-- rows {place, points}, the places whole numbers from 1 to
-- POINTS_PLACE_MAX going up row by row from place 1, the points whole
-- numbers from 0 to POINTS_VALUE_MAX (they need not go down). Returns a
-- clean copy (numbers, no other fields), or nil, a message and a kind.
function M.clean_points(list)
    local n = type(list) == "table" and #list or 0
    if n < 1 or n > M.POINTS_ROWS then
        return invalid(string.format("points_table must be a list of 1 to %d rows", M.POINTS_ROWS))
    end
    for k in pairs(list) do
        if type(k) ~= "number" or k < 1 or k > n or k ~= math.floor(k) then
            return invalid(string.format("points_table must be a list of 1 to %d rows", M.POINTS_ROWS))
        end
    end
    local out = {}
    for i, row in ipairs(list) do
        if type(row) ~= "table" or row.place == nil or row.points == nil then
            return invalid(string.format("points_table row %d needs a place and points", i))
        end
        local place, err = whole(row.place, string.format("points_table row %d place", i), 1, M.POINTS_PLACE_MAX)
        if place == nil then
            return invalid(err)
        end
        local points
        points, err = whole(row.points, string.format("points_table row %d points", i), 0, M.POINTS_VALUE_MAX)
        if points == nil then
            return invalid(err)
        end
        if i == 1 and place ~= 1 then
            return invalid("points_table must start at place 1")
        end
        if i > 1 and place <= out[i - 1].place then
            return invalid(string.format("points_table row %d place must be after row %d place", i, i - 1))
        end
        out[i] = { place = place, points = points }
    end
    return out
end

-- series_points: the points placement p scores with the points table tbl
-- (SERIES_POINTS when nil): those of the last row whose place is p or
-- better, so players tied on a placement score the same. 0 for no
-- placement.
function M.series_points(tbl, p)
    p = tonumber(p)
    if p == nil or p < 1 then
        return 0
    end
    local points = 0
    for _, row in ipairs(tbl or M.SERIES_POINTS) do
        if row.place > p then
            break
        end
        points = row.points
    end
    return points
end

-- The key a player's series results add up under: the account an entrant
-- is linked to, otherwise the name without regard to case (players entered
-- by name in one event and linked in another count as two).
local function series_key(e)
    if type(e.user_id) == "string" and e.user_id ~= "" then
        return "u:" .. e.user_id
    end
    return "n:" .. lower(trim(type(e.name) == "string" and e.name or ""))
end

-- places: t's placement snapshot for its series, {id, series, finished,
-- entrants (how many entered), rows}, the rows {k, n, g, p} (key, name,
-- tag, placement) of the players placed SERIES_PLACES or better, best
-- first and at most SERIES_PLACES of them; players tied on a placement
-- share it, as standings gives it. Taken when t finishes (the server
-- stores it with the finished tournament); the keys hold user ids, so a
-- snapshot is never answered as it is (series_standings leaves them out).
function M.places(t)
    ensure(t)
    local placed = {}
    for i, r in ipairs(M.standings(t)) do
        local p = tonumber(r.placement)
        local e = entrant(t, r.id)
        if p ~= nil and p >= 1 and p <= M.SERIES_PLACES and e ~= nil then
            placed[#placed + 1] = { k = series_key(e), n = e.name, g = tag_of(e), p = p, i = i }
        end
    end
    table.sort(placed, function(a, b)
        if a.p ~= b.p then
            return a.p < b.p
        end
        return a.i < b.i
    end)
    local rows = {}
    for i = 1, math.min(#placed, M.SERIES_PLACES) do
        local r = placed[i]
        rows[i] = { k = r.k, n = r.n, g = r.g, p = r.p }
    end
    return { id = t.id, series = t.series, finished = t.finished, entrants = #t.entrants, rows = rows }
end

-- series_standings: the standings of series (its events in order, its
-- points_table, SERIES_POINTS when it has none, and count_best) from
-- places_by_event (event id -> its places snapshot, or just the rows) and
-- index_by_event (event id -> its index row, for its state). Only the
-- events in series.events whose index row says finished and that have a
-- snapshot count: one undone back to running drops out until it finishes
-- again. Each player (by key) gets points (the sum of the event scores
-- that count: all of them, or with count_best > 0 only the best
-- count_best), events (played), best (the best placement), firsts (events
-- won) and results ({event, p, points, counted}, in series order), with the
-- name and tag of the newest event that counts. The rows are in order of
-- points, best, firsts and events (rows equal on those four share a rank),
-- then name; each is {rank, name, tag, points, events, best, firsts,
-- results, you}, you true on viewer's own row (viewer a user id, or nil).
-- No key or user id is in the answer.
function M.series_standings(series, places_by_event, index_by_event, viewer)
    series = type(series) == "table" and series or {}
    places_by_event = type(places_by_event) == "table" and places_by_event or {}
    index_by_event = type(index_by_event) == "table" and index_by_event or {}
    -- The stored table was checked when saved; a broken one scores as the
    -- default rather than failing the read.
    local tbl = (series.points_table ~= nil and M.clean_points(series.points_table)) or M.SERIES_POINTS
    local best_n = tonumber(series.count_best) or 0
    local players, list = {}, {}
    local seen = {}
    for order, tid in ipairs(type(series.events) == "table" and series.events or {}) do
        local idx, snap = index_by_event[tid], places_by_event[tid]
        if not seen[tid] and type(idx) == "table" and idx.state == "finished" and type(snap) == "table" then
            seen[tid] = true
            local rows = type(snap.rows) == "table" and snap.rows or snap
            local when = tonumber(snap.finished) or tonumber(idx.finished) or 0
            -- One result per player and event (the best, should a snapshot
            -- hold a key twice).
            local mine = {}
            for _, r in ipairs(rows) do
                local p = type(r) == "table" and tonumber(r.p) or nil
                if p ~= nil and p >= 1 and type(r.k) == "string" then
                    if mine[r.k] == nil or p < mine[r.k].p then
                        mine[r.k] = { p = p, n = r.n, g = r.g }
                    end
                end
            end
            for k, r in pairs(mine) do
                local pl = players[k]
                if pl == nil then
                    pl = { k = k, results = {} }
                    players[k] = pl
                    list[#list + 1] = pl
                end
                pl.results[#pl.results + 1] = {
                    event = tid, p = r.p, points = M.series_points(tbl, r.p), counted = true,
                    order = order, when = when, n = r.n, g = r.g,
                }
            end
        end
    end
    for _, pl in ipairs(list) do
        table.sort(pl.results, function(a, b) return a.order < b.order end)
        if best_n > 0 and #pl.results > best_n then
            -- Only the best scores count (the earlier event of two equal).
            local by_score = {}
            for i, r in ipairs(pl.results) do
                by_score[i] = r
            end
            table.sort(by_score, function(a, b)
                if a.points ~= b.points then
                    return a.points > b.points
                end
                return a.order < b.order
            end)
            for i = best_n + 1, #by_score do
                by_score[i].counted = false
            end
        end
        pl.points, pl.events, pl.firsts = 0, #pl.results, 0
        local newest
        for _, r in ipairs(pl.results) do
            if r.counted then
                pl.points = pl.points + r.points
                if newest == nil or r.when > newest.when or (r.when == newest.when and r.order > newest.order) then
                    newest = r
                end
            end
            if pl.best == nil or r.p < pl.best then
                pl.best = r.p
            end
            if r.p == 1 then
                pl.firsts = pl.firsts + 1
            end
        end
        newest = newest or pl.results[#pl.results]
        pl.name = type(newest.n) == "string" and newest.n or ""
        pl.tag = type(newest.g) == "string" and newest.g or ""
    end
    local function ahead(a, b)
        if a.points ~= b.points then
            return a.points > b.points
        end
        if a.best ~= b.best then
            return a.best < b.best
        end
        if a.firsts ~= b.firsts then
            return a.firsts > b.firsts
        end
        return a.events > b.events
    end
    table.sort(list, function(a, b)
        if ahead(a, b) or ahead(b, a) then
            return ahead(a, b)
        end
        local la, lb = lower(a.name), lower(b.name)
        if la ~= lb then
            return la < lb
        end
        return a.k < b.k
    end)
    local me = (type(viewer) == "string" and viewer ~= "") and ("u:" .. viewer) or nil
    local out = {}
    for i, pl in ipairs(list) do
        local rank = i
        if i > 1 and not ahead(list[i - 1], pl) then
            rank = out[i - 1].rank
        end
        local results = {}
        for j, r in ipairs(pl.results) do
            results[j] = { event = r.event, p = r.p, points = r.points, counted = r.counted }
        end
        out[i] = {
            rank = rank, name = pl.name, tag = pl.tag, points = pl.points, events = pl.events,
            best = pl.best, firsts = pl.firsts, results = results, you = me ~= nil and pl.k == me,
        }
    end
    return out
end

-- ---------------------------------------------------------------------------
-- The view a client gets

-- hides: whether players do not see the opponents of a redraw group's
-- sets before the call (hide_opponents; by default as redraw).
function M.hides(t)
    local o = t.options or {}
    if o.hide_opponents ~= nil then
        return o.hide_opponents == true
    end
    return o.redraw == true
end

-- hidden: whether a player does not see set s's players: hide_opponents
-- is on, s is in a redraw group, it is ready or pending, and it is not
-- called (called: a set of the called set ids, or nil).
function M.hidden(t, s, called)
    return M.hides(t) and s.group ~= nil and (s.status == "ready" or s.status == "pending")
        and not (called and called[s.id])
end

-- view: the tournament for a client. organiser adds the keep-apart pairs,
-- the players' claims, the separation reports, the sign-up requests and the
-- user ids entrants are linked to (others see only whether an entrant is
-- linked, and not which setup disputed a set). Every set carries its
-- best_of and round_info ({key, n}, as round_info names it). opts.called
-- is a set of the venue's called set ids: with hide_opponents, others see
-- no players in a redraw group's set until it is called or done (a, b nil
-- and hidden = true). opts.now is the server's time: from when the
-- check-in window is due (window_due) check-in shows open (and used), as
-- the next write makes it, so a game shows it with no write on a read.
-- series is the id of the series t belongs to (none: nil).
function M.view(t, organiser, opts)
    ensure(t)
    local called = type(opts) == "table" and opts.called or nil
    local due = type(opts) == "table" and M.window_due(t, opts.now) or false
    local v = {
        id = t.id, name = t.name, game = t.game, format = t.format, options = copy(t.options),
        rules_text = t.rules_text, state = t.state, phase = t.phase, creator = t.creator,
        admins = copy(t.admins), created = t.created, started = t.started, finished = t.finished,
        starts_at = t.starts_at, checkin_minutes = t.checkin_minutes, series = t.series,
        checkin = { open = t.checkin.open == true or due, used = t.checkin.used == true or due },
        entrants = {}, sets = {}, standings = M.standings(t), organiser = organiser == true,
        rules = copy(t.rules),
    }
    local rt = round_tables(t)
    for _, e in ipairs(t.entrants) do
        v.entrants[#v.entrants + 1] = {
            id = e.id, name = e.name, tag = tag_of(e), team = team_of(e), region = e.region, seed = e.seed,
            points = e.points, linked = (e.user_id or "") ~= "", checked_in = e.checked_in == true, dropped = e.dropped == true,
            absent = e.absent, final_seed = e.final_seed,
            organiser_tag = organiser and e.tag or nil, organiser_team = organiser and e.team or nil,
            user_id = organiser and e.user_id or nil,
        }
    end
    for _, s in ipairs(t.sets) do
        local x = copy(s)
        x.best_of = M.set_best_of(t, s)
        x.round_info = round_info_in(rt, s)
        if not organiser then
            x.claims = nil
            local n = 0
            for _ in pairs(type(s.claims) == "table" and s.claims or {}) do
                n = n + 1
            end
            x.claim_count = n > 0 and n or nil
            if x.dispute then
                x.dispute.setup = nil
            end
            if M.hidden(t, s, called) then
                x.a, x.b, x.a_dead, x.b_dead, x.hidden = nil, nil, nil, nil, true
                x.dispute, x.claim_count = nil, nil
            end
        end
        v.sets[#v.sets + 1] = x
    end
    if t.state == "open" then
        v.draft = copy(t.draft)
        v.draft_error = t.draft_error
        if organiser and t.draft then
            v.draft.broken = M.check(t)
        elseif v.draft then
            v.draft.relaxed = nil
        end
    end
    if t.pools then
        v.pools = copy(t.pools)
    end
    if t.swiss then
        v.swiss = { rounds = t.swiss.rounds, round = t.swiss.round, relaxed = organiser and copy(t.swiss.relaxed) or nil }
    end
    if t.bracket then
        v.bracket = { seeds = copy(t.bracket.seeds), relaxed = organiser and copy(t.bracket.relaxed) or nil }
    end
    if organiser then
        v.keep_apart = copy(t.keep_apart)
        v.draw_relaxed = copy(t.draw_relaxed)
        v.requests = copy(t.requests)
    end
    return v
end

return M
