package regional

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/privfile"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/publicinfo"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/store"
	"github.com/ikemen-engine/Ikemen-GO/nakama/hostproto"
)

// JoinAnswers are the volunteer's choices for a server set up from an invite (§1.3 steps 3-8).
type JoinAnswers struct {
	ServerID    string `json:"server_id"`    // default <game>-<region>
	Region      string `json:"region"`       // must be the invite's when it is locked; default the invite's
	RegionLabel string `json:"region_label"` // default the invite's
	ServerName  string `json:"server_name"`  // shown to players; default "<title> (<region label>)"
	Operator    string `json:"operator"`     // the public operator name, printable ASCII, 1-32
	PublicHost  string `json:"public_host"`
	PublicPort  int    `json:"public_port"` // 0: 443
	// AcceptCustomModules is the volunteer's OK after the custom-modules review; required
	// when the modules are not official.
	AcceptCustomModules bool `json:"accept_custom_modules"`
	// PublishConsent is the tick "my server's address will be listed for every player"; the
	// reply code is made only with it (it can also be given later with SetPublishConsent).
	PublishConsent bool `json:"publish_consent"`
	// ReviewedInvite (host code setups, set by the app, never by a request body) is the
	// IKH1-INV code the volunteer checked: SetupFromHostCode fetches the invite again and
	// stops when its settings (and so its modules) are not that invite's, so custom modules
	// are only installed as they were reviewed.
	ReviewedInvite string `json:"-"`
}

// joinState is servers/<id>/join.json (private): the reply inputs that are not in
// server.json, and for a server set up with a host code, the code, its id, the creator's site
// and the request sent there.
type joinState struct {
	V              int    `json:"v"`
	ServerName     string `json:"server_name"`
	PublishConsent bool   `json:"publish_consent"`

	HostCode      string    `json:"host_code,omitempty"` // canonical HOST-…; it only lets the host ask
	CodeID        string    `json:"code_id,omitempty"`   // hc_…
	Origin        string    `json:"origin,omitempty"`    // https://host[:port] of the creator's join service
	RequestID     string    `json:"request_id,omitempty"`
	RequestStatus string    `json:"request_status,omitempty"`
	Reason        string    `json:"reason,omitempty"`
	SentAt        time.Time `json:"sent_at,omitzero"`
	CheckedAt     time.Time `json:"checked_at,omitzero"`
	RequestError  string    `json:"request_error,omitempty"`
}

// joinMu serializes join.json's read-modify-write (the request job and the UI both change it).
var joinMu sync.Mutex

// updateJoin changes servers/<id>/join.json under joinMu.
func updateJoin(st *store.Store, id string, f func(*joinState) error) (joinState, error) {
	joinMu.Lock()
	defer joinMu.Unlock()
	j, err := loadJoin(st, id)
	if err != nil {
		return j, err
	}
	if err := f(&j); err != nil {
		return j, err
	}
	return j, saveJoin(st, id, j)
}

func loadJoin(st *store.Store, id string) (joinState, error) {
	var j joinState
	b, err := os.ReadFile(st.Path("servers", id, "join.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return joinState{V: 1}, nil
	}
	if err != nil {
		return j, fmt.Errorf("regional: %w", err)
	}
	return j, json.Unmarshal(b, &j)
}

func saveJoin(st *store.Store, id string, j joinState) error {
	j.V = 1
	b, _ := json.MarshalIndent(j, "", "  ")
	return privfile.Write(st.Path("servers", id, "join.json"), append(b, '\n'))
}

// LoadTrust reads servers/<id>/creator-trust.json (an empty state when missing).
func LoadTrust(st *store.Store, id string) (hostproto.TrustState, error) {
	var t hostproto.TrustState
	b, err := os.ReadFile(st.Path("servers", id, "creator-trust.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return hostproto.TrustState{}, nil
	}
	if err != nil {
		return t, fmt.Errorf("regional: %w", err)
	}
	if err := json.Unmarshal(b, &t); err != nil {
		return hostproto.TrustState{}, fmt.Errorf("regional: creator-trust.json: %w", err)
	}
	return t, nil
}

func saveTrust(st *store.Store, id string, t hostproto.TrustState) error {
	b, _ := json.MarshalIndent(t, "", "  ")
	return publicinfo.WriteFileAtomic(st.Path("servers", id, "creator-trust.json"), append(b, '\n'))
}

// anchorsOf are the trust anchors of a server's creator link.
func anchorsOf(link *store.CreatorLink) (hostproto.TrustAnchors, error) {
	if link == nil {
		return hostproto.TrustAnchors{}, errors.New("regional: the server has no creator link")
	}
	roots, err := hostproto.ParsePublicKeys(link.CreatorKeys)
	if err != nil {
		return hostproto.TrustAnchors{}, err
	}
	recovery, err := hostproto.ParsePublicKeys(link.RecoveryKeys)
	if err != nil {
		return hostproto.TrustAnchors{}, err
	}
	return hostproto.TrustAnchors{Roots: roots, Recovery: recovery, ListID: link.ListID}, nil
}

// trustsRoot tells whether the existing server s trusts root for its creator's list: one of
// its creator link's roots or a root it learned through a verified list, and not revoked.
// A new invite for the same list must come from such a root (§6.2 5): after a key change the
// creator's invites carry the new root, which this server learned from the signed list.
func trustsRoot(st *store.Store, s store.ServerConfig, root string) bool {
	a, err := anchorsOf(s.Creator)
	if err != nil {
		return false
	}
	trust, err := LoadTrust(st, s.ID)
	if err != nil {
		return false
	}
	return slices.ContainsFunc(a.TrustedRoots(trust), func(k ed25519.PublicKey) bool {
		return hostproto.FormatPublicKey(k) == root
	})
}

func randomHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

// SetupFromInvite sets up a regional server from an invite code (§1.3): ParseInvite (typed
// fingerprint first), the custom-modules OK when the modules are not official, the bundle
// downloaded and verified into <root>/bundles/, then the server's config (role regional,
// modules "bundle:<sha256>", fresh ports and server key), its settings stored verbatim and the
// trust state of the list fetched. A machine already following this list_id with another root
// key is refused (ErrDifferentCreator).
func SetupFromInvite(ctx context.Context, st *store.Store, code, fingerprintPrefix string, a JoinAnswers) (store.ServerConfig, error) {
	tmp, err := os.MkdirTemp("", "ikemen-join-")
	if err != nil {
		return store.ServerConfig{}, err
	}
	defer os.RemoveAll(tmp)
	bundlePath := filepath.Join(tmp, "bundle.tar.gz")
	sum, err := parseInvite(ctx, HTTPClient(), code, fingerprintPrefix, bundlePath, time.Now())
	if err != nil {
		return store.ServerConfig{}, err
	}
	return setupFromSummary(st, sum, bundlePath, a, joinState{})
}

// setupFromSummary is the setup after the invite was opened and summarized (by a typed
// fingerprint or a host code): the downloaded bundle is at bundlePath; js holds the host code
// fields to keep in join.json.
func setupFromSummary(st *store.Store, sum InviteSummary, bundlePath string, a JoinAnswers, js joinState) (store.ServerConfig, error) {
	inv, gs := sum.Invite, sum.Settings
	if sum.ModulesError != "" {
		return store.ServerConfig{}, fmt.Errorf("regional: modules bundle: %s", sum.ModulesError)
	}
	if !sum.Official && !a.AcceptCustomModules {
		return store.ServerConfig{}, ErrCustomModules
	}

	region, label := a.Region, a.RegionLabel
	if region == "" {
		region = inv.Region.ID
	}
	if inv.Region.Locked && region != inv.Region.ID {
		return store.ServerConfig{}, fmt.Errorf("regional: the invite locks the region to %q", inv.Region.ID)
	}
	if !inv.AllowsRegion(region) {
		return store.ServerConfig{}, fmt.Errorf("regional: the invite is not for region %q", region)
	}
	if label == "" {
		label = inv.Region.Label
		for _, r := range inv.Regions {
			if r.ID == region {
				label = r.Label
			}
		}
	}
	if !hostproto.ValidRegionID(region) {
		return store.ServerConfig{}, errors.New("regional: choose your server's region")
	}
	id := a.ServerID
	if id == "" {
		id = strings.ReplaceAll(gs.Game, "_", "-") + "-" + region
	}
	port := a.PublicPort
	if port == 0 {
		port = 443
	}
	name := a.ServerName
	if name == "" {
		name = gs.Title + " (" + label + ")"
		if len(name) > 64 {
			name = gs.Title
		}
	}

	servers, err := st.Servers()
	if err != nil {
		return store.ServerConfig{}, err
	}
	for _, s := range servers {
		if s.ID == id {
			return store.ServerConfig{}, fmt.Errorf("regional: a server %s already exists here", id)
		}
		if s.Creator != nil && s.Creator.ListID == inv.ListID && !trustsRoot(st, s, inv.CreatorKeys[0]) {
			return store.ServerConfig{}, ErrDifferentCreator
		}
	}

	// The reply this server will send must pass the creator's checks: check the names now.
	hostKey, err := st.HostKey()
	if err != nil {
		return store.ServerConfig{}, err
	}
	serverKey := randomHex(12)
	probeReply := hostproto.Reply{
		V: 1, InviteID: inv.InviteID, ListID: inv.ListID, SettingsDigest: inv.SettingsDigest,
		CreatedAt: time.Now().UTC(), HostKey: hostproto.FormatPublicKey(hostKey.Public().(ed25519.PublicKey)),
		Operator: a.Operator, AppVersion: publicinfo.AppVersion, PublishConsent: true,
		Server: hostproto.ReplyServer{ID: id, Name: name, Region: region, RegionLabel: label,
			Host: a.PublicHost, Port: port, SSL: true, ServerKey: serverKey},
	}
	if err := probeReply.Validate(); err != nil && !errors.Is(err, hostproto.ErrReservedName) {
		return store.ServerConfig{}, err
	}

	// The verified bundle goes to its content-addressed place.
	bundle := publicinfo.BundlePath(st, gs.Modules.SHA256)
	if err := os.MkdirAll(filepath.Dir(bundle), 0o700); err != nil {
		return store.ServerConfig{}, err
	}
	b, err := os.ReadFile(bundlePath)
	if err != nil {
		return store.ServerConfig{}, err
	}
	if err := publicinfo.WriteFileAtomic(bundle, b); err != nil {
		return store.ServerConfig{}, err
	}

	api, pg, err := st.FreeServerPorts()
	if err != nil {
		return store.ServerConfig{}, err
	}
	cfg := store.ServerConfig{
		ID: id, Role: store.RoleRegional, Enabled: true, Title: gs.Title, Region: region,
		RegionLabel: label, Operator: a.Operator, PublicHost: a.PublicHost, PublicPort: port,
		ServerKey: serverKey, ModulesSource: "bundle:" + gs.Modules.SHA256, AutoApplySettings: true,
		Creator: &store.CreatorLink{
			ListID: inv.ListID, ListURLs: slices.Clone(inv.ListURLs), CreatorKeys: slices.Clone(inv.CreatorKeys),
			RecoveryKeys: slices.Clone(inv.RecoveryKeys), InviteID: inv.InviteID,
			CreatorName: inv.CreatorName, Fingerprint: sum.Fingerprint,
		},
	}
	cfg.Ports.NakamaAPI, cfg.Ports.NakamaConsole, cfg.Ports.Postgres = api, api+1, pg
	if cfg.Creator.RecoveryKeys == nil {
		cfg.Creator.RecoveryKeys = []string{}
	}
	if err := st.SaveServer(cfg); err != nil {
		return cfg, err
	}
	if err := st.SaveSettings(id, inv.Settings); err != nil {
		return cfg, err
	}
	js.ServerName, js.PublishConsent = name, a.PublishConsent
	if err := saveJoin(st, id, js); err != nil {
		return cfg, err
	}
	if sum.List != nil {
		if err := saveTrust(st, id, sum.trust); err != nil {
			return cfg, err
		}
		if err := publicinfo.WriteFileAtomic(filepath.Join(publicinfo.PublicDir(st, id), "servers.json"), sum.listBody); err != nil {
			return cfg, err
		}
		m := publicinfo.MirrorState{CreatorSeenAt: time.Now().UTC().Truncate(time.Second), ListSeq: sum.List.Seq, Source: sum.ListURL}
		if err := publicinfo.SaveMirrorState(st, id, m); err != nil {
			return cfg, err
		}
	} else if err := saveTrust(st, id, hostproto.TrustState{LearnedRoots: []string{}, Revoked: []string{}}); err != nil {
		return cfg, err
	}
	return cfg, nil
}

// SetPublishConsent records the volunteer's consent to be listed (the reply needs it).
func SetPublishConsent(st *store.Store, serverID string, consent bool) error {
	_, err := updateJoin(st, serverID, func(j *joinState) error { j.PublishConsent = consent; return nil })
	return err
}

// CheckJoinNames checks the names and public address a repeated join setup would save for an
// existing regional server, the same way the first setup does: the reply this server sends
// must pass the creator's checks. Reserved words are left to the creator (allow_names). An
// empty value stands for the one saved now (as the setup keeps it).
func CheckJoinNames(st *store.Store, serverID, name, operator, regionLabel, host string, port int) error {
	cfg, err := st.LoadServer(serverID)
	if err != nil {
		return err
	}
	if cfg.Role != store.RoleRegional || cfg.Creator == nil {
		return fmt.Errorf("regional: %s is not a regional server", serverID)
	}
	if name == "" {
		j, err := loadJoin(st, serverID)
		if err != nil {
			return err
		}
		name = j.ServerName
	}
	if operator == "" {
		operator = cfg.Operator
	}
	if regionLabel == "" {
		regionLabel = cfg.RegionLabel
	}
	if host == "" {
		host, port = cfg.PublicHost, cfg.PublicPort
	}
	if port == 0 {
		port = 443
	}
	raw, _, err := st.Settings(serverID)
	if err != nil {
		return err
	}
	hostKey, err := st.HostKey()
	if err != nil {
		return err
	}
	probeReply := hostproto.Reply{
		V: 1, InviteID: cfg.Creator.InviteID, ListID: cfg.Creator.ListID, SettingsDigest: hostproto.SettingsDigest(raw),
		CreatedAt: time.Now().UTC(), HostKey: hostproto.FormatPublicKey(hostKey.Public().(ed25519.PublicKey)),
		Operator: operator, AppVersion: publicinfo.AppVersion, PublishConsent: true,
		Server: hostproto.ReplyServer{ID: cfg.ID, Name: name, Region: cfg.Region, RegionLabel: regionLabel,
			Host: host, Port: port, SSL: true, ServerKey: randomHex(12)},
	}
	if err := probeReply.Validate(); err != nil && !errors.Is(err, hostproto.ErrReservedName) {
		return fmt.Errorf("regional: check the server name (1-64 plain characters), your public name and region name (1-32 plain characters) and the public address: %w", err)
	}
	return nil
}

// SetServerName changes the name players see for a regional server (a repeated join setup
// with a new name). An empty name keeps the current one.
func SetServerName(st *store.Store, serverID, name string) error {
	if name == "" {
		return nil
	}
	_, err := updateJoin(st, serverID, func(j *joinState) error { j.ServerName = name; return nil })
	return err
}

// Reply makes the reply code (IKH1-REP-…) for a regional server (§1.3 step 8, §3.4),
// self-signed by this machine's host key. It needs the publish consent.
func Reply(st *store.Store, serverID string) (string, error) {
	cfg, err := st.LoadServer(serverID)
	if err != nil {
		return "", err
	}
	if cfg.Role != store.RoleRegional || cfg.Creator == nil {
		return "", fmt.Errorf("regional: %s is not a regional server", serverID)
	}
	j, err := loadJoin(st, serverID)
	if err != nil {
		return "", err
	}
	if !j.PublishConsent {
		return "", errors.New("regional: the reply needs your consent to list this server's address for every player")
	}
	raw, gs, err := st.Settings(serverID)
	if err != nil {
		return "", err
	}
	hc, err := st.LoadHost()
	if err != nil {
		return "", err
	}
	key, err := st.HostKey()
	if err != nil {
		return "", err
	}
	name := j.ServerName
	if name == "" {
		name = gs.Title
	}
	r := hostproto.Reply{
		V: 1, InviteID: cfg.Creator.InviteID, ListID: cfg.Creator.ListID,
		SettingsDigest: hostproto.SettingsDigest(raw), CreatedAt: time.Now().UTC().Truncate(time.Second),
		HostKey: hostproto.FormatPublicKey(key.Public().(ed25519.PublicKey)), Operator: cfg.Operator,
		AppVersion: publicinfo.AppVersion,
		Server: hostproto.ReplyServer{ID: cfg.ID, Name: name, Region: cfg.Region, RegionLabel: cfg.RegionLabel,
			Host: cfg.PublicHost, Port: cfg.PublicPort, SSL: true, ServerKey: cfg.ServerKey},
		Relay: hc.Relay.Enabled, PublishConsent: true,
	}
	if err := r.Validate(); err != nil && !errors.Is(err, hostproto.ErrReservedName) {
		return "", err
	}
	payload, err := json.Marshal(r)
	if err != nil {
		return "", err
	}
	secrets, err := publicinfo.KnownSecrets(st)
	if err != nil {
		return "", err
	}
	if err := hostproto.RejectSecrets(payload, secrets); err != nil {
		return "", fmt.Errorf("regional: reply: %w", err)
	}
	env, err := hostproto.Sign(hostproto.KindReply, payload, key)
	if err != nil {
		return "", err
	}
	return hostproto.EncodeCode(env)
}

// ReplaceConfirm is the word ReplaceCreator needs typed.
const ReplaceConfirm = "REPLACE"

// ReplaceCreator moves a regional server to a creator key it does not trust yet (§6.2 5): the
// separate flow for a creator who could not rotate keys through the list. It needs the full
// new fingerprint typed (all 16 characters) and confirm == "REPLACE", an invite for the same
// list_id and game, and a list from the invite's URLs that verifies with the new keys. The
// trust state starts over from that list; settings that differ wait for the volunteer's OK
// (PendingSettings, ApplyPending).
func ReplaceCreator(ctx context.Context, st *store.Store, serverID, code, fullFingerprint, confirm string) error {
	if confirm != ReplaceConfirm {
		return fmt.Errorf("regional: type %s to confirm", ReplaceConfirm)
	}
	cfg, err := st.LoadServer(serverID)
	if err != nil {
		return err
	}
	if cfg.Role != store.RoleRegional || cfg.Creator == nil {
		return fmt.Errorf("regional: %s is not a regional server", serverID)
	}
	env, err := hostproto.DecodeCode(code)
	if err != nil {
		return err
	}
	if env.Format != hostproto.KindInvite {
		return ErrNotInvite
	}
	payload, err := env.PayloadBytes()
	if err != nil {
		return err
	}
	var head struct {
		CreatorKeys []string `json:"creator_keys"`
	}
	if err := json.Unmarshal(payload, &head); err != nil || len(head.CreatorKeys) == 0 {
		return errors.New("regional: the invite names no creator key")
	}
	first, err := hostproto.ParsePublicKey(head.CreatorKeys[0])
	if err != nil {
		return err
	}
	if !hostproto.FingerprintEquals(first, fullFingerprint) {
		return fmt.Errorf("%w (type the whole new fingerprint, 16 characters)", hostproto.ErrFingerprint)
	}
	now := time.Now()
	inv, anchors, err := hostproto.OpenInvite(env, fullFingerprint, now)
	if err != nil {
		return err
	}
	_, oldGS, err := st.Settings(serverID)
	if err != nil {
		return err
	}
	gs, err := inv.GameSettings()
	if err != nil {
		return err
	}
	if inv.ListID != cfg.Creator.ListID || gs.Game != oldGS.Game {
		return errors.New("regional: the invite is for another game or list; set up a new server for it instead")
	}
	c := HTTPClient()
	var (
		body  []byte
		l     hostproto.ServerList
		trust hostproto.TrustState
		probs []string
		from  string
	)
	for _, u := range inv.ListURLs {
		b, lst, t, err := fetchList(ctx, c, u, anchors, hostproto.TrustState{}, now)
		if err != nil {
			probs = append(probs, err.Error())
			continue
		}
		body, l, trust, from = b, lst, t, u
		break
	}
	if body == nil {
		return fmt.Errorf("regional: no list from the new creator's URLs verified: %s", strings.Join(probs, "; "))
	}
	cfg.Creator = &store.CreatorLink{
		ListID: inv.ListID, ListURLs: slices.Clone(inv.ListURLs), CreatorKeys: slices.Clone(inv.CreatorKeys),
		RecoveryKeys: slices.Clone(inv.RecoveryKeys), InviteID: inv.InviteID, CreatorName: inv.CreatorName,
		Fingerprint: hostproto.Fingerprint(first),
	}
	if cfg.Creator.RecoveryKeys == nil {
		cfg.Creator.RecoveryKeys = []string{}
	}
	if err := saveTrust(st, serverID, trust); err != nil {
		return err
	}
	if err := publicinfo.WriteFileAtomic(filepath.Join(publicinfo.PublicDir(st, serverID), "servers.json"), body); err != nil {
		return err
	}
	if err := setPending(st, &cfg, l.Settings); err != nil {
		return err
	}
	if err := st.SaveServer(cfg); err != nil {
		return err
	}
	m, err := publicinfo.LoadMirrorState(st, serverID)
	if err != nil {
		return err
	}
	m.CreatorSeenAt, m.ListSeq, m.Source = now.UTC().Truncate(time.Second), l.Seq, from
	return publicinfo.SaveMirrorState(st, serverID, m)
}
