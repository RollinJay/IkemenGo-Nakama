package hostproto

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

const day = 24 * time.Hour

// Limits of the payloads (§3.1-§3.7).
const (
	MaxInviteLifetime     = 60 * day
	MaxDelegationLifetime = 120 * day
	// MaxListLifetime bounds expires_at - issued_at of a list. The
	// publisher uses 30 days; the bound keeps a stolen publishing key from
	// making a list that never goes stale (§3.5 Expiry).
	MaxListLifetime   = 90 * day
	MaxListBytes      = 256 << 10
	MaxListEntries    = 64
	MaxMirrors        = 8
	MaxListURLs       = 4
	MaxRootKeys       = 4
	MaxRecoveryKeys   = 2
	MaxLearnedRoots   = 4
	MaxRevokedPerList = 64
)

// Delegation scopes.
const (
	ScopeList   = "list"
	ScopeInvite = "invite"
)

// List entry statuses.
const (
	StatusActive = "active"
	StatusPaused = "paused"
)

// Delegation is the payload of a KindDelegation envelope, signed directly
// by a root or recovery key: it lets Key sign lists and invites (Scope)
// of ListID between IssuedAt and ExpiresAt (at most 120 days) (§3.1).
type Delegation struct {
	V         int       `json:"v"`
	ListID    string    `json:"list_id"`
	Key       string    `json:"key"`
	IssuedAt  time.Time `json:"issued_at"`
	ExpiresAt time.Time `json:"expires_at"`
	Scope     []string  `json:"scope"`
}

// Validate checks the delegation's fields and lifetime.
func (d Delegation) Validate() error {
	if err := checkV("delegation", d.V); err != nil {
		return err
	}
	if !listIDRe.MatchString(d.ListID) {
		return fmt.Errorf("delegation: list_id %q is not lst_<id>", d.ListID)
	}
	if _, err := ParsePublicKey(d.Key); err != nil {
		return fmt.Errorf("delegation: key: %w", err)
	}
	if err := lifetime("delegation", d.IssuedAt, d.ExpiresAt, MaxDelegationLifetime); err != nil {
		return err
	}
	if len(d.Scope) == 0 || len(d.Scope) > 2 {
		return errors.New("delegation: scope must hold list, invite or both")
	}
	seen := map[string]bool{}
	for _, s := range d.Scope {
		if (s != ScopeList && s != ScopeInvite) || seen[s] {
			return fmt.Errorf("delegation: bad scope %q", s)
		}
		seen[s] = true
	}
	return nil
}

// Allows tells whether the delegation's scope holds scope.
func (d Delegation) Allows(scope string) bool {
	for _, s := range d.Scope {
		if s == scope {
			return true
		}
	}
	return false
}

// lifetime checks that both times are set and 0 < expires - issued <= max.
func lifetime(what string, issued, expires time.Time, max time.Duration) error {
	if issued.IsZero() || expires.IsZero() {
		return fmt.Errorf("%s: issued_at and expires_at are required", what)
	}
	if !expires.After(issued) {
		return fmt.Errorf("%s: expires_at is not after issued_at", what)
	}
	if expires.Sub(issued) > max {
		return fmt.Errorf("%s: valid for more than %d days", what, int(max/day))
	}
	return nil
}

// InviteRegion is the region an invite suggests (§3.3).
type InviteRegion struct {
	ID     string `json:"id"`
	Label  string `json:"label"`
	Locked bool   `json:"locked"`
}

// Invite is the payload of a KindInvite envelope (§3.3).
type Invite struct {
	V            int          `json:"v"`
	InviteID     string       `json:"invite_id"`
	ListID       string       `json:"list_id"`
	IssuedAt     time.Time    `json:"issued_at"`
	ExpiresAt    time.Time    `json:"expires_at"`
	CreatorName  string       `json:"creator_name"`
	CreatorKeys  []string     `json:"creator_keys"`
	RecoveryKeys []string     `json:"recovery_keys"`
	ListURLs     []string     `json:"list_urls"`
	Region       InviteRegion `json:"region"`
	// Regions, when not empty, are the only regions a server answering this
	// invite may be in (a host code limited to some regions). Old apps
	// ignore the field: payloads are decoded without refusing unknown
	// fields, and only host-code invites carry it.
	Regions        []InviteRegion  `json:"regions,omitempty"`
	Settings       json.RawMessage `json:"settings"`
	SettingsDigest string          `json:"settings_digest"`
	HostAppMin     string          `json:"host_app_min,omitempty"`
}

// Validate checks the invite at time now: its fields, that it is not
// expired (nor issued more than a day ahead), its lifetime (at most 60
// days), the settings and their digest.
func (i Invite) Validate(now time.Time) error {
	if err := checkV("invite", i.V); err != nil {
		return err
	}
	if !inviteIDRe.MatchString(i.InviteID) {
		return fmt.Errorf("invite: invite_id %q is not inv_<id> or hc_<id>", i.InviteID)
	}
	if !listIDRe.MatchString(i.ListID) {
		return fmt.Errorf("invite: list_id %q is not lst_<id>", i.ListID)
	}
	if err := lifetime("invite", i.IssuedAt, i.ExpiresAt, MaxInviteLifetime); err != nil {
		return err
	}
	if now.After(i.ExpiresAt) {
		return fmt.Errorf("invite: expired on %s", i.ExpiresAt.UTC().Format(time.RFC3339))
	}
	if i.IssuedAt.After(now.Add(day)) {
		return errors.New("invite: issued in the future (check this computer's clock)")
	}
	if err := validText("invite: creator_name", i.CreatorName, 1, maxCreatorName); err != nil {
		return err
	}
	if err := validAnchorKeys("invite", i.CreatorKeys, i.RecoveryKeys); err != nil {
		return err
	}
	if err := validURLs("invite: list_urls", i.ListURLs, 1, MaxListURLs); err != nil {
		return err
	}
	// A host code's invite suggests no region: {"id":"","label":"","locked":false}.
	noRegion := i.Region == InviteRegion{}
	if !(noRegion && IsHostCodeID(i.InviteID)) {
		if !ValidRegionID(i.Region.ID) {
			return fmt.Errorf("invite: region.id %q is not [a-z0-9-]{1,16}", i.Region.ID)
		}
		if err := validText("invite: region.label", i.Region.Label, 1, 32); err != nil {
			return err
		}
	}
	if err := ValidateInviteRegions(i.Regions); err != nil {
		return err
	}
	if _, err := ParseSettings(i.Settings); err != nil {
		return fmt.Errorf("invite: %w", err)
	}
	if i.SettingsDigest != SettingsDigest(i.Settings) {
		return errors.New("invite: settings_digest does not match the settings")
	}
	if i.HostAppMin != "" && !versionRe.MatchString(i.HostAppMin) {
		return fmt.Errorf("invite: host_app_min %q is not x.y.z", i.HostAppMin)
	}
	return nil
}

// GameSettings parses the invite's settings.
func (i Invite) GameSettings() (GameSettings, error) { return ParseSettings(i.Settings) }

// validAnchorKeys checks root keys (1-4) and recovery keys (0-2), with no
// key in both lists.
func validAnchorKeys(what string, roots, recovery []string) error {
	if err := validKeys(what+": root keys", roots, 1, MaxRootKeys); err != nil {
		return err
	}
	if err := validKeys(what+": recovery_keys", recovery, 0, MaxRecoveryKeys); err != nil {
		return err
	}
	for _, r := range recovery {
		for _, k := range roots {
			if r == k {
				return fmt.Errorf("%s: a key is both a root and a recovery key", what)
			}
		}
	}
	return nil
}

// ReplyServer is the server a reply offers (§3.4).
type ReplyServer struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Region      string `json:"region"`
	RegionLabel string `json:"region_label"`
	Host        string `json:"host"`
	Port        int    `json:"port"`
	SSL         bool   `json:"ssl"`
	ServerKey   string `json:"server_key"`
}

// Reply is the payload of a KindReply envelope, self-signed by HostKey
// (§3.4). It holds no secrets.
type Reply struct {
	V              int         `json:"v"`
	InviteID       string      `json:"invite_id"`
	ListID         string      `json:"list_id"`
	SettingsDigest string      `json:"settings_digest"`
	CreatedAt      time.Time   `json:"created_at"`
	HostKey        string      `json:"host_key"`
	Operator       string      `json:"operator"`
	AppVersion     string      `json:"app_version"`
	Server         ReplyServer `json:"server"`
	Relay          bool        `json:"relay"`
	PublishConsent bool        `json:"publish_consent"`
}

// ReservedWords may not appear (case-insensitively) in a reply's operator
// or server name unless the creator allows the name (§3.4).
var ReservedWords = []string{"official", "admin", "moderator", "ikemen"}

// Validate checks every §3.4 limit, the fixed reserved words included
// (see CheckNames for the creator's name and for the override).
func (r Reply) Validate() error {
	if err := r.validateFields(); err != nil {
		return err
	}
	return r.CheckNames("")
}

// validateFields is Validate without the reserved-word check.
func (r Reply) validateFields() error {
	if err := checkV("reply", r.V); err != nil {
		return err
	}
	if !inviteIDRe.MatchString(r.InviteID) {
		return fmt.Errorf("reply: invite_id %q is not inv_<id> or hc_<id>", r.InviteID)
	}
	if !listIDRe.MatchString(r.ListID) {
		return fmt.Errorf("reply: list_id %q is not lst_<id>", r.ListID)
	}
	if !digestRe.MatchString(r.SettingsDigest) {
		return errors.New("reply: settings_digest is not sha256:<64 hex>")
	}
	if r.CreatedAt.IsZero() {
		return errors.New("reply: created_at is required")
	}
	if _, err := ParsePublicKey(r.HostKey); err != nil {
		return fmt.Errorf("reply: host_key: %w", err)
	}
	if err := validText("reply: operator", r.Operator, 1, 32); err != nil {
		return err
	}
	if r.AppVersion != "" && !appVersionRe.MatchString(r.AppVersion) {
		return errors.New("reply: app_version is not a version string")
	}
	s := r.Server
	if !ValidServerID(s.ID) {
		return fmt.Errorf("reply: server.id %q is not [a-z0-9][a-z0-9-]{0,31}", s.ID)
	}
	if err := validText("reply: server.name", s.Name, 1, 64); err != nil {
		return err
	}
	if !ValidRegionID(s.Region) {
		return fmt.Errorf("reply: server.region %q is not [a-z0-9-]{1,16}", s.Region)
	}
	if err := validText("reply: server.region_label", s.RegionLabel, 1, 32); err != nil {
		return err
	}
	if !ValidHost(s.Host) {
		return fmt.Errorf("reply: server.host %q is not a DNS name", s.Host)
	}
	if !validPort(s.Port) {
		return fmt.Errorf("reply: server.port %d is not 443 or 1024-65535", s.Port)
	}
	if !s.SSL {
		return errors.New("reply: server.ssl must be true")
	}
	if !replyKeyRe.MatchString(s.ServerKey) {
		return errors.New("reply: server.server_key is not 16-64 letters and digits")
	}
	if !r.PublishConsent {
		return errors.New("reply: publish_consent must be true")
	}
	return nil
}

// CheckNames returns an error wrapping ErrReservedName when the operator
// or server name contains (case-insensitively) a ReservedWords entry or,
// when not empty, creatorName. The creator's app may override it.
func (r Reply) CheckNames(creatorName string) error {
	words := ReservedWords
	if c := strings.TrimSpace(creatorName); c != "" {
		words = append(append([]string(nil), ReservedWords...), c)
	}
	for _, f := range []struct{ field, value string }{{"operator", r.Operator}, {"server.name", r.Server.Name}} {
		low := strings.ToLower(f.value)
		for _, w := range words {
			if strings.Contains(low, strings.ToLower(w)) {
				return fmt.Errorf("%w: reply: %s contains %q", ErrReservedName, f.field, w)
			}
		}
	}
	return nil
}

// ListKeys are a list's key changes (§3.1 step 4). Nil lists marshal as
// [].
type ListKeys struct {
	Next    []string `json:"next"`
	Revoked []string `json:"revoked"`
}

// MarshalJSON writes nil lists as [].
func (k ListKeys) MarshalJSON() ([]byte, error) {
	type plain ListKeys
	p := plain(k)
	if p.Next == nil {
		p.Next = []string{}
	}
	if p.Revoked == nil {
		p.Revoked = []string{}
	}
	return json.Marshal(p)
}

// ServerEntry is one server of a signed list (§3.5). Its game, build and
// STUN servers are the list settings'.
type ServerEntry struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Region      string    `json:"region"`
	RegionLabel string    `json:"region_label"`
	Host        string    `json:"host"`
	Port        int       `json:"port"`
	SSL         bool      `json:"ssl"`
	ServerKey   string    `json:"server_key"`
	Operator    string    `json:"operator"`
	HostKey     string    `json:"host_key"`
	AddedAt     time.Time `json:"added_at"`
	Status      string    `json:"status"`
}

// ServerList is the payload of a KindServerList envelope (§3.5).
type ServerList struct {
	V              int             `json:"v"`
	ListID         string          `json:"list_id"`
	Seq            int64           `json:"seq"`
	IssuedAt       time.Time       `json:"issued_at"`
	ExpiresAt      time.Time       `json:"expires_at"`
	Game           string          `json:"game"`
	Title          string          `json:"title"`
	Settings       json.RawMessage `json:"settings"`
	SettingsDigest string          `json:"settings_digest"`
	DefaultServer  string          `json:"default_server"`
	Mirrors        []string        `json:"mirrors"`
	Keys           ListKeys        `json:"keys"`
	Servers        []ServerEntry   `json:"servers"`
}

// GameSettings parses the list's settings.
func (l ServerList) GameSettings() (GameSettings, error) { return ParseSettings(l.Settings) }

// Validate checks the list on its own (the trust rules are VerifyList's):
// fields, lifetime (at most MaxListLifetime), settings and digest, game
// equal to the settings' game, mirrors, key change lists and entries
// (§3.4 text limits, unique ids and host:port pairs, default_server one of
// them).
func (l ServerList) Validate() error {
	if err := checkV("list", l.V); err != nil {
		return err
	}
	if !listIDRe.MatchString(l.ListID) {
		return fmt.Errorf("list: list_id %q is not lst_<id>", l.ListID)
	}
	if l.Seq < 1 {
		return errors.New("list: seq must be at least 1")
	}
	if err := lifetime("list", l.IssuedAt, l.ExpiresAt, MaxListLifetime); err != nil {
		return err
	}
	gs, err := ParseSettings(l.Settings)
	if err != nil {
		return fmt.Errorf("list: %w", err)
	}
	if l.SettingsDigest != SettingsDigest(l.Settings) {
		return errors.New("list: settings_digest does not match the settings")
	}
	if l.Game != gs.Game {
		return fmt.Errorf("list: game %q differs from the settings' %q", l.Game, gs.Game)
	}
	if err := validText("list: title", l.Title, 1, maxTitle); err != nil {
		return err
	}
	if err := validURLs("list: mirrors", l.Mirrors, 0, MaxMirrors); err != nil {
		return err
	}
	if err := validKeys("list: keys.next", l.Keys.Next, 0, MaxLearnedRoots); err != nil {
		return err
	}
	if err := validKeys("list: keys.revoked", l.Keys.Revoked, 0, MaxRevokedPerList); err != nil {
		return err
	}
	for _, n := range l.Keys.Next {
		for _, r := range l.Keys.Revoked {
			if n == r {
				return errors.New("list: a key is both in keys.next and keys.revoked")
			}
		}
	}
	if len(l.Servers) < 1 || len(l.Servers) > MaxListEntries {
		return fmt.Errorf("list: %d servers (1 to %d)", len(l.Servers), MaxListEntries)
	}
	ids := map[string]bool{}
	addrs := map[string]bool{}
	for i, s := range l.Servers {
		if err := s.validate(); err != nil {
			return fmt.Errorf("list: servers[%d]: %w", i, err)
		}
		if ids[s.ID] {
			return fmt.Errorf("list: server id %q listed twice", s.ID)
		}
		ids[s.ID] = true
		addr := fmt.Sprintf("%s:%d", strings.ToLower(s.Host), s.Port)
		if addrs[addr] {
			return fmt.Errorf("list: %s listed twice", addr)
		}
		addrs[addr] = true
	}
	if !ids[l.DefaultServer] {
		return fmt.Errorf("list: default_server %q is not one of the servers", l.DefaultServer)
	}
	return nil
}

func (s ServerEntry) validate() error {
	if !ValidServerID(s.ID) {
		return fmt.Errorf("id %q is not [a-z0-9][a-z0-9-]{0,31}", s.ID)
	}
	if err := validText("name", s.Name, 1, 64); err != nil {
		return err
	}
	if !ValidRegionID(s.Region) {
		return fmt.Errorf("region %q is not [a-z0-9-]{1,16}", s.Region)
	}
	if err := validText("region_label", s.RegionLabel, 1, 32); err != nil {
		return err
	}
	if !ValidHost(s.Host) {
		return fmt.Errorf("host %q is not a DNS name", s.Host)
	}
	if !validPort(s.Port) {
		return fmt.Errorf("port %d is not 443 or 1024-65535", s.Port)
	}
	if !s.SSL {
		return errors.New("ssl must be true")
	}
	if !entryKeyRe.MatchString(s.ServerKey) {
		return errors.New("server_key has characters other than [A-Za-z0-9._~+/=-] or is too long")
	}
	if err := validText("operator", s.Operator, 1, 32); err != nil {
		return err
	}
	if _, err := ParsePublicKey(s.HostKey); err != nil {
		return fmt.Errorf("host_key: %w", err)
	}
	if s.AddedAt.IsZero() {
		return errors.New("added_at is required")
	}
	if s.Status != StatusActive && s.Status != StatusPaused {
		return fmt.Errorf("status %q is not active or paused", s.Status)
	}
	return nil
}

// ServerInfo is the payload of a KindServerInfo envelope, self-signed by
// the host key and served at /.well-known/ikemen/info.json (§3.7).
// Everything in it is self-reported.
type ServerInfo struct {
	V              int       `json:"v"`
	ServerID       string    `json:"server_id"`
	Host           string    `json:"host"`
	Game           string    `json:"game"`
	Build          string    `json:"build"`
	Region         string    `json:"region"`
	SettingsDigest string    `json:"settings_digest"`
	ModulesDigest  string    `json:"modules_digest"`
	NakamaVersion  string    `json:"nakama_version"`
	AppVersion     string    `json:"app_version"`
	ListID         string    `json:"list_id"`
	ListSeq        int64     `json:"list_seq"`
	CreatorSeenAt  time.Time `json:"creator_seen_at,omitzero"`
	Relay          bool      `json:"relay"`
	SignedAt       time.Time `json:"signed_at"`
}

// Validate checks the info's fields (freshness is the caller's check).
func (x ServerInfo) Validate() error {
	if err := checkV("info", x.V); err != nil {
		return err
	}
	switch {
	case !ValidServerID(x.ServerID):
		return fmt.Errorf("info: server_id %q is not valid", x.ServerID)
	case !ValidHost(x.Host):
		return fmt.Errorf("info: host %q is not a DNS name", x.Host)
	case !ValidGameID(x.Game):
		return fmt.Errorf("info: game %q is not valid", x.Game)
	case !ValidBuild(x.Build):
		return fmt.Errorf("info: build %q is not valid", x.Build)
	case !ValidRegionID(x.Region):
		return fmt.Errorf("info: region %q is not valid", x.Region)
	case !digestRe.MatchString(x.SettingsDigest):
		return errors.New("info: settings_digest is not sha256:<64 hex>")
	case !digestRe.MatchString(x.ModulesDigest):
		return errors.New("info: modules_digest is not sha256:<64 hex>")
	case !versionRe.MatchString(x.NakamaVersion):
		return fmt.Errorf("info: nakama_version %q is not x.y.z", x.NakamaVersion)
	case x.AppVersion != "" && !appVersionRe.MatchString(x.AppVersion):
		return errors.New("info: app_version is not a version string")
	case !listIDRe.MatchString(x.ListID):
		return fmt.Errorf("info: list_id %q is not lst_<id>", x.ListID)
	case x.ListSeq < 0:
		return errors.New("info: list_seq is negative")
	case x.SignedAt.IsZero():
		return errors.New("info: signed_at is required")
	}
	return nil
}

// ReleaseSums is the payload of a KindReleaseSums envelope: the fork CI's
// signature over a release's SHA256SUMS.txt (§3.8).
type ReleaseSums struct {
	V             int    `json:"v"`
	Repo          string `json:"repo"`
	Tag           string `json:"tag"`
	Commit        string `json:"commit"`
	SumsSHA256    string `json:"sums_sha256"`              // hex sha256 of SHA256SUMS.txt
	ModulesDigest string `json:"modules_digest,omitempty"` // ModulesDigest of the release's modules
}

// Validate checks the release sums' fields.
func (r ReleaseSums) Validate() error {
	if err := checkV("release sums", r.V); err != nil {
		return err
	}
	switch {
	case !repoRe.MatchString(r.Repo):
		return fmt.Errorf("release sums: repo %q is not owner/name", r.Repo)
	case !ValidBuild(r.Tag):
		return fmt.Errorf("release sums: tag %q is not valid", r.Tag)
	case !commitRe.MatchString(r.Commit):
		return errors.New("release sums: commit is not a hex commit id")
	case !hexSHA256Re.MatchString(r.SumsSHA256):
		return errors.New("release sums: sums_sha256 is not 64 hex characters")
	case r.ModulesDigest != "" && !digestRe.MatchString(r.ModulesDigest):
		return errors.New("release sums: modules_digest is not sha256:<64 hex>")
	}
	return nil
}

// Directory is the servers.json "directory" object (§3.6): where the game
// finds its signed list and the keys it trusts.
type Directory struct {
	V            int       `json:"v"`
	ListID       string    `json:"list_id"`
	URLs         []string  `json:"urls"`
	Keys         []string  `json:"keys"`
	RecoveryKeys []string  `json:"recovery_keys,omitempty"`
	MinSeq       int64     `json:"min_seq"`
	Snapshot     *Envelope `json:"snapshot,omitempty"` // the signed list at zip time
}

// Validate checks the directory's fields and the snapshot's shape (the
// snapshot is verified like a download, with VerifyList).
func (d Directory) Validate() error {
	if err := checkV("directory", d.V); err != nil {
		return err
	}
	if !listIDRe.MatchString(d.ListID) {
		return fmt.Errorf("directory: list_id %q is not lst_<id>", d.ListID)
	}
	if err := validURLs("directory: urls", d.URLs, 1, MaxListURLs); err != nil {
		return err
	}
	if err := validAnchorKeys("directory", d.Keys, d.RecoveryKeys); err != nil {
		return err
	}
	if d.MinSeq < 0 {
		return errors.New("directory: min_seq is negative")
	}
	if d.Snapshot != nil {
		if _, _, err := d.Snapshot.open(KindServerList); err != nil {
			return fmt.Errorf("directory: snapshot: %w", err)
		}
	}
	return nil
}

// Anchors are the trust anchors the directory names.
func (d Directory) Anchors() (TrustAnchors, error) {
	if err := d.Validate(); err != nil {
		return TrustAnchors{}, err
	}
	roots, _ := ParsePublicKeys(d.Keys)
	recovery, _ := ParsePublicKeys(d.RecoveryKeys)
	return TrustAnchors{Roots: roots, Recovery: recovery, ListID: d.ListID, MinSeq: d.MinSeq}, nil
}

// ClientProfile is one server profile of the game's data/online/servers.json
// (the engine's NakamaServerProfile), so the host app can write the file
// without importing the engine.
type ClientProfile struct {
	ID            string   `json:"id"`
	Name          string   `json:"name"`
	Host          string   `json:"host"`
	Port          int      `json:"port"`
	ServerKey     string   `json:"server_key"`
	SSL           bool     `json:"ssl"`
	Status        bool     `json:"status"`
	DeviceID      string   `json:"device_id,omitempty"`
	Username      string   `json:"username,omitempty"`
	Game          string   `json:"game"`
	Build         string   `json:"build"`
	Region        string   `json:"region,omitempty"`
	STUNServers   []string `json:"stun_servers,omitempty"`
	DeviceIDScope string   `json:"device_id_scope,omitempty"` // "install" (default) or "server"
}

// Device id scopes of a ClientProfile.
const (
	DeviceIDScopeInstall = "install"
	DeviceIDScopeServer  = "server"
)

// ClientProfilesFile is the whole data/online/servers.json (§3.6).
type ClientProfilesFile struct {
	Version   int             `json:"version"`
	Default   string          `json:"default"`
	Servers   []ClientProfile `json:"servers"`
	Directory *Directory      `json:"directory,omitempty"`
}
