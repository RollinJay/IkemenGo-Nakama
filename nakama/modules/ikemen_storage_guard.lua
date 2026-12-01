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
-- So client requests that write or delete any object in an "ikemen_" collection (compared
-- without regard to case) are refused with PERMISSION_DENIED (HTTP 403). The modules' own
-- writes (nk.storage_write, nk.storage_delete) are server calls: Nakama runs no request hooks
-- for them, so they are not affected. Other collections stay open to players.
--
-- A scratch server for the live tests, which seed ratings with the players' own writes, can
-- turn the guard off with the runtime.env value IKEMEN_STORAGE_GUARD=off. ikemen-host never
-- sets it, and game settings cannot (their ranked_env names only the ranked values).

local nk = require("nakama")

local M = {}

M.PREFIX = "ikemen_"
M.MESSAGE = "That collection belongs to the server"
local PERMISSION_DENIED = 7

-- server_collection reports whether a collection name is one of the server's.
function M.server_collection(collection)
    if type(collection) ~= "string" then
        return false
    end
    return collection:sub(1, #M.PREFIX):lower() == M.PREFIX
end

local function guard_off(context)
    local env = (context and context.env) or {}
    return env.IKEMEN_STORAGE_GUARD == "off"
end

-- guard returns a before-hook that refuses a request whose payload[field] names an object
-- in a server collection.
function M.guard(field)
    return function(context, payload)
        if guard_off(context) then
            return payload
        end
        local list = type(payload) == "table" and payload[field] or nil
        if type(list) == "table" then
            for _, object in ipairs(list) do
                if type(object) == "table" and M.server_collection(object.collection) then
                    error({ M.MESSAGE, PERMISSION_DENIED })
                end
            end
        end
        return payload
    end
end

nk.register_req_before(M.guard("objects"), "WriteStorageObjects")
nk.register_req_before(M.guard("object_ids"), "DeleteStorageObjects")

return M
