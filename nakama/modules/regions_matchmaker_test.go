package ikemenmodules

// Region priority in the matchmaker hook (ikemen_matchmaker.lua with
// ikemen_regions.lua): real MatchmakerAdd output checked by a small Go
// evaluator of Nakama's query strings, so that every pair of tickets is
// paired, or not, the same way whichever ticket's query Nakama checks.

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/ikemen-engine/Ikemen-GO/nakama/hostproto"
)

// mmTicket is a matchmaker ticket after the hook.
type mmTicket struct {
	Query   string             `json:"query"`
	Strings map[string]string  `json:"s"`
	Numbers map[string]float64 `json:"n"`
}

// queryAccepts reports whether query (Nakama's matchmaker query, Bluge's
// query string syntax as the games and the hook write it) accepts ticket b:
// every "+" term must hold, no "-" term may hold, and a plain term is
// optional (only scoring). A missing property fails a "+" term and never
// matches a "-" term. Values are a string, or a number with >=, <=, > or <.
func queryAccepts(t *testing.T, query string, b mmTicket) bool {
	t.Helper()
	for _, term := range strings.Fields(query) {
		sign := byte(0)
		if term[0] == '+' || term[0] == '-' {
			sign, term = term[0], term[1:]
		}
		field, value, ok := strings.Cut(strings.TrimPrefix(term, "properties."), ":")
		if !ok || !strings.HasPrefix(term, "properties.") {
			t.Fatalf("query term %q is not properties.<field>:<value>", term)
		}
		if sign == 0 {
			continue
		}
		hit := termHolds(t, field, value, b)
		if sign == '+' && !hit || sign == '-' && hit {
			return false
		}
	}
	return true
}

func termHolds(t *testing.T, field, value string, b mmTicket) bool {
	for _, op := range []string{">=", "<=", ">", "<"} {
		if rest, ok := strings.CutPrefix(value, op); ok {
			want, err := strconv.ParseFloat(rest, 64)
			if err != nil {
				t.Fatalf("numeric term %s:%s", field, value)
			}
			v, ok := b.Numbers[field]
			if !ok {
				return false
			}
			switch op {
			case ">=":
				return v >= want
			case "<=":
				return v <= want
			case ">":
				return v > want
			}
			return v < want
		}
	}
	if s, ok := b.Strings[field]; ok {
		return s == value
	}
	if v, ok := b.Numbers[field]; ok {
		f, err := strconv.ParseFloat(value, 64)
		return err == nil && f == v
	}
	return false
}

func TestQueryEvaluator(t *testing.T) {
	b := mmTicket{Strings: map[string]string{"region": "us-west", "flag": "1"}, Numbers: map[string]float64{"elo": 1000, "lock": 5}}
	for _, c := range []struct {
		q    string
		want bool
	}{
		{"+properties.region:us-west", true},
		{"+properties.region:eu", false},
		{"-properties.region:us-west", false},
		{"-properties.missing:1", true},
		{"+properties.missing:1", false},
		{"properties.region:eu", true},
		{"+properties.elo:>=1000 +properties.elo:<=1000", true},
		{"+properties.elo:>1000", false},
		{"-properties.lock:<5 -properties.lock:>5", true},
		{"-properties.lock:<6", false},
		{"-properties.nolock:<6 -properties.nolock:>6", true},
		{"+properties.lock:5", true},
		{"-properties.flag:1", false},
	} {
		if got := queryAccepts(t, c.q, b); got != c.want {
			t.Errorf("%q: %v, want %v", c.q, got, c.want)
		}
	}
}

// regionMatchmaker loads the matchmaker (rating replaced: it reads storage)
// and makes tickets as a game of this fork, or an older one, sends them.
const regionMatchmaker = `
elos = {}
package.loaded["ikemen_rating"] = {
    read_rating = function(user_id) return { rating = elos[user_id] or 1000 } end,
    ticket_rank = function() return {}, {} end,
}
local ranked = require("ikemen_ranked")
ranked.create_set = function() end
require("ikemen_matchmaker")
region_env = {}

-- A ticket as the game sends it (today's +properties.region term included);
-- new: region_client "1" with search and stage; extra: more properties.
function region_ticket(user, mode, region, new, search, stage, extra, scope)
    local props = { mode = mode, game = "g", build = "b", region = region, qm_client = "1", ranked_client = "2", elo_scope = scope }
    local query = "+properties.build:b +properties.game:g +properties.mode:" .. mode
    if region ~= "" then query = query .. " +properties.region:" .. region end
    if new then
        props.region_client = "1"
        props.region_search = search
        props.region_stage = stage
        props.region_search_id = "0123456789abcdef"
    end
    for k, v in pairs(extra or {}) do props[k] = v end
    local envelope = { matchmaker_add = { query = query, string_properties = props, numeric_properties = { elo_range = 100 } } }
    local add = rt_before.MatchmakerAdd({ user_id = user, env = region_env }, envelope).matchmaker_add
    return { query = add.query, s = add.string_properties, n = add.numeric_properties }
end
`

type regionCase struct {
	region, search, stage string
	old                   bool
}

func (c regionCase) String() string {
	if c.old {
		return "old:" + c.region
	}
	return fmt.Sprintf("%s/%s/%s", c.region, c.search, c.stage)
}

// effective is the stage the server gives (old_games "open").
func (c regionCase) effective(oldGames string) string {
	switch {
	case c.region == "":
		return "world"
	case c.old && oldGames == "region":
		return "own"
	case c.old || c.search == "open":
		return "world"
	case c.stage == "near" && !slices.Contains(hostproto.RegionIDs(), c.region):
		return "own"
	}
	return c.stage
}

// allows: whether a ticket of case a, at its stage, may meet region rb.
func (a regionCase) allows(rb, oldGames string) bool {
	switch a.effective(oldGames) {
	case "own":
		return rb == a.region
	case "near":
		return rb == a.region || slices.Contains(hostproto.NearbyRegions(a.region), rb)
	}
	return true
}

func regionCases() []regionCase {
	regions := append(hostproto.RegionIDs(), "mars", "")
	var out []regionCase
	for _, r := range regions {
		for _, search := range []string{"priority", "open"} {
			for _, stage := range []string{"own", "near", "world"} {
				out = append(out, regionCase{region: r, search: search, stage: stage})
			}
		}
	}
	for _, r := range []string{"us-west", "eu", "mars", ""} {
		out = append(out, regionCase{region: r, old: true})
	}
	return out
}

func makeRegionTickets(t *testing.T, h *luaHarness, mode string, cases []regionCase) []mmTicket {
	t.Helper()
	var b strings.Builder
	b.WriteString("local out = {}\n")
	for i, c := range cases {
		fmt.Fprintf(&b, "out[%d] = region_ticket(%q, %q, %q, %v, %q, %q)\n", i+1, fmt.Sprintf("u%d", i), mode, c.region, !c.old, c.search, c.stage)
	}
	b.WriteString("tickets_json = nk.json_encode(out)\n")
	h.run(t, b.String())
	var tickets []mmTicket
	if err := json.Unmarshal([]byte(luaGlobalString(t, h, "tickets_json")), &tickets); err != nil {
		t.Fatal(err)
	}
	return tickets
}

// The pairing matrix: for every two tickets, A's query accepts B exactly
// when B's query accepts A, and exactly when each one's stage allows the
// other's region. No exceptions.
func TestRegionPairingMatrix(t *testing.T) {
	for _, mode := range []string{"unranked", "ranked"} {
		for _, oldGames := range []string{"open", "region"} {
			h := newLuaHarness(t)
			h.run(t, regionMatchmaker)
			h.run(t, `region_env = { IKEMEN_REGION_MATCHING = '{"old_games":"`+oldGames+`"}' }`)
			cases := regionCases()
			tickets := makeRegionTickets(t, h, mode, cases)
			for i, a := range cases {
				ta := tickets[i]
				if a.effective(oldGames) != ta.Strings["region_stage"] {
					t.Errorf("%s %s: stage %q, want %q", mode, a, ta.Strings["region_stage"], a.effective(oldGames))
				}
				for j, b := range cases {
					if i == j {
						continue
					}
					tb := tickets[j]
					ab, ba := queryAccepts(t, ta.Query, tb), queryAccepts(t, tb.Query, ta)
					want := a.allows(b.region, oldGames) && b.allows(a.region, oldGames)
					if ab != ba || ab != want {
						t.Fatalf("%s old_games %s: %s accepts %s: %v, the reverse %v, want %v\n%s\n%s",
							mode, oldGames, a, b, ab, ba, want, ta.Query, tb.Query)
					}
				}
			}
		}
	}
}

// The cases the rules are for, said plainly.
func TestRegionPairingCases(t *testing.T) {
	h := newLuaHarness(t)
	h.run(t, regionMatchmaker)
	h.run(t, `
local function accepts(a, b)
    -- the Lua twin of queryAccepts, enough for these clauses
    for sign, field, value in a.query:gmatch("([%+%-])properties%.([%w_]+):(%S+)") do
        local hit
        local op, num = value:match("^([<>]=?)(%-?%d+)$")
        if op ~= nil then
            local v = b.n[field]
            num = tonumber(num)
            hit = v ~= nil and ((op == ">=" and v >= num) or (op == "<=" and v <= num) or (op == ">" and v > num) or (op == "<" and v < num))
        else
            hit = b.s[field] == value or (b.n[field] ~= nil and tostring(b.n[field]) == value)
        end
        if (sign == "+" and not hit) or (sign == "-" and hit) then return false end
    end
    return true
end
local function pair(a, b) return accepts(a, b) and accepts(b, a) end
local p_west = region_ticket("a", "unranked", "us-west", true, "priority", "own")
local open_eu = region_ticket("b", "unranked", "eu", true, "open", "world")
local old_west = region_ticket("c", "unranked", "us-west", false)
local near_east = region_ticket("d", "unranked", "us-east", true, "priority", "near")
local near_west = region_ticket("e", "unranked", "us-west", true, "priority", "near")
local world_west = region_ticket("f", "unranked", "us-west", true, "priority", "world")
-- An OPEN player from another region never pulls a priority player out early.
check(not accepts(open_eu, p_west) and not accepts(p_west, open_eu), "OPEN eu met a priority us-west player in their own stage")
check(not pair(open_eu, near_west), "OPEN eu met us-west in its nearby stage")
check(pair(open_eu, world_west), "OPEN eu did not meet a worldwide us-west player")
-- Today's released games (us-west, no region_client) meet us-west players at every stage.
check(old_west.s.region_stage == "world" and old_west.s.region_client == nil, "older game's stage %s", tostring(old_west.s.region_stage))
check(pair(old_west, p_west) and pair(old_west, near_west) and pair(old_west, world_west), "older us-west game kept from us-west players")
check(pair(old_west, near_east) and pair(old_west, open_eu), "older game, worldwide")
-- us-east and us-west are nearby.
check(pair(near_east, near_west) and not pair(near_east, p_west), "nearby stage")
-- The old +properties.region term is gone from a new server's tickets
-- in every stage but own.
check(not near_west.query:find("+properties.region:", 1, true) and p_west.query:find("+properties.region:us-west", 1, true), "region terms: %s", near_west.query)
check(open_eu.s.region_search == "open" and p_west.s.region_search == "priority", "region_search written")
`)
}

// Older games under old_games "region" stay in their own region for good.
func TestRegionOldGamesRegion(t *testing.T) {
	h := newLuaHarness(t)
	h.run(t, regionMatchmaker)
	h.run(t, `
region_env = { IKEMEN_REGION_MATCHING = '{"old_games":"region"}' }
local t = region_ticket("a", "unranked", "us-west", false)
check(t.s.region_stage == "own" and t.n.region_lock ~= nil and t.query:find("+properties.region:us-west", 1, true), "old game own: %s", t.query)
region_env = {}
t = region_ticket("a", "unranked", "us-west", false)
check(t.s.region_stage == "world" and t.n.region_lock == nil and not t.query:find("+properties.region:", 1, true), "old game world: %s", t.query)
`)
}

// open "only": every search worldwide. open "off": the server's clock
// clamps the stage (5 s of grace), a new search id restarts at own, and a
// match clears the clock.
func TestRegionOpenOnlyAndOff(t *testing.T) {
	h := newLuaHarness(t)
	h.run(t, regionMatchmaker)
	h.run(t, `
region_env = { IKEMEN_REGION_MATCHING = '{"open":"only"}' }
local t = region_ticket("a", "unranked", "us-west", true, "priority", "own")
check(t.s.region_stage == "world" and t.s.region_search == "open", "only: %s", t.s.region_stage)

region_env = { IKEMEN_REGION_MATCHING = '{"open":"off"}' }
local function at(stage, search, id)
    return region_ticket("a", "unranked", "us-west", true, search or "priority", stage, { region_search_id = id or "00000000000000aa" })
end
local start = now_ms
-- An OPEN player clamped to own: the server times the search.
t = at("world", "open")
check(t.s.region_stage == "own" and t.s.region_search == "priority", "off, OPEN at 0 s: %s %s", t.s.region_stage, t.s.region_search)
check(cache["ikemen_region_search:a"] ~= nil, "clock stored")
now_ms = start + 14999
check(at("near").s.region_stage == "own", "near at 14.999 s")
now_ms = start + 15000
check(at("near").s.region_stage == "near", "near at 15 s (5 s grace)")
check(at("world").s.region_stage == "near", "world at 15 s")
now_ms = start + 34999
check(at("world").s.region_stage == "near", "world at 34.999 s")
now_ms = start + 35000
check(at("world").s.region_stage == "world", "world at 35 s")
check(at("own").s.region_stage == "own", "a stage asked lower than allowed stays")
-- A new search id restarts at own.
check(at("world", "priority", "00000000000000bb").s.region_stage == "own", "new search id")
-- An id that is not 16 hex characters never keeps a clock.
now_ms = now_ms + 60000
check(at("world", "priority", "nothex").s.region_stage == "own", "bad id")
check(at("world", "priority", "nothex").s.region_stage == "own", "bad id again")
-- A match clears the clock: the same id starts over.
at("world", "priority", "00000000000000cc")
now_ms = now_ms + 40000
check(at("world", "priority", "00000000000000cc").s.region_stage == "world", "before the match")
rt_before.matchmaker_matched({ env = region_env }, {
    { presence = presence("a"), properties = { mode = "unranked", region = "us-west", region_stage = "world" } },
    { presence = presence("b"), properties = { mode = "unranked", region = "eu", region_stage = "world" } },
})
check(cache["ikemen_region_search:a"] == nil, "clock kept after the match")
check(at("world", "priority", "00000000000000cc").s.region_stage == "own", "after the match")
local logged = false
for _, line in ipairs(logs) do
    if line == "logger_info: ikemen matchmaker: pair regions us-west/eu stages world/world" then logged = true end
end
check(logged, "pair not logged")
-- open "off" with own_seconds 0 starts at the nearby regions.
region_env = { IKEMEN_REGION_MATCHING = '{"open":"off","own_seconds":0}' }
check(at("near", "priority", "00000000000000dd").s.region_stage == "near", "own 0")
-- allowed: the asked stage is trusted, an unknown one is own.
region_env = {}
check(at("world").s.region_stage == "world" and at("near").s.region_stage == "near" and at("bogus").s.region_stage == "own", "allowed")
`)
}

// Ranked: the level window and region priority apply together (the cases of
// src's TestRankedScopeMutual, in two regions and two stages).
func TestRegionRankedWithLevelWindow(t *testing.T) {
	type player struct {
		id     string
		elo    float64
		scope  string
		region string
		stage  string
	}
	var players []player
	for _, p := range []struct {
		id    string
		elo   float64
		scope string
	}{{"n1000", 1000, "near"}, {"n1150", 1150, "near"}, {"n1300", 1300, "near"}, {"o1000", 1000, "open"}, {"o1600", 1600, "open"}, {"o2400", 2400, "open"}} {
		for _, r := range []string{"us-west", "eu"} {
			for _, st := range []string{"own", "world"} {
				players = append(players, player{p.id + r + st, p.elo, p.scope, r, st})
			}
		}
	}
	h := newLuaHarness(t)
	h.run(t, regionMatchmaker)
	var b strings.Builder
	b.WriteString("local out = {}\n")
	for i, p := range players {
		fmt.Fprintf(&b, "elos[%q] = %v\nout[%d] = region_ticket(%q, 'ranked', %q, true, 'priority', %q, nil, %q)\n", p.id, p.elo, i+1, p.id, p.region, p.stage, p.scope)
	}
	b.WriteString("tickets_json = nk.json_encode(out)\n")
	h.run(t, b.String())
	var tickets []mmTicket
	if err := json.Unmarshal([]byte(luaGlobalString(t, h, "tickets_json")), &tickets); err != nil {
		t.Fatal(err)
	}
	window := func(p player) (float64, float64) {
		if p.scope == "open" {
			return 0, 1e9
		}
		return p.elo - 200, p.elo + 200
	}
	for i, p := range players {
		if !strings.Contains(tickets[i].Query, "+properties.ranked_gen:2") || !strings.Contains(tickets[i].Query, "+properties.elo:>=") {
			t.Fatalf("%s: ranked query lost its terms: %s", p.id, tickets[i].Query)
		}
		for j, q := range players {
			if i == j {
				continue
			}
			ab, ba := queryAccepts(t, tickets[i].Query, tickets[j]), queryAccepts(t, tickets[j].Query, tickets[i])
			plo, phi := window(p)
			qlo, qhi := window(q)
			level := q.elo >= plo && q.elo <= phi && p.elo >= qlo && p.elo <= qhi
			region := (p.stage == "world" || p.region == q.region) && (q.stage == "world" || p.region == q.region)
			if ab != ba || ab != (level && region) {
				t.Fatalf("%s and %s: %v / %v, want level %v and region %v", p.id, q.id, ab, ba, level, region)
			}
		}
	}
}

// Quick match keeps its rules clauses, an older game its -qm_rules clause,
// test AI its pool clauses; a failing region step leaves the ticket as sent.
func TestRegionKeepsOtherTerms(t *testing.T) {
	h := newLuaHarness(t)
	h.run(t, regionMatchmaker)
	h.run(t, `
local function has(q, s) return q:find(s, 1, true) ~= nil end
local envelope = { matchmaker_add = {
    query = "+properties.game:g +properties.mode:unranked +properties.qm_client:1 -properties.qm_rounds:<2 -properties.qm_rounds:>2 +properties.region:us-west",
    string_properties = { mode = "unranked", game = "g", region = "us-west", qm_client = "1", qm_rules = "1",
        region_client = "1", region_search = "priority", region_stage = "near", region_search_id = "0123456789abcdef" },
    numeric_properties = { qm_rounds = 2 } } }
local add = rt_before.MatchmakerAdd({ user_id = "u", env = {} }, envelope).matchmaker_add
check(has(add.query, "-properties.qm_rounds:<2 -properties.qm_rounds:>2") and add.numeric_properties.qm_rounds == 2, "qm rules lost: %s", add.query)
check(has(add.query, "-properties.region_is_eu:1") and add.string_properties.region_stage == "near", "region terms: %s", add.query)
-- An older game: -properties.qm_rules:1 stays.
envelope = { matchmaker_add = { query = "+properties.game:g +properties.mode:unranked +properties.region:us-west",
    string_properties = { mode = "unranked", game = "g", region = "us-west" }, numeric_properties = {} } }
add = rt_before.MatchmakerAdd({ user_id = "u", env = {} }, envelope).matchmaker_add
check(has(add.query, "-properties.qm_rules:1") and has(add.query, "-properties.region_no_us_west:1"), "older game: %s", add.query)
-- Test AI on: players keep -test_pool, testers +test_pool.
local env = { IKEMEN_TEST_AI_USERS = "tester" }
envelope = { matchmaker_add = { query = "+properties.game:g +properties.mode:unranked +properties.region:eu",
    string_properties = { mode = "unranked", game = "g", region = "eu", qm_client = "1", region_client = "1", region_stage = "own", region_search_id = "0123456789abcdef" }, numeric_properties = {} } }
add = rt_before.MatchmakerAdd({ user_id = "p", env = env }, envelope).matchmaker_add
check(has(add.query, "-properties.test_pool:1") and has(add.query, "+properties.region:eu"), "player with test AI on: %s", add.query)
envelope = { matchmaker_add = { query = "+properties.game:g +properties.mode:unranked",
    string_properties = { mode = "unranked", game = "g", region = "eu", qm_client = "1", test_ai_req = "4" }, numeric_properties = {} } }
add = rt_before.MatchmakerAdd({ user_id = "tester", env = env }, envelope).matchmaker_add
check(has(add.query, "+properties.test_pool:1") and add.string_properties.region_stage == "world", "tester: %s", add.query)

-- A failing region step: the ticket as the game sent it, and a warning.
local regions = require("ikemen_regions")
local plan = regions.plan
regions.plan = function() error("boom") end
envelope = { matchmaker_add = { query = "+properties.game:g +properties.mode:unranked +properties.region:us-west",
    string_properties = { mode = "unranked", game = "g", region = "us-west", qm_client = "1", region_client = "1", region_stage = "near", region_no_eu = "1" },
    numeric_properties = {} } }
logs = {}
add = rt_before.MatchmakerAdd({ user_id = "u", env = {} }, envelope).matchmaker_add
regions.plan = plan
check(add.query == "+properties.game:g +properties.mode:unranked +properties.region:us-west", "failed: %s", add.query)
check(add.string_properties.region_client == "1" and add.string_properties.region_no_eu == "1" and add.string_properties.region_stage == "near", "failed props changed")
check(table.concat(logs, "\n"):find("keeps the game's own region terms", 1, true), "no warning: %s", table.concat(logs, "\n"))
`)
}
