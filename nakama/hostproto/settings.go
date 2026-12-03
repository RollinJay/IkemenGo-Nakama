package hostproto

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// GameSettings are the public settings every server of one game shares
// (§3.2). They ride in invites and lists as raw JSON; their digest is over
// those exact bytes (SettingsDigest).
type GameSettings struct {
	V             int        `json:"v"`
	Game          string     `json:"game"`
	Build         string     `json:"build"`
	Title         string     `json:"title"`
	CreatorName   string     `json:"creator_name"`
	NakamaVersion string     `json:"nakama_version"`
	Modules       ModulesRef `json:"modules"`
	// Ranking and RankedRules are the exact IKEMEN_RANKING and
	// IKEMEN_RANKED_RULES values (JSON objects), or null for the modules'
	// defaults.
	Ranking          json.RawMessage   `json:"ranking"`
	RankedRules      json.RawMessage   `json:"ranked_rules"`
	RankedEnv        map[string]string `json:"ranked_env,omitempty"`
	StunServers      []string          `json:"stun_servers"`
	RelayRecommended bool              `json:"relay_recommended"`
}

// ModulesRef names the server modules bundle of a game (§3.2).
type ModulesRef struct {
	Digest string `json:"digest"` // ModulesDigest of the files
	URL    string `json:"url"`    // the deterministic tar.gz
	SHA256 string `json:"sha256"` // hex sha256 of the tar.gz
	// Release names the fork release the bundle comes from. It only tells ikemen-host which
	// release's signed sums to check first; the bundle is official only when its digest is in
	// the signed sums of a stable release (vX.Y.Z) no older than the app's own.
	Release string `json:"release,omitempty"`
}

// RankedEnvKeys are the only keys GameSettings.RankedEnv may hold; the
// values are digits. Anything else (a relay secret, say) never rides in
// settings.
var RankedEnvKeys = []string{"IKEMEN_RANKED_CLAIM_MINUTES", "IKEMEN_RANKED_REPLAY_DAYS", "IKEMEN_RANKED_REPLAY_MAX_BYTES"}

// RankedEnvMax are the largest values GameSettings.RankedEnv may set. ranked_env follows
// the creator onto volunteers' servers, so it may not make them keep players' replays for
// years or fill their disks: a day for claims, a year for replays, 64 MiB per player and set.
var RankedEnvMax = map[string]uint64{
	"IKEMEN_RANKED_CLAIM_MINUTES":    24 * 60,
	"IKEMEN_RANKED_REPLAY_DAYS":      365,
	"IKEMEN_RANKED_REPLAY_MAX_BYTES": 64 << 20,
}

// RankedEnvDefaults are the modules' values when RankedEnv leaves a key out.
var RankedEnvDefaults = map[string]uint64{
	"IKEMEN_RANKED_CLAIM_MINUTES":    15,
	"IKEMEN_RANKED_REPLAY_DAYS":      30,
	"IKEMEN_RANKED_REPLAY_MAX_BYTES": 16 << 20,
}

// RankedEnvValue is the value of ranked_env key k in effect: the setting, or the modules'
// default when it is absent or not a number.
func (s GameSettings) RankedEnvValue(k string) uint64 {
	if v, ok := s.RankedEnv[k]; ok {
		if n, err := strconv.ParseUint(v, 10, 64); err == nil {
			return n
		}
	}
	return RankedEnvDefaults[k]
}

// Limits of GameSettings.
const (
	MaxStunServers = 8
	maxTitle       = 48
	maxCreatorName = 32
	maxRawSetting  = 32 << 10 // ranking or ranked_rules
)

var releaseRe = regexp.MustCompile(`^[A-Za-z0-9._-]{0,64}$`)

// Validate checks every rule of §3.2 that needs no network: identity
// fields, the modules reference (URL rules as far as they are static),
// ranking and ranked_rules being null or JSON objects, the ranked_env
// keys and digit values, and the STUN servers.
func (s GameSettings) Validate() error {
	if err := checkV("settings", s.V); err != nil {
		return err
	}
	if !ValidGameID(s.Game) {
		return fmt.Errorf("settings: game %q is not [a-z0-9_]{1,32}", s.Game)
	}
	if !ValidBuild(s.Build) {
		return fmt.Errorf("settings: build %q is not [A-Za-z0-9._-]{1,64}", s.Build)
	}
	if err := validText("settings: title", s.Title, 1, maxTitle); err != nil {
		return err
	}
	if err := validText("settings: creator_name", s.CreatorName, 1, maxCreatorName); err != nil {
		return err
	}
	if !versionRe.MatchString(s.NakamaVersion) {
		return fmt.Errorf("settings: nakama_version %q is not x.y.z", s.NakamaVersion)
	}
	if !digestRe.MatchString(s.Modules.Digest) {
		return errors.New("settings: modules.digest is not sha256:<64 hex>")
	}
	if !hexSHA256Re.MatchString(s.Modules.SHA256) {
		return errors.New("settings: modules.sha256 is not 64 hex characters")
	}
	if err := validHTTPSURL("settings: modules.url", s.Modules.URL); err != nil {
		return err
	}
	if !releaseRe.MatchString(s.Modules.Release) {
		return errors.New("settings: modules.release is not [A-Za-z0-9._-]{0,64}")
	}
	for _, f := range []struct {
		name string
		raw  json.RawMessage
	}{{"ranking", s.Ranking}, {"ranked_rules", s.RankedRules}} {
		if err := nullOrObject(f.raw); err != nil {
			return fmt.Errorf("settings: %s: %w", f.name, err)
		}
	}
	for k, v := range s.RankedEnv {
		allowed := false
		for _, a := range RankedEnvKeys {
			allowed = allowed || k == a
		}
		if !allowed {
			return fmt.Errorf("settings: ranked_env: %q is not one of %s", k, strings.Join(RankedEnvKeys, ", "))
		}
		if !envDigitsRe.MatchString(v) {
			return fmt.Errorf("settings: ranked_env: %s must be digits only", k)
		}
		if n, err := strconv.ParseUint(v, 10, 64); err != nil || n > RankedEnvMax[k] {
			return fmt.Errorf("settings: ranked_env: %s may be at most %d", k, RankedEnvMax[k])
		}
	}
	if len(s.StunServers) > MaxStunServers {
		return fmt.Errorf("settings: %d stun_servers (at most %d)", len(s.StunServers), MaxStunServers)
	}
	for i, h := range s.StunServers {
		if err := validHostPort(fmt.Sprintf("settings: stun_servers[%d]", i), h); err != nil {
			return err
		}
	}
	return nil
}

// nullOrObject accepts an absent value, null or a JSON object of at most
// maxRawSetting bytes.
func nullOrObject(raw json.RawMessage) error {
	t := bytes.TrimSpace(raw)
	if len(t) == 0 || string(t) == "null" {
		return nil
	}
	if len(t) > maxRawSetting {
		return fmt.Errorf("more than %d bytes", maxRawSetting)
	}
	if t[0] != '{' || !json.Valid(t) {
		return errors.New("must be null or a JSON object")
	}
	return nil
}

// ParseSettings reads raw settings (as carried in an invite or list, or
// stored in servers/<id>/settings.json) and validates them.
func ParseSettings(raw []byte) (GameSettings, error) {
	var s GameSettings
	if err := json.Unmarshal(raw, &s); err != nil {
		return GameSettings{}, fmt.Errorf("settings: %v", err)
	}
	if err := s.Validate(); err != nil {
		return GameSettings{}, err
	}
	return s, nil
}

// SettingsDigest is "sha256:" + hex(sha256(raw)), over the exact bytes of
// the settings value as carried (never re-marshalled).
func SettingsDigest(raw []byte) string {
	sum := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// CompactSettings is the creator's raw form of s: json.Marshal with
// ranking and ranked_rules compacted (an empty value becomes null). It
// does not validate s.
func CompactSettings(s GameSettings) ([]byte, error) {
	compact := func(name string, raw json.RawMessage) (json.RawMessage, error) {
		t := bytes.TrimSpace(raw)
		if len(t) == 0 {
			return nil, nil
		}
		var b bytes.Buffer
		if err := json.Compact(&b, t); err != nil {
			return nil, fmt.Errorf("settings: %s: %v", name, err)
		}
		return b.Bytes(), nil
	}
	var err error
	if s.Ranking, err = compact("ranking", s.Ranking); err != nil {
		return nil, err
	}
	if s.RankedRules, err = compact("ranked_rules", s.RankedRules); err != nil {
		return nil, err
	}
	return json.Marshal(s)
}

// moduleNameRe is the rule for module file names (§3.2 bundle rules).
var moduleNameRe = regexp.MustCompile(`^[A-Za-z0-9_.-]+\.lua$`)

// Limits of a modules folder (§3.2 bundle rules).
const (
	MaxModuleFiles = 64
	MaxModuleBytes = 4 << 20 // all files together
)

// ModulesDigest is the digest of the server modules in fsys (§3.2): over
// the regular *.lua files at the top level, sorted bytewise by name, it
// hashes name + "\x00" + hex(sha256(content)) + "\n" for each; the digest
// is "sha256:" + hex(sha256(all lines)). Other files are ignored; a
// subdirectory, a *.lua entry that is not a regular file, a name outside
// [A-Za-z0-9_.-]+.lua, more than MaxModuleFiles files or more than
// MaxModuleBytes in total are errors, as is a folder with no *.lua file.
func ModulesDigest(fsys fs.FS) (string, error) {
	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return "", err
	}
	var names []string
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() {
			return "", fmt.Errorf("modules: %s is a folder (modules are top-level .lua files only)", name)
		}
		if !strings.HasSuffix(name, ".lua") {
			continue
		}
		if !e.Type().IsRegular() {
			return "", fmt.Errorf("modules: %s is not a regular file", name)
		}
		if !moduleNameRe.MatchString(name) {
			return "", fmt.Errorf("modules: %q is not a valid module file name", name)
		}
		names = append(names, name)
	}
	if len(names) == 0 {
		return "", errors.New("modules: no .lua files")
	}
	if len(names) > MaxModuleFiles {
		return "", fmt.Errorf("modules: %d .lua files (at most %d)", len(names), MaxModuleFiles)
	}
	sort.Strings(names)
	var lines bytes.Buffer
	total := 0
	for _, name := range names {
		content, err := fs.ReadFile(fsys, name)
		if err != nil {
			return "", err
		}
		total += len(content)
		if total > MaxModuleBytes {
			return "", fmt.Errorf("modules: more than %d bytes in all", MaxModuleBytes)
		}
		sum := sha256.Sum256(content)
		lines.WriteString(name)
		lines.WriteByte(0)
		lines.WriteString(hex.EncodeToString(sum[:]))
		lines.WriteByte('\n')
	}
	sum := sha256.Sum256(lines.Bytes())
	return "sha256:" + hex.EncodeToString(sum[:]), nil
}

// RejectSecrets returns an error wrapping ErrSecretPresent when any
// non-empty value of secrets occurs in raw: as bytes, and, when raw is
// JSON, also inside any decoded string (so JSON escapes cannot hide one).
// The error names the secret's index, never its value.
func RejectSecrets(raw []byte, secrets []string) error {
	var decoded []string
	if json.Valid(raw) {
		var v any
		if json.Unmarshal(raw, &v) == nil {
			decoded = jsonStrings(v, nil)
		}
	}
	for i, s := range secrets {
		if s == "" {
			continue
		}
		if bytes.Contains(raw, []byte(s)) {
			return fmt.Errorf("%w (secret %d of %d)", ErrSecretPresent, i+1, len(secrets))
		}
		for _, d := range decoded {
			if strings.Contains(d, s) {
				return fmt.Errorf("%w (secret %d of %d)", ErrSecretPresent, i+1, len(secrets))
			}
		}
	}
	return nil
}

// jsonStrings appends every string (object keys too) in a decoded JSON
// value.
func jsonStrings(v any, out []string) []string {
	switch v := v.(type) {
	case string:
		out = append(out, v)
	case []any:
		for _, e := range v {
			out = jsonStrings(e, out)
		}
	case map[string]any:
		for k, e := range v {
			out = append(out, k)
			out = jsonStrings(e, out)
		}
	}
	return out
}
