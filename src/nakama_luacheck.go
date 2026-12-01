package main

// The offline check of a server's ranking settings: Ikemen_GO
// -server-check-ranking runs the server modules' own validator
// (nakama/modules/ikemen_ranking.lua, with ikemen_levels.lua) in gopher-lua,
// of which the Lua of Nakama's runtime is a fork, with a small stand-in for
// Nakama's runtime module. It prints the lines Nakama would log when it
// starts, so a runner sees what is wrong before restarting the server.
// -server runs the same check on its profile's settings.

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	lua "github.com/yuin/gopher-lua"
)

// luaToGo converts a Lua value to what encoding/json writes, as Nakama's
// json_encode does: a table with only list items is an array, any other an
// object.
func luaToGo(v lua.LValue) any {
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
				list = append(list, luaToGo(v.RawGetInt(i)))
			}
			return list
		}
		obj := map[string]any{}
		v.ForEach(func(k, e lua.LValue) { obj[k.String()] = luaToGo(e) })
		return obj
	}
	return nil
}

// jsonToLua converts a decoded JSON value to Lua, as Nakama's json_decode
// does (null is nil).
func jsonToLua(l *lua.LState, v any) lua.LValue {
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
			t.Append(jsonToLua(l, e))
		}
		return t
	case map[string]any:
		t := l.NewTable()
		for k, e := range v {
			t.RawSetString(k, jsonToLua(l, e))
		}
		return t
	}
	return lua.LNil
}

// luacheckNakama is the stand-in for Nakama's runtime module that the
// pure modules need: JSON, the logger (into logs), sha256 and the time.
// run_once and the register functions do nothing.
func luacheckNakama(logs *[]string) lua.LGFunction {
	return func(l *lua.LState) int {
		nk := l.NewTable()
		set := func(name string, fn lua.LGFunction) { nk.RawSetString(name, l.NewFunction(fn)) }
		set("json_decode", func(l *lua.LState) int {
			var v any
			if err := json.Unmarshal([]byte(l.CheckString(1)), &v); err != nil {
				l.RaiseError("json_decode: %v", err)
			}
			l.Push(jsonToLua(l, v))
			return 1
		})
		set("json_encode", func(l *lua.LState) int {
			b, err := json.Marshal(luaToGo(l.Get(1)))
			if err != nil {
				l.RaiseError("json_encode: %v", err)
			}
			l.Push(lua.LString(b))
			return 1
		})
		for _, name := range []string{"logger_debug", "logger_info", "logger_warn", "logger_error"} {
			name := name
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

// checkRankingSettings runs ikemen_ranking.lua's check in modulesDir with
// the runtime.env values env (IKEMEN_RANKING, IKEMEN_LEVELS, ...): the
// problems (each a warning) and the settings of each game, as the server
// logs them (without the "ikemen ranking: " prefix).
func checkRankingSettings(modulesDir string, env map[string]string) (problems, lines []string, err error) {
	var logs []string
	l, err := rankingModulesState(modulesDir, &logs)
	if err != nil {
		return nil, nil, err
	}
	defer l.Close()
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

// rankingIsWhole tells whether a ranking object is a whole IKEMEN_RANKING
// value (it has default or games; ikemen_ranking.lua reports its other
// keys) rather than one entry, the default.
func rankingIsWhole[V any](obj map[string]V) bool {
	_, hasDefault := obj["default"]
	_, hasGames := obj["games"]
	return hasDefault || hasGames
}

// rankingEnvFromJSON is a ranking value as IKEMEN_RANKING takes it: an
// object with default or games is the whole value, any other object one
// entry, the default. Not an object: the text as it is (the check says so).
// Compact JSON.
func rankingEnvFromJSON(raw []byte) string {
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
	if rankingIsWhole(obj) {
		return b.String()
	}
	return `{"default":` + b.String() + `}`
}

var yamlEnvItem = regexp.MustCompile(`^\s*-\s*(.+?)\s*$`)

// runtimeEnvFromYAML reads the runtime.env items of a Nakama settings file
// written as these are (one quoted NAME=value per line): the values by name.
func runtimeEnvFromYAML(text string) map[string]string {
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

// rankingCheckInput reads what -server-check-ranking checks: a Nakama
// settings file (.yml, .yaml) with runtime.env items, a server profile
// (JSON with a ranking field, or with the profile's other fields), or an
// IKEMEN_RANKING value (JSON). Returns the runtime.env values and the
// profile, when the file is one.
func rankingCheckInput(path string) (map[string]string, *IkemenServerConfig, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, err
	}
	switch strings.ToLower(filepath.Ext(path)) {
	case ".yml", ".yaml":
		return runtimeEnvFromYAML(string(data)), nil, nil
	}
	var obj map[string]json.RawMessage
	if json.Unmarshal(data, &obj) == nil {
		_, hasRanking := obj["ranking"]
		_, hasVersion := obj["version"]
		_, hasModules := obj["nakama_modules"]
		if hasRanking || hasVersion || hasModules {
			var cfg IkemenServerConfig
			if err := json.Unmarshal(data, &cfg); err != nil {
				return nil, nil, fmt.Errorf("parse server config %q: %w", path, err)
			}
			return map[string]string{"IKEMEN_RANKING": rankingEnv(cfg)}, &cfg, nil
		}
	}
	return map[string]string{"IKEMEN_RANKING": rankingEnvFromJSON(data)}, nil, nil
}

// profileModulesDir is the folder of a profile's server modules, as -server
// hands it to Nakama.
func profileModulesDir(cfg IkemenServerConfig) string {
	cfg = normalizeServerConfig(cfg)
	modules := cfg.NakamaModules
	if !filepath.IsAbs(modules) {
		modules = filepath.Join(cfg.workDir(), modules)
	}
	return absServerPath(modules)
}

// runRankingCheck is -server-check-ranking: target is the file to check
// ("" or "true": the profile of -server-config, save/server.json by
// default), with the server modules in modulesDir (-server-modules; "": the
// profile's). Returns the exit status: 0 when the settings have no
// problems, 1 when they have, 2 when they cannot be checked.
func runRankingCheck(target, profilePath, modulesDir string, out io.Writer) int {
	var env map[string]string
	var cfg *IkemenServerConfig
	var err error
	what := target
	if target == "" || target == "true" {
		what = resolveServerPath(profilePath)
		var c IkemenServerConfig
		if c, err = readIkemenServerConfig(profilePath); err == nil {
			cfg = &c
		}
	} else {
		env, cfg, err = rankingCheckInput(target)
	}
	if err != nil {
		fmt.Fprintln(out, "ranking check:", err)
		return 2
	}
	note := ""
	if cfg != nil {
		// A profile: with the IKEMEN_* values of its own Nakama settings
		// file, which -server hands Nakama too.
		configPath, found := profileNakamaConfig(normalizeServerConfig(*cfg))
		if !found {
			configPath = ""
		}
		env, note = rankingCheckEnv(*cfg, configPath)
	}
	modules := ""
	switch {
	case modulesDir != "":
		modules = absServerPath(modulesDir)
	case cfg != nil:
		modules = profileModulesDir(*cfg)
	default:
		if c, err := readIkemenServerConfig(profilePath); err == nil {
			modules = profileModulesDir(c)
		} else {
			modules = profileModulesDir(IkemenServerConfig{})
		}
	}
	problems, lines, err := checkRankingSettings(modules, env)
	if err != nil {
		fmt.Fprintln(out, "ranking check:", err)
		return 2
	}
	fmt.Fprintf(out, "Ranking settings of %s, checked with the modules in %s:\n", what, modules)
	if env["IKEMEN_RANKING"] == "" {
		fmt.Fprintln(out, "(no IKEMEN_RANKING: the built-in settings)")
	}
	if note != "" {
		fmt.Fprintln(out, "WARNING: ranking:", note)
	}
	for _, p := range problems {
		fmt.Fprintln(out, "WARNING: ikemen ranking:", p)
	}
	for _, line := range lines {
		fmt.Fprintln(out, "ikemen ranking:", line)
	}
	if len(problems) > 0 {
		fmt.Fprintf(out, "%d problem(s): the server would start, leaving out what is wrong (above).\n", len(problems))
		return 1
	}
	fmt.Fprintln(out, "No problems.")
	return 0
}

// rankingModulesState loads ikemen_ranking.lua (and ikemen_levels.lua,
// which it requires) from modulesDir into a new Lua state with the
// stand-in runtime module. The caller closes it. A missing folder is told
// apart from older modules (a folder without ikemen_ranking.lua).
func rankingModulesState(modulesDir string, logs *[]string) (*lua.LState, error) {
	if fi, err := os.Stat(modulesDir); err != nil || !fi.IsDir() {
		return nil, fmt.Errorf("%s: no such folder (give the folder your server's modules are in)", modulesDir)
	}
	if _, err := os.Stat(filepath.Join(modulesDir, "ikemen_ranking.lua")); err != nil {
		return nil, fmt.Errorf("%s has no ikemen_ranking.lua: these server modules are older than the ranking settings", modulesDir)
	}
	l := lua.NewState()
	l.PreloadModule("nakama", luacheckNakama(logs))
	if err := l.DoString(fmt.Sprintf("package.path = %q", filepath.ToSlash(filepath.Join(modulesDir, "?.lua")))); err != nil {
		l.Close()
		return nil, err
	}
	return l, nil
}

// describeListKeys are the fields of -server-describe-ranking's JSON that
// are lists even when empty (Lua has one kind of table for both).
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

// describeRanking is what ikemen_ranking.lua in modulesDir tells about its
// settings (describe_data): the schema with each field's type, range,
// label and help, the presets, the title conditions, the tier presets and
// the limits, as indented JSON. The control windows build their ranking
// forms from it, so their ranges are the modules' own.
func describeRanking(modulesDir string) ([]byte, error) {
	var logs []string
	l, err := rankingModulesState(modulesDir, &logs)
	if err != nil {
		return nil, err
	}
	defer l.Close()
	if err := l.DoString(`describe_out = require("ikemen_ranking").describe_data()`); err != nil {
		return nil, err
	}
	return json.MarshalIndent(describeLists(luaToGo(l.GetGlobal("describe_out"))), "", "  ")
}

// runRankingDescribe is -server-describe-ranking: it prints describeRanking
// for the server modules in modulesDir (the flag's own value or
// -server-modules; "": those of the profile of -server-config, else the
// default modules). Returns the exit status: 0, or 2 when the modules
// cannot tell.
func runRankingDescribe(modulesDir, profilePath string, out, errOut io.Writer) int {
	modules := ""
	switch {
	case modulesDir != "":
		modules = absServerPath(modulesDir)
	default:
		if c, err := readIkemenServerConfig(profilePath); err == nil {
			modules = profileModulesDir(c)
		} else {
			modules = profileModulesDir(IkemenServerConfig{})
		}
	}
	data, err := describeRanking(modules)
	if err != nil {
		fmt.Fprintln(errOut, "ranking describe:", err)
		return 2
	}
	out.Write(append(data, '\n'))
	return 0
}

// serverModulesFlag is -server-modules: the server modules folder the
// ranking check and describe use in place of the profile's ("" when not
// given).
func serverModulesFlag() string {
	v := strings.TrimSpace(sys.cmdFlags["-server-modules"])
	if v == "true" {
		return ""
	}
	return v
}
