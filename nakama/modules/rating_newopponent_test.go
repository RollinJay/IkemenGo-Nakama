package ikemenmodules

// server-network-5: with IKEMEN_RANKED_NEW_OPPONENT_SETS = n, a win over a
// player with fewer than n ranked sets gains the winner games / n of what it
// would (ikemen_rating.lua settle_set); off by default.

import "testing"

const ratingPrelude = `
board = {}
nk.leaderboards_get_id = function(ids) return { { id = ids[1] } } end
nk.leaderboard_create = function() end
nk.leaderboard_record_write = function(id, owner, username, score, subscore, metadata)
    board[owner] = { owner_id = owner, score = score, subscore = subscore, metadata = metadata }
end
nk.leaderboard_record_delete = function(id, owner) board[owner] = nil end
nk.leaderboard_records_list = function() return {}, {}, nil, nil end
nk.notification_send = function() end
nk.users_get_id = function(ids)
    local out = {}
    for _, id in ipairs(ids) do out[#out + 1] = { user_id = id, username = id, display_name = id } end
    return out
end
rating = require("ikemen_rating")

-- Settles a set of a player rated 1000 over one rated 1000 with
-- loser_games ranked sets, on a server with env: the winner's and the
-- loser's ratings after it, and the set's record.
local sets = 0
function settle(loser_games, env)
    sets = sets + 1
    local w, l = "w" .. sets, "l" .. sets
    store["ikemen_rating/g/" .. w] = { value = { rating = 1000, wins = 10, losses = 10, games = 20 }, version = "w" }
    store["ikemen_rating/g/" .. l] = { value = { rating = 1000, wins = 0, losses = loser_games, games = loser_games }, version = "l" }
    local id = "set-" .. sets
    local value = { match_id = id, session = id, set = 1, game = "g", status = "open",
        players = { { user_id = w, username = w }, { user_id = l, username = l } }, claims = {} }
    store["ikemen_ranked_sets/" .. id .. "/"] = { value = value, version = "v1" }
    local ok, wr, lr = rating.settle_set({ user_id = w, env = env or {} }, value, "v1", w, "players")
    check(ok == true, "set %d not settled: %s", sets, tostring(ok))
    return wr.rating, lr.rating, value
end
local function near(a, b) return math.abs(a - b) < 0.01 end

-- Off by default: an opponent's first set counts in full.
local w, l, set = settle(0)
check(near(w, 1016) and near(l, 984), "default: %.2f %.2f", w, l)
check(set.new_opponent == nil, "default: marked")

local env = { IKEMEN_RANKED_NEW_OPPONENT_SETS = "3" }
w, l, set = settle(0, env)
check(near(w, 1000) and near(l, 984), "first set of the loser: %.2f %.2f", w, l)
check(set.new_opponent == 0, "the set does not say its loser was new")
w, l = settle(1, env)
check(near(w, 1000 + 16 / 3), "second set of the loser: %.2f", w)
w, l = settle(2, env)
check(near(w, 1000 + 32 / 3), "third set of the loser: %.2f", w)
w, l, set = settle(3, env)
check(near(w, 1016) and set.new_opponent == nil, "fourth set of the loser: %.2f", w)
w = settle(0, { IKEMEN_RANKED_NEW_OPPONENT_SETS = "x" })
check(near(w, 1016), "a bad value: %.2f", w)
`

func TestRatingNewOpponents(t *testing.T) {
	h := newLuaHarness(t)
	h.run(t, ratingPrelude)
}
