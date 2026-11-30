local nk = require("nakama")
local levels = require("ikemen_levels")

-- IKEMEN GO ranking settings: how each game's ranked ratings work, set by
-- the server's runner without editing the modules.
--
-- IKEMEN_RANKING in Nakama's runtime.env is a JSON object:
--
--   {"default": entry, "games": {"<game id>": entry}}
--
-- An entry picks a preset and changes any of its fields:
--
--   {"preset": "elo_upset_rule",
--    "rating": {"k_factor": 32, "initial_rating": 1000, ...},
--    "levels": {"label": "Power level", "start": 9001, "top": 1000000000},
--    "titles": [{"name": "God of Destruction", "top": 10, "min_wins": 100}],
--    "upset_margin": 100}
--
-- How a game's settings are made, lowest layer first:
--   1. the preset: the game entry's own, else default's, else classic_elo;
--   2. GAME_CONFIG of ikemen_rating.lua (rating fields), for the game;
--   3. IKEMEN_LEVELS (ikemen_levels.lua): the label, start, top and titles;
--   4. IKEMEN_RANKING's default, unless the game entry names its own preset;
--   5. IKEMEN_RANKING's entry for the game.
-- Objects (rating, levels) merge field by field; titles replace the whole
-- list ([] gives none); levels.start and levels.top go together.
--
-- Validation is lenient and never stops the server: a field that is not
-- valid is left out, so the layer below decides it, and the server logs
-- why when it starts. A title that is not valid is left out alone. The
-- server also logs one line per game with the settings in effect.
--
-- This module registers nothing. It holds the settings, the Elo maths, the
-- levels made from a rating, the players' accomplishment stats and the
-- titles. ikemen_rating.lua stores the ratings and uses it.

local M = {}

M.GAME_ID_MAX = 114
M.TITLES_MAX = 32
M.TITLE_TOP_MAX = 1000
M.KEY_MAX = 24
M.DESCRIPTION_MAX = 96
-- The pair window: sets against the same opponent within this many hours
-- count in one window (kept in the pair object for later use).
M.PAIR_WINDOW_HOURS = 24

local MAX_LEVEL = levels.MAX
local WHOLE = 4503599627370496

-- ---------------------------------------------------------------------------
-- Presets

local function copy(v)
    if type(v) ~= "table" then
        return v
    end
    local out = {}
    for k, e in pairs(v) do
        out[k] = copy(e)
    end
    return out
end

M.PRESET_ORDER = { "classic_elo", "elo_upset_rule" }

M.PRESETS = {
    -- Classic, symmetric Elo: the loser loses what the winner gains.
    classic_elo = {
        rating = {
            system = "elo",
            initial_rating = 1000,
            rating_scale = 400,
            k_factor = 32,
            upset_loss = "elo",
            provisional_sets = 0,
            provisional_k_factor = 48,
        },
        levels = { label = levels.DEFAULT_LABEL, span = 1000 },
        titles = {},
        upset_margin = 100,
    },
}
M.PRESETS.elo_upset_rule = copy(M.PRESETS.classic_elo)
M.PRESETS.elo_upset_rule.rating.upset_loss = "regular"

M.PRESET_NAMES = {
    classic_elo = "classic Elo",
    elo_upset_rule = "Elo with the upset rule",
}

-- ---------------------------------------------------------------------------
-- Schema: every field an entry can have, its type, range and meaning. It
-- drives validation and -server-check-ranking.

local function field(name, kind, opts)
    opts = opts or {}
    opts.name, opts.kind = name, kind
    return opts
end

M.SCHEMA = {
    field("preset", "enum", { values = M.PRESET_ORDER, help = "The base values: classic_elo or elo_upset_rule." }),
    field("rating", "object", {
        help = "How a ranked set changes the ratings.",
        fields = {
            field("system", "enum", { values = { "elo" }, help = "The rating system: elo." }),
            field("initial_rating", "number", { min = 0, max = 10000, help = "The rating a new player starts with." }),
            field("rating_scale", "number", { min = 100, max = 2000, help = "The Elo scale: a player this far above another is expected to win 10 times out of 11." }),
            field("k_factor", "number", { min = 1, max = 200, help = "The Elo K-factor: the most a set can change a rating." }),
            field("upset_loss", "enum", { values = { "elo", "regular" }, help = "What the loser of an upset loses: elo (what the winner gains) or regular (at most K / 2)." }),
            field("provisional_sets", "whole", { min = 0, max = 100, help = "A player's first sets that use provisional_k_factor (0: none)." }),
            field("provisional_k_factor", "number", { min = 1, max = 200, help = "The K-factor of a player's first provisional_sets sets." }),
            field("floor", "number", { min = 0, max = 10000, help = "No loss takes a rating below it (at most initial_rating)." }),
            field("max_change", "number", { min = 1, max = 10000, help = "The most one set can add to or take from a rating." }),
        },
    }),
    field("levels", "object", {
        help = "The number players see for their rating.",
        fields = {
            field("label", "name", { help = "The name of the number, 1 to 32 characters." }),
            field("start", "number", { min = 1, max = MAX_LEVEL, help = "The level of a new player (with top)." }),
            field("top", "number", { min = 1, max = MAX_LEVEL, help = "The level span rating points above a new player (with start)." }),
            field("span", "number", { min = 1, max = 100000, help = "The rating distance from start to top." }),
        },
    }),
    field("titles", "titles", { help = "Titles for accomplishments (up to 32, hardest first)." }),
    field("upset_margin", "number", { min = 0, max = 2000, help = "How far below the loser a winner must have been for the set to count as an upset win." }),
}

-- Title fields: whole numbers unless said otherwise.
M.TITLE_CONDITIONS = {
    { name = "top", kind = "whole", min = 1, max = M.TITLE_TOP_MAX, live = true },
    { name = "min_wins", kind = "whole", min = 0, max = 1000000000 },
    { name = "min_sets", kind = "whole", min = 0, max = 1000000000 },
    { name = "min_level", kind = "number", min = 0, max = MAX_LEVEL, live = true },
    { name = "min_peak_level", kind = "number", min = 0, max = MAX_LEVEL },
    { name = "min_streak", kind = "whole", min = 1, max = 1000000, live = true },
    { name = "min_best_streak", kind = "whole", min = 1, max = 1000000 },
    { name = "min_upsets", kind = "whole", min = 1, max = 1000000000 },
    { name = "min_best_upset", kind = "number", min = 0, max = 100000 },
    { name = "min_opponents", kind = "whole", min = 1, max = 1000000000 },
    { name = "min_win_rate", kind = "number", min = 0, max = 100 },
    { name = "max_idle_days", kind = "whole", min = 1, max = 3650, live = true },
}
local TITLE_OTHER = { "name", "key", "description", "keep", "hidden" }

local function index_schema(list)
    local out = {}
    for _, f in ipairs(list) do
        out[f.name] = f
        if f.fields ~= nil then
            f.index = index_schema(f.fields)
        end
    end
    return out
end
local SCHEMA_INDEX = index_schema(M.SCHEMA)
local CONDITION_INDEX = {}
for _, c in ipairs(M.TITLE_CONDITIONS) do
    CONDITION_INDEX[c.name] = c
end

-- ---------------------------------------------------------------------------
-- Texts

local function characters(text)
    local n = 0
    for i = 1, #text do
        local b = string.byte(text, i)
        if b < 0x80 or b >= 0xC0 then
            n = n + 1
        end
    end
    return n
end

local function has_control(text)
    for i = 1, #text do
        local b = string.byte(text, i)
        if b < 0x20 or b == 0x7F then
            return true
        end
        if b == 0xC2 then
            local c = string.byte(text, i + 1)
            if c ~= nil and c >= 0x80 and c <= 0x9F then
                return true
            end
        end
    end
    return false
end

-- text without its surrounding spaces when it has 1 to limit characters and
-- no control character; or nil.
local function clean_text(text, limit, allow_empty)
    if type(text) ~= "string" then
        return nil
    end
    local s = text:gsub("^%s+", ""):gsub("%s+$", "")
    local n = characters(s)
    if (n < 1 and not allow_empty) or n > limit or has_control(s) then
        return nil
    end
    return s
end
M.clean_text = clean_text

local function number_text(v)
    if v == math.floor(v) and v > -WHOLE * 2 and v < WHOLE * 2 then
        return string.format("%d", v)
    end
    return tostring(v)
end

-- A number as the log writes it: whole numbers with thousands separators.
local function grouped(v)
    if v == math.floor(v) and v > -WHOLE * 2 and v < WHOLE * 2 then
        return levels.format(v)
    end
    return tostring(v)
end

local function show(v)
    local t = type(v)
    if t == "string" then
        return string.format("%q", v)
    elseif t == "number" then
        return number_text(v)
    elseif t == "table" then
        if v[1] ~= nil then
            return "a list"
        end
        return "an object"
    end
    return tostring(v)
end

-- The edit distance of a and b (at most 3 matters).
local function distance(a, b)
    local prev = {}
    for j = 0, #b do
        prev[j] = j
    end
    for i = 1, #a do
        local cur = { [0] = i }
        for j = 1, #b do
            local cost = (string.byte(a, i) == string.byte(b, j)) and 0 or 1
            cur[j] = math.min(prev[j] + 1, cur[j - 1] + 1, prev[j - 1] + cost)
        end
        prev = cur
    end
    return prev[#b]
end

-- The known name nearest to name (edit distance at most 2), or nil.
local function nearest(name, names)
    local best, best_d = nil, 3
    for _, n in ipairs(names) do
        local d = distance(tostring(name), n)
        if d < best_d then
            best, best_d = n, d
        end
    end
    return best
end

local function unknown_text(name, names)
    local near = nearest(name, names)
    if near ~= nil then
        return string.format("unknown field (did you mean %s?)", near)
    end
    return "unknown field"
end

local function names_of(list)
    local out = {}
    for _, f in ipairs(list) do
        out[#out + 1] = f.name
    end
    return out
end

local function sorted_keys(t)
    local keys = {}
    for k in pairs(t) do
        keys[#keys + 1] = tostring(k)
    end
    table.sort(keys)
    return keys
end

local function is_list(v)
    if type(v) ~= "table" then
        return false
    end
    local n = 0
    for k in pairs(v) do
        if type(k) ~= "number" or k < 1 or k ~= math.floor(k) then
            return false
        end
        n = n + 1
    end
    return n == #v
end

local function is_object(v)
    if type(v) ~= "table" then
        return false
    end
    return next(v) == nil or not is_list(v)
end

-- ---------------------------------------------------------------------------
-- Validation

-- A value of spec: the value, or nil and what is wrong.
local function check_value(spec, v)
    local kind = spec.kind
    if kind == "number" or kind == "whole" then
        if type(v) ~= "number" or v ~= v or v == math.huge or v == -math.huge then
            return nil, string.format("%s is not a number", show(v))
        end
        if kind == "whole" and v ~= math.floor(v) then
            return nil, string.format("%s is not a whole number", show(v))
        end
        if spec.min ~= nil and v < spec.min then
            return nil, string.format("%s is less than %s", show(v), number_text(spec.min))
        end
        if spec.max ~= nil and v > spec.max then
            return nil, string.format("%s is more than %s", show(v), number_text(spec.max))
        end
        return v
    elseif kind == "enum" then
        for _, value in ipairs(spec.values) do
            if v == value then
                return v
            end
        end
        return nil, string.format("%s is not one of %s", show(v), table.concat(spec.values, ", "))
    elseif kind == "name" then
        local s = clean_text(v, levels.LABEL_MAX)
        if s == nil then
            return nil, string.format("%s must be text of 1 to %d characters, none of them a control character", show(v), levels.LABEL_MAX)
        end
        return s
    elseif kind == "bool" then
        if type(v) ~= "boolean" then
            return nil, string.format("%s is not true or false", show(v))
        end
        return v
    end
    return nil, "unknown kind"
end

-- The key a title gets from its name: lower case, every run of other
-- characters an underscore, at most KEY_MAX characters.
function M.title_key(name)
    local key = string.lower(tostring(name or "")):gsub("[^a-z0-9]+", "_")
    key = key:gsub("^_+", ""):gsub("_+$", "")
    key = string.sub(key, 1, M.KEY_MAX):gsub("_+$", "")
    return key
end

local function valid_key(key)
    return type(key) == "string" and #key >= 1 and #key <= M.KEY_MAX and not string.find(key, "[^a-z0-9_]")
end

-- A title of an entry: the title, or nil and what is wrong.
local function check_title(t)
    if not is_object(t) then
        return nil, "must be an object"
    end
    local known = names_of(M.TITLE_CONDITIONS)
    for _, n in ipairs(TITLE_OTHER) do
        known[#known + 1] = n
    end
    for _, k in ipairs(sorted_keys(t)) do
        if CONDITION_INDEX[k] == nil and k ~= "name" and k ~= "key" and k ~= "description" and k ~= "keep" and k ~= "hidden" then
            return nil, string.format("%s: %s", k, unknown_text(k, known))
        end
    end
    local out = {}
    out.name = clean_text(t.name, levels.LABEL_MAX)
    if out.name == nil then
        return nil, string.format("name must have 1 to %d characters, none of them a control character", levels.LABEL_MAX)
    end
    if t.key ~= nil then
        if not valid_key(t.key) then
            return nil, string.format("key %s must be 1 to %d of a-z, 0-9 and _", show(t.key), M.KEY_MAX)
        end
        out.key = t.key
    else
        out.key = M.title_key(out.name)
        if out.key == "" then
            return nil, "its name gives no key (it needs a letter or digit a-z, 0-9): give it a key"
        end
    end
    if t.description ~= nil then
        out.description = clean_text(t.description, M.DESCRIPTION_MAX)
        if out.description == nil then
            return nil, string.format("description must have 1 to %d characters, none of them a control character", M.DESCRIPTION_MAX)
        end
    end
    for _, flag in ipairs({ "keep", "hidden" }) do
        if t[flag] ~= nil then
            local v, err = check_value({ kind = "bool" }, t[flag])
            if v == nil then
                return nil, flag .. ": " .. err
            end
            out[flag] = v or nil
        end
    end
    local conditions = 0
    for _, c in ipairs(M.TITLE_CONDITIONS) do
        if t[c.name] ~= nil then
            local v, err = check_value(c, t[c.name])
            if v == nil then
                return nil, c.name .. ": " .. err
            end
            if out.keep and c.live then
                return nil, string.format("a kept title cannot use %s, which can stop holding", c.name)
            end
            out[c.name] = v
            conditions = conditions + 1
        end
    end
    if conditions == 0 then
        return nil, "it needs at least one condition (top, min_wins, min_sets, ...)"
    end
    if out.min_win_rate ~= nil and (out.min_sets == nil or out.min_sets < 1) then
        return nil, "min_win_rate needs min_sets of at least 1"
    end
    return out
end

-- The titles of an entry (where names it), and problems. A value that is
-- not a list, or one with too many titles, gives nil: the layer below
-- decides the titles. A title that is not valid is left out alone.
local function check_titles(where, list, problems)
    if not is_list(list) then
        problems[#problems + 1] = { where = where .. ".titles", text = "must be a list", path = "titles" }
        return nil
    end
    if #list > M.TITLES_MAX then
        problems[#problems + 1] = { where = where .. ".titles", text = string.format("has %d titles, at most %d", #list, M.TITLES_MAX), path = "titles" }
        return nil
    end
    local out, keys = {}, {}
    for i, t in ipairs(list) do
        local at = string.format("%s.titles[%d]", where, i)
        if type(t) == "table" and type(t.name) == "string" then
            at = string.format("%s (%q)", at, t.name)
        end
        local title, err = check_title(t)
        if title ~= nil and keys[title.key] then
            err = string.format("key %q is already the key of another title", title.key)
            title = nil
        end
        if title == nil then
            problems[#problems + 1] = { where = at, text = err .. "; that title is left out" }
        else
            keys[title.key] = true
            out[#out + 1] = title
        end
    end
    return out
end

-- An object of the schema (spec), as given in an entry (where names it):
-- the fields with a valid value. What is wrong goes to problems, with the
-- field's path for the fallback text.
local function check_object(where, path, spec_list, index, raw, problems)
    local out = {}
    if not is_object(raw) then
        problems[#problems + 1] = { where = where, text = string.format("%s is not an object; left out", show(raw)) }
        return out
    end
    local pair_errors = {}
    for _, k in ipairs(sorted_keys(raw)) do
        local spec = index[k]
        local v = raw[k]
        local at = where .. "." .. k
        local p = (path == "") and k or (path .. "." .. k)
        if spec == nil and path == "" and (k == "default" or k == "games") then
            problems[#problems + 1] = { where = at, text = "default and games go at the top of IKEMEN_RANKING, not in an entry; left out" }
        elseif spec == nil then
            local names = names_of(spec_list)
            if path == "" then
                names[#names + 1] = "default"
                names[#names + 1] = "games"
            end
            problems[#problems + 1] = { where = at, text = unknown_text(k, names) .. "; left out" }
        elseif spec.kind == "object" then
            out[k] = check_object(at, p, spec.fields, spec.index, v, problems)
        elseif spec.kind == "titles" then
            out[k] = check_titles(where, v, problems)
        else
            local value, err = check_value(spec, v)
            if value ~= nil then
                out[k] = value
            elseif path == "levels" and (k == "start" or k == "top") then
                pair_errors[#pair_errors + 1] = k .. " " .. err
            else
                problems[#problems + 1] = { where = at, text = err, path = p }
            end
        end
    end
    -- levels.start and levels.top: both valid, top more than start, or
    -- neither.
    if path == "levels" and (raw.start ~= nil or raw.top ~= nil) then
        if out.start == nil or out.top == nil or out.top <= out.start then
            local why = "start and top go together, as numbers, top more than start"
            if #pair_errors > 0 then
                why = table.concat(pair_errors, ", ")
            end
            problems[#problems + 1] = { where = where, text = why .. "; both left out", path = "levels.start" }
            out.start, out.top = nil, nil
        end
    end
    return out
end

local function check_entry(where, raw, problems)
    return check_object(where, "", M.SCHEMA, SCHEMA_INDEX, raw, problems)
end

-- The settings of an IKEMEN_RANKING value: {default = entry, games =
-- {[game id] = entry}}, each entry with only its valid fields, and the
-- problems found ({where, text, path}: path, when given, names the field
-- whose lower layer decides instead).
function M.parse(text)
    local problems = {}
    local out = { default = {}, games = {}, set = false }
    if text == nil or not string.find(text, "%S") then
        return out, problems
    end
    out.set = true
    local ok, value = pcall(nk.json_decode, text)
    if not ok or not is_object(value) then
        problems[#problems + 1] = { where = "IKEMEN_RANKING", text = "it is not a JSON object; the built-in settings apply" }
        return out, problems
    end
    for _, k in ipairs(sorted_keys(value)) do
        if SCHEMA_INDEX[k] ~= nil then
            problems[#problems + 1] = { where = k, text = 'this is a field of an entry: put it under "default" ({"default": {...}}); left out' }
        elseif k ~= "default" and k ~= "games" then
            problems[#problems + 1] = { where = k, text = unknown_text(k, { "default", "games" }) .. " (it has default and games); left out" }
        end
    end
    if value.default ~= nil then
        out.default = check_entry("default", value.default, problems)
    end
    if value.games ~= nil then
        if not is_object(value.games) then
            problems[#problems + 1] = { where = "games", text = "must be an object; left out" }
        else
            for _, id in ipairs(sorted_keys(value.games)) do
                local where = string.format("games[%q]", id)
                if id == "" or #id > M.GAME_ID_MAX then
                    problems[#problems + 1] = { where = where, text = string.format("is not a game id (1 to %d bytes); left out", M.GAME_ID_MAX) }
                else
                    out.games[id] = check_entry(where, value.games[id], problems)
                end
            end
        end
    end
    for _, p in ipairs(problems) do
        if p.game == nil then
            local id = string.match(p.where, '^games%["(.-)"%]')
            p.game = id
        end
    end
    return out, problems
end

-- ---------------------------------------------------------------------------
-- Resolving a game's settings

-- ikemen_rating.lua's GAME_CONFIG (rating fields per game), which it hands
-- over when it loads.
local rating_game_config = {}

function M.use_rating_game_config(t)
    rating_game_config = t or {}
end

function M.rating_game_config()
    return rating_game_config
end

local function env_of(context)
    return (context and context.env) or {}
end

-- Nothing here keeps state that changes after the modules load: Nakama
-- shares the modules' local tables and upvalues between the Lua runtimes
-- it runs at the same time, so a table written while the server runs can
-- be written by two of them at once (a fatal error in Nakama). The
-- settings are made once, when the modules load (M.prepare), and only read
-- after that.

local function settings_of(text)
    return M.parse(text or "")
end

-- IKEMEN_LEVELS as ikemen_levels.lua reads it, or nil when it is not set or
-- not valid (then it gives nothing).
local function legacy_levels(text)
    text = text or ""
    if string.find(text, "%S") then
        return levels.parse(text)
    end
    return nil
end

-- Sets a field of cfg (path "a.b") to v, with its source.
local function put(cfg, path, v, source)
    local head, rest = string.match(path, "^([^.]+)%.(.+)$")
    if head == nil then
        cfg[path] = v
    else
        cfg[head] = cfg[head] or {}
        cfg[head][rest] = v
    end
    cfg.sources[path] = source
end

local function get(cfg, path)
    local head, rest = string.match(path, "^([^.]+)%.(.+)$")
    if head == nil then
        return cfg[path]
    end
    return cfg[head] and cfg[head][rest]
end

-- Merges an entry (valid fields only) into cfg.
local function merge(cfg, entry, source)
    for _, f in ipairs(M.SCHEMA) do
        local v = entry[f.name]
        if v ~= nil and f.name ~= "preset" then
            if f.kind == "object" then
                for _, sub in ipairs(f.fields) do
                    if v[sub.name] ~= nil then
                        put(cfg, f.name .. "." .. sub.name, v[sub.name], source)
                    end
                end
            else
                put(cfg, f.name, copy(v), source)
            end
        end
    end
end

local function legacy_titles(list)
    local out = {}
    for _, t in ipairs(list or {}) do
        out[#out + 1] = { key = M.title_key(t.name), name = t.name, top = t.top, min_wins = t.min_wins }
    end
    return out
end

local function titles_names(list)
    local names = {}
    for _, t in ipairs(list or {}) do
        names[#names + 1] = string.format("%q", t.name)
    end
    return table.concat(names, ", ")
end

local GAME_CONFIG_FIELDS = { "initial_rating", "k_factor", "rating_scale", "upset_loss", "provisional_sets", "provisional_k_factor", "floor", "max_change" }

-- The settings of game (nil: the default) under context's runtime.env, made
-- fresh. notes collects what resolving found wrong or overridden.
local function build(env, game)
    local s = settings_of(env.IKEMEN_RANKING)
    local own = game ~= nil and s.games[game] or nil
    local preset = (own and own.preset) or s.default.preset or "classic_elo"
    local cfg = copy(M.PRESETS[preset])
    cfg.preset = preset
    cfg.sources = {}
    cfg.notes = {}
    local preset_source = "the preset " .. preset
    for _, f in ipairs(M.SCHEMA) do
        if f.kind == "object" then
            for _, sub in ipairs(f.fields) do
                cfg.sources[f.name .. "." .. sub.name] = preset_source
            end
        else
            cfg.sources[f.name] = preset_source
        end
    end

    -- 2. GAME_CONFIG of ikemen_rating.lua.
    local coded = game ~= nil and rating_game_config[game] or nil
    if type(coded) == "table" then
        for _, k in ipairs(GAME_CONFIG_FIELDS) do
            if coded[k] ~= nil then
                local v, err = check_value(SCHEMA_INDEX.rating.index[k], coded[k])
                if v == nil then
                    cfg.notes[#cfg.notes + 1] = string.format("GAME_CONFIG[%q].%s: %s; left out", game, k, err)
                else
                    put(cfg, "rating." .. k, v, "GAME_CONFIG")
                end
            end
        end
    end

    -- 3. IKEMEN_LEVELS.
    local legacy = nil
    local lv = legacy_levels(env.IKEMEN_LEVELS)
    if lv ~= nil then
        local entry = (game ~= nil and lv.games[game]) or lv.default
        legacy = {}
        if entry.label ~= nil then
            put(cfg, "levels.label", entry.label, "IKEMEN_LEVELS")
            if entry.label ~= levels.DEFAULT_LABEL then
                legacy["levels.label"] = entry.label
            end
        end
        if entry.start ~= nil then
            put(cfg, "levels.start", entry.start, "IKEMEN_LEVELS")
            put(cfg, "levels.top", entry.top, "IKEMEN_LEVELS")
            legacy["levels.start"], legacy["levels.top"] = entry.start, entry.top
        end
        if entry.titles ~= nil and #entry.titles > 0 then
            put(cfg, "titles", legacy_titles(entry.titles), "IKEMEN_LEVELS")
            legacy.titles = cfg.titles
        end
    end

    -- 4 and 5. IKEMEN_RANKING.
    if not (own and own.preset) then
        merge(cfg, s.default, "IKEMEN_RANKING's default")
    end
    if own ~= nil then
        merge(cfg, own, string.format("IKEMEN_RANKING's games[%q]", game))
    end

    -- Values that do not fit together.
    local r = cfg.rating
    if r.floor ~= nil and r.floor > r.initial_rating then
        cfg.notes[#cfg.notes + 1] = string.format("rating.floor %s is more than initial_rating %s; no floor",
            number_text(r.floor), number_text(r.initial_rating))
        r.floor = nil
    end
    cfg.levels.span = cfg.levels.span or 1000

    -- IKEMEN_LEVELS values that IKEMEN_RANKING overrides with others.
    if legacy ~= nil then
        local differ = {}
        for _, path in ipairs({ "levels.label", "levels.start", "levels.top" }) do
            local was = legacy[path]
            if was ~= nil and string.find(cfg.sources[path] or "", "^IKEMEN_RANKING") and get(cfg, path) ~= was then
                differ[#differ + 1] = string.format("%s %s vs %s", path, show(get(cfg, path)), show(was))
            end
        end
        if legacy.titles ~= nil and string.find(cfg.sources.titles or "", "^IKEMEN_RANKING")
            and titles_names(cfg.titles) ~= titles_names(legacy.titles) then
            differ[#differ + 1] = string.format("titles [%s] vs [%s]", titles_names(cfg.titles), titles_names(legacy.titles))
        end
        if #differ > 0 then
            cfg.notes[#cfg.notes + 1] = "IKEMEN_LEVELS is overridden: IKEMEN_RANKING sets " .. table.concat(differ, "; ")
        end
    end

    cfg.uses_rank = false
    cfg.keep_titles = false
    for _, t in ipairs(cfg.titles) do
        if t.top ~= nil then
            cfg.uses_rank = true
        end
        if t.keep then
            cfg.keep_titles = true
        end
    end
    return cfg
end

local function env_key(env)
    return tostring(env.IKEMEN_RANKING or "") .. "\1" .. tostring(env.IKEMEN_LEVELS or "")
end

-- The settings made when the modules loaded: {key, default, games = {[id]
-- = settings}}, for the server's runtime.env. Never changed after.
local prepared = nil

local named_games

-- Makes the settings of every game the server's runtime.env (context's)
-- names, and of the default, which every other game has. Called once, when
-- the modules load (ikemen_rating.lua, with the start-up context).
function M.prepare(context)
    local env = env_of(context)
    local p = { key = env_key(env), default = build(env, nil), games = {} }
    for _, id in ipairs(named_games(env)) do
        p.games[id] = build(env, id)
    end
    prepared = p
end

-- The settings of game (a game id; nil or "" for the default) on the server
-- whose runtime.env context has (no context: the built-in settings with
-- GAME_CONFIG). The settings made when the modules loaded, for the
-- server's runtime.env; made afresh for another (a test's, the offline
-- check's).
function M.resolve(context, game)
    local env = env_of(context)
    if game == "" then
        game = nil
    end
    if game ~= nil then
        game = tostring(game)
    end
    local p = prepared
    if p ~= nil and p.key == env_key(env) then
        if game == nil then
            return p.default
        end
        local cfg = p.games[game]
        if cfg ~= nil then
            return cfg
        end
        if rating_game_config[game] == nil then
            return p.default
        end
    end
    return build(env, game)
end

-- ---------------------------------------------------------------------------
-- Elo

-- The Elo changes of a set: a winner rated w (with gw sets played before
-- it) beat a loser rated l (gl sets): the winner's gain and the loser's
-- loss, both at least 0, by r (a resolved rating object).
function M.elo_changes(r, w, l, gw, gl)
    local provisional = tonumber(r.provisional_sets) or 0
    local kw, kl = r.k_factor, r.k_factor
    if provisional > 0 then
        if (tonumber(gw) or 0) < provisional then
            kw = r.provisional_k_factor
        end
        if (tonumber(gl) or 0) < provisional then
            kl = r.provisional_k_factor
        end
    end
    local expected_w = 1 / (1 + math.pow(10, (l - w) / r.rating_scale))
    local gain = kw * (1 - expected_w)
    local loss = kl * (1 - expected_w)
    if w < l and r.upset_loss == "regular" then
        -- An upset under the upset rule: the regular amount, K / 2, at most.
        loss = math.min(loss, kl / 2)
    end
    if r.max_change ~= nil then
        gain = math.min(gain, r.max_change)
        loss = math.min(loss, r.max_change)
    end
    return gain, loss
end

-- The loser's new rating: rating less loss, but not below the floor (a
-- rating below it already does not drop further, and is never raised).
function M.after_loss(r, rating, loss)
    local v = rating - loss
    if r.floor ~= nil and v < r.floor then
        v = math.max(v, math.min(r.floor, rating))
    end
    return v
end

-- ---------------------------------------------------------------------------
-- Score and levels

-- The score a player is ranked and levelled by: their rating.
function M.score(cfg, record)
    return tonumber(record and record.rating) or cfg.rating.initial_rating
end

-- The level of a score: ikemen_levels.lua's formula, measured from the
-- initial rating over levels.span.
function M.level_of(cfg, score)
    return levels.level_of(cfg.levels, score - cfg.rating.initial_rating + 1000)
end

-- ---------------------------------------------------------------------------
-- Stats

M.STATS = { "streak", "best_streak", "upset_wins", "best_upset", "opponents" }

-- Fills the stats a record lacks (a record from before them): 0, and the
-- peak its rating now.
function M.fill_stats(cfg, record)
    for _, k in ipairs(M.STATS) do
        record[k] = tonumber(record[k]) or 0
    end
    local score = M.score(cfg, record)
    record.peak = math.max(tonumber(record.peak) or score, score)
    record.peak_rating = math.max(tonumber(record.peak_rating) or record.rating, record.rating, cfg.rating.initial_rating)
    if type(record.earned) ~= "table" then
        record.earned = nil
    end
    return record
end

-- After a set: winner w and loser l (records with the new ratings and
-- counts), wb and lb their records before it; new_pair when the two had not
-- met before; now in Unix seconds.
function M.update_stats(cfg, w, l, wb, lb, new_pair, now)
    M.fill_stats(cfg, wb)
    M.fill_stats(cfg, lb)
    for _, k in ipairs(M.STATS) do
        w[k], l[k] = wb[k], lb[k]
    end
    w.streak = math.max(wb.streak, 0) + 1
    l.streak = math.min(lb.streak, 0) - 1
    w.best_streak = math.max(wb.best_streak, w.streak)
    for _, pair in ipairs({ { w, wb }, { l, lb } }) do
        local rec, before = pair[1], pair[2]
        rec.peak = math.max(before.peak, M.score(cfg, rec))
        rec.peak_rating = math.max(before.peak_rating, rec.rating)
        if new_pair then
            rec.opponents = before.opponents + 1
        end
        if tonumber(rec.first_set) == nil then
            rec.first_set = now
        end
        rec.last_set = now
        rec.v = 2
    end
    local gap = lb.rating - wb.rating
    if gap > 0 then
        w.best_upset = math.max(wb.best_upset, gap)
        if gap >= cfg.upset_margin then
            w.upset_wins = wb.upset_wins + 1
        end
    end
end

-- ---------------------------------------------------------------------------
-- Titles

-- What a title is checked against: a record's (and leaderboard entry's)
-- numbers, the player's rank (nil: none, or not looked up) and the time.
function M.facts(cfg, record, rank, now)
    record = record or {}
    local score = M.score(cfg, record)
    local f = {
        rank = tonumber(rank),
        wins = tonumber(record.wins) or 0,
        games = tonumber(record.games) or 0,
        streak = tonumber(record.streak) or 0,
        best_streak = tonumber(record.best_streak) or 0,
        upset_wins = tonumber(record.upset_wins) or 0,
        best_upset = tonumber(record.best_upset) or 0,
        opponents = tonumber(record.opponents) or 0,
        last_set = tonumber(record.last_set),
        now = now,
        earned = {},
    }
    f.level = M.level_of(cfg, score)
    f.peak_level = M.level_of(cfg, math.max(tonumber(record.peak) or score, score))
    if type(record.earned) == "table" then
        for _, k in ipairs(record.earned) do
            f.earned[tostring(k)] = true
        end
    end
    return f
end

-- Whether f meets every condition of title t.
function M.title_met(t, f)
    if t.top ~= nil and (f.rank == nil or f.rank < 1 or f.rank > t.top) then
        return false
    end
    if t.min_wins ~= nil and f.wins < t.min_wins then return false end
    if t.min_sets ~= nil and f.games < t.min_sets then return false end
    if t.min_level ~= nil and f.level < t.min_level then return false end
    if t.min_peak_level ~= nil and f.peak_level < t.min_peak_level then return false end
    if t.min_streak ~= nil and f.streak < t.min_streak then return false end
    if t.min_best_streak ~= nil and f.best_streak < t.min_best_streak then return false end
    if t.min_upsets ~= nil and f.upset_wins < t.min_upsets then return false end
    if t.min_best_upset ~= nil and f.best_upset < t.min_best_upset then return false end
    if t.min_opponents ~= nil and f.opponents < t.min_opponents then return false end
    if t.min_win_rate ~= nil and (f.games < 1 or f.wins * 100 < t.min_win_rate * f.games) then
        return false
    end
    if t.max_idle_days ~= nil and (f.last_set == nil or f.now == nil or f.now - f.last_set > t.max_idle_days * 86400) then
        return false
    end
    return true
end

-- The titles a player holds, in list order: those whose conditions f meets,
-- and the kept titles earned before. The first is the one shown.
function M.titles_held(cfg, f)
    local out = {}
    for _, t in ipairs(cfg.titles) do
        if (t.keep and f.earned[t.key]) or M.title_met(t, f) then
            out[#out + 1] = t
        end
    end
    return out
end

-- Adds to record.earned the keys of the kept titles it meets now and has not
-- earned yet. Returns their names (a list, maybe empty).
function M.earn_kept(cfg, record, now)
    local names = {}
    if not cfg.keep_titles then
        return names
    end
    local f = M.facts(cfg, record, nil, now)
    local earned = {}
    for _, k in ipairs(type(record.earned) == "table" and record.earned or {}) do
        earned[#earned + 1] = k
    end
    for _, t in ipairs(cfg.titles) do
        if t.keep and not f.earned[t.key] and M.title_met(t, f) then
            earned[#earned + 1] = t.key
            f.earned[t.key] = true
            names[#names + 1] = t.name
        end
    end
    if #names > 0 then
        -- A new list: a copy of the record made before keeps its own.
        record.earned = earned
    end
    return names
end

-- The conditions of a title, in words: "top 10 and 100 wins".
function M.title_text(t)
    local parts = {}
    local function add(v, fmt)
        if v ~= nil then
            parts[#parts + 1] = string.format(fmt, grouped(v))
        end
    end
    local function counted(v, one, many)
        if v ~= nil then
            parts[#parts + 1] = grouped(v) .. " " .. (v == 1 and one or many)
        end
    end
    add(t.top, "top %s")
    counted(t.min_wins, "win", "wins")
    counted(t.min_sets, "set", "sets")
    add(t.min_level, "level %s")
    add(t.min_peak_level, "peak level %s")
    add(t.min_streak, "a streak of %s")
    add(t.min_best_streak, "a best streak of %s")
    counted(t.min_upsets, "upset win", "upset wins")
    add(t.min_best_upset, "an upset of %s")
    counted(t.min_opponents, "opponent", "opponents")
    add(t.min_win_rate, "a %s%% win rate")
    add(t.max_idle_days, "a set within %s days")
    return table.concat(parts, " and ")
end

-- ---------------------------------------------------------------------------
-- Descriptions for the log

local function describe_rating(cfg)
    local r = cfg.rating
    local inner = string.format("start %s, K %s, scale %s", number_text(r.initial_rating), number_text(r.k_factor), number_text(r.rating_scale))
    if r.provisional_sets > 0 then
        inner = inner .. string.format(", K %s for a player's first %d sets", number_text(r.provisional_k_factor), r.provisional_sets)
    end
    if r.floor ~= nil then
        inner = inner .. ", floor " .. number_text(r.floor)
    end
    if r.max_change ~= nil then
        inner = inner .. ", at most " .. number_text(r.max_change) .. " a set"
    end
    if r.upset_loss == "regular" then
        return "Elo with the upset rule (the favourite loses at most K / 2; " .. inner .. ")"
    end
    return "classic Elo (" .. inner .. ")"
end

local function describe_levels(cfg)
    local lv = cfg.levels
    if lv.start == nil then
        return string.format("levels: the ratings, labelled %q", lv.label)
    end
    return string.format("levels: %s %s at rating %s to %s at %s", lv.label, grouped(lv.start), number_text(cfg.rating.initial_rating),
        grouped(lv.top), number_text(cfg.rating.initial_rating + lv.span))
end

local function describe_titles(cfg)
    if #cfg.titles == 0 then
        return "no titles"
    end
    local parts = {}
    for _, t in ipairs(cfg.titles) do
        local text = M.title_text(t)
        if t.keep then
            text = text .. ", kept"
        end
        if t.hidden then
            text = text .. ", hidden"
        end
        parts[#parts + 1] = string.format("%q (%s)", t.name, text)
    end
    return "titles: " .. table.concat(parts, ", ")
end

-- A game's settings in one line (after "default: " or `game "id": `).
function M.describe(cfg)
    local text = describe_rating(cfg) .. "; " .. describe_levels(cfg) .. "; " .. describe_titles(cfg)
    if cfg.upset_margin ~= 100 then
        text = text .. string.format("; upset wins from %s apart", number_text(cfg.upset_margin))
    end
    return text
end

-- The games the log names: IKEMEN_RANKING's, GAME_CONFIG's and
-- IKEMEN_LEVELS's, sorted.
named_games = function(env)
    local seen, ids = {}, {}
    local function add(id)
        if type(id) == "string" and id ~= "" and not seen[id] then
            seen[id] = true
            ids[#ids + 1] = id
        end
    end
    local s = settings_of(env.IKEMEN_RANKING)
    for id in pairs(s.games) do add(id) end
    for id in pairs(rating_game_config) do add(id) end
    local lv = legacy_levels(env.IKEMEN_LEVELS)
    if lv ~= nil then
        for id in pairs(lv.games) do add(id) end
    end
    table.sort(ids)
    return ids
end

-- The check of a runtime.env (a table of its values): the problems (texts,
-- each for a warning) and the summary lines (one per game, default first).
-- with_levels adds what is wrong with IKEMEN_LEVELS (the server logs that
-- itself, from ikemen_levels.lua).
function M.check(env, with_levels)
    env = env or {}
    local problems, lines = {}, {}
    local s, parse_problems = settings_of(env.IKEMEN_RANKING)
    local context = { env = env }
    for _, p in ipairs(parse_problems) do
        local text = string.format("IKEMEN_RANKING: %s: %s", p.where, p.text)
        if p.where == "IKEMEN_RANKING" then
            text = "IKEMEN_RANKING: " .. p.text
        end
        if p.path ~= nil then
            local cfg = M.resolve(context, p.game)
            local v = get(cfg, p.path)
            local source = cfg.sources[p.path] or "the built-in settings"
            if p.path == "titles" then
                if v == nil or #v == 0 then
                    text = text .. string.format("; left out (no titles, from %s)", source)
                else
                    text = text .. string.format("; left out (using [%s], from %s)", titles_names(v), source)
                end
            elseif p.path == "levels.start" then
                if cfg.levels.start == nil then
                    text = text .. string.format(" (levels are the ratings, from %s)", source)
                else
                    text = text .. string.format(" (using start %s and top %s, from %s)", show(cfg.levels.start), show(cfg.levels.top), source)
                end
            elseif v == nil then
                text = text .. string.format("; left out (none, from %s)", source)
            else
                text = text .. string.format("; using %s (from %s)", show(v), source)
            end
        end
        problems[#problems + 1] = text
    end
    if env.IKEMEN_RATING ~= nil and string.find(env.IKEMEN_RATING, "%S") then
        problems[#problems + 1] = "IKEMEN_RATING is no longer read: set the upset rule in IKEMEN_RANKING " ..
            '({"default":{"preset":"elo_upset_rule"}})'
    end
    if with_levels and env.IKEMEN_LEVELS ~= nil and string.find(env.IKEMEN_LEVELS, "%S") then
        local _, err, title_problems = levels.parse(env.IKEMEN_LEVELS)
        if err ~= nil then
            problems[#problems + 1] = string.format("IKEMEN_LEVELS is not valid (%s): it is left out", err)
        end
        for _, p in ipairs(title_problems or {}) do
            problems[#problems + 1] = string.format("IKEMEN_LEVELS has titles that are not valid (%s): that entry has no titles", p)
        end
    end
    local function line(label, game)
        local cfg = M.resolve(context, game)
        for _, n in ipairs(cfg.notes) do
            problems[#problems + 1] = label .. ": " .. n
        end
        return label .. ": " .. M.describe(cfg)
    end
    local first = line("default", nil)
    if not s.set then
        first = first .. " (IKEMEN_RANKING is not set)"
    end
    lines[1] = first
    for _, id in ipairs(named_games(env)) do
        lines[#lines + 1] = line(string.format("game %q", id), id)
    end
    return problems, lines
end

-- When the server starts: what is wrong with the settings (warnings), then
-- the settings of each game. ikemen_rating.lua calls this once, with the
-- context ikemen_levels.lua's nk.run_once kept.
function M.log_settings(context)
    local problems, lines = M.check(env_of(context), false)
    for _, p in ipairs(problems) do
        nk.logger_warn("ikemen ranking: " .. p)
    end
    for _, l in ipairs(lines) do
        nk.logger_info("ikemen ranking: " .. l)
    end
end

return M
