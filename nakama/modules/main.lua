-- Nakama runtime entry point for the IKEMEN GO integration.
--
-- Nakama loads every .lua file in the runtime path. Lua authoritative match
-- handlers are not registered by name: nk.match_create("ikemen_session", ...)
-- resolves the handler with require("ikemen_session"), so the session/lobby
-- modules only need to return their callback tables.

local nk = require("nakama")

-- These modules register their own RPC/matchmaker handlers when required.
-- ikemen_ranked (ranked sets and their replays) is shared by the matchmaker,
-- the session, the rating and the moderation modules; ikemen_ranking (the
-- ranking settings, IKEMEN_RANKING: the Elo maths, levels, stats and
-- titles) and ikemen_levels (the older IKEMEN_LEVELS, a lower layer of
-- them) by the rating module, which the matchmaker and the moderation
-- module use. ikemen_relay
-- (the relay match of a P2P session's two players, and its RPC) is used by
-- the session and lobby modules, which make the relays. ikemen_match_rules
-- (the server's ranked rules, IKEMEN_RANKED_RULES, and the rules lobbies
-- keep) is used by the matchmaker and the lobby module.
--
-- ikemen_storage_guard comes first: it refuses players' own storage writes and
-- deletes (in the "ikemen_" collections, which hold the server's records, and
-- by default in every other one), the group and friend requests, and limits
-- chat. It registers the only before-hooks of WriteStorageObjects,
-- DeleteStorageObjects, ChannelJoin, ChannelMessageSend and the social
-- requests (Nakama keeps one hook per request, the last one registered), and
-- the modules' own nk.storage_write calls never pass through request hooks,
-- so the order does not change what the other modules can do. ikemen_limits
-- (rate limits and message budgets) registers nothing; the guard, the lobby,
-- session, relay and rating modules use it.
require("ikemen_storage_guard")
-- ikemen_test_ai (which accounts may use test AI in online tests, and its
-- RPC) is used by the matchmaker and the lobby module.
require("ikemen_test_ai")
-- ikemen_regions (region priority: the region terms of matchmaker tickets,
-- the server runner's IKEMEN_REGION_MATCHING and its RPC) is used by the
-- matchmaker.
require("ikemen_regions")
require("ikemen_matchmaker")
require("ikemen_rating")
require("ikemen_moderation")
-- ikemen_replays (players' RPCs for the kept replays of settled ranked
-- sets: a player's sets and the replay files, ikemen_tournament_replay_*)
-- reads the ranked module's records and writes none.
require("ikemen_replays")
require("ikemen_lobby")
require("ikemen_account")
require("ikemen_relay")
-- ikemen_tournament (the tournament server's records and RPCs) keeps its
-- brackets in ikemen_tournament_core (plain Lua, no Nakama calls). It reads
-- no module's records except ratings, when an organiser seeds from them,
-- and writes none: tournaments never change ratings.
require("ikemen_tournament")

nk.logger_info("IKEMEN GO Nakama modules loaded")
