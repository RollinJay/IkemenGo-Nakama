package ikemenmodules

// Region priority (ikemen_regions.lua): the region table, the server
// runner's IKEMEN_REGION_MATCHING, the region terms the server writes into
// tickets and the ikemen_region_info RPC.

import (
	"encoding/json"
	"strings"
	"testing"

	lua "github.com/yuin/gopher-lua"

	"github.com/ikemen-engine/Ikemen-GO/nakama/hostproto"
)

func luaGlobalString(t *testing.T, h *luaHarness, name string) string {
	t.Helper()
	v, ok := h.l.GetGlobal(name).(lua.LString)
	if !ok {
		t.Fatalf("%s is not a string: %v", name, h.l.GetGlobal(name))
	}
	return string(v)
}

// The Lua copy of the region table equals hostproto.Regions, and so do its
// nearby regions and keys.
func TestRegionsLuaTableEqualsGo(t *testing.T) {
	h := newLuaHarness(t)
	h.run(t, `
local regions = require("ikemen_regions")
local out = {}
for i, r in ipairs(regions.REGIONS) do
    out[i] = { id = r.id, label = r.label, neighbours = r.neighbours, nearby = regions.nearby(r.id),
        key = regions.key(r.id), group = regions.group(r.id), found = regions.find(r.id) ~= nil }
end
table_json = nk.json_encode(out)
check(#regions.nearby("mars") == 0 and regions.group("mars") == "custom" and regions.group("") == "custom", "custom region")
check(regions.label("mars") == "" and regions.find("mars") == nil, "custom label")
`)
	var got []struct {
		ID, Label, Key, Group string
		Neighbours, Nearby    []string
		Found                 bool
	}
	if err := json.Unmarshal([]byte(luaGlobalString(t, h, "table_json")), &got); err != nil {
		t.Fatal(err)
	}
	if len(got) != len(hostproto.Regions) {
		t.Fatalf("Lua table has %d regions, hostproto %d", len(got), len(hostproto.Regions))
	}
	for i, r := range hostproto.Regions {
		g := got[i]
		if g.ID != r.ID || g.Label != r.Label || strings.Join(g.Neighbours, ",") != strings.Join(r.Neighbours, ",") {
			t.Errorf("row %d: Lua %s %q %v, Go %s %q %v", i, g.ID, g.Label, g.Neighbours, r.ID, r.Label, r.Neighbours)
		}
		if strings.Join(g.Nearby, ",") != strings.Join(hostproto.NearbyRegions(r.ID), ",") {
			t.Errorf("%s: Lua nearby %v, Go %v", r.ID, g.Nearby, hostproto.NearbyRegions(r.ID))
		}
		if g.Key != hostproto.RegionKey(r.ID) || g.Group != g.Key || !g.Found {
			t.Errorf("%s: key %q group %q found %v", r.ID, g.Key, g.Group, g.Found)
		}
	}
}

// region_lock codes: the same in Lua as the formula says, and no two table
// regions share one.
func TestRegionCodes(t *testing.T) {
	h := newLuaHarness(t)
	h.run(t, `
local regions = require("ikemen_regions")
local seen = {}
for _, r in ipairs(regions.REGIONS) do
    local c = regions.code(r.id)
    check(c == math.floor(c) and c >= 1 and c <= 16777213, "code of %s: %s", r.id, tostring(c))
    check(seen[c] == nil, "codes collide: %s and %s", tostring(seen[c]), r.id)
    seen[c] = r.id
end
check(regions.code("") == 8, "code of an empty region: %s", tostring(regions.code("")))
codes = nk.json_encode({ us_west = regions.code("us-west"), long = regions.code("abcdefghijklmnop") })
`)
	code := func(id string) int64 {
		h := int64(7)
		for i := 0; i < len(id); i++ {
			h = (h*31 + int64(id[i])) % 16777213
		}
		return h + 1
	}
	var got map[string]int64
	if err := json.Unmarshal([]byte(luaGlobalString(t, h, "codes")), &got); err != nil {
		t.Fatal(err)
	}
	if got["us_west"] != code("us-west") || got["long"] != code("abcdefghijklmnop") {
		t.Errorf("Lua codes %v, Go us-west %d long %d", got, code("us-west"), code("abcdefghijklmnop"))
	}
}

func TestRegionSettingsParse(t *testing.T) {
	h := newLuaHarness(t)
	h.run(t, `
local regions = require("ikemen_regions")
local function same(s, own, near, open, old)
    return s.own_seconds == own and s.nearby_seconds == near and s.open == open and s.old_games == old
end
local function text(s) return nk.json_encode(s) end

-- Unset or empty: the defaults, no problems.
for _, v in ipairs({ false, "" }) do
    local s, problems = regions.parse(v or nil)
    check(same(s, 20, 20, "allowed", "open") and #problems == 0, "unset: %s %d", text(s), #problems)
end
-- A full valid value.
local s, problems = regions.parse('{"own_seconds":10,"nearby_seconds":0,"open":"off","old_games":"region"}')
check(same(s, 10, 0, "off", "region") and #problems == 0, "valid: %s %s", text(s), table.concat(problems, "; "))
-- Numbers floored and clamped, with a warning each.
s, problems = regions.parse('{"own_seconds":12.7,"nearby_seconds":999}')
check(same(s, 12, 300, "allowed", "open") and #problems == 2, "clamped: %s %s", text(s), table.concat(problems, "; "))
s, problems = regions.parse('{"own_seconds":-5}')
check(s.own_seconds == 0 and #problems == 1, "negative: %s", text(s))
-- Wrong types, unknown fields, unknown values: that field's default.
s, problems = regions.parse('{"own_seconds":"30","open":"sometimes","old_games":true,"neighbours":{}}')
check(same(s, 20, 20, "allowed", "open") and #problems == 4, "bad fields: %s %s", text(s), table.concat(problems, "; "))
check(table.concat(problems, "; "):find("unknown field neighbours", 1, true), "unknown field named: %s", table.concat(problems, "; "))
-- Not JSON, or not an object: the defaults.
for _, v in ipairs({ "{", "[1,2]", "7", '"x"' }) do
    s, problems = regions.parse(v)
    check(same(s, 20, 20, "allowed", "open") and #problems == 1, "not an object %s: %s", v, text(s))
end
-- settings() caches by text.
local a = regions.settings({ env = { IKEMEN_REGION_MATCHING = '{"own_seconds":5}' } })
check(a.own_seconds == 5, "settings: %s", text(a))
check(regions.settings({ env = { IKEMEN_REGION_MATCHING = '{"own_seconds":5}' } }) == a, "settings not cached")
check(regions.settings({ env = {} }).own_seconds == 20 and regions.settings(nil).own_seconds == 20, "settings without a value")

-- The log's description.
check(regions.describe(regions.parse("")) == "own region 20 s, then nearby 20 s, then worldwide; OPEN allowed; older games meet anyone",
    "describe defaults: %s", regions.describe(regions.parse("")))
check(regions.describe(regions.parse('{"own_seconds":0,"open":"off","old_games":"region"}')) ==
    "own and nearby regions 20 s, then worldwide; OPEN off (the server times every search); older games stay in their own region",
    "describe: %s", regions.describe(regions.parse('{"own_seconds":0,"open":"off","old_games":"region"}')))
check(regions.describe(regions.parse('{"open":"only"}')) == "every search worldwide from the start; older games meet anyone", "describe only")
`)
}

// The settings are logged once when the server starts, from ikemen_levels'
// run_once, with what was wrong.
func TestRegionSettingsStartupLog(t *testing.T) {
	for _, c := range []struct{ env, want, warn string }{
		{`{}`, "logger_info: ikemen regions: own region 20 s, then nearby 20 s, then worldwide; OPEN allowed; older games meet anyone (IKEMEN_REGION_MATCHING is not set)", ""},
		{`{ IKEMEN_REGION_MATCHING = '{"nearby_seconds":0,"x":1}' }`, "logger_info: ikemen regions: own region 20 s, then worldwide; OPEN allowed; older games meet anyone", "logger_warn: ikemen regions: IKEMEN_REGION_MATCHING: unknown field x is left out"},
		{`{ IKEMEN_REGION_MATCHING = 'nope' }`, "logger_info: ikemen regions: own region 20 s", "logger_error: ikemen regions: IKEMEN_REGION_MATCHING is not a JSON object"},
	} {
		h := newLuaHarness(t)
		h.run(t, `run_once_env = `+c.env+`
require("ikemen_levels")
all_logs = table.concat(logs, "\n")`)
		logs := luaGlobalString(t, h, "all_logs")
		if !strings.Contains(logs, c.want) {
			t.Errorf("env %s: log lacks %q:\n%s", c.env, c.want, logs)
		}
		if c.warn != "" && !strings.Contains(logs, c.warn) {
			t.Errorf("env %s: log lacks %q:\n%s", c.env, c.warn, logs)
		}
	}
}

func TestRegionInfoRPC(t *testing.T) {
	h := newLuaHarness(t)
	h.run(t, `
require("ikemen_regions")
local rpc = rpcs.ikemen_region_info
check(rpc ~= nil, "ikemen_region_info not registered")
local reply = nk.json_decode(rpc({ user_id = "u", env = {} }, ""))
check(reply.version == 1 and reply.own_seconds == 20 and reply.nearby_seconds == 20 and reply.open == "allowed" and reply.enforced == false,
    "default reply: %s", nk.json_encode(reply))
reply = nk.json_decode(rpc({ user_id = "u2", env = { IKEMEN_REGION_MATCHING = '{"own_seconds":7,"nearby_seconds":3,"open":"off"}' } }, ""))
check(reply.own_seconds == 7 and reply.nearby_seconds == 3 and reply.open == "off" and reply.enforced == true, "off reply: %s", nk.json_encode(reply))
-- A player's session is needed.
local r, msg, code = try(rpc, { env = {} }, "")
check(r == nil and code == 7, "no user: %s %s", tostring(msg), tostring(code))
-- 30 a minute.
for i = 2, 30 do
    check(try(rpc, { user_id = "u", env = {} }, "") ~= nil, "call %d refused", i)
end
r, msg, code = try(rpc, { user_id = "u", env = {} }, "")
check(r == nil and code == 8, "31st call: %s %s", tostring(msg), tostring(code))
check(try(rpc, { user_id = "other", env = {} }, "") ~= nil, "another player limited")
now_ms = now_ms + 120000
check(try(rpc, { user_id = "u", env = {} }, "") ~= nil, "limit after two minutes")
`)
}

func TestRegionTerms(t *testing.T) {
	h := newLuaHarness(t)
	h.run(t, `
local regions = require("ikemen_regions")
local function has(list, s) for _, v in ipairs(list) do if v == s then return true end end return false end
local function count(t) local n = 0 for _ in pairs(t) do n = n + 1 end return n end
local cw = regions.code("us-west")

-- Own: the numeric lock and the exact region, plus the mutual half.
local s, n, c = regions.terms("us-west", "own")
check(n.region_lock == cw and count(n) == 1, "own numbers: %s", nk.json_encode(n))
check(s.region_is_us_west == "1" and count(s) == 1, "own strings: %s", nk.json_encode(s))
check(c[1] == "+properties.region:us-west" and #c == 4, "own clauses: %s", table.concat(c, " "))
check(has(c, "-properties.region_lock:<" .. cw) and has(c, "-properties.region_lock:>" .. cw) and has(c, "-properties.region_no_us_west:1"),
    "own mutual half: %s", table.concat(c, " "))

-- Near (us-west: us-east, latam, asia, oce nearby): every other table
-- region and custom are refused both ways.
s, n, c = regions.terms("us-west", "near")
check(count(n) == 0, "near numbers: %s", nk.json_encode(n))
for _, k in ipairs({ "sa", "eu", "me", "af", "sas", "sea" }) do
    check(s["region_no_" .. k] == "1" and has(c, "-properties.region_is_" .. k .. ":1"), "near refuses %s: %s", k, table.concat(c, " "))
end
for _, k in ipairs({ "us_west", "us_east", "latam", "asia", "oce" }) do
    check(s["region_no_" .. k] == nil and not has(c, "-properties.region_is_" .. k .. ":1"), "near allows %s", k)
end
check(s.region_no_custom == "1" and has(c, "-properties.region_is_custom:1"), "near refuses custom")
check(s.region_is_us_west == "1" and has(c, "-properties.region_no_us_west:1"), "near mutual half")
check(not table.concat(c, " "):find("+properties.region:", 1, true), "near asks for one region")

-- World: only the mutual half.
s, n, c = regions.terms("eu", "world")
check(count(n) == 0 and count(s) == 1 and s.region_is_eu == "1" and #c == 3, "world: %s %s", nk.json_encode(s), table.concat(c, " "))

-- A custom region and no region: group custom.
s, n, c = regions.terms("mars", "own")
check(s.region_is_custom == "1" and n.region_lock == regions.code("mars") and c[1] == "+properties.region:mars"
    and has(c, "-properties.region_no_custom:1"), "custom own: %s", table.concat(c, " "))
s, n, c = regions.terms("", "world")
check(s.region_is_custom == "1" and has(c, "-properties.region_lock:<8") and has(c, "-properties.region_no_custom:1"), "empty world: %s", table.concat(c, " "))

-- No "-" clause has a hyphenated value or field name.
for _, id in ipairs({ "us-west", "us-east", "mars" }) do
    for _, stage in ipairs({ "own", "near", "world" }) do
        local _, _, cl = regions.terms(id, stage)
        for _, clause in ipairs(cl) do
            if clause:sub(1, 1) == "-" then
                check(not clause:sub(2):find("-", 1, true), "hyphen in %s", clause)
            end
        end
    end
end
`)
}

// A game cannot forge the server's region properties or keep its own region clauses.
func TestRegionStrip(t *testing.T) {
	h := newLuaHarness(t)
	h.run(t, `
local regions = require("ikemen_regions")
local add = {
    query = "+properties.game:g +properties.region:us-west -properties.region_is_eu:1 properties.region_x:1 +properties.regionfoo:bar -properties.qm_rules:1 -properties.region_lock:<5",
    string_properties = { game = "g", region = "us-west", region_client = "1", region_search = "open", region_stage = "near",
        region_search_id = "0123456789abcdef", region_no_eu = "1", region_is_custom = "1", region_lock = "3", regional = "x" },
    numeric_properties = { elo = 5, region_lock = 77, region = 1 },
}
local s, n, q = regions.strip(add)
check(q == "+properties.game:g -properties.qm_rules:1", "query: %q", q)
for _, k in ipairs({ "region", "region_client", "region_search", "region_stage", "region_search_id", "game", "regional" }) do
    check(s[k] ~= nil, "input %s stripped", k)
end
for _, k in ipairs({ "region_no_eu", "region_is_custom", "region_lock" }) do
    check(s[k] == nil, "forged %s kept", k)
end
check(n.elo == 5 and n.region_lock == nil and n.region == nil, "numbers: %s", nk.json_encode(n))
-- The ticket itself is not changed by strip.
check(add.string_properties.region_no_eu == "1" and add.numeric_properties.region_lock == 77, "strip changed the ticket")
`)
}
