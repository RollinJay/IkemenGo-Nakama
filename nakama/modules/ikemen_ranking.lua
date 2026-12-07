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
--    "tiers": {"preset": "metals"},
--    "placement": {"sets": 5},
--    "upset_margin": 100,
--    "matching": {"near_range": 200},
--    "repeat": {"free_sets": 3},
--    "points": {"win": 20, "loss": 10}}
--
-- How a game's settings are made, lowest layer first:
--   1. the preset: the game entry's own, else default's, else classic_elo;
--   2. GAME_CONFIG of ikemen_rating.lua (rating fields), for the game;
--   3. IKEMEN_LEVELS (ikemen_levels.lua): the label, start, top and titles;
--   4. IKEMEN_RANKING's default, unless the game entry names its own preset;
--   5. IKEMEN_RANKING's entry for the game.
-- Objects (rating, points, levels, placement, leaderboard, matching,
-- repeat) merge field by field; titles and tiers replace whole ([] gives
-- no titles, false no tiers; "points": false gives no points);
-- levels.start and levels.top go together. The
-- matchmaker's GAME_CONFIG (ikemen_matchmaker.lua) goes to matching, in
-- layer 2 too.
--
-- Validation is lenient and never stops the server: a field that is not
-- valid is left out, so the layer below decides it, and the server logs
-- why when it starts. A title that is not valid is left out alone. The
-- server also logs one line per game with the settings in effect.
--
-- This module registers nothing. It holds the settings, the Elo and
-- Glicko-2 maths, ladder points, the repeat-opponent weight, the score players are ranked
-- by and the levels made from it, who is listed on the leaderboard, the
-- players' accomplishment stats, the tiers (skill classes with divisions,
-- kept with hysteresis), placement and the titles. ikemen_rating.lua
-- stores the ratings and uses it; ikemen_matchmaker.lua reads the matching
-- windows from it.

local M = {}

M.GAME_ID_MAX = 114
M.TITLES_MAX = 32
M.TITLE_TOP_MAX = 1000
M.KEY_MAX = 24
M.DESCRIPTION_MAX = 96
M.TIERS_MAX = 32
M.ANNOUNCE_MAX = 64
M.DIVISIONS_MAX = 5
M.DIVISION_NAME_MAX = 16
M.PLACEMENT_SETS_MAX = 50
-- The pair window of the classic presets: sets against the same opponent
-- within this many hours count in one window (repeat.window_hours).
M.PAIR_WINDOW_HOURS = 24
-- The Glicko-2 volatility solve: it stops when the bracket is narrower
-- than this, or after GLICKO2_ITERATIONS steps (a fixed limit, so a set
-- always takes the same work).
M.GLICKO2_EPSILON = 0.000001
M.GLICKO2_ITERATIONS = 100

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

M.PRESET_ORDER = { "classic_elo", "elo_upset_rule", "glicko2", "ladder_points" }

-- The levels' label under rank_by conservative when nobody sets one.
M.SCORE_LABEL = "Score"
-- The levels' label under rank_by points when nobody sets one.
M.POINTS_LABEL = "LP"

-- Ladder points: the values of a points object, for the fields an entry's
-- points object does not give. Points are tracked only in a game whose
-- settings have a points object.
M.POINTS_DEFAULTS = {
    start = 0,
    win = 20,
    loss = 10,
    upset_bonus_per_100 = 2,
    upset_bonus_max = 10,
    floor = 0,
}

M.PRESETS = {
    -- Classic, symmetric Elo: the loser loses what the winner gains. The
    -- Glicko-2 fields are its values for an entry that turns Glicko-2 on.
    classic_elo = {
        rating = {
            system = "elo",
            initial_rating = 1000,
            rating_scale = 400,
            k_factor = 32,
            upset_loss = "elo",
            provisional_sets = 0,
            provisional_k_factor = 48,
            rd_initial = 350,
            rd_min = 30,
            rd_max = 350,
            volatility = 0.06,
            tau = 0.5,
            rating_period_days = 7,
        },
        rank_by = "rating",
        conservative_factor = 2,
        levels = { label = levels.DEFAULT_LABEL, span = 1000 },
        placement = { sets = 0, label = "Placement", hidden = true },
        leaderboard = { sweep_minutes = 60 },
        titles = {},
        show_tier_as_title = false,
        upset_margin = 100,
        matching = { near_range = 200, open = true, max_old_range = 1000, widen_by_rd = false, max_near_range = 600 },
        ["repeat"] = { free_sets = 0, window_hours = M.PAIR_WINDOW_HOURS, factor = 0.5, min_weight = 0.1 },
    },
}
M.PRESETS.elo_upset_rule = copy(M.PRESETS.classic_elo)
M.PRESETS.elo_upset_rule.rating.upset_loss = "regular"
-- Glicko-2: a rating deviation (RD) per player, which shrinks as they play
-- and grows while they are idle, so new and returning players move fast;
-- five hidden placement sets; the near window widened by the player's RD;
-- and repeat sets against one opponent counting less after three a day.
M.PRESETS.glicko2 = copy(M.PRESETS.classic_elo)
M.PRESETS.glicko2.rating.system = "glicko2"
M.PRESETS.glicko2.placement.sets = 5
M.PRESETS.glicko2.matching.widen_by_rd = true
M.PRESETS.glicko2["repeat"].free_sets = 3
-- Ladder points: players are ranked, levelled and tiered by points (20 a
-- win, 10 a loss, a bonus for beating a higher rating, never below 0, and
-- never below the first threshold of the best metal tier reached), while
-- matching keeps using a hidden classic Elo rating, so losing points on
-- purpose buys no easier opponents. Three placement sets, listed
-- meanwhile; repeat sets against one opponent count less after three a
-- day.
M.PRESETS.ladder_points = copy(M.PRESETS.classic_elo)
M.PRESETS.ladder_points.points = copy(M.POINTS_DEFAULTS)
M.PRESETS.ladder_points.rank_by = "points"
M.PRESETS.ladder_points.levels.label = M.POINTS_LABEL
M.PRESETS.ladder_points.placement.sets = 3
M.PRESETS.ladder_points.placement.hidden = false
M.PRESETS.ladder_points["repeat"].free_sets = 3

M.PRESET_NAMES = {
    classic_elo = "classic Elo",
    elo_upset_rule = "Elo with the upset rule",
    glicko2 = "Glicko-2",
    ladder_points = "ladder points",
}

-- Tier presets: "tiers": {"preset": "metals"}. The tiers object's own
-- fields replace the preset's.
M.TIER_PRESET_ORDER = { "metals", "metals_points" }
M.TIER_PRESETS = {
    -- For scores on the rating scale that starts at 1000: Silver divisions
    -- are 33.3 points wide (about two wins); a new player starts in Silver
    -- III, and a first loss (984) keeps it, thanks to the 25-point buffer.
    metals = {
        by = "score",
        divisions = 3,
        demotion_buffer = 25,
        promotion_protect_sets = 2,
        tier_floor = false,
        list = {
            { key = "bronze", name = "Bronze" },
            { key = "silver", name = "Silver", min = 1000 },
            { key = "gold", name = "Gold", min = 1100 },
            { key = "platinum", name = "Platinum", min = 1200 },
            { key = "diamond", name = "Diamond", min = 1325 },
            { key = "master", name = "Master", min = 1475 },
        },
    },
    -- For rank_by points: no buffer and no protected sets (points move in
    -- whole steps), and a tier reached is kept, so a Gold player never
    -- drops below Gold III, nor below 300 points.
    metals_points = {
        by = "score",
        divisions = 3,
        demotion_buffer = 0,
        promotion_protect_sets = 0,
        tier_floor = true,
        list = {
            { key = "bronze", name = "Bronze" },
            { key = "silver", name = "Silver", min = 100 },
            { key = "gold", name = "Gold", min = 300 },
            { key = "platinum", name = "Platinum", min = 600 },
            { key = "diamond", name = "Diamond", min = 1000 },
        },
    },
}

-- The fields of a tiers object, their defaults (a tiers object without a
-- preset starts from these) and the fields of each tier of its list.
M.TIER_DEFAULTS = {
    by = "score",
    divisions = 1,
    name_format = "{tier} {division}",
    demotion_buffer = 0,
    promotion_protect_sets = 0,
    tier_floor = false,
}
-- The ladder_points preset's tiers: metals_points, as a tiers object with
-- that preset resolves.
M.PRESETS.ladder_points.tiers = copy(M.TIER_DEFAULTS)
for k, v in pairs(M.TIER_PRESETS.metals_points) do
    M.PRESETS.ladder_points.tiers[k] = copy(v)
end
M.TIER_FIELDS = { "preset", "by", "list", "divisions", "division_names", "name_format", "demotion_buffer", "promotion_protect_sets", "tier_floor" }
M.TIER_ITEM_FIELDS = { "key", "name", "min", "divisions", "top", "min_sets", "announce" }
M.DIVISION_NAMES = {
    [1] = { "I" },
    [2] = { "II", "I" },
    [3] = { "III", "II", "I" },
    [4] = { "IV", "III", "II", "I" },
    [5] = { "V", "IV", "III", "II", "I" },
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
    field("preset", "enum", { values = M.PRESET_ORDER, help = "The base values: classic_elo, elo_upset_rule, glicko2 or ladder_points." }),
    field("rating", "object", {
        help = "How a ranked set changes the ratings.",
        fields = {
            field("system", "enum", { values = { "elo", "glicko2" }, help = "The rating system: elo or glicko2. Either way, rating is on the Elo scale that starts at initial_rating." }),
            field("initial_rating", "number", { min = 0, max = 10000, help = "The rating a new player starts with." }),
            field("rating_scale", "number", { min = 100, max = 2000, help = "The Elo scale: a player this far above another is expected to win 10 times out of 11." }),
            field("k_factor", "number", { min = 1, max = 200, help = "The Elo K-factor: the most a set can change a rating." }),
            field("upset_loss", "enum", { values = { "elo", "regular" }, help = "What the loser of an upset loses: elo (what the winner gains) or regular (at most K / 2)." }),
            field("provisional_sets", "whole", { min = 0, max = 100, help = "A player's first sets that use provisional_k_factor (0: none)." }),
            field("provisional_k_factor", "number", { min = 1, max = 200, help = "The K-factor of a player's first provisional_sets sets." }),
            field("floor", "number", { min = 0, max = 10000, help = "No loss takes a rating below it (at most initial_rating)." }),
            field("max_change", "number", { min = 1, max = 10000, help = "The most one set can add to or take from a rating." }),
            field("rd_initial", "number", { min = 30, max = 500, help = "Glicko-2: a new player's rating deviation (RD)." }),
            field("rd_min", "number", { min = 10, max = 500, help = "Glicko-2: the lowest RD (at most rd_initial)." }),
            field("rd_max", "number", { min = 30, max = 500, help = "Glicko-2: the highest RD, idle growth included (at least rd_initial)." }),
            field("volatility", "number", { min = 0.01, max = 0.2, help = "Glicko-2: a new player's volatility (sigma)." }),
            field("tau", "number", { min = 0.2, max = 1.2, help = "Glicko-2: how fast the volatility can change (tau)." }),
            field("rating_period_days", "number", { min = 0, max = 365, help = "Glicko-2: an idle player's RD grows once per this many days (0: never)." }),
        },
    }),
    field("points", "object", {
        help = "Ladder points, tracked next to the rating (false: none). rank_by points ranks players by them; matching keeps using the rating.",
        fields = {
            field("start", "whole", { min = 0, max = 1000000, help = "The points a new player starts with." }),
            field("win", "whole", { min = 0, max = 1000, help = "The points a set win gives." }),
            field("loss", "whole", { min = 0, max = 1000, help = "The points a set loss takes." }),
            field("upset_bonus_per_100", "number", { min = 0, max = 100, help = "Extra points for a win, per 100 rating points the winner was below the loser." }),
            field("upset_bonus_max", "whole", { min = 0, max = 1000, help = "The most extra points one win can give." }),
            field("floor", "whole", { min = 0, max = 1000, help = "No loss takes a player's points below it (at most start)." }),
        },
    }),
    field("rank_by", "enum", { values = { "rating", "conservative", "points" }, help = "The score the leaderboard sorts by and levels and tiers come from: rating, conservative (rating less conservative_factor times RD; glicko2) or points (a points object)." }),
    field("conservative_factor", "number", { min = 0, max = 3, help = "rank_by conservative: how many RDs below the rating the score is." }),
    field("levels", "object", {
        help = "The number players see for their rating.",
        fields = {
            field("label", "name", { help = "The name of the number, 1 to 32 characters." }),
            field("start", "number", { min = 1, max = MAX_LEVEL, help = "The level of a new player (with top)." }),
            field("top", "number", { min = 1, max = MAX_LEVEL, help = "The level span rating points above a new player (with start)." }),
            field("span", "number", { min = 1, max = 100000, help = "The rating distance from start to top." }),
        },
    }),
    field("placement", "object", {
        help = "A new player's first ranked sets, before they get a tier, titles and a place on the leaderboard.",
        fields = {
            field("sets", "whole", { min = 0, max = M.PLACEMENT_SETS_MAX, help = "How many sets placement lasts (0: no placement)." }),
            field("label", "name", { help = "Shown in place of the tier while placing, as \"Placement 1/3\"." }),
            field("hidden", "bool", { help = "Yes: players still placing don't appear on the leaderboard." }),
        },
    }),
    field("leaderboard", "object", {
        help = "Who is listed on the leaderboard.",
        fields = {
            field("active_days", "whole", { min = 1, max = 3650, help = "Listed only while the player's latest ranked set settled within this many days." }),
            field("max_rd", "number", { min = 30, max = 500, help = "Glicko-2: listed only while the player's RD, idle growth included, is at most this." }),
            field("sweep_minutes", "whole", { min = 5, max = 1440, help = "How often the leaderboard is checked for players who stopped being listed, or whose conservative score changed." }),
        },
    }),
    field("tiers", "tiers", { help = "Skill tiers with divisions (Gold II), lowest first, or none." }),
    field("titles", "titles", { help = "Titles for accomplishments (up to 32, hardest first)." }),
    field("show_tier_as_title", "bool", { help = "Yes: a player with no title shows their tier as their title (older games show it)." }),
    field("upset_margin", "number", { min = 0, max = 2000, help = "How far below the loser a winner must have been for the set to count as an upset win." }),
    field("matching", "object", {
        help = "The ranked search windows.",
        fields = {
            field("near_range", "whole", { min = 0, max = 2000, help = "A near search pairs players at most this far apart in rating." }),
            field("open", "bool", { help = "No: an open search looks no further than a near search." }),
            field("max_old_range", "whole", { min = 0, max = 100000, help = "The widest window an older game (one that sends no scope) may ask for." }),
            field("widen_by_rd", "bool", { help = "Glicko-2: a near search widens to the player's rating uncertainty (RD) when that is larger than the near range, up to the widest near range." }),
            field("max_near_range", "whole", { min = 0, max = 5000, help = "With Widen by RD: the widest a near search can get (at least the near range)." }),
        },
    }),
    field("repeat", "object", {
        help = "Repeat sets against the same opponent counting less.",
        fields = {
            field("free_sets", "whole", { min = 0, max = 20, help = "How many sets against the same opponent within the window count fully (0: no limit)." }),
            field("window_hours", "number", { min = 1, max = 720, help = "The window: it starts at a pair's first set after the previous window ended." }),
            field("factor", "number", { min = 0, max = 1, help = "Each set over the free sets counts this many times the one before." }),
            field("min_weight", "number", { min = 0.01, max = 1, help = "The least a set counts." }),
        },
    }),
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
    { name = "min_tier", kind = "key", live = true },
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

-- For the control windows' forms (-server-describe-ranking): a short label
-- for each field and, for a field that matters to one system only, which
-- ("elo", "glicko2" or "points": a points object). Validation ignores
-- these.
local FORM = {
    preset = { "Preset" },
    rating = { "Rating" },
    ["rating.system"] = { "Rating system" },
    ["rating.initial_rating"] = { "Start rating" },
    ["rating.rating_scale"] = { "Rating scale" },
    ["rating.k_factor"] = { "K-factor", "elo" },
    ["rating.upset_loss"] = { "Upset loss", "elo" },
    ["rating.provisional_sets"] = { "Provisional sets", "elo" },
    ["rating.provisional_k_factor"] = { "Provisional K-factor", "elo" },
    ["rating.floor"] = { "Rating floor" },
    ["rating.max_change"] = { "Most change a set" },
    ["rating.rd_initial"] = { "Start RD", "glicko2" },
    ["rating.rd_min"] = { "Lowest RD", "glicko2" },
    ["rating.rd_max"] = { "Highest RD", "glicko2" },
    ["rating.volatility"] = { "Start volatility", "glicko2" },
    ["rating.tau"] = { "Tau", "glicko2" },
    ["rating.rating_period_days"] = { "RD growth period (days)", "glicko2" },
    points = { "Ladder points", "points" },
    ["points.start"] = { "Start points", "points" },
    ["points.win"] = { "Points a win", "points" },
    ["points.loss"] = { "Points a loss", "points" },
    ["points.upset_bonus_per_100"] = { "Upset bonus per 100", "points" },
    ["points.upset_bonus_max"] = { "Most upset bonus", "points" },
    ["points.floor"] = { "Points floor", "points" },
    rank_by = { "Ranked by" },
    conservative_factor = { "Conservative factor", "glicko2" },
    levels = { "Levels" },
    ["levels.label"] = { "Label" },
    ["levels.start"] = { "Start level" },
    ["levels.top"] = { "Top level" },
    ["levels.span"] = { "Span" },
    placement = { "Placement" },
    ["placement.sets"] = { "Placement sets" },
    ["placement.label"] = { "Placement label" },
    ["placement.hidden"] = { "Hidden while placing" },
    leaderboard = { "Leaderboard" },
    ["leaderboard.active_days"] = { "Active within (days)" },
    ["leaderboard.max_rd"] = { "Highest RD listed", "glicko2" },
    ["leaderboard.sweep_minutes"] = { "Sweep every (minutes)" },
    tiers = { "Tiers" },
    titles = { "Titles" },
    show_tier_as_title = { "Tier as title" },
    upset_margin = { "Upset margin" },
    matching = { "Matching" },
    ["matching.near_range"] = { "Near range" },
    ["matching.open"] = { "Open searches" },
    ["matching.max_old_range"] = { "Older games' widest range" },
    ["matching.widen_by_rd"] = { "Widen by RD", "glicko2" },
    ["matching.max_near_range"] = { "Widest near range", "glicko2" },
    ["repeat"] = { "Repeat opponents" },
    ["repeat.free_sets"] = { "Free sets" },
    ["repeat.window_hours"] = { "Window (hours)" },
    ["repeat.factor"] = { "Factor" },
    ["repeat.min_weight"] = { "Least weight" },
}

local function form_fields(list, prefix)
    for _, f in ipairs(list) do
        local path = prefix .. f.name
        local form = FORM[path]
        if form ~= nil then
            f.label, f.only = form[1], form[2]
        end
        if f.fields ~= nil then
            form_fields(f.fields, path .. ".")
        end
    end
end
form_fields(M.SCHEMA, "")

-- A schema field as -server-describe-ranking gives it: name, kind, label,
-- help, min, max, values, only and fields (no index).
local function described_field(f)
    local out = { name = f.name, kind = f.kind, label = f.label, help = f.help, min = f.min, max = f.max, only = f.only }
    if f.values ~= nil then
        out.values = copy(f.values)
    end
    if f.fields ~= nil then
        out.fields = {}
        for _, e in ipairs(f.fields) do
            out.fields[#out.fields + 1] = described_field(e)
        end
    end
    return out
end

-- Everything the control windows build their ranking forms from
-- (Ikemen_GO -server-describe-ranking prints it as JSON): the schema, the
-- presets with their names, the title conditions, the tier presets and
-- the limits. So the windows' ranges are the modules' own.
function M.describe_data()
    local schema = {}
    for _, f in ipairs(M.SCHEMA) do
        schema[#schema + 1] = described_field(f)
    end
    local conditions = {}
    for _, c in ipairs(M.TITLE_CONDITIONS) do
        conditions[#conditions + 1] = { name = c.name, kind = c.kind, min = c.min, max = c.max, live = c.live or false }
    end
    return {
        version = 1,
        schema = schema,
        preset_order = copy(M.PRESET_ORDER),
        preset_names = copy(M.PRESET_NAMES),
        presets = copy(M.PRESETS),
        title_conditions = conditions,
        title_fields = copy(TITLE_OTHER),
        tier_preset_order = copy(M.TIER_PRESET_ORDER),
        tier_presets = copy(M.TIER_PRESETS),
        tier_defaults = copy(M.TIER_DEFAULTS),
        tier_fields = copy(M.TIER_FIELDS),
        tier_item_fields = copy(M.TIER_ITEM_FIELDS),
        limits = {
            game_id = M.GAME_ID_MAX,
            titles = M.TITLES_MAX,
            title_top = M.TITLE_TOP_MAX,
            key = M.KEY_MAX,
            description = M.DESCRIPTION_MAX,
            tiers = M.TIERS_MAX,
            announce = M.ANNOUNCE_MAX,
            divisions = M.DIVISIONS_MAX,
            placement_sets = M.PLACEMENT_SETS_MAX,
        },
    }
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
    elseif kind == "key" then
        if type(v) ~= "string" or #v < 1 or #v > M.KEY_MAX or string.find(v, "[^a-z0-9_]") then
            return nil, string.format("%s must be 1 to %d of a-z, 0-9 and _", show(v), M.KEY_MAX)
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

-- One tier of a tiers list (i its place, 1 for the lowest): the tier, or
-- nil and what is wrong.
local function check_tier(i, t)
    if not is_object(t) then
        return nil, "must be an object"
    end
    for _, k in ipairs(sorted_keys(t)) do
        local known = false
        for _, n in ipairs(M.TIER_ITEM_FIELDS) do
            if n == k then
                known = true
            end
        end
        if not known then
            return nil, string.format("%s: %s", k, unknown_text(k, M.TIER_ITEM_FIELDS))
        end
    end
    local out = {}
    local key, err = check_value({ kind = "key" }, t.key)
    if key == nil then
        return nil, "key: " .. err
    end
    out.key = key
    out.name = clean_text(t.name, levels.LABEL_MAX)
    if out.name == nil then
        return nil, string.format("name must have 1 to %d characters, none of them a control character", levels.LABEL_MAX)
    end
    local specs = {
        { "min", { kind = "number", min = -1000000000000000, max = 1000000000000000 } },
        { "divisions", { kind = "whole", min = 1, max = M.DIVISIONS_MAX } },
        { "top", { kind = "whole", min = 1, max = M.TITLE_TOP_MAX } },
        { "min_sets", { kind = "whole", min = 0, max = 1000000000 } },
    }
    for _, s in ipairs(specs) do
        if t[s[1]] ~= nil then
            local v, e = check_value(s[2], t[s[1]])
            if v == nil then
                return nil, s[1] .. ": " .. e
            end
            out[s[1]] = v
        end
    end
    if t.announce ~= nil then
        out.announce = clean_text(t.announce, M.ANNOUNCE_MAX)
        if out.announce == nil then
            return nil, string.format("announce must have 1 to %d characters, none of them a control character", M.ANNOUNCE_MAX)
        end
    end
    if i == 1 then
        if out.min ~= nil then
            return nil, "the first tier is the floor: it has no min"
        end
        if out.top ~= nil then
            return nil, "the first tier is the floor: it cannot have top"
        end
    elseif out.min == nil then
        return nil, "every tier after the first needs min"
    end
    if out.top ~= nil and out.divisions ~= nil and out.divisions ~= 1 then
        return nil, "a tier with top (an apex tier) has one division"
    end
    return out
end

-- The tiers object of an entry (where names it): the tiers, false for
-- none (false or {}), or nil when it is not valid (then the layer below
-- decides). Fields with a value that is not valid are left out alone;
-- what makes the list unusable (its order, a key used twice, a bad
-- name_format) leaves out the whole object.
local function check_tiers(where, raw, problems)
    local at = where .. ".tiers"
    if raw == false or (type(raw) == "table" and next(raw) == nil) then
        return false
    end
    local function invalid(text)
        problems[#problems + 1] = { where = at, text = text .. "; the tiers are left out", path = "tiers" }
        return nil
    end
    if not is_object(raw) then
        return invalid(string.format("%s is not an object (or false for none)", show(raw)))
    end
    for _, k in ipairs(sorted_keys(raw)) do
        local known = false
        for _, n in ipairs(M.TIER_FIELDS) do
            if n == k then
                known = true
            end
        end
        if not known then
            problems[#problems + 1] = { where = at .. "." .. k, text = unknown_text(k, M.TIER_FIELDS) .. "; left out" }
        end
    end
    local base = M.TIER_DEFAULTS
    local out = {}
    if raw.preset ~= nil then
        local v, err = check_value({ kind = "enum", values = M.TIER_PRESET_ORDER }, raw.preset)
        if v == nil then
            return invalid("preset: " .. err)
        end
        out.preset = v
        base = M.TIER_PRESETS[v]
    end
    for k, v in pairs(M.TIER_DEFAULTS) do
        out[k] = v
    end
    for k, v in pairs(base) do
        out[k] = copy(v)
    end
    local scalars = {
        { "by", { kind = "enum", values = { "score", "rating", "level" } } },
        { "divisions", { kind = "whole", min = 1, max = M.DIVISIONS_MAX } },
        { "demotion_buffer", { kind = "number", min = 0, max = 100000 } },
        { "promotion_protect_sets", { kind = "whole", min = 0, max = 20 } },
        { "tier_floor", { kind = "bool" } },
    }
    for _, s in ipairs(scalars) do
        if raw[s[1]] ~= nil then
            local v, err = check_value(s[2], raw[s[1]])
            if v == nil then
                problems[#problems + 1] = { where = at .. "." .. s[1], text = string.format("%s; using %s", err, show(out[s[1]])) }
            else
                out[s[1]] = v
            end
        end
    end
    if raw.name_format ~= nil then
        local f = clean_text(raw.name_format, levels.LABEL_MAX)
        if f == nil or not string.find(f, "{tier}", 1, true) then
            return invalid(string.format("name_format %s must contain {tier} (and may contain {division}), at most %d characters", show(raw.name_format), levels.LABEL_MAX))
        end
        out.name_format = f
    end
    if raw.division_names ~= nil then
        local names = raw.division_names
        if not is_list(names) or #names < 1 or #names > M.DIVISIONS_MAX then
            return invalid(string.format("division_names must be a list of 1 to %d names, lowest first", M.DIVISIONS_MAX))
        end
        local list = {}
        for i, n in ipairs(names) do
            local c = clean_text(n, M.DIVISION_NAME_MAX)
            if c == nil then
                return invalid(string.format("division_names[%d] must have 1 to %d characters, none of them a control character", i, M.DIVISION_NAME_MAX))
            end
            list[i] = c
        end
        out.division_names = list
    end
    local list = raw.list
    if list == nil then
        list = out.list
        if list == nil then
            return invalid("it needs a list of tiers (or a preset)")
        end
    else
        if not is_list(list) or #list < 1 then
            return invalid("list must be a list of 1 or more tiers, lowest first")
        end
        if #list > M.TIERS_MAX then
            return invalid(string.format("list has %d tiers, at most %d", #list, M.TIERS_MAX))
        end
        local clean, keys = {}, {}
        local last_min, last_plain, apex_seen = nil, nil, false
        for i, t in ipairs(list) do
            local tier, err = check_tier(i, t)
            if tier == nil then
                local name = (type(t) == "table" and type(t.name) == "string") and string.format(" (%q)", t.name) or ""
                return invalid(string.format("list[%d]%s: %s", i, name, err))
            end
            if keys[tier.key] then
                return invalid(string.format("list[%d]: key %q is already the key of another tier", i, tier.key))
            end
            keys[tier.key] = true
            -- An apex tier shows in place of the step a player holds, so a
            -- tier after it would be shown as the lower apex tier.
            if tier.top == nil and apex_seen then
                return invalid(string.format("list[%d] (%q): a tier without top comes after a tier with top: apex tiers come last", i, tier.name))
            end
            if tier.top ~= nil then
                apex_seen = true
            end
            if tier.min ~= nil then
                if last_min ~= nil and tier.min < last_min then
                    return invalid(string.format("list[%d] (%q): min %s is less than the tier before it: tiers go lowest first", i, tier.name, number_text(tier.min)))
                end
                if tier.top == nil and last_plain ~= nil and tier.min <= last_plain then
                    return invalid(string.format("list[%d] (%q): min %s must be more than the min of the tier without top before it", i, tier.name, number_text(tier.min)))
                end
            end
            if tier.min ~= nil then
                last_min = tier.min
            end
            if tier.top == nil then
                last_plain = tier.min or -math.huge
            end
            clean[i] = tier
        end
        list = clean
    end
    out.list = list
    out.preset = nil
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
        elseif spec.kind == "object" and k == "points" and path == "" and v == false then
            -- No points: a game whose default has them can turn them off.
            out[k] = false
        elseif spec.kind == "object" and k == "points" and path == "" and not is_object(v) then
            -- (Not an empty object, which would turn points on.)
            problems[#problems + 1] = { where = at, text = string.format("%s is not an object (or false for none); left out", show(v)) }
        elseif spec.kind == "object" then
            out[k] = check_object(at, p, spec.fields, spec.index, v, problems)
        elseif spec.kind == "titles" then
            out[k] = check_titles(where, v, problems)
        elseif spec.kind == "tiers" then
            out[k] = check_tiers(where, v, problems)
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

-- ikemen_matchmaker.lua's GAME_CONFIG (matching fields per game, by its
-- older names: elo_range, max_elo_range, open_matching), which it hands
-- over when it loads, before it loads ikemen_rating.lua.
local matching_game_config = {}

function M.use_matching_game_config(t)
    matching_game_config = t or {}
end

-- The matchmaker's older names of the matching fields.
local MATCHING_OLD_NAMES = { elo_range = "near_range", max_elo_range = "max_old_range", open_matching = "open" }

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
            if f.name == "points" and v == false then
                cfg.points = nil
                cfg.sources.points = source
            elseif f.kind == "object" then
                if f.name == "points" then
                    -- A points object turns points on, with the defaults
                    -- for the fields it does not give.
                    if cfg.points == nil then
                        cfg.points = copy(M.POINTS_DEFAULTS)
                        for _, sub in ipairs(f.fields) do
                            cfg.sources["points." .. sub.name] = "the points defaults"
                        end
                    end
                    cfg.sources.points = source
                end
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

-- IKEMEN_RANKING_UNLISTED: user ids (separated by commas, spaces or new
-- lines) that never get a leaderboard entry, on any game: test or staff
-- accounts. They still play and keep their ratings. As a set.
local function unlisted_of(text)
    local set = {}
    for id in string.gmatch(tostring(text or ""), "[^%s,;]+") do
        set[string.lower(id)] = true
    end
    return set
end

-- Whether user_id is one of the server's unlisted accounts (cfg: settings).
function M.unlisted(cfg, user_id)
    return type(cfg) == "table" and type(cfg.unlisted) == "table" and user_id ~= nil
        and cfg.unlisted[string.lower(tostring(user_id))] == true
end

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

    -- 2. GAME_CONFIG of ikemen_matchmaker.lua.
    coded = game ~= nil and matching_game_config[game] or nil
    if type(coded) == "table" then
        for _, k in ipairs(sorted_keys(coded)) do
            local name = MATCHING_OLD_NAMES[k] or k
            local spec = SCHEMA_INDEX.matching.index[name]
            if spec == nil then
                cfg.notes[#cfg.notes + 1] = string.format("the matchmaker's GAME_CONFIG[%q].%s: unknown field; left out", game, k)
            else
                local v, err = check_value(spec, coded[k])
                if v == nil then
                    cfg.notes[#cfg.notes + 1] = string.format("the matchmaker's GAME_CONFIG[%q].%s: %s; left out", game, k, err)
                else
                    put(cfg, "matching." .. name, v, "the matchmaker's GAME_CONFIG")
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
        -- The parser fills in the default label for an entry that names
        -- none; only a label of its own replaces the preset's ("LP").
        if entry.label ~= nil and entry.label ~= levels.DEFAULT_LABEL then
            put(cfg, "levels.label", entry.label, "IKEMEN_LEVELS")
            legacy["levels.label"] = entry.label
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
    local glicko = r.system == "glicko2"
    if r.rd_min > r.rd_initial then
        cfg.notes[#cfg.notes + 1] = string.format("rating.rd_min %s is more than rd_initial %s; using %s",
            number_text(r.rd_min), number_text(r.rd_initial), number_text(r.rd_initial))
        r.rd_min = r.rd_initial
    end
    if r.rd_max < r.rd_initial then
        cfg.notes[#cfg.notes + 1] = string.format("rating.rd_max %s is less than rd_initial %s; using %s",
            number_text(r.rd_max), number_text(r.rd_initial), number_text(r.rd_initial))
        r.rd_max = r.rd_initial
    end
    if glicko and r.upset_loss == "regular" then
        cfg.notes[#cfg.notes + 1] = 'rating.upset_loss "regular" is for the elo system; glicko2 has no upset rule'
        r.upset_loss = "elo"
    end
    if not glicko and cfg.rank_by == "conservative" then
        cfg.notes[#cfg.notes + 1] = 'rank_by "conservative" needs rating.system glicko2; ranked by rating'
        cfg.rank_by = "rating"
    end
    if not glicko and cfg.leaderboard.max_rd ~= nil then
        cfg.notes[#cfg.notes + 1] = "leaderboard.max_rd needs rating.system glicko2; no RD limit"
        cfg.leaderboard.max_rd = nil
    end
    if glicko and cfg.leaderboard.max_rd ~= nil and cfg.leaderboard.max_rd < r.rd_min then
        cfg.notes[#cfg.notes + 1] = string.format("leaderboard.max_rd %s is less than rating.rd_min %s, so nobody could be listed; using %s",
            number_text(cfg.leaderboard.max_rd), number_text(r.rd_min), number_text(r.rd_min))
        cfg.leaderboard.max_rd = r.rd_min
    end
    local pts = cfg.points
    if pts ~= nil and pts.floor > pts.start then
        cfg.notes[#cfg.notes + 1] = string.format("points.floor %s is more than points.start %s; using %s",
            number_text(pts.floor), number_text(pts.start), number_text(pts.start))
        pts.floor = pts.start
    end
    -- "points": false under the ladder_points preset also turns off what
    -- the preset gives only for points: rank_by points, the LP label and
    -- the metals_points tiers (what an entry sets itself stays).
    if pts == nil and preset == "ladder_points" then
        local off = {}
        if cfg.rank_by == "points" and cfg.sources.rank_by == preset_source then
            cfg.rank_by = "rating"
            cfg.sources.rank_by = cfg.sources.points
            off[#off + 1] = 'rank_by "points" (ranked by rating)'
        end
        if cfg.levels.label == M.POINTS_LABEL and cfg.sources["levels.label"] == preset_source then
            cfg.levels.label = levels.DEFAULT_LABEL
            cfg.sources["levels.label"] = cfg.sources.points
            off[#off + 1] = string.format("the label %q", M.POINTS_LABEL)
        end
        if cfg.tiers ~= nil and cfg.sources.tiers == preset_source then
            cfg.tiers = nil
            cfg.sources.tiers = cfg.sources.points
            off[#off + 1] = "the metals_points tiers"
        end
        if #off > 0 then
            local last = table.remove(off)
            local text = #off > 0 and table.concat(off, ", ") .. " and " .. last or last
            cfg.notes[#cfg.notes + 1] = "points false also leaves out the ladder_points preset's " .. text
        end
    end
    if cfg.rank_by == "points" and pts == nil then
        cfg.notes[#cfg.notes + 1] = 'rank_by "points" needs a points object; ranked by rating'
        cfg.rank_by = "rating"
    end
    -- Levels under rank_by conservative or points come from the score:
    -- the label nobody set says so.
    if cfg.levels.label == levels.DEFAULT_LABEL and cfg.sources["levels.label"] == preset_source then
        if cfg.rank_by == "conservative" then
            cfg.levels.label = M.SCORE_LABEL
        elseif cfg.rank_by == "points" then
            cfg.levels.label = M.POINTS_LABEL
        end
    end
    local m = cfg.matching
    if not glicko and m.widen_by_rd then
        cfg.notes[#cfg.notes + 1] = "matching.widen_by_rd needs rating.system glicko2; not widened"
        m.widen_by_rd = false
    end
    if m.max_near_range < m.near_range then
        cfg.notes[#cfg.notes + 1] = string.format("matching.max_near_range %s is less than near_range %s; using %s",
            number_text(m.max_near_range), number_text(m.near_range), number_text(m.near_range))
        m.max_near_range = m.near_range
    end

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

    -- Tiers: their steps, in the unit of tiers.by.
    if cfg.tiers == false then
        cfg.tiers = nil
    end
    if cfg.tiers ~= nil then
        local data, why = M.tier_data(cfg)
        if data == nil then
            cfg.notes[#cfg.notes + 1] = "tiers: " .. why .. "; no tiers"
            cfg.tiers = nil
        else
            cfg.tier_data = data
        end
    end

    -- Titles with min_tier: the tier must be one of the game's.
    local titles = {}
    for i, t in ipairs(cfg.titles) do
        if t.min_tier ~= nil then
            local index = cfg.tier_data and cfg.tier_data.index[t.min_tier]
            if index == nil then
                cfg.notes[#cfg.notes + 1] = string.format("titles[%d] (%q): min_tier %q names no tier of this game; that title is left out", i, t.name, t.min_tier)
                t = nil
            else
                t = copy(t)
                t.min_tier_index = index
                t.min_tier_name = cfg.tiers.list[index].name
            end
        end
        if t ~= nil then
            titles[#titles + 1] = t
        end
    end
    cfg.titles = titles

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
    if cfg.tier_data ~= nil and #cfg.tier_data.apex > 0 then
        cfg.uses_rank = true
    end
    cfg.unlisted = unlisted_of(env.IKEMEN_RANKING_UNLISTED)
    return cfg
end

local function env_key(env)
    return tostring(env.IKEMEN_RANKING or "") .. "\1" .. tostring(env.IKEMEN_LEVELS or "")
        .. "\1" .. tostring(env.IKEMEN_RANKING_UNLISTED or "")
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
        if rating_game_config[game] == nil and matching_game_config[game] == nil then
            return p.default
        end
    end
    return build(env, game)
end

-- ---------------------------------------------------------------------------
-- Elo

-- The Elo changes of a set: a winner rated w (with gw sets played before
-- it) beat a loser rated l (gl sets): the winner's gain and the loser's
-- loss, both at least 0, by r (a resolved rating object). weight (1 when
-- nil) is the set's repeat weight: a set against a repeat opponent counts
-- less (M.repeat_weight).
function M.elo_changes(r, w, l, gw, gl, weight)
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
    weight = tonumber(weight) or 1
    if weight ~= 1 then
        kw, kl = weight * kw, weight * kl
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
-- Glicko-2
--
-- From Glickman's public description of Glicko-2 ("Example of the
-- Glicko-2 system", Mark E. Glickman), with one ranked set per rating
-- period, and each result weighted by the set's repeat weight w (a set
-- with w 0.5 carries half the information of a full one). A player's
-- rating is kept on the Elo scale, R = initial_rating + c * mu with c =
-- rating_scale / ln 10, so that levels, tiers, matching and older readers
-- see the same kind of number under every system; their rating deviation
-- (RD = c * phi) and volatility (sigma) are kept next to it, as rd and vol.

local function now_or(now)
    return tonumber(now) or math.floor(nk.time() / 1000)
end
M.now = now_or

local function round6(v)
    return math.floor(v * 1000000 + 0.5) / 1000000
end
M.round6 = round6

-- The Glicko-2 scale constant c of a rating object (173.7178 at scale 400).
local function g2_scale(r)
    return r.rating_scale / math.log(10)
end

-- How many whole rating periods a player has been idle at now (0: none, or
-- no period, or no set played yet).
function M.idle_periods(r, record, now)
    local days = tonumber(r.rating_period_days) or 0
    local last = tonumber(record and record.last_set)
    if days <= 0 or last == nil then
        return 0
    end
    local n = math.floor((now_or(now) - last) / (days * 86400))
    return math.max(0, n)
end

-- A player's phi (RD / c) and sigma at now: their stored RD (rd_initial
-- for a player who has none) grown by their idle periods, at most rd_max.
local function g2_state(r, record, now)
    local c = g2_scale(r)
    local rd = tonumber(record and record.rd) or r.rd_initial
    local sigma = tonumber(record and record.vol) or r.volatility
    local phi = rd / c
    local n = M.idle_periods(r, record, now)
    if n > 0 then
        phi = math.sqrt(phi * phi + n * sigma * sigma)
    end
    phi = math.min(phi, r.rd_max / c)
    local mu = ((tonumber(record and record.rating) or r.initial_rating) - r.initial_rating) / c
    return mu, phi, sigma
end

-- A player's RD at now (cfg: a game's settings), idle growth included.
function M.rd_now(cfg, record, now)
    local _, phi = g2_state(cfg.rating, record, now)
    return phi * g2_scale(cfg.rating)
end

-- One Glicko-2 rating period of a player at mu, phi, sigma (the Glicko-2
-- scale) with results: a list of {mu, phi, s, w} (the opponent's mu and
-- phi, the score 1 or 0, and the weight, 1 when nil), and tau. Returns the
-- player's new mu, phi and sigma (phi before any rd_min / rd_max clamp),
-- and the number of steps the volatility took.
-- The volatility comes from the Illinois iteration of Glickman's step 5,
-- stopped after GLICKO2_ITERATIONS steps at most.
function M.glicko2_period(tau, mu, phi, sigma, results)
    local v_inv, sum = 0, 0
    for _, o in ipairs(results) do
        local w = tonumber(o.w) or 1
        local g = 1 / math.sqrt(1 + 3 * o.phi * o.phi / (math.pi * math.pi))
        local e = 1 / (1 + math.exp(-g * (mu - o.mu)))
        v_inv = v_inv + w * g * g * e * (1 - e)
        sum = sum + w * g * (o.s - e)
    end
    local v = 1 / v_inv
    local delta = v * sum
    local phi2 = phi * phi
    local a = math.log(sigma * sigma)
    local function f(x)
        local ex = math.exp(x)
        local d = phi2 + v + ex
        return ex * (delta * delta - phi2 - v - ex) / (2 * d * d) - (x - a) / (tau * tau)
    end
    local A = a
    local B
    if delta * delta > phi2 + v then
        B = math.log(delta * delta - phi2 - v)
    else
        local k = 1
        while k < M.GLICKO2_ITERATIONS and f(a - k * tau) < 0 do
            k = k + 1
        end
        B = a - k * tau
    end
    local fA, fB = f(A), f(B)
    local i = 0
    while math.abs(B - A) > M.GLICKO2_EPSILON and i < M.GLICKO2_ITERATIONS and fB ~= fA do
        local C = A + (A - B) * fA / (fB - fA)
        local fC = f(C)
        if fC * fB <= 0 then
            A = B
            fA = fB
        else
            fA = fA / 2
        end
        B = C
        fB = fC
        i = i + 1
    end
    local sigma_new = math.exp(A / 2)
    local phi_star = math.sqrt(phi2 + sigma_new * sigma_new)
    local phi_new = 1 / math.sqrt(1 / (phi_star * phi_star) + 1 / v)
    local mu_new = mu + phi_new * phi_new * sum
    return mu_new, phi_new, sigma_new, i
end

-- The Glicko-2 update of a ranked set at now: winner w beat loser l (their
-- records before it), the set's repeat weight weight (1 when nil). Both are
-- updated from their values before the set, each with their idle RD
-- growth. Returns each player's new {rating, rd, vol}, rounded to 1e-6,
-- with rating.max_change and rating.floor applied to the rating's change.
function M.glicko2_changes(cfg, w, l, now, weight)
    local r = cfg.rating
    local c = g2_scale(r)
    weight = tonumber(weight) or 1
    local wmu, wphi, wsigma = g2_state(r, w, now)
    local lmu, lphi, lsigma = g2_state(r, l, now)
    local function after(mu, phi, sigma, omu, ophi, s, before)
        local mu2, phi2, sigma2 = M.glicko2_period(r.tau, mu, phi, sigma, { { mu = omu, phi = ophi, s = s, w = weight } })
        local rating = r.initial_rating + c * mu2
        local change = rating - before
        if r.max_change ~= nil then
            change = math.max(-r.max_change, math.min(r.max_change, change))
        end
        if change < 0 then
            rating = M.after_loss(r, before, -change)
        else
            rating = before + change
        end
        local rd = math.max(r.rd_min, math.min(r.rd_max, c * phi2))
        return { rating = round6(rating), rd = round6(rd), vol = round6(sigma2) }
    end
    local wr = tonumber(w and w.rating) or r.initial_rating
    local lr = tonumber(l and l.rating) or r.initial_rating
    return after(wmu, wphi, wsigma, lmu, lphi, 1, wr), after(lmu, lphi, lsigma, wmu, wphi, 0, lr)
end

-- ---------------------------------------------------------------------------
-- Repeat opponents

-- The weight of a set that is the n-th of its pair within the current
-- window (counting it): 1 for the first repeat.free_sets of them (or with
-- free_sets 0: no limit), then factor ^ (n - free_sets), at least
-- min_weight.
function M.repeat_weight(cfg, n)
    local rp = cfg["repeat"]
    n = tonumber(n) or 1
    if rp == nil or rp.free_sets <= 0 or n <= rp.free_sets then
        return 1
    end
    return math.max(rp.min_weight, round6(math.pow(rp.factor, n - rp.free_sets)))
end

-- ---------------------------------------------------------------------------
-- Ladder points
--
-- With a points object, each player also has points: whole numbers, kept
-- in their rating record next to the rating (which still changes by Elo or
-- Glicko-2, and which matching uses). A win gives points.win, plus an
-- upset bonus when the winner was rated below the loser; a loss takes
-- points.loss, but not below points.floor nor, with tier_floor (rank_by
-- points), below the first threshold of the best tier the player reached.

-- Half away from zero.
local function round_half_away(v)
    if v < 0 then
        return -math.floor(-v + 0.5)
    end
    return math.floor(v + 0.5)
end

-- A player's points (points.start for a player who has none yet), or nil
-- in a game without points.
function M.points_of(cfg, record)
    if cfg.points == nil then
        return nil
    end
    return tonumber(record and record.points) or cfg.points.start
end

-- The upset bonus of a win by a winner rated w over a loser rated l (their
-- ratings before the set): upset_bonus_per_100 per 100 points of the gap,
-- rounded down, at most upset_bonus_max.
function M.upset_bonus(cfg, w, l)
    local p = cfg.points
    local gap = math.max(0, (tonumber(l) or 0) - (tonumber(w) or 0))
    return math.min(p.upset_bonus_max, math.floor(p.upset_bonus_per_100 * gap / 100 + 0.0000001))
end

-- The lowest points a loss can take a player to (record: theirs before the
-- set): points.floor, and with tier_floor in a game ranked by points (tiers
-- by score or level), the first threshold of the best tier they reached.
function M.points_floor(cfg, record)
    local floor = cfg.points.floor
    local td = cfg.tier_data
    if td ~= nil and cfg.tiers.tier_floor and cfg.rank_by == "points" and cfg.tiers.by ~= "rating"
        and type(record and record.tier_best) == "string" then
        local s = td.first_step[record.tier_best]
        local b = s and td.steps[s].floor
        if b ~= nil and b > -math.huge then
            floor = math.max(floor, math.ceil(b - 0.0000001))
        end
    end
    return floor
end

-- The points after a set: winner w beat loser l (their records before it),
-- the set's repeat weight weight (1 when nil). Returns the winner's and the
-- loser's new points. A loss never takes points below the loser's floor
-- (M.points_floor), and never raises points that are already below it.
function M.points_changes(cfg, w, l, weight)
    local p = cfg.points
    weight = tonumber(weight) or 1
    local wr = tonumber(w and w.rating) or cfg.rating.initial_rating
    local lr = tonumber(l and l.rating) or cfg.rating.initial_rating
    local wp, lp = M.points_of(cfg, w), M.points_of(cfg, l)
    local gain = round_half_away(weight * (p.win + M.upset_bonus(cfg, wr, lr)))
    local loss = round_half_away(weight * p.loss)
    local floor = M.points_floor(cfg, l)
    local after = lp - loss
    if after < floor then
        after = math.max(after, math.min(floor, lp))
    end
    return wp + gain, after
end

-- ---------------------------------------------------------------------------
-- Score and levels

-- The score a player is ranked, levelled and tiered by: their rating; with
-- rank_by conservative, their rating less conservative_factor times their
-- RD at now (idle growth included); with rank_by points, their points.
function M.score(cfg, record, now)
    if cfg.rank_by == "points" then
        return M.points_of(cfg, record)
    end
    local rating = tonumber(record and record.rating) or cfg.rating.initial_rating
    if cfg.rank_by == "conservative" then
        return rating - cfg.conservative_factor * M.rd_now(cfg, record, now)
    end
    return rating
end

-- The score of a new player, where levels start: initial_rating, or with
-- rank_by points points.start.
function M.origin(cfg)
    if cfg.rank_by == "points" then
        return cfg.points.start
    end
    return cfg.rating.initial_rating
end

-- Whether a game's score or listing changes with time alone: the
-- conservative score (idle RD growth), leaderboard.active_days or
-- leaderboard.max_rd. Their leaderboard entries are swept now and then.
function M.time_dependent(cfg)
    local lb = cfg.leaderboard
    return cfg.rank_by == "conservative" or lb.active_days ~= nil or lb.max_rd ~= nil
end

-- Whether a player passes the leaderboard's time limits at now: a ranked
-- set within leaderboard.active_days, and an RD (idle growth included) of
-- at most leaderboard.max_rd. Returns true, or false and why ("idle" or
-- "rd").
function M.active(cfg, record, now)
    local lb = cfg.leaderboard
    now = now_or(now)
    if lb.active_days ~= nil then
        local last = tonumber(record and record.last_set)
        if last == nil or now - last > lb.active_days * 86400 then
            return false, "idle"
        end
    end
    if lb.max_rd ~= nil and M.rd_now(cfg, record, now) > lb.max_rd then
        return false, "rd"
    end
    return true
end

-- The level of a score: ikemen_levels.lua's formula, measured from the
-- origin (M.origin) over levels.span. Plain levels are the rating less
-- initial_rating plus 1000, or the points themselves.
function M.level_of(cfg, score)
    if cfg.rank_by == "points" and cfg.levels.start == nil then
        return levels.level_of(cfg.levels, score)
    end
    return levels.level_of(cfg.levels, score - M.origin(cfg) + 1000)
end

-- The score of a level (the inverse of level_of, unrounded): with
-- exponential levels, origin + span * ln(level / start) / ln(top / start);
-- with plain levels, level - 1000 + initial_rating, or the level itself
-- under rank_by points.
function M.level_inverse(cfg, level)
    local lv = cfg.levels
    if lv.start == nil then
        if cfg.rank_by == "points" then
            return level
        end
        return level - 1000 + cfg.rating.initial_rating
    end
    return M.origin(cfg) + lv.span * math.log(level / lv.start) / math.log(lv.top / lv.start)
end

-- ---------------------------------------------------------------------------
-- Placement

-- Whether a player is placing: the game has placement sets and the player
-- has played fewer. A placing player has no tier, holds no title and,
-- with placement.hidden, gets no leaderboard entry.
function M.placing(cfg, record)
    local sets = cfg.placement and tonumber(cfg.placement.sets) or 0
    return sets > 0 and (tonumber(record and record.games) or 0) < sets
end

-- What answers carry while a player is placing: {label, played, needed}.
function M.placement_of(cfg, record)
    return {
        label = cfg.placement.label,
        played = tonumber(record and record.games) or 0,
        needed = cfg.placement.sets,
    }
end

-- Whether a player has a leaderboard entry at now: one ranked set or more,
-- not placing under hidden placement, and within the leaderboard's time
-- limits (M.active).
function M.listed(cfg, record, now)
    if (tonumber(record and record.games) or 0) < 1 then
        return false
    end
    if M.placing(cfg, record) and cfg.placement.hidden then
        return false
    end
    return (M.active(cfg, record, now))
end

-- ---------------------------------------------------------------------------
-- Tiers
--
-- The tiers without top, times their divisions, make steps, lowest first:
-- tier i, from a_i to the next such tier's a_(i+1), has divisions steps of
-- equal width; the first tier (the floor) and the highest have one. A
-- player's step is kept in their rating record (tier = "<key>:<division>",
-- tier_cfg = the tiers' fingerprint) and changes after each set:
--   - promotion to the highest step whose floor the value has reached (and
--     whose tier's min_sets the player has played), when that is higher;
--   - else no change while the value is within demotion_buffer of the
--     step's floor, or within promotion_protect_sets sets of a promotion;
--   - else demotion to the highest step whose floor less demotion_buffer
--     the value has reached (with tier_floor, not below the lowest step of
--     the best tier reached, tier_best).
-- A record without a step for these tiers (a new player, tiers changed)
-- gets the step its value reaches (with tier_floor, not below the lowest
-- step of tier_best, which changed tiers keep while the key is there). Tiers with top (apex tiers) are worked
-- out when an answer is made: the player's leaderboard rank must be top
-- or better too.

-- JSON with sorted keys, for fingerprints.
local function canonical(v)
    local t = type(v)
    if t == "table" then
        if is_list(v) and next(v) ~= nil then
            local parts = {}
            for i, e in ipairs(v) do
                parts[i] = canonical(e)
            end
            return "[" .. table.concat(parts, ",") .. "]"
        end
        local parts = {}
        for _, k in ipairs(sorted_keys(v)) do
            parts[#parts + 1] = string.format("%q", k) .. ":" .. canonical(v[k])
        end
        return "{" .. table.concat(parts, ",") .. "}"
    elseif t == "string" then
        return string.format("%q", v)
    elseif t == "number" then
        if v == math.floor(v) and v > -WHOLE * 2 and v < WHOLE * 2 then
            return string.format("%d", v)
        end
        return string.format("%.17g", v)
    end
    return tostring(v)
end
M.canonical = canonical

local function fill(text, values)
    return (string.gsub(text, "{([%w_]+)}", function(name)
        local v = values[name]
        if v == nil then
            return nil
        end
        return tostring(v)
    end))
end

-- The names of n divisions, lowest first: the last n of division_names
-- when it has that many, else I to V.
local function division_names(t, n)
    local given = t.division_names
    if given ~= nil and #given >= n then
        local out = {}
        for i = #given - n + 1, #given do
            out[#out + 1] = given[i]
        end
        return out
    end
    return M.DIVISION_NAMES[n]
end

-- The steps of a game's tiers: {hash, steps, apex, index, step_of,
-- first_step}, or nil and why they cannot be made. Thresholds are in the
-- unit of tiers.by: the score or the rating; with "level", min is a level
-- shown, turned into the score from which that level shows.
function M.tier_data(cfg)
    local t = cfg.tiers
    local function threshold(min)
        if t.by ~= "level" then
            return min
        end
        if min < 1 or min > MAX_LEVEL then
            return nil
        end
        if cfg.levels.start ~= nil and min - 0.5 < 1 then
            return M.level_inverse(cfg, min)
        end
        return M.level_inverse(cfg, min - 0.5)
    end
    local plain, apex, index = {}, {}, {}
    for i, tier in ipairs(t.list) do
        index[tier.key] = i
        local b = -math.huge
        if tier.min ~= nil then
            b = threshold(tier.min)
            if b == nil then
                return nil, string.format("%q has min %s, which is not a level (1 to %s)", tier.name, number_text(tier.min), grouped(MAX_LEVEL))
            end
        end
        -- With tiers by level, the level a tier starts at is its min (the
        -- level of its floor, worked out back, can round one off).
        local min_level = t.by == "level" and tier.min or nil
        if tier.top ~= nil then
            apex[#apex + 1] = { tier = i, key = tier.key, name = tier.name, floor = b, top = tier.top, min_sets = tier.min_sets or 0, min_level = min_level }
        else
            plain[#plain + 1] = { tier = i, floor = b, min_level = min_level }
        end
    end
    local steps, step_of, first_step = {}, {}, {}
    for j, p in ipairs(plain) do
        local tier = t.list[p.tier]
        local n = 1
        if j > 1 and j < #plain then
            n = tier.divisions or t.divisions
        end
        local names = division_names(t, n)
        first_step[tier.key] = #steps + 1
        for d = 0, n - 1 do
            local b = p.floor
            if d > 0 then
                b = p.floor + d * (plain[j + 1].floor - p.floor) / n
            end
            local name = tier.name
            if n > 1 then
                name = fill(t.name_format, { tier = tier.name, division = names[d + 1] })
                name = name:gsub("^%s+", ""):gsub("%s+$", "")
            end
            steps[#steps + 1] = { tier = p.tier, key = tier.key, d = d, n = n, floor = b, name = name, min_sets = tier.min_sets or 0,
                min_level = d == 0 and p.min_level or nil }
            step_of[tier.key .. ":" .. d] = #steps
        end
    end
    local basis = { tiers = t }
    if t.by == "level" then
        basis.levels = { start = cfg.levels.start, top = cfg.levels.top, span = cfg.levels.span, initial = cfg.rating.initial_rating }
        if cfg.rank_by == "points" then
            basis.levels.points = cfg.points.start
        end
    end
    local hash = string.sub(nk.sha256_hash(canonical(basis)), 1, 8)
    return { hash = hash, steps = steps, apex = apex, index = index, step_of = step_of, first_step = first_step }
end

-- The level text of a step's (or apex tier's) floor.
local function floor_level_text(cfg, st)
    if st.min_level ~= nil then
        return levels.format(math.floor(st.min_level + 0.5))
    end
    return levels.format(M.level_of(cfg, st.floor))
end

-- The value a player's tier is decided by: their score, or their rating
-- for tiers by "rating".
function M.tier_value(cfg, record)
    if cfg.tiers ~= nil and cfg.tiers.by == "rating" then
        return tonumber(record and record.rating) or cfg.rating.initial_rating
    end
    return M.score(cfg, record)
end

-- The highest step value x reaches with g sets played (step 1 at least).
local function raw_step(td, x, g)
    for s = #td.steps, 1, -1 do
        local st = td.steps[s]
        if st.floor <= x and g >= st.min_sets then
            return s
        end
    end
    return 1
end

-- The step kept in a record for these tiers, or nil.
local function stored_step(td, record)
    if type(record.tier) ~= "string" or record.tier_cfg ~= td.hash then
        return nil
    end
    return td.step_of[record.tier]
end

-- The lowest step tier_floor allows a record (the first step of the best
-- tier it reached, tier_best), or nil.
local function floor_step(cfg, td, record)
    if cfg.tiers.tier_floor and type(record.tier_best) == "string" then
        return td.first_step[record.tier_best]
    end
    return nil
end

-- The step of a record: the one kept for these tiers, else the one its
-- value x reaches with g sets, not below floor_step.
local function record_step(cfg, td, record, x, g)
    local s = stored_step(td, record)
    if s ~= nil then
        return s
    end
    s = raw_step(td, x, g)
    local lowest = floor_step(cfg, td, record)
    if lowest ~= nil and s < lowest then
        s = lowest
    end
    return s
end

-- A player's tier now, from their record and their leaderboard rank (nil:
-- none or not read; apex tiers need it): nil when the game has no tiers;
-- {placing = true, placement} while placing; else {step, tier_index, key,
-- name, division (1 for the lowest, 0 in a tier of one division), ordinal
-- (to compare tiers), apex, progress, at_risk, next_name, next_value}.
function M.tier_view(cfg, record, rank)
    local td = cfg.tier_data
    if td == nil then
        return nil
    end
    record = record or {}
    if M.placing(cfg, record) then
        return { placing = true, placement = M.placement_of(cfg, record) }
    end
    local x = M.tier_value(cfg, record)
    local g = tonumber(record.games) or 0
    local s = record_step(cfg, td, record, x, g)
    local st = td.steps[s]
    local v = {
        step = s,
        tier_index = st.tier,
        key = st.key,
        name = st.name,
        division = st.n > 1 and st.d + 1 or 0,
        ordinal = st.tier * 8 + st.d,
    }
    rank = tonumber(rank)
    local top = nil
    if rank ~= nil and rank >= 1 then
        for _, a in ipairs(td.apex) do
            if x >= a.floor and rank <= a.top and g >= a.min_sets then
                top = a
            end
        end
    end
    if top ~= nil then
        v.apex = true
        v.tier_index, v.key, v.name, v.division, v.ordinal = top.tier, top.key, top.name, 0, top.tier * 8
        return v
    end
    if x < st.floor then
        v.at_risk = true
    end
    local nxt = td.steps[s + 1]
    if nxt ~= nil then
        v.next_name = nxt.name
        v.next_value = nxt.floor
        v.next_level_text = floor_level_text(cfg, nxt)
        if st.floor > -math.huge then
            local p = math.floor(100 * (x - st.floor) / (nxt.floor - st.floor))
            v.progress = math.max(0, math.min(99, p))
        end
    end
    return v
end

-- Adds the tier block of a view (tier_view) to out: tier, tier_key,
-- tier_index, division, tier_progress, tier_at_risk, next_tier,
-- next_tier_level_text and next_tier_value; or placement while placing.
-- Nothing without tiers.
function M.tier_fields(cfg, view, out)
    if view == nil then
        return out
    end
    if view.placing then
        out.placement = view.placement
        return out
    end
    out.tier = view.name
    out.tier_key = view.key
    out.tier_index = view.tier_index
    out.division = view.division
    if view.progress ~= nil then
        out.tier_progress = view.progress
    end
    if view.at_risk then
        out.tier_at_risk = true
    end
    if view.next_name ~= nil then
        out.next_tier = view.next_name
        out.next_tier_value = round6(view.next_value)
        out.next_tier_level_text = view.next_level_text or levels.format(M.level_of(cfg, view.next_value))
    end
    return out
end

-- After a set: the player's step in after (their record with the set
-- counted), from before (their record before it). Returns what changed
-- ({step_before, step, promoted, demoted, placed, announce}), or nil when
-- the game has no tiers.
function M.update_tier(cfg, after, before)
    local td = cfg.tier_data
    if td == nil then
        return nil
    end
    local t = cfg.tiers
    local change = {}
    if M.placing(cfg, after) then
        after.tier, after.tier_cfg, after.tier_hold = nil, nil, nil
        return change
    end
    local x = M.tier_value(cfg, after)
    local g = tonumber(after.games) or 0
    local s0 = nil
    if not M.placing(cfg, before) then
        s0 = record_step(cfg, td, before, M.tier_value(cfg, before), tonumber(before.games) or 0)
    end
    local hold = nil
    if before.tier_cfg == td.hash then
        hold = tonumber(before.tier_hold)
    end
    local r = raw_step(td, x, g)
    local s
    if s0 == nil then
        s = r
        change.placed = true
        hold = nil
    elseif r > s0 then
        s = r
        hold = g + t.promotion_protect_sets
        change.promoted = true
    elseif x >= td.steps[s0].floor - t.demotion_buffer or (hold ~= nil and g <= hold) then
        s = s0
    else
        s = 1
        for i = s0 - 1, 1, -1 do
            if x >= td.steps[i].floor - t.demotion_buffer then
                s = i
                break
            end
        end
        -- Never above s0: a demotion does not move a player up.
        local lowest = floor_step(cfg, td, before)
        if lowest ~= nil and s < lowest then
            s = math.min(lowest, s0)
        end
        if s < s0 then
            change.demoted = true
        end
    end
    local st = td.steps[s]
    after.tier = st.key .. ":" .. st.d
    after.tier_cfg = td.hash
    after.tier_hold = hold
    local best = type(before.tier_best) == "string" and td.first_step[before.tier_best] and before.tier_best or nil
    if best == nil or st.tier > td.index[best] then
        best = st.key
    end
    after.tier_best = best
    change.step_before, change.step = s0, s
    if (change.promoted or change.placed) and (s0 == nil or td.steps[s0].tier ~= st.tier) then
        local announce = t.list[st.tier].announce
        if announce ~= nil then
            change.announce = fill(announce, { tier = st.name })
        end
    end
    return change
end

-- The announcement of a promotion from view before to view after (their
-- tier_view, apex tiers included): the announce text of the tier reached,
-- when the tier (not only the division) went up, or nil.
function M.tier_announce(cfg, before, after)
    if cfg.tier_data == nil or after == nil or after.placing or after.tier_index == nil then
        return nil
    end
    if before ~= nil and not before.placing and (before.ordinal >= after.ordinal or before.tier_index == after.tier_index) then
        return nil
    end
    local announce = cfg.tiers.list[after.tier_index].announce
    if announce == nil then
        return nil
    end
    return fill(announce, { tier = after.name })
end

-- ---------------------------------------------------------------------------
-- Stats

M.STATS = { "streak", "best_streak", "upset_wins", "best_upset", "opponents" }

-- Fills the stats a record lacks (a record from before them): 0, and the
-- peak its score now. A stored peak stays as it is: only a set that
-- counted fully raises it (update_stats).
function M.fill_stats(cfg, record, now)
    for _, k in ipairs(M.STATS) do
        record[k] = tonumber(record[k]) or 0
    end
    record.peak = tonumber(record.peak) or M.score(cfg, record, now)
    record.peak_rating = tonumber(record.peak_rating) or math.max(record.rating, cfg.rating.initial_rating)
    if type(record.earned) ~= "table" then
        record.earned = nil
    end
    return record
end

-- After a set: winner w and loser l (records with the new ratings and
-- counts), wb and lb their records before it; new_pair when the two had not
-- met before; now in Unix seconds; weight the set's repeat weight (1 when
-- nil). A set that counted less (weight below 1) still counts in wins,
-- losses and games, but leaves the winner's streak, a win streak of the
-- loser's, the upsets and the peaks as they were (a loss streak still
-- grows).
function M.update_stats(cfg, w, l, wb, lb, new_pair, now, weight)
    M.fill_stats(cfg, wb, now)
    M.fill_stats(cfg, lb, now)
    for _, k in ipairs(M.STATS) do
        w[k], l[k] = wb[k], lb[k]
    end
    local damped = (tonumber(weight) or 1) < 1
    if damped then
        w.streak = wb.streak
        l.streak = lb.streak > 0 and lb.streak or lb.streak - 1
    else
        w.streak = math.max(wb.streak, 0) + 1
        l.streak = math.min(lb.streak, 0) - 1
    end
    w.best_streak = math.max(wb.best_streak, w.streak)
    for _, pair in ipairs({ { w, wb }, { l, lb } }) do
        local rec, before = pair[1], pair[2]
        if damped then
            rec.peak, rec.peak_rating = before.peak, before.peak_rating
        else
            rec.peak = math.max(before.peak, M.score(cfg, rec, now))
            rec.peak_rating = math.max(before.peak_rating, rec.rating)
        end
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
    if gap > 0 and not damped then
        w.best_upset = math.max(wb.best_upset, gap)
        if gap >= cfg.upset_margin then
            w.upset_wins = wb.upset_wins + 1
        end
    end
end

-- ---------------------------------------------------------------------------
-- Titles

-- What a title is checked against: a record's (and leaderboard entry's)
-- numbers, the player's rank (nil: none, or not looked up), the time and,
-- in a game with tiers, the player's tier (view: their tier_view, made
-- here when not given).
function M.facts(cfg, record, rank, now, view)
    record = record or {}
    local score = M.score(cfg, record, now)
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
    f.peak_level = M.level_of(cfg, tonumber(record.peak) or score)
    f.placing = M.placing(cfg, record)
    if cfg.tier_data ~= nil and not f.placing then
        view = view or M.tier_view(cfg, record, rank)
        f.tier_index = view and view.tier_index
    end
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
    if t.min_tier ~= nil and (t.min_tier_index == nil or f.tier_index == nil or f.tier_index < t.min_tier_index) then
        return false
    end
    return true
end

-- The titles a player holds, in list order: those whose conditions f meets,
-- and the kept titles earned before. The first is the one shown. A placing
-- player holds none.
function M.titles_held(cfg, f)
    local out = {}
    if f.placing then
        return out
    end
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
    if not cfg.keep_titles or M.placing(cfg, record) then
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
    if t.min_tier ~= nil then
        parts[#parts + 1] = (t.min_tier_name or t.min_tier) .. " or higher"
    end
    return table.concat(parts, " and ")
end

-- ---------------------------------------------------------------------------
-- How ranking works, for players (ikemen_ranking_info)

-- The name of a game's rating system, for players: "classic Elo", "Elo
-- with the upset rule", "Glicko-2", or "ladder points" for a game ranked
-- by points.
function M.system_name(cfg)
    if cfg.rank_by == "points" then
        return M.PRESET_NAMES.ladder_points
    end
    if cfg.rating.system == "glicko2" then
        return M.PRESET_NAMES.glicko2
    end
    return cfg.rating.upset_loss == "regular" and M.PRESET_NAMES.elo_upset_rule or M.PRESET_NAMES.classic_elo
end

-- The ranking settings of a game as players may see them: {system,
-- system_name, rank_by, label, placement, levels, tiers, titles, matching},
-- with repeat damping repeat {free_sets, window_hours}, with points points
-- {start, win, loss, upset_bonus_per_100, upset_bonus_max, floor}, and
-- tier_floor when a tier reached is kept. Hidden titles are left out
-- unless holds (a set of title keys) has them.
function M.info(cfg, holds)
    holds = holds or {}
    local out = {
        system = cfg.rating.system,
        system_name = M.system_name(cfg),
        rank_by = cfg.rank_by,
        label = cfg.levels.label,
        placement = { sets = cfg.placement.sets, label = cfg.placement.label, hidden = cfg.placement.hidden },
        levels = { start_text = levels.format(M.level_of(cfg, M.origin(cfg))) },
        tiers = {},
        titles = {},
    }
    if cfg.levels.start ~= nil then
        out.levels.top_text = levels.format(M.level_of(cfg, M.origin(cfg) + cfg.levels.span))
    end
    if cfg.points ~= nil then
        out.points = copy(cfg.points)
    end
    local td = cfg.tier_data
    if td ~= nil and cfg.tiers.tier_floor then
        out.tier_floor = true
    end
    if td ~= nil then
        for i, tier in ipairs(cfg.tiers.list) do
            local entry = { key = tier.key, name = tier.name, index = i, divisions = {} }
            local first = td.first_step[tier.key]
            if first ~= nil then
                local st = td.steps[first]
                if st.n > 1 then
                    for d = 0, st.n - 1 do
                        entry.divisions[#entry.divisions + 1] = td.steps[first + d].name
                    end
                end
                if st.floor > -math.huge then
                    entry.min_value = round6(st.floor)
                    entry.min_level_text = floor_level_text(cfg, st)
                end
            else
                for _, a in ipairs(td.apex) do
                    if a.tier == i then
                        entry.min_value = round6(a.floor)
                        entry.min_level_text = floor_level_text(cfg, a)
                    end
                end
                entry.top = tier.top
            end
            if (tier.min_sets or 0) > 0 then
                entry.min_sets = tier.min_sets
            end
            out.tiers[#out.tiers + 1] = entry
        end
    end
    out.matching = { near_range = cfg.matching.near_range, open = cfg.matching.open }
    if cfg.matching.widen_by_rd then
        out.matching.max_near_range = cfg.matching.max_near_range
    end
    if cfg["repeat"].free_sets > 0 then
        out["repeat"] = { free_sets = cfg["repeat"].free_sets, window_hours = cfg["repeat"].window_hours }
    end
    for _, t in ipairs(cfg.titles) do
        if not t.hidden or holds[t.key] then
            out.titles[#out.titles + 1] = { key = t.key, name = t.name, text = t.description or M.title_sentence(t), keep = t.keep or nil }
        end
    end
    return out
end

-- The conditions of a title as a sentence: "Top 10 and 100 wins".
function M.title_sentence(t)
    local text = M.title_text(t)
    return (string.gsub(text, "^%l", string.upper))
end

-- ---------------------------------------------------------------------------
-- Descriptions for the log

local function describe_rating(cfg)
    local r = cfg.rating
    if r.system == "glicko2" then
        local inner = string.format("start %s, scale %s, RD %s for a new player, %s to %s, volatility %s, tau %s",
            number_text(r.initial_rating), number_text(r.rating_scale), number_text(r.rd_initial), number_text(r.rd_min),
            number_text(r.rd_max), number_text(r.volatility), number_text(r.tau))
        if r.rating_period_days > 0 then
            inner = inner .. string.format(", RD grows every %s idle %s", number_text(r.rating_period_days), r.rating_period_days == 1 and "day" or "days")
        else
            inner = inner .. ", RD does not grow while idle"
        end
        if r.floor ~= nil then
            inner = inner .. ", floor " .. number_text(r.floor)
        end
        if r.max_change ~= nil then
            inner = inner .. ", at most " .. number_text(r.max_change) .. " a set"
        end
        return "Glicko-2 (" .. inner .. ")"
    end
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

-- Ladder points, for the log: "ladder points (start 0, a win +20, a loss
-- -10, an upset bonus of 2 per 100 rating points up to 10, floor 0)".
local function describe_points(cfg)
    local p = cfg.points
    local text = string.format("ladder points (start %s, a win +%s, a loss -%s", grouped(p.start), grouped(p.win), grouped(p.loss))
    if p.upset_bonus_per_100 > 0 and p.upset_bonus_max > 0 then
        text = text .. string.format(", an upset bonus of %s per 100 rating points up to %s", number_text(p.upset_bonus_per_100), grouped(p.upset_bonus_max))
    end
    return text .. ", floor " .. grouped(p.floor) .. ")"
end

local function describe_levels(cfg)
    local lv = cfg.levels
    local of = ({ conservative = "score", points = "points" })[cfg.rank_by] or "rating"
    if lv.start == nil then
        if of == "points" then
            return string.format("levels: the points, labelled %q", lv.label)
        end
        return string.format("levels: the %ss, labelled %q", of, lv.label)
    end
    return string.format("levels: %s %s at %s %s to %s at %s", lv.label, grouped(lv.start), of, number_text(M.origin(cfg)),
        grouped(lv.top), number_text(M.origin(cfg) + lv.span))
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

local function describe_tiers(cfg)
    local t = cfg.tiers
    local parts = {}
    for _, tier in ipairs(t.list) do
        local text = tier.name
        if tier.min ~= nil then
            text = text .. " " .. grouped(tier.min)
        end
        if tier.top ~= nil then
            text = text .. " (top " .. grouped(tier.top) .. ")"
        end
        parts[#parts + 1] = text
    end
    local by = ({ score = cfg.rank_by == "points" and "points" or "score", rating = "rating", level = cfg.levels.label })[t.by]
    local text = string.format("tiers by %s: %s", by, table.concat(parts, ", "))
    local opts = {}
    if t.divisions > 1 then
        opts[#opts + 1] = string.format("%d divisions", t.divisions)
    end
    if t.demotion_buffer > 0 then
        opts[#opts + 1] = "demotion buffer " .. number_text(t.demotion_buffer)
    end
    if t.promotion_protect_sets > 0 then
        opts[#opts + 1] = string.format("%d %s kept after a promotion", t.promotion_protect_sets, t.promotion_protect_sets == 1 and "set" or "sets")
    end
    if t.tier_floor then
        if cfg.rank_by == "points" and t.by ~= "rating" then
            opts[#opts + 1] = "a tier reached is kept, and so are its points"
        else
            opts[#opts + 1] = "a tier reached is kept"
        end
    end
    if #opts > 0 then
        text = text .. "; " .. table.concat(opts, ", ")
    end
    return text
end

-- The parts of the log line for the score, the leaderboard's limits, the
-- matching windows and repeat damping, each only when it is not the
-- classic one.
local function describe_ranking(cfg)
    local parts = {}
    if cfg.rank_by == "conservative" then
        parts[#parts + 1] = string.format("ranked by rating less %s RD", number_text(cfg.conservative_factor))
    end
    local lb = cfg.leaderboard
    if lb.active_days ~= nil then
        parts[#parts + 1] = string.format("listed after a set within %s %s", grouped(lb.active_days), lb.active_days == 1 and "day" or "days")
    end
    if lb.max_rd ~= nil then
        parts[#parts + 1] = "listed while RD is at most " .. number_text(lb.max_rd)
    end
    local m = cfg.matching
    local classic = M.PRESETS.classic_elo.matching
    if m.near_range ~= classic.near_range or m.open ~= classic.open or m.max_old_range ~= classic.max_old_range or m.widen_by_rd then
        local text = "matching: near " .. number_text(m.near_range)
        if m.widen_by_rd then
            text = text .. ", widened by RD up to " .. number_text(m.max_near_range)
        end
        text = text .. (m.open and ", open on" or ", open off")
        if m.max_old_range ~= classic.max_old_range then
            text = text .. ", older games at most " .. number_text(m.max_old_range)
        end
        parts[#parts + 1] = text
    end
    local rp = cfg["repeat"]
    if rp.free_sets > 0 then
        parts[#parts + 1] = string.format("repeat limit: %d %s against one opponent within %s hours %s fully, then each %s times the one before (at least %s)",
            rp.free_sets, rp.free_sets == 1 and "set" or "sets", number_text(rp.window_hours), rp.free_sets == 1 and "counts" or "count",
            number_text(rp.factor), number_text(rp.min_weight))
    end
    return parts
end

-- A game's settings in one line (after "default: " or `game "id": `).
function M.describe(cfg)
    local text = describe_rating(cfg)
    if cfg.points ~= nil then
        if cfg.rank_by == "points" then
            -- Ranked by points, matched by the hidden rating.
            text = describe_points(cfg) .. ", ranked by points; matched by " .. text
        else
            text = text .. "; " .. describe_points(cfg) .. ", not ranked by them"
        end
    end
    text = text .. "; " .. describe_levels(cfg)
    for _, part in ipairs(describe_ranking(cfg)) do
        text = text .. "; " .. part
    end
    if cfg.tiers ~= nil then
        text = text .. "; " .. describe_tiers(cfg)
    end
    if cfg.placement.sets > 0 then
        text = text .. string.format("; placement: %d sets (%s)", cfg.placement.sets,
            cfg.placement.hidden and "not on the leaderboard meanwhile" or "on the leaderboard")
    end
    text = text .. "; " .. describe_titles(cfg)
    if cfg.show_tier_as_title and cfg.tiers ~= nil then
        text = text .. "; the tier is the title of players with none"
    end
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
    for id in pairs(matching_game_config) do add(id) end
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
            elseif p.path == "tiers" then
                if v == nil or v == false then
                    text = text .. string.format(" (no tiers, from %s)", source)
                else
                    text = text .. string.format(" (using the tiers from %s)", source)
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

-- ---------------------------------------------------------------------------
-- Previews (ikemen_ranking_preview): what a game's leaderboard would show
-- under other settings, from the stored rating records, writing nothing.

-- A player's leaderboard score at now: their score (M.score) times 1000,
-- rounded, at least 0; 0 while placing (listed when placement is not
-- hidden), so that they come after every placed player.
function M.entry_score(cfg, record, now)
    if M.placing(cfg, record) then
        return 0
    end
    return math.max(0, math.floor(M.score(cfg, record, now) * 1000 + 0.5))
end

-- A proposed ranking value as IKEMEN_RANKING takes it: an object with
-- default or games is the whole value, any other object one entry, the
-- default (as a -server profile's ranking). Anything else stays as it is
-- (the check says what is wrong with it).
function M.whole_value(text)
    text = tostring(text or "")
    if not string.find(text, "%S") then
        return ""
    end
    local ok, value = pcall(nk.json_decode, text)
    if not ok or not is_object(value) or value.default ~= nil or value.games ~= nil then
        return text
    end
    return '{"default":' .. text .. "}"
end

-- A game's board under cfg at now, from stored records (a list of
-- {user_id, record}, each record with rating, wins, losses and games):
-- the players listed (M.listed) in leaderboard order (score, then wins,
-- then the higher user id), each {rank, user_id, score, level_text, tier, tier_key,
-- title, wins, losses, games}, at most top of them; and the counts:
-- tiers ({[tier key] = players}), placing, listed. Every record with a set
-- counts in tiers or placing (M.placing, with tiers or without), listed or
-- not (an unlisted player has no rank, so no apex tier). A placing row's
-- tier is the placement text, "<label> <played>/<needed>".
function M.preview_board(cfg, records, now, top)
    local listed = {}
    local counts = { tiers = {}, placing = 0, listed = 0 }
    for _, r in ipairs(records) do
        local rec = r.record
        if (tonumber(rec.games) or 0) >= 1 then
            if M.listed(cfg, rec, now) then
                listed[#listed + 1] = { r = r, entry = M.entry_score(cfg, rec, now), wins = math.max(0, math.floor(tonumber(rec.wins) or 0)) }
            elseif M.placing(cfg, rec) then
                counts.placing = counts.placing + 1
            else
                local view = M.tier_view(cfg, rec, nil)
                if view ~= nil then
                    counts.tiers[view.key] = (counts.tiers[view.key] or 0) + 1
                end
            end
        end
    end
    table.sort(listed, function(a, b)
        if a.entry ~= b.entry then
            return a.entry > b.entry
        end
        if a.wins ~= b.wins then
            return a.wins > b.wins
        end
        -- Equal scores and wins: the higher user id first, as Nakama
        -- orders such leaderboard records.
        return tostring(a.r.user_id) > tostring(b.r.user_id)
    end)
    counts.listed = #listed
    local rows = {}
    for i, e in ipairs(listed) do
        local rec = e.r.record
        local placing = M.placing(cfg, rec)
        local view = nil
        if placing then
            counts.placing = counts.placing + 1
        else
            view = M.tier_view(cfg, rec, i)
            if view ~= nil then
                counts.tiers[view.key] = (counts.tiers[view.key] or 0) + 1
            end
        end
        if i <= top then
            local score = M.score(cfg, rec, now)
            local row = {
                rank = i,
                user_id = e.r.user_id,
                score = M.round6(score),
                level_text = levels.format(M.level_of(cfg, score)),
                wins = tonumber(rec.wins) or 0,
                losses = tonumber(rec.losses) or 0,
                games = tonumber(rec.games) or 0,
            }
            if placing then
                local p = M.placement_of(cfg, rec)
                row.tier = string.format("%s %d/%d", p.label, p.played, p.needed)
            elseif view ~= nil then
                row.tier, row.tier_key = view.name, view.key
            end
            if #cfg.titles > 0 then
                local held = M.titles_held(cfg, M.facts(cfg, rec, i, now, view))
                row.title = held[1] and held[1].name or nil
            end
            if row.title == nil and cfg.show_tier_as_title and view ~= nil then
                row.title = view.name
            end
            rows[#rows + 1] = row
        end
    end
    return rows, counts
end

-- What changes the meaning of stored numbers between two settings of a
-- game (texts, maybe none): the rating system, initial_rating,
-- rating_scale, ladder points turned on or off, points.start. Stored
-- ratings are never converted, so such a change on a server with stored
-- ratings goes with a reset of the game's ranked data.
function M.base_changes(before, after)
    local out = {}
    local a, b = before.rating, after.rating
    if a.system ~= b.system then
        out[#out + 1] = string.format("the rating system changes (%s to %s)", a.system, b.system)
    end
    if a.initial_rating ~= b.initial_rating then
        out[#out + 1] = string.format("initial_rating changes (%s to %s)", number_text(a.initial_rating), number_text(b.initial_rating))
    end
    if a.rating_scale ~= b.rating_scale then
        out[#out + 1] = string.format("rating_scale changes (%s to %s)", number_text(a.rating_scale), number_text(b.rating_scale))
    end
    if before.points == nil and after.points ~= nil then
        out[#out + 1] = "ladder points are turned on"
    elseif before.points ~= nil and after.points == nil then
        out[#out + 1] = "ladder points are turned off"
    elseif before.points ~= nil and before.points.start ~= after.points.start then
        out[#out + 1] = string.format("points.start changes (%s to %s)", number_text(before.points.start), number_text(after.points.start))
    end
    return out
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
