-- SPDX-License-Identifier: MIT
-- Test AI for online tests: which accounts may use it.
--
-- A game launched with -netplay-ai <level> lets the engine's CPU AI play its
-- characters in an online session (src/netplay_testai.go), so that a
-- developer or a server runner can run online tests without anyone at the
-- keyboard (level 0: a person joins as a tester, to face a test AI). On a
-- server, the server runner decides who may, in runtime.env (Nakama needs a
-- restart to read it):
--
--   IKEMEN_TEST_AI        off | on | all     (default: on)
--   IKEMEN_TEST_AI_USERS  comma-separated Nakama user IDs (spaces ignored)
--
-- Test AI is allowed for a user when IKEMEN_TEST_AI is "all" (private test
-- servers only: every account may), or when it is not "off" and the user ID
-- is in IKEMEN_TEST_AI_USERS. With neither set, nobody may use it, and the
-- matchmaker changes no ticket (a server without testers works as before).
--
-- The check is the server's: a game asks for test AI (the test_ai_req
-- property of a Quick Match ticket, the test_ai metadata of a lobby join),
-- and the server writes the level it allows (the ticket's test_ai, the lobby
-- member's test_ai) over anything a game sent. Both games of a session check
-- in their handshake that each side's claim is what the server wrote, so a
-- game cannot turn test AI on by itself, and the other player's game always
-- knows (it shows "TEST AI" by the name). Testers meet only testers in Quick
-- Match (the test_pool clauses, ikemen_matchmaker.lua). Ranked play never
-- allows it: the matchmaker refuses a ranked ticket that asks for it, a
-- matched pair with a tester is never ranked, and the session never records
-- a ranked set for it (ikemen_session.lua).
--
-- The RPC ikemen_test_ai tells a game, before it searches or joins a lobby,
-- whether its account may: {"enabled", "allowed", "user_id", "max_level"}.
-- The game shows the account ID on its refusal screen, so that a tester can
-- send it to the server runner.

local nk = require("nakama")
local limits = require("ikemen_limits")

local M = {}

M.MAX_LEVEL = 8
M.DENIED = "Test AI is not allowed for this account on this server"
M.RANKED = "Test AI is never used in ranked matches"
M.INVALID = "Invalid test AI level"
M.RPC_PER_MINUTE = 20

-- gRPC codes (Nakama's runtime errors).
local INVALID_ARGUMENT = 3
local PERMISSION_DENIED = 7
local FAILED_PRECONDITION = 9
local RESOURCE_EXHAUSTED = 8

local function env_of(context)
    return (context and context.env) or {}
end

-- The allowed user IDs of IKEMEN_TEST_AI_USERS, as a set.
local function users(context)
    local set, count = {}, 0
    for id in string.gmatch(tostring(env_of(context).IKEMEN_TEST_AI_USERS or ""), "[^,]+") do
        id = id:gsub("%s+", "")
        if id ~= "" then
            set[id] = true
            count = count + 1
        end
    end
    return set, count
end

-- mode: "off" (nobody), "list" (the users of IKEMEN_TEST_AI_USERS) or "all".
-- A list without users is "off".
function M.mode(context)
    local v = string.lower(tostring(env_of(context).IKEMEN_TEST_AI or "on"):gsub("%s+", ""))
    if v == "off" then
        return "off"
    end
    if v == "all" then
        return "all"
    end
    local _, count = users(context)
    if count == 0 then
        return "off"
    end
    return "list"
end

-- allowed reports whether user_id may use test AI.
function M.allowed(context, user_id)
    local mode = M.mode(context)
    if mode == "all" then
        return user_id ~= nil and user_id ~= ""
    end
    if mode == "off" or user_id == nil or user_id == "" then
        return false
    end
    local set = users(context)
    return set[user_id] == true
end

-- level reads a requested level: a whole number from 0 to 8 (a number, or a
-- string of digits), or nil.
function M.level(value)
    local n = nil
    if type(value) == "number" then
        n = value
    elseif type(value) == "string" and value:match("^%d$") then
        n = tonumber(value)
    end
    if n == nil or n ~= math.floor(n) or n < 0 or n > M.MAX_LEVEL then
        return nil
    end
    return n
end

M.INVALID_ARGUMENT = INVALID_ARGUMENT
M.PERMISSION_DENIED = PERMISSION_DENIED
M.FAILED_PRECONDITION = FAILED_PRECONDITION

local function rpc_test_ai(context, payload)
    local user_id = context and context.user_id or ""
    if user_id == "" then
        error({ "A player's session is needed", PERMISSION_DENIED })
    end
    if not limits.allow("test_ai:" .. user_id, M.RPC_PER_MINUTE, 60) then
        error({ "Too many requests", RESOURCE_EXHAUSTED })
    end
    return nk.json_encode({
        enabled = M.mode(context) ~= "off",
        allowed = M.allowed(context, user_id),
        user_id = user_id,
        max_level = M.MAX_LEVEL,
    })
end

M.rpc = rpc_test_ai

nk.register_rpc(rpc_test_ai, "ikemen_test_ai")

return M
