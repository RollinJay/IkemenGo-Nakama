package main

// Ranked matching scope (nakama/modules/ikemen_matchmaker.lua, the game's
// ticket and its screen), run with gopher-lua and the stand-in for Nakama's
// runtime module of nakama_relay_lua_test.go.
//
// Scope: a ranked ticket says elo_scope "near" or "open"; the server makes
// its Elo window (near: the game's elo_range, open: no limit unless the
// game turns it off; no scope: the ticket's own elo_range, as for older
// games) and a query that is mutual, so that Nakama pairs two tickets only
// when each one's Elo is in the other's window, whichever ticket's query
// it checks.

import (
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func mustRead(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.FromSlash(path))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// scopeLua loads the matchmaker with ratings by user id (elos) and a small
// evaluator of the Elo clauses of a query against another ticket's numeric
// properties, as Nakama's matchmaker would check them.
const scopeLua = `
elos = {}
package.loaded["ikemen_rating"] = { read_rating = function(user_id) return { rating = elos[user_id] or 1000 } end }
nk = require("nakama")
nk.storage_write = function() end
require("ikemen_matchmaker")

function ranked_ticket(user_id, scope, elo_range)
    local props = { mode = "ranked", game = "g", build = "b", ranked_client = "2", elo_scope = scope }
    local envelope = { matchmaker_add = { query = "+properties.game:g +properties.mode:ranked",
        string_properties = props, numeric_properties = { elo = 5000, elo_range = elo_range or 100 } } }
    return hooks.MatchmakerAdd({ user_id = user_id, env = {} }, envelope).matchmaker_add
end

-- True when the numeric clauses of ticket a's query accept ticket b.
function accepts(a, b)
    local n = b.numeric_properties
    for sign, key, op, value in a.query:gmatch("([%+%-])properties%.([%w_]+):([<>]=?)(%-?%d+)") do
        local v = n[key]
        value = tonumber(value)
        local hit = false
        if v ~= nil then
            if op == ">=" then hit = v >= value
            elseif op == "<=" then hit = v <= value
            elseif op == ">" then hit = v > value
            elseif op == "<" then hit = v < value end
        end
        if sign == "+" and not hit then return false end
        if sign == "-" and hit then return false end
    end
    return true
end
`

func TestRankedScopeWindows(t *testing.T) {
	m := loadRelayLua(t)
	m.run(t, scopeLua)
	m.run(t, `
elos.a = 1000

-- Near: the game's window (200 by default), whatever elo_range the ticket
-- asks for; the client's elo is replaced.
local add = ranked_ticket("a", "near", 10)
local n = add.numeric_properties
check(n.elo == 1000 and n.elo_range == 200 and n.elo_lo == 800 and n.elo_hi == 1200, "near: %s", nk.json_encode(n))
check(add.string_properties.elo_scope == "near", "near scope: %s", tostring(add.string_properties.elo_scope))
check(add.query:find("+properties.elo:>=800 +properties.elo:<=1200 -properties.elo_lo:>1000 -properties.elo_hi:<1000", 1, true),
    "near query: %s", add.query)

-- Open: no level limit.
add = ranked_ticket("a", "open")
n = add.numeric_properties
check(n.elo_range == -1 and n.elo_lo == 0 and n.elo_hi == 1000000000 and add.string_properties.elo_scope == "open", "open: %s", nk.json_encode(n))
check(add.query:find("+properties.elo:>=0 +properties.elo:<=1000000000 -properties.elo_lo:>1000 -properties.elo_hi:<1000", 1, true),
    "open query: %s", add.query)

-- An older game (no scope): its own elo_range, clamped, as before.
add = ranked_ticket("a", nil, 100)
n = add.numeric_properties
check(n.elo_range == 100 and n.elo_lo == 900 and n.elo_hi == 1100 and add.string_properties.elo_scope == nil, "older game: %s", nk.json_encode(n))
check(add.query:find("+properties.elo:>=900", 1, true), "older query: %s", add.query)
add = ranked_ticket("a", nil, 5000)
check(add.numeric_properties.elo_range == 1000 and add.numeric_properties.elo_lo == 0, "older game clamped: %s", nk.json_encode(add.numeric_properties))

-- A scope this server does not know: near.
add = ranked_ticket("a", "everyone")
check(add.string_properties.elo_scope == "near" and add.numeric_properties.elo_range == 200, "unknown scope")

-- A window never goes below 0 (the query has no negative numbers).
elos.low = 50
add = ranked_ticket("low", "near")
check(add.numeric_properties.elo_lo == 0 and add.numeric_properties.elo_hi == 250, "low: %s", nk.json_encode(add.numeric_properties))
elos.neg = -30
add = ranked_ticket("neg", "near")
check(add.numeric_properties.elo == 0 and add.numeric_properties.elo_lo == 0, "negative Elo: %s", nk.json_encode(add.numeric_properties))
check(not add.query:find(":[<>]=?%-"), "negative number in the query: %s", add.query)
`)
}

// Whichever ticket's query Nakama checks, two tickets are paired only when
// each one's Elo is in the other's window: a near player never meets a
// player outside their window, also when an open player's ticket is the
// one checked; two open players always meet.
func TestRankedScopeMutual(t *testing.T) {
	m := loadRelayLua(t)
	m.run(t, scopeLua)
	m.run(t, `
local players = {
    { id = "n1000", elo = 1000, scope = "near" },
    { id = "n1150", elo = 1150, scope = "near" },
    { id = "n1300", elo = 1300, scope = "near" },
    { id = "n1600", elo = 1600, scope = "near" },
    { id = "o1000", elo = 1000, scope = "open" },
    { id = "o1600", elo = 1600, scope = "open" },
    { id = "o2400", elo = 2400, scope = "open" },
    { id = "old1050", elo = 1050, scope = nil, range = 100 },
}
local tickets = {}
for _, p in ipairs(players) do
    elos[p.id] = p.elo
    tickets[p.id] = ranked_ticket(p.id, p.scope, p.range)
end
local function window(p)
    if p.scope == "open" then return 0, 1e9 end
    local r = p.range or 200
    return p.elo - r, p.elo + r
end
for _, p in ipairs(players) do
    for _, q in ipairs(players) do
        if p ~= q then
            local ab = accepts(tickets[p.id], tickets[q.id])
            local ba = accepts(tickets[q.id], tickets[p.id])
            check(ab == ba, "%s's query %s %s, %s's query %s %s", p.id, ab and "accepts" or "refuses", q.id, q.id, ba and "accepts" or "refuses", p.id)
            local plo, phi = window(p)
            local qlo, qhi = window(q)
            local want = q.elo >= plo and q.elo <= phi and p.elo >= qlo and p.elo <= qhi
            check(ab == want, "%s and %s: paired %s, want %s", p.id, q.id, tostring(ab), tostring(want))
        end
    end
end
-- The cases the rule is for, said plainly.
check(not accepts(tickets.o1600, tickets.n1000), "an open player's query took a near player outside the near window")
check(accepts(tickets.o1600, tickets.o1000) and accepts(tickets.o1000, tickets.o2400), "two open players did not meet")
check(accepts(tickets.n1000, tickets.o1000) and accepts(tickets.o1000, tickets.n1150), "open and near players within the window did not meet")
check(accepts(tickets.n1000, tickets.n1150) and not accepts(tickets.n1000, tickets.n1300), "near window")
check(accepts(tickets.old1050, tickets.n1000) and not accepts(tickets.old1050, tickets.n1300), "an older game's window")
`)
}

// A game whose config turns open matching off searches near; its own
// elo_range replaces the default.
func TestRankedScopeConfig(t *testing.T) {
	m := loadRelayLua(t)
	b := strings.Replace(mustRead(t, "../nakama/modules/ikemen_matchmaker.lua"),
		"local GAME_CONFIG = {\n", "local GAME_CONFIG = {\n    [\"closed\"] = { elo_range = 50, open_matching = false },\n", 1)
	m.run(t, `package.preload["ikemen_matchmaker"] = function() `+"\n"+b+"\nend")
	m.run(t, scopeLua)
	m.run(t, `
elos.a = 1000
local function ticket(game, scope)
    local envelope = { matchmaker_add = { query = "", string_properties = { mode = "ranked", game = game, ranked_client = "2", elo_scope = scope },
        numeric_properties = { elo_range = 100 } } }
    return hooks.MatchmakerAdd({ user_id = "a", env = {} }, envelope).matchmaker_add
end
local add = ticket("closed", "open")
check(add.string_properties.elo_scope == "near" and add.numeric_properties.elo_lo == 950 and add.numeric_properties.elo_hi == 1050,
    "open matching off: %s %s", tostring(add.string_properties.elo_scope), nk.json_encode(add.numeric_properties))
add = ticket("closed", "near")
check(add.numeric_properties.elo_range == 50, "game's near window: %s", nk.json_encode(add.numeric_properties))
-- An older game on that game keeps its own window, clamped by the default
-- max_elo_range the entry leaves out.
add = ticket("closed", nil)
check(add.numeric_properties.elo_range == 100, "older game: %s", nk.json_encode(add.numeric_properties))
add = ticket("other", "open")
check(add.string_properties.elo_scope == "open", "another game: open")
`)
}

// A ranked ticket carries the player's matching scope in elo_scope, not in
// its query, and keeps its elo_range for an older server; an unranked
// ticket and a ranked one without a scope carry none.
func TestMatchmakeTicketRankedScope(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	n := &NakamaClient{conn: a, writeQueue: make(chan []byte, 1), closed: make(chan struct{})}
	for _, c := range []struct {
		mode, scope, want string
	}{
		{"ranked", "open", "open"},
		{"ranked", "near", "near"},
		{"ranked", " OPEN ", "open"},
		{"ranked", "everyone", ""},
		{"ranked", "", ""},
		{"unranked", "open", ""},
	} {
		if err := n.Matchmake(NakamaMatchmakerRequest{Mode: c.mode, Game: "g", GameBuild: "b", EloRange: 100, RankedScope: c.scope}); err != nil {
			t.Fatal(err)
		}
		query, str, num := readMatchmakerAdd(t, n)
		if str["elo_scope"] != c.want || strings.Contains(query, "elo_scope") || num["elo_range"] != 100 {
			t.Errorf("%s %q: elo_scope %q, query %q, elo_range %v", c.mode, c.scope, str["elo_scope"], query, num["elo_range"])
		}
	}
}

// The ranked search's screen: the scope kept in save/lobby.json, the items
// it shows (the matching item first, wherever the screenpack put it), and
// no screen without the matching item or the confirm item (near).
func TestRankedMatchSettingsLua(t *testing.T) {
	runLobbyLua(t, `
saved = nil
jsonEncode = function(t, path) saved = {t = t, path = path} end
check(lobby.f_lastRankedMatching() == 'near', 'default scope')
lobby.f_saveRankedMatching('open')
check(saved.path == 'save/lobby.json' and saved.t.ranked_matching == 'open' and lobby.f_lastRankedMatching() == 'open', 'open saved')
lobby.f_saveRankedMatching('anything')
check(lobby.f_lastRankedMatching() == 'near', 'unknown saved as near')

local order = {'rounds', 'time', 'confirm', 'back', 'matching'}
local function join(t) return table.concat(t, ',') end
check(join(lobby.f_matchSettingsOrder('ranked', order)) == 'matching,region,confirm,back', 'ranked items: ' .. join(lobby.f_matchSettingsOrder('ranked', order)))
check(join(lobby.f_matchSettingsOrder('quickmatch', order)) == 'rounds,time,confirm,back', 'quick match items')
check(join(lobby.f_matchSettingsOrder('host', order)) == 'rounds,time,confirm,back', 'host items')

motif.lobby_info.settings = {menu = {}}
motif.lobby_info.matchsettings = {menu = {itemname = {confirm = 'START', back = 'BACK'}}}
check(lobby.f_matchSettingsShown('host') and not lobby.f_matchSettingsShown('ranked'), 'ranked shown without the matching item')
local r, search = lobby.f_matchSettings('ranked')
check(type(r) == 'table' and r.matching == 'near' and search.region == 'priority', 'no ranked screen: near, my region first')
motif.lobby_info.matchsettings = {menu = {itemname = {matching = 'MATCHING', back = 'BACK'}}}
check(not lobby.f_matchSettingsShown('ranked'), 'ranked shown without confirm')
motif.lobby_info.matchsettings = {menu = {itemname = {matching = 'MATCHING', confirm = 'START'}}}
check(lobby.f_matchSettingsShown('ranked'), 'ranked not shown with both items')
`)
}

// The default screenpack has the ranked screen's texts.
func TestRankedMatchSettingsMotifDefaults(t *testing.T) {
	li := defaultLobbyInfo(t)
	ms := li.MatchSettings
	if ms.Menu.Itemname["matching"] == "" || ms.Title.Text["ranked"] == "" || ms.Info.Text["matching"] == "" {
		t.Errorf("matching item %q, ranked title %q, info %q", ms.Menu.Itemname["matching"], ms.Title.Text["ranked"], ms.Info.Text["matching"])
	}
	// A ";" in a text starts an INI comment: the whole line must arrive.
	if !strings.HasSuffix(ms.Info.Text["matching"], "Upsets earn big gains.") {
		t.Errorf("info.text.matching cut short: %q", ms.Info.Text["matching"])
	}
	if li.Valuename["matchnear"] == "" || li.Valuename["matchopen"] == "" {
		t.Errorf("valuename.matchnear %q, matchopen %q", li.Valuename["matchnear"], li.Valuename["matchopen"])
	}
}
