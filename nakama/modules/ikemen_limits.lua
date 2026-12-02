-- SPDX-License-Identifier: MIT
-- Limits on what one player can make the server do, shared by the modules.
--
-- Rate limits of RPCs (allow): a counter per key and time window, in Nakama's
-- local cache (nk.localcache_get/put), which every runtime of the node
-- shares. Two calls at the same moment may both pass the last free slot; the
-- limits are coarse on purpose. A Nakama without the local cache counts in
-- the calling runtime only, which still limits a client that hammers one.
--
-- Message budgets of matches (take): a token bucket per sender, kept in the
-- match's state, of messages and bytes a tick. What goes over is dropped, so
-- that one member cannot flood the others (Nakama closes a session whose
-- outgoing queue overflows) or make the server send far more than it gets.
--
-- Op codes (reserved): the IKEMEN protocol's op codes are 0x494Bxxxx ("IK").
-- A match handler relays the ones it knows a client may send; any other of
-- them (the server's own messages, such as the rematch decision or the lobby
-- state) never comes from a client and is dropped.

local nk = require("nakama")

local M = {}

local fallback = {}

local function cache_get(key)
    if type(nk.localcache_get) == "function" then
        local ok, value = pcall(nk.localcache_get, key, nil)
        if ok then
            return value
        end
    end
    local entry = fallback[key]
    if entry ~= nil and entry.expires > os.time() then
        return entry.value
    end
    fallback[key] = nil
    return nil
end

local function cache_put(key, value, ttl)
    if type(nk.localcache_put) == "function" then
        if pcall(nk.localcache_put, key, value, ttl) then
            return
        end
    end
    fallback[key] = { value = value, expires = os.time() + ttl }
end

M.cache_get = cache_get
M.cache_put = cache_put

-- The time in seconds (nk.time is milliseconds).
local function now_seconds()
    return math.floor(nk.time() / 1000)
end

-- allow counts a call of key (for example "lobby_create:" .. user_id) and
-- reports whether it is within limit calls per window seconds.
function M.allow(key, limit, window)
    if limit == nil or limit <= 0 then
        return true
    end
    local slot = math.floor(now_seconds() / window)
    local name = "ikemen_rl:" .. key .. ":" .. slot
    local used = tonumber(cache_get(name)) or 0
    if used >= limit then
        return false
    end
    cache_put(name, used + 1, window * 2)
    return true
end

-- env_number reads a whole number of the server's runtime.env, or fallback
-- when it is missing or not a whole number at least minimum.
function M.env_number(context, name, fallback_value, minimum)
    local env = (context and context.env) or {}
    local n = tonumber(env[name])
    if n == nil or n ~= math.floor(n) or n < (minimum or 0) then
        return fallback_value
    end
    return n
end

-- env_on reports whether runtime.env sets name to "on" (or, when default_on,
-- does not set it to "off").
function M.env_on(context, name, default_on)
    local env = (context and context.env) or {}
    local v = env[name]
    if default_on then
        return v ~= "off"
    end
    return v == "on"
end

-- reserved: whether op is one of the IKEMEN protocol's op codes.
function M.reserved(op)
    op = tonumber(op)
    return op ~= nil and op >= 0x494B0000 and op <= 0x494BFFFF
end

-- Message budgets: a sender may send BURST messages and BURST_BYTES bytes at
-- once, and PER_TICK messages and PER_TICK_BYTES bytes more each tick (at
-- 10 ticks a second: 60 messages and 120 KB a second). A game sends a few
-- messages a second: chunks of a replay stream, signals and lobby commands.
M.BURST = 32
M.BURST_BYTES = 128 * 1024
M.PER_TICK = 6
M.PER_TICK_BYTES = 12 * 1024

-- take charges a message of size bytes from sender_id at tick to the
-- budgets in buckets (a table the match keeps), and reports whether it is
-- within them. warned holds the senders already logged.
function M.take(buckets, sender_id, size, tick)
    local b = buckets[sender_id]
    if b == nil then
        b = { messages = M.BURST, bytes = M.BURST_BYTES, tick = tick }
        buckets[sender_id] = b
    end
    local dt = (tick or 0) - (b.tick or 0)
    if dt > 0 then
        b.messages = math.min(M.BURST, b.messages + dt * M.PER_TICK)
        b.bytes = math.min(M.BURST_BYTES, b.bytes + dt * M.PER_TICK_BYTES)
        b.tick = tick
    end
    if b.messages < 1 or b.bytes < size then
        if not b.warned then
            b.warned = true
            nk.logger_warn(string.format("ikemen: %s sends more than a match passes on; the rest is dropped",
                tostring(sender_id)))
        end
        return false
    end
    b.messages = b.messages - 1
    b.bytes = b.bytes - size
    return true
end

return M
