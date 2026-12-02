package creator

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/caddy"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/publicinfo"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/store"
	"github.com/ikemen-engine/Ikemen-GO/nakama/hostproto"
	"github.com/ikemen-engine/Ikemen-GO/nakama/rankcheck"
)

// ExternalAnswers describe an existing server for the list-only creator mode (§1.1a): the
// game identity, the server as players reach it, and its settings, either imported from its
// Nakama configuration (NakamaYAML) or given directly.
type ExternalAnswers struct {
	ServerID    string `json:"server_id"`
	Title       string `json:"title"`
	Region      string `json:"region"`
	RegionLabel string `json:"region_label"`
	PublicHost  string `json:"public_host"`
	PublicPort  int    `json:"public_port"` // 0: 443
	ServerKey   string `json:"server_key"`  // public by design

	Game          string `json:"game"`
	Build         string `json:"build"`
	CreatorName   string `json:"creator_name"`
	NakamaVersion string `json:"nakama_version"` // typed, or probed with --version on the server's program

	// NakamaYAML is the existing server's Nakama config file. IKEMEN_RANKING,
	// IKEMEN_RANKED_RULES, the ranked_env keys and runtime.path are read from it; nothing else
	// (its secrets stay where they are).
	NakamaYAML string `json:"nakama_yaml,omitempty"`
	// ModulesDir is the server's modules folder; empty: runtime.path of NakamaYAML.
	ModulesDir string `json:"modules_dir,omitempty"`
	// Without NakamaYAML: the ranking, ranked rules and ranked env as the server runs them.
	Ranking     json.RawMessage   `json:"ranking,omitempty"`
	RankedRules json.RawMessage   `json:"ranked_rules,omitempty"`
	RankedEnv   map[string]string `json:"ranked_env,omitempty"`

	StunServers      []string `json:"stun_servers"`
	RelayRecommended bool     `json:"relay_recommended"`

	// ExportDir receives servers.json, info.json and modules/<hex>.tar.gz at every publish;
	// empty: <root>/public/export.
	ExportDir string `json:"export_dir,omitempty"`
	// ListURL is where the existing web server serves the export's servers.json (directory.urls);
	// empty: https://<public host>[:port]/.well-known/ikemen/servers.json.
	ListURL string `json:"list_url,omitempty"`
}

// ImportedNakama is what ImportNakamaYAML found in an existing server's Nakama config.
type ImportedNakama struct {
	Ranking     json.RawMessage   // IKEMEN_RANKING (nil: the modules' defaults)
	RankedRules json.RawMessage   // IKEMEN_RANKED_RULES
	RankedEnv   map[string]string // only hostproto.RankedEnvKeys
	ModulesDir  string            // runtime.path, made absolute against the file's folder
}

// ImportNakamaYAML reads the settings ikemen-host needs from a Nakama config file written as
// Nakama and the server kit write them (one quoted NAME=value per runtime.env item).
func ImportNakamaYAML(path string) (ImportedNakama, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return ImportedNakama{}, fmt.Errorf("creator: %w", err)
	}
	text := string(b)
	env := rankcheck.RuntimeEnvFromYAML(text)
	var im ImportedNakama
	for name, dst := range map[string]*json.RawMessage{"IKEMEN_RANKING": &im.Ranking, "IKEMEN_RANKED_RULES": &im.RankedRules} {
		v := strings.TrimSpace(env[name])
		if v == "" {
			continue
		}
		if !json.Valid([]byte(v)) || !strings.HasPrefix(v, "{") {
			return ImportedNakama{}, fmt.Errorf("creator: %s in %s is not a JSON object", name, filepath.Base(path))
		}
		*dst = json.RawMessage(v)
	}
	for _, k := range hostproto.RankedEnvKeys {
		if v, ok := env[k]; ok && v != "" {
			if im.RankedEnv == nil {
				im.RankedEnv = map[string]string{}
			}
			im.RankedEnv[k] = v
		}
	}
	if p := runtimePath(text); p != "" {
		if !filepath.IsAbs(p) {
			p = filepath.Join(filepath.Dir(path), p)
		}
		im.ModulesDir = filepath.Clean(p)
	}
	return im, nil
}

// runtimePath finds runtime.path in a Nakama YAML file: a "path:" key indented under a
// top-level "runtime:" block.
func runtimePath(text string) string {
	in := false
	sc := bufio.NewScanner(strings.NewReader(text))
	for sc.Scan() {
		line := strings.TrimRight(sc.Text(), "\r")
		trim := strings.TrimSpace(line)
		if trim == "" || strings.HasPrefix(trim, "#") {
			continue
		}
		if line[0] != ' ' && line[0] != '\t' {
			in = strings.HasPrefix(trim, "runtime:")
			continue
		}
		if !in {
			continue
		}
		if v, ok := strings.CutPrefix(trim, "path:"); ok {
			v = strings.TrimSpace(v)
			if i := strings.Index(v, " #"); i >= 0 {
				v = strings.TrimSpace(v[:i])
			}
			if strings.HasPrefix(v, `"`) {
				var s string
				if json.Unmarshal([]byte(v), &s) == nil {
					return s
				}
			}
			if len(v) >= 2 && v[0] == '\'' && v[len(v)-1] == '\'' {
				return strings.ReplaceAll(v[1:len(v)-1], "''", "'")
			}
			return v
		}
	}
	return ""
}

// SetupExternal sets up the list-only creator mode (§1.1a): it records the existing server
// (role creator-external, never started by the supervisor), builds its modules bundle into the
// export folder, writes its settings, and makes it the list's default server with ListURL. Keys
// (SetupKeys) and publishing (Publish) follow; every publish then writes servers.json,
// info.json and the modules bundle into the export folder.
func SetupExternal(st *store.Store, a ExternalAnswers) error {
	if a.PublicPort == 0 {
		a.PublicPort = 443
	}
	switch {
	case !hostproto.ValidServerID(a.ServerID):
		return fmt.Errorf("creator: server id %q is not valid", a.ServerID)
	case !hostproto.ValidHost(a.PublicHost):
		return fmt.Errorf("creator: %q is not a public DNS name", a.PublicHost)
	case !hostproto.ValidRegionID(a.Region):
		return fmt.Errorf("creator: region %q is not valid", a.Region)
	case a.ServerKey == "":
		return errors.New("creator: the server key is needed")
	}
	if cfg, err := st.LoadServer(a.ServerID); err == nil && cfg.Role != store.RoleCreatorExternal {
		return fmt.Errorf("creator: server %s already exists as a %s server", a.ServerID, cfg.Role)
	}
	ranking, rules, env, modules := a.Ranking, a.RankedRules, a.RankedEnv, a.ModulesDir
	if a.NakamaYAML != "" {
		im, err := ImportNakamaYAML(a.NakamaYAML)
		if err != nil {
			return err
		}
		ranking, rules, env = im.Ranking, im.RankedRules, im.RankedEnv
		if modules == "" {
			modules = im.ModulesDir
		}
	}
	if modules == "" {
		return errors.New("creator: the existing server's modules folder is needed (runtime.path)")
	}
	modules, err := filepath.Abs(modules)
	if err != nil {
		return fmt.Errorf("creator: %w", err)
	}
	export := a.ExportDir
	if export == "" {
		export = st.Path("public", "export")
	}
	if export, err = filepath.Abs(export); err != nil {
		return fmt.Errorf("creator: %w", err)
	}
	if err := os.MkdirAll(export, 0o755); err != nil {
		return fmt.Errorf("creator: %w", err)
	}
	cfg := store.ServerConfig{
		ID: a.ServerID, Role: store.RoleCreatorExternal, Enabled: false, Title: a.Title,
		Region: a.Region, RegionLabel: firstNonEmpty(a.RegionLabel, a.Region),
		PublicHost: a.PublicHost, PublicPort: a.PublicPort, ExportDir: export,
		ServerKey: a.ServerKey, ModulesSource: "folder:" + modules,
	}
	if err := st.SaveServer(cfg); err != nil {
		return err
	}
	ref, err := publicinfo.PublishModules(st, a.ServerID, modules)
	if err != nil {
		return err
	}
	gs := hostproto.GameSettings{
		V: 1, Game: a.Game, Build: a.Build, Title: a.Title, CreatorName: a.CreatorName,
		NakamaVersion: a.NakamaVersion, Modules: ref, Ranking: ranking, RankedRules: rules,
		RankedEnv: env, StunServers: a.StunServers, RelayRecommended: a.RelayRecommended,
	}
	raw, err := CompactValidSettings(gs)
	if err != nil {
		return err
	}
	if err := st.SaveSettings(a.ServerID, raw); err != nil {
		return err
	}
	if _, err := EnsureListState(st); err != nil {
		return err
	}
	var urls []string
	if a.ListURL != "" {
		urls = []string{a.ListURL}
	}
	return SetDefaultServer(st, a.ServerID, urls)
}

// CompactValidSettings is hostproto.CompactSettings followed by the full validation, so only
// valid raw settings get stored.
func CompactValidSettings(gs hostproto.GameSettings) ([]byte, error) {
	if gs.StunServers == nil {
		gs.StunServers = []string{}
	}
	raw, err := hostproto.CompactSettings(gs)
	if err != nil {
		return nil, err
	}
	if _, err := hostproto.ParseSettings(raw); err != nil {
		return nil, fmt.Errorf("creator: %w", err)
	}
	return raw, nil
}

// CaddySnippet is the block to add to the existing web server's Caddy site for a list-only
// creator (§1.1a step 5): it serves the export folder under /.well-known/ikemen/.
func CaddySnippet(exportDir string) (string, error) {
	q, err := caddyQuote(exportDir)
	if err != nil {
		return "", err
	}
	return "handle_path /.well-known/ikemen/* {\n" +
		"\troot * " + q + "\n" +
		"\theader Cache-Control \"max-age=300\"\n" +
		"\tfile_server\n" +
		"}\n", nil
}

// JoinCaddySnippet is the second block a list-only creator adds to their Caddy site for host
// codes: it passes /.well-known/ikemen/join/* to the join service on 127.0.0.1:inboxPort. It
// goes before the handle_path block of CaddySnippet.
func JoinCaddySnippet(inboxPort int) string {
	return "handle /.well-known/ikemen/join/* {\n" +
		"\treverse_proxy 127.0.0.1:" + strconv.Itoa(inboxPort) + "\n" +
		"}\n"
}

// caddyQuote writes s as a Caddyfile quoted token (spec §3.11), through caddy.Quote, which was
// checked against Caddy's own lexer.
func caddyQuote(s string) (string, error) {
	return caddy.Quote(s)
}
