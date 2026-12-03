package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/creator"
)

// Answers are the setup answers of every flow (spec §1.1, §1.1a, §1.3, §1.6): the format of
// the CLI's answers files, and what the wizard steps collect into wizard.json. A step reads
// only its own fields, so the CLI can send the whole answers to every step.
//
// Answers never hold a secret: passphrases and the DuckDNS token travel separately (Secrets),
// and an answers file names them only through *_file paths.
type Answers struct {
	// Programs: "download" (default) installs Nakama, PostgreSQL and Caddy from the pinned
	// manifest; "existing" uses ProgramPaths (program -> path).
	Programs     string            `json:"programs,omitempty"`
	ProgramPaths map[string]string `json:"program_paths,omitempty"`
	// WANIP is the router's WAN address the user copied from its status page (optional).
	WANIP string `json:"wan_ip,omitempty"`

	// Game folder (creator and list-only creator).
	GameDir string         `json:"game_dir,omitempty"`
	Engine  *EngineAnswers `json:"engine,omitempty"`

	// Game identity and this server (creator and list-only creator).
	Game        string `json:"game,omitempty"`
	Build       string `json:"build,omitempty"`
	Title       string `json:"title,omitempty"`
	CreatorName string `json:"creator_name,omitempty"`
	ServerID    string `json:"server_id,omitempty"`
	Region      string `json:"region,omitempty"`
	RegionLabel string `json:"region_label,omitempty"`

	// Ranking (creator).
	Ranking          json.RawMessage   `json:"ranking,omitempty"`
	RankedRules      json.RawMessage   `json:"ranked_rules,omitempty"`
	RankedEnv        map[string]string `json:"ranked_env,omitempty"`
	StunServers      []string          `json:"stun_servers,omitempty"`
	RelayRecommended *bool             `json:"relay_recommended,omitempty"`

	// Public name, ports and machine settings.
	Public    PublicAnswers `json:"public"`
	Ports     PortAnswers   `json:"ports"`
	Relay     *bool         `json:"relay,omitempty"` // default on
	UPnP      *bool         `json:"upnp,omitempty"`
	Autostart *bool         `json:"autostart,omitempty"`

	// Creator keys.
	RootKey     RootKeyAnswers     `json:"root_key"`
	RecoveryKey RecoveryKeyAnswers `json:"recovery_key"`

	// The game folder's files.
	WriteGameProfile *bool       `json:"write_game_profile,omitempty"`
	AddMenuItems     *bool       `json:"add_menu_items,omitempty"`
	LocalProfile     *bool       `json:"write_local_profile,omitempty"`
	Zip              *ZipAnswers `json:"zip,omitempty"`

	// List-only creator (§1.1a): the existing server. Game identity fields left empty here are
	// taken from the identity above.
	Existing *creator.ExternalAnswers `json:"existing,omitempty"`

	// Regional host (§1.3).
	Invite              string `json:"invite,omitempty"`
	FingerprintPrefix   string `json:"fingerprint,omitempty"`
	Operator            string `json:"operator,omitempty"`
	ServerName          string `json:"server_name,omitempty"`
	AcceptCustomModules bool   `json:"accept_custom_modules,omitempty"`
	PublishConsent      bool   `json:"publish_consent,omitempty"`
	// Host code join (host codes spec §1): JoinMode "host_code" uses GameFolder (the game
	// folder or its servers.json) and HostCode instead of Invite and FingerprintPrefix; the
	// invite step then keeps the invite it fetched in Invite.
	JoinMode   string `json:"join_mode,omitempty"`
	GameFolder string `json:"game_folder,omitempty"`
	HostCode   string `json:"host_code,omitempty"`
}

// EngineAnswers start a new game folder from the fork's release zips, or update one.
type EngineAnswers struct {
	Mode      string   `json:"mode"`          // "existing" (default), "new", "update" or "plan-update"
	Tag       string   `json:"tag,omitempty"` // "" = the latest tagged release; "nightly" needs NightlyOK
	NightlyOK bool     `json:"nightly_ok,omitempty"`
	Platforms []string `json:"platforms,omitempty"` // windows, linux, macos, android, ios
	Repo      string   `json:"repo,omitempty"`      // default: the fork
}

// PublicAnswers choose the public name (spec §1.1 step 6).
type PublicAnswers struct {
	// Kind: "duckdns" (default), "domain", "vps", or "test" (test mode only: a *.ikemen.test name).
	Kind string `json:"kind,omitempty"`
	Name string `json:"name,omitempty"` // DuckDNS name (without .duckdns.org)
	Sub  string `json:"sub,omitempty"`  // DuckDNS: optional sub-name, giving <sub>.<name>.duckdns.org
	Host string `json:"host,omitempty"` // own domain, VPS or test name
	// Port is the external port players use: 443, or the alternate port (AltPort, default 8443).
	Port    int  `json:"port,omitempty"`
	AltPort bool `json:"alt_port,omitempty"` // the ISP blocks incoming 443: DNS-01 through DuckDNS
	// TokenFile names the file holding the DuckDNS token (answers files only).
	TokenFile string `json:"token_file,omitempty"`
}

// PortAnswers are optional fixed ports (tests, a second server); zero picks free ones.
type PortAnswers struct {
	CaddyHTTPS int `json:"caddy_https,omitempty"`
	CaddyHTTP  int `json:"caddy_http,omitempty"`
	NakamaAPI  int `json:"nakama_api,omitempty"`
	Postgres   int `json:"postgres,omitempty"`
	Relay      int `json:"relay,omitempty"`
	UI         int `json:"ui,omitempty"`
}

// RootKeyAnswers are the root key's choices (§1.1 step 10a). PassphraseFile and BackupOut are
// for answers files; the API gets the passphrase in Secrets and answers with the file.
type RootKeyAnswers struct {
	BackupOut      string `json:"backup_out,omitempty"`
	PassphraseFile string `json:"passphrase_file,omitempty"`
	KeepOnDisk     *bool  `json:"keep_on_disk,omitempty"` // default true
}

// RecoveryKeyAnswers are the recovery key's choices (§1.1 step 10b).
type RecoveryKeyAnswers struct {
	Out            string `json:"out,omitempty"`
	PassphraseFile string `json:"passphrase_file,omitempty"`
	// Skip leaves the recovery key out; it needs SkipUnderstood ("without it, a stolen or lost
	// root key means shipping a new game zip").
	Skip           bool `json:"skip,omitempty"`
	SkipUnderstood bool `json:"skip_understood,omitempty"`
	// Saved is the tick "I saved the recovery file somewhere other than this computer".
	Saved bool `json:"saved,omitempty"`
}

// ZipAnswers make the zips (§1.1 step 11).
type ZipAnswers struct {
	AndroidAPK string   `json:"android_apk,omitempty"`
	Platforms  []string `json:"platforms,omitempty"`
	OutDir     string   `json:"out_dir,omitempty"`
	Exclude    []string `json:"exclude,omitempty"`
	ProfileID  string   `json:"profile_id,omitempty"`
}

// Secrets travel only to the local API (from the UI's password fields, or read by the CLI from
// the terminal or a *_file) and are never stored in wizard.json.
type Secrets struct {
	Token              string `json:"token,omitempty"`
	RootPassphrase     string `json:"root_passphrase,omitempty"`
	RecoveryPassphrase string `json:"recovery_passphrase,omitempty"`
}

func boolOr(p *bool, def bool) bool {
	if p == nil {
		return def
	}
	return *p
}

// secretKeyWords mark a JSON key that holds a secret inline.
var secretKeyWords = []string{"token", "passphrase", "password", "secret"}

// CheckAnswersFile refuses an answers file that holds a secret inline (spec §1.6: secrets only
// by *_file paths) or a field this version does not know (a typo would silently do nothing).
func CheckAnswersFile(b []byte) (Answers, error) {
	var generic any
	if err := json.Unmarshal(b, &generic); err != nil {
		return Answers{}, fmt.Errorf("answers file: %w", err)
	}
	if bad := inlineSecrets(generic, ""); len(bad) > 0 {
		sort.Strings(bad)
		return Answers{}, fmt.Errorf("answers file: %s hold a secret inline; give it as a file path (for example token_file or passphrase_file)",
			strings.Join(bad, ", "))
	}
	var a Answers
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&a); err != nil {
		return Answers{}, fmt.Errorf("answers file: %w", err)
	}
	return a, nil
}

func inlineSecrets(v any, path string) []string {
	var out []string
	switch x := v.(type) {
	case map[string]any:
		for k, sub := range x {
			p := k
			if path != "" {
				p = path + "." + k
			}
			lk := strings.ToLower(k)
			if !strings.HasSuffix(lk, "_file") {
				for _, w := range secretKeyWords {
					if strings.Contains(lk, w) {
						out = append(out, p)
						break
					}
				}
			}
			out = append(out, inlineSecrets(sub, p)...)
		}
	case []any:
		for i, sub := range x {
			out = append(out, inlineSecrets(sub, fmt.Sprintf("%s[%d]", path, i))...)
		}
	}
	return out
}
