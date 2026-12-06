package ikemenmodules

import (
	"io/fs"
	"os"
	"strings"
	"testing"

	lua "github.com/yuin/gopher-lua"
)

func TestEmbeddedModules(t *testing.T) {
	names, err := fs.Glob(FS, "*.lua")
	if err != nil {
		t.Fatal(err)
	}
	disk, _ := os.ReadDir(".")
	n := 0
	for _, e := range disk {
		if strings.HasSuffix(e.Name(), ".lua") {
			n++
		}
	}
	if n == 0 {
		t.Skip("not run from the modules folder")
	}
	if len(names) != n {
		t.Errorf("embedded %d modules, the folder has %d", len(names), n)
	}
	for _, want := range []string{"main.lua", "ikemen_storage_guard.lua"} {
		if _, err := fs.Stat(FS, want); err != nil {
			t.Errorf("%s is not embedded", want)
		}
	}
}

// TestMainRequiresGuardFirst: main.lua requires the storage guard before the other modules.
func TestMainRequiresGuardFirst(t *testing.T) {
	b, err := fs.ReadFile(FS, "main.lua")
	if err != nil {
		t.Fatal(err)
	}
	first := ""
	for _, line := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(line, "require(") {
			first = line
			break
		}
	}
	if first != `require("ikemen_storage_guard")` {
		t.Errorf("first require: %q", first)
	}
}

// guardState loads ikemen_storage_guard.lua with the stand-in nakama module
// (luaharness_test.go), and returns the hooks it registers: the request
// hooks and the realtime ones, by name.
func guardState(t *testing.T) (*lua.LState, map[string]*lua.LFunction) {
	t.Helper()
	h := newLuaHarness(t)
	h.run(t, `guard = require("ikemen_storage_guard")`)
	hooks := map[string]*lua.LFunction{}
	for _, name := range []string{"req_before", "rt_before"} {
		h.l.GetGlobal(name).(*lua.LTable).ForEach(func(k, v lua.LValue) {
			if fn, ok := v.(*lua.LFunction); ok {
				hooks[k.String()] = fn
			}
		})
	}
	return h.l, hooks
}

// call runs a hook with a context (env) and a payload built in Lua, and returns the error
// message and code ("" when the request passes) and whether the payload came back.
func call(t *testing.T, l *lua.LState, hook *lua.LFunction, env, payload string) (msg string, code int, passed bool) {
	t.Helper()
	ctx, err := eval(l, "return {user_id = 'u1', env = "+env+"}")
	if err != nil {
		t.Fatal(err)
	}
	p, err := eval(l, "return "+payload)
	if err != nil {
		t.Fatal(err)
	}
	err = l.CallByParam(lua.P{Fn: hook, NRet: 1, Protect: true}, ctx, p)
	if err != nil {
		apiErr, ok := err.(*lua.ApiError)
		if !ok {
			t.Fatalf("unexpected error %v", err)
		}
		tbl, ok := apiErr.Object.(*lua.LTable)
		if !ok {
			t.Fatalf("error is not {message, code}: %v", apiErr.Object)
		}
		return tbl.RawGetInt(1).String(), int(lua.LVAsNumber(tbl.RawGetInt(2))), false
	}
	ret := l.Get(-1)
	l.Pop(1)
	return "", 0, ret == p
}

func eval(l *lua.LState, code string) (lua.LValue, error) {
	if err := l.DoString("__v = (function() " + code + " end)()"); err != nil {
		return nil, err
	}
	return l.GetGlobal("__v"), nil
}

func TestStorageGuard(t *testing.T) {
	l, hooks := guardState(t)
	write, del := hooks["WriteStorageObjects"], hooks["DeleteStorageObjects"]
	if write == nil || del == nil {
		t.Fatalf("hooks registered: %v", hooks)
	}
	const server, other = "That collection belongs to the server", "Players cannot store objects on this server"
	cases := []struct {
		name    string
		hook    *lua.LFunction
		env     string
		payload string
		refused string
	}{
		{"write rating", write, "{}", `{objects = {{collection = "ikemen_rating", key = "mygame", value = "{}"}}}`, server},
		{"write ranked set", write, "{}", `{objects = {{collection = "notes", key = "a"}, {collection = "ikemen_ranked_sets", key = "m"}}}`, server},
		{"write other case", write, "{}", `{objects = {{collection = "IKEMEN_Rating", key = "mygame"}}}`, server},
		{"delete rating", del, "{}", `{object_ids = {{collection = "ikemen_rating", key = "mygame"}}}`, server},
		{"write tournament", write, "{}", `{objects = {{collection = "ikemen_tournament", key = "t1", value = "{}"}}}`, server},
		{"delete tournament index", del, `{IKEMEN_STORAGE_GUARD = "server"}`, `{object_ids = {{collection = "ikemen_tournament_index", key = "t1"}}}`, server},
		{"write tournament venue", write, "{}", `{objects = {{collection = "ikemen_tournament_venue", key = "t1", value = "{}"}}}`, server},
		{"delete tournament venue", del, `{IKEMEN_STORAGE_GUARD = "server"}`, `{object_ids = {{collection = "ikemen_tournament_venue", key = "t1"}}}`, server},
		// server-network-2: the game stores nothing itself, so every other
		// collection is refused too.
		{"write own notes", write, "{}", `{objects = {{collection = "notes", key = "a", value = "{}"}}}`, other},
		{"collection named ikemen", write, "{}", `{objects = {{collection = "ikemen", key = "a"}}}`, other},
		{"delete own notes", del, "{}", `{object_ids = {{collection = "notes", key = "a"}}}`, other},
		{"odd object", write, "{}", `{objects = {"x", 5, {collection = 7}}}`, other},
		{"objects as a map", write, "{}", `{objects = {x = {collection = "notes"}}}`, other},
		{"empty write", write, "{}", `{objects = {}}`, ""},
		{"no objects field", write, "{}", `{}`, ""},
		{"nil env", write, "nil", `{objects = {{collection = "ikemen_rating", key = "x"}}}`, server},
		{"guard off", write, `{IKEMEN_STORAGE_GUARD = "off"}`, `{objects = {{collection = "ikemen_rating", key = "x"}}}`, ""},
		{"guard off, notes", write, `{IKEMEN_STORAGE_GUARD = "off"}`, `{objects = {{collection = "notes", key = "x"}}}`, ""},
		{"guard other value", write, `{IKEMEN_STORAGE_GUARD = "0"}`, `{objects = {{collection = "ikemen_rating", key = "x"}}}`, server},
		// IKEMEN_STORAGE_GUARD=server: only the server's collections, as
		// older modules did.
		{"server only, notes", write, `{IKEMEN_STORAGE_GUARD = "server"}`, `{objects = {{collection = "notes", key = "a"}}}`, ""},
		{"server only, delete notes", del, `{IKEMEN_STORAGE_GUARD = "server"}`, `{object_ids = {{collection = "notes", key = "a"}}}`, ""},
		{"server only, rating", write, `{IKEMEN_STORAGE_GUARD = "server"}`, `{objects = {{collection = "ikemen_rating", key = "x"}}}`, server},
	}
	for _, c := range cases {
		msg, code, passed := call(t, l, c.hook, c.env, c.payload)
		if c.refused != "" {
			if passed || code != 7 || msg != c.refused {
				t.Errorf("%s: msg %q code %d passed %v, want PERMISSION_DENIED %q", c.name, msg, code, passed, c.refused)
			}
		} else if !passed {
			t.Errorf("%s: refused (%q %d), want the payload back", c.name, msg, code)
		}
	}
}

// server-network-2: groups and friends are refused (unless IKEMEN_SOCIAL=on),
// chat channels are joined without persistence (unless
// IKEMEN_CHAT_PERSIST=on), and chat messages are limited in size and rate.
func TestSocialAndChatGuard(t *testing.T) {
	l, hooks := guardState(t)
	for _, name := range []string{"CreateGroup", "JoinGroup", "AddFriends", "AddGroupUsers", "UpdateGroup"} {
		hook := hooks[name]
		if hook == nil {
			t.Fatalf("no %s hook: %v", name, hooks)
		}
		if _, code, passed := call(t, l, hook, "{}", `{name = "x"}`); passed || code != 7 {
			t.Errorf("%s: code %d passed %v, want refused", name, code, passed)
		}
		if _, _, passed := call(t, l, hook, `{IKEMEN_SOCIAL = "on"}`, `{name = "x"}`); !passed {
			t.Errorf("%s with IKEMEN_SOCIAL=on refused", name)
		}
	}
	join := hooks["ChannelJoin"]
	if join == nil {
		t.Fatal("no ChannelJoin hook")
	}
	persistence := func(env string) lua.LValue {
		p, err := eval(l, `return {channel_join = {target = "room", type = 1, persistence = true}}`)
		if err != nil {
			t.Fatal(err)
		}
		ctx, _ := eval(l, "return {user_id = 'u1', env = "+env+"}")
		if err := l.CallByParam(lua.P{Fn: join, NRet: 1, Protect: true}, ctx, p); err != nil {
			t.Fatal(err)
		}
		ret := l.Get(-1)
		l.Pop(1)
		return ret.(*lua.LTable).RawGetString("channel_join").(*lua.LTable).RawGetString("persistence")
	}
	if got := persistence("{}"); got != lua.LFalse {
		t.Errorf("persistence after the hook: %v", got)
	}
	if got := persistence(`{IKEMEN_CHAT_PERSIST = "on"}`); got != lua.LTrue {
		t.Errorf("persistence with IKEMEN_CHAT_PERSIST=on: %v", got)
	}
	send := hooks["ChannelMessageSend"]
	if send == nil {
		t.Fatal("no ChannelMessageSend hook")
	}
	if _, code, passed := call(t, l, send, "{}", `{channel_message_send = {channel_id = "c", content = string.rep("x", 4096)}}`); passed || code != 3 {
		t.Errorf("a 4 KB chat message: code %d passed %v", code, passed)
	}
	for i := 1; i <= 20; i++ {
		if msg, code, passed := call(t, l, send, "{}", `{channel_message_send = {channel_id = "c", content = '{"message":"hi"}'}}`); !passed {
			t.Fatalf("chat message %d refused: %q %d", i, msg, code)
		}
	}
	if _, code, passed := call(t, l, send, "{}", `{channel_message_send = {channel_id = "c", content = '{"message":"hi"}'}}`); passed || code != 8 {
		t.Errorf("21st chat message in 10 s: code %d passed %v", code, passed)
	}
}
