package nakamarun

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"testing"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/store"
	"github.com/ikemen-engine/Ikemen-GO/nakama/hostproto"
)

var update = flag.Bool("update", false, "rewrite the golden files")

func testSecrets() store.ServerSecrets {
	return store.ServerSecrets{
		HTTPKey: "0123456789abcdef0123456789abcd01", SessionKey: "0123456789abcdef0123456789abcd02",
		RefreshKey: "0123456789abcdef0123456789abcd03", ConsolePassword: "0123456789abcdef0123456789abcd04",
		ConsoleSigningKey: "0123456789abcdef0123456789abcd05", MFAKey: "0123456789abcdef0123456789abcd06",
		DBPassword: "0123456789abcdef0123456789abcd07", DBAdminPassword: "0123456789abcdef0123456789abcd08",
	}
}

func testParams(t *testing.T, title string) Params {
	t.Helper()
	root := "/data/ikemen-host"
	if runtime.GOOS == "windows" {
		root = `C:\ikemen-host`
	}
	ranking := map[string]any{"default": map[string]any{"preset": "elo_upset_rule",
		"levels": map[string]any{"label": "Power level", "start": 9001, "top": 1000000000},
		"titles": []any{map[string]any{"name": title, "top": 10, "min_wins": 100}}}}
	rb, _ := json.Marshal(ranking)
	return Params{
		ServerID: "mygame-sa", DataDir: filepath.Join(root, "servers", "mygame-sa", "nakama-data"),
		ModulesDir: filepath.Join(root, "servers", "mygame-sa", "modules"),
		APIPort:    17350, ConsolePort: 17351, PGPort: 54399, ServerKey: "4f1e8c2a9b7d3e6f0a1c5b8d",
		Secrets: testSecrets(),
		Settings: &hostproto.GameSettings{Ranking: rb,
			RankedRules: json.RawMessage(`{ "default": {"best_of": 3, "rounds": 2, "time": 99} }`),
			RankedEnv:   map[string]string{"IKEMEN_RANKED_REPLAY_DAYS": "30", "IKEMEN_RANKED_CLAIM_MINUTES": "15"}},
		RelayAddr: "mygame-sa.example.org:17360", RelaySecret: "ffeeddccbbaa99887766554433221100ffeeddccbbaa99887766554433221100",
	}
}

func TestYAMLGolden(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX paths in the golden file")
	}
	p := testParams(t, "God of Destruction")
	y, err := YAML(p)
	if err != nil {
		t.Fatal(err)
	}
	d, err := DatabaseYAML(p)
	if err != nil {
		t.Fatal(err)
	}
	got := append(append(y, "---\n"...), d...)
	path := filepath.Join("testdata", "nakama.yml.golden")
	if *update {
		os.MkdirAll("testdata", 0o755)
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(want) {
		t.Errorf("nakama.yml differs from the golden file:\n%s", got)
	}
}

// yamlDoc is what parseYAML reads: every leaf's dotted path with its decoded values (a
// sequence gives several).
type yamlDoc map[string][]string

var (
	yamlKeyRE    = regexp.MustCompile(`^( *)([a-z_]+):$`)
	yamlKVRE     = regexp.MustCompile(`^( *)([a-z_]+): (.+)$`)
	yamlItemRE   = regexp.MustCompile(`^( *)- (.+)$`)
	yamlPlainRE  = regexp.MustCompile(`^(-?[0-9]+|true|false)$`)
	yamlEscapeRE = regexp.MustCompile(`\\u([0-9a-f]{4})`)
)

// parseYAML is a strict reader of the YAML subset nakama.yml uses: block mappings, block
// sequences of scalars, double-quoted scalars, integers and booleans, two-space indents and
// whole-line comments. Anything else is an error, so a value that broke out of its scalar
// shows up either as an error or as an extra key.
func parseYAML(text string) (yamlDoc, error) {
	doc := yamlDoc{}
	var stack []string // keys of the open mappings
	for n, line := range strings.Split(strings.TrimSuffix(text, "\n"), "\n") {
		if strings.HasPrefix(line, "#") || line == "---" {
			if line == "---" {
				stack = nil
			}
			continue
		}
		indent := len(line) - len(strings.TrimLeft(line, " "))
		if indent%2 != 0 || indent/2 > len(stack) {
			return nil, fmt.Errorf("line %d: bad indent: %q", n+1, line)
		}
		level := indent / 2
		var key, value string
		item := false
		switch {
		case yamlKeyRE.MatchString(line):
			key = yamlKeyRE.FindStringSubmatch(line)[2]
			stack = append(stack[:level], key)
			continue
		case yamlKVRE.MatchString(line):
			m := yamlKVRE.FindStringSubmatch(line)
			key, value = m[2], m[3]
		case yamlItemRE.MatchString(line):
			if level == 0 || level != len(stack) {
				return nil, fmt.Errorf("line %d: sequence item outside its key", n+1)
			}
			value, item = yamlItemRE.FindStringSubmatch(line)[2], true
		default:
			return nil, fmt.Errorf("line %d: not in the subset: %q", n+1, line)
		}
		s, err := scalar(value)
		if err != nil {
			return nil, fmt.Errorf("line %d: %v", n+1, err)
		}
		var path string
		if item {
			path = strings.Join(stack[:level], ".") + "[]"
		} else {
			stack = stack[:level]
			path = strings.Join(append(append([]string(nil), stack...), key), ".")
		}
		doc[path] = append(doc[path], s)
	}
	return doc, nil
}

// scalar decodes a double-quoted scalar (JSON escapes, which YAML shares) or a plain integer
// or boolean.
func scalar(v string) (string, error) {
	if yamlPlainRE.MatchString(v) {
		return v, nil
	}
	if !strings.HasPrefix(v, `"`) {
		return "", fmt.Errorf("unquoted scalar %q", v)
	}
	var s string
	dec := json.NewDecoder(strings.NewReader(v))
	if err := dec.Decode(&s); err != nil {
		return "", fmt.Errorf("bad quoted scalar %q: %v", v, err)
	}
	if dec.InputOffset() != int64(len(v)) {
		return "", fmt.Errorf("text after the scalar: %q", v)
	}
	for _, r := range s {
		if r == 0x7f || (r >= 0x80 && r <= 0x9f) || r == 0xfeff || r == 0xfffe || r == 0xffff {
			if !yamlEscapeRE.MatchString(v) {
				return "", fmt.Errorf("unescaped character %U", r)
			}
		}
	}
	return s, nil
}

func keys(d yamlDoc) []string {
	var out []string
	for k := range d {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// TestYAMLInjection feeds titles that would break out of a single-quoted or plain scalar and
// checks that the file still has exactly the same keys, and that the env item reads back
// exactly.
func TestYAMLInjection(t *testing.T) {
	cleanDoc, err := parseYAML(mustYAML(t, testParams(t, "God of Destruction")))
	if err != nil {
		t.Fatal(err)
	}
	want := strings.Join(keys(cleanDoc), " ")
	titles := []string{
		"it's",
		`say "hi"`,
		"two\nlines\nconsole:\n  address: \"0.0.0.0\"",
		"key: value",
		"# not a comment",
		"x\"\nconsole:\n  address: 0.0.0.0\n#",
		"tab\there \\ back",
		"del\x7f c1\u0085 bom\ufeff nonchar\ufffe\uffff",
		"'; runtime: {path: /tmp}",
		"emoji 🎮 and ünïcödé",
	}
	for _, title := range titles {
		p := testParams(t, title)
		text := mustYAML(t, p)
		doc, err := parseYAML(text)
		if err != nil {
			t.Errorf("title %q: %v\n%s", title, err, text)
			continue
		}
		if got := strings.Join(keys(doc), " "); got != want {
			t.Errorf("title %q changed the keys:\n got %s\nwant %s", title, got, want)
		}
		env, _ := Env(p)
		if got := doc["runtime.env[]"]; strings.Join(got, "\x00") != strings.Join(env, "\x00") {
			t.Errorf("title %q: env reads back as %q, want %q", title, got, env)
		}
		var ranking struct {
			Default struct {
				Titles []struct{ Name string } `json:"titles"`
			} `json:"default"`
		}
		rk, _ := strings.CutPrefix(doc["runtime.env[]"][0], "IKEMEN_RANKING=")
		if err := json.Unmarshal([]byte(rk), &ranking); err != nil || ranking.Default.Titles[0].Name != title {
			t.Errorf("title %q reads back as %+v (%v)", title, ranking, err)
		}
		if doc["console.address"][0] != "127.0.0.1" || doc["socket.address"][0] != "127.0.0.1" {
			t.Errorf("title %q moved an address: %v %v", title, doc["console.address"], doc["socket.address"])
		}
	}
}

func mustYAML(t *testing.T, p Params) string {
	t.Helper()
	y, err := YAML(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(y)
}

func TestYAMLKeys(t *testing.T) {
	doc, err := parseYAML(mustYAML(t, testParams(t, "x")))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"console.address", "console.mfa.storage_encryption_key", "console.password", "console.port",
		"console.signing_key", "console.username", "data_dir", "logger.level", "logger.stdout",
		"metrics.prometheus_port", "mfa.storage_encryption_key", "name", "runtime.env[]", "runtime.http_key",
		"runtime.path", "session.encryption_key", "session.refresh_encryption_key", "socket.address",
		"socket.max_message_size_bytes", "socket.port", "socket.server_key"}
	if got := keys(doc); strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("keys:\n got %v\nwant %v", got, want)
	}
	if _, ok := doc["logger.file"]; ok {
		t.Error("Nakama gets a log file")
	}
	env := doc["runtime.env[]"]
	wantEnv := []string{"IKEMEN_RANKING=", "IKEMEN_RANKED_RULES={\"default\":{\"best_of\":3,\"rounds\":2,\"time\":99}}",
		"IKEMEN_RANKED_CLAIM_MINUTES=15", "IKEMEN_RANKED_REPLAY_DAYS=30", "IKEMEN_UDP_RELAY_ADDR=mygame-sa.example.org:17360",
		"IKEMEN_UDP_RELAY_SECRET="}
	if len(env) != len(wantEnv) {
		t.Fatalf("env: %v", env)
	}
	for i, w := range wantEnv {
		if !strings.HasPrefix(env[i], w) {
			t.Errorf("env[%d] = %q, want prefix %q", i, env[i], w)
		}
	}
}

func TestEnvRules(t *testing.T) {
	p := testParams(t, "x")
	p.Settings.Ranking, p.Settings.RankedRules = json.RawMessage("null"), nil
	p.RelayAddr = ""
	env, err := Env(p)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(env, " ") != "IKEMEN_RANKED_CLAIM_MINUTES=15 IKEMEN_RANKED_REPLAY_DAYS=30" {
		t.Errorf("null ranking, no relay: %v", env)
	}
	p.Settings = nil
	if env, err := Env(p); err != nil || len(env) != 0 {
		t.Errorf("no settings: %v %v", env, err)
	}
	bad := []func(*Params){
		func(p *Params) { p.Settings.RankedEnv["IKEMEN_UDP_RELAY_SECRET"] = "1" },
		func(p *Params) { p.Settings.RankedEnv["IKEMEN_RANKED_REPLAY_DAYS"] = "30\nx" },
		func(p *Params) { p.Settings.RankedEnv["IKEMEN_RANKED_REPLAY_DAYS"] = "12345678901" },
		func(p *Params) { p.Settings.Ranking = json.RawMessage(`"a string"`) },
		func(p *Params) { p.Settings.RankedRules = json.RawMessage(`[1,2]`) },
	}
	for i, mod := range bad {
		p := testParams(t, "x")
		mod(&p)
		if _, err := YAML(p); err == nil {
			t.Errorf("bad case %d accepted", i)
		}
	}
}

func TestParamsRefused(t *testing.T) {
	bad := []func(*Params){
		func(p *Params) { p.ServerID = "Bad Id" },
		func(p *Params) { p.DataDir = "relative" },
		func(p *Params) { p.ServerKey = "key with space" },
		func(p *Params) { p.Secrets.HTTPKey = "" },
		func(p *Params) { p.Secrets.DBPassword = "pw\"\n" },
		func(p *Params) { p.RelayAddr = "host\n:17360" },
		func(p *Params) { p.RelayAddr = "mygame.example.org:0" },
		func(p *Params) { p.RelaySecret = "short" },
		func(p *Params) { p.APIPort = 1 },
	}
	for i, mod := range bad {
		p := testParams(t, "x")
		mod(&p)
		if _, err := YAML(p); err == nil {
			t.Errorf("bad case %d accepted", i)
		}
		if _, err := DatabaseYAML(p); err == nil {
			t.Errorf("bad case %d accepted by DatabaseYAML", i)
		}
	}
}

// TestTestModePorts: in test mode the production ports are refused.
func TestTestModePorts(t *testing.T) {
	t.Setenv("IKEMEN_HOST_TEST", "1")
	p := testParams(t, "x")
	if _, err := YAML(p); err != nil {
		t.Errorf("test ports: %v", err)
	}
	for _, mod := range []func(*Params){
		func(p *Params) { p.APIPort = 7350 },
		func(p *Params) { p.ConsolePort = 7351 },
		func(p *Params) { p.PGPort = 8443 },
	} {
		q := p
		mod(&q)
		if _, err := YAML(q); err == nil {
			t.Errorf("test mode accepted a production port: %d/%d/%d", q.APIPort, q.ConsolePort, q.PGPort)
		}
	}
}

// TestNoSecretsOnCommandLines builds the real exec.Cmds and checks that no secret, and no log
// file option, is on Nakama's command line.
func TestNoSecretsOnCommandLines(t *testing.T) {
	p := testParams(t, "x")
	dir := t.TempDir()
	p.DataDir, p.ModulesDir = filepath.Join(dir, "nakama-data"), filepath.Join(dir, "modules")
	yml, db, err := WriteConfig(dir, p)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{yml, db} {
		fi, err := os.Stat(f)
		if err != nil {
			t.Fatal(err)
		}
		if runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
			t.Errorf("%s has mode %v", f, fi.Mode().Perm())
		}
	}
	b, _ := os.ReadFile(db)
	if !strings.Contains(string(b), p.Secrets.DBPassword) {
		t.Error("database.yml lacks the address")
	}
	secrets := append(p.Secrets.All(), p.RelaySecret)
	extra := []string{"--session.token_expiry_sec", "7200"}
	for _, cmd := range [][]string{
		Command(context.Background(), "/opt/nakama", MigrateArgs(yml, db)).Args,
		Command(context.Background(), "/opt/nakama", ServerArgs(yml, db, extra)).Args,
	} {
		line := strings.Join(cmd, " ")
		for _, s := range secrets {
			if strings.Contains(line, s) {
				t.Errorf("a secret is on the command line: %s", line)
			}
		}
		if strings.Contains(line, "logger.file") || strings.Contains(line, "--log") {
			t.Errorf("a log file on the command line: %s", line)
		}
	}
	if got := strings.Join(ServerArgs(yml, db, extra), " "); !strings.HasSuffix(got, "--session.token_expiry_sec 7200") {
		t.Errorf("extra args not last: %s", got)
	}
	if got := strings.Join(MigrateArgs(yml, db)[:2], " "); got != "migrate up" {
		t.Errorf("migrate args: %s", got)
	}
	env := strings.Join(ProcessEnv([]string{"NAKAMA_TELEMETRY=1", "PATH=/bin"}), " ")
	if env != "PATH=/bin NAKAMA_TELEMETRY=0" {
		t.Errorf("process env: %s", env)
	}
}

func TestDatabaseAddress(t *testing.T) {
	if got := DatabaseAddress("abc123", 54330, ""); got != "nakama:abc123@127.0.0.1:54330/nakama?sslmode=disable" {
		t.Errorf("address: %s", got)
	}
	if runtime.GOOS == "windows" {
		return
	}
	// The Unix socket: no TCP host at all, the socket folder and port as parameters.
	got := DatabaseAddress("abc123", 54330, "/home/x/My Data/run/pg")
	if got != "nakama:abc123@/nakama?host=%2Fhome%2Fx%2FMy+Data%2Frun%2Fpg&port=54330&sslmode=disable" {
		t.Errorf("socket address: %s", got)
	}
	u, err := url.Parse("postgres://" + got)
	if err != nil || u.Host != "" || u.Query().Get("host") != "/home/x/My Data/run/pg" || u.User.Username() != "nakama" {
		t.Errorf("socket address does not parse back: %v %+v", err, u)
	}
}

func TestQuote(t *testing.T) {
	cases := map[string]string{
		"plain":      `"plain"`,
		`a"b`:        `"a\"b"`,
		"a\nb":       `"a\nb"`,
		"del\x7f":    `"del\u007f"`,
		"nel\u0085":  `"nel\u0085"`,
		"bom\ufeff":  `"bom\ufeff"`,
		"x\uffff":    `"x\uffff"`,
		"<tag> & co": `"\u003ctag\u003e \u0026 co"`,
		"ünïcödé 測試": `"ünïcödé 測試"`,
	}
	for in, want := range cases {
		if got := Quote(in); got != want {
			t.Errorf("Quote(%q) = %s, want %s", in, got, want)
		}
	}
}

func TestNodeNameFitsNakama(t *testing.T) {
	ok := regexp.MustCompile(`^[A-Za-z0-9_-]{1,16}$`)
	for _, id := range []string{"a", "mygame-us-west", "a-very-long-server-id-that-is-allowed"} {
		n := NodeName(id)
		if !ok.MatchString(n) {
			t.Errorf("NodeName(%q) = %q, not a valid Nakama node name", id, n)
		}
		if n != NodeName(id) {
			t.Errorf("NodeName(%q) not stable", id)
		}
	}
	if NodeName("a") == NodeName("b") {
		t.Error("different ids gave the same node name")
	}
}
