local nk = require("nakama")
local ranked = require("ikemen_ranked")
local levels = require("ikemen_levels")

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
-- Players see a level computed from their rating (ikemen_levels.lua), which
-- the answers below carry next to it: level, level_text and label. On a
-- server whose level settings give the game titles, the answers also carry
-- the title the player holds (title, left out when none): worked out when
-- the answer is made, from the player's rank on the game's leaderboard and
-- their ranked set wins (ikemen_levels.title_of), and never stored.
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
-- as the server's level settings made them then). The moderators' list
-- (ikemen_moderation.lua) shows them.
--
-- ikemen_get_rating: {game} -> {rating, games, wins, losses, level,
-- level_text, label, title}: the caller's rating. It also writes the caller's
-- leaderboard entry when the caller has played a ranked set and the entry
-- is missing or older (a rating from before the leaderboards, or a write
-- that failed).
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
-- them), highest score first, with each player's rating times 1000, rounded,
-- as the score (at least 0; finer than the rating rounded, so that the order
-- follows the levels, which come from the exact rating) and the sets won as
-- the subscore; the record's metadata has the rating itself, wins, losses
-- and games. Levels are computed when the leaderboard is read.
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

-- The Elo settings of each game: the rating a new player starts with, the
-- K-factor, the scale and how much an upset costs the favourite. The
-- matchmaker reads the ratings with these too. A game's entry takes what it
-- leaves out from DEFAULTS. The server's runner can set upset_loss without
-- editing this file: IKEMEN_RATING (below) wins over both tables.
--
-- upset_loss: what the loser of an upset loses (the winner was rated lower
-- than the loser before the set). The winner always gains the Elo amount,
-- K * (1 - expected score), which is large for a big upset (up to K).
--   "elo"      classic, symmetric Elo: the loser loses what the winner
--              gains. The default.
--   "regular"  the upset rule: the loser loses only the regular amount,
--              what a loss between two equally rated players costs (K / 2),
--              when the Elo amount is larger; so beating a much stronger
--              player earns a lot, and the stronger player loses no more
--              than any loss costs. Upsets then add points that no one
--              loses, so ratings slowly rise over time (nakama/README.md,
--              Claims and ratings).
-- Sets the favourite wins (and sets between equal ratings) are plain Elo
-- either way.
local DEFAULTS = {
    initial_rating = 1000,
    k_factor = 32,
    rating_scale = 400,
    upset_loss = "elo",
}

local GAME_CONFIG = {
    -- ["my_game"] = { initial_rating = 1000, k_factor = 32, rating_scale = 400, upset_loss = "regular" },
}

-- Settings: IKEMEN_RATING in Nakama's runtime.env, a JSON object:
--
--   {"default": {"upset_loss": "regular"},
--    "games": {"<game id>": {"upset_loss": "elo"}}}
--
--   default  the setting of every game without an entry of its own.
--   games    entries of their own, by game id (the game a server profile
--            names, as the game sends it in its tickets); what an entry
--            leaves out comes from default.
-- An entry has one field, upset_loss: "elo" or "regular" (above). The other
-- Elo settings stay in the tables above: changing the starting rating or
-- the scale changes what every stored rating means. An unknown field, a
-- value that is not one of these and a value that is not a JSON object are
-- left out; the server logs them, and the settings in effect, when it
-- starts. Without IKEMEN_RATING, the tables above decide.
local SETTINGS_FIELDS = { upset_loss = { elo = true, regular = true } }
local GAME_ID_MAX = 114

-- An entry of IKEMEN_RATING (where names it in messages): the fields with a
-- valid value; what is wrong is added to problems.
local function check_settings_entry(where, entry, problems)
    local out = {}
    if type(entry) ~= "table" then
        problems[#problems + 1] = where .. " must be an object"
        return out
    end
    for k, v in pairs(entry) do
        local values = SETTINGS_FIELDS[k]
        if values == nil then
            problems[#problems + 1] = string.format("%s has an unknown field %s (it has upset_loss)", where, tostring(k))
        elseif type(v) ~= "string" or not values[v] then
            problems[#problems + 1] = string.format("%s.%s: %s is not a value of it (elo or regular)", where, k, tostring(v))
        else
            out[k] = v
        end
    end
    return out
end

-- The settings of an IKEMEN_RATING value: {default = entry, games = {[game
-- id] = entry}}, each entry holding only the fields it sets validly (a
-- game's entry with default's under its own), and the problems found (a
-- list of texts, sorted; empty when the value is valid as it is).
local function parse_settings(text)
    local problems = {}
    local out = { default = {}, games = {} }
    if text == nil or not string.find(text, "%S") then
        return out, problems
    end
    local ok, value = pcall(nk.json_decode, text)
    if not ok or type(value) ~= "table" or value[1] ~= nil then
        problems[#problems + 1] = "it is not a JSON object: the modules' own settings apply"
        return out, problems
    end
    for k in pairs(value) do
        if k ~= "default" and k ~= "games" then
            problems[#problems + 1] = string.format("unknown field %s (it has default and games)", tostring(k))
        end
    end
    if value.default ~= nil then
        out.default = check_settings_entry("default", value.default, problems)
    end
    if value.games ~= nil then
        if type(value.games) ~= "table" then
            problems[#problems + 1] = "games must be an object"
        else
            for id, entry in pairs(value.games) do
                if type(id) ~= "string" or id == "" or #id > GAME_ID_MAX then
                    problems[#problems + 1] = string.format("games: %s is not a game id (1 to %d bytes)", tostring(id), GAME_ID_MAX)
                else
                    local e = check_settings_entry(string.format("games[%q]", id), entry, problems)
                    for k, v in pairs(out.default) do
                        if e[k] == nil then
                            e[k] = v
                        end
                    end
                    out.games[id] = e
                end
            end
        end
    end
    table.sort(problems)
    return out, problems
end

-- The settings parsed last (each Lua runtime of the server keeps its own).
local cached_text, cached = nil, nil

-- The server's settings (IKEMEN_RATING of context.env). Without a context,
-- none: the tables above decide.
local function settings(context)
    local env = (context and context.env) or {}
    local text = env.IKEMEN_RATING or ""
    if text ~= cached_text then
        cached = parse_settings(text)
        cached_text = text
    end
    return cached
end

-- The Elo settings of game: DEFAULTS, under the game's GAME_CONFIG entry,
-- under the server's IKEMEN_RATING (its default, then the game's entry) when
-- context is given. Every rating change is worked out with a context, so
-- with the server's settings; the callers without one only read
-- initial_rating, which IKEMEN_RATING does not set.
local function config_for(game, context)
    local entry = GAME_CONFIG[game]
    local env = nil
    if context ~= nil then
        local s = settings(context)
        env = s.games[tostring(game or "")] or s.default
        if next(env) == nil then
            env = nil
        end
    end
    if entry == nil and env == nil then
        return DEFAULTS
    end
    local cfg = {}
    for k, v in pairs(DEFAULTS) do
        cfg[k] = v
    end
    for k, v in pairs(entry or {}) do
        cfg[k] = v
    end
    for k, v in pairs(env or {}) do
        cfg[k] = v
    end
    return cfg
end

-- What a game's upset_loss is, for the server's log.
local function describe_upsets(upset_loss)
    if upset_loss == "regular" then
        return "upset rule (the favourite loses at most K / 2)"
    end
    return "classic Elo"
end

-- The ratings' settings in effect, for the server's log: every game's that
-- IKEMEN_RATING or GAME_CONFIG names, after the default.
local function describe_settings(s)
    local ids, seen = {}, {}
    for id in pairs(s.games) do
        ids[#ids + 1] = id
        seen[id] = true
    end
    for id in pairs(GAME_CONFIG) do
        if not seen[id] then
            ids[#ids + 1] = id
        end
    end
    table.sort(ids)
    local function upset_of(game)
        local e = (game ~= nil and s.games[game]) or s.default
        if e.upset_loss ~= nil then
            return e.upset_loss
        end
        local g = game ~= nil and GAME_CONFIG[game] or nil
        if g ~= nil and g.upset_loss ~= nil then
            return g.upset_loss
        end
        return DEFAULTS.upset_loss
    end
    local text = "ratings: " .. describe_upsets(upset_of(nil))
    for _, id in ipairs(ids) do
        text = text .. string.format("; game %q: %s", id, describe_upsets(upset_of(id)))
    end
    return text
end

-- When the server starts: the settings in effect, and what was wrong with
-- the value given. Nakama runs only the first function a server's modules
-- give nk.run_once, which is ikemen_levels.lua's; it keeps its context, and
-- this module logs with it when it loads (the end of this file).
local function log_settings(context)
    local text = ((context and context.env) or {}).IKEMEN_RATING
    local s, problems = parse_settings(text)
    for _, p in ipairs(problems) do
        nk.logger_warn("ikemen rating: IKEMEN_RATING: " .. p)
    end
    local source = (text == nil or text == "") and " (IKEMEN_RATING is not set)" or ""
    nk.logger_info("ikemen rating: " .. describe_settings(s) .. source)
end

-- The rating changes of a set: winner (rated w) beat loser (rated l). Returns
-- the winner's gain and the loser's loss (both at least 0), by cfg (above).
local function rating_changes(cfg, w, l)
    local k = cfg.k_factor
    local expected_w = 1 / (1 + math.pow(10, (l - w) / cfg.rating_scale))
    local gain = k * (1 - expected_w)
    local loss = gain
    if w < l and cfg.upset_loss == "regular" then
        -- An upset under the upset rule: the regular amount, K / 2, at most.
        loss = math.min(loss, k / 2)
    end
    return gain, loss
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
-- count ranked sets.
local function read_rating(user_id, game)
    local cfg = config_for(game)
    local records = nk.storage_read({{
        collection = "ikemen_rating",
        key = rating_key(game),
        user_id = user_id,
    }})
    local record = { rating = cfg.initial_rating, wins = 0, losses = 0, games = 0 }
    if #records == 0 then
        return record, "*"
    end
    local value = records[1].value
    if type(value) == "table" then
        record.rating = tonumber(value.rating) or cfg.initial_rating
        record.wins = tonumber(value.wins) or 0
        record.losses = tonumber(value.losses) or 0
        record.games = tonumber(value.games) or 0
    end
    return record, records[1].version
end

-- A game's level of an Elo rating (ikemen_levels.lua): its start is the
-- level of the rating new players start with.
local function level_of(context, game, elo)
    return levels.level_of(levels.entry(context, game), elo - config_for(game).initial_rating + 1000)
end

-- Adds level, level_text and label of the Elo rating elo to out.
local function level_fields(context, game, elo, out)
    return levels.fields(context, game, elo - config_for(game).initial_rating + 1000, out)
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

local function is_settled(id)
    local marker = nk.storage_read({{ collection = "ikemen_settlement", key = id }})
    return #marker > 0
end

-- ---------------------------------------------------------------------------
-- Leaderboards

local function leaderboard_id(game)
    return "ikemen_rating." .. tostring(game or "")
end

-- The leaderboards this Lua runtime knows to exist (creating one that exists
-- changes nothing).
local created = {}

local function ensure_leaderboard(id)
    if created[id] then
        return
    end
    nk.leaderboard_create(id, true, "desc", "set", nil, { kind = "ikemen_rating" }, true)
    created[id] = true
end

-- Writes a player's entry on the game's leaderboard from their rating
-- record. Raises an error when it cannot.
local function write_entry(user_id, username, game, record)
    local id = leaderboard_id(game)
    local function write()
        nk.leaderboard_record_write(id, user_id, username or "", math.max(0, math.floor(record.rating * 1000 + 0.5)),
            math.max(0, math.floor(record.wins)), {
                rating = record.rating,
                wins = record.wins,
                losses = record.losses,
                games = record.games,
            })
    end
    ensure_leaderboard(id)
    if not pcall(write) then
        -- The leaderboard may have been deleted since this runtime made it.
        created[id] = nil
        ensure_leaderboard(id)
        write()
    end
end

-- Writes the entry of a player who has played a ranked set from their
-- rating record when the entry is missing, or older than the record (it
-- counts fewer sets): a rating from before the leaderboards, a write that
-- failed, or a settlement that committed before another one of the
-- player's. Returns true when it wrote the entry.
local function sync_entry(user_id, username, game, record)
    if record.games <= 0 then
        return false
    end
    local id = leaderboard_id(game)
    local existing = nil
    if #nk.leaderboards_get_id({ id }) > 0 then
        local _, owners = nk.leaderboard_records_list(id, { user_id }, 0, nil, 0)
        existing = owners and owners[1]
    end
    local metadata = existing and type(existing.metadata) == "table" and existing.metadata or {}
    if existing == nil or (tonumber(metadata.games) or 0) < record.games then
        write_entry(user_id, username, game, record)
        return true
    end
    return false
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

-- The title a player holds now: from their leaderboard rank and wins (their
-- rating record's, or their entry's when not given). nil when the game has
-- no titles (then nothing is read) or the player holds none.
local function title_now(context, game, user_id, wins)
    if not levels.has_titles(context, game) then
        return nil
    end
    local entry = owner_entry(user_id, game)
    if entry == nil then
        return nil
    end
    if wins == nil then
        local metadata = type(entry.metadata) == "table" and entry.metadata or {}
        wins = tonumber(entry.subscore) or tonumber(metadata.wins) or 0
    end
    return levels.title(context, game, entry.rank, wins)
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

-- After a set has settled: both players' leaderboard entries, then their
-- notifications. results: {user_id, username, before, after, won} of each
-- player. Each entry is written from the player's rating as stored now, and
-- not when it already counts as many sets: another settlement of the
-- player's that committed meanwhile may have written a newer one.
local function after_settlement(context, value, results)
    local game = value.game or ""
    -- The titles both players held before either entry is written: each
    -- write can move the other player's rank too.
    local titled = levels.has_titles(context, game)
    local titles = {}
    for _, r in ipairs(results) do
        titles[r.user_id] = {}
        if titled then
            local ok, title = pcall(title_now, context, game, r.user_id, r.before.wins)
            titles[r.user_id].before = ok and title or nil
        end
    end
    for _, r in ipairs(results) do
        local ok, err = pcall(function()
            sync_entry(r.user_id, r.username, game, (read_rating(r.user_id, game)))
        end)
        if not ok then
            nk.logger_error(string.format("ikemen ranked: set %s settled, but the leaderboard entry of %s was not written: %s",
                value.match_id, r.user_id, tostring(err)))
        end
    end
    if titled then
        for _, r in ipairs(results) do
            local ok, title = pcall(title_now, context, game, r.user_id, r.after.wins)
            if ok then
                titles[r.user_id].after = title
            else
                nk.logger_warn(string.format("ikemen ranked: cannot work out the title of %s for %s: %s", r.user_id, game, tostring(title)))
            end
        end
    end
    local label = levels.label(context, game)
    for _, r in ipairs(results) do
        local before = level_of(context, game, r.before.rating)
        local after = level_of(context, game, r.after.rating)
        notify(r.user_id, SETTLED, {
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
            title_before = titles[r.user_id].before,
            title = titles[r.user_id].after,
        }, SETTLED_CODE)
    end
    return titles
end

-- What a settled set changed for a player, as the set's record keeps it.
local function kept_result(context, game, before, after, won)
    return {
        won = won,
        label = levels.label(context, game),
        rating_before = before.rating,
        rating = after.rating,
        level_before = level_of(context, game, before.rating),
        level = level_of(context, game, after.rating),
    }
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
    return {
        won = r.won == true,
        label = (type(r.label) == "string" and r.label ~= "") and r.label or levels.label(context, game),
        rating_before = tonumber(r.rating_before),
        rating = tonumber(r.rating),
        level_before = before,
        level_before_text = levels.format(before),
        level = after,
        level_text = levels.format(after),
        change = after - before,
        change_text = levels.change_text(after - before),
    }
end

local function username_in(value, user_id)
    for _, p in ipairs(value.players or {}) do
        if type(p) == "table" and p.user_id == user_id then
            return p.username or ""
        end
    end
    return ""
end

-- Settles a set read at version: winner_id wins it. One storage transaction
-- inserts the system-owned ikemen_settlement/<set id> marker (version "*":
-- only if absent), writes both players' new ratings over the versions read,
-- and writes the set's record (status settled, with both players' results)
-- over version. Then both
-- players' leaderboard entries are written and their notifications sent.
-- Returns true, the winner's and the loser's new ratings and the players'
-- titles before and after ({[user id] = {before, after}}); "settled" when
-- the set was settled meanwhile; "changed" when its record changed meanwhile
-- (the caller reads it again and decides again).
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
    local cfg = config_for(game, context)
    for _ = 1, 3 do
        local w, w_version = read_rating(winner_id, game)
        local l, l_version = read_rating(loser_id, game)
        local w_before = { rating = w.rating, wins = w.wins, losses = w.losses, games = w.games }
        local l_before = { rating = l.rating, wins = l.wins, losses = l.losses, games = l.games }
        local gain, loss = rating_changes(cfg, w.rating, l.rating)
        w.rating = w.rating + gain
        l.rating = l.rating - loss
        w.games, l.games = w.games + 1, l.games + 1
        w.wins, l.losses = w.wins + 1, l.losses + 1

        value.status = "settled"
        value.reason = ""
        value.winner = winner_id
        value.settled_by = by
        value.decided = ranked.now()
        value.results = {
            [winner_id] = kept_result(context, game, w_before, w, true),
            [loser_id] = kept_result(context, game, l_before, l, false),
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
            ranked.set_object(value, version),
        })
        if ok then
            nk.logger_info(string.format("ikemen ranked: set %s settled by %s: %s won (%.1f), %s lost (%.1f)",
                value.match_id, by, winner_id, w.rating, loser_id, l.rating))
            local titles = after_settlement(context, value, {
                { user_id = winner_id, username = username_in(value, winner_id), before = w_before, after = w, won = true },
                { user_id = loser_id, username = username_in(value, loser_id), before = l_before, after = l, won = false },
            })
            return true, w, l, titles
        end
        if is_settled(value.match_id) then
            return "settled"
        end
        local _, now_version = ranked.read_set(value.match_id)
        if now_version ~= version then
            return "changed"
        end
        -- Otherwise a rating changed underneath us (another set); retry.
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
                local r = read_rating(user_id, game)
                local answer = level_fields(context, game, r.rating, { accepted = true, settled = value.status == "settled",
                    status = value.status, match_id = id, rating = r.rating })
                if value.status == "settled" and type(value.results) == "table" then
                    answer.result = result_fields(context, game, value.results[user_id])
                end
                local okTitle, title = pcall(title_now, context, game, user_id, r.wins)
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
            local result, w, l, titles = settle_set(context, value, version, winner, "players")
            if result == true then
                signal_session(value)
                local mine_rating, their_rating = w, l
                if winner ~= user_id then
                    mine_rating, their_rating = l, w
                end
                local game = value.game or ""
                local answer = level_fields(context, game, mine_rating.rating, { accepted = true, settled = true,
                    status = "settled", match_id = id, rating = mine_rating.rating, opponent_rating = their_rating.rating })
                answer.opponent_level = level_of(context, game, their_rating.rating)
                answer.opponent_level_text = levels.format(answer.opponent_level)
                answer.result = result_fields(context, game, value.results[user_id])
                local mine_titles = titles and titles[user_id]
                if mine_titles ~= nil then
                    answer.title = mine_titles.after
                    if answer.result ~= nil then
                        answer.result.title_before = mine_titles.before
                        answer.result.title = mine_titles.after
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

local function get_rating(context, payload)
    local data = decode(payload)
    local game = tostring(data.game or "")
    if game == "" then
        error({ "game is required", 3 })
    end
    local record = read_rating(context.user_id, game)
    local title = nil
    if context.user_id ~= nil and context.user_id ~= "" then
        local ok, written = pcall(sync_entry, context.user_id, context.username, game, record)
        if not ok then
            nk.logger_warn(string.format("ikemen ranked: cannot check the leaderboard entry of %s for %s: %s",
                context.user_id, game, tostring(written)))
        elseif written then
            nk.logger_info(string.format("ikemen ranked: leaderboard entry of %s for %s written (%d sets)", context.user_id, game, record.games))
        end
        local okTitle, t = pcall(title_now, context, game, context.user_id, record.wins)
        if okTitle then
            title = t
        else
            nk.logger_warn(string.format("ikemen ranked: cannot work out the title of %s for %s: %s", context.user_id, game, tostring(t)))
        end
    end
    local out = level_fields(context, game, record.rating, record)
    out.title = title
    return nk.json_encode(out)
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

local function public_record(context, game, record, names, entry)
    local metadata = type(record.metadata) == "table" and record.metadata or {}
    local elo = tonumber(metadata.rating) or (tonumber(record.score) and tonumber(record.score) / 1000) or config_for(game).initial_rating
    local out = {
        rank = tonumber(record.rank) or 0,
        user_id = record.owner_id,
        name = names[record.owner_id] or clean_text(record.username, 16),
        wins = tonumber(record.subscore) or tonumber(metadata.wins) or 0,
        losses = tonumber(metadata.losses) or 0,
    }
    local level = level_of(context, game, elo)
    out.level = level
    out.level_text = levels.format(level)
    out.title = levels.title_of(entry, out.rank, out.wins)
    return out
end

local function leaderboard(context, payload)
    local data = decode(payload)
    local game = tostring(data.game or "")
    if game == "" then
        error({ "game is required", 3 })
    end
    if #game > levels.GAME_ID_MAX then
        error({ string.format("a game id has at most %d bytes", levels.GAME_ID_MAX), 3 })
    end
    local limit = data.limit == nil and 20 or tonumber(data.limit)
    if limit == nil or limit ~= math.floor(limit) or limit < 1 or limit > 100 then
        error({ "limit must be 1 to 100", 3 })
    end
    local cursor = data.cursor ~= nil and tostring(data.cursor) or ""
    local out = { label = levels.label(context, game), records = {}, cursor = "" }
    local id = leaderboard_id(game)
    if #nk.leaderboards_get_id({ id }) == 0 then
        return (string.gsub(nk.json_encode(out), '"records":{}', '"records":[]'))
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
    local entry = levels.entry(context, game)
    for _, r in ipairs(records or {}) do
        out.records[#out.records + 1] = public_record(context, game, r, names, entry)
    end
    out.cursor = next_cursor or ""
    if type(owner_records) == "table" and type(owner_records[1]) == "table" then
        out.mine = public_record(context, game, owner_records[1], names, entry)
    end
    return (string.gsub(nk.json_encode(out), '"records":{}', '"records":[]'))
end

-- The settings, once, in the Lua runtime that ran ikemen_levels.lua's
-- nk.run_once (it has the server's context).
if levels.startup_context ~= nil then
    local ok, err = pcall(log_settings, levels.startup_context)
    if not ok then
        nk.logger_error("ikemen rating: cannot log the settings: " .. tostring(err))
    end
end

nk.register_rpc(submit_result, "ikemen_submit_result")
nk.register_rpc(get_rating, "ikemen_get_rating")
nk.register_rpc(leaderboard, "ikemen_leaderboard")

return {
    DEFAULTS = DEFAULTS,
    GAME_CONFIG = GAME_CONFIG,
    config_for = config_for,
    parse_settings = parse_settings,
    describe_settings = describe_settings,
    log_settings = log_settings,
    rating_changes = rating_changes,
    read_rating = read_rating,
    level_of = level_of,
    level_fields = level_fields,
    settle_set = settle_set,
    notify_disputed = notify_disputed,
    result_fields = result_fields,
    title_now = title_now,
}
