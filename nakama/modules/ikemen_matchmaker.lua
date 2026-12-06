local nk = require("nakama")
local ranking = require("ikemen_ranking")

-- IKEMEN GO ranked/unranked matchmaking.
--
-- Built on Nakama's own matchmaker (the Lua runtime has no matchmaker
-- processor/override hook; those are Go-runtime only). Compatibility buckets
-- come from the client's "+properties.<key>:<value>" query clauses. For ranked
-- tickets a realtime before-hook replaces the client-supplied Elo with the
-- stored rating (ikemen_rating.lua, which also sets the rating of a player
-- who has none yet) and appends the allowed Elo window to the ticket query,
-- so the rating is never trusted from the client.
--
-- The rules of a ranked set and of its matches are the server's
-- (IKEMEN_RANKED_RULES, ikemen_match_rules.lua), never a player's: the hook
-- writes them into every ranked ticket (ranked_best_of, ranked_rounds, ...,
-- and ranked_rules, their version) over whatever the game sent, and takes
-- the games' own ranked_* clauses out of the ticket's query, so that players
-- whose old games ask for other set lengths still meet. Both games of a pair
-- read the rules from the matched tickets. Ranked tickets also get
-- ranked_gen ("2" from games that apply the server's match rules, which say
-- so with ranked_client = "2"; "1" from older games) in their properties and
-- query: the two generations are not paired in ranked, so the host of a
-- ranked session always puts the server's rules in the session. Unranked
-- tickets get the default set fields, so that casual players are not split
-- by the ranked settings of their games.
--
-- Unranked tickets may carry the player's quick match rules (qm_* numeric
-- properties, qm_client, qm_rules, and query clauses that keep away tickets
-- with other values: src/netplay_quickmatch.go); they pass through
-- untouched, so that players meet only players whose rules agree. A ticket
-- of an older game (no qm_client) gets a clause that keeps away tickets
-- with rules (qm_rules), which it would not play by. Ranked tickets lose
-- them: a ranked set is played by the server's rules.
--
-- Matching scope. A player chooses, before a ranked search, whom the search
-- may pair them with: players near their level ("near") or any ranked
-- player ("open"). The game says so in the ticket's elo_scope string
-- property (src/nakama_client.go; not in its query). The server decides
-- what it means, by the game's ranking settings (ikemen_ranking.lua,
-- IKEMEN_RANKING's matching): near is matching.near_range (the ticket's own
-- elo_range is ignored), widened to the player's Glicko-2 RD (idle growth
-- included) up to matching.max_near_range when matching.widen_by_rd is on;
-- open has no level limit unless matching.open is false (then open
-- searches are near ones). A ticket without elo_scope (an older game)
-- keeps the window it asks for, its elo_range clamped to
-- matching.max_old_range, as before. The window is always on the
-- matchmaking rating (the record's rating), never on the score the
-- leaderboard sorts by.
--
-- The window is MUTUAL, whichever ticket's query Nakama checks
-- (matchmaker.rev_precision false checks only one): every ranked ticket
-- carries its window as numeric properties, elo_lo and elo_hi, and its
-- query asks for an opponent whose Elo is in its window AND whose window
-- holds its own Elo:
--
--   +properties.elo:>=lo +properties.elo:<=hi
--   -properties.elo_lo:>elo -properties.elo_hi:<elo
--
-- So a near player is never paired with someone outside their window, even
-- when it is an open player's ticket that Nakama checks; two open players
-- meet whatever their levels.
--
-- Ranked tickets also carry what the opponent's game shows on the screen
-- after a pair is found, written by the server over anything a game sent
-- (every rank_* property of a ticket is deleted first): rank_name,
-- rank_level, rank_label, rank_title, rank_tier and rank_step
-- (ikemen_rating.lua, ticket_rank). They are not in the query, so they
-- change no pairing.
--
-- Test AI (ikemen_test_ai.lua). A game launched with -netplay-ai asks for it
-- with the string property test_ai_req (its level). The hook first deletes
-- test_ai, test_pool and test_ai_req from every ticket: only the server
-- writes them. A ticket that asks is refused in ranked play and for an
-- account the server runner has not allowed; an allowed one gets test_ai
-- (the level) and test_pool ("1") and the clause +properties.test_pool:1, so
-- that it meets only other testers. While the server allows anyone, every
-- other unranked ticket gets -properties.test_pool:1, so that players never
-- meet a tester (whichever ticket's query Nakama checks). With test AI off
-- (the default without IKEMEN_TEST_AI_USERS), no ticket changes. A matched
-- pair with a tester is never a ranked session.
--
-- Region priority (ikemen_regions.lua). Quick match and ranked tickets get
-- the server's region terms after the test AI, rule and rank properties:
-- the player's own region first, then the own and nearby regions, then
-- worldwide, each stage a new ticket from the game, or worldwide at once
-- for an OPEN search; the waits and whether OPEN is allowed are the server
-- runner's (IKEMEN_REGION_MATCHING). The terms are mutual like the Elo
-- window, so a worldwide or OPEN ticket never pulls a player out of their
-- region early. They are ANDed with the rest of the query: ranked keeps its
-- level window and generation, quick match its rules, test AI its pool.
-- Older games search worldwide (or only their own region, as the server
-- runner chooses) and carry the mutual terms too. A failure leaves the
-- ticket as the game sent it.

-- The Elo windows of ranked tickets are the ranking settings' (matching:
-- near_range 200 by default, wide enough that a small server's players
-- find each other, close enough for fair sets: at 200 apart the favourite
-- is expected to win 76%). GAME_CONFIG is an older, lower layer for a
-- game's windows, by their older names (IKEMEN_RANKING wins over it):
--   elo_range      matching.near_range
--   max_elo_range  matching.max_old_range
--   open_matching  matching.open
-- It goes to ikemen_ranking.lua before ikemen_rating.lua loads, so that the
-- settings made when the modules load have it.
local GAME_CONFIG = {
    -- Example:
    -- ["my_game"] = { elo_range = 100, max_elo_range = 400, open_matching = false },
}
ranking.use_matching_game_config(GAME_CONFIG)

local ranked = require("ikemen_ranked")
local rating = require("ikemen_rating")
local match_rules = require("ikemen_match_rules")
local test_ai = require("ikemen_test_ai")
local regions = require("ikemen_regions")

-- The window of an open search: every Elo a player can have (ratings are
-- clamped to at least 0 for matching).
local OPEN_LO = 0
local OPEN_HI = 1000000000

-- The query without its ranked_* clauses (a game puts each of its string
-- properties in its query as +properties.<key>:<value>).
local function without_ranked_clauses(query)
    query = tostring(query or "")
    query = query:gsub("%+?properties%.ranked_[%w_]+:%S*", "")
    query = query:gsub("%s+", " "):gsub("^ ", ""):gsub(" $", "")
    return query
end

-- The query without its quick match clauses (properties.qm_*, with or
-- without + or -).
local function without_quick_match_clauses(query)
    query = tostring(query or "")
    query = query:gsub("[%+%-]?properties%.qm_[%w_]+:%S*", "")
    query = query:gsub("%s+", " "):gsub("^ ", ""):gsub(" $", "")
    return query
end

-- A ranked ticket without quick match rules.
local function strip_quick_match(add)
    for _, props in ipairs({ add.string_properties, add.numeric_properties }) do
        for key in pairs(props) do
            if string.sub(key, 1, 3) == "qm_" then
                props[key] = nil
            end
        end
    end
    add.query = without_quick_match_clauses(add.query)
end

-- The ticket's ranked properties: the server's rules for ranked tickets,
-- the default set fields for the others.
local function set_rule_properties(context, add)
    local props = add.string_properties
    local client = props.ranked_client
    for key in pairs(props) do
        if string.sub(key, 1, 7) == "ranked_" then
            props[key] = nil
        end
    end
    add.query = without_ranked_clauses(add.query)
    if props.mode ~= "ranked" then
        props.ranked_best_of = tostring(match_rules.DEFAULT.best_of)
        props.ranked_switch_sides = "false"
        props.ranked_winner_keeps_selection = "false"
        if props.qm_client == nil then
            -- An older game, which would host a quick match by its own
            -- options: kept away from players who chose rules (qm_rules).
            -- Their own query asks for qm_client, but Nakama may check only
            -- the older game's query (matchmaker.rev_precision false).
            add.query = (add.query == "" and "" or add.query .. " ") .. "-properties.qm_rules:1"
        end
        return
    end
    strip_quick_match(add)
    local rules = match_rules.ranked(context, props.game)
    for key, value in pairs(match_rules.ticket_properties(rules)) do
        props[key] = value
    end
    props.ranked_gen = client == match_rules.CLIENT_GENERATION and match_rules.CLIENT_GENERATION or "1"
    add.query = (add.query == "" and "" or add.query .. " ") .. "+properties.ranked_gen:" .. props.ranked_gen
end

-- The query without its test AI clauses (properties.test_*, with or
-- without + or -).
local function without_test_ai_clauses(query)
    query = tostring(query or "")
    query = query:gsub("[%+%-]?properties%.test_[%w_]+:%S*", "")
    query = query:gsub("%s+", " "):gsub("^ ", ""):gsub(" $", "")
    return query
end

-- Test AI: only the server writes test_ai and test_pool (see the top of this
-- file). Raises the hook's error for a ticket that may not have it.
local function set_test_ai(context, add)
    local request = add.string_properties.test_ai_req
    for _, props in ipairs({ add.string_properties, add.numeric_properties }) do
        props.test_ai = nil
        props.test_pool = nil
        props.test_ai_req = nil
    end
    local mode = test_ai.mode(context)
    if request == nil then
        if mode ~= "off" then
            add.query = without_test_ai_clauses(add.query)
            if add.string_properties.mode ~= "ranked" then
                add.query = (add.query == "" and "" or add.query .. " ") .. "-properties.test_pool:1"
            end
        end
        return
    end
    local user_id = context and context.user_id or ""
    if add.string_properties.mode == "ranked" then
        nk.logger_warn(string.format("ikemen test AI: refused a ranked ticket from %s that asks for test AI", user_id))
        error({ test_ai.RANKED, test_ai.FAILED_PRECONDITION })
    end
    local level = test_ai.level(request)
    if level == nil then
        nk.logger_warn(string.format("ikemen test AI: refused a ticket from %s with an invalid level", user_id))
        error({ test_ai.INVALID, test_ai.INVALID_ARGUMENT })
    end
    if not test_ai.allowed(context, user_id) then
        nk.logger_warn(string.format("ikemen test AI: refused a ticket from %s (not allowed)", user_id))
        error({ test_ai.DENIED, test_ai.PERMISSION_DENIED })
    end
    add.string_properties.test_ai = tostring(level)
    add.string_properties.test_pool = "1"
    add.query = without_test_ai_clauses(add.query)
    add.query = (add.query == "" and "" or add.query .. " ") .. "+properties.test_pool:1"
    nk.logger_info(string.format("ikemen test AI: ticket from %s level %d", user_id, level))
end

local function before_matchmaker_add(context, envelope)
    local add = envelope.matchmaker_add
    if type(add) ~= "table" then
        return envelope
    end
    add.string_properties = add.string_properties or {}
    add.numeric_properties = add.numeric_properties or {}
    set_test_ai(context, add)
    set_rule_properties(context, add)
    -- rank_* properties are the server's (below), never a game's.
    for _, props in ipairs({ add.string_properties, add.numeric_properties }) do
        for key in pairs(props) do
            if string.sub(key, 1, 5) == "rank_" then
                props[key] = nil
            end
        end
    end
    -- Region priority (see the top of this file), for quick match and
    -- ranked alike.
    regions.apply(context, add)
    if add.string_properties.mode ~= "ranked" then
        return envelope
    end

    local game = tostring(add.string_properties.game or "")
    local cfg = ranking.resolve(context, game)
    local m = cfg.matching
    local record = rating.read_rating(context.user_id, game, context)
    local elo = math.floor(record.rating + 0.5)
    if elo < 0 then elo = 0 end
    local scope = add.string_properties.elo_scope
    local lo, hi, range
    if scope == "open" and m.open ~= false then
        scope = "open"
        lo, hi, range = OPEN_LO, OPEN_HI, -1
    else
        if scope ~= nil then
            -- near, open on a game without open matching, or a value this
            -- server does not know: the game's window, widened by the
            -- player's RD when the settings say so.
            scope = "near"
            range = m.near_range
            if m.widen_by_rd then
                local rd = math.floor(ranking.rd_now(cfg, record) + 0.5)
                range = math.min(m.max_near_range, math.max(m.near_range, rd))
            end
        else
            -- An older game: the window it asks for, as before.
            range = math.floor(tonumber(add.numeric_properties.elo_range) or m.near_range)
            if range > m.max_old_range then range = m.max_old_range end
        end
        if range < 0 then range = 0 end
        lo, hi = elo - range, elo + range
        if lo < OPEN_LO then lo = OPEN_LO end
    end

    -- Server-authoritative values; the client's copies are overwritten.
    add.numeric_properties.elo = elo
    add.numeric_properties.elo_range = range
    add.numeric_properties.elo_lo = lo
    add.numeric_properties.elo_hi = hi
    add.string_properties.elo_scope = scope
    add.query = string.format("%s +properties.elo:>=%d +properties.elo:<=%d -properties.elo_lo:>%d -properties.elo_hi:<%d",
        tostring(add.query or ""), lo, hi, elo, elo)

    -- What the opponent's game shows once the pair is found (not in the
    -- query: pairing is unchanged). A failure leaves them out.
    local ok, strings, numbers = pcall(rating.ticket_rank, context, context.user_id, game, record)
    if ok then
        for k, v in pairs(strings) do
            add.string_properties[k] = v
        end
        for k, v in pairs(numbers) do
            add.numeric_properties[k] = v
        end
    else
        nk.logger_warn("ikemen matchmaker: cannot write the rank properties: " .. tostring(strings))
    end
    return envelope
end

-- Makes the session match of a matched pair. A ranked session's first set
-- is recorded here (ikemen_ranked.lua), with the players in the matchmaker's
-- order, which every player receives too: the first hosts and starts on side
-- 1. Results are accepted only for recorded sets.
local function matchmaker_matched(context, matched_users)
    if #matched_users ~= 2 then
        return nil
    end
    local props = matched_users[1].properties or {}
    local mode = props.mode or "unranked"
    -- Every ticket went through before_matchmaker_add: parties are off (see
    -- the end of this file), and test AI only on the tickets of allowed
    -- accounts. This is the backstop: a pair that breaks either gets no
    -- session (the error makes Nakama send a token-only match, whose
    -- test_ai values the games never read, src/nakama_client.go).
    local with_test_ai = false
    for _, user in ipairs(matched_users) do
        local presence = user.presence or {}
        local user_id = presence.user_id or ""
        if user.party_id ~= nil and user.party_id ~= "" then
            nk.logger_warn(string.format("ikemen matchmaker: refused a party ticket from %s", user_id))
            error({ "Parties are not used by this game", test_ai.FAILED_PRECONDITION })
        end
        local value = (user.properties or {}).test_ai
        if value ~= nil then
            if test_ai.level(value) == nil or not test_ai.allowed(context, user_id) then
                nk.logger_warn(string.format("ikemen matchmaker: refused a pair with a test AI ticket from %s that the server did not allow", user_id))
                error({ test_ai.DENIED, test_ai.PERMISSION_DENIED })
            end
            with_test_ai = true
        end
    end
    -- The pair's regions, for the log; under IKEMEN_REGION_MATCHING's
    -- open "off" this also ends both players' search clocks.
    local regions_ok, regions_err = pcall(regions.matched, context, matched_users)
    if not regions_ok then
        nk.logger_warn("ikemen matchmaker: region log: " .. tostring(regions_err))
    end
    if with_test_ai and mode == "ranked" then
        nk.logger_warn("ikemen matchmaker: a ranked pair with test AI: the session is unranked")
        mode = "unranked"
    end
    if mode == "ranked" then
        -- A ranked session needs two ranked tickets for the same game, build,
        -- set length and generation (each ticket's query asks for that; a
        -- client's own query is not trusted to). The set length is the
        -- server's in both (before_matchmaker_add) unless the rules changed
        -- between the two tickets.
        local other = matched_users[2].properties or {}
        for _, key in ipairs({ "mode", "game", "build", "ranked_best_of", "ranked_gen" }) do
            if tostring(other[key] or "") ~= tostring(props[key] or "") then
                nk.logger_warn(string.format("ikemen matchmaker: tickets differ in %s (%s, %s): the session is unranked",
                    key, tostring(props[key]), tostring(other[key])))
                mode = "unranked"
                break
            end
        end
    end
    -- The rules the session is played by: those in the first ticket, which
    -- both games read.
    local rules = nil
    if mode == "ranked" and props.ranked_rules == match_rules.VERSION then
        rules = {}
        for _, f in ipairs(match_rules.FIELDS) do
            local v = props["ranked_" .. f.name]
            if v ~= nil then
                rules[f.name] = tonumber(v) or (v == "true")
            end
        end
        rules = match_rules.match_part(rules)
    end
    local match_id = nk.match_create("ikemen_session", {
        mode = mode,
        game = props.game or "",
        build = props.build or "",
        ranked_best_of = props.ranked_best_of or "3",
        ranked_switch_sides = props.ranked_switch_sides or "false",
        ranked_winner_keeps_selection = props.ranked_winner_keeps_selection or "false",
        ranked_rules = rules,
        test_ai = with_test_ai or nil,
        expected_users = matched_users,
    })
    if mode == "ranked" then
        local players = {}
        for i, user in ipairs(matched_users) do
            local presence = user.presence or {}
            players[i] = { user_id = presence.user_id or "", username = presence.username or "" }
        end
        ranked.create_set(match_id, 1, {
            game = props.game or "",
            build = props.build or "",
            best_of = props.ranked_best_of,
            rules = rules,
            players = players,
        })
    end
    return match_id
end

nk.register_rt_before(before_matchmaker_add, "MatchmakerAdd")

-- The game never uses parties. A party's matchmaker ticket does not go
-- through before_matchmaker_add (Nakama has a hook of its own for it), so it
-- would skip every check above: the server's test AI and rank properties,
-- the Elo window and the ranked rules. Parties are refused.
local function no_parties(context, envelope)
    local user_id = context and context.user_id or ""
    nk.logger_warn(string.format("ikemen matchmaker: refused a party request from %s", tostring(user_id)))
    error({ "Parties are not used by this game", test_ai.FAILED_PRECONDITION })
end
for _, id in ipairs({ "PartyCreate", "PartyJoin", "PartyMatchmakerAdd" }) do
    nk.register_rt_before(no_parties, id)
end
nk.register_matchmaker_matched(matchmaker_matched)
