package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yuin/gopher-lua/parse"
)

// The scripts of the match settings (P2P host and quick match) parse.
func TestMatchSettingsScriptsParse(t *testing.T) {
	for _, path := range []string{
		"../external/script/lobby.lua", "../external/script/online.lua", "../external/script/main.lua",
		"../nakama/modules/ikemen_matchmaker.lua",
	} {
		f, err := os.Open(filepath.FromSlash(path))
		if err != nil {
			t.Fatal(err)
		}
		_, err = parse.Parse(f, path)
		f.Close()
		if err != nil {
			t.Errorf("%s: %v", path, err)
		}
	}
}

// The default screenpack has the match settings' texts: every item, both
// titles, the not-set lines and the values the screen shows.
func TestMatchSettingsMotifDefaults(t *testing.T) {
	li := defaultLobbyInfo(t)
	ms := li.MatchSettings
	for _, item := range []string{"rounds", "time", "life", "speed", "draws", "autoguard", "guardbreak", "dizzy", "redlife", "confirm", "back"} {
		if ms.Menu.Itemname[item] == "" {
			t.Errorf("matchsettings.menu.itemname.%s is missing", item)
		}
	}
	for _, mode := range []string{"host", "quickmatch"} {
		if ms.Title.Text[mode] == "" {
			t.Errorf("matchsettings.title.text.%s is missing", mode)
		}
	}
	for _, key := range []string{"default", "any", "rounds", "speed"} {
		if ms.Info.Text[key] == "" {
			t.Errorf("matchsettings.info.text.%s is missing", key)
		}
	}
	for _, key := range []string{"on", "off", "life", "normal", "slow", "fast", "draws", "defaultvalue", "default", "any", "infinite", "time", "rounds"} {
		if li.Valuename[key] == "" {
			t.Errorf("valuename.%s is missing", key)
		}
	}
}

// The screen's rules: cycling through not set and the choices, values from
// elsewhere, the shown texts, the saved choices and the screen turned off.
func TestMatchSettingsLua(t *testing.T) {
	runLobbyLua(t, `
motif.lobby_info.valuename = {on = 'ON', off = 'OFF', life = '%d%%', normal = 'NORMAL', slow = 'SLOW %d', fast = 'FAST %d',
	draws = '%d', rounds = '%d', time = '%d SEC', infinite = 'NO LIMIT', default = 'DEFAULT', defaultvalue = 'DEFAULT (%s)', any = 'ANY'}

-- Not set, then each choice, then not set again; and backwards.
local r = {}
for _, want in ipairs({1, 2, 3, 4, 5, 'nil', 1}) do
	check(lobby.f_cycleRule(r, 'rounds', 1), 'cycle')
	check(tostring(r.rounds) == tostring(want), 'rounds forward: ' .. tostring(r.rounds) .. ', want ' .. tostring(want))
end
r = {}
lobby.f_cycleRule(r, 'auto_guard', -1)
check(r.auto_guard == true, 'auto guard backward from not set: ' .. tostring(r.auto_guard))
lobby.f_cycleRule(r, 'auto_guard', -1)
check(r.auto_guard == false, 'auto guard backward: ' .. tostring(r.auto_guard))
lobby.f_cycleRule(r, 'auto_guard', -1)
check(r.auto_guard == nil, 'auto guard back to not set')
-- No time limit (-1) is a choice like the others.
r = {time = 99}
lobby.f_cycleRule(r, 'time', 1)
check(r.time == -1, 'time after 99: ' .. tostring(r.time))
-- A value that is no choice (the command line, a save): to its neighbours.
r = {life = 110}
lobby.f_cycleRule(r, 'life', 1)
check(r.life == 125, 'life up from 110: ' .. tostring(r.life))
r = {life = 110}
lobby.f_cycleRule(r, 'life', -1)
check(r.life == 100, 'life down from 110: ' .. tostring(r.life))
r = {rounds = 9}
lobby.f_cycleRule(r, 'rounds', 1)
check(r.rounds == nil, 'rounds up from 9: ' .. tostring(r.rounds))
check(not lobby.f_cycleRule(r, 'nothing', 1), 'an unknown rule cycled')

-- Texts.
check(lobby.f_ruleText('life', 150) == '150%', 'life text ' .. lobby.f_ruleText('life', 150))
check(lobby.f_ruleText('time', -1) == 'NO LIMIT' and lobby.f_ruleText('time', 60) == '60 SEC', 'time text')
check(lobby.f_ruleText('game_speed', 0) == 'NORMAL' and lobby.f_ruleText('game_speed', -2) == 'SLOW 2' and lobby.f_ruleText('game_speed', 3) == 'FAST 3', 'speed text')
check(lobby.f_ruleText('dizzy', true) == 'ON' and lobby.f_ruleText('dizzy', false) == 'OFF', 'on/off text')
check(lobby.f_ruleText('rounds', 2) == '2' and lobby.f_ruleText('max_draw_games', 1) == '1', 'number text')

-- Only rules, with values of their kind, are kept.
local c = lobby.f_cleanRules({rounds = 2, dizzy = 'yes', red_life = false, cheat = 1, life = true})
check(c.rounds == 2 and c.red_life == false and c.dizzy == nil and c.cheat == nil and c.life == nil, 'clean rules')

-- The last choices, by mode, saved in the lobby's prefs file.
saved = nil
jsonEncode = function(t, path) saved = {t = t, path = path} end
lobby.f_saveMatchRules('host', {rounds = 3, auto_guard = true, junk = 1})
check(saved ~= nil and saved.path == 'save/lobby.json' and saved.t.match_rules.host.rounds == 3 and saved.t.match_rules.host.junk == nil, 'saved')
local back = lobby.f_lastMatchRules('host')
check(back.rounds == 3 and back.auto_guard == true, 'host choices back')
check(next(lobby.f_lastMatchRules('quickmatch')) == nil, 'quick match choices empty')

-- A -menu start skips the screen: its last choices apply.
motif.lobby_info.settings = {menu = {}}
motif.lobby_info.matchsettings = {menu = {itemname = {rounds = 'ROUNDS', matching = 'MATCHING', confirm = 'START'}}}
lobby.f_saveMatchRules('quickmatch', {rounds = 1, time = 30, life = 50, game_speed = 3})
lobby.f_saveRankedMatching('open')
local qm = lobby.f_savedMatchSettings('quickmatch')
check(qm.rounds == 1 and qm.time == 30 and qm.life == 50 and qm.game_speed == 3, 'saved quick match rules')
check(lobby.f_savedMatchSettings('host').rounds == 3, 'saved host rules')
check(lobby.f_savedMatchSettings('ranked').matching == 'open', 'saved ranked matching')

-- A screenpack without the confirm item has no screen: no rules at once.
motif.lobby_info.matchsettings = {menu = {itemname = {rounds = 'ROUNDS'}}}
check(not lobby.f_matchSettingsShown(), 'shown without confirm')
local none = lobby.f_matchSettings('host')
check(type(none) == 'table' and next(none) == nil, 'screen off: rules')
none = lobby.f_savedMatchSettings('quickmatch')
check(type(none) == 'table' and next(none) == nil, 'screen off: saved rules')
check(lobby.f_savedMatchSettings('ranked').matching == 'near', 'screen off: ranked matching')
motif.lobby_info.matchsettings.menu.itemname.confirm = 'START'
check(lobby.f_matchSettingsShown(), 'not shown with confirm')

-- Items the screenpack hides (an empty itemname: no name) send no saved
-- value: a quick match plays Any there, a host its own options.
motif.lobby_info.matchsettings = {menu = {
	itemname = {rounds = 'ROUNDS', time = 'TIME LIMIT', matching = 'MATCHING', confirm = 'START', back = 'BACK'},
	itemname_order = {'matching', 'rounds', 'time', 'life', 'speed', 'confirm', 'back'}}}
lobby.f_saveMatchRules('quickmatch', {rounds = 1, time = 30, life = 50, game_speed = 3, dizzy = true})
qm = lobby.f_savedMatchSettings('quickmatch')
check(qm.rounds == 1 and qm.time == 30, 'shown rules kept')
check(qm.life == nil and qm.game_speed == nil and qm.dizzy == nil, 'hidden rules sent: life ' .. tostring(qm.life) .. ', speed ' .. tostring(qm.game_speed) .. ', dizzy ' .. tostring(qm.dizzy))
check(lobby.f_lastMatchRules('quickmatch').life == 50, 'the save itself is kept (the item may come back)')
local shown = lobby.f_shownMatchRules({rounds = 2, red_life = false})
check(shown.rounds == 2 and shown.red_life == nil, 'red life hidden by its missing name')
`)
}

// Unranked tickets keep the player's quick match rules (the qm_* properties
// and their query clauses) through the matchmaker hook; ranked tickets lose
// them, the server's rules apply.
func TestMatchmakerKeepsQuickMatchRules(t *testing.T) {
	m := loadRelayLua(t)
	m.run(t, matchmakerLua)
	m.run(t, `
local function qmTicket(mode)
	local envelope = { matchmaker_add = {
		query = "+properties.game:g +properties.mode:" .. mode .. " +properties.qm_client:1 -properties.qm_rounds:<2 -properties.qm_rounds:>2 -properties.qm_time:<-1 -properties.qm_time:>-1",
		string_properties = { mode = mode, game = "g", build = "b", qm_client = "1", qm_rules = "1", ranked_client = "2" },
		numeric_properties = { elo_range = 100, qm_rounds = 2, qm_time = -1 } } }
	return hooks.MatchmakerAdd({ user_id = "u", env = {} }, envelope).matchmaker_add
end
local add = qmTicket("unranked")
check(add.numeric_properties.qm_rounds == 2 and add.numeric_properties.qm_time == -1 and add.string_properties.qm_client == "1",
	"unranked properties lost")
-- The region terms (ikemen_regions.lua) are ANDed with the rules.
local function without_regions(q) return (q:gsub(" [%+%-]?properties%.region[%w_]*:%S*", "")) end
check(without_regions(add.query) == "+properties.game:g +properties.mode:unranked +properties.qm_client:1 -properties.qm_rounds:<2 -properties.qm_rounds:>2 -properties.qm_time:<-1 -properties.qm_time:>-1",
	"unranked query: %s", add.query)
check(add.query:find("-properties.region_no_custom:1", 1, true), "unranked query without region terms: %s", add.query)
check(add.string_properties.ranked_best_of == "3", "casual ranked_* defaults: %s", tostring(add.string_properties.ranked_best_of))

-- An older game's ticket (no qm_client): kept away from tickets with rules.
local envelope = { matchmaker_add = { query = "+properties.game:g +properties.mode:unranked",
	string_properties = { mode = "unranked", game = "g" }, numeric_properties = { elo_range = 100 } } }
local old = hooks.MatchmakerAdd({ user_id = "u", env = {} }, envelope).matchmaker_add
check(without_regions(old.query) == "+properties.game:g +properties.mode:unranked -properties.qm_rules:1", "older game's query: %s", old.query)

add = qmTicket("ranked")
check(add.numeric_properties.qm_rounds == nil and add.numeric_properties.qm_time == nil and add.string_properties.qm_client == nil and add.string_properties.qm_rules == nil,
	"ranked ticket kept quick match properties")
check(not add.query:find("qm_"), "ranked query: %s", add.query)
check(add.query:find("+properties.ranked_gen:2", 1, true) and add.query:find("+properties.elo:>=", 1, true), "ranked query: %s", add.query)
`)
}

// The docs describe the screen, its keys and the ticket properties.
func TestMatchSettingsDocumented(t *testing.T) {
	for path, want := range map[string]string{
		"../README.md":                  "quick-match-rules",
		"../nakama/README.md":           "-properties.qm_rules:1",
		"../nakama/lobby-screenpack.md": "matchsettings.menu.itemname.confirm",
	} {
		b, err := os.ReadFile(filepath.FromSlash(path))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(b), want) {
			t.Errorf("%s does not mention %s", path, want)
		}
	}
}

// The REGION item (MY REGION FIRST / OPEN): on the quick match and ranked
// screens, never the host's; kept per mode in save/lobby.json; a hidden
// item searches MY REGION FIRST whatever was saved; the choice comes back
// as the second value of f_matchSettings and f_savedMatchSettings, apart
// from the rules.
func TestRegionMatchSettingsLua(t *testing.T) {
	runLobbyLua(t, `
saved = nil
jsonEncode = function(t, path) saved = {t = t, path = path} end
local function join(t) return table.concat(t, ',') end

-- Item order.
local order = {'matching', 'region', 'rounds', 'time', 'confirm', 'back'}
check(join(lobby.f_matchSettingsOrder('ranked', order)) == 'matching,region,confirm,back', 'ranked: ' .. join(lobby.f_matchSettingsOrder('ranked', order)))
check(join(lobby.f_matchSettingsOrder('quickmatch', order)) == 'region,rounds,time,confirm,back', 'quick match: ' .. join(lobby.f_matchSettingsOrder('quickmatch', order)))
check(join(lobby.f_matchSettingsOrder('host', order)) == 'rounds,time,confirm,back', 'host: ' .. join(lobby.f_matchSettingsOrder('host', order)))

-- Saved per mode; anything but open is priority.
check(lobby.f_lastRegionSearch('quickmatch') == 'priority' and lobby.f_lastRegionSearch('ranked') == 'priority', 'defaults')
lobby.f_saveRegionSearch('ranked', 'open')
check(saved.path == 'save/lobby.json' and saved.t.region_search.ranked == 'open', 'ranked saved')
check(lobby.f_lastRegionSearch('ranked') == 'open' and lobby.f_lastRegionSearch('quickmatch') == 'priority', 'per mode')
lobby.f_saveRegionSearch('quickmatch', 'worldwide')
check(saved.t.region_search.quickmatch == 'priority', 'unknown saved as priority')
lobby.f_saveRegionSearch('quickmatch', 'open')

-- The ranked screen exists with only the region item.
motif.lobby_info.settings = {menu = {}}
motif.lobby_info.matchsettings = {menu = {itemname = {region = 'REGION', confirm = 'START', back = 'BACK'}}}
check(lobby.f_matchSettingsShown('ranked'), 'ranked screen with only region')

-- Shown: the saved choice, as the second value (rules stay rules only).
motif.lobby_info.matchsettings = {menu = {itemname = {region = 'REGION', matching = 'MATCHING', rounds = 'ROUNDS', confirm = 'START'},
	itemname_order = {'matching', 'region', 'rounds', 'confirm'}}}
local rules, search = lobby.f_savedMatchSettings('quickmatch')
check(search.region == 'open' and rules.region == nil and rules.search == nil, 'quick match saved: ' .. tostring(search.region))
rules, search = lobby.f_savedMatchSettings('ranked')
check(search.region == 'open' and rules.matching ~= nil and rules.region == nil, 'ranked saved')
check(lobby.f_regionSearch('ranked') == 'open', 'regionSearch')
local _, hs = lobby.f_savedMatchSettings('host')
check(hs.region == 'priority', 'host search')

-- Hidden (empty item name, which leaves it out): priority, the save kept.
motif.lobby_info.matchsettings = {menu = {itemname = {matching = 'MATCHING', rounds = 'ROUNDS', confirm = 'START'},
	itemname_order = {'matching', 'region', 'rounds', 'confirm'}}}
rules, search = lobby.f_savedMatchSettings('quickmatch')
check(search.region == 'priority', 'hidden item sent its saved value')
_, search = lobby.f_savedMatchSettings('ranked')
check(search.region == 'priority' and lobby.f_regionSearch('ranked') == 'priority', 'hidden ranked')
check(lobby.f_lastRegionSearch('ranked') == 'open', 'hidden item lost the save')

-- No screen at all: priority.
motif.lobby_info.matchsettings = {menu = {itemname = {region = 'REGION'}}}
rules, search = lobby.f_matchSettings('quickmatch')
check(type(rules) == 'table' and next(rules) == nil and search.region == 'priority', 'no screen')
rules, search = lobby.f_savedMatchSettings('ranked')
check(rules.matching == 'near' and search.region == 'priority', 'no screen, ranked')
`)
}

// The default screenpack has the REGION item, its info text and values;
// online.lua passes the choice to every search, and -nakama-match none
// (MY REGION FIRST).
func TestRegionMatchSettingsDefaultsAndCallers(t *testing.T) {
	li := defaultLobbyInfo(t)
	ms := li.MatchSettings
	if ms.Menu.Itemname["region"] != "REGION" || !strings.HasSuffix(ms.Info.Text["region"], "OPEN searches worldwide from the start.") {
		t.Errorf("region item %q, info %q", ms.Menu.Itemname["region"], ms.Info.Text["region"])
	}
	if li.Valuename["regionpriority"] != "MY REGION FIRST" || li.Valuename["regionopen"] != "OPEN" || li.Valuename["open"] == "" {
		t.Errorf("values %q %q (open %q)", li.Valuename["regionpriority"], li.Valuename["regionopen"], li.Valuename["open"])
	}
	online := mustRead(t, "../external/script/online.lua")
	if strings.Count(online, "region_search = region") != 3 {
		t.Error("online.f_findMatch does not pass region_search in every matchmake call")
	}
	if !strings.Contains(online, "rules, search = lobby.f_savedMatchSettings(settings)") || !strings.Contains(online, "rules, search = lobby.f_matchSettings(settings)") {
		t.Error("online.f_menuMatch does not take the search")
	}
	main := mustRead(t, "../external/script/main.lua")
	if !strings.Contains(main, "online.f_connect(flags['-nakama-match'], false, flagRules())") {
		t.Error("-nakama-match passes a region choice")
	}
	for _, doc := range []string{"../nakama/lobby-screenpack.md"} {
		text := mustRead(t, doc)
		for _, want := range []string{"`region`", "regionpriority", "region_search"} {
			if !strings.Contains(text, want) {
				t.Errorf("%s lacks %s", doc, want)
			}
		}
	}
}
