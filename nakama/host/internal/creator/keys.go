package creator

import (
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"time"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/store"
	"github.com/ikemen-engine/Ikemen-GO/nakama/hostproto"
)

// ErrRecoveryCosign is returned by Delegate and RevokePublishing when the delegation would be
// signed by a root that the zips in players' hands do not ship (after a recovery or a planned
// rotation) and no recovery key co-signs it. Players who install such a zip later never saw
// the list that taught other players the new root, so they would refuse every list; the
// recovery key ships in every zip, so its co-signature keeps them following. Pass the opened
// recovery file as a co-signer, or, once every zip in use ships the new root, call
// SetShippedRoots.
var ErrRecoveryCosign = errors.New("creator: this delegation needs the recovery key too: zips in use do not ship the signing root")

func keyStrings(keys ...ed25519.PublicKey) []string {
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, hostproto.FormatPublicKey(k))
	}
	return out
}

// SetupKeys makes the creator keys (§1.1 step 10 a-c): the root key, encrypted with rootPass
// into keys/root.ikkey (rootFile is the copy the creator must download); the recovery key,
// encrypted with recoveryPass (recoveryFile is offered for download, then only its public key
// stays; recoveryPass "" skips it, which the UI allows only after its warning tick); and the
// publishing key with a 120-day delegation signed by the root. With keepRoot false the local
// root.ikkey is deleted afterwards and root operations need the backup file. It refuses when
// creator keys already exist.
func SetupKeys(st *store.Store, rootPass, recoveryPass string, keepRoot bool) (rootFile, recoveryFile []byte, err error) {
	if len(rootPass) < store.MinPassphrase || (recoveryPass != "" && len(recoveryPass) < store.MinPassphrase) {
		return nil, nil, store.ErrWeakPassphrase
	}
	ls, err := EnsureListState(st)
	if err != nil {
		return nil, nil, err
	}
	rootPub, rootFile, err := st.CreateRootKey(rootPass)
	if err != nil {
		return nil, nil, err
	}
	if recoveryPass != "" {
		recPub, file, err := store.NewRecoveryKey(recoveryPass)
		if err != nil {
			return nil, nil, err
		}
		recoveryFile = file
		ck, err := st.LoadCreatorKeys()
		if err != nil {
			return nil, nil, err
		}
		ck.Recovery = keyStrings(recPub)
		if err := st.SaveCreatorKeys(ck); err != nil {
			return nil, nil, err
		}
	}
	root, err := store.OpenKeyFile(rootFile, rootPass)
	if err != nil {
		return nil, nil, err
	}
	defer root.Close()
	pub, err := st.NewPublishingKey()
	if err != nil {
		return nil, nil, err
	}
	env, err := signDelegation(root, nil, ls.ListID, pub, 0, time.Now())
	if err != nil {
		return nil, nil, err
	}
	if err := st.SaveDelegation(env); err != nil {
		return nil, nil, err
	}
	mu.Lock()
	ls, err = loadList(st)
	if err == nil {
		ls.ShippedRoots = keyStrings(rootPub)
		err = saveList(st, ls)
	}
	mu.Unlock()
	if err != nil {
		return nil, nil, err
	}
	if !keepRoot {
		if err := st.DeleteLocalRoot(); err != nil {
			return nil, nil, err
		}
	}
	return rootFile, recoveryFile, nil
}

// signDelegation signs a delegation of pub for listID (scope list and invite) valid from now
// for days days (0: 120), by signer and co-signed by cosigners.
func signDelegation(signer *store.Unlocked, cosigners []*store.Unlocked, listID string, pub ed25519.PublicKey, days int, now time.Time) (hostproto.Envelope, error) {
	if days <= 0 {
		days = int(MaxDelegation / (24 * time.Hour))
	}
	if time.Duration(days)*24*time.Hour > MaxDelegation {
		return hostproto.Envelope{}, fmt.Errorf("creator: a delegation lasts at most %d days", int(MaxDelegation/(24*time.Hour)))
	}
	now = now.UTC().Truncate(time.Second)
	d := hostproto.Delegation{
		V: 1, ListID: listID, Key: hostproto.FormatPublicKey(pub),
		IssuedAt: now, ExpiresAt: now.Add(time.Duration(days) * 24 * time.Hour),
		Scope: []string{hostproto.ScopeList, hostproto.ScopeInvite},
	}
	if err := d.Validate(); err != nil {
		return hostproto.Envelope{}, err
	}
	payload, err := json.Marshal(d)
	if err != nil {
		return hostproto.Envelope{}, err
	}
	env, err := signer.Sign(hostproto.KindDelegation, payload)
	if err != nil {
		return hostproto.Envelope{}, err
	}
	for _, c := range cosigners {
		if env, err = c.Cosign(env); err != nil {
			return hostproto.Envelope{}, err
		}
	}
	return env, nil
}

// checkSigners makes sure every key is one of the creator's roots or recovery keys, and that a
// delegation by a root the zips in use do not ship is co-signed by a recovery key.
func checkSigners(st *store.Store, ls ListState, signers []*store.Unlocked, forDelegation bool) error {
	ck, err := st.LoadCreatorKeys()
	if err != nil {
		return err
	}
	hasRecovery, unshipped := false, false
	for _, u := range signers {
		if u == nil {
			return errors.New("creator: missing key")
		}
		k := hostproto.FormatPublicKey(u.Pub)
		switch {
		case slices.Contains(ck.Recovery, k):
			hasRecovery = true
		case slices.Contains(ck.Roots, k):
			if len(ls.ShippedRoots) > 0 && !slices.Contains(ls.ShippedRoots, k) {
				unshipped = true
			}
		case slices.Contains(ls.RevokedKeys, k):
			return fmt.Errorf("creator: key %s was revoked", hostproto.KeyID(u.Pub))
		default:
			return fmt.Errorf("creator: key %s is not one of this game's root or recovery keys", hostproto.KeyID(u.Pub))
		}
	}
	if forDelegation && unshipped && !hasRecovery && len(ck.Recovery) > 0 {
		shipped := false
		for _, u := range signers {
			shipped = shipped || slices.Contains(ls.ShippedRoots, hostproto.FormatPublicKey(u.Pub))
		}
		if !shipped {
			return ErrRecoveryCosign
		}
	}
	return nil
}

// Delegate signs a new delegation, valid for days days (0: 120, at most 120), for the current
// publishing key with root (a root or recovery key) and saves it, then publishes the list with
// it (§3.1 "Renew delegation"). cosigners (usually the opened recovery file) add their
// signatures to the delegation: this is required when root is not one of the roots the zips in
// use ship (ErrRecoveryCosign), the mitigation for players who install an old zip after a key
// change. Without a publishing key yet, a new one is made.
func Delegate(st *store.Store, root *store.Unlocked, days int, cosigners ...*store.Unlocked) error {
	pubMu.Lock()
	defer pubMu.Unlock()
	ls, err := EnsureListState(st)
	if err != nil {
		return err
	}
	if err := checkSigners(st, ls, append([]*store.Unlocked{root}, cosigners...), true); err != nil {
		return err
	}
	var pub ed25519.PublicKey
	priv, _, err := st.PublishingKey()
	switch {
	case err == nil:
		pub = priv.Public().(ed25519.PublicKey)
	case errors.Is(err, store.ErrNoPublishingKey):
		if pub, err = st.NewPublishingKey(); err != nil {
			return err
		}
	default:
		return err
	}
	if slices.Contains(ls.RevokedKeys, hostproto.FormatPublicKey(pub)) {
		return errors.New("creator: the publishing key was revoked; use RevokePublishing to make a new one")
	}
	env, err := signDelegation(root, cosigners, ls.ListID, pub, days, time.Now())
	if err != nil {
		return err
	}
	if err := st.SaveDelegation(env); err != nil {
		return err
	}
	return publishIfReady(st, listSigning{})
}

// publishIfReady publishes when the list has a default server; a list that cannot be built yet
// is not an error.
func publishIfReady(st *store.Store, sg listSigning) error {
	ls, err := LoadListState(st)
	if err != nil {
		return err
	}
	if ls.DefaultServer == "" {
		return nil
	}
	_, err = publish(st, sg, time.Now())
	return err
}

// RevokePublishing handles a stolen publishing key (§3.1, §6.2 7): it makes a new publishing
// key with a delegation signed by root (and cosigners), then publishes a list signed directly
// by root that revokes the old publishing key. Root-signed revocations may reset seq, so
// players follow even if the thief pushed seq ahead; the revocation list stays the served list
// until the list changes (NeedsPublish), because players who took the thief's higher seq
// accept only it.
func RevokePublishing(st *store.Store, root *store.Unlocked, cosigners ...*store.Unlocked) error {
	pubMu.Lock()
	defer pubMu.Unlock()
	ls, err := EnsureListState(st)
	if err != nil {
		return err
	}
	if ls.DefaultServer == "" {
		return ErrNoDefaultServer
	}
	signers := append([]*store.Unlocked{root}, cosigners...)
	if err := checkSigners(st, ls, signers, true); err != nil {
		return err
	}
	oldPriv, _, err := st.PublishingKey()
	if err != nil {
		return fmt.Errorf("creator: no publishing key to revoke: %w", err)
	}
	old := hostproto.FormatPublicKey(oldPriv.Public().(ed25519.PublicKey))
	pub, err := st.NewPublishingKey()
	if err != nil {
		return err
	}
	env, err := signDelegation(root, cosigners, ls.ListID, pub, 0, time.Now())
	if err != nil {
		return err
	}
	if err := st.SaveDelegation(env); err != nil {
		return err
	}
	_, err = publish(st, listSigning{direct: signers, keys: hostproto.ListKeys{Revoked: []string{old}}}, time.Now())
	return err
}

// Recover is the recovery-key operation (§3.1 "Root lost or stolen", §6.2 6-7). With the opened
// recovery file it publishes a list signed by the recovery key that revokes the keys in revoke
// (lost or stolen roots, keys a thief added) and the current publishing key, and, with newRoot,
// adds a new root key (encrypted with passphrase; its file is returned for the creator to keep)
// through keys.next. A new publishing key is delegated by the new root (or by the recovery key
// when no new root is made); the recovery key co-signs that delegation, so players whose zip
// does not ship the new root still accept the lists (see ErrRecoveryCosign). The recovery list
// stays the served list until the list changes (NeedsPublish). The local root.ikkey is
// replaced by the new root when one was kept, and deleted when it is revoked.
func Recover(st *store.Store, recovery *store.Unlocked, revoke []string, newRoot bool, passphrase string) (newRootFile []byte, err error) {
	if recovery == nil || recovery.Kind != store.KindRecoveryKey {
		return nil, errors.New("creator: Recover needs the recovery key file")
	}
	pubMu.Lock()
	defer pubMu.Unlock()
	ls, err := EnsureListState(st)
	if err != nil {
		return nil, err
	}
	if ls.DefaultServer == "" {
		return nil, ErrNoDefaultServer
	}
	ck, err := st.LoadCreatorKeys()
	if err != nil {
		return nil, err
	}
	if !slices.Contains(ck.Recovery, hostproto.FormatPublicKey(recovery.Pub)) {
		return nil, errors.New("creator: that recovery key is not this game's")
	}
	oldAnchors, err := creatorAnchors(st, ls.ListID)
	if err != nil {
		return nil, err
	}
	revokeSet := []string{}
	for _, k := range revoke {
		if _, err := hostproto.ParsePublicKey(k); err != nil {
			return nil, fmt.Errorf("creator: revoke: %w", err)
		}
		if slices.Contains(ck.Recovery, k) {
			return nil, errors.New("creator: a recovery key cannot be revoked")
		}
		if !slices.Contains(revokeSet, k) {
			revokeSet = append(revokeSet, k)
		}
	}
	if priv, _, err := st.PublishingKey(); err == nil {
		old := hostproto.FormatPublicKey(priv.Public().(ed25519.PublicKey))
		if !slices.Contains(revokeSet, old) {
			revokeSet = append(revokeSet, old)
		}
	}
	roots := slices.DeleteFunc(slices.Clone(ck.Roots), func(k string) bool { return slices.Contains(revokeSet, k) })
	if len(roots) == 0 && !newRoot {
		return nil, errors.New("creator: every root key would be revoked; add a new root")
	}

	signer := recovery
	var keys hostproto.ListKeys
	keys.Revoked = revokeSet
	direct := []*store.Unlocked{recovery}
	if newRoot {
		pub, file, err := store.NewRootKey(passphrase)
		if err != nil {
			return nil, err
		}
		k2, err := store.OpenKeyFile(file, passphrase)
		if err != nil {
			return nil, err
		}
		defer k2.Close()
		newRootFile = file
		signer = k2
		keys.Next = keyStrings(pub)
		roots = append(roots, hostproto.FormatPublicKey(pub))
		if len(roots) > hostproto.MaxRootKeys {
			return nil, fmt.Errorf("creator: more than %d root keys", hostproto.MaxRootKeys)
		}
	}
	pub, err := st.NewPublishingKey()
	if err != nil {
		return nil, err
	}
	var cos []*store.Unlocked
	if signer != recovery {
		cos = []*store.Unlocked{recovery}
	}
	env, err := signDelegation(signer, cos, ls.ListID, pub, 0, time.Now())
	if err != nil {
		return nil, err
	}

	// The key change goes out first (signed by the recovery key, judged against the keys
	// players have now); the creator's files change only once it is published.
	if _, err := publish(st, listSigning{direct: direct, keys: keys, anchors: &oldAnchors}, time.Now()); err != nil {
		return nil, err
	}
	if err := st.SaveDelegation(env); err != nil {
		return nil, err
	}
	ck.Roots = roots
	if err := st.SaveCreatorKeys(ck); err != nil {
		return nil, err
	}
	if st.HasLocalRoot() {
		switch {
		case newRoot:
			if err := st.ImportRootKey(newRootFile); err != nil {
				return nil, err
			}
		case localRootRevoked(st, revokeSet):
			if err := st.DeleteLocalRoot(); err != nil {
				return nil, err
			}
		}
	}
	mu.Lock()
	if cur, err := loadList(st); err == nil {
		for _, k := range revokeSet {
			if !slices.Contains(cur.RevokedKeys, k) {
				cur.RevokedKeys = append(cur.RevokedKeys, k)
			}
		}
		_ = saveList(st, cur)
	}
	mu.Unlock()
	// No ordinary list follows at once: the recovery list stays the served list until the
	// list changes (or for RepublishAfter), so players who fetch only now and then still see
	// the revocations and the new root. Ordinary lists after it carry the new delegation.
	return newRootFile, nil
}

// localRootRevoked tells whether keys/root.ikkey holds one of the revoked keys (its public key
// is stored in the clear).
func localRootRevoked(st *store.Store, revoked []string) bool {
	b, err := os.ReadFile(st.Path("keys", "root.ikkey"))
	if err != nil {
		return false
	}
	var f struct {
		Public string `json:"public"`
	}
	return json.Unmarshal(b, &f) == nil && slices.Contains(revoked, f.Public)
}

// AddRoot is the planned root rotation (§3.1): it makes a new root key encrypted with
// passphrase, publishes a list signed by signers (unlocked roots and/or the recovery key, at
// least one of them a root the zips in use ship or a recovery key, since learned roots cannot
// add keys) with keys.next = [new root], and records the new root. Its file is returned for
// the creator to keep; the new root ships in the next zip's directory.keys.
func AddRoot(st *store.Store, signers []*store.Unlocked, passphrase string) (newRootFile []byte, err error) {
	if len(signers) == 0 {
		return nil, errors.New("creator: AddRoot needs at least one unlocked root or recovery key")
	}
	pubMu.Lock()
	defer pubMu.Unlock()
	ls, err := EnsureListState(st)
	if err != nil {
		return nil, err
	}
	if ls.DefaultServer == "" {
		return nil, ErrNoDefaultServer
	}
	if err := checkSigners(st, ls, signers, false); err != nil {
		return nil, err
	}
	ck, err := st.LoadCreatorKeys()
	if err != nil {
		return nil, err
	}
	trustedAdder := false
	for _, u := range signers {
		k := hostproto.FormatPublicKey(u.Pub)
		trustedAdder = trustedAdder || slices.Contains(ck.Recovery, k) || slices.Contains(ls.ShippedRoots, k) || len(ls.ShippedRoots) == 0
	}
	if !trustedAdder {
		return nil, errors.New("creator: a new root must be added by a root the zips ship or by the recovery key")
	}
	if len(ck.Roots) >= hostproto.MaxRootKeys {
		return nil, fmt.Errorf("creator: already %d root keys", hostproto.MaxRootKeys)
	}
	pub, file, err := store.NewRootKey(passphrase)
	if err != nil {
		return nil, err
	}
	if _, err := publish(st, listSigning{direct: signers, keys: hostproto.ListKeys{Next: keyStrings(pub)}}, time.Now()); err != nil {
		return nil, err
	}
	ck.Roots = append(ck.Roots, hostproto.FormatPublicKey(pub))
	if err := st.SaveCreatorKeys(ck); err != nil {
		return nil, err
	}
	return file, nil
}

// SetShippedRoots records which root keys every zip in players' hands ships (call it once old
// zips are retired after a key change). Delegations signed by other roots need a recovery
// co-signature (ErrRecoveryCosign).
func SetShippedRoots(st *store.Store, roots []string) error {
	if _, err := hostproto.ParsePublicKeys(roots); err != nil || len(roots) == 0 {
		return fmt.Errorf("creator: shipped roots: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	ls, err := loadList(st)
	if err != nil {
		return err
	}
	ls.ShippedRoots = slices.Clone(roots)
	return saveList(st, ls)
}

// DelegationInfo describes the current delegation for the dashboard.
type DelegationInfo struct {
	Key        string    `json:"key"` // the publishing key
	IssuedAt   time.Time `json:"issued_at"`
	ExpiresAt  time.Time `json:"expires_at"`
	Signers    []string  `json:"signers"`
	RenewSoon  bool      `json:"renew_soon"` // less than 30 days left
	Expired    bool      `json:"expired"`    // the publisher has stopped
	NeedsCosig bool      `json:"needs_recovery_cosign"`
}

// DelegationStatus reports the current delegation; ErrNoDelegation before SetupKeys.
func DelegationStatus(st *store.Store, now time.Time) (DelegationInfo, error) {
	_, env, err := st.PublishingKey()
	if errors.Is(err, store.ErrNoPublishingKey) {
		return DelegationInfo{}, ErrNoDelegation
	}
	if err != nil {
		return DelegationInfo{}, err
	}
	payload, err := env.PayloadBytes()
	if err != nil {
		return DelegationInfo{}, err
	}
	var d hostproto.Delegation
	if err := json.Unmarshal(payload, &d); err != nil {
		return DelegationInfo{}, fmt.Errorf("creator: delegation: %w", err)
	}
	info := DelegationInfo{Key: d.Key, IssuedAt: d.IssuedAt, ExpiresAt: d.ExpiresAt,
		RenewSoon: d.ExpiresAt.Sub(now) < RenewBefore, Expired: !now.Before(d.ExpiresAt)}
	for _, s := range env.Sigs {
		info.Signers = append(info.Signers, s.Key)
	}
	ls, err := LoadListState(st)
	if err != nil {
		return info, err
	}
	ck, err := st.LoadCreatorKeys()
	if err != nil {
		return info, err
	}
	shippedSig := len(ls.ShippedRoots) == 0
	for _, s := range info.Signers {
		shippedSig = shippedSig || slices.Contains(ls.ShippedRoots, s) || slices.Contains(ck.Recovery, s)
	}
	info.NeedsCosig = !shippedSig && len(ck.Recovery) > 0
	return info, nil
}
