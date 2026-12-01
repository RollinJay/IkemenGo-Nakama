package hostproto

import (
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// OpenDelegation verifies a delegation envelope signed directly by one of
// signers, and checks its fields, that it names listID and that now is
// within issued_at - 1 day and expires_at + 1 day. The caller checks the
// scope (Delegation.Allows).
func OpenDelegation(e Envelope, signers []ed25519.PublicKey, listID string, now time.Time) (Delegation, error) {
	payload, _, err := e.Verify(KindDelegation, signers)
	if err != nil {
		return Delegation{}, fmt.Errorf("delegation: %w", err)
	}
	var d Delegation
	if err := json.Unmarshal(payload, &d); err != nil {
		return Delegation{}, fmt.Errorf("delegation: %v", err)
	}
	if err := d.Validate(); err != nil {
		return Delegation{}, err
	}
	if d.ListID != listID {
		return Delegation{}, fmt.Errorf("delegation: for list %q, not %q", d.ListID, listID)
	}
	if !d.validAt(now) {
		if now.Before(d.IssuedAt) {
			return Delegation{}, errors.New("delegation: not valid yet (check this computer's clock)")
		}
		return Delegation{}, fmt.Errorf("delegation: expired on %s", d.ExpiresAt.UTC().Format(time.RFC3339))
	}
	return d, nil
}

// typedLen is how many fingerprint characters typed holds, without
// dashes and spaces.
func typedLen(typed string) int {
	n := 0
	for _, r := range typed {
		if r != '-' && r != ' ' && r != '\t' {
			n++
		}
	}
	return n
}

// OpenInvite opens an invite envelope (§3.3). Before any other check it
// requires typedPrefix, the fingerprint characters the volunteer got from
// the creator another way, to be at least FingerprintTypedMin characters
// of Fingerprint(creator_keys[0]) (dashes, spaces and case ignored);
// otherwise the error wraps ErrFingerprint. It then applies the §3.1
// signer rules with the invite's own keys as anchors (a root or recovery
// key directly, or a publishing key whose delegation with scope "invite"
// one of them signed) and validates the invite at now.
func OpenInvite(e Envelope, typedPrefix string, now time.Time) (Invite, TrustAnchors, error) {
	if typedLen(typedPrefix) < FingerprintTypedMin {
		return Invite{}, TrustAnchors{}, fmt.Errorf("%w (type at least %d characters of the fingerprint)", ErrFingerprint, FingerprintTypedMin)
	}
	payload, sigs, err := e.open(KindInvite)
	if err != nil {
		return Invite{}, TrustAnchors{}, err
	}
	var head struct {
		CreatorKeys []string `json:"creator_keys"`
	}
	if err := json.Unmarshal(payload, &head); err != nil || len(head.CreatorKeys) == 0 {
		return Invite{}, TrustAnchors{}, errors.New("invite: no creator key")
	}
	first, err := ParsePublicKey(head.CreatorKeys[0])
	if err != nil {
		return Invite{}, TrustAnchors{}, fmt.Errorf("invite: creator key: %w", err)
	}
	if !FingerprintPrefixMatches(first, typedPrefix) {
		return Invite{}, TrustAnchors{}, ErrFingerprint
	}

	var inv Invite
	if err := json.Unmarshal(payload, &inv); err != nil {
		return Invite{}, TrustAnchors{}, fmt.Errorf("invite: %v", err)
	}
	if err := checkV("invite", inv.V); err != nil {
		return Invite{}, TrustAnchors{}, err
	}
	if err := validAnchorKeys("invite", inv.CreatorKeys, inv.RecoveryKeys); err != nil {
		return Invite{}, TrustAnchors{}, err
	}
	roots, _ := ParsePublicKeys(inv.CreatorKeys)
	recovery, _ := ParsePublicKeys(inv.RecoveryKeys)
	set := signerSet{roots: roots, recovery: recovery, revoked: map[string]bool{}}
	if _, _, _, err := decide(e, KindInvite, payload, sigs, set, inv.ListID, ScopeInvite, now); err != nil {
		return Invite{}, TrustAnchors{}, fmt.Errorf("invite: %w", err)
	}
	if err := inv.Validate(now); err != nil {
		return Invite{}, TrustAnchors{}, err
	}
	return inv, TrustAnchors{Roots: roots, Recovery: recovery, ListID: inv.ListID}, nil
}

// OpenReply opens a reply envelope (§3.4): self-signed, by the key its
// host_key names, and valid under Reply.Validate. When the only problem is
// a reserved word in the operator or server name, it returns the reply
// together with an error wrapping ErrReservedName, so the creator's app
// can show it and let the creator allow the name.
func OpenReply(e Envelope) (Reply, error) {
	payload, signer, err := e.VerifySelf(KindReply)
	if err != nil {
		return Reply{}, err
	}
	var r Reply
	if err := json.Unmarshal(payload, &r); err != nil {
		return Reply{}, fmt.Errorf("reply: %v", err)
	}
	if err := r.validateFields(); err != nil {
		return Reply{}, err
	}
	if r.HostKey != FormatPublicKey(signer) {
		return Reply{}, fmt.Errorf("reply: %w (host_key)", ErrNotSelfSigned)
	}
	if err := r.CheckNames(""); err != nil {
		return r, err
	}
	return r, nil
}

// OpenServerInfo opens a server info envelope (§3.7): self-signed by
// hostKey and valid under ServerInfo.Validate. Freshness (signed_at) and
// the comparison with the expected values are the caller's.
func OpenServerInfo(e Envelope, hostKey ed25519.PublicKey) (ServerInfo, error) {
	payload, signer, err := e.VerifySelf(KindServerInfo)
	if err != nil {
		return ServerInfo{}, err
	}
	if !signer.Equal(hostKey) {
		return ServerInfo{}, fmt.Errorf("info: %w", ErrNotSelfSigned)
	}
	var x ServerInfo
	if err := json.Unmarshal(payload, &x); err != nil {
		return ServerInfo{}, fmt.Errorf("info: %v", err)
	}
	if err := x.Validate(); err != nil {
		return ServerInfo{}, err
	}
	return x, nil
}

// OpenReleaseSums opens the signature file of a fork release
// (SHA256SUMS.txt.sig, §3.8), signed by one of releaseKeys.
func OpenReleaseSums(e Envelope, releaseKeys []ed25519.PublicKey) (ReleaseSums, error) {
	payload, _, err := e.Verify(KindReleaseSums, releaseKeys)
	if err != nil {
		return ReleaseSums{}, fmt.Errorf("release sums: %w", err)
	}
	var r ReleaseSums
	if err := json.Unmarshal(payload, &r); err != nil {
		return ReleaseSums{}, fmt.Errorf("release sums: %v", err)
	}
	if err := r.Validate(); err != nil {
		return ReleaseSums{}, err
	}
	return r, nil
}

// normalizeFingerprint is typed with dashes and spaces dropped and
// letters upper-cased (for comparing a full typed fingerprint).
func normalizeFingerprint(typed string) string {
	return strings.ToUpper(strings.NewReplacer("-", "", " ", "", "\t", "").Replace(typed))
}

// FingerprintEquals tells whether typed is pub's whole fingerprint (16
// characters; dashes, spaces and case ignored), as the replace-creator
// flow requires (§6.2 5).
func FingerprintEquals(pub ed25519.PublicKey, typed string) bool {
	return len(pub) == ed25519.PublicKeySize && normalizeFingerprint(typed) == fingerprintChars(pub)
}
