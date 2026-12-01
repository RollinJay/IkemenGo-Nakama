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

// guardState loads ikemen_storage_guard.lua with a stand-in nakama module that records the
// hooks it registers.
func guardState(t *testing.T) (*lua.LState, map[string]*lua.LFunction) {
	t.Helper()
	l := lua.NewState()
	t.Cleanup(l.Close)
	hooks := map[string]*lua.LFunction{}
	l.PreloadModule("nakama", func(l *lua.LState) int {
		nk := l.NewTable()
		l.SetField(nk, "register_req_before", l.NewFunction(func(l *lua.LState) int {
			hooks[l.CheckString(2)] = l.CheckFunction(1)
			return 0
		}))
		l.Push(nk)
		return 1
	})
	src, err := fs.ReadFile(FS, "ikemen_storage_guard.lua")
	if err != nil {
		t.Fatal(err)
	}
	if err := l.DoString(string(src)); err != nil {
		t.Fatal(err)
	}
	return l, hooks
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
	cases := []struct {
		name    string
		hook    *lua.LFunction
		env     string
		payload string
		refused bool
	}{
		{"write rating", write, "{}", `{objects = {{collection = "ikemen_rating", key = "mygame", value = "{}"}}}`, true},
		{"write ranked set", write, "{}", `{objects = {{collection = "notes", key = "a"}, {collection = "ikemen_ranked_sets", key = "m"}}}`, true},
		{"write other case", write, "{}", `{objects = {{collection = "IKEMEN_Rating", key = "mygame"}}}`, true},
		{"delete rating", del, "{}", `{object_ids = {{collection = "ikemen_rating", key = "mygame"}}}`, true},
		{"write own notes", write, "{}", `{objects = {{collection = "notes", key = "a", value = "{}"}}}`, false},
		{"collection named ikemen", write, "{}", `{objects = {{collection = "ikemen", key = "a"}}}`, false},
		{"delete own notes", del, "{}", `{object_ids = {{collection = "notes", key = "a"}}}`, false},
		{"empty write", write, "{}", `{objects = {}}`, false},
		{"no objects field", write, "{}", `{}`, false},
		{"odd object", write, "{}", `{objects = {"x", 5, {collection = 7}}}`, false},
		{"nil env", write, "nil", `{objects = {{collection = "ikemen_rating", key = "x"}}}`, true},
		{"guard off", write, `{IKEMEN_STORAGE_GUARD = "off"}`, `{objects = {{collection = "ikemen_rating", key = "x"}}}`, false},
		{"guard other value", write, `{IKEMEN_STORAGE_GUARD = "0"}`, `{objects = {{collection = "ikemen_rating", key = "x"}}}`, true},
	}
	for _, c := range cases {
		msg, code, passed := call(t, l, c.hook, c.env, c.payload)
		if c.refused {
			if passed || code != 7 || msg != "That collection belongs to the server" {
				t.Errorf("%s: msg %q code %d passed %v, want PERMISSION_DENIED", c.name, msg, code, passed)
			}
		} else if !passed {
			t.Errorf("%s: refused (%q %d), want the payload back", c.name, msg, code)
		}
	}
}
