local nk = require("nakama")

-- IKEMEN GO match rules: who sets the rules a netplay match is played by.
--
-- Ranked matches are played by the rules of the server's creator, never by a
-- player's: IKEMEN_RANKED_RULES (below) sets them, the matchmaker
-- (ikemen_matchmaker.lua) writes them into every ranked ticket, and both
-- games read them from the matched tickets. The host of the session puts the
-- match rules in the settings it sends the other game (src/netplay_rules.go),
-- so both play by them.
--
-- In a lobby, the lobby's settings are the rules: its creator, or the host it
-- passed to, chooses them, and the creator's game adds the other rules it
-- plays by (settings.rules, normalize_lobby below). Quick matches and the old
-- host/join P2P keep the host's own options.
--
-- Settings: IKEMEN_RANKED_RULES in Nakama's runtime.env, a JSON object:
--
--   {"default": {"best_of": 3, "rounds": 2, "time": 99},
--    "games": {"<game id>": {"best_of": 5, "switch_sides": true}}}
--
--   default  the rules of every game without an entry of its own; what it
--            leaves out is the built-in default (DEFAULT below).
--   games    entries of their own, by game id (the game a server profile
--            names, as the game sends it in its tickets); what an entry
--            leaves out comes from default.
-- An entry's fields:
--   best_of                 games in a ranked set: odd, 1 to 99 (3)
--   switch_sides            the players change sides after each match (false)
--   winner_keeps_selection  the winner of a match keeps their characters (false)
--   rounds                  rounds to win a match, 1 to 10 (2)
--   time                    round time, 10 to 999, or -1 for none (99)
--   life                    life in percent, 10 to 300 (100)
--   game_speed              -9 (slowest) to 9 (fastest), 0 normal (0); each
--                           step is 5 frames a second, whatever a game's own
--                           GameSpeedStep
--   max_draw_games          draw games a match allows, -1 (any) to 10 (1)
--   auto_guard, guard_break, dizzy, red_life
--                           the options of those names (false, false, false, true)
-- A value out of its range is clamped, an unknown field or a value of the
-- wrong type is left out, and the server's log says so when it starts. A
-- value that is not JSON gives the built-in rules for every game.

local M = {}

-- The rules' version in the tickets (ranked_rules): a game reads the match
-- rules only from tickets of a version it knows.
M.VERSION = "1"

-- The ranked generation of a ticket (ranked_gen): games that put the
-- server's match rules in their sessions send ranked_client = "2"; the
-- matchmaker pairs ranked tickets of one generation only, so the host of a
-- ranked session always applies the server's rules.
M.CLIENT_GENERATION = "2"

M.DEFAULT = {
    best_of = 3,
    switch_sides = false,
    winner_keeps_selection = false,
    rounds = 2,
    time = 99,
    life = 100,
    game_speed = 0,
    max_draw_games = 1,
    auto_guard = false,
    guard_break = false,
    dizzy = false,
    red_life = true,
}

-- The fields, in the order the log and the tickets list them. kind is
-- "bool", "best_of", "time" or "int" (low to high).
M.FIELDS = {
    { name = "best_of", kind = "best_of" },
    { name = "switch_sides", kind = "bool" },
    { name = "winner_keeps_selection", kind = "bool" },
    { name = "rounds", kind = "int", low = 1, high = 10 },
    { name = "time", kind = "time" },
    { name = "life", kind = "int", low = 10, high = 300 },
    { name = "game_speed", kind = "int", low = -9, high = 9 },
    { name = "max_draw_games", kind = "int", low = -1, high = 10 },
    { name = "auto_guard", kind = "bool" },
    { name = "guard_break", kind = "bool" },
    { name = "dizzy", kind = "bool" },
    { name = "red_life", kind = "bool" },
}

-- The set fields (the rest are match rules, which lobbies have too).
local SET_FIELDS = { best_of = true, switch_sides = true, winner_keeps_selection = true }

local FIELD = {}
for _, f in ipairs(M.FIELDS) do
    FIELD[f.name] = f
end

M.GAME_ID_MAX = 114

local function as_bool(v)
    if type(v) == "boolean" then
        return v
    end
    if v == 1 or v == "1" or v == "true" or v == "yes" then
        return true
    end
    if v == 0 or v == "0" or v == "false" or v == "no" then
        return false
    end
    return nil
end

-- As the client's normalizeRankedBestOf: odd, 1 to 99.
function M.normalize_best_of(value)
    local n = math.floor(tonumber(value) or 3)
    if n < 1 then
        n = 1
    end
    if n % 2 == 0 then
        n = n + 1
    end
    if n > 99 then
        n = 99
    end
    return n
end

-- The value of field f clamped to its range, and whether it had to be
-- changed; nil when v is not a value of the field at all.
local function clamp(f, v)
    if f.kind == "bool" then
        return as_bool(v), false
    end
    local n = tonumber(v)
    if n == nil or n ~= n then
        return nil, false
    end
    local whole = math.floor(n)
    local out = whole
    if f.kind == "best_of" then
        out = M.normalize_best_of(whole)
    elseif f.kind == "time" then
        if whole < 0 then
            out = -1
        elseif whole < 10 then
            out = 10
        elseif whole > 999 then
            out = 999
        end
    else
        if whole < f.low then
            out = f.low
        elseif whole > f.high then
            out = f.high
        end
    end
    return out, out ~= n
end

-- An entry of IKEMEN_RANKED_RULES (where names it in messages) over base:
-- the checked entry, and the problems found (a list of texts).
local function check_entry(where, entry, base, problems)
    local out = {}
    for k, v in pairs(base) do
        out[k] = v
    end
    if type(entry) ~= "table" then
        problems[#problems + 1] = where .. " must be an object"
        return out
    end
    for k, v in pairs(entry) do
        local f = FIELD[k]
        if f == nil then
            problems[#problems + 1] = string.format("%s has an unknown field %s", where, tostring(k))
        else
            local value, changed = clamp(f, v)
            if value == nil then
                problems[#problems + 1] = string.format("%s.%s: %s is not a value of it", where, k, tostring(v))
            else
                if changed then
                    problems[#problems + 1] = string.format("%s.%s: %s became %s", where, k, tostring(v), tostring(value))
                end
                out[k] = value
            end
        end
    end
    return out
end

-- The ranked rules of an IKEMEN_RANKED_RULES value: {default = entry, games
-- = {[game id] = entry}}, and the problems found (a list of texts; empty
-- when the value is valid as it is). A value that is not a JSON object gives
-- the built-in rules.
function M.parse_ranked(text)
    local problems = {}
    local out = { default = check_entry("default", {}, M.DEFAULT, problems), games = {} }
    if text == nil or not string.find(text, "%S") then
        return out, problems
    end
    local ok, value = pcall(nk.json_decode, text)
    if not ok or type(value) ~= "table" then
        problems[#problems + 1] = "it is not a JSON object: the built-in rules apply"
        return out, problems
    end
    for k in pairs(value) do
        if k ~= "default" and k ~= "games" then
            problems[#problems + 1] = string.format("unknown field %s (it has default and games)", tostring(k))
        end
    end
    if value.default ~= nil then
        out.default = check_entry("default", value.default, M.DEFAULT, problems)
    end
    if value.games ~= nil then
        if type(value.games) ~= "table" then
            problems[#problems + 1] = "games must be an object"
        else
            for id, entry in pairs(value.games) do
                if type(id) ~= "string" or id == "" or #id > M.GAME_ID_MAX then
                    problems[#problems + 1] = string.format("games: %s is not a game id (1 to %d bytes)", tostring(id), M.GAME_ID_MAX)
                else
                    out.games[id] = check_entry(string.format("games[%q]", id), entry, out.default, problems)
                end
            end
        end
    end
    return out, problems
end

local cached_text, cached = nil, nil

-- The server's ranked rules (IKEMEN_RANKED_RULES of context.env).
function M.ranked_settings(context)
    local env = (context and context.env) or {}
    local text = env.IKEMEN_RANKED_RULES or ""
    if text ~= cached_text then
        cached = M.parse_ranked(text)
        cached_text = text
    end
    return cached
end

-- The ranked rules of game.
function M.ranked(context, game)
    local s = M.ranked_settings(context)
    return s.games[tostring(game or "")] or s.default
end

local function text_of(v)
    if type(v) == "boolean" then
        return v and "true" or "false"
    end
    return string.format("%d", v)
end

-- The ticket properties of ranked rules: ranked_<field> for each field, and
-- ranked_rules = VERSION. Each is a string, as the matchmaker's string
-- properties are.
function M.ticket_properties(rules)
    local props = { ranked_rules = M.VERSION }
    for _, f in ipairs(M.FIELDS) do
        local v = rules[f.name]
        if v == nil then
            v = M.DEFAULT[f.name]
        end
        props["ranked_" .. f.name] = text_of(v)
    end
    return props
end

-- The match rules of ranked rules (no set fields), for the session's label
-- and the set's record.
function M.match_part(rules)
    local out = {}
    for _, f in ipairs(M.FIELDS) do
        if not SET_FIELDS[f.name] and rules[f.name] ~= nil then
            out[f.name] = rules[f.name]
        end
    end
    return out
end

-- The match rules a lobby's creator sends (settings.rules) as the lobby keeps
-- them: the match rule fields with a valid value, clamped; others are left
-- out. v is the rules' version: a game uses rules of a version it knows.
-- base (the lobby's rules so far) when input is not a table, as from a game
-- older than these rules; nil when input has no valid field.
function M.normalize_lobby(input, base)
    if type(input) ~= "table" then
        return base
    end
    local out = { v = 1 }
    local any = false
    for _, f in ipairs(M.FIELDS) do
        if not SET_FIELDS[f.name] then
            local value = clamp(f, input[f.name])
            if value ~= nil then
                out[f.name] = value
                any = true
            end
        end
    end
    if not any then
        return nil
    end
    return out
end

-- What the rules are, for the server's log.
function M.describe(rules)
    local parts = {}
    for _, f in ipairs(M.FIELDS) do
        parts[#parts + 1] = f.name .. "=" .. text_of(rules[f.name])
    end
    return table.concat(parts, " ")
end

function M.describe_settings(s)
    local ids = {}
    for id in pairs(s.games) do
        ids[#ids + 1] = id
    end
    table.sort(ids)
    local text = "ranked rules: " .. M.describe(s.default)
    for _, id in ipairs(ids) do
        text = text .. string.format("; game %q: %s", id, M.describe(s.games[id]))
    end
    return text
end

-- When the server starts: the rules in effect, and what was wrong with the
-- value given. Nakama runs only the first function a server's modules give
-- nk.run_once, which is ikemen_levels.lua's: that one calls this.
function M.log_settings(context)
    local text = ((context and context.env) or {}).IKEMEN_RANKED_RULES
    local s, problems = M.parse_ranked(text)
    for _, p in ipairs(problems) do
        nk.logger_warn("ikemen match rules: IKEMEN_RANKED_RULES: " .. p)
    end
    local source = (text == nil or text == "") and " (IKEMEN_RANKED_RULES is not set: the built-in rules)" or ""
    nk.logger_info("ikemen match rules: " .. M.describe_settings(s) .. source)
end

return M
