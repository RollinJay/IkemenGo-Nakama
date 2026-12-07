package ikemenmodules

// IKEMEN_RANKING_UNLISTED: the user ids listed there (test or staff
// accounts) never get a leaderboard entry: a settled set writes none for
// them, and RANKINGS (ikemen_leaderboard) removes one they had at once.
// Their ratings still change, and everyone else's entries are as before.

import "testing"

const ratingUnlistedPrelude = `
board = {}
nk.leaderboards_get_id = function(ids) return { { id = ids[1] } } end
nk.leaderboard_create = function() end
nk.leaderboard_record_write = function(id, owner, username, score, subscore, metadata)
    board[owner] = { owner_id = owner, username = username, score = score, subscore = subscore, metadata = metadata }
end
nk.leaderboard_record_delete = function(id, owner) board[owner] = nil end
-- Records by score; owner records for the owners asked for.
nk.leaderboard_records_list = function(id, owners, limit, cursor)
    local all = {}
    for _, r in pairs(board) do all[#all + 1] = r end
    table.sort(all, function(a, b) return a.score > b.score end)
    local mine = {}
    for _, o in ipairs(owners or {}) do
        -- As Nakama, an owner that is not a user id fails the whole call.
        if string.find(o, "typo", 1, true) or o == "a-b-c-d-e" then error("invalid owner id " .. o) end
        if board[o] then mine[#mine + 1] = board[o] end
    end
    if limit == 0 then all = {} end
    return all, mine, nil, nil
end
nk.notification_send = function() end
nk.users_get_id = function(ids)
    local out = {}
    for _, id in ipairs(ids) do out[#out + 1] = { user_id = id, username = id, display_name = id } end
    return out
end
rating = require("ikemen_rating")
T = "0000000a-0000-4000-8000-00000000000a"

local sets = 0
function settle(w, l, env)
    sets = sets + 1
    store["ikemen_rating/g/" .. w] = store["ikemen_rating/g/" .. w] or { value = { rating = 1000, wins = 0, losses = 0, games = 0 }, version = "w" }
    store["ikemen_rating/g/" .. l] = store["ikemen_rating/g/" .. l] or { value = { rating = 1000, wins = 0, losses = 0, games = 0 }, version = "l" }
    local id = "set-" .. sets
    local value = { match_id = id, session = id, set = 1, game = "g", status = "open",
        players = { { user_id = w, username = w }, { user_id = l, username = l } }, claims = {} }
    store["ikemen_ranked_sets/" .. id .. "/"] = { value = value, version = "v1" }
    local ok, wr, lr = rating.settle_set({ user_id = w, env = env }, value, "v1", w, "players")
    check(ok == true, "set %d not settled: %s", sets, tostring(ok))
    return wr, lr
end

-- Without the setting, both players get an entry.
settle(T, "alice", {})
check(board[T] ~= nil and board["alice"] ~= nil, "no setting: entries missing")

-- With it (any case, commas or spaces): the tester's entry goes at the next
-- settlement, the other player's stays, and the tester's rating still moves.
local env = { IKEMEN_RANKING_UNLISTED = "typo-not-an-id, a-b-c-d-e, " .. string.upper(T) .. " ;0000000b-0000-4000-8000-00000000000b" }
local wr = settle(T, "bob", env)
check(board[T] == nil, "unlisted winner still on the leaderboard")
check(board["bob"] ~= nil and board["alice"] ~= nil, "other players' entries lost")
check(wr.games == 2 and wr.rating > 1000, "unlisted account's rating not kept: games %s rating %s", tostring(wr.games), tostring(wr.rating))

-- An entry written before the account was listed: RANKINGS removes it at
-- once and never lists it.
board[T] = { owner_id = T, username = T, score = 999999, subscore = 9, metadata = { v = 2, rating = 1500, wins = 9, losses = 0, games = 9 } }
local out = nk.json_decode(rpcs.ikemen_leaderboard({ user_id = "alice", env = env }, nk.json_encode({ game = "g" })))
check(board[T] == nil, "RANKINGS left the unlisted entry")
for _, r in ipairs(out.records or {}) do
    check(r.user_id ~= T and r.name ~= T, "RANKINGS listed the unlisted account")
end
check(#(out.records or {}) == 2, "RANKINGS rows: %d", #(out.records or {}))

-- Without the setting again, an entry is written as before.
settle(T, "carol", {})
check(board[T] ~= nil, "entry not written once unlisted is off")
`

func TestRatingUnlistedAccounts(t *testing.T) {
	h := newLuaHarness(t)
	h.run(t, ratingUnlistedPrelude)
}
