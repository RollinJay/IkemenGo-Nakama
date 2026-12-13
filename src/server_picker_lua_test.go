package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The server picker popup (external/script/servers.lua, servers.f_popup),
// its wiring before the online modes (online.f_pickServer), the ranked
// notice of an unofficial server (online.f_rankedNotice) and the RANKINGS
// screen's unofficial line, run with lobby.lua's stand-ins.

// serverPickerLua sets up the popup's screenpack keys, the engine's input
// and drawing as frames (frameKeys[n]: the button pressed on frame n;
// refresh() ends a frame), a server list with an official and an added
// server, and loads servers.lua and online.lua (as realOnline; the
// lobby's online stand-in gets its server functions).
const serverPickerLua = `
frame = 1
frameKeys = {}
consumed = {}
getInput = function(pn, keys)
	local k = frameKeys[frame]
	if k == nil or consumed[frame] then
		return false
	end
	for _, v in ipairs(keys or {}) do
		if v == k then
			consumed[frame] = true
			return true
		end
	end
	return false
end
refresh = function()
	frame = frame + 1
	if frame > 400 then
		error('the popup never closed')
	end
end
drawn = {}
textImgReset = function() end
textImgAddPos = function() end
textImgSetWindow = function() end
textImgDraw = function() end
textImgSetText = function(ts, text) table.insert(drawn, text) end
rectDraw = function() end
rectSetWindow = function() end
rectUpdate = function() end
clearColor = function() end
bgDraw = function() end
sndPlay = function() end
hook.run = function() end
warnings = {}
warnAnswer = true
main.f_warning = function(text) table.insert(warnings, text) return warnAnswer end
main.f_menuSnap = function() end
main.f_menuCommonCalc = function(t, item, cursorPosY, moveTxt, sec)
	if getInput(-1, sec.menu.next.key) and item < #t then
		item = item + 1
		cursorPosY = math.min(item, sec.menu.window.visibleitems)
	elseif getInput(-1, sec.menu.previous.key) and item > 1 then
		item = item - 1
		cursorPosY = math.max(1, math.min(cursorPosY, item))
	end
	return cursorPosY, moveTxt, item
end
menuDrawn = nil
main.f_menuCommonDraw = function(t, item) menuDrawn = {t = t, item = item} end
function text(s) return {text = s, TextSpriteData = {}} end
motif.lobby_info.serverpicker = {
	popup = false,
	panel = {},
	title = text('CHOOSE A SERVER'),
	menu = {pos = {46, 82}, item = {spacing = {0, 13}}, window = {visibleitems = 8},
		next = {key = {'D'}}, previous = {key = {'U'}}, done = {key = {'a'}}, cancel = {key = {'m'}},
		itemname = {add = 'ADD SERVER', back = 'BACK'}, valuename = {ping = '%d MS', noping = '-- MS'}},
	official = text('OFFICIAL'),
	unofficial = text('UNOFFICIAL'),
	info = {text = {official = 'OFFICIAL INFO', unofficial = 'UNOFFICIAL INFO', add = 'ADD INFO'}, TextSpriteData = {}},
	remove = {key = {'s'}},
	cursor = {move = {snd = {-1, 0}}, done = {snd = {-1, 0}}},
	cancel = {snd = {-1, 0}},
	ranked = {unofficial = {text = 'UNOFFICIAL SERVER\\nOwn ranking only.'}},
}
motif.lobby_info.browser = {menu = {done = {key = {'a'}}, cancel = {key = {'m'}}}}
motif.lobby_info.rankings = {unofficial = text("UNOFFICIAL: RANKING OF %s ONLY")}
selected = 'home'
added = {
	{id = 'added-0123456789', name = 'Zeta Cup', region = '', region_label = '', operator = '', ping_ms = -1,
		source = 'added', official = false, host = 'zeta.example.org', port = 7350},
}
flag = nil
function serverList()
	local sl = {servers = {
		{id = 'home', name = 'Home', region = 'us-west', region_label = 'US West', operator = '', ping_ms = 31, source = 'shipped', official = true},
	}, flag_server = flag}
	for _, s in ipairs(added) do
		table.insert(sl.servers, s)
	end
	for _, s in ipairs(sl.servers) do
		s.selected = s.id == selected
	end
	return sl
end
nakama.serverList = serverList
nakama.refreshServers = function() end
nakama.selectServer = function(id)
	table.insert(calls, {name = 'selectServer', args = {id}})
	selected = id
	return true
end
nakama.addServer = function(t) table.insert(calls, {name = 'addServer', args = {t}}) return 'added-new' end
nakama.removeServer = function(id)
	table.insert(calls, {name = 'removeServer', args = {id}})
	added = {}
	return true
end
servers = dofile('../external/script/servers.lua')
realOnline = dofile('../external/script/online.lua')
online.f_pickServer = realOnline.f_pickServer
online.f_unofficialServer = realOnline.f_unofficialServer
function popupCount()
	return count('popup')
end
local popup = servers.f_popup
servers.f_popup = function(...)
	table.insert(calls, {name = 'popup', args = {}})
	return popup(...)
end
function press(keys)
	frame = 1
	frameKeys = keys
	consumed = {}
	calls = {}
end
function seen(s)
	for _, d in ipairs(drawn) do
		if d == s then
			return true
		end
	end
	return false
end
`

func runServerPickerLua(t *testing.T, body string) {
	t.Helper()
	runLobbyLua(t, serverPickerLua+body)
}

// The rows: each server with its region and ping as the item value and
// its tag, then ADD SERVER and BACK; drawn with the tags and the info line.
func TestServerPickerRowsAndTags(t *testing.T) {
	runServerPickerLua(t, `
local rows = servers.f_popupRows(serverList())
check(#rows == 4, 'rows: ' .. #rows)
check(rows[1].kind == 'server' and rows[1].item == 'server:home' and rows[1].name == 'Home', 'row 1')
check(rows[1].value == 'US West  31 MS' and rows[1].tag == 'OFFICIAL' and rows[1].official and rows[1].selected, 'row 1: ' .. rows[1].value)
check(rows[2].value == '-- MS' and rows[2].tag == 'UNOFFICIAL' and not rows[2].official, 'row 2: ' .. rows[2].value .. ' ' .. rows[2].tag)
check(rows[3].kind == 'add' and rows[3].name == 'ADD SERVER' and rows[4].kind == 'back', 'add and back')
-- A hidden item (an empty name is nil in the motif table) is left out.
motif.lobby_info.serverpicker.menu.itemname.add = nil
check(#servers.f_popupRows(serverList()) == 3, 'hidden ADD SERVER')
motif.lobby_info.serverpicker.menu.itemname.add = 'ADD SERVER'
-- The full server screen tags its rows too, and ends with ADD SERVER.
local srows = servers.f_rows(serverList(), true)
check(srows[1].tag == 'OFFICIAL' and srows[2].tag == 'UNOFFICIAL' and srows[3].kind == 'add', 'screen rows')
check(srows[2].comment == 'added by you: zeta.example.org:7350', srows[2].comment)
check(servers.f_address({host = '2001:db8::7', port = 8000}) == '[2001:db8::7]:8000', 'IPv6 address')
-- Drawn: the menu's items, the tags and the line about the row.
press({[13] = 'm'})
drawn = {}
check(servers.f_popup() == false, 'cancel')
check(menuDrawn ~= nil and #menuDrawn.t == 4 and menuDrawn.t[1].displayname == 'Home' and menuDrawn.t[1].vardisplay == 'US West  31 MS', 'menu items')
check(seen('CHOOSE A SERVER') and seen('OFFICIAL') and seen('UNOFFICIAL') and seen('OFFICIAL INFO'), 'drawn texts')
`)
}

// Off by default: the modes start as before; -nakama-server and a -menu
// path skip it too.
func TestServerPickerOffByDefault(t *testing.T) {
	runServerPickerLua(t, `
press({[13] = 'm'})
check(online.f_pickServer('unranked', 'onlinematch') == true and popupCount() == 0, 'popup shown while off')
motif.lobby_info.serverpicker.popup = true
check(online.f_pickServer('unranked', 'onlinematch') == false and popupCount() == 1, 'popup not shown while on')
flag = 'home'
press({[13] = 'm'})
check(online.f_pickServer('ranked', 'onlineranked') == true and popupCount() == 0, 'popup with -nakama-server')
flag = nil
main.menuPathLast = 'onlinelobby'
press({[13] = 'm'})
check(online.f_pickServer('lobby', 'onlinelobby') == true and popupCount() == 0, 'popup at the end of a -menu path')
check(main.menuPathLast == 'onlinelobby', 'the -menu answer was used up')
main.menuPathLast = nil
-- The lobby and RANKINGS items: back stays in the menu, confirm goes on.
local t = {{itemname = 'onlinelobby'}}
press({[13] = 'm'})
check(lobby.f_menu(t, 1) == nil, 'lobby started after back')
press({[13] = 'a'})
check(type(lobby.f_menu(t, 1)) == 'function', 'lobby not started after confirm')
nakama.getLeaderboard = function() end
press({[13] = 'm'})
check(lobby.f_rankingsMenu(t, 1) == nil, 'rankings started after back')
`)
}

// Cancel and BACK return false with nothing chosen; confirm on another
// server chooses it; confirm on the current one keeps the choice as it is.
func TestServerPickerCancelAndConfirm(t *testing.T) {
	runServerPickerLua(t, `
press({[2] = 'a', [13] = 'm'})
check(servers.f_popup() == false and count('selectServer') == 0, 'cancel chose a server')
check(frame == 13, 'input read during the guard: frame ' .. frame)
-- The cursor starts on the current server: down once is the added one.
press({[13] = 'D', [14] = 'a'})
check(servers.f_popup() == true, 'confirm')
check(count('selectServer') == 1 and calls[lastIndex('selectServer')].args[1] == 'added-0123456789', 'selected')
-- Now on the added server: confirming it again does not select it again
-- (an automatic choice would become a manual one).
press({[13] = 'a'})
check(servers.f_popup() == true and count('selectServer') == 0, 'the current server selected again')
-- BACK.
selected = 'home'
press({[13] = 'D', [14] = 'D', [15] = 'D', [16] = 'a'})
check(servers.f_popup() == false and count('selectServer') == 0, 'BACK')
-- ADD SERVER asks address, key and name, then the popup stays open.
lobby.f_input = function(key) table.insert(calls, {name = 'input', args = {key}}) return ({serveraddress = 'new.example.org', serverkey = 'k', servername = ''})[key] end
press({[13] = 'D', [14] = 'D', [15] = 'a', [40] = 'm'})
check(servers.f_popup() == false, 'add then back')
check(count('input') == 3 and count('addServer') == 1, 'add: inputs ' .. count('input'))
local a = calls[lastIndex('addServer')].args[1]
check(a.address == 'new.example.org' and a.server_key == 'k' and a.name == '', 'add arguments')
-- The remove key on an added row asks, then removes; on an official row
-- it does nothing.
warnings = {}
press({[13] = 's', [14] = 'D', [15] = 's', [40] = 'm'})
check(servers.f_popup() == false, 'remove then back')
check(count('removeServer') == 1 and calls[lastIndex('removeServer')].args[1] == 'added-0123456789', 'removed')
check(#warnings == 1 and warnings[1]:find('Remove Zeta Cup?', 1, true) == 1, 'remove question: ' .. tostring(warnings[1]))
`)
}

// A remove key that is also a confirm key confirms. On the ONLINE SERVER
// screen, whose confirm keys (browser.menu.done.key) include start, start
// picks an added server and the other remove key removes it; the screen
// says which key that is. The popup works the same way.
func TestServerPickerRemoveKeyNotConfirm(t *testing.T) {
	runServerPickerLua(t, `
check(table.concat(servers.f_removeKeys({'s', 'd'}, {'a', 's'}), ',') == 'd', 'remove keys')
check(#servers.f_removeKeys(nil, {'a'}) == 0 and #servers.f_removeKeys({'s'}, nil) == 1, 'missing keys')
motif.lobby_info.serverpicker.remove.key = {'s', 'd'}
local function box() return {visible = false, coords = {0, 0, 0, 0}} end
motif.lobby_info.browser = {
	title = text(''), count = text(''), account = text(''), panel = {},
	list = {pos = {0, 0}, spacing = {0, 10}, visibleitems = 5, box = box(),
		row = {box = box()}, active = {box = box()},
		name = text(''), comment = text(''), players = text(''), phase = text(''),
		next = {key = {'D'}}, previous = {key = {'U'}}, arrow = {up = {}, down = {}}},
	detail = {pos = {0, 0}, box = box(), name = text(''), comment = text(''), code = text(''), host = text(''), rules = text('')},
	menu = {done = {key = {'a', 's'}}, cancel = {key = {'m'}}},
}
motif.lobby_info.fadein = {}
motif.lobby_info.fadeout = {}
motif.lobby_info.cursor = {move = {snd = {-1, 0}}, done = {snd = {-1, 0}}}
motif.lobby_info.cancel = {snd = {-1, 0}}
motif.lobbybgdef = {bgclearcolor = {0, 0, 0}}
fadeActive = function() return false end
fadeInInit = function() end
fadeOutInit = function() end
fadeSkip = function() end
bgReset = function() end
main.f_animPosDraw = function() end
function drawnWith(s)
	for _, d in ipairs(drawn) do
		if d:find(s, 1, true) ~= nil then
			return true
		end
	end
	return false
end
-- Down to the added server, then start: it is picked, not removed.
warnings = {}
drawn = {}
press({[13] = 'D', [14] = 's', [40] = 'm'})
servers.f_screen()
check(count('removeServer') == 0, 'start removed the server')
check(count('selectServer') == 1 and calls[lastIndex('selectServer')].args[1] == 'added-0123456789', 'start did not pick the server')
check(drawnWith('D: remove this server.'), 'no remove hint: ' .. table.concat(drawn, ' | '))
-- Down to it again, then d: asked, then removed.
selected = 'home'
warnings = {}
press({[13] = 'D', [14] = 'd', [40] = 'm'})
servers.f_screen()
check(count('removeServer') == 1 and count('selectServer') == 0, 'd did not remove the server')
check(#warnings == 1 and warnings[1]:find('Remove Zeta Cup?', 1, true) == 1, 'remove question: ' .. tostring(warnings[1]))
-- The popup with start among its confirm keys.
added = {{id = 'added-0123456789', name = 'Zeta Cup', region = '', region_label = '', operator = '', ping_ms = -1,
	source = 'added', official = false, host = 'zeta.example.org', port = 7350}}
motif.lobby_info.serverpicker.menu.done.key = {'a', 's'}
press({[13] = 'D', [14] = 's'})
check(servers.f_popup() == true and count('removeServer') == 0 and count('selectServer') == 1, 'popup: start removed the server')
selected = 'home'
press({[13] = 'D', [14] = 'd', [40] = 'm'})
check(servers.f_popup() == false and count('removeServer') == 1, 'popup: d did not remove the server')
`)
}

// The ranked notice: only on a server the player added, once per server
// per run after a yes; a no goes back.
func TestServerPickerRankedNotice(t *testing.T) {
	runServerPickerLua(t, `
check(realOnline.f_rankedNotice(true) == true and #warnings == 0, 'notice on an official server')
selected = 'added-0123456789'
check(realOnline.f_unofficialServer().name == 'Zeta Cup', 'unofficial server')
check(realOnline.f_rankedNotice(false) == true and #warnings == 0, 'notice without a player to ask')
warnAnswer = false
check(realOnline.f_rankedNotice(true) == false and #warnings == 1, 'no')
check(warnings[1] == 'UNOFFICIAL SERVER\nOwn ranking only.', warnings[1])
warnAnswer = true
check(realOnline.f_rankedNotice(true) == true and #warnings == 2, 'yes')
check(realOnline.f_rankedNotice(true) == true and #warnings == 2, 'asked again after a yes')
selected = 'home'
check(realOnline.f_unofficialServer() == nil, 'official server unofficial')
`)
}

// The RANKINGS line and the HOW RANKING WORKS page's first line: only on a
// server the player added.
func TestServerPickerRankingsLine(t *testing.T) {
	runServerPickerLua(t, `
local ri = motif.lobby_info.rankings
drawn = {}
I.drawRankingUnofficial(ri, {unofficial = nil})
check(#drawn == 0, 'line on an official server')
I.drawRankingUnofficial(ri, {unofficial = 'Zeta Cup'})
check(drawn[1] == "UNOFFICIAL: RANKING OF Zeta Cup ONLY", tostring(drawn[1]))
local lines = lobby.f_rankingInfoForServer({{kind = 'system', args = {'Glicko-2'}}}, nil)
check(#lines == 1 and lines[1].kind == 'system', 'page on an official server')
lines = lobby.f_rankingInfoForServer({{kind = 'system', args = {'Glicko-2'}}}, 'Zeta Cup')
check(#lines == 2 and lines[1].kind == 'unofficial' and lines[1].args[1] == 'Zeta Cup', 'page on an unofficial server')
-- A server with no placement, tiers or titles: the page shows the
-- unofficial line and the empty text, as an official server shows the
-- empty text.
ri.info = {pos = {16, 56}, spacing = {0, 10}, visibleitems = 16, panel = {},
	title = text('HOW RANKING WORKS'), empty = text('NO TIERS OR TITLES'), unofficial = text('')}
drawn = {}
I.drawRankingInfo(ri, lobby.f_rankingInfoForServer({}, nil), 1)
check(seen('NO TIERS OR TITLES'), 'empty text on an official server')
drawn = {}
I.drawRankingInfo(ri, lobby.f_rankingInfoForServer({}, 'Zeta Cup'), 1)
check(seen("UNOFFICIAL: RANKING OF Zeta Cup ONLY") and seen('NO TIERS OR TITLES'), 'empty page on an unofficial server: ' .. table.concat(drawn, ' | '))
drawn = {}
I.drawRankingInfo(ri, lobby.f_rankingInfoForServer({{kind = 'system', args = {'Glicko-2'}}}, 'Zeta Cup'), 1)
check(not seen('NO TIERS OR TITLES'), 'empty text with other lines')
`)
}

// The docs describe official and unofficial servers, adding one, the
// import folder, the popup's keys and the rankings line.
func TestServerPickerDocumented(t *testing.T) {
	for path, wants := range map[string][]string{
		"../nakama/README.md":           {"save/online_servers_added.json", "save/online_servers/", "nakama.addServer", "nakama.removeServer", "serverpicker.popup"},
		"../nakama/lobby-screenpack.md": {"serverpicker.popup", "serverpicker.remove.key", "browser.menu.done.key", "serverpicker.ranked.unofficial.text", "rankings.unofficial"},
		"../nakama/hosting.md":          {"save/online_servers/"},
	} {
		b, err := os.ReadFile(filepath.FromSlash(path))
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range wants {
			if !strings.Contains(string(b), want) {
				t.Errorf("%s does not mention %s", path, want)
			}
		}
	}
}

// PLAY WITH FRIENDS: the server screen at its rooms. From a room that has a
// screen of its own the player goes there instead of to the mode they picked.
func TestServerPickerRooms(t *testing.T) {
	runServerPickerLua(t, `
motif.lobby_info.serverpicker.menu.itemname.rooms = 'PLAY WITH FRIENDS'
check(#servers.f_popupRows(serverList()) == 4, 'the row in a build without rooms')
nakama.room = function() return {state = ''} end
nakama.hostRoom = function() end
local rows = servers.f_popupRows(serverList())
check(#rows == 5 and rows[1].kind == 'rooms' and rows[1].name == 'PLAY WITH FRIENDS', 'the row')
local answer, at, went
servers.f_screen = function(atRooms) at = atRooms return answer end
servers.f_goTo = function(screen) went = screen end
local function pick(screen)
	answer, at, went = screen, nil, nil
	press({[13] = 'U', [14] = 'a', [40] = 'm'})
	return servers.f_popup()
end
motif.lobby_info.fadein = {FadeData = {}}
main.background = main.background or 'titlebgdef'
motif[main.background] = {bgclearcolor = {0, 0, 0}}
clearColor = function() end
bgDraw = function() end
bgReset = bgReset or function() end
fadeInInit = fadeInInit or function() end
check(pick('lobby') == false and at == true and went == 'lobby', 'to the lobbies')
check(pick('tournament') == false and went == 'tournament', 'to the tournaments')
check(pick(nil) == false and at == true and went == nil, 'back to the popup, then out of it')
`)
}

// A community's own relay: the row among the rooms', who is asked in a
// room, and the steps of setting it up (or no longer using it).
func TestServerPickerRelay(t *testing.T) {
	runServerPickerLua(t, `
local relay, tipOff, room = '', false, {state = ''}
local opened, tokens, stopped = {}, {}, false
nakama.room = function() return room end
nakama.hostRoom = function() end
nakama.roomHidden = function() return true end
nakama.roomRelay = function(url)
	if url ~= nil then relay = url stopped = url == '' end
	return relay
end
nakama.relayTipOff = function(off)
	if off then tipOff = true end
	return tipOff
end
nakama.openCloudflare = function(page) table.insert(opened, page) return true end
local setup = {state = ''}
nakama.setUpRelay = function(token) table.insert(tokens, token) setup = {state = 'working', text = 'Checking the token'} return true end
local shows, askOld, answered = 0, false, {}
nakama.relaySetup = function()
	if setup.state == 'working' and shows >= 3 and askOld then
		setup = {state = 'asking', old_keys = 2}
	elseif setup.state == 'working' and shows >= 3 then
		setup = {state = 'done', url = 'https://r.example.workers.dev/', ready = true}
		relay = setup.url
	end
	return setup
end
nakama.relayOldKeys = function(remove)
	check(setup.state == 'asking', 'answered when asked')
	table.insert(answered, remove)
	setup, shows, askOld = {state = 'working', text = 'Checking the token'}, 0, false
	return true
end
lobby.f_input = function(key, default, limit, tick, masked)
	check(key == 'relaytoken' and masked == true, 'the token is entered masked')
	return 'cfut_secret'
end
lobby.f_show = function(text)
	while true do
		local t = text()
		if t == nil then return true end
		check(t:find('Checking the token', 1, true) ~= nil, 'the step shows: ' .. t)
		shows = shows + 1
	end
end
local function find(rows, kind)
	for _, r in ipairs(rows) do
		if r.kind == kind then return r end
	end
end
local r = find(servers.f_roomRows(), 'roomrelay')
check(r ~= nil and r.name == 'COMMUNITY RELAY', 'the row')
for _, c in ipairs({
	{room = {state = 'open', hosting = true, type = 'server'}, tip = true},
	{room = {state = 'open', hosting = true, type = 'tournament'}, tip = true},
	{room = {state = 'open', hosting = true, type = 'lobby'}, tip = false},
	{room = {state = 'open', hosting = false, type = 'server'}, tip = false},
	{room = {state = 'open', hosting = false, type = 'lobby', relay_full = true}, tip = true},
}) do
	room = c.room
	check((find(servers.f_roomRows(), 'roomrelay') ~= nil) == c.tip, 'asked in a room: ' .. c.room.type)
end

-- Not now, in a community's room: not asked again.
room = {state = 'open', hosting = true, type = 'server'}
warnAnswer = false
servers.f_relay()
check(tipOff and #opened == 0 and find(servers.f_roomRows(), 'roomrelay') == nil, 'not asked again')
room = {state = 'open', hosting = false, type = 'lobby', relay_full = true}
check(find(servers.f_roomRows(), 'roomrelay') ~= nil, 'asked once the shared one is full')

-- The steps.
warnAnswer = true
warnings = {}
servers.f_relay()
check(opened[1] == 'signup' and opened[2] == 'tokens', 'the pages: ' .. table.concat(opened, ','))
check(tokens[1] == 'cfut_secret' and #tokens == 1, 'the token went to the setup')
check(relay == 'https://r.example.workers.dev/', 'the relay is used')
check(warnings[#warnings]:find('Your relay is ready', 1, true) ~= nil, 'it says so: ' .. tostring(warnings[#warnings]))
check(find(servers.f_roomRows(), 'roomrelay') == nil, 'not asked any more')
room = {state = ''}
check(find(servers.f_roomRows(), 'roomrelay').name == 'COMMUNITY RELAY: ON', 'the row says it is on')

-- No longer.
servers.f_relay()
check(stopped and relay == '', 'it stops being used')

-- Set up again: asked whether to remove the keys it no longer uses.
askOld, shows, warnings = true, 0, {}
servers.f_relay()
check(#answered == 1 and answered[1] == true, 'the answer went to the setup')
local said = table.concat(warnings, '|')
check(said:find('no longer uses 2 older key', 1, true) ~= nil, 'it asks: ' .. said)
check(relay == 'https://r.example.workers.dev/', 'and it is done')
`)
}
