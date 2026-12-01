package rankcheck

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	lua "github.com/yuin/gopher-lua"
)

// forkModules is the fork's server modules folder, which the goldens were
// captured with.
const forkModules = "../modules"

// The goldens in testdata were captured from Ikemen_GO built from
// origin/main 4bd224c0 (before the engine used this package):
//
//	Ikemen_GO -server-describe-ranking nakama/modules > describe.golden
//	Ikemen_GO -server-check-ranking check/<name> -server-modules nakama/modules
//
// with the first line of each check output (which names the local paths)
// left out.

func TestDescribeGolden(t *testing.T) {
	want, err := os.ReadFile(filepath.Join("testdata", "describe.golden"))
	if err != nil {
		t.Fatal(err)
	}
	got, err := Describe(forkModules)
	if err != nil {
		t.Fatal(err)
	}
	// The engine prints Describe's bytes and one newline.
	if got := append(got, '\n'); !bytes.Equal(got, want) {
		t.Fatalf("Describe differs from the engine's -server-describe-ranking output:\n%s", firstDiff(got, want))
	}
}

// engineCheckOutput formats Check's result the way -server-check-ranking
// prints it after its first line.
func engineCheckOutput(env map[string]string, problems, lines []string) string {
	var b strings.Builder
	if env["IKEMEN_RANKING"] == "" {
		fmt.Fprintln(&b, "(no IKEMEN_RANKING: the built-in settings)")
	}
	for _, p := range problems {
		fmt.Fprintln(&b, "WARNING: ikemen ranking:", p)
	}
	for _, line := range lines {
		fmt.Fprintln(&b, "ikemen ranking:", line)
	}
	if len(problems) > 0 {
		fmt.Fprintf(&b, "%d problem(s): the server would start, leaving out what is wrong (above).\n", len(problems))
	} else {
		fmt.Fprintln(&b, "No problems.")
	}
	return b.String()
}

func TestCheckGolden(t *testing.T) {
	inputs, err := filepath.Glob(filepath.Join("testdata", "check", "*.*"))
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, in := range inputs {
		ext := filepath.Ext(in)
		if ext == ".out" {
			continue
		}
		n++
		name := strings.TrimSuffix(filepath.Base(in), ext)
		t.Run(name, func(t *testing.T) {
			data, err := os.ReadFile(in)
			if err != nil {
				t.Fatal(err)
			}
			want, err := os.ReadFile(strings.TrimSuffix(in, ext) + ".out")
			if err != nil {
				t.Fatal(err)
			}
			var env map[string]string
			if ext == ".yml" {
				env = RuntimeEnvFromYAML(string(data))
			} else {
				env = map[string]string{"IKEMEN_RANKING": EnvFromJSON(data)}
			}
			problems, lines, err := Check(forkModules, env)
			if err != nil {
				t.Fatal(err)
			}
			if got := engineCheckOutput(env, problems, lines); got != string(want) {
				t.Fatalf("Check output differs from the engine's:\n got: %s\nwant: %s", got, want)
			}
		})
	}
	if n < 6 {
		t.Fatalf("only %d check goldens found", n)
	}
}

// The same expectations as src/server_manager_test.go TestServerCheckRanking,
// on Check directly.
func TestCheckLines(t *testing.T) {
	for _, c := range []struct {
		name     string
		env      map[string]string
		problems []string
		line     string
	}{
		{"k_factor", map[string]string{"IKEMEN_RANKING": EnvFromJSON([]byte(`{"preset": "elo_upset_rule", "rating": {"k_factor": 500}}`))},
			[]string{"IKEMEN_RANKING: default.rating.k_factor: 500 is more than 200; using 32 (from the preset elo_upset_rule)"},
			"default: Elo with the upset rule (the favourite loses at most K / 2; start 1000, K 32, scale 400)"},
		{"game", map[string]string{"IKEMEN_RANKING": `{"default": {"preset": "classic_elo"}, "games": {"g": {"titles": [{"name": "Veteran", "min_sets": 100, "keep": true}]}}}`},
			nil, `game "g": classic Elo (start 1000, K 32, scale 400); levels: the ratings, labelled "Rating"; titles: "Veteran" (100 sets, kept)`},
		{"levels", map[string]string{"IKEMEN_LEVELS": `{"default":{"label":"Power level","start":9001,"top":1000000000,"titles":[{"name":"God of Destruction","top":10,"min_wins":100}]}}`,
			"IKEMEN_RANKING": `{"default":{"preset":"elo_upset_rule"}}`},
			nil, `levels: Power level 9,001 at rating 1000 to 1,000,000,000 at 2000; titles: "God of Destruction" (top 10 and 100 wins)`},
		{"glicko2", map[string]string{"IKEMEN_RANKING": `{"default": {"preset": "glicko2"}}`}, nil, "default: Glicko-2"},
	} {
		t.Run(c.name, func(t *testing.T) {
			problems, lines, err := Check(forkModules, c.env)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(problems, c.problems) {
				t.Errorf("problems %q, want %q", problems, c.problems)
			}
			if !strings.Contains(strings.Join(lines, "\n"), c.line) {
				t.Errorf("lines %q lack %q", lines, c.line)
			}
		})
	}
}

func TestModulesFolderErrors(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "nonexist")
	old := t.TempDir()
	for _, c := range []struct{ dir, want, notWant string }{
		{missing, "no such folder", "are older"},
		{old, "has no ikemen_ranking.lua", ""},
	} {
		if _, _, err := Check(c.dir, nil); err == nil || !strings.Contains(err.Error(), c.want) || (c.notWant != "" && strings.Contains(err.Error(), c.notWant)) {
			t.Errorf("Check(%s): %v, want %q", c.dir, err, c.want)
		}
		if _, err := Describe(c.dir); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("Describe(%s): %v, want %q", c.dir, err, c.want)
		}
	}
}

// writeModules writes an ikemen_ranking.lua with source into a new folder.
func writeModules(t *testing.T, source string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "ikemen_ranking.lua"), []byte(source), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

// TestSandbox: modules run with Nakama's libraries only, so a creator's
// modules checked on a regional host cannot reach files or programs.
func TestSandbox(t *testing.T) {
	dir := writeModules(t, `local M = {}
function M.describe_data()
  return { io = type(io), execute = type(os.execute), required_os_execute = type(require("os").execute),
    getenv = type(os.getenv), remove = type(os.remove), dofile = type(dofile), loadfile = type(loadfile),
    debug = type(debug), coroutine = type(coroutine), channel = type(channel),
    date = type(os.date), time = type(os.time), clock = type(os.clock), difftime = type(os.difftime),
    string = type(string.format), math = type(math.floor), table = type(table.concat),
    json = type(require("nakama").json_encode) }
end
function M.check(env) return {}, { "checked" } end
return M
`)
	out, err := Describe(dir)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]string
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{
		"io": "nil", "execute": "nil", "required_os_execute": "nil", "getenv": "nil", "remove": "nil",
		"dofile": "nil", "loadfile": "nil", "debug": "nil", "coroutine": "nil", "channel": "nil",
		"date": "function", "time": "function", "clock": "function", "difftime": "function",
		"string": "function", "math": "function", "table": "function", "json": "function",
	} {
		if got[name] != want {
			t.Errorf("%s: %q, want %q", name, got[name], want)
		}
	}
	// There is no ikemen_rating.lua here, so Check adds its note line.
	_, lines, err := Check(dir, nil)
	if err != nil || len(lines) != 2 || lines[0] != "checked" || !strings.HasPrefix(lines[1], "(GAME_CONFIG of ikemen_rating.lua is not included") {
		t.Fatalf("Check in the sandbox: %q, %v", lines, err)
	}
}

// TestTimeout: modules that never return are stopped, even inside pcall.
func TestTimeout(t *testing.T) {
	old := runTimeout
	runTimeout = 200 * time.Millisecond
	defer func() { runTimeout = old }()
	dir := writeModules(t, `local M = {}
function M.describe_data() while true do end end
function M.check(env) while true do pcall(function() while true do end end) end end
return M
`)
	start := time.Now()
	if _, err := Describe(dir); err == nil {
		t.Fatal("a looping describe_data returned")
	}
	if _, _, err := Check(dir, nil); err == nil {
		t.Fatal("a looping check returned")
	}
	if d := time.Since(start); d > 10*time.Second {
		t.Fatalf("stopping the loops took %s", d)
	}
}

func TestEnvFromJSON(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"", ""},
		{"  null ", ""},
		{`{"preset": "glicko2"}`, `{"default":{"preset":"glicko2"}}`},
		{`{"default": {"preset": "glicko2"}, "games": {"g": {}}}`, `{"default":{"preset":"glicko2"},"games":{"g":{}}}`},
		{`{"games": {}}`, `{"games":{}}`},
		{`{}`, `{"default":{}}`},
		{`[1, 2]`, `[1, 2]`},
		{` "text" `, `"text"`},
	} {
		if got := EnvFromJSON([]byte(c.in)); got != c.want {
			t.Errorf("EnvFromJSON(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestRuntimeEnvFromYAML(t *testing.T) {
	text := "runtime:\n  path: /srv/modules\n  env:\n" +
		`    - 'IKEMEN_RANKING={"default":{"levels":{"label":"It''s over"}}}'` + "\n" +
		`    - "IKEMEN_RANKED_RULES={\"default\":{\"best_of\":5}}"` + "\n" +
		"    - IKEMEN_RANKED_REPLAY_DAYS=7\r\n" +
		`    - 'OTHER_SECRET=not read'` + "\n" +
		`    - "broken` + "\n" +
		"logger:\n  stdout: true\n"
	want := map[string]string{
		"IKEMEN_RANKING":            `{"default":{"levels":{"label":"It's over"}}}`,
		"IKEMEN_RANKED_RULES":       `{"default":{"best_of":5}}`,
		"IKEMEN_RANKED_REPLAY_DAYS": "7",
	}
	if got := RuntimeEnvFromYAML(text); !reflect.DeepEqual(got, want) {
		t.Fatalf("RuntimeEnvFromYAML = %q, want %q", got, want)
	}
}

func TestLuaJSONConversions(t *testing.T) {
	l := lua.NewState()
	defer l.Close()
	in := map[string]any{"a": []any{1.0, "x", true}, "b": map[string]any{}, "c": nil}
	got := LuaToGo(JSONToLua(l, in))
	want := map[string]any{"a": []any{1.0, "x", true}, "b": map[string]any{}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("round trip %#v, want %#v", got, want)
	}
	if !IsWholeRanking(map[string]int{"games": 1}) || IsWholeRanking(map[string]int{"preset": 1}) {
		t.Fatal("IsWholeRanking")
	}
}

func firstDiff(got, want []byte) string {
	g, w := strings.Split(string(got), "\n"), strings.Split(string(want), "\n")
	for i := 0; i < len(g) || i < len(w); i++ {
		var gl, wl string
		if i < len(g) {
			gl = g[i]
		}
		if i < len(w) {
			wl = w[i]
		}
		if gl != wl {
			return fmt.Sprintf("line %d:\n got: %q\nwant: %q", i+1, gl, wl)
		}
	}
	return "(same lines; different line endings?)"
}
