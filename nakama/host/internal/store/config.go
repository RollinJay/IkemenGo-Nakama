package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"sort"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/privfile"
	"github.com/ikemen-engine/Ikemen-GO/nakama/hostproto"
)

// HostConfig is host.json: settings shared by every server on this machine.
type HostConfig struct {
	Version int `json:"version"` // 1
	UIPort  int `json:"ui_port"` // 7380
	// InboxPort is where the creator's join service (host code requests) listens, on
	// 127.0.0.1 only, behind Caddy (7381; 17381 in test mode). See CheckInboxPort.
	InboxPort int `json:"inbox_port"`
	Caddy     struct {
		HTTPSPort int    `json:"https_port"`      // 8443, or the next free port from 8444 when 8443 is taken
		HTTPPort  int    `json:"http_port"`       // 8080 (not forwarded; ACME uses TLS-ALPN)
		ACME      string `json:"acme"`            // "tls-alpn" (external port 443) | "dns-duckdns" (alternate port, §5.1)
		Email     string `json:"email,omitempty"` // optional ACME account email
	} `json:"caddy"`
	Relay struct {
		Enabled bool `json:"enabled"`
		Port    int  `json:"port"` // 17360
	} `json:"relay"`
	DuckDNS struct {
		Names []string `json:"names"`
	} `json:"duckdns"` // token in secrets/duckdns.token
	Programs    map[string]ProgramRef `json:"programs"` // "nakama","postgresql","caddy"
	UPnP        bool                  `json:"upnp"`
	Autostart   bool                  `json:"autostart"`
	UpdateCheck bool                  `json:"update_check"` // weekly GitHub API check, default false
	// WakeLock keeps the computer awake while servers run (§4.7); on by default, a dashboard
	// setting turns it off.
	WakeLock bool `json:"wake_lock"`
}

// ProgramRef names an installed program.
type ProgramRef struct {
	Version string `json:"version"`
	Path    string `json:"path"`   // executable (nakama, caddy) or PostgreSQL root containing bin/; version-free path for downloads
	Source  string `json:"source"` // "download" | "existing"
}

// Server roles.
const (
	RoleCreator         = "creator"
	RoleCreatorExternal = "creator-external"
	RoleRegional        = "regional"
)

// ServerConfig is servers/<id>/server.json.
type ServerConfig struct {
	Version     int    `json:"version"` // 1
	ID          string `json:"id"`
	Role        string `json:"role"`    // "creator" | "creator-external" (list-only, §1.1a) | "regional"
	Enabled     bool   `json:"enabled"` // started by the supervisor
	Title       string `json:"title"`
	Region      string `json:"region"`
	RegionLabel string `json:"region_label"`
	Operator    string `json:"operator,omitempty"`
	PublicHost  string `json:"public_host"`
	PublicPort  int    `json:"public_port"`          // 443, or the alternate external port (§5.1)
	ExportDir   string `json:"export_dir,omitempty"` // creator-external: where publish writes the public files
	ServerKey   string `json:"server_key"`           // public by design; 24 random hex chars
	Ports       struct {
		NakamaAPI     int `json:"nakama_api"` // console = api+1, grpc = api-1, console grpc = api-2 (reserved block api-2..api+1)
		NakamaConsole int `json:"nakama_console"`
		Postgres      int `json:"postgres"`
	} `json:"ports"`
	ModulesSource     string       `json:"modules_source"`             // "embedded" | "folder:<abs path>" | "bundle:<sha256 hex>"
	AutoApplySettings bool         `json:"auto_apply_settings"`        // regional, default true; only the auto-apply fields of §2.4.3
	PendingSettings   string       `json:"pending_settings,omitempty"` // regional: settings digest waiting for the volunteer's OK
	GameDir           string       `json:"game_dir,omitempty"`         // creator
	Creator           *CreatorLink `json:"creator_link,omitempty"`     // regional only
	ExtraNakamaArgs   []string     `json:"extra_nakama_args,omitempty"`
}

// CreatorLink ties a regional server to the creator's list. The TrustState lives in
// servers/<id>/creator-trust.json and only VerifyList changes it.
type CreatorLink struct {
	ListID       string   `json:"list_id"`
	ListURLs     []string `json:"list_urls"`
	CreatorKeys  []string `json:"creator_keys"` // shipped-equivalent roots from the invite
	RecoveryKeys []string `json:"recovery_keys"`
	InviteID     string   `json:"invite_id"`
	CreatorName  string   `json:"creator_name"`
	Fingerprint  string   `json:"fingerprint"` // confirmed by typing (§1.3)
}

// DefaultHostConfig returns the defaults LoadHost uses for missing fields. In test mode
// (IKEMEN_HOST_TEST=1) the ports are the fixed test ports of spec §7.
func DefaultHostConfig() HostConfig {
	var c HostConfig
	c.Version = 1
	c.UIPort = 7380
	c.InboxPort = 7381
	c.Caddy.HTTPSPort = 8443
	c.Caddy.HTTPPort = 8080
	c.Caddy.ACME = "tls-alpn"
	c.Relay.Enabled = true
	c.Relay.Port = 17360
	c.DuckDNS.Names = []string{}
	c.Programs = map[string]ProgramRef{}
	c.WakeLock = true
	if TestMode() {
		c.UIPort = 17380
		c.InboxPort = 17381
		c.Caddy.HTTPSPort = 18443
		c.Caddy.HTTPPort = 18080
		c.Relay.Port = 17363
	}
	return c
}

// LoadHost reads host.json. A missing file, or missing fields, give the defaults.
func (s *Store) LoadHost() (HostConfig, error) {
	c := DefaultHostConfig()
	b, err := os.ReadFile(s.Path("host.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return c, nil
	}
	if err != nil {
		return c, fmt.Errorf("store: %w", err)
	}
	if err := json.Unmarshal(b, &c); err != nil {
		return DefaultHostConfig(), fmt.Errorf("store: host.json: %w", err)
	}
	if c.Version > 1 {
		return DefaultHostConfig(), fmt.Errorf("store: host.json version %d is newer than this app", c.Version)
	}
	if c.Programs == nil {
		c.Programs = map[string]ProgramRef{}
	}
	if c.InboxPort == 0 {
		c.InboxPort = DefaultHostConfig().InboxPort
	}
	return c, nil
}

// SaveHost writes host.json (0600).
func (s *Store) SaveHost(c HostConfig) error {
	if c.Version == 0 {
		c.Version = 1
	}
	for _, p := range []int{c.UIPort, c.Caddy.HTTPSPort, c.Caddy.HTTPPort, c.Relay.Port} {
		if err := CheckPort(p); err != nil {
			return err
		}
	}
	switch c.Caddy.ACME {
	case "tls-alpn", "dns-duckdns":
	default:
		return fmt.Errorf("store: unknown caddy.acme %q", c.Caddy.ACME)
	}
	if c.InboxPort != 0 {
		if err := CheckInboxPort(c); err != nil {
			return err
		}
	}
	return s.locked(func() error { return writeJSON(s.Path("host.json"), c) })
}

func (s *Store) locked(f func() error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrClosed
	}
	return f()
}

func checkServerID(id string) error {
	if !hostproto.ValidServerID(id) {
		return fmt.Errorf("store: invalid server id %q", id)
	}
	return nil
}

// Servers returns every servers/<id>/server.json, sorted by id. Folders without a server.json
// (a server deleted with its data kept) are skipped.
func (s *Store) Servers() ([]ServerConfig, error) {
	ents, err := os.ReadDir(s.Path("servers"))
	if err != nil {
		return nil, fmt.Errorf("store: %w", err)
	}
	var out []ServerConfig
	for _, e := range ents {
		if !e.IsDir() || !hostproto.ValidServerID(e.Name()) {
			continue
		}
		c, err := s.LoadServer(e.Name())
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// LoadServer reads servers/<id>/server.json. A missing server wraps fs.ErrNotExist.
func (s *Store) LoadServer(id string) (ServerConfig, error) {
	if err := checkServerID(id); err != nil {
		return ServerConfig{}, err
	}
	b, err := os.ReadFile(s.Path("servers", id, "server.json"))
	if err != nil {
		return ServerConfig{}, fmt.Errorf("store: server %s: %w", id, err)
	}
	var c ServerConfig
	if err := json.Unmarshal(b, &c); err != nil {
		return ServerConfig{}, fmt.Errorf("store: server %s: %w", id, err)
	}
	if c.Version > 1 {
		return ServerConfig{}, fmt.Errorf("store: server %s: version %d is newer than this app", id, c.Version)
	}
	if c.ID != id {
		return ServerConfig{}, fmt.Errorf("store: server %s: file names id %q", id, c.ID)
	}
	return c, nil
}

// SaveServer writes servers/<id>/server.json, creating the server folder.
func (s *Store) SaveServer(c ServerConfig) error {
	if err := checkServerID(c.ID); err != nil {
		return err
	}
	if c.Version == 0 {
		c.Version = 1
	}
	switch c.Role {
	case RoleCreator, RoleCreatorExternal, RoleRegional:
	default:
		return fmt.Errorf("store: unknown server role %q", c.Role)
	}
	if c.Role == RoleRegional && c.Creator == nil {
		return errors.New("store: a regional server needs its creator link")
	}
	for _, p := range []int{c.Ports.NakamaAPI, c.Ports.NakamaConsole, c.Ports.Postgres} {
		if p != 0 {
			if err := CheckPort(p); err != nil {
				return err
			}
		}
	}
	return s.locked(func() error {
		dir := s.Path("servers", c.ID)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return fmt.Errorf("store: %w", err)
		}
		return writeJSON(s.Path("servers", c.ID, "server.json"), c)
	})
}

// DeleteServer forgets a server. With deleteData false only server.json goes: the database,
// modules, settings and secrets stay, so saving a server with the same id later finds its
// data again. With deleteData true servers/<id>/, secrets/<id>.json and public/<id>/ are
// removed. The server must be stopped first.
func (s *Store) DeleteServer(id string, deleteData bool) error {
	if err := checkServerID(id); err != nil {
		return err
	}
	return s.locked(func() error {
		if !deleteData {
			err := os.Remove(s.Path("servers", id, "server.json"))
			if err != nil && !errors.Is(err, fs.ErrNotExist) {
				return fmt.Errorf("store: %w", err)
			}
			return nil
		}
		for _, p := range []string{s.Path("servers", id), s.Path("public", id), s.Path("secrets", id+".json")} {
			if err := os.RemoveAll(p); err != nil {
				return fmt.Errorf("store: %w", err)
			}
		}
		return nil
	})
}

// Settings reads servers/<id>/settings.json: the exact signed settings bytes and their
// parsed, validated form.
func (s *Store) Settings(id string) (raw []byte, gs hostproto.GameSettings, err error) {
	if err := checkServerID(id); err != nil {
		return nil, gs, err
	}
	raw, err = os.ReadFile(s.Path("servers", id, "settings.json"))
	if err != nil {
		return nil, gs, fmt.Errorf("store: settings of %s: %w", id, err)
	}
	gs, err = parseSettings(raw)
	if err != nil {
		return nil, gs, fmt.Errorf("store: settings of %s: %w", id, err)
	}
	return raw, gs, nil
}

// SaveSettings stores raw verbatim (it is never re-marshalled, so its digest stays the same)
// after checking that it parses and validates.
func (s *Store) SaveSettings(id string, raw []byte) error {
	if err := checkServerID(id); err != nil {
		return err
	}
	if _, err := parseSettings(raw); err != nil {
		return fmt.Errorf("store: settings: %w", err)
	}
	return s.locked(func() error {
		dir := s.Path("servers", id)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return fmt.Errorf("store: %w", err)
		}
		return privfile.Write(s.Path("servers", id, "settings.json"), raw)
	})
}

func parseSettings(raw []byte) (hostproto.GameSettings, error) {
	var gs hostproto.GameSettings
	if err := json.Unmarshal(raw, &gs); err != nil {
		return gs, err
	}
	return gs, gs.Validate()
}
