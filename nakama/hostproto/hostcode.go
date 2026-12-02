package hostproto

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// Host codes (HOST-XXXX-XXXX-XXXX) let a regional host ask a creator to be
// listed with only the game folder and a short code: the host's app reads
// the trust anchors from the game's servers.json directory and fetches a
// signed invite from the creator's join service with the code. The code is
// a request ticket, not a trust anchor: approval stays manual.

// HostCodePrefix starts every canonical host code.
const HostCodePrefix = "HOST-"

// HostCodeIDPrefix starts the invite_id of an invite minted for a host code
// (and of the replies to it).
const HostCodeIDPrefix = "hc_"

// hostCodeChars is the number of Crockford base32 characters of a host code
// (12 x 5 = 60 random bits).
const hostCodeChars = 12

// maxHostCodeInput bounds what NormalizeHostCode looks at.
const maxHostCodeInput = 64

// crockford is Crockford's base32 alphabet (no I, L, O, U).
const crockford = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

// MaxInviteRegions is the most entries an invite's regions may hold.
const MaxInviteRegions = 32

// ErrBadHostCode is returned by NormalizeHostCode for text that is not a
// host code.
var ErrBadHostCode = errors.New("this is not a host code (it looks like HOST-XXXX-XXXX-XXXX)")

// NewHostCode returns a fresh random host code in canonical form,
// HOST-XXXX-XXXX-XXXX.
func NewHostCode() string {
	var b [hostCodeChars]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err) // crypto/rand does not fail on supported platforms
	}
	var s [hostCodeChars]byte
	for i, v := range b {
		s[i] = crockford[v&31] // 256 is a multiple of 32: no bias
	}
	return formatHostCode(string(s[:]))
}

func formatHostCode(chars string) string {
	return HostCodePrefix + chars[0:4] + "-" + chars[4:8] + "-" + chars[8:12]
}

// NormalizeHostCode reads a host code as people type it and returns its
// canonical form HOST-XXXX-XXXX-XXXX. Case does not matter, spaces and
// dashes are optional, the HOST prefix is optional, O reads as 0 and I and
// L as 1 (Crockford base32); any other character, U included, is an error.
func NormalizeHostCode(s string) (string, error) {
	if len(s) > maxHostCodeInput {
		return "", ErrBadHostCode
	}
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == '-' || r == ' ' || r == '\t' || r == '\n' || r == '\r':
			continue
		case r >= 'a' && r <= 'z':
			r -= 'a' - 'A'
		case r > 0x7e:
			return "", ErrBadHostCode
		}
		b.WriteRune(r)
	}
	t := b.String()
	switch {
	case len(t) == hostCodeChars+4 && strings.HasPrefix(t, "HOST"):
		t = t[4:]
	case strings.HasPrefix(t, "HOST"):
		// A code cut short after its prefix ("HOST-AB12-CD34") would
		// otherwise read as another code (H0ST…): canonical codes never hold
		// the letter O, so this is never a whole code.
		return "", ErrBadHostCode
	}
	if len(t) != hostCodeChars {
		return "", ErrBadHostCode
	}
	out := make([]byte, hostCodeChars)
	for i := 0; i < len(t); i++ {
		c := t[i]
		switch c {
		case 'O':
			c = '0'
		case 'I', 'L':
			c = '1'
		}
		if strings.IndexByte(crockford, c) < 0 {
			return "", ErrBadHostCode
		}
		out[i] = c
	}
	return formatHostCode(string(out)), nil
}

// IsHostCodeID tells whether an invite_id belongs to a host code (hc_…).
func IsHostCodeID(id string) bool {
	return strings.HasPrefix(id, HostCodeIDPrefix) && inviteIDRe.MatchString(id)
}

// ValidateInviteRegions checks an invite's regions list: at most
// MaxInviteRegions entries, each with a region id ([a-z0-9-]{1,16}) and a
// label (1-32 plain characters), no id twice. Locked is ignored.
func ValidateInviteRegions(regions []InviteRegion) error {
	if len(regions) > MaxInviteRegions {
		return fmt.Errorf("invite: %d regions (at most %d)", len(regions), MaxInviteRegions)
	}
	seen := map[string]bool{}
	for i, r := range regions {
		if !ValidRegionID(r.ID) {
			return fmt.Errorf("invite: regions[%d].id %q is not [a-z0-9-]{1,16}", i, r.ID)
		}
		if err := validText(fmt.Sprintf("invite: regions[%d].label", i), r.Label, 1, 32); err != nil {
			return err
		}
		if seen[r.ID] {
			return fmt.Errorf("invite: region %q listed twice", r.ID)
		}
		seen[r.ID] = true
	}
	return nil
}

// AllowsRegion tells whether a server in region id may answer the invite:
// any region when Regions is empty (and the region is not locked), else one
// of Regions; a locked Region allows only its own id.
func (i Invite) AllowsRegion(id string) bool {
	if i.Region.Locked && i.Region.ID != id {
		return false
	}
	if len(i.Regions) == 0 {
		return true
	}
	return slices.ContainsFunc(i.Regions, func(r InviteRegion) bool { return r.ID == id })
}

// ErrUntrustedInvite is returned (wrapped) by OpenInviteTrusted when the
// invite is not signed by, or does not name, keys the game already trusts.
var ErrUntrustedInvite = errors.New("this invite was not made by the game's creator")

// OpenInviteTrusted opens an invite fetched with a host code. Unlike
// OpenInvite there is no typed fingerprint: trust comes from the game's own
// servers.json directory (a) and the state learned from the lists accepted
// since (st). The envelope's signature is judged against those keys, never
// against the keys the invite itself names: a.Roots or a learned root that
// is not revoked, a.Recovery, or a publishing key whose delegation (scope
// "invite") one of those signed. The invite must be for a.ListID, its
// creator_keys must all be trusted roots ((a.Roots ∪ learned) \ revoked)
// and its recovery_keys must all be a.Recovery, so a regional server that
// stores them as its anchors trusts nothing new. It then validates the
// invite at now.
func OpenInviteTrusted(e Envelope, a TrustAnchors, st TrustState, now time.Time) (Invite, error) {
	learned, revoked, err := st.parse()
	if err != nil {
		return Invite{}, fmt.Errorf("invite: trust state: %w", err)
	}
	payload, sigs, err := e.open(KindInvite)
	if err != nil {
		return Invite{}, err
	}
	var inv Invite
	if err := json.Unmarshal(payload, &inv); err != nil {
		return Invite{}, fmt.Errorf("invite: %v", err)
	}
	if err := checkV("invite", inv.V); err != nil {
		return Invite{}, err
	}
	if inv.ListID != a.ListID {
		return Invite{}, fmt.Errorf("%w: it is for list %q, not this game's %q", ErrUntrustedInvite, inv.ListID, a.ListID)
	}
	set := signerSet{roots: a.Roots, learned: learned, recovery: a.Recovery, revoked: revoked}
	if _, _, _, err := decide(e, KindInvite, payload, sigs, set, a.ListID, ScopeInvite, now); err != nil {
		return Invite{}, fmt.Errorf("%w: %w", ErrUntrustedInvite, err)
	}
	if err := validAnchorKeys("invite", inv.CreatorKeys, inv.RecoveryKeys); err != nil {
		return Invite{}, err
	}
	trusted := set.trusted()
	for _, s := range inv.CreatorKeys {
		k, _ := ParsePublicKey(s) // validAnchorKeys parsed it
		if !keyIn(k, trusted) {
			return Invite{}, fmt.Errorf("%w: it names a root key the game does not trust", ErrUntrustedInvite)
		}
	}
	for _, s := range inv.RecoveryKeys {
		k, _ := ParsePublicKey(s)
		if !keyIn(k, a.Recovery) {
			return Invite{}, fmt.Errorf("%w: it names a recovery key the game does not know", ErrUntrustedInvite)
		}
	}
	if err := inv.Validate(now); err != nil {
		return Invite{}, err
	}
	return inv, nil
}
