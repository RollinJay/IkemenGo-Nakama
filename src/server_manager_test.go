package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

func TestNormalizeServerConfig(t *testing.T) {
	cfg := normalizeServerConfig(IkemenServerConfig{})
	if cfg.BindAddress != "0.0.0.0" || cfg.NakamaHTTPPort != 7350 || cfg.RankedBestOf != 3 || cfg.LobbyMaxGames != 3 || cfg.ServerKey != "defaultkey" {
		t.Fatalf("unexpected normalized config: %+v", cfg)
	}
	if cfg.ConsoleAddress != "127.0.0.1" || cfg.ConsoleUser != "operator" || cfg.NakamaModules != "nakama/modules" {
		t.Fatalf("console and modules defaults: %+v", cfg)
	}
	even := normalizeServerConfig(IkemenServerConfig{RankedBestOf: 8})
	if even.RankedBestOf != 7 {
		t.Fatalf("even best-of was not normalized to odd: %+v", even)
	}
}

func TestServerWizardWritesJSON(t *testing.T) {
	input := strings.NewReader("Test Server\nmy_game\n./nakama/nakama\n./nakama/config.yml\n.\n0.0.0.0\nserver.example.com\ndefaultkey\ny\n7350\n7349\n7351\ny\ny\ny\ny\ny\n5\ny\ny\n3\n-1\nglicko\nelo_upset_rule\ngold\nmetals\nPower level\n5 3\n9001 1e9\nqueue\n3\n\nlogs/server.log\n")
	var out bytes.Buffer
	path := t.TempDir() + "/server.json"
	old := sys.baseDir
	sys.baseDir = ""
	defer func() { sys.baseDir = old }()
	if err := runServerWizard(input, &out, path); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "Saved server configuration") {
		t.Fatalf("wizard output missing save confirmation: %s", out.String())
	}
	cfg, err := loadIkemenServerConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Name != "Test Server" || cfg.Game != "my_game" || cfg.NakamaHTTPPort != 7350 || cfg.ServerKey != "defaultkey" || !cfg.ClientSSL {
		t.Fatalf("unexpected cfg %+v", cfg)
	}
	// The ranked rules the wizard asks for.
	if cfg.RankedBestOf != 5 || cfg.RankedRules.String() != "rounds=3 time=-1" || rankingEnv(cfg) != `{"default":{"levels":{"label":"Power level","start":9001,"top":1000000000},"preset":"elo_upset_rule","tiers":{"preset":"metals"}}}` || cfg.DefaultLobbyMode != "queue" || cfg.LogFile != "logs/server.log" {
		t.Fatalf("ranked rules: best of %d, %s, ranking %s; lobby mode %q; log %q", cfg.RankedBestOf, cfg.RankedRules, cfg.Ranking, cfg.DefaultLobbyMode, cfg.LogFile)
	}
	// A preset the wizard does not know is asked again.
	if !strings.Contains(out.String(), `"glicko" is not a preset: classic_elo, elo_upset_rule, glicko2, ladder_points`) {
		t.Fatalf("no answer about a wrong preset: %s", out.String())
	}
	// So are tiers and levels it does not take.
	if !strings.Contains(out.String(), `"gold" is not one of: none, metals`) || !strings.Contains(out.String(), "give two numbers, the start at least 1") {
		t.Fatalf("no answer about wrong tiers or levels: %s", out.String())
	}
	// A server key typed in stays, but the wizard warns about Nakama's own.
	if !strings.Contains(out.String(), `WARNING: server_key in `+resolveServerPath(path)+` is Nakama's default, "defaultkey"`) {
		t.Fatalf("no warning about the default server key: %s", out.String())
	}
	profilePath := strings.TrimSuffix(path, ".json") + "-client.json"
	profiles, err := LoadNakamaServerProfiles(profilePath)
	if err != nil {
		t.Fatal(err)
	}
	profile, ok := profiles.Find("")
	if !ok || profile.Host != "server.example.com" || profile.Port != 7350 || profile.ServerKey != "defaultkey" || !profile.SSL {
		t.Fatalf("unexpected client profile %+v ok=%v", profile, ok)
	}
	if !reflect.DeepEqual(profile.STUNServers, defaultServerSTUNServers) {
		t.Fatalf("client profile STUN servers %v, want %v", profile.STUNServers, defaultServerSTUNServers)
	}
}

// withServerBaseDir makes the server profiles' relative paths start in dir.
func withServerBaseDir(t *testing.T, dir string) {
	old := sys.baseDir
	sys.baseDir = dir
	t.Cleanup(func() { sys.baseDir = old })
}

var randomServerSecret = regexp.MustCompile(`^[0-9a-f]{32}$`)

// checkRandomServerSecrets checks that each of the profile's secrets is
// random: 32 hex digits, and none the same as another.
func checkRandomServerSecrets(t *testing.T, cfg IkemenServerConfig) {
	t.Helper()
	seen := map[string]string{}
	for _, s := range serverSecrets {
		v := *s.field(&cfg)
		if !randomServerSecret.MatchString(v) {
			t.Errorf("%s = %q, want 32 random hex digits", s.name, v)
		}
		if other, ok := seen[v]; ok {
			t.Errorf("%s is the same as %s", s.name, other)
		}
		seen[v] = s.name
	}
}

func sameServerSecrets(a, b IkemenServerConfig) bool {
	for _, s := range serverSecrets {
		if *s.field(&a) != *s.field(&b) {
			return false
		}
	}
	return true
}

// checkPrivateFile checks that only the file's owner can read it.
func checkPrivateFile(t *testing.T, path string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		return
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf("%s has mode %o, want 600", path, perm)
	}
}

func TestServerWizardNewProfile(t *testing.T) {
	dir := t.TempDir()
	withServerBaseDir(t, dir)
	var out bytes.Buffer
	// Enter at every prompt: the wizard's defaults.
	if err := runServerWizard(strings.NewReader(""), &out, "save/server.json"); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "save", "server.json")
	checkPrivateFile(t, path)
	cfg, err := loadIkemenServerConfig("save/server.json")
	if err != nil {
		t.Fatal(err)
	}
	checkRandomServerSecrets(t, cfg)
	if !randomServerSecret.MatchString(cfg.ServerKey) {
		t.Errorf("server_key %q, want a random one", cfg.ServerKey)
	}
	if cfg.ConsoleAddress != "127.0.0.1" || cfg.ConsoleUser != "operator" || cfg.NakamaModules != "nakama/modules" {
		t.Errorf("console %q user %q modules %q", cfg.ConsoleAddress, cfg.ConsoleUser, cfg.NakamaModules)
	}
	if !cfg.EnableMatchmaking || !cfg.EnableLobbies || !cfg.EnableRanked || !cfg.EnableSpectators || !cfg.EnableChat {
		t.Errorf("a new profile enables every feature: %+v", cfg)
	}
	if !strings.Contains(out.String(), `Nakama's console: http://127.0.0.1:7351, user "operator", password: console_password in `+path) {
		t.Errorf("wizard output does not say where the console is: %s", out.String())
	}
	if strings.Contains(out.String(), "WARNING") {
		t.Errorf("a new profile has nothing to warn about: %s", out.String())
	}

	// The client profile, which a game ships, has the server key and the
	// STUN servers, and none of the secrets.
	clientPath := filepath.Join(dir, "save", "server-client.json")
	data, err := os.ReadFile(clientPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range serverSecrets {
		if strings.Contains(string(data), *s.field(&cfg)) {
			t.Errorf("the client profile holds %s", s.name)
		}
	}
	profiles, err := LoadNakamaServerProfiles(clientPath)
	if err != nil {
		t.Fatal(err)
	}
	profile, _ := profiles.Find("")
	if profile.ServerKey != cfg.ServerKey || profile.Host != "127.0.0.1" || !reflect.DeepEqual(profile.STUNServers, defaultServerSTUNServers) {
		t.Errorf("client profile %+v", profile)
	}
}

func TestServerWizardKeepsExistingProfile(t *testing.T) {
	dir := t.TempDir()
	withServerBaseDir(t, dir)
	if err := runServerWizard(strings.NewReader("My Server\nmy_game\n"), io.Discard, "save/server.json"); err != nil {
		t.Fatal(err)
	}
	first, err := loadIkemenServerConfig("save/server.json")
	if err != nil {
		t.Fatal(err)
	}
	first.DatabaseDSN = "nakama:dbpassword@127.0.0.1:5432/nakama"
	if err := saveIkemenServerConfig("save/server.json", first); err != nil {
		t.Fatal(err)
	}
	// Run again, pressing Enter at every prompt: nothing changes, the server
	// key that the game's copies carry and the database included, and the
	// database's password is not shown.
	var out bytes.Buffer
	if err := runServerWizard(strings.NewReader(""), &out, "save/server.json"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "Editing "+filepath.Join(dir, "save", "server.json")) {
		t.Errorf("wizard output does not say it edits the profile: %s", out.String())
	}
	if !strings.Contains(out.String(), "Database DSN [nakama:xxxxx@127.0.0.1:5432/nakama]: ") {
		t.Errorf("wizard output does not show the database without its password: %s", out.String())
	}
	if strings.Contains(out.String(), "dbpassword") {
		t.Errorf("wizard output shows the database's password: %s", out.String())
	}
	second, err := loadIkemenServerConfig("save/server.json")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(first, second) {
		t.Errorf("profile changed:\n%+v\n%+v", first, second)
	}
}

func TestServerWizardRefusesPublicSecrets(t *testing.T) {
	dir := t.TempDir()
	withServerBaseDir(t, dir)
	path := filepath.Join(dir, "server.json")
	data := []byte(`{"server_key": "mykey", "http_key": "defaulthttpkey", "console_password": "password"}`)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	err := runServerWizard(strings.NewReader(""), io.Discard, path)
	if err == nil || !strings.Contains(err.Error(), `http_key ("defaulthttpkey")`) || !strings.Contains(err.Error(), `console_password ("password")`) {
		t.Fatalf("err = %v, want Nakama's public secrets refused", err)
	}
	if after, _ := os.ReadFile(path); !bytes.Equal(after, data) {
		t.Errorf("the profile was changed: %s", after)
	}
}

// oldServerProfile is a profile as the wizard wrote it before profiles had
// Nakama's secrets: readable by all, with Nakama's default server key.
const oldServerProfile = `{
  "version": 1,
  "name": "Old Server",
  "game": "my_game",
  "bind_address": "0.0.0.0",
  "public_address": "server.example.com",
  "server_key": "defaultkey",
  "client_ssl": true,
  "nakama_binary": "nakama/nakama",
  "nakama_config": "nakama/config.yml",
  "working_dir": "",
  "nakama_http_port": 17350,
  "nakama_grpc_port": 17349,
  "nakama_console_port": 17351,
  "enable_matchmaking": true,
  "enable_lobbies": true,
  "enable_ranked": true,
  "enable_spectators": true,
  "enable_chat": true,
  "default_lobby_mode": "queue",
  "ranked_best_of": 3,
  "ranked_switch_sides": true,
  "winner_keeps_selection": true,
  "lobby_max_games": 3
}
`

func writeOldServerProfile(t *testing.T, dir string) string {
	t.Helper()
	path := filepath.Join(dir, "save", "server.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(oldServerProfile), 0o644); err != nil {
		t.Fatal(err)
	}
	// WriteFile's mode is subject to the umask.
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestServerProfileFillsInOldProfile(t *testing.T) {
	dir := t.TempDir()
	withServerBaseDir(t, dir)
	path := writeOldServerProfile(t, dir)
	var out bytes.Buffer
	cfg, err := prepareServerProfile("save/server.json", &out)
	if err != nil {
		t.Fatal(err)
	}
	checkRandomServerSecrets(t, cfg)
	if cfg.ServerKey != "defaultkey" || cfg.Name != "Old Server" || cfg.NakamaHTTPPort != 17350 {
		t.Errorf("the profile's own settings changed: %+v", cfg)
	}
	if cfg.ConsoleAddress != "127.0.0.1" || cfg.ConsoleUser != "operator" || cfg.NakamaModules != "nakama/modules" {
		t.Errorf("console %q user %q modules %q", cfg.ConsoleAddress, cfg.ConsoleUser, cfg.NakamaModules)
	}
	if !strings.Contains(out.String(), "[SERVER] Added to "+path) ||
		!strings.Contains(out.String(), "http_key, session_key, refresh_key, console_password, console_signing_key, mfa_key, console_address, console_user, nakama_modules") {
		t.Errorf("output does not list what was added: %s", out.String())
	}
	if !strings.Contains(out.String(), `[SERVER] WARNING: server_key in `+path+` is Nakama's default, "defaultkey"`) {
		t.Errorf("no warning about the default server key: %s", out.String())
	}

	// The secrets were saved, privately, so the next start keeps them.
	checkPrivateFile(t, path)
	saved, err := loadIkemenServerConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(saved, cfg) {
		t.Errorf("saved profile differs:\n%+v\n%+v", saved, cfg)
	}
	out.Reset()
	again, err := prepareServerProfile("save/server.json", &out)
	if err != nil {
		t.Fatal(err)
	}
	if !sameServerSecrets(again, cfg) {
		t.Errorf("the secrets changed at the next start")
	}
	if strings.Contains(out.String(), "Added") {
		t.Errorf("nothing is missing the second time: %s", out.String())
	}
}

func TestServerProfileKeepsModulesInNakamaDefault(t *testing.T) {
	dir := t.TempDir()
	withServerBaseDir(t, dir)
	writeOldServerProfile(t, dir)
	// Nakama's own runtime path, data/modules in its working directory, has
	// the modules: the profile keeps them there.
	modules := filepath.Join(dir, "data", "modules")
	if err := os.MkdirAll(modules, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(modules, "main.lua"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := prepareServerProfile("save/server.json", io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.NakamaModules != "data/modules" {
		t.Errorf("nakama_modules = %q, want data/modules", cfg.NakamaModules)
	}
}

func TestServerProfileRefusesPublicSecrets(t *testing.T) {
	for _, s := range serverSecrets {
		t.Run(s.name, func(t *testing.T) {
			dir := t.TempDir()
			withServerBaseDir(t, dir)
			path := filepath.Join(dir, "server.json")
			data, _ := json.Marshal(map[string]string{s.name: s.nakamaDefault})
			if err := os.WriteFile(path, data, 0o600); err != nil {
				t.Fatal(err)
			}
			_, err := prepareServerProfile(path, io.Discard)
			if err == nil || !strings.Contains(err.Error(), s.name+" ("+`"`+s.nakamaDefault+`"`+")") {
				t.Fatalf("err = %v, want %s refused", err, s.name)
			}
			if after, _ := os.ReadFile(path); !bytes.Equal(after, data) {
				t.Errorf("the profile was changed: %s", after)
			}
		})
	}
}

func TestServerProfileWarnings(t *testing.T) {
	dir := t.TempDir()
	withServerBaseDir(t, dir)
	if err := runServerWizard(strings.NewReader(""), io.Discard, "server.json"); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "server.json")
	cfg, err := loadIkemenServerConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConsoleAddress = "0.0.0.0"
	if err := saveIkemenServerConfig(path, cfg); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(path, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var out bytes.Buffer
	if _, err := prepareServerProfile(path, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "[SERVER] WARNING: Nakama's console listens on 0.0.0.0") {
		t.Errorf("no warning about the console: %s", out.String())
	}
	if runtime.GOOS != "windows" && !strings.Contains(out.String(), "chmod 600 "+path) {
		t.Errorf("no warning about the profile others can read: %s", out.String())
	}
	if strings.Contains(out.String(), "server_key") {
		t.Errorf("the wizard's random server key needs no warning: %s", out.String())
	}
}

// testServerConfig is a complete profile with secrets of its own.
func testServerConfig() IkemenServerConfig {
	return normalizeServerConfig(IkemenServerConfig{
		ServerKey:         "serverkey",
		HTTPKey:           "httpkey",
		SessionKey:        "sessionkey",
		RefreshKey:        "refreshkey",
		ConsolePassword:   "consolepassword",
		ConsoleSigningKey: "signingkey",
		MFAKey:            "mfakey-mfakey-mfakey-mfakey-mfak",
		NakamaHTTPPort:    17350,
		NakamaConsolePort: 17351,
	})
}

func TestNakamaServerArgs(t *testing.T) {
	cfg := testServerConfig()
	cfg.BindAddress = "::1"
	cfg.DatabaseDSN = "nakama:dbpassword@127.0.0.1:5432/nakama"
	cfg.ExtraArgs = []string{"--logger.level", "DEBUG"}
	args, migrateArgs := nakamaServerArgs(cfg, "/srv/save/server-nakama.yml", "/srv/nakama/config.yml", "/srv/save/server-nakama-database.yml")
	want := []string{
		"--config", "/srv/save/server-nakama.yml",
		"--config", "/srv/nakama/config.yml",
		"--config", "/srv/save/server-nakama-database.yml",
		"--socket.port", "17350",
		"--socket.server_key", "serverkey",
		"--console.port", "17351",
		"--socket.max_message_size_bytes", "65536",
		"--socket.address", "[::1]",
		"--logger.level", "DEBUG",
	}
	if !reflect.DeepEqual(args, want) {
		t.Errorf("args\n%q\nwant\n%q", args, want)
	}
	wantMigrate := []string{
		"migrate", "up",
		"--config", "/srv/save/server-nakama.yml",
		"--config", "/srv/nakama/config.yml",
		"--config", "/srv/save/server-nakama-database.yml",
	}
	if !reflect.DeepEqual(migrateArgs, wantMigrate) {
		t.Errorf("migrate args\n%q\nwant\n%q", migrateArgs, wantMigrate)
	}
	// The secrets and the database's password go in files, never on the
	// command line.
	for _, arg := range append(args, migrateArgs...) {
		if strings.Contains(arg, "dbpassword") {
			t.Errorf("argument %q holds the database's password", arg)
		}
		for _, s := range serverSecrets {
			if strings.Contains(arg, *s.field(&cfg)) {
				t.Errorf("argument %q holds %s", arg, s.name)
			}
		}
	}

	// No config file of the host's, every address, and no database.
	cfg.BindAddress, cfg.DatabaseDSN, cfg.ExtraArgs = "0.0.0.0", "", nil
	args, migrateArgs = nakamaServerArgs(cfg, "/srv/save/server-nakama.yml", "", "")
	want = []string{
		"--config", "/srv/save/server-nakama.yml",
		"--socket.port", "17350",
		"--socket.server_key", "serverkey",
		"--console.port", "17351",
		"--socket.max_message_size_bytes", "65536",
	}
	if !reflect.DeepEqual(args, want) {
		t.Errorf("args\n%q\nwant\n%q", args, want)
	}
	if want := []string{"migrate", "up", "--config", "/srv/save/server-nakama.yml"}; !reflect.DeepEqual(migrateArgs, want) {
		t.Errorf("migrate args %q, want %q", migrateArgs, want)
	}
}

func TestNakamaServerYAML(t *testing.T) {
	cfg := testServerConfig()
	cfg.ConsoleAddress = "::1"
	got := string(nakamaServerYAML(cfg, `C:\Games\My "Game"\nakama\modules`))
	want := `# Nakama's settings from an IKEMEN GO server profile, written by Ikemen_GO -server
# each time it starts Nakama: change the profile, not this file.
runtime:
  path: "C:\\Games\\My \"Game\"\\nakama\\modules"
  http_key: "httpkey"
  env:
    - "IKEMEN_RANKED_RULES={\"default\":{\"best_of\":3,\"switch_sides\":false,\"winner_keeps_selection\":false}}"
session:
  encryption_key: "sessionkey"
  refresh_encryption_key: "refreshkey"
mfa:
  storage_encryption_key: "mfakey-mfakey-mfakey-mfakey-mfak"
console:
  address: "[::1]"
  username: "operator"
  password: "consolepassword"
  signing_key: "signingkey"
  mfa:
    storage_encryption_key: "mfakey-mfakey-mfakey-mfakey-mfak"
`
	if got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}

// The ranking settings of a profile go to the modules as IKEMEN_RANKING,
// after the ranked rules: one entry as the default, a whole value as it is;
// without them, the file has no IKEMEN_RANKING and the modules' built-in
// settings (classic Elo) or the host's own file decide.
func TestNakamaServerYAMLRanking(t *testing.T) {
	cfg := testServerConfig()
	if got := string(nakamaServerYAML(cfg, "modules")); strings.Contains(got, "IKEMEN_RANKING") || strings.Contains(got, "IKEMEN_RATING") {
		t.Fatalf("IKEMEN_RANKING without ranking:\n%s", got)
	}
	cfg.Ranking = json.RawMessage(`{"preset": "elo_upset_rule",
		"levels": {"label": "Power level", "start": 9001, "top": 1000000000}}`)
	got := string(nakamaServerYAML(cfg, "modules"))
	want := `  env:
    - "IKEMEN_RANKED_RULES={\"default\":{\"best_of\":3,\"switch_sides\":false,\"winner_keeps_selection\":false}}"
    - "IKEMEN_RANKING={\"default\":{\"preset\":\"elo_upset_rule\",\"levels\":{\"label\":\"Power level\",\"start\":9001,\"top\":1000000000}}}"
session:
`
	if !strings.Contains(got, want) {
		t.Fatalf("got\n%s\nwant it to hold\n%s", got, want)
	}
	for raw, env := range map[string]string{
		`{"default": {"preset": "classic_elo"}, "games": {"g": {"preset": "elo_upset_rule"}}}`: `{"default":{"preset":"classic_elo"},"games":{"g":{"preset":"elo_upset_rule"}}}`,
		`{"games": {"g": {}}}`:         `{"games":{"g":{}}}`,
		`{"rating": {"k_factor": 24}}`: `{"default":{"rating":{"k_factor":24}}}`,
		// A stray key next to default or games: still the whole value (the
		// modules report the stray key).
		`{"default": {"preset": "elo_upset_rule"}, "game": {"x": {}}}`: `{"default":{"preset":"elo_upset_rule"},"game":{"x":{}}}`,
		`{"note": "hi", "games": {}}`:                                  `{"note":"hi","games":{}}`,
		`{}`:                                                           `{"default":{}}`,
		`null`:                                                         ``,
		`"elo"`:                                                        `"elo"`,
	} {
		if got := rankingEnv(IkemenServerConfig{Ranking: json.RawMessage(raw)}); got != env {
			t.Errorf("ranking %s: IKEMEN_RANKING %s, want %s", raw, got, env)
		}
	}
	// The profile keeps it.
	path := filepath.Join(t.TempDir(), "server.json")
	if err := saveIkemenServerConfig(path, cfg); err != nil {
		t.Fatal(err)
	}
	loaded, err := loadIkemenServerConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if rankingEnv(loaded) != rankingEnv(cfg) {
		t.Fatalf("ranking was not kept: %s", loaded.Ranking)
	}
	// The wizard's preset keeps the other fields.
	for _, c := range []struct{ raw, preset, want string }{
		{``, "elo_upset_rule", `{"preset":"elo_upset_rule"}`},
		{`{"preset":"classic_elo","rating":{"k_factor":24}}`, "elo_upset_rule", `{"preset":"elo_upset_rule","rating":{"k_factor":24}}`},
		{`{"default":{"titles":[]},"games":{"g":{}}}`, "elo_upset_rule", `{"default":{"preset":"elo_upset_rule","titles":[]},"games":{"g":{}}}`},
		{`{"default":{"preset":"classic_elo"},"note":"x"}`, "elo_upset_rule", `{"default":{"preset":"elo_upset_rule"},"note":"x"}`},
	} {
		got, err := withRankingPreset(json.RawMessage(c.raw), c.preset)
		if err != nil || string(got) != c.want {
			t.Errorf("%s with %s: %s %v, want %s", c.raw, c.preset, got, err, c.want)
		}
	}
	if rankingPreset(json.RawMessage(`{"default":{"preset":"elo_upset_rule"}}`)) != "elo_upset_rule" || rankingPreset(nil) != "" {
		t.Errorf("rankingPreset")
	}
}

// -server-check-ranking runs the modules' own validator: the lines Nakama
// would log, and exit status 1 for problems, 0 for none, 2 when it cannot
// check.
func TestServerCheckRanking(t *testing.T) {
	dir := t.TempDir()
	modules, _ := filepath.Abs(filepath.Join("..", "nakama", "modules"))
	write := func(name, text string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	profile := write("server.json", `{"version": 1, "nakama_modules": `+strconv.Quote(modules)+`, "ranking": {"preset": "elo_upset_rule", "rating": {"k_factor": 500}}}`)
	var out bytes.Buffer
	if code := runRankingCheck(profile, profile, "", &out); code != 1 ||
		!strings.Contains(out.String(), `WARNING: ikemen ranking: IKEMEN_RANKING: default.rating.k_factor: 500 is more than 200; using 32 (from the preset elo_upset_rule)`) ||
		!strings.Contains(out.String(), "ikemen ranking: default: Elo with the upset rule (the favourite loses at most K / 2; start 1000, K 32, scale 400)") {
		t.Fatalf("profile: %d\n%s", code, out.String())
	}
	out.Reset()
	good := write("ranking.json", `{"default": {"preset": "classic_elo"}, "games": {"g": {"titles": [{"name": "Veteran", "min_sets": 100, "keep": true}]}}}`)
	if code := runRankingCheck(good, profile, "", &out); code != 0 || !strings.Contains(out.String(), `ikemen ranking: game "g": classic Elo (start 1000, K 32, scale 400); levels: the ratings, labelled "Rating"; titles: "Veteran" (100 sets, kept)`) ||
		!strings.Contains(out.String(), "No problems.") {
		t.Fatalf("value: %d\n%s", code, out.String())
	}
	out.Reset()
	yml := write("ranking.yml", "runtime:\n  env:\n"+
		`    - 'IKEMEN_RANKING={"default":{"preset":"elo_upset_rule","levels":{"label":"Saiyan''s power"}}}'`+"\n"+
		`    - "IKEMEN_LEVELS={\"default\":{\"start\":9001,\"top\":10}}"`+"\n")
	if code := runRankingCheck(yml, profile, "", &out); code != 1 ||
		!strings.Contains(out.String(), `WARNING: ikemen ranking: IKEMEN_LEVELS is not valid (default: top must be more than start): it is left out`) ||
		!strings.Contains(out.String(), `labelled "Saiyan's power"`) {
		t.Fatalf("yml: %d\n%s", code, out.String())
	}
	out.Reset()
	if code := runRankingCheck(write("entry.json", `{"ratng": {}}`), profile, "", &out); code != 1 || !strings.Contains(out.String(), "did you mean rating?") {
		t.Fatalf("entry: %d\n%s", code, out.String())
	}
	out.Reset()
	stray := write("stray.json", `{"default": {"preset": "elo_upset_rule"}, "game": {"x": {}}}`)
	if code := runRankingCheck(stray, profile, "", &out); code != 1 ||
		!strings.Contains(out.String(), `WARNING: ikemen ranking: IKEMEN_RANKING: game: unknown field (did you mean games?) (it has default and games); left out`) ||
		!strings.Contains(out.String(), "ikemen ranking: default: Elo with the upset rule") {
		t.Fatalf("stray key: %d\n%s", code, out.String())
	}
	out.Reset()
	// A profile's check adds the IKEMEN_* values of its own Nakama settings
	// file, as -server hands Nakama both.
	write("host.yml", "runtime:\n  env:\n"+
		`    - 'IKEMEN_LEVELS={"default":{"label":"Power level","start":9001,"top":1000000000,"titles":[{"name":"God of Destruction","top":10,"min_wins":100}]}}'`+"\n")
	hosted := write("hosted.json", `{"version": 1, "nakama_modules": `+strconv.Quote(modules)+`, "nakama_config": `+strconv.Quote(filepath.Join(dir, "host.yml"))+`, "ranking": {"preset": "elo_upset_rule"}}`)
	if code := runRankingCheck(hosted, hosted, "", &out); code != 0 ||
		!strings.Contains(out.String(), `levels: Power level 9,001 at rating 1000 to 1,000,000,000 at 2000; titles: "God of Destruction" (top 10 and 100 wins)`) {
		t.Fatalf("host settings: %d\n%s", code, out.String())
	}
	out.Reset()
	cfg, err := readIkemenServerConfig(hosted)
	if err != nil {
		t.Fatal(err)
	}
	printRankingCheck(&out, modules, cfg, filepath.Join(dir, "host.yml"))
	if !strings.Contains(out.String(), `[SERVER] Ranking: default: Elo with the upset rule`) || !strings.Contains(out.String(), `titles: "God of Destruction"`) {
		t.Fatalf("-server check: %s", out.String())
	}
	out.Reset()
	if code := runRankingCheck(filepath.Join(dir, "missing.json"), profile, "", &out); code != 2 {
		t.Fatalf("missing: %d\n%s", code, out.String())
	}
	out.Reset()
	old := write("old.json", `{"version": 1, "nakama_modules": `+strconv.Quote(dir)+`}`)
	if code := runRankingCheck(old, old, "", &out); code != 2 || !strings.Contains(out.String(), "has no ikemen_ranking.lua") {
		t.Fatalf("old modules: %d\n%s", code, out.String())
	}
}

func TestNakamaDatabaseYAML(t *testing.T) {
	got := string(nakamaDatabaseYAML("nakama:p%40ss@db.example.com:5432/nakama?sslmode=verify-full"))
	want := `# The database of an IKEMEN GO server profile (database_dsn), written by Ikemen_GO -server
# each time it starts Nakama: change the profile, not this file.
database:
  address:
    - "nakama:p%40ss@db.example.com:5432/nakama?sslmode=verify-full"
`
	if got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}

func TestYAMLQuote(t *testing.T) {
	for _, s := range []string{"", "plain", `back\slash "quote"`, "line\nbreak\ttab", "del\x7f", "nel\u0085c1\u009f", "\ufffe\uffff", "é ü 漢"} {
		q := yamlQuote(s)
		for _, r := range q {
			if r == 0x7f || (r >= 0x80 && r <= 0x9f) || r == 0xfffe || r == 0xffff || r < 0x20 {
				t.Errorf("yamlQuote(%q) = %q holds %U, which YAML refuses", s, q, r)
			}
		}
		// The quoted text is a JSON string too, with the same meaning.
		var back string
		if err := json.Unmarshal([]byte(q), &back); err != nil || back != s {
			t.Errorf("yamlQuote(%q) = %q reads back as %q (%v)", s, q, back, err)
		}
	}
}

func TestRedactDatabaseAddress(t *testing.T) {
	for _, c := range []struct{ address, shown string }{
		{"", ""},
		{"nakama@127.0.0.1:5432/nakama", "nakama@127.0.0.1:5432/nakama"},
		{"nakama:dbpassword@127.0.0.1:5432/nakama", "nakama:xxxxx@127.0.0.1:5432/nakama"},
		{"nakama:db@password@127.0.0.1:5432/nakama?sslmode=disable", "nakama:xxxxx@127.0.0.1:5432/nakama?sslmode=disable"},
		{"postgresql://nakama:dbpassword@db.example.com/nakama", "postgresql://nakama:xxxxx@db.example.com/nakama"},
		{"nakama@127.0.0.1/nakama?sslmode=disable&password=dbpassword", "nakama@127.0.0.1/nakama?password=xxxxx&sslmode=disable"},
		{"nakama@127.0.0.1/nakama?sslpassword=dbpassword", "nakama@127.0.0.1/nakama?sslpassword=xxxxx"},
		// Not a URL: the / in the password ends its host.
		{"nakama:db/password@127.0.0.1/nakama", "(hidden)"},
	} {
		if got := redactDatabaseAddress(c.address); got != c.shown {
			t.Errorf("redactDatabaseAddress(%q) = %q, want %q", c.address, got, c.shown)
		}
	}
}

func TestPrintableNakamaArgs(t *testing.T) {
	args := []string{
		"--config", "/srv/save/server-nakama.yml",
		"--database.address", "nakama:dbpassword@127.0.0.1:5432/nakama",
		"--socket.server_key", "serverkey",
		"--runtime.http_key", "httpsecret",
		"--console.password=consolesecret",
		"-session.encryption_key", "sessionsecret",
	}
	got := strings.Join(printableNakamaArgs(args), " ")
	for _, secret := range []string{"dbpassword", "serverkey", "httpsecret", "consolesecret", "sessionsecret"} {
		if strings.Contains(got, secret) {
			t.Errorf("%q shows %q", got, secret)
		}
	}
	for _, shown := range []string{"--database.address nakama:xxxxx@127.0.0.1:5432/nakama", "--socket.server_key (hidden)", "--config /srv/save/server-nakama.yml"} {
		if !strings.Contains(got, shown) {
			t.Errorf("%q does not show %q", got, shown)
		}
	}
	if args[3] != "nakama:dbpassword@127.0.0.1:5432/nakama" {
		t.Errorf("the arguments themselves changed: %q", args)
	}
}

// TestRunNakamaServerStartsNakama runs -server's launch of an old profile
// with a stand-in for Nakama that records its arguments: nothing listens.
func TestRunNakamaServerStartsNakama(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in for Nakama is a shell script")
	}
	dir := t.TempDir()
	withServerBaseDir(t, dir)
	modules := filepath.Join(dir, "nakama", "modules")
	if err := os.MkdirAll(modules, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(modules, "main.lua"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	record := filepath.Join(dir, "nakama-args")
	stand := "#!/bin/sh\n{ printf '%s\\n' \"$@\"; echo ---; } >> \"$IKEMEN_TEST_NAKAMA_ARGS\"\n"
	if err := os.WriteFile(filepath.Join(dir, "nakama", "nakama"), []byte(stand), 0o755); err != nil {
		t.Fatal(err)
	}
	path := writeOldServerProfile(t, dir)
	cfg, err := prepareServerProfile(path, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Environment = []string{"IKEMEN_TEST_NAKAMA_ARGS=" + record}
	// runNakama starts Nakama and returns the arguments of its two runs.
	runNakama := func(cfg IkemenServerConfig) (migrate, server string) {
		t.Helper()
		if err := os.Remove(record); err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		if err := runNakamaServer(context.Background(), path, cfg); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(record)
		if err != nil {
			t.Fatal(err)
		}
		runs := strings.Split(strings.TrimSuffix(string(data), "---\n"), "---\n")
		if len(runs) != 2 {
			t.Fatalf("Nakama ran %d times, want 2 (migrate, then the server): %q", len(runs), data)
		}
		return runs[0], runs[1]
	}

	migrateRun, serverRun := runNakama(cfg)
	settings := filepath.Join(dir, "save", "server-nakama.yml")
	wantMigrate := "migrate\nup\n--config\n" + settings + "\n"
	wantServer := "--config\n" + settings + "\n--socket.port\n17350\n--socket.server_key\ndefaultkey\n--console.port\n17351\n--socket.max_message_size_bytes\n65536\n"
	if migrateRun != wantMigrate {
		t.Errorf("migrate ran with\n%s\nwant\n%s", migrateRun, wantMigrate)
	}
	if serverRun != wantServer {
		t.Errorf("Nakama ran with\n%s\nwant\n%s", serverRun, wantServer)
	}

	checkPrivateFile(t, settings)
	yaml, err := os.ReadFile(settings)
	if err != nil {
		t.Fatal(err)
	}
	if want := string(nakamaServerYAML(cfg, modules)); string(yaml) != want {
		t.Errorf("settings file\n%s\nwant\n%s", yaml, want)
	}
	for _, line := range []string{"  path: " + yamlQuote(modules), `  address: "127.0.0.1"`, `  http_key: "` + cfg.HTTPKey + `"`} {
		if !strings.Contains(string(yaml), line+"\n") {
			t.Errorf("settings file lacks %q:\n%s", line, yaml)
		}
	}
	database := filepath.Join(dir, "save", "server-nakama-database.yml")
	if _, err := os.Stat(database); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a profile without a database got %s (%v)", database, err)
	}

	// The profile's database comes in a file of its own, after the others,
	// and its password stays off Nakama's command line.
	cfg.DatabaseDSN = "nakama:dbpassword@127.0.0.1:5432/nakama"
	migrateRun, serverRun = runNakama(cfg)
	if want := "migrate\nup\n--config\n" + settings + "\n--config\n" + database + "\n"; migrateRun != want {
		t.Errorf("migrate ran with\n%s\nwant\n%s", migrateRun, want)
	}
	if want := "--config\n" + settings + "\n--config\n" + database + strings.TrimPrefix(wantServer, "--config\n"+settings); serverRun != want {
		t.Errorf("Nakama ran with\n%s\nwant\n%s", serverRun, want)
	}
	if strings.Contains(migrateRun+serverRun, "dbpassword") {
		t.Errorf("Nakama's command line holds the database's password:\n%s%s", migrateRun, serverRun)
	}
	checkPrivateFile(t, database)
	if data, err := os.ReadFile(database); err != nil || string(data) != string(nakamaDatabaseYAML(cfg.DatabaseDSN)) {
		t.Errorf("database file %q (%v), want %q", data, err, nakamaDatabaseYAML(cfg.DatabaseDSN))
	}

	// A profile that drops its database leaves no password behind.
	cfg.DatabaseDSN = ""
	if _, serverRun = runNakama(cfg); serverRun != wantServer {
		t.Errorf("Nakama ran with\n%s\nwant\n%s", serverRun, wantServer)
	}
	if _, err := os.Stat(database); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("%s stayed after the profile dropped its database (%v)", database, err)
	}
}

// The wizard's ranking questions: the preset, the tiers (none or the metal
// tiers, metals_points under ladder_points) and the levels; Enter keeps
// what the profile has, custom tiers included.
func TestServerWizardRankingQuestions(t *testing.T) {
	ask := func(raw, answers string) (string, string) {
		t.Helper()
		in := bufio.NewReader(strings.NewReader(answers))
		var out bytes.Buffer
		r := json.RawMessage(raw)
		var err error
		if r, err = promptRankingPreset(in, &out, r); err != nil {
			t.Fatal(err)
		}
		if r, err = promptRankingTiers(in, &out, r); err != nil {
			t.Fatal(err)
		}
		if r, err = promptRankingLevels(in, &out, r); err != nil {
			t.Fatal(err)
		}
		return rankingEnvFromJSON(r), out.String()
	}
	for _, c := range []struct{ raw, answers, want string }{
		// Enter everywhere: nothing set stays nothing set.
		{"", "", ""},
		{`{"preset":"glicko2"}`, "", `{"default":{"preset":"glicko2"}}`},
		// Glicko-2 with the metal tiers, plain levels.
		{"", "glicko2\nmetals\n\n\n", `{"default":{"preset":"glicko2","tiers":{"preset":"metals"}}}`},
		// Ladder points have the metals_points tiers: metals keeps them,
		// none turns them off.
		{"", "ladder_points\nmetals\n\n\n", `{"default":{"preset":"ladder_points"}}`},
		{"", "ladder_points\nnone\n\n\n", `{"default":{"preset":"ladder_points","tiers":false}}`},
		// Points on another preset get the points tiers.
		{`{"preset":"classic_elo","points":{},"rank_by":"points"}`, "\nmetals\n\n\n", `{"default":{"points":{},"preset":"classic_elo","rank_by":"points","tiers":{"preset":"metals_points"}}}`},
		// Custom tiers stay on Enter; none removes them.
		{`{"default":{"tiers":{"list":[{"key":"a","name":"A"}]}},"games":{"g":{}}}`, "\n\n\n\n", `{"default":{"tiers":{"list":[{"key":"a","name":"A"}]}},"games":{"g":{}}}`},
		{`{"default":{"tiers":{"preset":"metals"}}}`, "\nnone\n\n\n", `{"default":{}}`},
		// Levels: a label, start and top; none clears them.
		{"", "elo_upset_rule\nnone\nPower level\n9001 1000000000\n", `{"default":{"levels":{"label":"Power level","start":9001,"top":1000000000},"preset":"elo_upset_rule"}}`},
		{`{"levels":{"label":"Power level","start":9001,"top":1e9}}`, "\n\n\nnone\n", `{"default":{"levels":{"label":"Power level"}}}`},
	} {
		got, out := ask(c.raw, c.answers)
		if got != c.want {
			t.Errorf("ranking %s with answers %q: %s, want %s\n%s", c.raw, c.answers, got, c.want, out)
		}
	}
	// The question shows the profile's custom tiers as a choice.
	if _, out := ask(`{"tiers":{"by":"rating","list":[{"key":"a","name":"A"}]}}`, ""); !strings.Contains(out, "custom: the profile's own") {
		t.Errorf("custom tiers not offered: %s", out)
	}
}

// -server-modules picks the modules the check uses over the profile's, and
// -server-describe-ranking prints the schema, the presets and the tier
// presets of the modules, with empty lists as lists.
func TestRankingModulesAndDescribe(t *testing.T) {
	dir := t.TempDir()
	modules, _ := filepath.Abs(filepath.Join("..", "nakama", "modules"))
	old := filepath.Join(dir, "server.json")
	if err := os.WriteFile(old, []byte(`{"version": 1, "nakama_modules": `+strconv.Quote(dir)+`}`), 0600); err != nil {
		t.Fatal(err)
	}
	value := filepath.Join(dir, "ranking.json")
	if err := os.WriteFile(value, []byte(`{"default": {"preset": "glicko2"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if code := runRankingCheck(value, old, "", &out); code != 2 {
		t.Fatalf("the profile's modules are old: %d\n%s", code, out.String())
	}
	out.Reset()
	if code := runRankingCheck(value, old, modules, &out); code != 0 || !strings.Contains(out.String(), "checked with the modules in "+modules) ||
		!strings.Contains(out.String(), "ikemen ranking: default: Glicko-2") {
		t.Fatalf("-server-modules: %d\n%s", code, out.String())
	}

	var errOut bytes.Buffer
	out.Reset()
	if code := runRankingDescribe("", old, &out, &errOut); code != 2 || !strings.Contains(errOut.String(), "has no ikemen_ranking.lua") {
		t.Fatalf("describe with old modules: %d %s", code, errOut.String())
	}
	// A folder that does not exist is not called older modules.
	missing := filepath.Join(t.TempDir(), "nonexist")
	out.Reset()
	if code := runRankingCheck(value, old, missing, &out); code != 2 || !strings.Contains(out.String(), "no such folder") || strings.Contains(out.String(), "are older") {
		t.Fatalf("-server-modules missing: %d\n%s", code, out.String())
	}
	errOut.Reset()
	out.Reset()
	if code := runRankingDescribe(missing, old, &out, &errOut); code != 2 || !strings.Contains(errOut.String(), "no such folder") {
		t.Fatalf("describe, missing folder: %d %s", code, errOut.String())
	}
	errOut.Reset()
	out.Reset()
	if code := runRankingDescribe(modules, old, &out, &errOut); code != 0 {
		t.Fatalf("describe: %d %s", code, errOut.String())
	}
	var d struct {
		Version     int                       `json:"version"`
		PresetOrder []string                  `json:"preset_order"`
		PresetNames map[string]string         `json:"preset_names"`
		Presets     map[string]map[string]any `json:"presets"`
		Schema      []struct {
			Name   string `json:"name"`
			Kind   string `json:"kind"`
			Label  string `json:"label"`
			Fields []struct {
				Name  string   `json:"name"`
				Kind  string   `json:"kind"`
				Label string   `json:"label"`
				Min   *float64 `json:"min"`
				Max   *float64 `json:"max"`
				Only  string   `json:"only"`
			} `json:"fields"`
		} `json:"schema"`
		TitleConditions []struct {
			Name string `json:"name"`
			Live bool   `json:"live"`
		} `json:"title_conditions"`
		TierPresets map[string]struct {
			List []map[string]any `json:"list"`
		} `json:"tier_presets"`
		Limits map[string]float64 `json:"limits"`
	}
	if err := json.Unmarshal(out.Bytes(), &d); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, out.String())
	}
	if d.Version != 1 || strings.Join(d.PresetOrder, ",") != "classic_elo,elo_upset_rule,glicko2,ladder_points" || d.PresetNames["glicko2"] != "Glicko-2" {
		t.Fatalf("presets: %+v %+v", d.PresetOrder, d.PresetNames)
	}
	if titles, ok := d.Presets["classic_elo"]["titles"].([]any); !ok || len(titles) != 0 {
		t.Errorf("classic_elo titles %#v, want []", d.Presets["classic_elo"]["titles"])
	}
	if rating, _ := d.Presets["elo_upset_rule"]["rating"].(map[string]any); rating["upset_loss"] != "regular" || rating["k_factor"] != 32.0 {
		t.Errorf("elo_upset_rule rating %v", rating)
	}
	if len(d.TierPresets["metals"].List) != 6 || len(d.TierPresets["metals_points"].List) != 5 {
		t.Errorf("tier presets %+v", d.TierPresets)
	}
	found := map[string]string{}
	for _, f := range d.Schema {
		if f.Label == "" {
			t.Errorf("field %s has no label", f.Name)
		}
		for _, e := range f.Fields {
			if e.Label == "" {
				t.Errorf("field %s.%s has no label", f.Name, e.Name)
			}
			if e.Min != nil && e.Max != nil {
				found[f.Name+"."+e.Name] = fmt.Sprintf("%s %v-%v %s", e.Kind, *e.Min, *e.Max, e.Only)
			}
		}
	}
	for path, want := range map[string]string{
		"rating.k_factor":    "number 1-200 elo",
		"rating.tau":         "number 0.2-1.2 glicko2",
		"points.win":         "whole 0-1000 points",
		"placement.sets":     "whole 0-50 ",
		"repeat.free_sets":   "whole 0-20 ",
		"leaderboard.max_rd": "number 30-500 glicko2",
	} {
		if found[path] != want {
			t.Errorf("%s: %q, want %q", path, found[path], want)
		}
	}
	live := map[string]bool{}
	for _, c := range d.TitleConditions {
		live[c.Name] = c.Live
	}
	if len(live) != 13 || !live["top"] || live["min_wins"] || !live["min_tier"] {
		t.Errorf("title conditions %v", live)
	}
	if d.Limits["titles"] != 32 || d.Limits["game_id"] != 114 {
		t.Errorf("limits %v", d.Limits)
	}
}
