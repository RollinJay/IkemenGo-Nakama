-- SPDX-License-Identifier: MIT
local nk = require("nakama")
local ranked = require("ikemen_ranked")
local limits = require("ikemen_limits")

-- IKEMEN GO ranked replays for players: the replays the server keeps of
-- ranked sets (ikemen_ranked.lua, IKEMEN_RANKED_REPLAY_DAYS), which the
-- moderator RPCs (ikemen_moderation.lua) fetch with the runtime HTTP key,
-- here for any signed-in player, so that a game can list a player's ranked
-- sets (from RANKINGS) and download one to watch.
--
-- The RPC names start with ikemen_tournament_ although they are not about
-- tournaments: a game's scripts can call only RPCs with that prefix
-- (nakama.rpc, src/nakama_script.go), and games already in players' hands
-- can then use these without a new engine.
--
-- Only settled sets are listed and served: a set still open or disputed
-- (its replays are a moderator's evidence) or void is left out.
--
-- ikemen_tournament_replay_sets {user_id, game, cursor} -> {sets, cursor, days}
--   The settled ranked sets of user_id that have a kept replay, newest
--   first. Each set: match_id (the set id), set (its number in the
--   session), game, best_of, created and ended (Unix seconds), players
--   ({user_id, username, name, won} in the players' order; name is the
--   player's online name now, as RANKINGS shows it) and bytes (the size of
--   the replay that would be served). game, when given, keeps that game's
--   sets only. One call reads at most PAGES pages of the set index; cursor
--   is "" once the index has been read to its end, otherwise the cursor to
--   send for more (a page can hold no sets at all). days is how long the
--   server keeps a replay (IKEMEN_RANKED_REPLAY_DAYS).
--
-- ikemen_tournament_replay_file {match_id, part} -> {file_name, part, parts,
--   text, bytes, matches, complete}
--   Part part (1 to parts, default 1) of the set's replay as a match replay
--   file that IKEMEN GO plays (ikemen_ranked.replay_file): text is at most
--   CHUNK_BYTES of it, never cut inside a UTF-8 character; the game joins
--   the parts in order. The built file is cached for FILE_CACHE_SECONDS. The replay
--   served is the first complete one in the players' order, or else the
--   longest (as ikemen_ranked_replay without user_id).
--
-- Setting (Nakama's runtime.env):
--   IKEMEN_RANKED_REPLAYS_PUBLIC   on (default) or off: off keeps the
--                                  replays for the moderators only (code 7)
--
-- Errors: 3 INVALID_ARGUMENT, 5 NOT_FOUND (no such settled set, or its
-- replay expired), 7 PERMISSION_DENIED (no player session, or the setting
-- is off), 8 RESOURCE_EXHAUSTED (too many calls; wait a minute).

local M = {}

-- Index pages one replay_sets call reads at most, and their size.
M.PAGES = 10
M.PAGE_SIZE = 100
-- The most bytes of the file one replay_file answer holds.
M.CHUNK_BYTES = 512 * 1024
-- Calls per player and minute.
M.SETS_PER_MINUTE = 30
M.PARTS_PER_MINUTE = 120
-- Seconds a built file (replay_file) and a list answer (replay_sets) are
-- kept in Nakama's local cache: a download asks for each part in turn, and
-- building a large replay's file for every part would cost the server far
-- more than sending it.
M.FILE_CACHE_SECONDS = 120
M.SETS_CACHE_SECONDS = 30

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

local function player_only(context, what, per_minute)
    if context.user_id == nil or context.user_id == "" then
        error({ "ranked replays are for signed-in players", 7 })
    end
    if not limits.env_on(context, "IKEMEN_RANKED_REPLAYS_PUBLIC", true) then
        error({ "this server keeps ranked replays for its moderators only", 7 })
    end
    if not limits.allow("replays_" .. what .. ":" .. context.user_id, per_minute, 60) then
        error({ "too many replay requests: wait a minute", 8 })
    end
end

-- The replay of a set that replay_file serves: the first complete one in
-- the players' order, or else the longest; nil and why ("none" or
-- "expired") when no replay is kept.
function M.best_replay(context, value)
    local best, why = nil, "none"
    for _, p in ipairs(value.players) do
        if value.replays[p.user_id] ~= nil then
            local replay, reason = ranked.read_replay(context, value.match_id, p.user_id)
            if replay ~= nil then
                if best == nil or (replay.complete and not best.complete)
                    or (replay.complete == best.complete and not best.complete
                        and (tonumber(replay.bytes) or 0) > (tonumber(best.bytes) or 0)) then
                    best = replay
                end
            elseif reason == "expired" then
                why = "expired"
            end
        end
    end
    return best, why
end

-- The bytes of the replay best_replay would choose, from the set's record
-- alone (no replay is read).
local function listed_bytes(value)
    local best
    for _, p in ipairs(value.players) do
        local r = value.replays[p.user_id]
        if type(r) == "table" then
            if best == nil or (r.complete == true and best.complete ~= true)
                or ((r.complete == true) == (best.complete == true) and best.complete ~= true
                    and (tonumber(r.bytes) or 0) > (tonumber(best.bytes) or 0)) then
                best = r
            end
        end
    end
    return best and tonumber(best.bytes) or nil
end

-- The set as replay_sets lists it, or nil when it is not listed (not
-- settled, user_id did not play it, no replay kept, or another game).
function M.listed_set(value, user_id, game)
    if value.status ~= "settled" or ranked.player_index(value, user_id) == nil then
        return nil
    end
    if game ~= nil and game ~= "" and value.game ~= game then
        return nil
    end
    local bytes = listed_bytes(value)
    if bytes == nil then
        return nil
    end
    local players = {}
    for _, p in ipairs(value.players) do
        local result = value.results[p.user_id]
        local won
        if type(result) == "table" then
            won = result.won == true
        elseif value.winner ~= nil then
            won = value.winner == p.user_id
        end
        players[#players + 1] = { user_id = p.user_id, username = p.username or "", name = p.username or "", won = won }
    end
    return {
        match_id = value.match_id,
        set = tonumber(value.set) or 1,
        game = value.game or "",
        best_of = tonumber(value.best_of) or 3,
        created = tonumber(value.created) or 0,
        ended = tonumber(value.ended),
        players = players,
        bytes = bytes,
    }
end

-- A name as the lists show it: no control characters, trimmed, at most 32
-- bytes, never cut inside a UTF-8 character.
local function clean_name(s)
    s = string.gsub(tostring(s or ""), "%c", "")
    s = string.match(s, "^%s*(.-)%s*$") or ""
    if #s > 32 then
        local cut = 32
        while cut > 0 do
            local b = string.byte(s, cut + 1)
            if b < 0x80 or b >= 0xC0 then
                break
            end
            cut = cut - 1
        end
        s = string.sub(s, 1, cut)
    end
    return s
end

-- Players' online names by user id: the display name chosen in the game,
-- else the account's username (as RANKINGS names them). Sets store the
-- username, which for many players is not the name they play under. Ids it
-- can't read are left out.
function M.online_names(ids)
    local names = {}
    local i = 1
    while i <= #ids do
        local batch = {}
        for j = i, math.min(#ids, i + 99) do
            batch[#batch + 1] = ids[j]
        end
        i = i + 100
        local ok, users = pcall(nk.users_get_id, batch)
        if ok and type(users) == "table" then
            for _, u in ipairs(users) do
                if type(u) == "table" then
                    local id = u.user_id or u.id
                    local name = clean_name(u.display_name)
                    if name == "" then
                        name = clean_name(u.username)
                    end
                    if type(id) == "string" and name ~= "" then
                        names[id] = name
                    end
                end
            end
        end
    end
    return names
end

local function replay_sets(context, payload)
    player_only(context, "sets", M.SETS_PER_MINUTE)
    local data = decode(payload)
    local user_id = tostring(data.user_id or "")
    if not string.match(user_id, "^%x+%-%x+%-%x+%-%x+%-%x+$") or #user_id > 64 then
        error({ "user_id must be a player's user id", 3 })
    end
    user_id = string.lower(user_id)
    local game = data.game ~= nil and tostring(data.game) or nil
    local cursor = tostring(data.cursor or "")
    local cache_key = "ikemen_replays_sets:" .. user_id .. "\n" .. tostring(game or "") .. "\n" .. cursor
    local cached = limits.cache_get(cache_key)
    if type(cached) == "string" then
        return cached
    end
    local sets = {}
    local pages = 0
    repeat
        local ok, entries, next_cursor = pcall(ranked.list_system, ranked.INDEX, M.PAGE_SIZE, cursor)
        if not ok then
            if cursor ~= "" then
                error({ "cursor is not a cursor this list gave", 3 })
            end
            error(entries)
        end
        local reads = {}
        for _, e in ipairs(entries or {}) do
            local id = type(e.value) == "table" and e.value.match_id
            if type(id) == "string" and id ~= "" then
                reads[#reads + 1] = { collection = ranked.SETS, key = id }
            end
        end
        local by_key = {}
        if #reads > 0 then
            for _, o in ipairs(nk.storage_read(reads)) do
                by_key[o.key] = o
            end
        end
        for _, r in ipairs(reads) do
            local o = by_key[r.key]
            if o ~= nil and type(o.value) == "table" then
                local listed = M.listed_set(ranked.normalize(o.value), user_id, game)
                if listed ~= nil then
                    sets[#sets + 1] = listed
                end
            end
        end
        cursor = next_cursor or ""
        pages = pages + 1
    until cursor == "" or pages >= M.PAGES
    local ids, seen = {}, {}
    for _, set in ipairs(sets) do
        for _, p in ipairs(set.players) do
            if type(p.user_id) == "string" and not seen[p.user_id] then
                seen[p.user_id] = true
                ids[#ids + 1] = p.user_id
            end
        end
    end
    local names = M.online_names(ids)
    for _, set in ipairs(sets) do
        for _, p in ipairs(set.players) do
            p.name = names[p.user_id] or p.name
        end
    end
    local answer = ranked.encode({ sets = sets, cursor = cursor, days = ranked.replay_days(context) })
    limits.cache_put(cache_key, answer, M.SETS_CACHE_SECONDS)
    return answer
end

-- Where each part of text ends: every part holds at most CHUNK_BYTES, and
-- never ends inside a UTF-8 character (the answer is JSON: a cut character
-- would arrive as U+FFFD, and the joined file would differ).
function M.part_ends(text)
    local ends = {}
    local start = 1
    while start <= #text do
        local last = math.min(#text, start + M.CHUNK_BYTES - 1)
        if last < #text then
            -- Back off while the next byte continues a character.
            local cut = last
            while cut >= start do
                local b = string.byte(text, cut + 1)
                if b < 0x80 or b >= 0xC0 then
                    break
                end
                cut = cut - 1
            end
            if cut >= start then
                last = cut
            end
        end
        ends[#ends + 1] = last
        start = last + 1
    end
    if #ends == 0 then
        ends[1] = 0
    end
    return ends
end

-- The file of a set's best replay: {text, matches, file_name, complete,
-- ends}, built once and kept for FILE_CACHE_SECONDS (the stored replay's
-- time is in the key, so a replay stored again is built again).
local function built_file(context, value, best)
    local key = "ikemen_replays_file:" .. tostring(value.match_id) .. ":" .. tostring(best.user_id)
        .. ":" .. tostring(best.stored or "")
    local text = limits.cache_get(key)
    local meta = limits.cache_get(key .. ":meta")
    local info = type(meta) == "string" and nk.json_decode(meta) or nil
    if type(text) ~= "string" or type(info) ~= "table" then
        local matches
        text, matches = ranked.replay_file(best)
        -- The file is named with the players' online names, not the stored
        -- usernames.
        local ids = {}
        for _, p in ipairs(value.players or {}) do
            ids[#ids + 1] = p.user_id
        end
        local names = M.online_names(ids)
        local named = {}
        for k, v in pairs(value) do
            named[k] = v
        end
        named.players = {}
        for i, p in ipairs(value.players or {}) do
            named.players[i] = { user_id = p.user_id, username = names[p.user_id] or p.username }
        end
        local whose = { username = names[best.user_id] or best.username }
        info = { matches = matches, file_name = ranked.replay_file_name(named, whose), complete = best.complete == true }
        limits.cache_put(key, text, M.FILE_CACHE_SECONDS)
        limits.cache_put(key .. ":meta", nk.json_encode(info), M.FILE_CACHE_SECONDS)
    end
    info.text = text
    info.ends = M.part_ends(text)
    return info
end

local function replay_file(context, payload)
    player_only(context, "file", M.PARTS_PER_MINUTE)
    local data = decode(payload)
    local id = tostring(data.match_id or "")
    if id == "" or #id > 128 then
        error({ "match_id is required", 3 })
    end
    local part = math.floor(tonumber(data.part) or 1)
    if part < 1 then
        error({ "part must be 1 or more", 3 })
    end
    local value = ranked.read_set(id)
    if value == nil or value.status ~= "settled" then
        error({ "no settled ranked set " .. id, 5 })
    end
    local best, why = M.best_replay(context, value)
    if best == nil then
        if why == "expired" then
            error({ "the replay of this set has expired and was removed", 5 })
        end
        error({ "no replay is kept for this set", 5 })
    end
    local file = built_file(context, value, best)
    local parts = #file.ends
    if part > parts then
        error({ string.format("the replay has %d parts", parts), 3 })
    end
    local first = part == 1 and 1 or file.ends[part - 1] + 1
    return nk.json_encode({
        file_name = file.file_name,
        part = part,
        parts = parts,
        text = string.sub(file.text, first, file.ends[part]),
        bytes = #file.text,
        matches = file.matches,
        complete = file.complete,
    })
end

M.rpc_replay_sets = replay_sets
M.rpc_replay_file = replay_file

nk.register_rpc(replay_sets, "ikemen_tournament_replay_sets")
nk.register_rpc(replay_file, "ikemen_tournament_replay_file")

return M
