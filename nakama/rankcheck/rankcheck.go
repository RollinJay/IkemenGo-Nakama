// Package rankcheck is the offline check of a server's ranking settings,
// shared by the engine (-server-check-ranking, -server-describe-ranking)
// and ikemen-host. It runs the server modules' own validator
// (ikemen_ranking.lua, with ikemen_levels.lua) in gopher-lua, of which the
// Lua of Nakama's runtime is a fork, with a small stand-in for Nakama's
// runtime module, so it reports exactly what Nakama would log when it
// starts.
//
// The logic is a copy of src/nakama_luacheck.go at origin/main 4bd224c0,
// with its output unchanged; the engine's file turns into thin wrappers
// around this package. One difference: the modules run in a sandbox like
// Nakama's (no io, no os beyond the clock functions, no dofile/loadfile)
// with a time limit, because a regional host checks modules that a game's
// creator wrote, and Nakama itself never gives them more.
package rankcheck

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	lua "github.com/yuin/gopher-lua"
)

// LuaToGo converts a Lua value to what encoding/json writes, as Nakama's
// json_encode does: a table with only list items is an array, any other an
// object.
func LuaToGo(v lua.LValue) any {
	switch v := v.(type) {
	case lua.LBool:
		return bool(v)
	case lua.LNumber:
		return float64(v)
	case lua.LString:
		return string(v)
	case *lua.LTable:
		if n := v.MaxN(); n > 0 {
			list := make([]any, 0, n)
			for i := 1; i <= n; i++ {
				list = append(list, LuaToGo(v.RawGetInt(i)))
			}
			return list
		}
		obj := map[string]any{}
		v.ForEach(func(k, e lua.LValue) { obj[k.String()] = LuaToGo(e) })
		return obj
	}
	return nil
}

// JSONToLua converts a decoded JSON value to Lua, as Nakama's json_decode
// does (null is nil).
func JSONToLua(l *lua.LState, v any) lua.LValue {
	switch v := v.(type) {
	case nil:
		return lua.LNil
	case bool:
		return lua.LBool(v)
	case float64:
		return lua.LNumber(v)
	case string:
		return lua.LString(v)
	case []any:
		t := l.NewTable()
		for _, e := range v {
			t.Append(JSONToLua(l, e))
		}
		return t
	case map[string]any:
		t := l.NewTable()
		for k, e := range v {
			t.RawSetString(k, JSONToLua(l, e))
		}
		return t
	}
	return lua.LNil
}

// nakamaModule is the stand-in for Nakama's runtime module that the pure
// modules need: JSON, the logger (into logs), sha256 and the time.
// run_once and the register functions do nothing.
func nakamaModule(logs *[]string) lua.LGFunction {
	return func(l *lua.LState) int {
		nk := l.NewTable()
		set := func(name string, fn lua.LGFunction) { nk.RawSetString(name, l.NewFunction(fn)) }
		set("json_decode", func(l *lua.LState) int {
			var v any
			if err := json.Unmarshal([]byte(l.CheckString(1)), &v); err != nil {
				l.RaiseError("json_decode: %v", err)
			}
			l.Push(JSONToLua(l, v))
			return 1
		})
		set("json_encode", func(l *lua.LState) int {
			b, err := json.Marshal(LuaToGo(l.Get(1)))
			if err != nil {
				l.RaiseError("json_encode: %v", err)
			}
			l.Push(lua.LString(b))
			return 1
		})
		for _, name := range []string{"logger_debug", "logger_info", "logger_warn", "logger_error"} {
			set(name, func(l *lua.LState) int {
				*logs = append(*logs, name+": "+l.CheckString(1))
				return 0
			})
		}
		set("sha256_hash", func(l *lua.LState) int {
			sum := sha256.Sum256([]byte(l.CheckString(1)))
			l.Push(lua.LString(hex.EncodeToString(sum[:])))
			return 1
		})
		set("time", func(l *lua.LState) int {
			l.Push(lua.LNumber(time.Now().UnixMilli()))
			return 1
		})
		nothing := func(l *lua.LState) int { return 0 }
		for _, name := range []string{"run_once", "register_rpc", "register_rt_before", "register_matchmaker_matched"} {
			set(name, nothing)
		}
		l.Push(nk)
		return 1
	}
}

// Check runs ikemen_ranking.lua's check in modulesDir with the runtime.env
// values env (IKEMEN_RANKING, IKEMEN_LEVELS, ...): the problems (each a
// warning) and the settings of each game, as the server logs them (without
// the "ikemen ranking: " prefix). modulesDir must hold ikemen_ranking.lua
// and ikemen_levels.lua.
func Check(modulesDir string, env map[string]string) (problems, lines []string, err error) {
	var logs []string
	l, done, err := modulesState(modulesDir, &logs)
	if err != nil {
		return nil, nil, err
	}
	defer done()
	envTable := l.NewTable()
	for k, v := range env {
		if v != "" {
			envTable.RawSetString(k, lua.LString(v))
		}
	}
	l.SetGlobal("check_env", envTable)
	// ikemen_rating.lua hands over its GAME_CONFIG when it loads; without it
	// the lines leave GAME_CONFIG out, and say so.
	if err := l.DoString(`check_rating_ok, check_rating_err = pcall(require, "ikemen_rating")`); err != nil {
		return nil, nil, err
	}
	if err := l.DoString(`check_problems, check_lines = require("ikemen_ranking").check(check_env, true)`); err != nil {
		return nil, nil, err
	}
	if l.GetGlobal("check_rating_ok") != lua.LTrue {
		if t, ok := l.GetGlobal("check_lines").(*lua.LTable); ok {
			t.Append(lua.LString("(GAME_CONFIG of ikemen_rating.lua is not included: " + l.GetGlobal("check_rating_err").String() + ")"))
		}
	}
	collect := func(name string) []string {
		var out []string
		if t, ok := l.GetGlobal(name).(*lua.LTable); ok {
			for i := 1; i <= t.Len(); i++ {
				out = append(out, t.RawGetInt(i).String())
			}
		}
		return out
	}
	return collect("check_problems"), collect("check_lines"), nil
}

// IsWholeRanking tells whether a ranking object is a whole IKEMEN_RANKING
// value (it has default or games; ikemen_ranking.lua reports its other
// keys) rather than one entry, the default.
func IsWholeRanking[V any](obj map[string]V) bool {
	_, hasDefault := obj["default"]
	_, hasGames := obj["games"]
	return hasDefault || hasGames
}

// EnvFromJSON is a ranking value (a profile's or GameSettings' ranking) as
// IKEMEN_RANKING takes it: an object with default or games is the whole
// value, any other object one entry, the default. Empty or null: "" (the
// modules' built-in settings). Not an object: the text as it is (the check
// says so). Compact JSON.
func EnvFromJSON(raw []byte) string {
	text := strings.TrimSpace(string(raw))
	if text == "" || text == "null" {
		return ""
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		return text
	}
	var b bytes.Buffer
	if err := json.Compact(&b, raw); err != nil {
		return text
	}
	if IsWholeRanking(obj) {
		return b.String()
	}
	return `{"default":` + b.String() + `}`
}

var yamlEnvItem = regexp.MustCompile(`^\s*-\s*(.+?)\s*$`)

// RuntimeEnvFromYAML reads the runtime.env items of a Nakama settings file
// written as these are (one quoted NAME=value per line): the IKEMEN_*
// values by name.
func RuntimeEnvFromYAML(text string) map[string]string {
	env := map[string]string{}
	for _, line := range strings.Split(text, "\n") {
		m := yamlEnvItem.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		item := m[1]
		switch {
		case strings.HasPrefix(item, "'") && strings.HasSuffix(item, "'") && len(item) >= 2:
			item = strings.ReplaceAll(item[1:len(item)-1], "''", "'")
		case strings.HasPrefix(item, `"`):
			var s string
			if json.Unmarshal([]byte(item), &s) != nil {
				continue
			}
			item = s
		}
		if name, value, ok := strings.Cut(item, "="); ok && strings.HasPrefix(name, "IKEMEN_") {
			env[name] = value
		}
	}
	return env
}

// runTimeout bounds how long the modules may run in one Check or Describe
// (the fork's modules take milliseconds), so a module that loops cannot
// hang a server's start.
var runTimeout = 20 * time.Second

// sandboxOS are the os functions the modules get, as in Nakama's runtime.
var sandboxOS = []string{"clock", "date", "difftime", "time"}

// openSandbox opens the Lua libraries of Nakama's runtime: package, base
// (without dofile and loadfile), table, string, math and the clock
// functions of os. There is no io, debug, channel or coroutine library, and
// no os.execute, os.remove, os.getenv and the like.
func openSandbox(l *lua.LState) {
	for _, lib := range []struct {
		name string
		open lua.LGFunction
	}{
		{lua.LoadLibName, lua.OpenPackage},
		{lua.BaseLibName, lua.OpenBase},
		{lua.TabLibName, lua.OpenTable},
		{lua.StringLibName, lua.OpenString},
		{lua.MathLibName, lua.OpenMath},
		{lua.OsLibName, lua.OpenOs},
	} {
		l.Push(l.NewFunction(lib.open))
		l.Push(lua.LString(lib.name))
		l.Call(1, 0)
	}
	full, _ := l.GetGlobal(lua.OsLibName).(*lua.LTable)
	osTable := l.NewTable()
	for _, name := range sandboxOS {
		if full != nil {
			osTable.RawSetString(name, full.RawGetString(name))
		}
	}
	l.SetGlobal(lua.OsLibName, osTable)
	// require("os") reads package.loaded, which still holds the full table.
	if loaded, ok := l.GetField(l.Get(lua.RegistryIndex), "_LOADED").(*lua.LTable); ok {
		loaded.RawSetString(lua.OsLibName, osTable)
	}
	for _, name := range []string{"dofile", "loadfile"} {
		l.SetGlobal(name, lua.LNil)
	}
}

// modulesState loads ikemen_ranking.lua (and ikemen_levels.lua, which it
// requires) from modulesDir into a new sandboxed Lua state (openSandbox)
// with the stand-in runtime module and a runTimeout deadline. The caller
// calls done, which closes the state. A missing folder is told apart from
// older modules (a folder without ikemen_ranking.lua).
func modulesState(modulesDir string, logs *[]string) (l *lua.LState, done func(), err error) {
	if fi, err := os.Stat(modulesDir); err != nil || !fi.IsDir() {
		return nil, nil, fmt.Errorf("%s: no such folder (give the folder your server's modules are in)", modulesDir)
	}
	if _, err := os.Stat(filepath.Join(modulesDir, "ikemen_ranking.lua")); err != nil {
		return nil, nil, fmt.Errorf("%s has no ikemen_ranking.lua: these server modules are older than the ranking settings", modulesDir)
	}
	l = lua.NewState(lua.Options{SkipOpenLibs: true})
	openSandbox(l)
	ctx, cancel := context.WithTimeout(context.Background(), runTimeout)
	l.SetContext(ctx)
	done = func() {
		l.Close()
		cancel()
	}
	l.PreloadModule("nakama", nakamaModule(logs))
	if err := l.DoString(fmt.Sprintf("package.path = %q", filepath.ToSlash(filepath.Join(modulesDir, "?.lua")))); err != nil {
		done()
		return nil, nil, err
	}
	return l, done, nil
}

// describeListKeys are the fields of Describe's JSON that are lists even
// when empty (Lua has one kind of table for both).
var describeListKeys = map[string]bool{"titles": true, "values": true, "fields": true, "list": true, "division_names": true}

// describeLists turns the empty objects of describeListKeys fields into
// empty lists, through the whole value.
func describeLists(v any) any {
	switch v := v.(type) {
	case map[string]any:
		for k, e := range v {
			if m, ok := e.(map[string]any); ok && len(m) == 0 && describeListKeys[k] {
				v[k] = []any{}
				continue
			}
			v[k] = describeLists(e)
		}
	case []any:
		for i, e := range v {
			v[i] = describeLists(e)
		}
	}
	return v
}

// Describe is what ikemen_ranking.lua in modulesDir tells about its
// settings (describe_data): the schema with each field's type, range,
// label and help, the presets, the title conditions, the tier presets and
// the limits, as indented JSON. Forms are built from it, so their ranges
// are the modules' own. Ikemen_GO -server-describe-ranking prints exactly
// these bytes followed by one newline.
func Describe(modulesDir string) ([]byte, error) {
	var logs []string
	l, done, err := modulesState(modulesDir, &logs)
	if err != nil {
		return nil, err
	}
	defer done()
	if err := l.DoString(`describe_out = require("ikemen_ranking").describe_data()`); err != nil {
		return nil, err
	}
	return json.MarshalIndent(describeLists(LuaToGo(l.GetGlobal("describe_out"))), "", "  ")
}
