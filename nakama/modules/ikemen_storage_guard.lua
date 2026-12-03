-- SPDX-License-Identifier: MIT
-- Players may not change the server's records.
--
-- Nakama lets every signed-in player write and delete storage objects of their own through
-- its storage API (WriteStorageObjects, DeleteStorageObjects). The game never uses that API.
-- The IKEMEN GO modules keep their records (ratings, ranked sets, replays, lobby codes, ...)
-- in collections whose names start with "ikemen_", and some of them read a player's own
-- object (a rating, for one). Without this guard a player could write a rating of their
-- choice into their own ikemen_rating object.
--
-- So client requests that write or delete storage objects are refused with
-- PERMISSION_DENIED (HTTP 403): those in an "ikemen_" collection (compared
-- without regard to case) with "That collection belongs to the server", and
-- every other one too, since a player who may store what they like can fill
-- the server's disk. The modules' own writes (nk.storage_write,
-- nk.storage_delete) are server calls: Nakama runs no request hooks for them,
-- so they are not affected.
--
-- A scratch server for the live tests, which seed ratings with the players' own writes, can
-- turn the guard off with the runtime.env value IKEMEN_STORAGE_GUARD=off; with
-- IKEMEN_STORAGE_GUARD=server only the "ikemen_" collections are refused (as
-- older modules did). ikemen-host never sets it, and game settings cannot
-- (their ranked_env names only the ranked values).
--
-- The same goes for the rest of what a player could make the database keep
-- that the game does not use: groups and friends (refused unless
-- IKEMEN_SOCIAL=on), and chat. Chat channels are joined without persistence
-- (IKEMEN_CHAT_PERSIST=on keeps a game's choice), and each player may send
-- CHAT_PER_10S messages of at most CHAT_MAX_BYTES every 10 seconds.

local nk = require("nakama")
local limits = require("ikemen_limits")

local M = {}

M.PREFIX = "ikemen_"
M.MESSAGE = "That collection belongs to the server"
M.OTHER_MESSAGE = "Players cannot store objects on this server"
M.SOCIAL_MESSAGE = "This server does not keep groups or friends"
M.CHAT_MESSAGE = "You are sending chat messages too fast"
local PERMISSION_DENIED = 7
local INVALID_ARGUMENT = 3
local RESOURCE_EXHAUSTED = 8
M.CHAT_PER_10S = 20
M.CHAT_MAX_BYTES = 2048
M.SOCIAL = { "CreateGroup", "UpdateGroup", "JoinGroup", "AddGroupUsers", "AddFriends", "ImportFacebookFriends",
    "ImportSteamFriends" }

-- server_collection reports whether a collection name is one of the server's.
function M.server_collection(collection)
    if type(collection) ~= "string" then
        return false
    end
    return collection:sub(1, #M.PREFIX):lower() == M.PREFIX
end

local function env_of(context)
    return (context and context.env) or {}
end

local function guard_off(context)
    return env_of(context).IKEMEN_STORAGE_GUARD == "off"
end

-- guard returns a before-hook that refuses a request whose payload[field] names an object
-- in a server collection.
function M.guard(field)
    return function(context, payload)
        if guard_off(context) then
            return payload
        end
        local list = type(payload) == "table" and payload[field] or nil
        local any = false
        if type(list) == "table" then
            for _, object in pairs(list) do
                any = true
                if type(object) == "table" and M.server_collection(object.collection) then
                    error({ M.MESSAGE, PERMISSION_DENIED })
                end
            end
        end
        if any and env_of(context).IKEMEN_STORAGE_GUARD ~= "server" then
            error({ M.OTHER_MESSAGE, PERMISSION_DENIED })
        end
        return payload
    end
end

-- social refuses the group and friend requests (unless IKEMEN_SOCIAL=on).
function M.social(context, payload)
    if env_of(context).IKEMEN_SOCIAL == "on" then
        return payload
    end
    error({ M.SOCIAL_MESSAGE, PERMISSION_DENIED })
end

-- channel_join joins chat channels without persistence (unless
-- IKEMEN_CHAT_PERSIST=on).
function M.channel_join(context, envelope)
    local join = type(envelope) == "table" and envelope.channel_join or nil
    if type(join) == "table" and env_of(context).IKEMEN_CHAT_PERSIST ~= "on" then
        join.persistence = false
    end
    return envelope
end

-- channel_message_send limits each player's chat messages in size and rate.
function M.channel_message_send(context, envelope)
    local send = type(envelope) == "table" and envelope.channel_message_send or nil
    if type(send) ~= "table" then
        return envelope
    end
    if #tostring(send.content or "") > M.CHAT_MAX_BYTES then
        error({ "That chat message is too long", INVALID_ARGUMENT })
    end
    local user_id = context and context.user_id or ""
    if not limits.allow("chat:" .. tostring(user_id), M.CHAT_PER_10S, 10) then
        error({ M.CHAT_MESSAGE, RESOURCE_EXHAUSTED })
    end
    return envelope
end

nk.register_req_before(M.guard("objects"), "WriteStorageObjects")
nk.register_req_before(M.guard("object_ids"), "DeleteStorageObjects")
for _, id in ipairs(M.SOCIAL) do
    nk.register_req_before(M.social, id)
end
nk.register_rt_before(M.channel_join, "ChannelJoin")
nk.register_rt_before(M.channel_message_send, "ChannelMessageSend")

return M
