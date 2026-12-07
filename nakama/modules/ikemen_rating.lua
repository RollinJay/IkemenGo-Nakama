local nk = require("nakama")
local ranked = require("ikemen_ranked")
local levels = require("ikemen_levels")
local ranking = require("ikemen_ranking")
local limits = require("ikemen_limits")

-- IKEMEN GO Elo storage and ranked set results.
--
-- Ratings change once per ranked set (a best-of-N series in a ranked
-- session, ikemen_ranked.lua), never per match. When a set is decided, each
-- player's game claims its winner (ikemen_submit_result). The server accepts
-- a claim only for a set it recorded, from one of the set's two players,
-- while the set is open. Two claims that name the same winner settle the
-- set: one storage transaction writes a settlement marker, both new ratings
-- and the set's record, so retries and simultaneous claims settle a set
-- once. Claims that disagree mark the set disputed, for a moderator
-- (ikemen_moderation.lua), who can also settle it.
--
-- This does not prove who won: two players who agree on a false result are
-- believed. Moderators can watch the set's replays (ikemen_ranked.lua).
--
-- How a set changes the ratings, the levels players see and the titles
-- they can hold are the server's ranking settings (ikemen_ranking.lua,
-- IKEMEN_RANKING). The answers below carry the level next to the rating:
-- level, level_text and label. On a server whose settings give the game
-- titles, the answers also carry the title the player holds (title, left
-- out when none): the first title of the list whose conditions the player
-- meets when the answer is made (rank, wins, streaks, upsets, ...), or a
-- kept title they earned before.
--
-- Each player's rating record (ikemen_rating/<game>) also keeps their
-- accomplishment stats, updated by every settled set: streak (wins in a
-- row, or losses as a negative number), best_streak, peak and peak_rating,
-- upset_wins, best_upset, opponents (distinct, counted by the pair object
-- ikemen_rating_pairs, one per pair of players), first_set and last_set
-- (Unix seconds), earned (the keys of kept titles) and v (2). Under
-- Glicko-2 it also keeps the player's rating deviation and volatility (rd,
-- vol), and in a game with ladder points (a points object) the player's
-- points; rating is always the matchmaking rating, on the Elo scale. The
-- pair object also counts a pair's sets within the repeat window, which
-- gives a set against a repeat opponent its weight (ranking.repeat_weight):
-- such a set changes the ratings less, and its answers carry weight.
--
-- Once a set has settled, both players' entries on the game's leaderboard
-- are written, and each player is sent a notification (subject
-- ikemen_ranked_settled) with their level before and after. A disputed set
-- sends both players ikemen_ranked_disputed instead; a void set sends
-- nothing. Neither the leaderboard nor the notifications can undo a
-- settlement: their failures are logged.
--
-- ikemen_submit_result: {match_id, set, winner} -> {accepted, settled, status,
-- match_id, rating, level, level_text, label, opponent_rating,
-- opponent_level, opponent_level_text, result}. match_id is the ranked
-- session's match id, set the set's number in the session (1 by default),
-- and winner the user id of the set's winner. The ratings and levels come
-- once the set is settled (the caller's alone in the answer to a claim sent
-- again: their rating now), with title, the caller's title now (left out
-- when none). result is what the set changed for the caller,
-- kept with the set when it settled (below): {won, label, rating_before,
-- rating, level_before, level_before_text, level, level_text, change,
-- change_text}, the fields of the ikemen_ranked_settled notification. The
-- answer to a claim sent again has it too, so that a game that sends its
-- claim again later (it had no answer) can show the set's result; a set
-- settled before the server kept results has none. The first version's
-- fields still work: result (1: the caller won, 0: the caller lost) in place
-- of winner, opponent_id (checked when given), game (checked when given)
-- and replay_hash (claims whose hashes differ disagree).
--
-- The record of a settled set keeps each player's result: results, by user
-- id, {won, label, rating_before, rating, level_before, level} (the Elo
-- ratings and levels before and after the set; the levels and their label
-- as the server's level settings made them then), and titles_earned (the
-- names of the kept titles the set earned the player, when any). The
-- moderators' list (ikemen_moderation.lua) shows them.
--
-- ikemen_get_rating: {game} -> {rating, games, wins, losses, level,
-- level_text, label, title, system, rank_by, rd, score, points, stats,
-- titles_held}: the caller's rating (rd under Glicko-2, with idle growth;
-- score with rank_by conservative or points, which the level comes from;
-- points in a game with ladder points). stats is {streak, best_streak, peak_level,
-- peak_level_text, upset_wins, best_upset, opponents, last_set};
-- titles_held lists every title the caller holds, in list order (only on a
-- server whose settings give the game titles). It stores the kept titles
-- the caller meets and has not earned yet (titles added to the settings
-- later), and writes the caller's leaderboard entry when the caller has
-- played a ranked set and the entry is missing or older (a rating from
-- before the leaderboards, a write that failed, or the first version's
-- metadata).
--
-- ikemen_leaderboard: {game, limit, cursor} -> {label, records, cursor, mine}
-- The game's leaderboard, highest rating first: limit 1 to 100 records (20
-- by default), cursor the cursor of the previous page ("" after the last
-- page). Each record is {rank, user_id, name, level, level_text, wins,
-- losses, title}, name the player's online name (the account's display name, or
-- its username until the player chooses one; at most 16 characters). mine
-- is the caller's own record, left out when the caller has none or the
-- call has no player's session (a call with the server's http_key). A game
-- whose leaderboard does not exist yet (no set has settled) has no
-- records.
--
-- The leaderboards are Nakama leaderboards, ikemen_rating.<game>, created
-- when a game's first set settles: authoritative (players cannot write to
-- them), highest score first, with each player's score (the rating, the
-- conservative rating or the points, ranking.score) times 1000, rounded,
-- as the score (at least 0; finer than the rating rounded, so that the order
-- follows the levels, which come from the exact rating) and the sets won as
-- the subscore; the record's metadata (version 2, v) has the rating itself,
-- the points (with ladder points), wins, losses, games and the stats above, so that levels and titles are
-- computed when the leaderboard is read, with no other read.
--
-- Notifications (Nakama notifications, persistent: a player who is not
-- connected finds them with Nakama's notification list):
--   ikemen_ranked_settled (code 4101): {match_id (the set id), session, set,
--     game, won, settled_by, label, rating_before, rating, level_before,
--     level_before_text, level, level_text, change, change_text, wins,
--     losses, title_before, title}. change is level - level_before;
--     change_text has its sign (+1,239, -1,239, +0). title_before is the
--     title the player held just before the set's leaderboard entries were
--     written, title the one they hold after (each left out when none): a
--     title newly earned has a title different from title_before. The
--     answer to the claim that settled the set has them in its result too.
--     titles_earned (when any): the names of the kept titles this set
--     earned the player, also in the claims' result. weight (below 1): the
--     set counted less (a repeat opponent); rd: the RD after the set, under
--     Glicko-2; points_before and points: the player's points before and
--     after the set, in a game with ladder points.
--   ikemen_ranked_disputed (code 4102): {match_id, session, set, game,
--     reason}: the claims disagree (claims_disagree, replay_hash_disagree),
--     or the second claim did not come in time (claim_timeout); a moderator
--     decides.
--
-- Errors (Nakama RPC error codes):
--   3 INVALID_ARGUMENT     a field is missing or does not fit the set
--   5 NOT_FOUND            the server made no ranked session (or set) with this id
--   7 PERMISSION_DENIED    the caller was not one of the set's players
--   9 FAILED_PRECONDITION  the match is not ranked (an unranked session, a
--                          lobby), the set takes no more claims (settled,
--                          disputed or void), or the caller already claimed
--                          the other winner
--  10 ABORTED              the set kept changing meanwhile; retry
--  16 UNAUTHENTICATED      no player's session (claims come from players)
-- ikemen_get_rating and ikemen_leaderboard refuse a payload without game,
-- and ikemen_leaderboard a limit out of range or a game id over 114 bytes,
-- with 3 INVALID_ARGUMENT.

-- The settings of each game's ratings, levels and titles are the server's
-- ranking settings (ikemen_ranking.lua: IKEMEN_RANKING in Nakama's
-- runtime.env, with presets). GAME_CONFIG is an older, lower layer for the
-- rating fields of a game (initial_rating, k_factor, rating_scale,
-- upset_loss, provisional_sets, provisional_k_factor, floor, max_change):
-- IKEMEN_RANKING wins over it. The matchmaker reads the ratings with these
-- settings too.
local GAME_CONFIG = {
    -- ["my_game"] = { k_factor = 24 },
}
ranking.use_rating_game_config(GAME_CONFIG)

-- The classic_elo preset's rating values, for older callers.
local DEFAULTS = {}
for k, v in pairs(ranking.PRESETS.classic_elo.rating) do
    DEFAULTS[k] = v
end

-- The Elo settings of game (a flat table: initial_rating, k_factor,
-- rating_scale, upset_loss, ...): the rating fields of its ranking
-- settings, with the server's runtime.env when context is given.
local function config_for(game, context)
    local cfg = {}
    for k, v in pairs(ranking.resolve(context, game).rating) do
        cfg[k] = v
    end
    return cfg
end

-- The rating changes of a set: winner (rated w) beat loser (rated l). Returns
-- the winner's gain and the loser's loss (both at least 0), by cfg, a flat
-- table of Elo settings (config_for).
local function rating_changes(cfg, w, l)
    return ranking.elo_changes({
        k_factor = cfg.k_factor,
        rating_scale = cfg.rating_scale,
        upset_loss = cfg.upset_loss,
        provisional_sets = 0,
        max_change = cfg.max_change,
    }, w, l)
end

local function rating_key(game)
    return game
end

-- Notification subjects and codes.
local SETTLED = "ikemen_ranked_settled"
local DISPUTED = "ikemen_ranked_disputed"
local SETTLED_CODE = 4101
local DISPUTED_CODE = 4102

-- Returns the rating record plus the storage version ("*" when absent) so the
-- settlement write can use optimistic concurrency. games, wins and losses
-- count ranked sets. The record keeps every field stored (the stats, and
-- fields of newer modules), with rating, wins, losses and games filled in.
local function read_rating(user_id, game, context)
    local cfg = ranking.resolve(context, game)
    local records = nk.storage_read({{
        collection = "ikemen_rating",
        key = rating_key(game),
        user_id = user_id,
    }})
    local record = {}
    local version = "*"
    if #records > 0 then
        version = records[1].version
        if type(records[1].value) == "table" then
            for k, v in pairs(records[1].value) do
                record[k] = v
            end
        end
    end
    record.rating = tonumber(record.rating) or cfg.rating.initial_rating
    record.wins = tonumber(record.wins) or 0
    record.losses = tonumber(record.losses) or 0
    record.games = tonumber(record.games) or 0
    return record, version
end

-- A game's level of a score (ikemen_ranking.lua; the rating, unless the
-- game ranks by the conservative rating): the level of the score new
-- players start with is levels.start.
local function level_of(context, game, score)
    return ranking.level_of(ranking.resolve(context, game), score)
end

-- A player's score now, from their rating record (ranking.score).
local function score_of(context, game, record, now)
    return ranking.score(ranking.resolve(context, game), record, now)
end

-- Adds level, level_text and label of the score to out.
local function level_fields(context, game, score, out)
    local cfg = ranking.resolve(context, game)
    local level = ranking.level_of(cfg, score)
    out.level = level
    out.level_text = levels.format(level)
    out.label = cfg.levels.label
    return out
end

local function label_of(context, game)
    return ranking.resolve(context, game).levels.label
end

local function rating_object(user_id, game, record, version)
    return {
        collection = "ikemen_rating",
        key = rating_key(game),
        user_id = user_id,
        value = record,
        version = version,
        permission_read = 1,
        permission_write = 0,
    }
end

-- A shallow copy of a record.
local function snapshot(record)
    local out = {}
    for k, v in pairs(record) do
        out[k] = v
    end
    return out
end

local function is_settled(id)
    local marker = nk.storage_read({{ collection = "ikemen_settlement", key = id }})
    return #marker > 0
end

-- ---------------------------------------------------------------------------
-- Leaderboards

local function leaderboard_id(game)
    return "ikemen_rating." .. tostring(game or "")
end

local function create_leaderboard(id)
    nk.leaderboard_create(id, true, "desc", "set", nil, { kind = "ikemen_rating" }, true)
end

-- The leaderboard metadata of a rating record (version 2): what the
-- RANKINGS rows need to work out levels and titles without another read.
local function entry_metadata(record)
    local m = {
        v = 2,
        rating = record.rating,
        wins = record.wins,
        losses = record.losses,
        games = record.games,
    }
    for _, k in ipairs({ "peak", "streak", "best_streak", "upset_wins", "best_upset", "opponents", "last_set", "rd", "vol", "points" }) do
        if tonumber(record[k]) ~= nil then
            m[k] = tonumber(record[k])
        end
    end
    if type(record.earned) == "table" and #record.earned > 0 then
        m.earned = record.earned
    end
    if type(record.tier) == "string" then
        m.tier, m.tier_cfg = record.tier, record.tier_cfg
    end
    return m
end

-- The leaderboard score of a rating record at now: its score (the rating,
-- or the conservative rating; cfg: the game's settings) times 1000,
-- rounded, at least 0; 0 for a player who is placing (listed when
-- placement is not hidden), so that they come after every placed player
-- and take no rank from them.
local function entry_score(record, cfg, now)
    if cfg ~= nil then
        return ranking.entry_score(cfg, record, now)
    end
    return math.max(0, math.floor(record.rating * 1000 + 0.5))
end

-- Writes a player's entry on the game's leaderboard from their rating
-- record. Raises an error when it cannot.
local function write_entry(user_id, username, game, record, cfg)
    local id = leaderboard_id(game)
    local function write()
        nk.leaderboard_record_write(id, user_id, username or "", entry_score(record, cfg),
            math.max(0, math.floor(record.wins)), entry_metadata(record))
    end
    -- No table of the leaderboards made: Nakama shares the modules' tables
    -- between the Lua runtimes it runs at the same time (writing one from
    -- two at once is a fatal error). A write to a leaderboard that does not
    -- exist (yet, or any more) fails; it is made, and written again.
    if not pcall(write) then
        create_leaderboard(id)
        write()
    end
end

local function count(list)
    return type(list) == "table" and #list or 0
end

-- Writes the entry of a player who has played a ranked set from their
-- rating record when the entry is missing, or older than the record (it
-- counts fewer sets or kept titles, has the first version's metadata, or
-- another score for as many sets, as when placement settings changed):
-- a rating from before the leaderboards, a write that failed, or a
-- settlement that committed before another one of the player's. A player
-- who is placing, when placing players are hidden (cfg, the game's
-- settings), gets no entry. A player outside the leaderboard's time limits
-- (leaderboard.active_days, leaderboard.max_rd) gets none either, and loses
-- the one they have. Returns true when it wrote the entry, and the entry
-- it read (nil when it read none).
local function sync_entry(user_id, username, game, record, cfg)
    if record.games <= 0 then
        return false
    end
    local id = leaderboard_id(game)
    if ranking.unlisted(cfg, user_id) then
        -- An unlisted account (IKEMEN_RANKING_UNLISTED) has no entry, and
        -- loses one it had before it was listed there.
        -- Never failing the settlement or the read that called it.
        pcall(function()
            if #nk.leaderboards_get_id({ id }) > 0 then
                local _, owners = nk.leaderboard_records_list(id, { user_id }, 0, nil, 0)
                if owners and owners[1] then
                    nk.leaderboard_record_delete(id, user_id)
                    nk.logger_info(string.format("ikemen ranked: leaderboard entry of %s for %s removed (unlisted account)", user_id, game))
                end
            end
        end)
        return false
    end
    if cfg ~= nil and not ranking.listed(cfg, record) then
        if not ranking.active(cfg, record) and #nk.leaderboards_get_id({ id }) > 0 then
            local _, owners = nk.leaderboard_records_list(id, { user_id }, 0, nil, 0)
            if owners and owners[1] then
                nk.leaderboard_record_delete(id, user_id)
                nk.logger_info(string.format("ikemen ranked: leaderboard entry of %s for %s removed (outside the leaderboard's time limits)", user_id, game))
            end
        end
        return false
    end
    local existing = nil
    if #nk.leaderboards_get_id({ id }) > 0 then
        local _, owners = nk.leaderboard_records_list(id, { user_id }, 0, nil, 0)
        existing = owners and owners[1]
    end
    local metadata = existing and type(existing.metadata) == "table" and existing.metadata or {}
    local games = tonumber(metadata.games) or 0
    if existing == nil or games < record.games or
        (games == record.games and ((tonumber(metadata.v) or 1) < 2 or count(metadata.earned) < count(record.earned)
            or tonumber(existing.score) ~= entry_score(record, cfg))) then
        write_entry(user_id, username, game, record, cfg)
        return true, existing
    end
    return false, existing or false
end

-- A player's entry on the game's leaderboard, with its rank (Nakama ranks
-- every entry with a number of its own: by score, then subscore, then its
-- own order), or nil when they have none.
local function owner_entry(user_id, game)
    local id = leaderboard_id(game)
    if user_id == nil or user_id == "" or #nk.leaderboards_get_id({ id }) == 0 then
        return nil
    end
    local _, owners = nk.leaderboard_records_list(id, { user_id }, 0, nil, 0)
    local entry = owners and owners[1]
    if type(entry) ~= "table" then
        return nil
    end
    return entry
end

-- The sweep: in a game whose scores or listing change with time alone
-- (ranking.time_dependent: the conservative score, leaderboard.active_days,
-- leaderboard.max_rd), the leaderboard's entries are checked again now and
-- then, when ikemen_leaderboard or ikemen_get_rating is called: at most
-- SWEEP_BATCH entries a call, from where the last call stopped, and a new
-- round once leaderboard.sweep_minutes have passed since the last one
-- ended. An entry outside the time limits is removed, and one whose score
-- changed is written again. The game's ikemen_ranking_state object keeps
-- where the round is (sweep_cursor, "" between rounds) and when the last
-- one ended (sweep_at); a call claims its batch by writing it over the
-- version it read, so two calls never sweep the same batch. A player who
-- comes back is listed again by their next set (or ikemen_get_rating).
local STATE = "ikemen_ranking_state"
local SWEEP_BATCH = 200

-- A player's rating record as far as their leaderboard entry tells it.
local function entry_record(entry)
    local metadata = type(entry.metadata) == "table" and entry.metadata or {}
    local record = snapshot(metadata)
    record.rating = tonumber(metadata.rating) or (tonumber(entry.score) or 0) / 1000
    record.wins = tonumber(entry.subscore) or tonumber(metadata.wins) or 0
    record.losses = tonumber(metadata.losses) or 0
    record.games = tonumber(metadata.games) or (record.wins + record.losses)
    return record
end

-- One batch of the game's sweep, when one is due. Returns the number of
-- entries it removed and rewrote (nil when none was due or another call
-- claimed it).
local function sweep(game, cfg, now)
    if not ranking.time_dependent(cfg) then
        return nil
    end
    local id = leaderboard_id(game)
    if #nk.leaderboards_get_id({ id }) == 0 then
        return nil
    end
    local found = nk.storage_read({ { collection = STATE, key = game } })
    local state, version = {}, "*"
    if #found > 0 then
        version = found[1].version
        if type(found[1].value) == "table" then
            state = snapshot(found[1].value)
        end
    end
    local cursor = type(state.sweep_cursor) == "string" and state.sweep_cursor or ""
    if cursor == "" and now - (tonumber(state.sweep_at) or 0) < cfg.leaderboard.sweep_minutes * 60 then
        return nil
    end
    local records, _, next_cursor = nk.leaderboard_records_list(id, nil, SWEEP_BATCH, cursor, 0)
    state.sweep_cursor = next_cursor or ""
    if state.sweep_cursor == "" then
        state.sweep_at = now
    end
    if not pcall(nk.storage_write, { { collection = STATE, key = game, value = state, version = version, permission_read = 0, permission_write = 0 } }) then
        return nil
    end
    local removed, rewritten = 0, 0
    for _, entry in ipairs(records or {}) do
        local record = entry_record(entry)
        if ranking.unlisted(cfg, entry.owner_id) or not ranking.active(cfg, record, now) then
            if pcall(nk.leaderboard_record_delete, id, entry.owner_id) then
                removed = removed + 1
            end
        else
            local score = entry_score(record, cfg, now)
            if score ~= tonumber(entry.score) and pcall(nk.leaderboard_record_write, id, entry.owner_id, entry.username or "", score,
                tonumber(entry.subscore) or 0, type(entry.metadata) == "table" and entry.metadata or nil) then
                rewritten = rewritten + 1
            end
        end
    end
    if removed > 0 or rewritten > 0 then
        nk.logger_info(string.format("ikemen ranked: leaderboard of %s swept: %d entries removed, %d rescored", game, removed, rewritten))
    end
    return removed, rewritten
end

-- Removes the entries of the server's unlisted accounts
-- (IKEMEN_RANKING_UNLISTED) from the leaderboard id at once, so RANKINGS
-- never lists or counts them (the sweep would too, but only every
-- leaderboard.sweep_minutes).
local function purge_unlisted(id, cfg)
    if type(cfg.unlisted) ~= "table" or next(cfg.unlisted) == nil then
        return
    end
    -- Only ids shaped like user ids (UUIDs): Nakama refuses the whole list
    -- for one that is not, and a typo must not stop the others going.
    local ids = {}
    for uid in pairs(cfg.unlisted) do
        if string.match(uid, "^" .. string.rep("%x", 8) .. "%-" .. string.rep("%x", 4) .. "%-" .. string.rep("%x", 4) .. "%-" .. string.rep("%x", 4) .. "%-" .. string.rep("%x", 12) .. "$") then
            ids[#ids + 1] = uid
        end
    end
    if #ids == 0 then
        return
    end
    table.sort(ids)
    local ok, _, owners = pcall(nk.leaderboard_records_list, id, ids, 0, nil, 0)
    if not ok then
        return
    end
    for _, r in ipairs(owners or {}) do
        if type(r) == "table" and r.owner_id ~= nil and pcall(nk.leaderboard_record_delete, id, r.owner_id) then
            nk.logger_info(string.format("ikemen ranked: leaderboard entry of %s removed from %s (unlisted account)", r.owner_id, id))
        end
    end
end

-- The sweep, when one is due, never failing its caller.
local function sweep_now(game, cfg, now)
    local ok, err = pcall(sweep, game, cfg, now)
    if not ok then
        nk.logger_warn(string.format("ikemen ranked: cannot sweep the leaderboard of %s: %s", game, tostring(err)))
    end
end

-- Where a player stands now: {rank, view, held, title}. From their rating
-- record (read when not given) and, when a title or tier of the game needs
-- it (or want_rank), their leaderboard rank. view is their tier
-- (ranking.tier_view; nil without tiers), held every title they hold (in
-- list order) and title the one shown: the first held, or with
-- show_tier_as_title the tier when they hold none. entry: the player's
-- leaderboard entry when the caller has read it (false: none).
local function standing(context, game, user_id, record, want_rank, entry)
    local cfg = ranking.resolve(context, game)
    if type(record) ~= "table" then
        record = read_rating(user_id, game, context)
    end
    local rank = nil
    if entry ~= nil then
        -- The entry the caller read (false: none).
        rank = entry and tonumber(entry.rank)
    elseif cfg.uses_rank or want_rank then
        entry = owner_entry(user_id, game)
        rank = entry and tonumber(entry.rank)
    end
    local view = ranking.tier_view(cfg, record, rank)
    local held = {}
    if #cfg.titles > 0 then
        held = ranking.titles_held(cfg, ranking.facts(cfg, record, rank, ranked.now(), view))
    end
    local title = held[1] and held[1].name or nil
    if title == nil and cfg.show_tier_as_title and view ~= nil and not view.placing then
        title = view.name
    end
    return { rank = rank, view = view, held = held, title = title }
end

-- The title a player holds now, and every title they hold (in list order):
-- from their rating record (read when not given) and, when a title of the
-- game needs it, their leaderboard rank. nil when the game has no titles
-- (then nothing is read) or the player holds none. With
-- show_tier_as_title, the title of a player who holds none is their tier.
local function title_now(context, game, user_id, record)
    local cfg = ranking.resolve(context, game)
    if #cfg.titles == 0 and not (cfg.show_tier_as_title and cfg.tiers ~= nil) then
        return nil, nil
    end
    local st = standing(context, game, user_id, record)
    return st.title, st.held
end

-- ---------------------------------------------------------------------------
-- Pairs: one system-owned object per pair of players of a game, which
-- counts their ranked sets against each other.

local PAIRS = "ikemen_rating_pairs"

local function pair_key(game, a, b)
    -- (No swap by multiple assignment: gopher-lua, which Nakama's Lua is a
    -- fork of, can assign the first before reading the second.)
    local lo, hi = a, b
    if b < a then
        lo = b
        hi = a
    end
    return nk.sha256_hash(tostring(game) .. "|" .. lo .. "|" .. hi), lo, hi
end

-- The pair object of two players and its version ("*" when absent: they
-- have not met in a settled set).
local function read_pair(game, a, b)
    local key, lo, hi = pair_key(game, a, b)
    local found = nk.storage_read({ { collection = PAIRS, key = key } })
    if #found > 0 and type(found[1].value) == "table" then
        return found[1].value, found[1].version, key
    end
    return { game = game, players = { lo, hi }, sets = 0 }, "*", key
end

-- The pair after one more set at now. A window of window_hours (24 when
-- nil) starts at the pair's first set after the previous window ended;
-- window_sets counts the sets within it, this one included.
local function next_pair(pair, now, window_hours)
    local out = {}
    for k, v in pairs(pair) do
        out[k] = v
    end
    out.sets = (tonumber(out.sets) or 0) + 1
    local start = tonumber(out.window_start)
    if start == nil or now - start >= (tonumber(window_hours) or ranking.PAIR_WINDOW_HOURS) * 3600 then
        out.window_start = now
        out.window_sets = 1
    else
        out.window_sets = (tonumber(out.window_sets) or 0) + 1
    end
    out.last_at = now
    return out
end

-- ---------------------------------------------------------------------------
-- Notifications

local function notify(user_id, subject, content, code)
    local ok, err = pcall(nk.notification_send, user_id, subject, content, code, nil, true)
    if not ok then
        nk.logger_error(string.format("ikemen ranked: cannot send %s to %s: %s", subject, tostring(user_id), tostring(err)))
    end
end

-- Tells both players of a set that it is disputed (once: the caller has just
-- written the set's change to disputed).
local function notify_disputed(context, value)
    for _, p in ipairs(value.players or {}) do
        if type(p) == "table" and type(p.user_id) == "string" and p.user_id ~= "" then
            notify(p.user_id, DISPUTED, {
                match_id = value.match_id,
                session = value.session or value.match_id,
                set = tonumber(value.set) or 1,
                game = value.game or "",
                reason = value.reason or "",
            }, DISPUTED_CODE)
        end
    end
end

-- The fields of a settled set's answer that after_settlement adds to the
-- notification beyond the result kept with the set; the claim's answer
-- copies them into its result.
local EXTRA_FIELDS = {
    "title_before", "title", "tier", "tier_key", "tier_index", "division", "tier_progress", "tier_at_risk",
    "next_tier", "next_tier_level_text", "next_tier_value", "tier_before", "promoted", "demoted", "placed",
    "tier_announce", "placement", "streak", "new_best_streak", "new_peak", "rd",
}

-- A rating deviation as the answers give it: rounded to 0.01.
local function rd_text(rd)
    return math.floor(rd * 100 + 0.5) / 100
end

-- After a set has settled: both players' leaderboard entries, then their
-- notifications. results: {user_id, username, before, after, won, earned}
-- of each player (before and after: their rating records); weight: the
-- set's repeat weight; now: when it settled. Each entry is
-- written from the player's rating as stored now, and not when it already
-- counts as many sets: another settlement of the player's that committed
-- meanwhile may have written a newer one. Returns each player's
-- notification content, by user id.
local function after_settlement(context, value, results, weight, now)
    local game = value.game or ""
    local cfg = ranking.resolve(context, game)
    -- Where both players stood (titles, tiers) before either entry is
    -- written: each write can move the other player's rank too.
    local stands = #cfg.titles > 0 or cfg.tiers ~= nil
    local st = {}
    for _, r in ipairs(results) do
        st[r.user_id] = {}
        if stands then
            local ok, b = pcall(standing, context, game, r.user_id, r.before)
            st[r.user_id].before = ok and b or nil
        end
    end
    for _, r in ipairs(results) do
        local ok, err = pcall(function()
            sync_entry(r.user_id, r.username, game, (read_rating(r.user_id, game, context)), cfg)
        end)
        if not ok then
            nk.logger_error(string.format("ikemen ranked: set %s settled, but the leaderboard entry of %s was not written: %s",
                value.match_id, r.user_id, tostring(err)))
        end
    end
    if stands then
        for _, r in ipairs(results) do
            local ok, a = pcall(standing, context, game, r.user_id, r.after)
            if ok then
                st[r.user_id].after = a
            else
                nk.logger_warn(string.format("ikemen ranked: cannot work out where %s stands in %s: %s", r.user_id, game, tostring(a)))
            end
        end
    end
    local label = cfg.levels.label
    local contents = {}
    weight = tonumber(weight) or 1
    for _, r in ipairs(results) do
        local before = ranking.level_of(cfg, ranking.score(cfg, r.before, now))
        local after = ranking.level_of(cfg, ranking.score(cfg, r.after, now))
        local b, a = st[r.user_id].before, st[r.user_id].after
        local content = {
            match_id = value.match_id,
            session = value.session or value.match_id,
            set = tonumber(value.set) or 1,
            game = game,
            won = r.won,
            settled_by = value.settled_by,
            label = label,
            rating_before = r.before.rating,
            rating = r.after.rating,
            level_before = before,
            level_before_text = levels.format(before),
            level = after,
            level_text = levels.format(after),
            change = after - before,
            change_text = levels.change_text(after - before),
            wins = r.after.wins,
            losses = r.after.losses,
            title_before = b and b.title,
            title = a and a.title,
        }
        if r.earned ~= nil and #r.earned > 0 then
            content.titles_earned = r.earned
        end
        if a ~= nil and a.view ~= nil then
            ranking.tier_fields(cfg, a.view, content)
            if b ~= nil and b.view ~= nil and not a.view.placing then
                if b.view.placing then
                    content.placed = true
                else
                    content.tier_before = b.view.name
                    if a.view.ordinal > b.view.ordinal then
                        content.promoted = true
                    elseif a.view.ordinal < b.view.ordinal then
                        content.demoted = true
                    end
                end
                content.tier_announce = ranking.tier_announce(cfg, b.view, a.view)
            end
        elseif ranking.placing(cfg, r.after) then
            content.placement = ranking.placement_of(cfg, r.after)
        end
        -- Streaks of two wins or more, and a new best one; a win that took
        -- the player's score above their peak (after their first set). A
        -- set against a repeat opponent that counted less (weight, below
        -- 1) changes neither, and says so instead.
        local streak = tonumber(r.after.streak) or 0
        if weight < 1 then
            content.weight = weight
        elseif streak >= 2 then
            content.streak = streak
            if streak > (tonumber(r.before.best_streak) or 0) then
                content.new_best_streak = true
            end
        end
        if weight >= 1 and r.won and (tonumber(r.before.games) or 0) >= 1 and ranking.score(cfg, r.after, now) > (tonumber(r.before.peak) or math.huge) then
            content.new_peak = true
        end
        if cfg.rating.system == "glicko2" and tonumber(r.after.rd) ~= nil then
            content.rd = rd_text(r.after.rd)
        end
        if cfg.points ~= nil then
            content.points_before = ranking.points_of(cfg, r.before)
            content.points = ranking.points_of(cfg, r.after)
        end
        contents[r.user_id] = content
        notify(r.user_id, SETTLED, content, SETTLED_CODE)
    end
    return contents
end

-- The name of a step of the game's tiers (nil: none).
local function step_name(cfg, s)
    local td = cfg.tier_data
    return td ~= nil and s ~= nil and td.steps[s] and td.steps[s].name or nil
end

-- What a settled set changed for a player, as the set's record keeps it.
-- earned: the names of the kept titles the set earned them (when any);
-- tier: what it changed in their tier (ranking.update_tier; apex tiers,
-- which depend on the rank, are not kept).
local function kept_result(context, game, before, after, won, earned, tier, weight, now)
    local cfg = ranking.resolve(context, game)
    local out = {
        won = won,
        label = cfg.levels.label,
        rating_before = before.rating,
        rating = after.rating,
        level_before = ranking.level_of(cfg, ranking.score(cfg, before, now)),
        level = ranking.level_of(cfg, ranking.score(cfg, after, now)),
    }
    if cfg.rating.system ~= "elo" then
        out.system = cfg.rating.system
    end
    if weight ~= nil and weight < 1 then
        out.weight = weight
    end
    if cfg.points ~= nil then
        out.points_before = ranking.points_of(cfg, before)
        out.points = ranking.points_of(cfg, after)
    end
    if earned ~= nil and #earned > 0 then
        out.titles_earned = earned
    end
    if tier ~= nil and tier.step ~= nil then
        out.tier = step_name(cfg, tier.step)
        out.tier_key = cfg.tier_data.steps[tier.step].key
        out.tier_before = step_name(cfg, tier.step_before)
        out.promoted = tier.promoted or nil
        out.demoted = tier.demoted or nil
        out.placed = tier.placed or nil
    end
    return out
end

-- A kept result (results[user_id] of a set's record) with its texts and
-- label: the fields of the ikemen_ranked_settled notification. The label is
-- the one kept with the levels (the game's label now for a result kept
-- without one). nil when r is not a kept result.
local function result_fields(context, game, r)
    if type(r) ~= "table" or tonumber(r.level) == nil or tonumber(r.level_before) == nil then
        return nil
    end
    local before, after = tonumber(r.level_before), tonumber(r.level)
    local out = {
        won = r.won == true,
        label = (type(r.label) == "string" and r.label ~= "") and r.label or label_of(context, game),
        rating_before = tonumber(r.rating_before),
        rating = tonumber(r.rating),
        level_before = before,
        level_before_text = levels.format(before),
        level = after,
        level_text = levels.format(after),
        change = after - before,
        change_text = levels.change_text(after - before),
    }
    if type(r.titles_earned) == "table" and #r.titles_earned > 0 then
        out.titles_earned = r.titles_earned
    end
    if tonumber(r.weight) ~= nil and tonumber(r.weight) < 1 then
        out.weight = tonumber(r.weight)
    end
    if tonumber(r.points) ~= nil and tonumber(r.points_before) ~= nil then
        out.points_before = tonumber(r.points_before)
        out.points = tonumber(r.points)
    end
    for _, k in ipairs({ "tier", "tier_key", "tier_before", "system" }) do
        if type(r[k]) == "string" then
            out[k] = r[k]
        end
    end
    for _, k in ipairs({ "promoted", "demoted", "placed" }) do
        if r[k] == true then
            out[k] = true
        end
    end
    return out
end

local function username_in(value, user_id)
    for _, p in ipairs(value.players or {}) do
        if type(p) == "table" and p.user_id == user_id then
            return p.username or ""
        end
    end
    return ""
end

-- New opponents: with IKEMEN_RANKED_NEW_OPPONENT_SETS = n in runtime.env, a
-- win over a player with fewer than n ranked sets gains the winner only
-- part of what it would: games / n of it (with n = 3: nothing against an
-- opponent's first set, a third against their second, two thirds against
-- their third). A player then cannot climb by beating accounts made for the
-- purpose; the new player's own result counts in full. Off (0) by default:
-- on a new ladder every player is new, and the first sets would give the
-- winners nothing. A server that has been running a while can turn it on.
local NEW_OPPONENT_SETS = 0

-- new_opponent_share: the part of the winner's gain a set counts, by the
-- loser's ranked sets before it.
local function new_opponent_share(context, loser_games)
    local n = limits.env_number(context, "IKEMEN_RANKED_NEW_OPPONENT_SETS", NEW_OPPONENT_SETS, 0)
    local games = tonumber(loser_games) or 0
    if n <= 0 or games >= n then
        return 1
    end
    return math.max(0, games) / n
end

-- Settles a set read at version: winner_id wins it. One storage transaction
-- inserts the system-owned ikemen_settlement/<set id> marker (version "*":
-- only if absent), writes both players' new ratings over the versions read,
-- the players' pair object (ikemen_rating_pairs, over the version read, or
-- only if absent for their first set) and the set's record (status settled,
-- with both players' results) over version. The ratings change by the
-- game's ranking settings (ikemen_ranking.lua), so do the ladder points of
-- a game that has them, and each rating record's stats (streaks, peak,
-- upsets, opponents, kept titles) are updated. Then
-- both players' leaderboard entries are written and their notifications
-- sent. Returns true, the winner's and the loser's new ratings, the
-- players' titles before and after ({[user id] = {before, after}}) and
-- their notification contents ({[user id] = content});
-- "settled" when the set was settled meanwhile; "changed" when its record
-- changed meanwhile (the caller reads it again and decides again).
local function settle_set(context, value, version, winner_id, by)
    local game = value.game or ""
    local loser_id = nil
    for _, p in ipairs(value.players) do
        if p.user_id ~= winner_id then
            loser_id = p.user_id
        end
    end
    if loser_id == nil then
        error({ "the set has no second player", 3 })
    end
    local cfg = ranking.resolve(context, game)
    for _ = 1, 3 do
        local w, w_version = read_rating(winner_id, game, context)
        local l, l_version = read_rating(loser_id, game, context)
        local pair, pair_version, pair_key_ = read_pair(game, winner_id, loser_id)
        local now = ranked.now()
        local w_before, l_before = snapshot(w), snapshot(l)
        -- The pair's sets within the window, this one included, give the
        -- set's repeat weight (1 unless repeat damping is on).
        local new_pair = next_pair(pair, now, cfg["repeat"].window_hours)
        local weight = ranking.repeat_weight(cfg, new_pair.window_sets)
        if cfg.rating.system == "glicko2" then
            local ws, ls = ranking.glicko2_changes(cfg, w, l, now, weight)
            w.rating, w.rd, w.vol = ws.rating, ws.rd, ws.vol
            l.rating, l.rd, l.vol = ls.rating, ls.rd, ls.vol
        else
            local gain, loss = ranking.elo_changes(cfg.rating, w.rating, l.rating, w.games, l.games, weight)
            w.rating = w.rating + gain
            l.rating = ranking.after_loss(cfg.rating, l.rating, loss)
        end
        if cfg.points ~= nil then
            -- From the ratings before the set (the upset bonus), and the
            -- loser's best tier before it (the tier floor).
            w.points, l.points = ranking.points_changes(cfg, w_before, l_before, weight)
        end
        local share = new_opponent_share(context, l_before.games)
        if share < 1 then
            local gained = w.rating - w_before.rating
            if gained > 0 then
                w.rating = w_before.rating + gained * share
            end
            if cfg.points ~= nil then
                local before = ranking.points_of(cfg, w_before)
                local points = tonumber(w.points) or before
                if points > before then
                    w.points = before + math.floor((points - before) * share + 0.5)
                end
            end
            value.new_opponent = l_before.games
        else
            value.new_opponent = nil
        end
        w.games, l.games = w.games + 1, l.games + 1
        w.wins, l.losses = w.wins + 1, l.losses + 1
        ranking.update_stats(cfg, w, l, w_before, l_before, pair_version == "*", now, weight)
        local w_tier = ranking.update_tier(cfg, w, w_before)
        local l_tier = ranking.update_tier(cfg, l, l_before)
        local w_earned = ranking.earn_kept(cfg, w, now)
        local l_earned = ranking.earn_kept(cfg, l, now)

        value.status = "settled"
        value.reason = ""
        value.winner = winner_id
        value.settled_by = by
        value.decided = now
        value.results = {
            [winner_id] = kept_result(context, game, w_before, w, true, w_earned, w_tier, weight, now),
            [loser_id] = kept_result(context, game, l_before, l, false, l_earned, l_tier, weight, now),
        }
        local ok = pcall(nk.storage_write, {
            {
                collection = "ikemen_settlement",
                key = value.match_id,
                value = { players = { value.players[1].user_id, value.players[2].user_id }, game = game, winner = winner_id },
                version = "*",
                permission_read = 0,
                permission_write = 0,
            },
            rating_object(winner_id, game, w, w_version),
            rating_object(loser_id, game, l, l_version),
            {
                collection = PAIRS,
                key = pair_key_,
                value = new_pair,
                version = pair_version,
                permission_read = 0,
                permission_write = 0,
            },
            ranked.set_object(value, version),
        })
        if ok then
            local counted = ""
            if weight < 1 then
                counted = string.format(", counted %s (set %d against each other within %s hours)", tostring(weight),
                    new_pair.window_sets, tostring(cfg["repeat"].window_hours))
            end
            if share < 1 then
                counted = counted .. string.format(", %s of the gain (the loser's set %d)", tostring(share),
                    (tonumber(l_before.games) or 0) + 1)
            end
            nk.logger_info(string.format("ikemen ranked: set %s settled by %s: %s won (%.1f), %s lost (%.1f)%s",
                value.match_id, by, winner_id, w.rating, loser_id, l.rating, counted))
            local contents = after_settlement(context, value, {
                { user_id = winner_id, username = username_in(value, winner_id), before = w_before, after = w, won = true, earned = w_earned },
                { user_id = loser_id, username = username_in(value, loser_id), before = l_before, after = l, won = false, earned = l_earned },
            }, weight, now)
            local titles = {}
            for id, c in pairs(contents) do
                titles[id] = { before = c.title_before, after = c.title }
            end
            return true, w, l, titles, contents
        end
        if is_settled(value.match_id) then
            return "settled"
        end
        local _, now_version = ranked.read_set(value.match_id)
        if now_version ~= version then
            return "changed"
        end
        -- Otherwise a rating or the pair changed underneath us (another
        -- set); retry.
    end
    error({ "IKEMEN result settlement conflicted; retry", 10 })
end

-- Tells the session that both players claimed its set, which is decided (it
-- then stores the players' replays of the set as soon as their streams end).
-- A first claim does not: a player can claim during the set, and then leave
-- it early.
local function signal_session(value)
    if type(value.session) == "string" and value.session ~= "" then
        pcall(nk.match_signal, value.session, nk.json_encode({ kind = "ranked_claim", set = tonumber(value.set) or 1 }))
    end
end

local function submit_result(context, payload)
    local user_id = context.user_id
    if user_id == nil or user_id == "" then
        error({ "a result is claimed by a player: call this RPC with the player's session", 16 })
    end
    local ok, data = pcall(nk.json_decode, payload or "{}")
    if not ok or type(data) ~= "table" then
        error({ "invalid IKEMEN result submission", 3 })
    end
    local match_id = tostring(data.match_id or "")
    if match_id == "" then
        error({ "match_id is required", 3 })
    end
    local set = tonumber(data.set) or 1
    local id = ranked.set_id(match_id, set)
    local hash = tostring(data.replay_hash or "")

    local value = ranked.read_set(id)
    if value == nil then
        error(ranked.no_set_error(match_id, set))
    end
    if ranked.player_index(value, user_id) == nil then
        error({ string.format("you were not a player of ranked set %s", id), 7 })
    end
    local other_id = nil
    for _, p in ipairs(value.players) do
        if p.user_id ~= user_id then
            other_id = p.user_id
        end
    end
    if data.opponent_id ~= nil and tostring(data.opponent_id) ~= other_id then
        error({ "opponent_id is not your opponent in this set", 3 })
    end
    if data.game ~= nil and tostring(data.game) ~= tostring(value.game) then
        error({ string.format("the set is of game %q, not %q", tostring(value.game), tostring(data.game)), 3 })
    end
    local winner = data.winner
    if winner == nil then
        local result = tonumber(data.result)
        if result == 1 then
            winner = user_id
        elseif result == 0 then
            winner = other_id
        end
    end
    winner = tostring(winner or "")
    if winner == "" or ranked.player_index(value, winner) == nil then
        error({ "winner must be the user id of one of the set's two players", 3 })
    end

    for _ = 1, 8 do
        local version
        value, version = ranked.read_set(id)
        if value == nil then
            error(ranked.no_set_error(match_id, set))
        end
        local now = ranked.now()
        local changed = ranked.timed_out(context, value, now)
        local mine = value.claims[user_id]
        if value.status ~= "open" then
            if changed and pcall(nk.storage_write, { ranked.set_object(value, version) }) and value.status == "disputed" then
                notify_disputed(context, value)
            end
            if type(mine) == "table" and mine.winner == winner then
                -- A retry of a claim that counted: the caller's rating now,
                -- and what the set changed for them (a settled set).
                local game = value.game or ""
                local r = read_rating(user_id, game, context)
                local answer = level_fields(context, game, score_of(context, game, r), { accepted = true, settled = value.status == "settled",
                    status = value.status, match_id = id, rating = r.rating })
                if value.status == "settled" and type(value.results) == "table" then
                    answer.result = result_fields(context, game, value.results[user_id])
                end
                local okTitle, title = pcall(title_now, context, game, user_id, r)
                if okTitle then
                    answer.title = title
                end
                if value.status == "disputed" then
                    answer.reason = value.reason
                end
                return nk.json_encode(answer)
            end
            error({ string.format("ranked set %s is %s: it takes no more claims", id, value.status), 9 })
        end
        if type(mine) == "table" and mine.winner ~= winner then
            error({ "your claim for this set is already recorded, with the other winner", 9 })
        end
        local repeated = type(mine) == "table"
        if not repeated then
            value.claims[user_id] = { user_id = user_id, winner = winner, at = now, replay_hash = hash }
        end
        local theirs = value.claims[other_id]
        if type(theirs) ~= "table" then
            if repeated and not changed then
                -- A retry while the other claim has not come: nothing to write.
                return nk.json_encode({ accepted = true, settled = false, status = "open", match_id = id })
            end
            if pcall(nk.storage_write, { ranked.set_object(value, version) }) then
                return nk.json_encode({ accepted = true, settled = false, status = "open", match_id = id })
            end
        elseif theirs.winner ~= winner or (hash ~= "" and tostring(theirs.replay_hash or "") ~= "" and theirs.replay_hash ~= hash) then
            value.status = "disputed"
            value.reason = theirs.winner ~= winner and "claims_disagree" or "replay_hash_disagree"
            value.decided = now
            if pcall(nk.storage_write, { ranked.set_object(value, version) }) then
                signal_session(value)
                nk.logger_info(string.format("ikemen ranked: set %s disputed (%s)", id, value.reason))
                notify_disputed(context, value)
                return nk.json_encode({ accepted = true, settled = false, status = "disputed", reason = value.reason, match_id = id })
            end
        else
            local result, w, l, _, contents = settle_set(context, value, version, winner, "players")
            if result == true then
                signal_session(value)
                local mine_rating, their_rating = w, l
                if winner ~= user_id then
                    mine_rating, their_rating = l, w
                end
                local game = value.game or ""
                local answer = level_fields(context, game, score_of(context, game, mine_rating), { accepted = true, settled = true,
                    status = "settled", match_id = id, rating = mine_rating.rating, opponent_rating = their_rating.rating })
                answer.opponent_level = level_of(context, game, score_of(context, game, their_rating))
                answer.opponent_level_text = levels.format(answer.opponent_level)
                answer.result = result_fields(context, game, value.results[user_id])
                local mine = contents and contents[user_id]
                if mine ~= nil then
                    answer.title = mine.title
                    if answer.result ~= nil then
                        -- Every field, nil ones too: the kept steps' flags
                        -- give way to the notification's (apex tiers).
                        for _, k in ipairs(EXTRA_FIELDS) do
                            answer.result[k] = mine[k]
                        end
                    end
                end
                return nk.json_encode(answer)
            end
            -- "settled" or "changed": read the set again.
        end
    end
    error({ "the ranked set kept changing while the claim was recorded; retry", 10 })
end

local function decode(payload)
    if payload == nil or payload == "" then
        return {}
    end
    local ok, data = pcall(nk.json_decode, payload)
    if not ok or type(data) ~= "table" then
        error({ "the payload must be a JSON object", 3 })
    end
    return data
end

-- A JSON answer whose empty lists (Nakama encodes an empty table as {})
-- are lists.
local function encode(out, lists)
    local text = nk.json_encode(out)
    for _, name in ipairs(lists) do
        text = string.gsub(text, '"' .. name .. '":{}', '"' .. name .. '":[]')
    end
    return text
end

-- A player's accomplishment stats, as ikemen_get_rating gives them.
local function public_stats(cfg, record, now)
    local r = ranking.fill_stats(cfg, snapshot(record), now)
    local peak = ranking.level_of(cfg, r.peak)
    return {
        streak = r.streak,
        best_streak = r.best_streak,
        peak_level = peak,
        peak_level_text = levels.format(peak),
        upset_wins = r.upset_wins,
        best_upset = math.floor(r.best_upset + 0.5),
        opponents = r.opponents,
        last_set = tonumber(record.last_set),
    }
end

local function get_rating(context, payload)
    local data = decode(payload)
    local game = tostring(data.game or "")
    if game == "" then
        error({ "game is required", 3 })
    end
    local cfg = ranking.resolve(context, game)
    local now = ranked.now()
    sweep_now(game, cfg, now)
    local record, version = read_rating(context.user_id, game, context)
    local title, held, view, rank = nil, nil, nil, nil
    if context.user_id ~= nil and context.user_id ~= "" then
        -- Kept titles the player meets now (titles configured after they
        -- met them): stored, when the record can still be written as read.
        if version ~= "*" and #ranking.earn_kept(cfg, record, ranked.now()) > 0 then
            if not pcall(nk.storage_write, { rating_object(context.user_id, game, record, version) }) then
                record = read_rating(context.user_id, game, context)
            end
        end
        local ok, written, entry = pcall(sync_entry, context.user_id, context.username, game, record, cfg)
        if not ok or (written and not (type(entry) == "table" and tonumber(entry.score) == entry_score(record, cfg)
            and tonumber(entry.subscore) == math.max(0, math.floor(record.wins)))) then
            -- The rank is read again: the entry's place may have changed.
            entry = nil
        end
        if not ok then
            nk.logger_warn(string.format("ikemen ranked: cannot check the leaderboard entry of %s for %s: %s",
                context.user_id, game, tostring(written)))
        elseif written then
            nk.logger_info(string.format("ikemen ranked: leaderboard entry of %s for %s written (%d sets)", context.user_id, game, record.games))
        end
        local okStanding, st = pcall(standing, context, game, context.user_id, record, true, entry)
        if okStanding then
            title, held, view, rank = st.title, st.held, st.view, st.rank
        else
            nk.logger_warn(string.format("ikemen ranked: cannot work out where %s stands in %s: %s", context.user_id, game, tostring(st)))
        end
    end
    local out = level_fields(context, game, ranking.score(cfg, record, now), {
        rating = record.rating,
        games = record.games,
        wins = record.wins,
        losses = record.losses,
    })
    out.title = title
    out.system = cfg.rating.system
    out.rank_by = cfg.rank_by
    if cfg.rating.system == "glicko2" then
        out.rd = rd_text(ranking.rd_now(cfg, record, now))
    end
    if cfg.rank_by ~= "rating" then
        out.score = ranking.round6(ranking.score(cfg, record, now))
    end
    if cfg.points ~= nil then
        out.points = ranking.points_of(cfg, record)
    end
    out.stats = public_stats(cfg, record, now)
    if #cfg.titles > 0 then
        out.titles_held = {}
        for _, t in ipairs(held or {}) do
            out.titles_held[#out.titles_held + 1] = t.name
        end
    end
    if view ~= nil then
        ranking.tier_fields(cfg, view, out)
    elseif ranking.placing(cfg, record) then
        out.placement = ranking.placement_of(cfg, record)
    end
    if rank ~= nil and not ranking.placing(cfg, record) then
        out.rank = rank
    end
    return encode(out, { "titles_held" })
end

-- The characters of text, without control characters and surrounding
-- spaces, at most limit of them (as the lobby cuts names).
local function clean_text(value, limit)
    local text = tostring(value or "")
    local out = {}
    local count = 0
    local i = 1
    while i <= #text and count < limit do
        local c = string.byte(text, i)
        local size = 1
        if c >= 0xF0 then
            size = 4
        elseif c >= 0xE0 then
            size = 3
        elseif c >= 0xC0 then
            size = 2
        end
        if c >= 0x20 and c ~= 0x7F and (c < 0x80 or c >= 0xC0) then
            out[#out + 1] = string.sub(text, i, i + size - 1)
            count = count + 1
        end
        i = i + size
    end
    return (table.concat(out):gsub("^%s+", ""):gsub("%s+$", ""))
end

-- A player's online name: the account's display name, or its username until
-- the player chooses a name, cut to 16 characters.
local function online_name(user)
    local name = clean_text(user and user.display_name, 16)
    if name == "" then
        name = clean_text(user and user.username, 16)
    end
    return name
end

-- A leaderboard row: {rank, user_id, name, level, level_text, wins,
-- losses, title}, with the tier (tier, tier_key, tier_index, division) in a
-- game with tiers; full: the whole tier block (the caller's own row).
local function public_record(context, game, record, names, cfg, full, now)
    -- The numbers of the entry's metadata (version 2 has the stats, the
    -- tier and the Glicko-2 RD).
    local facts_record = entry_record(record)
    local out = {
        rank = tonumber(record.rank) or 0,
        user_id = record.owner_id,
        name = names[record.owner_id] or clean_text(record.username, 16),
        wins = facts_record.wins,
        losses = facts_record.losses,
    }
    local level = ranking.level_of(cfg, ranking.score(cfg, facts_record, now))
    out.level = level
    out.level_text = levels.format(level)
    if #cfg.titles > 0 or cfg.tiers ~= nil or cfg.placement.sets > 0 then
        local view = ranking.tier_view(cfg, facts_record, out.rank)
        if #cfg.titles > 0 then
            local held = ranking.titles_held(cfg, ranking.facts(cfg, facts_record, out.rank, now, view))
            out.title = held[1] and held[1].name or nil
        end
        if out.title == nil and cfg.show_tier_as_title and view ~= nil and not view.placing then
            out.title = view.name
        end
        if view ~= nil and not view.placing then
            if full then
                ranking.tier_fields(cfg, view, out)
            else
                out.tier, out.tier_key, out.tier_index, out.division = view.name, view.key, view.tier_index, view.division
            end
        elseif ranking.placing(cfg, facts_record) then
            out.placement = ranking.placement_of(cfg, facts_record)
        end
    end
    return out
end

local function leaderboard(context, payload)
    local data = decode(payload)
    local game = tostring(data.game or "")
    if game == "" then
        error({ "game is required", 3 })
    end
    if #game > ranking.GAME_ID_MAX then
        error({ string.format("a game id has at most %d bytes", ranking.GAME_ID_MAX), 3 })
    end
    local limit = data.limit == nil and 20 or tonumber(data.limit)
    if limit == nil or limit ~= math.floor(limit) or limit < 1 or limit > 100 then
        error({ "limit must be 1 to 100", 3 })
    end
    local cursor = data.cursor ~= nil and tostring(data.cursor) or ""
    local cfg = ranking.resolve(context, game)
    local now = ranked.now()
    local out = { label = cfg.levels.label, records = {}, cursor = "" }
    if cfg.tiers ~= nil then
        out.tiers = true
    end
    if cfg.rating.system ~= "elo" or cfg.rank_by ~= "rating" then
        out.system, out.rank_by = cfg.rating.system, cfg.rank_by
    end
    if cfg.placement.sets > 0 and context.user_id ~= nil and context.user_id ~= "" then
        -- A caller who is placing: how far they are.
        local ok, record = pcall(read_rating, context.user_id, game, context)
        if ok and ranking.placing(cfg, record) then
            out.placement = ranking.placement_of(cfg, record)
        end
    end
    local id = leaderboard_id(game)
    if #nk.leaderboards_get_id({ id }) == 0 then
        return (string.gsub(nk.json_encode(out), '"records":{}', '"records":[]'))
    end
    if cursor == "" then
        -- The first page: entries that time took off first, and those of
        -- unlisted accounts (the later pages come after it).
        purge_unlisted(id, cfg)
        sweep_now(game, cfg, now)
    end
    -- No owners for a call without a player's session: an empty list would
    -- list no records at all.
    local owners = nil
    if context.user_id ~= nil and context.user_id ~= "" then
        owners = { context.user_id }
    end
    local ok, records, owner_records, next_cursor = pcall(nk.leaderboard_records_list, id, owners, limit, cursor, 0)
    if not ok then
        if cursor ~= "" then
            error({ "cursor is not a cursor this list gave", 3 })
        end
        error(records)
    end
    local ids, seen = {}, {}
    local function want(r)
        if type(r) == "table" and type(r.owner_id) == "string" and not seen[r.owner_id] then
            seen[r.owner_id] = true
            ids[#ids + 1] = r.owner_id
        end
    end
    for _, r in ipairs(records or {}) do
        want(r)
    end
    for _, r in ipairs(owner_records or {}) do
        want(r)
    end
    local names = {}
    if #ids > 0 then
        local okUsers, users = pcall(nk.users_get_id, ids)
        if okUsers and type(users) == "table" then
            for _, u in ipairs(users) do
                names[u.user_id] = online_name(u)
            end
        end
    end
    for _, r in ipairs(records or {}) do
        out.records[#out.records + 1] = public_record(context, game, r, names, cfg, false, now)
    end
    out.cursor = next_cursor or ""
    if type(owner_records) == "table" and type(owner_records[1]) == "table" then
        out.mine = public_record(context, game, owner_records[1], names, cfg, true, now)
    end
    return (string.gsub(nk.json_encode(out), '"records":{}', '"records":[]'))
end

-- ikemen_ranking_info: {game} -> how ranking works in the game, for its
-- players (ranking.info): the system, the label, placement, the levels'
-- range, the tiers with their divisions and thresholds, the titles with
-- their conditions in words (hidden titles only for a caller who holds
-- them) and the matching window. A player's session or the http_key.
local function ranking_info(context, payload)
    local data = decode(payload)
    local game = tostring(data.game or "")
    if game == "" then
        error({ "game is required", 3 })
    end
    if #game > ranking.GAME_ID_MAX then
        error({ string.format("a game id has at most %d bytes", ranking.GAME_ID_MAX), 3 })
    end
    local cfg = ranking.resolve(context, game)
    local holds = {}
    if context.user_id ~= nil and context.user_id ~= "" then
        local hidden = false
        for _, t in ipairs(cfg.titles) do
            if t.hidden then
                hidden = true
            end
        end
        if hidden then
            local ok, st = pcall(standing, context, game, context.user_id)
            if ok then
                for _, t in ipairs(st.held) do
                    holds[t.key] = true
                end
            end
        end
    end
    return encode(ranking.info(cfg, holds), { "tiers", "titles", "divisions" })
end

-- ikemen_ranking_preview: {game, ranking} -> what the game's leaderboard
-- would show under other ranking settings, for the server's runner before
-- they restart with them. The http_key only (a player's session gets 7
-- PERMISSION_DENIED); it writes nothing. ranking is the proposed
-- IKEMEN_RANKING value, as text or as an object; an object without default
-- or games is one entry, the default, as in a -server profile; "" is no
-- IKEMEN_RANKING. The server's other runtime.env values (IKEMEN_LEVELS)
-- stay as they are. The answer: {game, problems, summary, summary_before,
-- warnings, before, after, tiers_before, tiers_after, placing_before,
-- placing_after, listed_before, listed_after, scanned, more}: problems and
-- summary are what the server would log with the proposed value
-- (summary_before: with its own), warnings what changes the meaning of the
-- stored numbers (stored ratings are never converted: such a change goes
-- with a reset of the game's ranked data), before and after the top
-- PREVIEW_TOP players now and with the proposed value ({rank, user_id,
-- name, score, level_text, tier, tier_key, title, wins, losses, games}),
-- tiers_* the players in each tier (by key), placing_* those placing,
-- listed_* those on the leaderboard, scanned the game's rating records
-- read (at most PREVIEW_MAX; more: there were more).
local PREVIEW_MAX = 2000
local PREVIEW_PAGE = 100
local PREVIEW_PAGES = 100
local PREVIEW_TOP = 20

local function ranking_preview(context, payload)
    if context.user_id ~= nil and context.user_id ~= "" then
        error({ "ikemen_ranking_preview needs the server's http_key", 7 })
    end
    local data = decode(payload)
    local game = tostring(data.game or "")
    if game == "" then
        error({ "game is required", 3 })
    end
    if #game > ranking.GAME_ID_MAX then
        error({ string.format("a game id has at most %d bytes", ranking.GAME_ID_MAX), 3 })
    end
    local proposed = data.ranking
    if type(proposed) == "table" then
        proposed = nk.json_encode(proposed)
    elseif type(proposed) ~= "string" then
        error({ 'ranking is required: the proposed IKEMEN_RANKING value ("" for none)', 3 })
    end
    proposed = ranking.whole_value(proposed)
    local env = {}
    for k, v in pairs((context and context.env) or {}) do
        env[k] = v
    end
    env.IKEMEN_RANKING = proposed ~= "" and proposed or nil
    local before = ranking.resolve(context, game)
    local after = ranking.resolve({ env = env }, game)
    local problems, summary = ranking.check(env, true)
    local _, summary_before = ranking.check((context and context.env) or {}, true)
    local now = ranked.now()

    -- The game's rating records, from storage (every player's, those with
    -- no leaderboard entry too).
    local records, cursor, pages, more = {}, "", 0, false
    repeat
        local objects, next_cursor = nk.storage_list(nil, "ikemen_rating", PREVIEW_PAGE, cursor)
        pages = pages + 1
        for _, o in ipairs(objects or {}) do
            if o.key == rating_key(game) and type(o.value) == "table" and type(o.user_id) == "string" then
                if #records >= PREVIEW_MAX then
                    more = true
                    break
                end
                local record = snapshot(o.value)
                record.rating = tonumber(record.rating) or before.rating.initial_rating
                record.wins = tonumber(record.wins) or 0
                record.losses = tonumber(record.losses) or 0
                record.games = tonumber(record.games) or 0
                records[#records + 1] = { user_id = o.user_id, record = record }
            end
        end
        cursor = next_cursor or ""
    until cursor == "" or more or pages >= PREVIEW_PAGES
    if cursor ~= "" then
        more = true
    end

    local rows_before, counts_before = ranking.preview_board(before, records, now, PREVIEW_TOP)
    local rows_after, counts_after = ranking.preview_board(after, records, now, PREVIEW_TOP)
    local ids, seen = {}, {}
    for _, list in ipairs({ rows_before, rows_after }) do
        for _, r in ipairs(list) do
            if not seen[r.user_id] then
                seen[r.user_id] = true
                ids[#ids + 1] = r.user_id
            end
        end
    end
    local names = {}
    if #ids > 0 then
        local ok, users = pcall(nk.users_get_id, ids)
        if ok and type(users) == "table" then
            for _, u in ipairs(users) do
                names[u.user_id] = online_name(u)
            end
        end
    end
    for _, list in ipairs({ rows_before, rows_after }) do
        for _, r in ipairs(list) do
            r.name = names[r.user_id] or ""
        end
    end
    local warnings = {}
    if #records > 0 then
        for _, change in ipairs(ranking.base_changes(before, after)) do
            warnings[#warnings + 1] = string.format("%s: stored ratings keep their numbers, so reset the game's ranked data " ..
                "together with this change (hosting.md, Set up your ranking)", change)
        end
    end
    nk.logger_info(string.format("ikemen ranking: preview for %s: %d rating records read%s", game, #records, more and " (more not read)" or ""))
    return encode({
        game = game,
        problems = problems,
        summary = summary,
        summary_before = summary_before,
        warnings = warnings,
        before = rows_before,
        after = rows_after,
        tiers_before = counts_before.tiers,
        tiers_after = counts_after.tiers,
        placing_before = counts_before.placing,
        placing_after = counts_after.placing,
        listed_before = counts_before.listed,
        listed_after = counts_after.listed,
        scanned = #records,
        more = more,
    }, { "problems", "summary", "summary_before", "warnings", "before", "after" })
end

-- What the matchmaker writes into a ranked ticket for the screen that
-- shows the opponent once found (never in the query): rank_name (the
-- player's online name), rank_level and rank_label, rank_title (the title
-- held, when any), rank_tier (the tier, or the placement text while
-- placing) and rank_step (the tier's step from 0, the apex tiers above
-- every step, -1 while placing; games with tiers). record: the player's
-- rating record. Returns the string and the numeric properties.
local function ticket_rank(context, user_id, game, record)
    local cfg = ranking.resolve(context, game)
    local strings, numbers = {}, {}
    local level = ranking.level_of(cfg, ranking.score(cfg, record))
    strings.rank_level = levels.format(level)
    strings.rank_label = cfg.levels.label
    local okUsers, users = pcall(nk.users_get_id, { user_id })
    if okUsers and type(users) == "table" and type(users[1]) == "table" then
        strings.rank_name = online_name(users[1])
    end
    if #cfg.titles > 0 or cfg.tiers ~= nil then
        local ok, st = pcall(standing, context, game, user_id, record)
        if ok then
            if st.title ~= nil then
                strings.rank_title = st.title
            end
            local v = st.view
            if v ~= nil and v.placing then
                strings.rank_tier = string.format("%s %d/%d", v.placement.label, v.placement.played, v.placement.needed)
                numbers.rank_step = -1
            elseif v ~= nil then
                strings.rank_tier = v.name
                if v.apex then
                    local above = 0
                    for i, a in ipairs(cfg.tier_data.apex) do
                        if a.tier == v.tier_index then
                            above = i
                        end
                    end
                    numbers.rank_step = #cfg.tier_data.steps - 1 + above
                else
                    numbers.rank_step = v.step - 1
                end
            end
        end
    end
    return strings, numbers
end

-- The ranking settings, made once from the server's runtime.env (the
-- context ikemen_levels.lua's nk.run_once kept) and logged once, in the Lua
-- runtime that ran it. A runtime without that context makes the settings
-- each time it needs them.
if levels.startup_context ~= nil then
    local ok, err = pcall(ranking.prepare, levels.startup_context)
    if not ok then
        nk.logger_error("ikemen ranking: cannot make the settings: " .. tostring(err))
    end
    if not levels.ranking_logged then
        levels.ranking_logged = true
        ok, err = pcall(ranking.log_settings, levels.startup_context)
        if not ok then
            nk.logger_error("ikemen ranking: cannot log the settings: " .. tostring(err))
        end
    end
end

nk.register_rpc(submit_result, "ikemen_submit_result")
nk.register_rpc(get_rating, "ikemen_get_rating")
nk.register_rpc(leaderboard, "ikemen_leaderboard")
nk.register_rpc(ranking_info, "ikemen_ranking_info")
nk.register_rpc(ranking_preview, "ikemen_ranking_preview")

return {
    DEFAULTS = DEFAULTS,
    GAME_CONFIG = GAME_CONFIG,
    config_for = config_for,
    rating_changes = rating_changes,
    read_rating = read_rating,
    level_of = level_of,
    level_fields = level_fields,
    score_of = score_of,
    read_pair = read_pair,
    -- The key of two players' pair object in a game.
    pair_key = function(game, a, b)
        return (pair_key(game, a, b))
    end,
    settle_set = settle_set,
    notify_disputed = notify_disputed,
    result_fields = result_fields,
    title_now = title_now,
    standing = standing,
    ticket_rank = ticket_rank,
    -- Adds the tier block of a rating record (no rank: no apex tiers) to
    -- out, in a game with tiers.
    tier_fields = function(context, game, record, out)
        local cfg = ranking.resolve(context, game)
        return ranking.tier_fields(cfg, ranking.tier_view(cfg, record, nil), out)
    end,
}
