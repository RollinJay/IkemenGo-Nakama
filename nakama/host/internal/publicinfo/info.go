// Package publicinfo writes what a server publishes about itself under
// /.well-known/ikemen/ (spec §2.4.3, §3.7): the signed ServerInfo (info.json) and, for the
// creator, the deterministic modules bundle (§3.2). It also holds the small pieces the creator
// and regional flows share: the secret list used by every secret scan, the regional mirror
// state, and the app version written into replies and info.
package publicinfo

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/safehttp"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/store"
	"github.com/ikemen-engine/Ikemen-GO/nakama/hostproto"
)

// AppVersion is the host app's version, written into replies and info.json. The program sets
// it at build time (-ldflags "-X .../publicinfo.AppVersion=<version>").
var AppVersion = "dev"

// Log receives the jobs' messages (no secrets, no URL queries). The program points it at the
// supervisor's log; it discards them by default.
var Log = func(format string, args ...any) {}

// WellKnownPrefix is the URL path every public file is served under (§3.11 Caddyfile).
const WellKnownPrefix = "/.well-known/ikemen/"

// WellKnownURL is https://host[:port]/.well-known/ikemen/<name> (no port when 443).
func WellKnownURL(host string, port int, name string) string {
	h := host
	if port != 443 && port != 0 {
		h = net.JoinHostPort(host, strconv.Itoa(port))
	}
	return "https://" + h + WellKnownPrefix + name
}

// PublicDir is public/<id>/, the folder Caddy serves for a server under /.well-known/ikemen/.
func PublicDir(st *store.Store, id string) string { return st.Path("public", id) }

// ModulesDir is the folder whose modules a server runs: its deployed servers/<id>/modules, or
// for a list-only creator the existing server's folder (ModulesSource "folder:<path>").
func ModulesDir(st *store.Store, cfg store.ServerConfig) string {
	if cfg.Role == store.RoleCreatorExternal {
		if p, ok := strings.CutPrefix(cfg.ModulesSource, "folder:"); ok && p != "" {
			return p
		}
	}
	return st.Path("servers", cfg.ID, "modules")
}

// PublishModules builds the modules bundle of modulesDir into public/<id>/modules/ (and the
// export folder's modules/ for a list-only creator) and returns the settings' modules
// reference, with the URL under the server's public host.
func PublishModules(st *store.Store, id, modulesDir string) (hostproto.ModulesRef, error) {
	cfg, err := st.LoadServer(id)
	if err != nil {
		return hostproto.ModulesRef{}, err
	}
	if !hostproto.ValidHost(cfg.PublicHost) {
		return hostproto.ModulesRef{}, fmt.Errorf("publicinfo: server %s has no public host yet", id)
	}
	sum, digest, err := BuildModulesBundle(modulesDir, filepath.Join(PublicDir(st, id), "modules"))
	if err != nil {
		return hostproto.ModulesRef{}, err
	}
	// Volunteers fetch the bundle through safehttp, whose answers are capped: a bigger bundle
	// would pass every check here and then fail on every volunteer's machine.
	if fi, err := os.Stat(filepath.Join(PublicDir(st, id), "modules", sum+".tar.gz")); err != nil {
		return hostproto.ModulesRef{}, fmt.Errorf("publicinfo: %w", err)
	} else if fi.Size() > safehttp.DefaultMaxBody {
		return hostproto.ModulesRef{}, fmt.Errorf("%w: the bundle is %d bytes; volunteers can download at most %d", ErrBadBundle, fi.Size(), safehttp.DefaultMaxBody)
	}
	if cfg.Role == store.RoleCreatorExternal && cfg.ExportDir != "" {
		if _, _, err := BuildModulesBundle(modulesDir, filepath.Join(cfg.ExportDir, "modules")); err != nil {
			return hostproto.ModulesRef{}, err
		}
	}
	return hostproto.ModulesRef{
		Digest: digest,
		URL:    WellKnownURL(cfg.PublicHost, cfg.PublicPort, "modules/"+sum+".tar.gz"),
		SHA256: sum,
	}, nil
}

// KnownSecrets returns every secret value this machine holds (spec §6.1): each server's
// ServerSecrets, the relay secret, the DuckDNS token, and the publishing and host key seeds in
// hex and base64. Secret scans (invites, lists, info.json, game zips) refuse data holding any
// of them. Missing secrets are skipped; none is created except the relay secret.
func KnownSecrets(st *store.Store) ([]string, error) {
	var out []string
	servers, err := st.Servers()
	if err != nil {
		return nil, err
	}
	for _, s := range servers {
		x, err := st.Secrets(s.ID)
		if err != nil {
			return nil, err
		}
		out = append(out, x.All()...)
	}
	relay, err := st.RelaySecret()
	if err != nil {
		return nil, err
	}
	out = append(out, relay)
	if tok, err := st.DuckDNSToken(); err == nil {
		out = append(out, tok)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if priv, _, err := st.PublishingKey(); err == nil {
		out = append(out, seedForms(priv)...)
	} else if !errors.Is(err, store.ErrNoPublishingKey) {
		return nil, err
	}
	host, err := st.HostKey()
	if err != nil {
		return nil, err
	}
	out = append(out, seedForms(host)...)
	var clean []string
	for _, s := range out {
		if len(s) >= 8 {
			clean = append(clean, s)
		}
	}
	return clean, nil
}

// seedForms are the text forms a key's seed could leak in.
func seedForms(priv ed25519.PrivateKey) []string {
	seed := priv.Seed()
	return []string{
		hex.EncodeToString(seed),
		strings.ToUpper(hex.EncodeToString(seed)),
		base64.StdEncoding.EncodeToString(seed),
		base64.RawStdEncoding.EncodeToString(seed),
		base64.RawURLEncoding.EncodeToString(seed),
		base64.URLEncoding.EncodeToString(seed),
	}
}

// MirrorState is a regional server's view of its creator (servers/<id>/mirror.json), written
// by regional.MirrorJob and read for info.json.
type MirrorState struct {
	V             int       `json:"v"`
	CreatorSeenAt time.Time `json:"creator_seen_at,omitzero"` // last successful, verified fetch of the creator's list
	ListSeq       int64     `json:"list_seq"`                 // seq of the list accepted last
	Source        string    `json:"source,omitempty"`         // the URL it came from (no query)
	Listed        bool      `json:"listed"`                   // an active entry has our host key and id
	ListedSince   time.Time `json:"listed_since,omitzero"`
	Paused        bool      `json:"paused,omitempty"` // our entry is in the list, paused
	LastError     string    `json:"last_error,omitempty"`
	LastTry       time.Time `json:"last_try,omitzero"`
}

// LoadMirrorState reads servers/<id>/mirror.json; a missing file gives an empty state.
func LoadMirrorState(st *store.Store, id string) (MirrorState, error) {
	var m MirrorState
	b, err := os.ReadFile(st.Path("servers", id, "mirror.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return MirrorState{V: 1}, nil
	}
	if err != nil {
		return m, fmt.Errorf("publicinfo: %w", err)
	}
	if err := json.Unmarshal(b, &m); err != nil {
		return MirrorState{V: 1}, fmt.Errorf("publicinfo: mirror.json: %w", err)
	}
	return m, nil
}

// SaveMirrorState writes servers/<id>/mirror.json.
func SaveMirrorState(st *store.Store, id string, m MirrorState) error {
	m.V = 1
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(st.Path("servers", id, "mirror.json"), append(b, '\n'), 0o600)
}

// creatorListHead reads list_id and seq from creator/list.json (the creator package's state).
func creatorListHead(st *store.Store) (listID string, seq int64, err error) {
	b, err := os.ReadFile(st.Path("creator", "list.json"))
	if err != nil {
		return "", 0, fmt.Errorf("publicinfo: creator list state: %w", err)
	}
	var h struct {
		ListID string `json:"list_id"`
		Seq    int64  `json:"seq"`
	}
	if err := json.Unmarshal(b, &h); err != nil {
		return "", 0, fmt.Errorf("publicinfo: creator/list.json: %w", err)
	}
	return h.ListID, h.Seq, nil
}

// BuildInfo returns the server's current ServerInfo (unsigned), from its config, settings,
// modules and list state, signed_at = now.
func BuildInfo(st *store.Store, id string, now time.Time) (hostproto.ServerInfo, error) {
	cfg, err := st.LoadServer(id)
	if err != nil {
		return hostproto.ServerInfo{}, err
	}
	raw, gs, err := st.Settings(id)
	if err != nil {
		return hostproto.ServerInfo{}, err
	}
	modDigest, err := hostproto.ModulesDigest(os.DirFS(ModulesDir(st, cfg)))
	if err != nil {
		return hostproto.ServerInfo{}, fmt.Errorf("publicinfo: server %s: %w", id, err)
	}
	hc, err := st.LoadHost()
	if err != nil {
		return hostproto.ServerInfo{}, err
	}
	info := hostproto.ServerInfo{
		V:              1,
		ServerID:       id,
		Host:           cfg.PublicHost,
		Game:           gs.Game,
		Build:          gs.Build,
		Region:         cfg.Region,
		SettingsDigest: hostproto.SettingsDigest(raw),
		ModulesDigest:  modDigest,
		NakamaVersion:  gs.NakamaVersion,
		AppVersion:     AppVersion,
		Relay:          hc.Relay.Enabled,
		SignedAt:       now.UTC().Truncate(time.Second),
	}
	if v := hc.Programs["nakama"].Version; v != "" && cfg.Role != store.RoleCreatorExternal {
		info.NakamaVersion = v
	}
	switch cfg.Role {
	case store.RoleRegional:
		if cfg.Creator == nil {
			return hostproto.ServerInfo{}, fmt.Errorf("publicinfo: regional server %s has no creator link", id)
		}
		info.ListID = cfg.Creator.ListID
		m, err := LoadMirrorState(st, id)
		if err != nil {
			return hostproto.ServerInfo{}, err
		}
		info.ListSeq = m.ListSeq
		info.CreatorSeenAt = m.CreatorSeenAt
	case store.RoleCreatorExternal:
		info.Relay = gs.RelayRecommended
		fallthrough
	default:
		info.ListID, info.ListSeq, err = creatorListHead(st)
		if err != nil {
			return hostproto.ServerInfo{}, err
		}
	}
	if err := info.Validate(); err != nil {
		return hostproto.ServerInfo{}, err
	}
	return info, nil
}

// WriteInfo signs the server's ServerInfo with this machine's host key and writes it to
// public/<id>/info.json; for the creator roles it also writes the modules bundle of the
// modules the server runs to public/<id>/modules/, and for a list-only creator both go to its
// export folder too. The info is refused if it holds a known secret.
func WriteInfo(st *store.Store, id string) (hostproto.ServerInfo, error) {
	info, err := BuildInfo(st, id, time.Now())
	if err != nil {
		return info, err
	}
	payload, err := json.Marshal(info)
	if err != nil {
		return info, err
	}
	secrets, err := KnownSecrets(st)
	if err != nil {
		return info, err
	}
	if err := hostproto.RejectSecrets(payload, secrets); err != nil {
		return info, fmt.Errorf("publicinfo: info.json: %w", err)
	}
	key, err := st.HostKey()
	if err != nil {
		return info, err
	}
	env, err := hostproto.Sign(hostproto.KindServerInfo, payload, key)
	if err != nil {
		return info, err
	}
	data := hostproto.MarshalEnvelope(env)
	cfg, err := st.LoadServer(id)
	if err != nil {
		return info, err
	}
	dirs := []string{PublicDir(st, id)}
	if cfg.Role == store.RoleCreatorExternal && cfg.ExportDir != "" {
		dirs = append(dirs, cfg.ExportDir)
	}
	for _, dir := range dirs {
		if cfg.Role != store.RoleRegional {
			if _, _, err := BuildModulesBundle(ModulesDir(st, cfg), filepath.Join(dir, "modules")); err != nil {
				return info, err
			}
		}
		if err := writeFileAtomic(filepath.Join(dir, "info.json"), data, 0o644); err != nil {
			return info, err
		}
	}
	return info, nil
}

// Intervals of InfoJob; variables so tests can shorten them.
var (
	infoEvery = 30 * time.Minute // re-sign at least this often (signed_at stays fresh)
	infoCheck = time.Minute      // how often the inputs are compared with the last info
)

// InfoJob returns the job that keeps public/<id>/info.json current: it writes it at once,
// again whenever the settings, modules, list seq or creator-seen time change (checked every
// minute), and at least every 30 minutes.
func InfoJob(st *store.Store, serverID string) Job {
	return &infoJob{st: st, id: serverID}
}

type infoJob struct {
	st   *store.Store
	id   string
	last string // hash of the last info written, without signed_at
	at   time.Time
}

func (j *infoJob) Name() string { return "info:" + j.id }

func (j *infoJob) Run(ctx context.Context) error {
	t := time.NewTicker(infoCheck)
	defer t.Stop()
	for {
		j.tick()
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		}
	}
}

func (j *infoJob) tick() {
	// A fixed signed_at, so only real changes alter the hash.
	info, err := BuildInfo(j.st, j.id, time.Unix(1, 0))
	if err != nil {
		Log("info %s: %v", j.id, err)
		return
	}
	b, _ := json.Marshal(info)
	sum := sha256.Sum256(b)
	h := hex.EncodeToString(sum[:])
	if h == j.last && time.Since(j.at) < infoEvery {
		return
	}
	if _, err := WriteInfo(j.st, j.id); err != nil {
		Log("info %s: %v", j.id, err)
		return
	}
	j.last, j.at = h, time.Now()
}
