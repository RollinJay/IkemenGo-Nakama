package main

// The offline check of a server's ranking settings: Ikemen_GO
// -server-check-ranking runs the server modules' own validator
// (nakama/modules/ikemen_ranking.lua, with ikemen_levels.lua) through
// nakama/rankcheck, which ikemen-host shares, and prints the lines Nakama
// would log when it starts, so a runner sees what is wrong before
// restarting the server. -server runs the same check on its profile's
// settings. The functions below the helpers are the engine's own: reading
// the check's input, the profile's modules folder and the flags' output.

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	lua "github.com/yuin/gopher-lua"

	"github.com/ikemen-engine/Ikemen-GO/nakama/rankcheck"
)

// luaToGo converts a Lua value to what encoding/json writes, as Nakama's
// json_encode does (rankcheck.LuaToGo).
func luaToGo(v lua.LValue) any { return rankcheck.LuaToGo(v) }

// jsonToLua converts a decoded JSON value to Lua, as Nakama's json_decode
// does (rankcheck.JSONToLua).
func jsonToLua(l *lua.LState, v any) lua.LValue { return rankcheck.JSONToLua(l, v) }

// checkRankingSettings runs ikemen_ranking.lua's check in modulesDir with
// the runtime.env values env (rankcheck.Check).
func checkRankingSettings(modulesDir string, env map[string]string) (problems, lines []string, err error) {
	return rankcheck.Check(modulesDir, env)
}

// rankingIsWhole tells whether a ranking object is a whole IKEMEN_RANKING
// value rather than one entry, the default (rankcheck.IsWholeRanking).
func rankingIsWhole[V any](obj map[string]V) bool { return rankcheck.IsWholeRanking(obj) }

// rankingEnvFromJSON is a ranking value as IKEMEN_RANKING takes it
// (rankcheck.EnvFromJSON).
func rankingEnvFromJSON(raw []byte) string { return rankcheck.EnvFromJSON(raw) }

// runtimeEnvFromYAML reads the IKEMEN_* runtime.env items of a Nakama
// settings file (rankcheck.RuntimeEnvFromYAML).
func runtimeEnvFromYAML(text string) map[string]string { return rankcheck.RuntimeEnvFromYAML(text) }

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

// describeRanking is what ikemen_ranking.lua in modulesDir tells about its
// settings, as indented JSON (rankcheck.Describe).
func describeRanking(modulesDir string) ([]byte, error) { return rankcheck.Describe(modulesDir) }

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
