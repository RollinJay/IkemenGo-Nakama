package main

import (
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	lua "github.com/yuin/gopher-lua"
	"github.com/yuin/gopher-lua/parse"
	"gopkg.in/ini.v1"
)

// defaultLobbyInfo reads [Lobby Info] from the built-in motif as loadMotif
// assigns its keys (the defaults of the struct tags are not applied here,
// so every value checked below is written in defaultMotif.ini itself).
func defaultLobbyInfo(t *testing.T) LobbyInfoProperties {
	t.Helper()
	f, err := LoadINIText(preprocessINIContent(NormalizeNewlines(string(defaultMotif))), ini.LoadOptions{
		InsensitiveSections: true, SkipUnrecognizableLines: true, PreserveSurroundedQuote: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	sec, err := f.GetSection("Lobby Info")
	if err != nil {
		t.Fatal(err)
	}
	var m Motif
	for _, key := range sec.Keys() {
		if err := assignField(&m, parseQueryPath("lobby_info."+key.Name()), key.Value(), ""); err != nil {
			t.Fatalf("%s: %v", key.Name(), err)
		}
	}
	return m.LobbyInfo
}

// The default room keeps half the game size free on the right for the
// match window: at 640x480 (HDBZ) the match plays at 320x240.
func TestLobbyWatchWindowDefaults(t *testing.T) {
	r := defaultLobbyInfo(t).Room
	w := r.Watch
	if got, want := w.Rect, [4]float32{156, 48, 160, 120}; got != want {
		t.Fatalf("room.watch.window = %v, want %v", got, want)
	}
	if w.Rect[0]+w.Rect[2] > 320 || w.Rect[1]+w.Rect[3] > 240 {
		t.Errorf("window %v leaves the 320x240 screen", w.Rect)
	}
	if w.Volume != 50 {
		t.Errorf("room.watch.volume = %d, want 50", w.Volume)
	}
	if !w.Frame.Visible || !w.Bg.Visible {
		t.Errorf("frame/bg not visible: %+v %+v", w.Frame, w.Bg)
	}
	for _, key := range []string{"waiting", "loading"} {
		if w.Text.Text[key] == "" {
			t.Errorf("room.watch.text.text.%s is empty", key)
		}
	}
	for _, key := range []string{"p2p", "server"} {
		if w.Transport.Text[key] == "" {
			t.Errorf("room.watch.transport.text.%s is empty", key)
		}
	}
}

// The watching layout: the members in one column left of the window and
// the menu as a bar below it, moved with left/right.
func TestLobbyWatchingLayoutDefaults(t *testing.T) {
	r := defaultLobbyInfo(t).Room
	sl := r.Watching.Slots
	if sl.Columns != 1 {
		t.Errorf("room.watching.slots.columns = %d, want 1", sl.Columns)
	}
	// The column's boxes end left of the window.
	right := sl.Pos[0] + float32(sl.Bg["member"].Box.Coords[2])
	if right >= r.Watch.Rect[0] {
		t.Errorf("member column reaches x=%v, the window starts at %v", right, r.Watch.Rect[0])
	}
	// Eight rows fit above the menu bar.
	if bottom := sl.Pos[1] + 7*sl.Spacing[1] + float32(sl.Bg["member"].Box.Coords[3]); bottom >= r.Watching.Menu.Pos[1]+float32(r.Watching.Menu.Box.Coords[1]) {
		t.Errorf("member column ends at y=%v, below the menu bar", bottom)
	}
	bar := r.Watching.Menu
	if !reflect.DeepEqual(bar.Next.Key, []string{"R"}) || !reflect.DeepEqual(bar.Previous.Key, []string{"L"}) {
		t.Errorf("bar keys next %q previous %q, want R and L", bar.Next.Key, bar.Previous.Key)
	}
	if bar.Spacing <= 0 || !bar.Box.Visible || !bar.Cursor.Visible {
		t.Errorf("bar spacing %v box %v cursor %v", bar.Spacing, bar.Box.Visible, bar.Cursor.Visible)
	}
	if bar.Pos[1] <= r.Watch.Rect[1]+r.Watch.Rect[3] {
		t.Errorf("bar at y=%v overlaps the window (ends at %v)", bar.Pos[1], r.Watch.Rect[1]+r.Watch.Rect[3])
	}
}

// WATCH AUTO / OFF is a room menu item with its two values.
func TestLobbyAutoWatchMenuItem(t *testing.T) {
	m := defaultLobbyInfo(t).Room.Menu
	if m.Itemname["autowatch"] == "" {
		t.Error("room.menu.itemname.autowatch is missing")
	}
	for _, key := range []string{"watchauto", "watchoff"} {
		if m.Valuename[key] == "" {
			t.Errorf("room.menu.valuename.%s is missing", key)
		}
	}
}

// lobby.lua must at least parse: the engine only finds a syntax error when
// the lobby is opened.
func TestLobbyScriptParses(t *testing.T) {
	for _, path := range []string{"../external/script/lobby.lua", "../external/script/lobby_match.lua",
		"../external/script/tournament.lua", "../external/script/tournament_match.lua",
		"../external/script/tournament_chart.lua"} {
		f, err := os.Open(path)
		if os.IsNotExist(err) {
			continue
		} else if err != nil {
			t.Fatal(err)
		}
		_, err = parse.Parse(f, path)
		f.Close()
		if err != nil {
			t.Errorf("%s: %v", path, err)
		}
	}
}

// lobbyLuaStubs stands in for the engine and the nakama API around
// lobby.lua's room code. calls records what was called, in order; now is
// what os.clock returns.
const lobbyLuaStubs = `
calls = {}
local function rec(name, ret)
	return function(...)
		table.insert(calls, {name = name, args = {...}})
		return ret
	end
end
function count(name)
	local n = 0
	for _, c in ipairs(calls) do
		if c.name == name then
			n = n + 1
		end
	end
	return n
end
function lastIndex(name)
	local idx = 0
	for i, c in ipairs(calls) do
		if c.name == name then
			idx = i
		end
	end
	return idx
end
function check(cond, what)
	if not cond then
		error(what, 2)
	end
end
now = 100
os.clock = function() return now end
motif = {lobby_info = {
	room = {
		watch = {window = {156, 48, 160, 120}, volume = 50},
		bordered = {enabled = 1, localcoord = {1920, 1080}, minstrip = 240, column = {width = 224}, watch = {volume = 50}},
	},
	message = {},
	textinput = {confirm = {keycode = 1}, truncate = {keycode = 2}, trim = {keycode = 3}, paste = {keycode = 4}},
}}
online = {
	f_status = function() return {connected = true, match_id = 'm', rtt_ms = -1, connection = ''} end,
	f_clearMatchNames = function() end,
}
hook = {lists = {}, add = rec("hook.add"), stop = function(list, name) table.insert(calls, {name = "hook.stop", args = {list, name}}) hook.lists[list][name] = nil end}
setWatchWindow = rec('setWatchWindow')
clearWatchWindow = rec('clearWatchWindow')
-- The border calls (bordered modes): no border unless a test sets
-- bordered = true. lobby.lua must still run without them (an engine or
-- harness that has none), so a test can also set them to nil.
bordered = false
borderEnabled = function() return bordered end
setWatchWindowGame = rec('setWatchWindowGame')
surface = 'game'
setPresentationSurface = function(mode)
	table.insert(calls, {name = 'setPresentationSurface', args = {mode}})
	surface = mode
end
presentationSurface = function() return surface end
borderConfiguredGameRect = function() return 320, 60, 1280, 960 end
borderStrips = function()
	if not bordered then
		return nil
	end
	local function r(x, y, w, h) return {x, y, w, h, x = x, y = y, w = w, h = h} end
	local game = r(320, 60, 1280, 960)
	game.cx, game.cy = 960, 540
	return {canvas = r(0, 0, 1920, 1080), game = game, leftstrip = r(0, 0, 320, 1080), rightstrip = r(1600, 0, 320, 1080),
		left = r(48, 0, 224, 1080), right = r(1648, 0, 224, 1080)}
end
stopWatching = rec('stopWatching')
watchActive = false
watchWindowActive = function() return watchActive end
resetTokenGuard = rec('resetTokenGuard')
resetKey = function() end
escDown = false
esc = function(v) if v == nil then return escDown end escDown = v end
keyDown = nil
getKey = function(k) return k == keyDown end
getKeyText = function() return '' end
exitReplay = rec('exitReplay')
setMatchNo = function() end
resetRemapInput = function() end
playBgm = function() end
vsLoading = true
gameOption = function(k)
	if k == 'Config.VsScreenLoading' then
		return vsLoading
	end
	return 0
end
modifyGameOption = rec('modifyGameOption')
jsonDecode = function() error('no prefs') end
jsonEncode = function() end
start = {f_game = function() return 1 end, f_selectReset = function() end, f_getOrderChars = function() return {} end, f_getStageRef = function(def) return def == 'stages/a.def' and 1 or nil end}
-- A roster of two characters (refs 0 and 1): selections name them by number.
local function validSide(list)
	if type(list) ~= 'table' or #list < 1 then return false end
	for _, e in ipairs(list) do
		if type(e) ~= 'table' or type(e.ref) ~= 'number' or e.ref < 0 or e.ref > 1 then return false end
	end
	return true
end
start.f_validSelection = function(sel) return type(sel) == 'table' and validSide(sel.p1) and validSide(sel.p2) end
start.f_plainDefName = function(def) return type(def) == 'string' and def ~= '' and def:find('[,;=%c]') == nil end
getStageInfo = function() return {def = 'stages/a.def'} end
main = {f_tableCopy = function(t) return t end, f_saveBaseRemapInput = function() end, f_default = function() end,
	f_findStageRef = function(def) return def == 'stages/a.def' and 1 or nil end}
`

// lobbyLuaNakama is the nakama API as the room uses it, set after
// lobby.lua is loaded (which registers its callbacks only when nakama
// exists). state is what lobbyState returns once; stream what
// replayStatus returns.
const lobbyLuaNakama = `
state = nil
stream = nil
local pending = false
function setState(s)
	state = s
	pending = true
end
nakama = {
	userId = function() return 'me' end,
	lobbyState = function(v)
		if pending then
			pending = false
			return state, (v or 0) + 1
		end
		return nil, v
	end,
	lobbyEvents = function() return {} end,
	lobbySend = function(kind, t)
		table.insert(calls, {name = 'lobbySend', args = {kind, t}})
	end,
	ping = function() table.insert(calls, {name = "ping", args = {}}) end,
	replayStatus = function() return stream end,
	startWatchLink = function(host) table.insert(calls, {name = 'startWatchLink', args = {host}}) return true end,
	stopWatchLink = function() table.insert(calls, {name = 'stopWatchLink', args = {}}) end,
	startSpectatorReplay = function() table.insert(calls, {name = 'startSpectatorReplay', args = {}}) return true end,
}
lobby = dofile('../external/script/lobby.lua')
L = lobby.session
I = lobby.internal
function playing(seq, streamStarted)
	return {
		phase = 'playing', settings = {watch = 3}, members = {},
		current = {seq = seq, player1 = 'host', player2 = 'p2', watch = streamStarted},
	}
end
function readyStream(seq)
	return {
		ready = true, transport = 'server', stage = 'stages/a.def',
		match_info = {kind = 'lobby', seq = seq, selection = {p1 = {{ref = 0, pal = 1}}, p2 = {{ref = 1, pal = 1}}}, names = {'A', 'B'}},
	}
end
function newRoom()
	return {watch = {done = {}, asked = {}}, signature = nil}
end
`

// runLobbyLua loads lobby.lua with the stubs and runs body.
func runLobbyLua(t *testing.T, body string) {
	t.Helper()
	if _, err := os.Stat("../external/script/lobby.lua"); err != nil {
		t.Skip(err)
	}
	l := lua.NewState()
	defer l.Close()
	if err := l.DoString(lobbyLuaStubs + lobbyLuaNakama + body); err != nil {
		t.Fatal(err)
	}
}

// Ending a chat entry while a match plays in the window leaves the
// engine's token guard alone, which would also drop the watched match's own
// input reads on the next frame.
func TestLobbyEditTextTokenGuardWhileWatching(t *testing.T) {
	runLobbyLua(t, `
		keyDown = 1
		watchActive = true
		check(I.editText({text = 'hi'}, 60) == true, 'confirm')
		escDown = true
		check(I.editText({text = 'hi'}, 60) == false, 'cancel')
		check(count('resetTokenGuard') == 0, 'token guard reset while watching')
		watchActive = false
		escDown = false
		check(I.editText({text = 'hi'}, 60) == true, 'confirm')
		escDown = true
		check(I.editText({text = 'hi'}, 60) == false, 'cancel')
		check(count('resetTokenGuard') == 2, 'token guard not reset outside a watch')
	`)
}

// The match clock, the results countdown and the ping interval follow the
// wall clock, not the room's ticks (4 per frame while a watch catches up).
func TestLobbyClocksUseWallTime(t *testing.T) {
	runLobbyLua(t, `
		nakama.ping = function() table.insert(calls, {name = 'ping', args = {}}) end
		local s = playing(1, true)
		s.phase_remaining = 10
		s.current.elapsed = 5
		setState(s)
		for i = 1, 240 do
			lobby.f_poll()
			lobby.f_tickPing()
		end
		check(I.matchElapsed() == 5, 'elapsed moved with ticks: ' .. I.matchElapsed())
		check(I.phaseRemaining() == 10, 'countdown moved with ticks: ' .. I.phaseRemaining())
		check(count('ping') == 1, 'pings while the clock stood still: ' .. count('ping'))
		now = now + 3
		lobby.f_poll()
		lobby.f_tickPing()
		check(I.matchElapsed() == 8, 'elapsed after 3 s: ' .. I.matchElapsed())
		check(I.phaseRemaining() == 7, 'countdown after 3 s: ' .. I.phaseRemaining())
		check(count('ping') == 2, 'no ping after the interval')
	`)
}

// The direct link to the host starts as soon as the window waits for a
// started stream, once per pairing, and closes when the wait is given up.
func TestLobbyWatchLinkStartsWhileWaiting(t *testing.T) {
	runLobbyLua(t, `
		local rs = newRoom()
		setState(playing(4, false))
		lobby.f_poll()
		I.updateWatch(rs)
		check(rs.watch.seq == 4, 'not waiting for the match')
		check(count('startWatchLink') == 0, 'link before the stream started')
		setState(playing(4, true))
		lobby.f_poll()
		I.updateWatch(rs)
		I.updateWatch(rs)
		check(count('startWatchLink') == 1, 'link started ' .. count('startWatchLink') .. ' times')
		check(calls[lastIndex('startWatchLink')].args[1] == 'host', 'link to the wrong member')
		-- The next pairing: the old link closes and a new one opens.
		setState(playing(5, true))
		lobby.f_poll()
		I.updateWatch(rs)
		check(count('stopWatchLink') == 1 and count('startWatchLink') == 2, 'no new link for the next pairing')
		-- WATCH OFF (or a skipped match): the wait ends and so does the link.
		rs.watch.done[5] = true
		I.updateWatch(rs)
		I.updateWatch(rs)
		check(rs.watch.seq == nil, 'still waiting')
		check(count('stopWatchLink') == 2, 'link left open: ' .. count('stopWatchLink'))
		-- This player's own match.
		setState(playing(6, true))
		lobby.f_poll()
		I.updateWatch(rs)
		check(count('startWatchLink') == 3, 'no link for pairing 6')
		local s = playing(7, true)
		s.current.player2 = 'me'
		setState(s)
		lobby.f_poll()
		I.updateWatch(rs)
		check(count('stopWatchLink') == 3, 'link left open for my own match')
		check(count('startWatchLink') == 3, 'linked to my own match')
	`)
}

// A pairing that is not ready after all is retried, not skipped for good.
func TestLobbyWatchInRoomNotReadyRetries(t *testing.T) {
	runLobbyLua(t, `
		local rs = newRoom()
		setState(playing(4, true))
		lobby.f_poll()
		stream = readyStream(4)
		stream.ready = false
		rs.watch.seq = 4
		I.watchInRoom(rs, 4)
		check(rs.watch.done[4] == nil, 'pairing marked done')
		check(rs.watch.seq == nil, 'still waiting')
		check(count('startSpectatorReplay') == 0, 'replay started')
	`)
}

// A stream whose selection names a character by a string (the unlock
// injection of a forged header) is never launched.
func TestLobbyWatchInRoomRefusesNamedSelection(t *testing.T) {
	runLobbyLua(t, `
		local rs = newRoom()
		setState(playing(4, true))
		lobby.f_poll()
		stream = readyStream(4)
		stream.match_info.selection.p1 = {{ref = "kfm, unlock = os.exit() --", pal = 1}}
		lobby.f_setupMatch = function() end
		launchFight = rec('launchFight')
		I.watchInRoom(rs, 4)
		check(count('launchFight') == 0, 'fight launched with a named selection')
		check(rs.watch.done[4] == true, 'pairing not marked done')
	`)
}

// A failure between the replay's start and the fight undoes the watch.
func TestLobbyWatchInRoomSetupFailureCleansUp(t *testing.T) {
	runLobbyLua(t, `
		local rs = newRoom()
		setState(playing(4, true))
		lobby.f_poll()
		stream = readyStream(4)
		local game = start.f_game
		lobby.f_setupMatch = function() error('boom') end
		launchFight = rec('launchFight')
		I.watchInRoom(rs, 4)
		check(count('launchFight') == 0, 'fight launched')
		check(rs.watch.done[4] == true, 'pairing not marked done')
		check(rs.watching == false and rs.watch.seq == nil, 'still watching')
		check(count('clearWatchWindow') == 1, 'window left set')
		check(count('hook.stop') == 3, 'hooks left')
		check(count('startWatchLink') == 1 and count('stopWatchLink') == 1, 'link left open')
		check(count('exitReplay') == 1, 'replay left running')
		local last = calls[lastIndex('lobbySend')].args
		check(last[1] == 'watching' and last[2].watching == false, 'server still told watching')
		check(start.f_game == game, 'start.f_game left wrapped')
		check(gameOption('Config.VsScreenLoading') == true, 'VS screen loading left off')
		check(L.chat[#L.chat] ~= nil and L.chat[#L.chat].kind == 'error', 'no error in the chat')
	`)
}

// The watch loads through the engine (VS screen loading reads as off for
// the fight) without changing the option itself.
func TestLobbyWatchInRoomEngineLoading(t *testing.T) {
	runLobbyLua(t, `
		local rs = newRoom()
		setState(playing(4, true))
		lobby.f_poll()
		stream = readyStream(4)
		lobby.f_setupMatch = function() end
		local seen = nil
		launchFight = function(t)
			table.insert(calls, {name = 'launchFight', args = {t}})
			seen = gameOption('Config.VsScreenLoading')
			check(rs.watching == true, 'not watching during the fight')
			return true
		end
		I.watchInRoom(rs, 4)
		check(count('launchFight') == 1, 'no fight')
		check(seen == false, 'VS screen loading read as on during the fight')
		check(count('modifyGameOption') == 0, 'game option changed')
		check(gameOption('Config.VsScreenLoading') == true, 'VS screen loading left off')
		check(gameOption('Config.Other') == 0, 'other options changed')
		check(rs.watching == false and count('clearWatchWindow') == 1, 'not cleaned up')
		check(count('stopWatchLink') == 1, 'link left open')
	`)
}

// The watch window's fight is launched on the players' stage: the reference
// of the file the stream header names, forced past the stage menu.
func TestLobbyWatchInRoomForcesPlayersStage(t *testing.T) {
	runLobbyLua(t, `
		local rs = newRoom()
		setState(playing(4, true))
		lobby.f_poll()
		stream = readyStream(4)
		lobby.f_setupMatch = function() end
		local got = nil
		launchFight = function(t)
			got = t
			return true
		end
		I.watchInRoom(rs, 4)
		check(got ~= nil, 'no fight')
		check(got.stage == 'stages/a.def' and got.stageNo == 1 and got.forceStage == true,
			'stage ' .. tostring(got.stage) .. ' ref ' .. tostring(got.stageNo) .. ' forced ' .. tostring(got.forceStage))
	`)
}

// A stage this game cannot find ends the watch instead of playing the
// match on another stage.
func TestLobbyWatchInRoomUnknownStage(t *testing.T) {
	runLobbyLua(t, `
		local rs = newRoom()
		setState(playing(4, true))
		lobby.f_poll()
		stream = readyStream(4)
		stream.stage = 'stages/missing.def'
		lobby.f_setupMatch = function() end
		launchFight = rec('launchFight')
		I.watchInRoom(rs, 4)
		check(count('launchFight') == 0, 'fight launched on another stage')
		check(rs.watching == false and count('clearWatchWindow') == 1, 'not cleaned up')
		check(count('exitReplay') == 1, 'replay left running')
		check(L.chat[#L.chat] ~= nil and L.chat[#L.chat].kind == 'error', 'no error in the chat')
	`)
}

// Selecting the watch window: its keys and elements are in the defaults,
// inside the window, and the enter key is not one of the bar's.
func TestLobbyWatchFocusDefaults(t *testing.T) {
	r := defaultLobbyInfo(t).Room
	fk := r.Watch.Focus
	keys := map[string][]string{
		"enter": fk.Enter.Key, "leave": fk.Leave.Key, "rewind": fk.Rewind.Key,
		"forward": fk.Forward.Key, "live": fk.Live.Key, "pause": fk.Pause.Key, "exit": fk.Exit.Key,
	}
	want := map[string][]string{
		"enter": {"U"}, "leave": {"D"}, "rewind": {"L"}, "forward": {"R"}, "live": {"U"}, "pause": {"s"},
		"exit": {"a", "b", "c"},
	}
	for name, got := range keys {
		if !reflect.DeepEqual(got, want[name]) {
			t.Errorf("room.watch.focus.%s.key = %q, want %q", name, got, want[name])
		}
	}
	bar := r.Watching.Menu
	for _, k := range fk.Enter.Key {
		for _, b := range append(append([]string{}, bar.Next.Key...), bar.Previous.Key...) {
			if k == b {
				t.Errorf("enter.key %q is also a menu bar key", k)
			}
		}
	}
	if !fk.Cursor.Visible || !fk.Frame.Visible || !fk.Bar.Visible {
		t.Errorf("cursor %v frame %v bar %v", fk.Cursor.Visible, fk.Frame.Visible, fk.Bar.Visible)
	}
	if fk.Frame.Col == r.Watch.Frame.Col || fk.Cursor.Col == r.Watch.Frame.Col {
		t.Error("the selected and cursor frames look like the usual frame")
	}
	// confirm.key is empty (the room menu's done.key less exit.key).
	for _, k := range fk.Confirm.Key {
		if k != "" {
			t.Errorf("room.watch.focus.confirm.key = %q, want empty", fk.Confirm.Key)
		}
	}
	// The default controls are none of the exit or room cancel buttons.
	for _, c := range [][]string{fk.Rewind.Key, fk.Forward.Key, fk.Live.Key, fk.Pause.Key} {
		for _, k := range c {
			for _, e := range append(append([]string{}, fk.Exit.Key...), r.Menu.Cancel.Key...) {
				if k == e {
					t.Errorf("control button %q also exits", k)
				}
			}
		}
	}
	for _, key := range []string{"cursor", "focused", "rewind", "paused", "live", "forward", "cushion", "ended"} {
		if fk.Hint.Text[key] == "" {
			t.Errorf("room.watch.focus.hint.text.%s is empty", key)
		}
	}
	if fk.Tip.Text == "" {
		t.Error("room.watch.focus.tip.text is empty")
	}
	// The bar and hint lie inside the window.
	w := r.Watch.Rect
	if c := fk.Bar.Coords; c[0] < 0 || c[1] < 0 || float32(c[2]) >= w[2] || float32(c[3]) >= w[3] {
		t.Errorf("hint bar %v leaves the %vx%v window", c, w[2], w[3])
	}
	if o := fk.Hint.Offset; o[0] <= 0 || o[0] >= w[2] || o[1] <= 0 || o[1] >= w[3] {
		t.Errorf("hint offset %v outside the window", o)
	}
}

// The window's selection as the room runs it: the cursor moves onto the
// playing window and back, confirming selects it, its inputs are not the
// menus', and a kick, the menu's cancel, Esc, the match's end or the
// window closing give the cursor back to the menu.
func TestLobbyWatchFocusStateMachine(t *testing.T) {
	runLobbyLua(t, `
		motif.lobby_info.cursor = {move = {}, done = {}}
		motif.lobby_info.cancel = {}
		motif.lobby_info.room.watch.focus = {
			enter = {key = {'U'}}, leave = {key = {'D'}}, confirm = {key = {}}, rewind = {key = {'L'}},
			forward = {key = {'R'}}, live = {key = {'U'}}, pause = {key = {'s'}}, exit = {key = {'a', 'b', 'c'}},
			hint = {text = {cursor = 'C', focused = 'F', rewind = 'RW', paused = 'P', ended = 'E'}}, tip = {text = 'T'},
		}
		local keys = {cancel = {key = {'m'}}, done = {key = {'a', 'b', 'c', 'x', 'y', 'z', 's'}}}
		held = {}
		getInput = function(_, ks)
			for _, k in ipairs(ks or {}) do
				if held[k] then return true end
			end
			return false
		end
		focused, available, seek = false, false, ''
		watchFocus = function() return focused, available, seek end
		setWatchFocus = function(on, rw, fw, lv, ps)
			table.insert(calls, {name = 'setWatchFocus', args = {on, rw, fw, lv, ps}})
			focused = on and available
			return focused
		end
		local function tick(rs, watching, ...)
			held = {}
			for _, k in ipairs({...}) do held[k] = true end
			I.syncWatchFocus(rs, watching)
			return I.watchFocusTick(rs, keys, watching)
		end
		local rs = newRoom()
		rs.focus = 'menu'
		-- Not while the window only waits, or before the match runs.
		check(tick(rs, false, 'U') == false and rs.focus == 'menu', 'entered a waiting window')
		check(tick(rs, true, 'U') == false and rs.focus == 'menu', 'entered before the match runs')
		available = true
		-- Other menu input is the menu's.
		check(tick(rs, true, 'R') == false and rs.focus == 'menu', 'bar input taken')
		-- Up moves onto the window, down back.
		check(tick(rs, true, 'U') == true and rs.focus == 'window', 'up did not reach the window')
		check(tick(rs, true, 'R') == true and rs.focus == 'window', 'bar moved from the window')
		check(tick(rs, true, 'D') == true and rs.focus == 'menu', 'down did not leave the window')
		tick(rs, true, 'U')
		check(tick(rs, true, 'm') == true and rs.focus == 'menu', 'cancel did not leave the window')
		-- A kick (exit.key, also in done.key) goes back too, and does not
		-- select the window.
		tick(rs, true, 'U')
		check(tick(rs, true, 'a') == true and rs.focus == 'menu', 'kick did not leave the window')
		tick(rs, true, 'U')
		check(tick(rs, true, 'x', 'c') == true and rs.focus == 'menu', 'kick with a punch did not leave')
		check(count('setWatchFocus') == 0, 'selected without confirming')
		local ks = I.keysWithout(keys.done.key, {'a', 'b', 'c'})
		check(table.concat(ks, ',') == 'x,y,z,s', 'confirm keys ' .. table.concat(ks, ','))
		-- Start confirms as a punch does.
		tick(rs, true, 'U')
		check(tick(rs, true, 's') == true and rs.focus == 'control', 'Start did not select')
		check(tick(rs, true, 'c') == true and rs.focus == 'menu' and not focused, 'kick did not let go')
		calls = {}
		-- Confirming selects it, with the rewind and forward keys.
		tick(rs, true, 'U')
		check(tick(rs, true, 'x') == true and rs.focus == 'control', 'confirm did not select')
		local c = calls[lastIndex('setWatchFocus')].args
		check(c[1] == true and c[2][1] == 'L' and c[3][1] == 'R' and c[4][1] == 'U' and c[5][1] == 's',
			'selected with the wrong keys')
		-- Selected: every input is the window's; holding L / R or another
		-- menu key does not leave it nor reach the menus.
		for _, k in ipairs({'L', 'R', 'U', 'D', 'x', 's'}) do
			check(tick(rs, true, k) == true and rs.focus == 'control', 'left the window on ' .. k)
		end
		check(I.drawWatchFocus(rs) == true, 'no hint while selected')
		seek = 'rewind'
		check(I.drawWatchFocus(rs) == true, 'no hint while rewinding')
		seek = 'paused'
		check(I.drawWatchFocus(rs) == true, 'no hint while paused')
		seek = ''
		-- A kick leaves it.
		check(tick(rs, true, 'b') == true and rs.focus == 'menu', 'kick did not leave')
		check(focused == false, 'the engine was not told')
		-- So do the menu's cancel and Esc.
		tick(rs, true, 'U'); tick(rs, true, 'x')
		check(rs.focus == 'control', 'not selected again')
		check(tick(rs, true, 'm') == true and rs.focus == 'menu' and not focused, 'cancel did not leave')
		tick(rs, true, 'U'); tick(rs, true, 'x')
		escDown = true
		check(tick(rs, true) == true and rs.focus == 'menu' and not focused, 'Esc did not leave')
		check(escDown == false, 'Esc left for the menus')
		-- The match ends (the engine lets go): the notice shows over the
		-- window, and the menus take no input until a button closes it.
		tick(rs, true, 'U'); tick(rs, true, 'x')
		focused, available = false, false
		check(tick(rs, true) == true and rs.focus == 'ended', 'no notice after the match')
		check(I.drawWatchEnded(rs) == true, 'notice not drawn')
		-- Directions (L held for a rewind repeats) neither close it nor
		-- reach the menus.
		for _, k in ipairs({'L', 'R', 'U', 'D'}) do
			check(tick(rs, true, k) == true and rs.focus == 'ended', k .. ' closed the notice')
		end
		-- However long after, a button only closes it.
		for _ = 1, 600 do
			check(tick(rs, true) == true and rs.focus == 'ended', 'notice closed by itself')
		end
		check(tick(rs, true, 'x') == true and rs.focus == 'menu', 'a punch did not close the notice')
		check(I.drawWatchEnded(rs) == false, 'notice drawn after it closed')
		check(tick(rs, true, 'x') == false, 'the next press was not the menus\'')
		-- Esc closes it too.
		available = true
		tick(rs, true, 'U'); tick(rs, true, 'x')
		focused, available = false, false
		tick(rs, true)
		escDown = true
		check(tick(rs, true) == true and rs.focus == 'menu' and escDown == false, 'Esc did not close the notice')
		-- A screenpack without the notice's text: straight back to the menus.
		motif.lobby_info.room.watch.focus.hint.text.ended = nil
		available = true
		tick(rs, true, 'U'); tick(rs, true, 'x')
		focused, available = false, false
		check(tick(rs, true) == false and rs.focus == 'menu', 'notice without its text')
		motif.lobby_info.room.watch.focus.hint.text.ended = 'E'
		-- The window closes with the cursor on it.
		available = true
		tick(rs, true, 'U')
		check(rs.focus == 'window', 'not on the window')
		tick(rs, false)
		check(rs.focus == 'menu', 'cursor left on a closed window')
		-- The tip shows from the menu bar while the window can be selected.
		check(I.drawWatchFocus(rs) == false, 'hint drawn from the menu bar')
		-- An engine without the functions: the window is never selected.
		watchFocus, setWatchFocus = nil, nil
		check(tick(rs, true, 'U') == false and rs.focus == 'menu', 'entered without engine support')
	`)
}

// HDBZ's mapping (its [Lobby Info] lines): punches or Start select the
// window, a kick or Esc goes back; selected, x, y, z and Start (m, also the
// room menu's cancel.key) are the controls, and only a kick, Esc or Back
// exit.
func TestLobbyWatchFocusHDBZKeys(t *testing.T) {
	runLobbyLua(t, `
		motif.lobby_info.cursor = {move = {}, done = {}}
		motif.lobby_info.cancel = {}
		motif.lobby_info.room.watch.focus = {
			enter = {key = {'U'}}, leave = {key = {'D'}}, confirm = {key = {'x', 'y', 'z', 'm'}},
			rewind = {key = {'x'}}, forward = {key = {'y'}}, live = {key = {'z'}}, pause = {key = {'m'}},
			exit = {key = {'a', 'b', 'c'}}, hint = {text = {}}, tip = {text = 'T'},
		}
		local keys = {cancel = {key = {'m'}}, done = {key = {'a', 'b', 'c', 'x', 'y', 'z', 's'}}}
		held = {}
		getInput = function(_, ks)
			for _, k in ipairs(ks or {}) do
				if held[k] then return true end
			end
			return false
		end
		focused, available, seek = false, true, ''
		watchFocus = function() return focused, available, seek end
		setWatchFocus = function(on, rw, fw, lv, ps)
			table.insert(calls, {name = 'setWatchFocus', args = {on, rw, fw, lv, ps}})
			focused = on and available
			return focused
		end
		local function tick(rs, ...)
			held = {}
			for _, k in ipairs({...}) do held[k] = true end
			I.syncWatchFocus(rs, true)
			return I.watchFocusTick(rs, keys, true)
		end
		local fk = motif.lobby_info.room.watch.focus
		check(table.concat(I.watchConfirmKeys(fk, keys), ',') == 'x,y,z,m', 'confirm keys')
		check(table.concat(I.watchControlKeys(fk), ',') == 'x,y,z,m', 'control keys')
		local rs = newRoom()
		rs.focus = 'menu'
		-- Each punch and Start select; Taunt (s) does not.
		for _, k in ipairs({'x', 'y', 'z', 'm'}) do
			tick(rs, 'U')
			check(rs.focus == 'window', 'not on the window')
			check(tick(rs, k) == true and rs.focus == 'control', k .. ' did not select')
			tick(rs, 'b')
			check(rs.focus == 'menu' and not focused, 'kick did not exit after ' .. k)
		end
		tick(rs, 'U')
		check(tick(rs, 's') == true and rs.focus == 'window', 'Taunt selected')
		-- A kick goes back from the cursor, and Esc.
		check(tick(rs, 'c') == true and rs.focus == 'menu', 'kick did not go back')
		tick(rs, 'U')
		escDown = true
		check(tick(rs) == true and rs.focus == 'menu' and escDown == false, 'Esc did not go back')
		calls = {}
		tick(rs, 'U'); tick(rs, 'm')
		local c = calls[lastIndex('setWatchFocus')].args
		check(c[2][1] == 'x' and c[3][1] == 'y' and c[4][1] == 'z' and c[5][1] == 'm', 'selected with the wrong keys')
		-- Selected: the controls (Start too, the room's cancel) stay.
		for _, k in ipairs({'x', 'y', 'z', 'm', 'U', 'D', 'L', 'R', 's'}) do
			check(tick(rs, k) == true and rs.focus == 'control', 'left the window on ' .. k)
		end
		-- Every kick exits, and Esc (Android's Back).
		for _, k in ipairs({'a', 'b', 'c'}) do
			check(tick(rs, k) == true and rs.focus == 'menu' and not focused, k .. ' did not exit')
			tick(rs, 'U'); tick(rs, 'x')
		end
		escDown = true
		check(tick(rs) == true and rs.focus == 'menu' and not focused, 'Esc did not exit')
		-- The match ends while SP (live) is the last control pressed: an SP
		-- a second later, meant for the window, only closes the notice,
		-- and so does Start (the room's cancel) or a kick; none reaches the
		-- menus (done.key has the punches and kicks).
		fk.hint.text.ended = 'MATCH OVER'
		for _, k in ipairs({'z', 'x', 'm', 'a', 's'}) do
			tick(rs, 'U'); tick(rs, 'x'); tick(rs, 'z')
			check(rs.focus == 'control', 'not selected')
			focused, available = false, false
			check(tick(rs) == true and rs.focus == 'ended', 'no notice')
			for _ = 1, 60 do tick(rs) end
			check(tick(rs, k) == true and rs.focus == 'menu', k .. ' did not close the notice')
			available = true
		end
		-- A screenpack without confirm.key, live.key or pause.key (an
		-- older one): done.key less the kicks selects, nil for the rest.
		fk.confirm, fk.live, fk.pause = nil, nil, nil
		check(table.concat(I.watchConfirmKeys(fk, keys), ',') == 'x,y,z,s', 'fallback confirm keys')
		calls = {}
		tick(rs, 'U'); tick(rs, 'y')
		c = calls[lastIndex('setWatchFocus')].args
		check(rs.focus == 'control' and c[4] == nil and c[5] == nil, 'older screenpack')
		-- There the room's cancel (m) exits, as before.
		check(tick(rs, 'm') == true and rs.focus == 'menu', 'cancel did not exit')
	`)
}

// room.bordered: complete defaults (nothing falls back to room.*), in
// 1920x1080 units, with every column element inside the column and the
// match selected with left (the game is left of the menu).
func TestLobbyBorderedDefaults(t *testing.T) {
	info := defaultLobbyInfo(t)
	b := info.Room.Bordered
	if !b.Enabled || b.Localcoord != [2]int32{1920, 1080} || b.MinStrip != 240 || b.Column.Width != 224 {
		t.Fatalf("enabled %v localcoord %v minstrip %v column %v", b.Enabled, b.Localcoord, b.MinStrip, b.Column.Width)
	}
	if b.MinStrip < b.Column.Width {
		t.Errorf("minstrip %v narrower than the column %v", b.MinStrip, b.Column.Width)
	}
	wantAnchor := map[string]string{
		"title": "left", "comment": "left", "code": "left", "count": "left", "rules": "left",
		"slot": "left", "status": "left", "menu": "right", "playermenu": "right", "match": "right",
		"results": "game", "chat": "right", "transport": "right", "focus": "right",
	}
	if !reflect.DeepEqual(b.Anchor, wantAnchor) {
		t.Errorf("anchors %v, want %v", b.Anchor, wantAnchor)
	}
	// The menus have every item and value the room's have, and their keys.
	for _, pair := range []struct {
		name      string
		room, brd MenuProperties
	}{{"menu", info.Room.Menu, b.Menu}, {"playermenu", info.Room.PlayerMenu, b.PlayerMenu}} {
		for k := range pair.room.Itemname {
			if pair.brd.Itemname[k] == "" {
				t.Errorf("room.bordered.%s.itemname.%s is missing", pair.name, k)
			}
		}
		for k := range pair.room.Valuename {
			if pair.brd.Valuename[k] == "" {
				t.Errorf("room.bordered.%s.valuename.%s is missing", pair.name, k)
			}
		}
		if len(pair.brd.Next.Key) == 0 || len(pair.brd.Previous.Key) == 0 || len(pair.brd.Done.Key) == 0 || len(pair.brd.Cancel.Key) == 0 {
			t.Errorf("room.bordered.%s keys missing", pair.name)
		}
		if !reflect.DeepEqual(pair.brd.Next.Key, []string{"D"}) || !reflect.DeepEqual(pair.brd.Previous.Key, []string{"U"}) {
			t.Errorf("room.bordered.%s moves with %v/%v, want up/down", pair.name, pair.brd.Previous.Key, pair.brd.Next.Key)
		}
	}
	for k := range info.Room.Status.Text {
		if b.Status.Text[k] == "" {
			t.Errorf("room.bordered.status.text.%s is missing", k)
		}
	}
	// Column elements stay in the 224-unit column.
	inColumn := func(name string, x1, x2 float32) {
		if x1 < 0 || x2 > b.Column.Width {
			t.Errorf("%s spans x %v..%v, outside the column 0..%v", name, x1, x2, b.Column.Width)
		}
	}
	box := func(name string, pos [2]float32, c [4]int32) {
		inColumn(name, pos[0]+float32(c[0]), pos[0]+float32(c[2]))
	}
	box("column.box", [2]float32{}, b.Column.Box.Coords)
	box("slot.bg.member", b.Slot.Pos, b.Slot.Bg["member"].Box.Coords)
	box("slot.cursor", b.Slot.Pos, b.Slot.Cursor.Box.Coords)
	box("menu.boxcursor", b.Menu.Pos, b.Menu.BoxCursor.Coords)
	box("match.bg", b.Match.Pos, b.Match.Bg.Box.Coords)
	box("chat.box", b.Chat.Pos, b.Chat.Box.Coords)
	box("watch.focus.bar", [2]float32{}, b.Watch.Focus.Bar.Coords)
	// Slots fit above the status line; the chat entry in the column.
	if bottom := b.Slot.Pos[1] + 7*b.Slot.Spacing[1] + float32(b.Slot.Bg["member"].Box.Coords[3]); bottom >= b.Status.Offset[1]-24 {
		t.Errorf("eight slots end at y=%v, at the status line (%v)", bottom, b.Status.Offset[1])
	}
	if y := b.Chat.Pos[1] + b.Chat.Input.Offset[1]; y > 1064 {
		t.Errorf("chat entry at y=%v below the column box", y)
	}
	// Even bitmap font scales (whole pixels at 960x540).
	for name, sc := range map[string][2]float32{
		"title": b.Title.Scale, "slot.name": b.Slot.Name.Scale, "menu.item": b.Menu.Item.Scale,
		"status": b.Status.Scale, "match.p1": b.Match.P1.Scale, "results.title": b.Results.Title.Scale,
	} {
		if int(sc[0])%2 != 0 || sc[0] != sc[1] || sc[0] < 2 {
			t.Errorf("%s scale %v, want an even whole scale", name, sc)
		}
	}
	f := b.Watch.Focus
	if !reflect.DeepEqual(f.Enter.Key, []string{"L"}) || !reflect.DeepEqual(f.Leave.Key, []string{"R"}) {
		t.Errorf("watch.focus enter %v leave %v, want L and R", f.Enter.Key, f.Leave.Key)
	}
	if b.Watch.Rect != [4]float32{} || b.Watch.Volume != 50 {
		t.Errorf("watch.window %v volume %v", b.Watch.Rect, b.Watch.Volume)
	}
	for _, key := range []string{"cursor", "focused", "ended"} {
		if f.Hint.Text[key] == "" {
			t.Errorf("room.bordered.watch.focus.hint.text.%s is missing", key)
		}
	}
}

// Every room.bordered key group in the defaults is documented.
func TestLobbyBorderedDocumented(t *testing.T) {
	doc, err := os.ReadFile("../nakama/lobby-screenpack.md")
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, line := range strings.Split(string(defaultMotif), "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "room.bordered.") {
			continue
		}
		key := strings.TrimSpace(strings.SplitN(line, "=", 2)[0])
		parts := strings.Split(key, ".")
		group := strings.Join(parts[:3], ".")
		if parts[2] == "watch" || parts[2] == "column" {
			group = strings.Join(parts[:min(4, len(parts))], ".")
		}
		seen[group] = true
	}
	if len(seen) < 20 {
		t.Fatalf("only %d room.bordered key groups found", len(seen))
	}
	for g := range seen {
		if !strings.Contains(string(doc), "`"+g) {
			t.Errorf("nakama/lobby-screenpack.md does not mention %s", g)
		}
	}
	for _, fn := range []string{"setWatchWindowGame", "borderStrips", "borderConfiguredGameRect", "setPresentationSurface"} {
		if !strings.Contains(string(doc), fn) {
			t.Errorf("nakama/lobby-screenpack.md does not mention %s", fn)
		}
	}
}

// The harness's border stubs default to no border: the room watches in
// its window with setWatchWindow, as before, and never takes the canvas.
func TestLobbyUnborderedWatchesInWindow(t *testing.T) {
	runLobbyLua(t, `
		check(borderEnabled() == false and borderStrips(1920, 1080, 224, 240) == nil, 'harness bordered by default')
		local rs = newRoom()
		setState(playing(4, true))
		lobby.f_poll()
		stream = readyStream(4)
		lobby.f_setupMatch = function() end
		launchFight = function() return true end
		I.watchInRoom(rs, 4)
		check(count('setWatchWindow') == 1, 'not watched in the window')
		check(count('setWatchWindowGame') == 0, 'setWatchWindowGame called without a border')
		check(surface == 'game', 'surface left at ' .. tostring(surface))
	`)
}

// lobby.f_withSurface sets the surface for fn and always puts the one
// before back, also when fn raises; without the engine calls it only runs fn.
func TestLobbyWithSurface(t *testing.T) {
	runLobbyLua(t, `
		surface = 'canvas'
		local a, b, c = lobby.f_withSurface('game', function(x, y)
			check(surface == 'game', 'not game inside')
			return x + y, nil, 'z'
		end, 1, 2)
		check(a == 3 and b == nil and c == 'z', 'results lost')
		check(surface == 'canvas', 'not restored: ' .. surface)
		local ok, err = pcall(lobby.f_withSurface, 'game', function() error('<game end>') end)
		check(not ok and tostring(err):find('<game end>', 1, true), 'error lost: ' .. tostring(err))
		check(surface == 'canvas', 'not restored after an error: ' .. surface)
		local n = count('setPresentationSurface')
		lobby.f_withSurface('canvas', function() end)
		check(count('setPresentationSurface') == n, 'set the surface it already had')
		setPresentationSurface = nil
		check(lobby.f_withSurface('game', function() return 7 end) == 7, 'no engine call: fn not run')
	`)
}

// With a border the room picks room.bordered once, at entry, watches in the
// game rect (setWatchWindowGame, never setWatchWindow) even when room.watch
// has no window (review notes 7 and 8), and keeps room.* when the strips
// are too narrow, room.bordered is off or the engine has no border calls.
func TestLobbyBorderedRoomWatchesInGameRect(t *testing.T) {
	runLobbyLua(t, `
		bordered = true
		motif.lobby_info.room.watch.window = {0, 0, 0, 0}
		motif.lobby_info.room.bordered.watch.volume = 70
		local rs = lobby.newRoomState()
		check(rs.R == motif.lobby_info.room.bordered and rs.B ~= nil, 'bordered layout not picked')
		check(lobby.f_watchWindowAvailable(rs), 'no window in the bordered layout')
		check(lobby.f_watchWindowAvailable(newRoom()), 'a room state without a layout did not pick it')
		setState(playing(5, true))
		lobby.f_poll()
		stream = readyStream(5)
		lobby.f_setupMatch = function() end
		launchFight = function() return true end
		I.watchInRoom(rs, 5)
		check(count('setWatchWindowGame') == 1, 'not watched in the game rect')
		check(calls[lastIndex('setWatchWindowGame')].args[1] == 70, 'volume not room.bordered.watch.volume')
		check(count('setWatchWindow') == 0, 'setWatchWindow called with a border')
		-- The layout stays the one picked at entry.
		bordered = false
		local R, B = I.roomLayout(rs)
		check(R == motif.lobby_info.room.bordered and B ~= nil, 'layout changed after entry')
		-- Off: room.bordered.enabled = 0, or false from the engine.
		bordered = true
		for _, off in ipairs({0, false}) do
			motif.lobby_info.room.bordered.enabled = off
			local plain = lobby.newRoomState()
			check(plain.R == motif.lobby_info.room and plain.B == nil, 'room.bordered.enabled = ' .. tostring(off) .. ' ignored')
			check(not lobby.f_watchWindowAvailable(plain), 'window available with room.watch.window 0')
		end
		motif.lobby_info.room.bordered.enabled = 1
		-- Strips narrower than minstrip: borderStrips returns nil.
		local strips = borderStrips
		borderStrips = function() return nil end
		check(lobby.newRoomState().B == nil, 'narrow strips kept the bordered layout')
		borderStrips = strips
		-- An engine without the border calls.
		setWatchWindowGame = nil
		check(lobby.newRoomState().B == nil, 'bordered without setWatchWindowGame')
	`)
}

// Bordered elements are placed from their anchor: the top left of the left
// or right column, or the game rect's centre; anchor.<element> overrides
// the default. Without a border the origin is the screen's.
func TestLobbyBorderedAnchors(t *testing.T) {
	runLobbyLua(t, `
		bordered = true
		local rs = lobby.newRoomState()
		local R, B = rs.R, rs.B
		local x, y = I.anchorPos(R, B, 'title')
		check(x == 48 and y == 0, 'title at ' .. x .. ',' .. y)
		x, y = I.anchorPos(R, B, 'menu')
		check(x == 1648 and y == 0, 'menu at ' .. x .. ',' .. y)
		x, y = I.anchorPos(R, B, 'results')
		check(x == 960 and y == 540, 'results at ' .. x .. ',' .. y)
		R.anchor = {menu = 'left', chat = 'game', status = 'nowhere'}
		x, y = I.anchorPos(R, B, 'menu')
		check(x == 48, 'anchor.menu = left ignored')
		x, y = I.anchorPos(R, B, 'chat')
		check(x == 960 and y == 540, 'anchor.chat = game ignored')
		x, y = I.anchorPos(R, B, 'status')
		check(x == 48, 'an unknown anchor did not fall back to the default')
		x, y = I.anchorPos(motif.lobby_info.room, nil, 'menu')
		check(x == 0 and y == 0, 'unbordered origin')
	`)
}

// The watch frame around the game rect is a ring: four rects outside it,
// none over the match; bg fills the rect.
func TestLobbyBorderedEdgeBox(t *testing.T) {
	runLobbyLua(t, `
		local wins = {}
		rectSetWindow = function(r, a, b, c, d) table.insert(wins, {a, b, c, d}) end
		rectUpdate = function() end
		rectDraw = function() end
		local g = {x = 320, y = 60, w = 1280, h = 960}
		local box = {visible = true, RectData = {}, coords = {-4, -4, 3, 3}}
		I.drawEdgeBox(box, g, true)
		check(#wins == 4, #wins .. ' rects')
		local area = 0
		for _, w in ipairs(wins) do
			area = area + (w[3] - w[1]) * (w[4] - w[2])
			-- None overlaps the game rect.
			local ox = math.min(w[3], 1600) - math.max(w[1], 320)
			local oy = math.min(w[4], 1020) - math.max(w[2], 60)
			check(ox <= 0 or oy <= 0, 'ring over the match: ' .. table.concat(w, ','))
		end
		check(area == 1288 * 968 - 1280 * 960, 'ring area ' .. area)
		wins = {}
		I.drawEdgeBox(box, g, false)
		check(#wins == 1 and wins[1][1] == 316 and wins[1][2] == 56 and wins[1][3] == 1604 and wins[1][4] == 1024, 'filled box')
		wins = {}
		box.coords = {0, 0, -1, -1}
		I.drawEdgeBox(box, g, true)
		check(#wins == 0, 'a frame inside the rect drew a ring')
		box.visible = false
		I.drawEdgeBox(box, g, false)
		check(#wins == 0, 'invisible box drawn')
	`)
}

// lobby.f_room gives the bordered room the whole canvas and always puts the
// game surface back; its messages, lobby settings and full-screen watching
// draw on the game surface (review note 3). Without a border the surface is
// never touched.
func TestLobbyBorderedRoomSurface(t *testing.T) {
	runLobbyLua(t, `
		local seen = nil
		local loop = lobby.f_roomLoop
		lobby.f_roomLoop = function(rs)
			seen = surface
			return 'gone'
		end
		check(lobby.f_room() == 'gone' and seen == 'game' and count('setPresentationSurface') == 0, 'unbordered room changed the surface')
		bordered = true
		check(lobby.f_room() == 'gone' and seen == 'canvas', 'bordered room not on the canvas: ' .. tostring(seen))
		check(surface == 'game', 'surface not restored: ' .. surface)
		lobby.f_roomLoop = function() error('<game end>') end
		local ok, err = pcall(lobby.f_room)
		check(not ok and tostring(err):find('<game end>', 1, true) and surface == 'game', 'not restored after an error')
		-- A border with room.* (room.bordered off): on the canvas as well,
		-- where its watch window is, for the whole room.
		lobby.f_roomLoop = function(rs)
			seen = surface
			return 'gone'
		end
		motif.lobby_info.room.bordered.enabled = 0
		seen = nil
		check(lobby.f_room() == 'gone' and seen == 'canvas' and surface == 'game', 'room.* with a border not on the canvas: ' .. tostring(seen))
		motif.lobby_info.room.bordered.enabled = 1
		lobby.f_roomLoop = loop
		-- Requests the room runs from the canvas.
		surface = 'canvas'
		motif.lobby_info.room.bordered.status = {text = {closed = 'CLOSED'}}
		local rs = lobby.newRoomState()
		lobby.room = rs
		local warned = nil
		main.f_warning = function(text) warned = surface .. ':' .. text end
		motif.lobby_info.browser = {menu = {done = {key = {}}, cancel = {key = {}}}}
		getInput = function() return false end
		local done = I.runRoomRequest(rs, {kind = 'closed', reason = 'gone'})
		check(done == true and warned == 'game:CLOSED' and surface == 'canvas', 'closed message: ' .. tostring(warned))
		local watched = nil
		lobby.f_watchMatch = function() watched = surface end
		I.runRoomRequest(rs, {kind = 'watch'})
		check(watched == 'game' and surface == 'canvas', 'full-screen watch on ' .. tostring(watched))
	`)
}

// The bordered room's menu moves up and down with room.bordered.menu's keys
// while the game rect waits for or shows a match, where the unbordered
// room switches to the bar (room.watching.menu, left and right).
func TestLobbyBorderedRoomMenuKeys(t *testing.T) {
	runLobbyLua(t, `
		local function menu(next, prev)
			return {next = {key = {next}}, previous = {key = {prev}}, done = {key = {'a'}}, cancel = {key = {'m'}},
				window = {visibleitems = 8}, itemname = {ready = 'READY', leave = 'LEAVE'}, itemname_order = {'ready', 'leave'},
				valuename = {}}
		end
		local room = motif.lobby_info.room
		room.menu = menu('Dplain', 'Uplain')
		room.playermenu = menu('Dplain', 'Uplain')
		room.watching = {menu = {next = {key = {'R'}}, previous = {key = {'L'}}}}
		room.bordered.menu = menu('Dbord', 'Ubord')
		room.bordered.playermenu = menu('Dbord', 'Ubord')
		motif.lobby_info.cursor = {move = {snd = {-1, 0}}, done = {snd = {-1, 0}}}
		motif.lobby_info.cancel = {snd = {-1, 0}}
		fadeActive = function() return false end
		asked = {}
		getInput = function(_, keys)
			for _, k in ipairs(keys or {}) do
				asked[k] = true
			end
			return false
		end
		main.f_menuCommonCalc = function(items, item, cursorPosY, moveTxt, sec)
			table.insert(calls, {name = 'menuCalc', args = {sec.menu}})
			return cursorPosY, moveTxt, item
		end
		for _, b in ipairs({true, false}) do
			bordered = b
			calls = {}
			asked = {}
			local rs = lobby.newRoomState()
			rs.guard = 0
			-- A match this player can watch: the room waits for its stream.
			setState(playing(9, false))
			rs.watch.seq = 9
			lobby.roomTick(rs)
			check(rs.watch.seq == 9, 'not waiting for the match (' .. tostring(b) .. ')')
			if b then
				check(count('menuCalc') == 1 and calls[lastIndex('menuCalc')].args[1] == room.bordered.menu, 'bordered menu not moved up and down')
				check(asked.a and asked.m and not asked.R, 'bordered keys not room.bordered.menu')
			else
				check(count('menuCalc') == 0 and asked.R and asked.L, 'unbordered room not on the bar')
			end
		end
	`)
}

// lobby.ui shares the lobby's screen helpers with the tournament screens
// (external/script/tournament.lua): every one of them is there, and is the
// function the lobby itself uses.
func TestLobbyUIExport(t *testing.T) {
	runLobbyLua(t, `
		local names = {
			'info', 'fmt', 'snd', 'drawText', 'textWidth', 'drawBox', 'drawElement', 'drawBackground',
			'drawPanels', 'drawForeground', 'drawStatus', 'playMusic',
			'menuItems', 'newMenu', 'setMenuItems', 'menuMove', 'selectMenuItem', 'menuDraw', 'settingsScreen',
			'pressed', 'cancelPressed', 'warn', 'waitFor', 'editText', 'wrapText',
		}
		check(type(lobby.ui) == 'table', 'no lobby.ui')
		local n = 0
		for _, name in ipairs(names) do
			check(type(lobby.ui[name]) == 'function', 'lobby.ui.' .. name .. ' is missing')
		end
		for _ in pairs(lobby.ui) do
			n = n + 1
		end
		check(n == #names, 'lobby.ui has ' .. n .. ' names, want ' .. #names)
		check(lobby.ui.editText == I.editText, 'editText is not the lobby one')
		check(lobby.ui.fmt('%d-%d', 2, 1) == '2-1', 'fmt')
	`)
}

// The server picker's defaults: off, so other games keep their menus; the
// rows' tags, the items, the keys (remove.key not among done.key, and
// one of them not among the ONLINE SERVER screen's) and the texts the
// scripts show; the rankings' unofficial line.
func TestServerPickerMotifDefaults(t *testing.T) {
	li := defaultLobbyInfo(t)
	sp := li.ServerPicker
	if sp.Popup {
		t.Error("serverpicker.popup is on by default")
	}
	if sp.Title.Text != "CHOOSE A SERVER" || sp.Official.Text != "OFFICIAL" || sp.Unofficial.Text != "UNOFFICIAL" {
		t.Errorf("texts %q %q %q", sp.Title.Text, sp.Official.Text, sp.Unofficial.Text)
	}
	if sp.Menu.Itemname["add"] != "ADD SERVER" || sp.Menu.Itemname["back"] != "BACK" {
		t.Errorf("items %v", sp.Menu.Itemname)
	}
	if sp.Menu.Valuename["ping"] == "" || sp.Menu.Valuename["noping"] == "" {
		t.Errorf("valuenames %v", sp.Menu.Valuename)
	}
	for _, key := range []string{"official", "unofficial", "add"} {
		if sp.Info.Text[key] == "" {
			t.Errorf("serverpicker.info.text.%s is empty", key)
		}
	}
	if len(sp.Remove.Key) == 0 || len(sp.Menu.Done.Key) == 0 || len(sp.Menu.Cancel.Key) == 0 || len(sp.Menu.Next.Key) == 0 {
		t.Fatalf("keys remove %v done %v cancel %v", sp.Remove.Key, sp.Menu.Done.Key, sp.Menu.Cancel.Key)
	}
	for _, k := range sp.Remove.Key {
		for _, d := range sp.Menu.Done.Key {
			if k == d {
				t.Errorf("remove key %q is also a confirm key", k)
			}
		}
	}
	// The ONLINE SERVER screen leaves out the remove keys that confirm
	// there (browser.menu.done.key); one must be left.
	left := 0
	for _, k := range sp.Remove.Key {
		if !slices.Contains(li.Browser.Menu.Done.Key, k) {
			left++
		}
	}
	if left == 0 {
		t.Errorf("remove keys %v are all confirm keys of the ONLINE SERVER screen %v", sp.Remove.Key, li.Browser.Menu.Done.Key)
	}
	if !sp.Panel["a"].Visible || sp.Cancel.Snd[0] < 0 {
		t.Errorf("panel %+v cancel %v", sp.Panel["a"], sp.Cancel.Snd)
	}
	if !strings.Contains(sp.Ranked.Unofficial.Text, "OWN RANKING") {
		t.Errorf("serverpicker.ranked.unofficial.text = %q", sp.Ranked.Unofficial.Text)
	}
	if li.Rankings.Unofficial.Text != "UNOFFICIAL: RANKING OF %s ONLY" {
		t.Errorf("rankings.unofficial.text = %q", li.Rankings.Unofficial.Text)
	}
	for _, key := range []string{"serveraddress", "serverkey", "servername"} {
		if li.TextInput.Text[key] == "" {
			t.Errorf("textinput.text.%s is empty", key)
		}
	}
}
