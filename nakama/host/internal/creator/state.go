// Package creator holds the creator's flows (spec §1.1, §1.1a, §1.2, §1.4, §3.1): the creator
// keys and delegations, invites, reply checks and approval, the signed server list and its
// publishing, and polling the listed hosts. Its state lives in <root>/creator/ (§3.10):
// list.json (the unsigned list state), invites.json, hosts-status.json and published/<seq>.json.
package creator

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/publicinfo"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/store"
	"github.com/ikemen-engine/Ikemen-GO/nakama/hostproto"
)

// Log receives the jobs' messages (no secrets). The program points it at the supervisor log.
var Log = func(format string, args ...any) {}

// Invite statuses (creator/invites.json).
const (
	InviteOpen    = "open"
	InviteUsed    = "used"
	InviteRevoked = "revoked"
	InviteExpired = "expired" // reported by ListInvites for an open invite past its expiry
)

// Host statuses for SetHostStatus.
const (
	HostActive  = hostproto.StatusActive
	HostPaused  = hostproto.StatusPaused
	HostRemoved = "removed"
)

// ListState is creator/list.json: everything the signed list is built from, apart from the
// creator's own servers (their entries come from their server.json at each publish).
type ListState struct {
	V             int                     `json:"v"`
	ListID        string                  `json:"list_id"`
	Seq           int64                   `json:"seq"`            // seq of the last list published (0: none yet)
	DefaultServer string                  `json:"default_server"` // the creator's server whose settings the list carries
	ListURLs      []string                `json:"list_urls"`      // where the list is served (directory.urls, invite list_urls)
	Entries       []hostproto.ServerEntry `json:"entries"`        // regional hosts, active or paused
	Removed       []RemovedEntry          `json:"removed"`
	OwnAdded      map[string]time.Time    `json:"own_added,omitempty"` // added_at of the creator's own entries
	// ShippedRoots are the root keys the zips in players' hands ship. A delegation signed by
	// any other root must be co-signed by a recovery key, or players who install such a zip
	// after a key change refuse every list (see Delegate).
	ShippedRoots  []string  `json:"shipped_roots"`
	RevokedKeys   []string  `json:"revoked_keys,omitempty"` // keys this creator revoked (display, never delegated again)
	PublishedAt   time.Time `json:"published_at,omitzero"`
	PublishedHash string    `json:"published_hash,omitempty"` // content hash of the last list published
	// PublishedKeyChange: the last list published was a key change (signed directly by a root
	// or recovery key); it stays served until the list content changes (NeedsPublish).
	PublishedKeyChange bool      `json:"published_key_change,omitempty"`
	LastError          string    `json:"last_error,omitempty"` // the publisher job's last failure
	LastErrorAt        time.Time `json:"last_error_at,omitzero"`
}

// RemovedEntry is a host the creator removed.
type RemovedEntry struct {
	hostproto.ServerEntry
	RemovedAt time.Time `json:"removed_at"`
}

// InviteRecord is one invite in creator/invites.json. The note is private to the creator.
type InviteRecord struct {
	InviteID       string                 `json:"invite_id"`
	ServerID       string                 `json:"server_id"` // the creator's server whose settings it carries
	Note           string                 `json:"note"`
	Region         hostproto.InviteRegion `json:"region"`
	SettingsDigest string                 `json:"settings_digest"`
	IssuedAt       time.Time              `json:"issued_at"`
	ExpiresAt      time.Time              `json:"expires_at"`
	Status         string                 `json:"status"`
	UsedBy         string                 `json:"used_by,omitempty"` // the server id added from it
}

// mu serializes read-modify-write of the creator files (one Store per data root and process).
var mu sync.Mutex

func readJSON(path string, v any) (bool, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("creator: %w", err)
	}
	if err := json.Unmarshal(b, v); err != nil {
		return false, fmt.Errorf("creator: %s: %w", filepath.Base(path), err)
	}
	return true, nil
}

func writeJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Errorf("creator: %w", err)
	}
	return publicinfo.WriteFileAtomic(path, append(b, '\n'))
}

func randomID(prefix string) string {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		panic(err) // crypto/rand does not fail on supported platforms
	}
	return prefix + hex.EncodeToString(b)
}

// loadList reads creator/list.json; a missing file gives a fresh state with a new list id
// (not saved).
func loadList(st *store.Store) (ListState, error) {
	var ls ListState
	ok, err := readJSON(st.Path("creator", "list.json"), &ls)
	if err != nil {
		return ls, err
	}
	if !ok {
		ls = ListState{V: 1, ListID: randomID("lst_")}
	}
	if ls.V > 1 {
		return ls, fmt.Errorf("creator: list.json version %d is newer than this app", ls.V)
	}
	return ls, nil
}

func saveList(st *store.Store, ls ListState) error {
	ls.V = 1
	if ls.Entries == nil {
		ls.Entries = []hostproto.ServerEntry{}
	}
	if ls.Removed == nil {
		ls.Removed = []RemovedEntry{}
	}
	return writeJSON(st.Path("creator", "list.json"), ls)
}

// LoadListState returns creator/list.json (a fresh, unsaved state with a new list id when the
// file does not exist yet).
func LoadListState(st *store.Store) (ListState, error) {
	mu.Lock()
	defer mu.Unlock()
	return loadList(st)
}

// EnsureListState saves creator/list.json when it does not exist yet, so the list id is fixed
// (the root key file records it), and returns it.
func EnsureListState(st *store.Store) (ListState, error) {
	mu.Lock()
	defer mu.Unlock()
	ls, err := loadList(st)
	if err != nil {
		return ls, err
	}
	if _, err := os.Stat(st.Path("creator", "list.json")); errors.Is(err, fs.ErrNotExist) {
		if err := saveList(st, ls); err != nil {
			return ls, err
		}
	}
	return ls, nil
}

// SetDefaultServer makes id (a creator or list-only creator server) the list's default
// server, whose settings every list and invite carries, and sets where the list is served:
// listURLs, or when empty the default server's /.well-known/ikemen/servers.json.
func SetDefaultServer(st *store.Store, id string, listURLs []string) error {
	cfg, err := st.LoadServer(id)
	if err != nil {
		return err
	}
	if !isCreatorRole(cfg.Role) {
		return fmt.Errorf("creator: %s is not a creator server", id)
	}
	if len(listURLs) == 0 {
		if !hostproto.ValidHost(cfg.PublicHost) {
			return fmt.Errorf("creator: server %s has no public host yet", id)
		}
		listURLs = []string{publicinfo.WellKnownURL(cfg.PublicHost, cfg.PublicPort, "servers.json")}
	}
	mu.Lock()
	defer mu.Unlock()
	ls, err := loadList(st)
	if err != nil {
		return err
	}
	ls.DefaultServer = id
	ls.ListURLs = listURLs
	return saveList(st, ls)
}

func isCreatorRole(role string) bool {
	return role == store.RoleCreator || role == store.RoleCreatorExternal
}

func loadInvites(st *store.Store) ([]InviteRecord, error) {
	var out []InviteRecord
	if _, err := readJSON(st.Path("creator", "invites.json"), &out); err != nil {
		return nil, err
	}
	return out, nil
}

func saveInvites(st *store.Store, inv []InviteRecord) error {
	if inv == nil {
		inv = []InviteRecord{}
	}
	return writeJSON(st.Path("creator", "invites.json"), inv)
}

// publishedPath is creator/published/<seq>.json.
func publishedPath(st *store.Store, seq int64) string {
	return st.Path("creator", "published", strconv.FormatInt(seq, 10)+".json")
}

// LatestPublished returns the last list envelope published (creator/published/<seq>.json) and
// its seq. It wraps fs.ErrNotExist before the first publish.
func LatestPublished(st *store.Store) (hostproto.Envelope, int64, error) {
	ls, err := LoadListState(st)
	if err != nil {
		return hostproto.Envelope{}, 0, err
	}
	if ls.Seq == 0 {
		return hostproto.Envelope{}, 0, fmt.Errorf("creator: no list published yet: %w", fs.ErrNotExist)
	}
	b, err := os.ReadFile(publishedPath(st, ls.Seq))
	if err != nil {
		return hostproto.Envelope{}, 0, fmt.Errorf("creator: %w", err)
	}
	env, err := hostproto.UnmarshalEnvelope(b)
	if err != nil {
		return hostproto.Envelope{}, 0, err
	}
	return env, ls.Seq, nil
}
