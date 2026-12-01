package creator

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/publicinfo"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/store"
	"github.com/ikemen-engine/Ikemen-GO/nakama/hostproto"
)

// Invite validity (§1.2).
const (
	DefaultInviteTTL = 14 * 24 * time.Hour
	MaxInviteTTL     = hostproto.MaxInviteLifetime
	maxNote          = 200
)

// ErrNoInvite is returned for an invite id that is not in creator/invites.json.
var ErrNoInvite = errors.New("creator: no such invite")

// NewInvite makes an invite for a regional host (§1.2, §3.3) carrying the settings of the
// creator's server serverID, signed with the publishing key (its delegation rides along), and
// records it as open in creator/invites.json with the private note. ttl 0 means 14 days; at
// most 60 days, and never past the delegation's expiry. It returns the IKH1-INV- code. The
// fingerprint is deliberately not part of anything returned for pasting.
func NewInvite(st *store.Store, serverID string, region hostproto.InviteRegion, note string, ttl time.Duration) (code string, inv hostproto.Invite, err error) {
	if ttl == 0 {
		ttl = DefaultInviteTTL
	}
	if ttl < time.Hour || ttl > MaxInviteTTL {
		return "", inv, fmt.Errorf("creator: an invite is valid for 1 hour to %d days", int(MaxInviteTTL/(24*time.Hour)))
	}
	if len(note) > maxNote {
		return "", inv, fmt.Errorf("creator: the note is longer than %d characters", maxNote)
	}
	cfg, err := st.LoadServer(serverID)
	if err != nil {
		return "", inv, err
	}
	if !isCreatorRole(cfg.Role) {
		return "", inv, fmt.Errorf("creator: %s is not a creator server", serverID)
	}
	raw, gs, err := st.Settings(serverID)
	if err != nil {
		return "", inv, err
	}
	ls, err := LoadListState(st)
	if err != nil {
		return "", inv, err
	}
	if len(ls.ListURLs) == 0 {
		return "", inv, errors.New("creator: the list has no URL yet (SetDefaultServer)")
	}
	ck, err := st.LoadCreatorKeys()
	if err != nil {
		return "", inv, err
	}
	if len(ck.Roots) == 0 {
		return "", inv, errors.New("creator: no root key yet; set up the keys first")
	}
	now := time.Now().UTC().Truncate(time.Second)
	priv, deleg, d, err := currentDelegation(st, ls.ListID, now)
	if err != nil {
		return "", inv, err
	}
	if !d.Allows(hostproto.ScopeInvite) {
		return "", inv, errors.New("creator: the delegation does not allow signing invites")
	}
	expires := now.Add(ttl)
	if expires.After(d.ExpiresAt) {
		expires = d.ExpiresAt
	}
	inv = hostproto.Invite{
		V:              1,
		InviteID:       randomID("inv_"),
		ListID:         ls.ListID,
		IssuedAt:       now,
		ExpiresAt:      expires,
		CreatorName:    gs.CreatorName,
		CreatorKeys:    slices.Clone(ck.Roots),
		RecoveryKeys:   slices.Clone(ck.Recovery),
		ListURLs:       slices.Clone(ls.ListURLs),
		Region:         region,
		Settings:       json.RawMessage(raw),
		SettingsDigest: hostproto.SettingsDigest(raw),
	}
	if inv.RecoveryKeys == nil {
		inv.RecoveryKeys = []string{}
	}
	if err := inv.Validate(now); err != nil {
		return "", inv, fmt.Errorf("creator: %w", err)
	}
	payload, err := json.Marshal(inv)
	if err != nil {
		return "", inv, err
	}
	secrets, err := publicinfo.KnownSecrets(st)
	if err != nil {
		return "", inv, err
	}
	if err := hostproto.RejectSecrets(payload, secrets); err != nil {
		return "", inv, fmt.Errorf("creator: invite: %w", err)
	}
	env, err := hostproto.Sign(hostproto.KindInvite, payload, priv)
	if err != nil {
		return "", inv, err
	}
	env.Delegation = deleg
	// Self-check: the volunteer's app, typing the right fingerprint, must accept it.
	first, err := hostproto.ParsePublicKey(ck.Roots[0])
	if err != nil {
		return "", inv, err
	}
	if _, _, err := hostproto.OpenInvite(env, hostproto.Fingerprint(first), now); err != nil {
		return "", inv, fmt.Errorf("creator: the invite would be refused: %w", err)
	}
	code, err = hostproto.EncodeCode(env)
	if err != nil {
		return "", inv, err
	}
	mu.Lock()
	defer mu.Unlock()
	recs, err := loadInvites(st)
	if err != nil {
		return "", inv, err
	}
	recs = append(recs, InviteRecord{
		InviteID: inv.InviteID, ServerID: serverID, Note: note, Region: region,
		SettingsDigest: inv.SettingsDigest, IssuedAt: inv.IssuedAt, ExpiresAt: inv.ExpiresAt,
		Status: InviteOpen,
	})
	if err := saveInvites(st, recs); err != nil {
		return "", inv, err
	}
	return code, inv, nil
}

// Fingerprint is the creator's fingerprint, Fingerprint(first root key), which the creator
// tells volunteers another way.
func Fingerprint(st *store.Store) (string, error) {
	ck, err := st.LoadCreatorKeys()
	if err != nil {
		return "", err
	}
	if ck.Fingerprint == "" {
		return "", errors.New("creator: no root key yet")
	}
	return ck.Fingerprint, nil
}

// ListInvites returns the invites, newest first; open invites past their expiry show as
// expired.
func ListInvites(st *store.Store) ([]InviteRecord, error) {
	mu.Lock()
	recs, err := loadInvites(st)
	mu.Unlock()
	if err != nil {
		return nil, err
	}
	now := time.Now()
	for i := range recs {
		if recs[i].Status == InviteOpen && now.After(recs[i].ExpiresAt) {
			recs[i].Status = InviteExpired
		}
	}
	slices.Reverse(recs)
	return recs, nil
}

// RevokeInvite marks an open invite revoked; a reply to it is refused.
func RevokeInvite(st *store.Store, inviteID string) error {
	mu.Lock()
	defer mu.Unlock()
	recs, err := loadInvites(st)
	if err != nil {
		return err
	}
	for i := range recs {
		if recs[i].InviteID == inviteID {
			if recs[i].Status == InviteUsed {
				return errors.New("creator: the invite was already used; remove the host instead")
			}
			recs[i].Status = InviteRevoked
			return saveInvites(st, recs)
		}
	}
	return ErrNoInvite
}
