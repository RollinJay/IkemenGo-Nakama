// Package nakamarun writes a server's Nakama configuration and builds Nakama's command lines
// (spec §3.11). Every secret goes into the 0600 config files, never onto a command line, and
// every scalar is written YAML-quoted, so creator-supplied text (ranking JSON, titles) cannot
// add configuration keys.
package nakamarun

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/pg"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/privfile"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/store"
	"github.com/ikemen-engine/Ikemen-GO/nakama/hostproto"
)

// File names inside servers/<id>/.
const (
	ConfigFile   = "nakama.yml"
	DatabaseFile = "database.yml"
)

// Params are the inputs of one server's configuration.
type Params struct {
	ServerID    string
	DataDir     string // servers/<id>/nakama-data (Nakama --data_dir)
	ModulesDir  string // servers/<id>/modules (runtime.path)
	APIPort     int    // socket.port; Nakama's gRPC API takes APIPort-1
	ConsolePort int    // console.port; the console's gRPC takes ConsolePort-3
	PGPort      int    // PostgreSQL's port (on 127.0.0.1, or of its Unix socket)
	// PGSocketDir is the folder of PostgreSQL's Unix socket (pg.Instance.SocketDir); "" means
	// TCP on 127.0.0.1.
	PGSocketDir string
	ServerKey   string
	Secrets     store.ServerSecrets
	// Settings are the game settings; nil runs the modules' defaults.
	Settings *hostproto.GameSettings
	// RelayAddr is "<public host>:<relay port>" when the UDP relay is on, else "".
	RelayAddr   string
	RelaySecret string
}

var (
	digitsRE    = regexp.MustCompile(`^[0-9]{1,10}$`)
	serverKeyRE = regexp.MustCompile(`^[A-Za-z0-9._~+/=-]{1,128}$`)
	secretRE    = regexp.MustCompile(`^[A-Za-z0-9]{16,128}$`)
)

func (p Params) check() error {
	if !hostproto.ValidServerID(p.ServerID) {
		return fmt.Errorf("nakamarun: invalid server id %q", p.ServerID)
	}
	if !filepath.IsAbs(p.DataDir) || !filepath.IsAbs(p.ModulesDir) || (p.PGSocketDir != "" && !filepath.IsAbs(p.PGSocketDir)) {
		return errors.New("nakamarun: data, modules and socket folders must be absolute")
	}
	for _, port := range []int{p.APIPort, p.ConsolePort, p.PGPort} {
		if err := store.CheckPort(port); err != nil {
			return err
		}
	}
	if p.APIPort-1 < 1 || p.ConsolePort-3 < 1 {
		return errors.New("nakamarun: ports too low")
	}
	if !serverKeyRE.MatchString(p.ServerKey) {
		return errors.New("nakamarun: invalid server key")
	}
	for _, s := range p.Secrets.All() {
		if !secretRE.MatchString(s) {
			return errors.New("nakamarun: a server secret is missing or malformed")
		}
	}
	if p.RelayAddr != "" {
		host, port, err := net.SplitHostPort(p.RelayAddr)
		if err != nil || !hostproto.ValidHost(host) {
			return fmt.Errorf("nakamarun: invalid relay address %q", p.RelayAddr)
		}
		if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
			return fmt.Errorf("nakamarun: invalid relay address %q", p.RelayAddr)
		}
		if len(p.RelaySecret) < 16 {
			return errors.New("nakamarun: the relay secret is too short")
		}
	}
	return nil
}

// Env returns the runtime.env items ("KEY=value") for p, in a fixed order: the ranking and
// ranked rules (when set), the ranked_env values (sorted by name), then the relay.
func Env(p Params) ([]string, error) {
	var env []string
	if gs := p.Settings; gs != nil {
		for _, kv := range []struct {
			key string
			raw json.RawMessage
		}{{"IKEMEN_RANKING", gs.Ranking}, {"IKEMEN_RANKED_RULES", gs.RankedRules}} {
			v, err := compactObject(kv.raw)
			if err != nil {
				return nil, fmt.Errorf("nakamarun: %s: %w", kv.key, err)
			}
			if v != "" {
				env = append(env, kv.key+"="+v)
			}
		}
		allowed := map[string]bool{}
		for _, k := range hostproto.RankedEnvKeys {
			allowed[k] = true
		}
		keys := make([]string, 0, len(gs.RankedEnv))
		for k := range gs.RankedEnv {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			v := gs.RankedEnv[k]
			if !allowed[k] {
				return nil, fmt.Errorf("nakamarun: ranked_env %q is not allowed", k)
			}
			if !digitsRE.MatchString(v) {
				return nil, fmt.Errorf("nakamarun: ranked_env %s must be digits", k)
			}
			env = append(env, k+"="+v)
		}
	}
	if p.RelayAddr != "" {
		env = append(env, "IKEMEN_UDP_RELAY_ADDR="+p.RelayAddr, "IKEMEN_UDP_RELAY_SECRET="+p.RelaySecret)
	}
	return env, nil
}

// compactObject returns raw as compact JSON, "" for absent or null; anything but an object is
// refused.
func compactObject(raw json.RawMessage) (string, error) {
	s := strings.TrimSpace(string(raw))
	if s == "" || s == "null" {
		return "", nil
	}
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil {
		return "", errors.New("not a JSON object")
	}
	var b bytes.Buffer
	if err := json.Compact(&b, raw); err != nil {
		return "", err
	}
	return b.String(), nil
}

// YAML returns the content of nakama.yml.
func YAML(p Params) ([]byte, error) {
	if err := p.check(); err != nil {
		return nil, err
	}
	env, err := Env(p)
	if err != nil {
		return nil, err
	}
	q := Quote
	var b strings.Builder
	b.WriteString("# Generated by ikemen-host each time this server starts: changes here are lost.\n")
	fmt.Fprintf(&b, "name: %s\n", q(NodeName(p.ServerID)))
	fmt.Fprintf(&b, "data_dir: %s\n", q(p.DataDir))
	// No logger.file: ikemen-host reads Nakama's output and writes (and redacts) the log.
	b.WriteString("logger:\n  stdout: true\n  level: \"info\"\n")
	fmt.Fprintf(&b, "runtime:\n  path: %s\n  http_key: %s\n", q(p.ModulesDir), q(p.Secrets.HTTPKey))
	if len(env) > 0 {
		b.WriteString("  env:\n")
		for _, e := range env {
			fmt.Fprintf(&b, "    - %s\n", q(e))
		}
	}
	fmt.Fprintf(&b, "session:\n  encryption_key: %s\n  refresh_encryption_key: %s\n", q(p.Secrets.SessionKey), q(p.Secrets.RefreshKey))
	fmt.Fprintf(&b, "socket:\n  address: \"127.0.0.1\"\n  port: %d\n  server_key: %s\n  max_message_size_bytes: 65536\n", p.APIPort, q(p.ServerKey))
	fmt.Fprintf(&b, "console:\n  address: \"127.0.0.1\"\n  port: %d\n  username: \"operator\"\n  password: %s\n  signing_key: %s\n  mfa:\n    storage_encryption_key: %s\n",
		p.ConsolePort, q(p.Secrets.ConsolePassword), q(p.Secrets.ConsoleSigningKey), q(p.Secrets.MFAKey))
	fmt.Fprintf(&b, "mfa:\n  storage_encryption_key: %s\n", q(p.Secrets.MFAKey))
	b.WriteString("metrics:\n  prometheus_port: 0\n")
	return []byte(b.String()), nil
}

// DatabaseYAML returns the content of database.yml.
func DatabaseYAML(p Params) ([]byte, error) {
	if err := p.check(); err != nil {
		return nil, err
	}
	return []byte("# Generated by ikemen-host each time this server starts: changes here are lost.\n" +
		"database:\n  address:\n    - " + Quote(DatabaseAddress(p.Secrets.DBPassword, p.PGPort, p.PGSocketDir)) + "\n"), nil
}

// DatabaseAddress is Nakama's database address for the server's PostgreSQL: the nakama role
// (never the superuser) over the Unix socket in socketDir, or over 127.0.0.1 when socketDir
// is "".
func DatabaseAddress(password string, pgPort int, socketDir string) string {
	return pg.Instance{Port: pgPort, Password: password, SocketDir: socketDir}.NakamaAddress()
}

// WriteConfig writes nakama.yml and database.yml into dir (servers/<id>) with privfile (0600 /
// protected DACL) and returns their paths.
func WriteConfig(dir string, p Params) (nakamaYML, databaseYML string, err error) {
	y, err := YAML(p)
	if err != nil {
		return "", "", err
	}
	d, err := DatabaseYAML(p)
	if err != nil {
		return "", "", err
	}
	if err := os.MkdirAll(p.DataDir, 0o700); err != nil {
		return "", "", fmt.Errorf("nakamarun: %w", err)
	}
	nakamaYML, databaseYML = filepath.Join(dir, ConfigFile), filepath.Join(dir, DatabaseFile)
	if err := privfile.Write(nakamaYML, y); err != nil {
		return "", "", err
	}
	if err := privfile.Write(databaseYML, d); err != nil {
		return "", "", err
	}
	return nakamaYML, databaseYML, nil
}

// ProcessEnv is the environment of the Nakama process: base with telemetry off.
func ProcessEnv(base []string) []string {
	env := make([]string, 0, len(base)+1)
	for _, kv := range base {
		if !strings.HasPrefix(strings.ToUpper(kv), "NAKAMA_TELEMETRY=") {
			env = append(env, kv)
		}
	}
	return append(env, "NAKAMA_TELEMETRY=0")
}

// MigrateArgs is the command line of the database migration.
func MigrateArgs(nakamaYML, databaseYML string) []string {
	return []string{"migrate", "up", "--config", nakamaYML, "--config", databaseYML}
}

// ServerArgs is Nakama's command line; extra (ServerConfig.ExtraNakamaArgs) goes last.
func ServerArgs(nakamaYML, databaseYML string, extra []string) []string {
	return append([]string{"--config", nakamaYML, "--config", databaseYML}, extra...)
}

// Command builds an exec.Cmd for Nakama with args and the process environment. The caller
// sets the output pipes and process attributes.
func Command(ctx context.Context, exe string, args []string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.Env = ProcessEnv(os.Environ())
	return cmd
}

// Healthcheck asks Nakama on 127.0.0.1:apiPort for /healthcheck and returns nil on 200.
func Healthcheck(ctx context.Context, apiPort int) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+net.JoinHostPort("127.0.0.1", strconv.Itoa(apiPort))+"/healthcheck", nil)
	if err != nil {
		return err
	}
	resp, err := localClient.Do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("nakamarun: healthcheck: %s", resp.Status)
	}
	return nil
}

// localClient talks to 127.0.0.1 only: no proxy, no redirects.
var localClient = &http.Client{
	Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true},
	CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

// WaitHealthy polls Healthcheck until it passes, ctx ends or timeout passes. exited, when not
// nil, stops the wait early (Nakama exited).
func WaitHealthy(ctx context.Context, apiPort int, timeout time.Duration, exited <-chan struct{}) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	t := time.NewTicker(250 * time.Millisecond)
	defer t.Stop()
	var last error
	for {
		if last = Healthcheck(ctx, apiPort); last == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("nakamarun: Nakama did not answer /healthcheck within %s: %v", timeout, last)
		case <-exited:
			return errors.New("nakamarun: Nakama exited before it answered /healthcheck")
		case <-t.C:
		}
	}
}

// NodeName is the Nakama node name for a server. Nakama allows at most 16
// characters, which most server ids exceed, so it is "ikemen-" plus 8 hex
// digits of a hash of the id: stable across restarts and distinct per server.
func NodeName(serverID string) string {
	h := sha256.Sum256([]byte(serverID))
	return "ikemen-" + hex.EncodeToString(h[:4])
}
