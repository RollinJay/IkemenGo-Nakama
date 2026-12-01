package hostproto

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"
)

// TrustAnchors are the keys a client starts from: the servers.json
// directory's (or an invite's) root and recovery keys, its list id and the
// lowest seq it accepts (§3.1).
type TrustAnchors struct {
	Roots    []ed25519.PublicKey // directory.keys / invite.creator_keys (shipped roots)
	Recovery []ed25519.PublicKey // directory.recovery_keys / invite.recovery_keys
	ListID   string
	MinSeq   int64 // directory.min_seq (0 for invites)
}

// TrustState is what a client learned from the lists it accepted. The
// caller persists it (the engine's cache §3.9, a regional server's
// creator-trust.json); only VerifyList makes a new one.
type TrustState struct {
	LearnedRoots []string `json:"learned_roots"` // added by keys.next; at most 4
	Revoked      []string `json:"revoked"`       // sticky, never shrinks
	Seq          int64    `json:"seq"`
	PayloadHash  string   `json:"payload_hash"` // "sha256:<hex>" of the last accepted payload
	Signer       string   `json:"signer"`       // key whose signature was accepted (the publishing key for delegated lists)
}

// signerClass is how strongly an envelope is signed (§3.1 step 1); a
// higher value outranks a lower one.
type signerClass int

const (
	classNone signerClass = iota
	classDelegated
	classLearned
	classShipped
	classRecovery
)

func (c signerClass) String() string {
	return [...]string{"none", "delegated", "learned-root", "shipped-root", "recovery"}[c]
}

// signerSet holds the keys that may sign, from anchors and a state.
type signerSet struct {
	roots    []ed25519.PublicKey // shipped roots (some may be revoked)
	learned  []ed25519.PublicKey // learned roots (some may be revoked)
	recovery []ed25519.PublicKey // never revocable
	revoked  map[string]bool     // FormatPublicKey form
}

// trusted is (roots ∪ learned) \ revoked.
func (s signerSet) trusted() []ed25519.PublicKey {
	var out []ed25519.PublicKey
	for _, k := range append(slices.Clip(s.roots), s.learned...) {
		if !s.revoked[FormatPublicKey(k)] && !keyIn(k, out) {
			out = append(out, k)
		}
	}
	return out
}

// classOf is the class of a key that signs directly.
func (s signerSet) classOf(k ed25519.PublicKey) signerClass {
	switch {
	case keyIn(k, s.recovery):
		return classRecovery
	case s.revoked[FormatPublicKey(k)]:
		return classNone
	case keyIn(k, s.roots):
		return classShipped
	case keyIn(k, s.learned):
		return classLearned
	}
	return classNone
}

// decide finds the signer class of an envelope (§3.1 step 1). Among the
// valid signatures the strongest class decides, so the order of a
// multi-signed envelope's signatures never matters; the key returned is
// the first one of that class. Only when no signature signs directly is
// the delegation looked at: it must verify directly by a trusted or
// recovery key, name listID, hold scope, be valid at now (one day of
// grace on each side), and its key must not be revoked and must have a
// valid signature on the envelope; the delegation is then returned too.
func decide(e Envelope, kind Kind, payload []byte, sigs []parsedSig, set signerSet, listID, scope string, now time.Time) (signerClass, ed25519.PublicKey, *Delegation, error) {
	valid := validSigners(kind, payload, sigs)
	best, bestKey := classNone, ed25519.PublicKey(nil)
	for _, k := range valid {
		if c := set.classOf(k); c > best {
			best, bestKey = c, k
		}
	}
	if best != classNone {
		return best, bestKey, nil, nil
	}
	if e.Delegation == nil {
		return classNone, nil, nil, ErrNotTrusted
	}
	d, err := OpenDelegation(*e.Delegation, append(set.trusted(), set.recovery...), listID, now)
	if err != nil {
		return classNone, nil, nil, fmt.Errorf("%w: %w", ErrNotTrusted, err)
	}
	if !d.Allows(scope) {
		return classNone, nil, nil, fmt.Errorf("%w: the delegation does not allow signing a %s", ErrNotTrusted, scope)
	}
	if set.revoked[d.Key] {
		return classNone, nil, nil, fmt.Errorf("%w: the publishing key is revoked", ErrNotTrusted)
	}
	dk, _ := ParsePublicKey(d.Key) // Validate parsed it
	if !keyIn(dk, valid) {
		return classNone, nil, nil, fmt.Errorf("%w: no valid signature by the delegated publishing key", ErrNotTrusted)
	}
	return classDelegated, dk, &d, nil
}

// validAt tells whether t is within the delegation's validity, with one
// day of grace on each side.
func (d Delegation) validAt(t time.Time) bool {
	return !t.Before(d.IssuedAt.Add(-day)) && !t.After(d.ExpiresAt.Add(day))
}

// parse reads the state's key lists.
func (st TrustState) parse() (learned []ed25519.PublicKey, revoked map[string]bool, err error) {
	for _, s := range st.LearnedRoots {
		k, err := ParsePublicKey(s)
		if err != nil {
			return nil, nil, fmt.Errorf("learned_roots: %w", err)
		}
		learned = append(learned, k)
	}
	revoked = map[string]bool{}
	for _, s := range st.Revoked {
		if _, err := ParsePublicKey(s); err != nil {
			return nil, nil, fmt.Errorf("revoked: %w", err)
		}
		revoked[s] = true
	}
	return learned, revoked, nil
}

// TrustedRoots is (Roots ∪ LearnedRoots) \ Revoked. When it is empty and
// there is no recovery key, the directory is disabled (Disabled).
func (a TrustAnchors) TrustedRoots(st TrustState) []ed25519.PublicKey {
	revoked := map[string]bool{}
	for _, s := range st.Revoked {
		revoked[s] = true
	}
	var learned []ed25519.PublicKey
	for _, s := range st.LearnedRoots {
		if k, err := ParsePublicKey(s); err == nil {
			learned = append(learned, k)
		}
	}
	return signerSet{roots: a.Roots, learned: learned, revoked: revoked}.trusted()
}

// Disabled tells whether no key can sign a list any more: no trusted root
// and no recovery key. The client then uses only its shipped profiles.
func (a TrustAnchors) Disabled(st TrustState) bool {
	return len(a.TrustedRoots(st)) == 0 && len(a.Recovery) == 0
}

// payloadHash is "sha256:<hex>" of payload.
func payloadHash(payload []byte) string {
	sum := sha256.Sum256(payload)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func rejectf(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrRejected, fmt.Sprintf(format, args...))
}

// VerifyList applies every rule of §3.1 to a downloaded (or shipped
// snapshot) list envelope, given the anchors and the state from the last
// accepted list, at time now. It returns the list and the new state, and
// never changes st. Every rejection wraps ErrRejected (and ErrNotTrusted
// when no key may sign it).
//
// A delegated list must also have been issued within its delegation's
// validity (one day of grace on each side), so a cached list can be
// re-checked later without a clock (VerifyCached).
//
// When several signatures are valid, the strongest signer class decides
// (recovery, shipped root, learned root, delegated publishing key), not
// the first signature, so a list signed by an old and a new root is
// accepted the same by clients that know only one of them.
func VerifyList(e Envelope, a TrustAnchors, st TrustState, now time.Time) (ServerList, TrustState, error) {
	learned, revoked, err := st.parse()
	if err != nil {
		return ServerList{}, st, rejectf("trust state: %v", err)
	}
	payload, sigs, err := e.open(KindServerList)
	if err != nil {
		return ServerList{}, st, fmt.Errorf("%w: %w", ErrRejected, err)
	}
	if len(payload) > MaxListBytes {
		return ServerList{}, st, rejectf("the list is more than %d bytes", MaxListBytes)
	}

	// 1. Who signed.
	set := signerSet{roots: a.Roots, learned: learned, recovery: a.Recovery, revoked: revoked}
	class, signer, deleg, err := decide(e, KindServerList, payload, sigs, set, a.ListID, ScopeList, now)
	if err != nil {
		return ServerList{}, st, fmt.Errorf("%w: %w", ErrRejected, err)
	}
	signerText := FormatPublicKey(signer)

	// 2. Payload.
	var l ServerList
	if err := json.Unmarshal(payload, &l); err != nil {
		return ServerList{}, st, rejectf("payload: %v", err)
	}
	if err := checkV("list", l.V); err != nil {
		return ServerList{}, st, rejectf("%v", err)
	}
	if l.ListID != a.ListID {
		return ServerList{}, st, rejectf("list_id %q is not this game's %q", l.ListID, a.ListID)
	}
	if err := l.Validate(); err != nil {
		return ServerList{}, st, rejectf("%v", err)
	}
	if deleg != nil && !deleg.validAt(l.IssuedAt) {
		return ServerList{}, st, rejectf("the list was issued outside its delegation's validity")
	}

	// 3. Clock and seq bounds.
	if l.IssuedAt.After(now.Add(day)) {
		return ServerList{}, st, rejectf("issued_at %s is more than a day ahead of this computer's clock", l.IssuedAt.UTC().Format(time.RFC3339))
	}
	if l.Seq > l.IssuedAt.Unix()+86400 {
		return ServerList{}, st, rejectf("seq %d is more than a day ahead of its issued_at", l.Seq)
	}
	if l.Seq < a.MinSeq {
		return ServerList{}, st, rejectf("seq %d is lower than the game's min_seq %d", l.Seq, a.MinSeq)
	}

	// 4. Key changes.
	newLearned := slices.Clone(st.LearnedRoots)
	newRevoked := slices.Clone(st.Revoked)
	isRoot := func(k ed25519.PublicKey) bool { return keyIn(k, a.Roots) || keyIn(k, learned) }
	if len(l.Keys.Next) > 0 {
		switch class {
		case classDelegated:
			return ServerList{}, st, rejectf("a list signed by a publishing key cannot add keys (keys.next)")
		case classLearned:
			// Learned roots can sign and delegate but never add keys; the
			// list is used without its keys.next.
		default:
			for _, s := range l.Keys.Next {
				k, _ := ParsePublicKey(s) // Validate parsed it
				switch {
				case keyIn(k, a.Recovery):
					return ServerList{}, st, rejectf("keys.next names a recovery key")
				case revoked[s]:
					return ServerList{}, st, rejectf("keys.next names a revoked key")
				case isRoot(k):
					continue
				}
				newLearned = append(newLearned, s)
			}
		}
	}
	for _, s := range l.Keys.Revoked {
		k, _ := ParsePublicKey(s) // Validate parsed it
		switch {
		case keyIn(k, a.Recovery):
			return ServerList{}, st, rejectf("a list cannot revoke a recovery key")
		case s == signerText:
			return ServerList{}, st, rejectf("the list revokes its own signing key")
		case class == classDelegated:
			return ServerList{}, st, rejectf("a list signed by a publishing key cannot revoke keys")
		case revoked[s]:
			continue // already revoked: nothing changes
		case isRoot(k) && class != classRecovery:
			return ServerList{}, st, rejectf("only a recovery key can revoke a root key")
		}
		newRevoked = append(newRevoked, s)
	}
	// Revoked learned roots stay out for good through Revoked; dropping
	// them keeps room for new ones.
	newLearned = slices.DeleteFunc(newLearned, func(s string) bool { return slices.Contains(newRevoked, s) })
	if len(newLearned) > MaxLearnedRoots {
		return ServerList{}, st, rejectf("more than %d learned root keys", MaxLearnedRoots)
	}

	// 5. Rollback.
	hash := payloadHash(payload)
	switch {
	case l.Seq < st.Seq:
		reset := class == classRecovery ||
			((class == classShipped || class == classLearned) && st.Signer != "" && slices.Contains(l.Keys.Revoked, st.Signer))
		if !reset {
			return ServerList{}, st, rejectf("seq %d is lower than the last accepted %d", l.Seq, st.Seq)
		}
	case l.Seq == st.Seq && hash != st.PayloadHash:
		return ServerList{}, st, rejectf("seq %d was already accepted with a different list", l.Seq)
	}

	// 6. Result.
	if newLearned == nil {
		newLearned = []string{}
	}
	if newRevoked == nil {
		newRevoked = []string{}
	}
	return l, TrustState{LearnedRoots: newLearned, Revoked: newRevoked, Seq: l.Seq, PayloadHash: hash, Signer: signerText}, nil
}

// VerifyCached re-checks a list that VerifyList accepted earlier, with the
// state VerifyList returned then (the engine's cache load, §3.9): the
// payload hash must equal st.PayloadHash, the signatures (and delegation)
// must still be good under st and the anchors, judged at the list's
// issued_at for the delegation's validity, and the list_id must match. Its
// seq must be st.Seq and at least a.MinSeq, so a cache older than the
// game's snapshot (a new zip over an old save folder) is not used. It does
// not re-apply key changes or the other seq rules (st already holds them).
func VerifyCached(e Envelope, a TrustAnchors, st TrustState) (ServerList, error) {
	learned, revoked, err := st.parse()
	if err != nil {
		return ServerList{}, rejectf("trust state: %v", err)
	}
	payload, sigs, err := e.open(KindServerList)
	if err != nil {
		return ServerList{}, fmt.Errorf("%w: %w", ErrRejected, err)
	}
	if payloadHash(payload) != st.PayloadHash {
		return ServerList{}, rejectf("the cached list is not the one last accepted")
	}
	var l ServerList
	if err := json.Unmarshal(payload, &l); err != nil {
		return ServerList{}, rejectf("payload: %v", err)
	}
	if l.ListID != a.ListID {
		return ServerList{}, rejectf("list_id %q is not this game's %q", l.ListID, a.ListID)
	}
	if l.Seq != st.Seq {
		return ServerList{}, rejectf("the cached list's seq %d is not the trust state's %d", l.Seq, st.Seq)
	}
	if l.Seq < a.MinSeq {
		return ServerList{}, rejectf("seq %d is lower than the game's min_seq %d", l.Seq, a.MinSeq)
	}
	if err := l.Validate(); err != nil {
		return ServerList{}, rejectf("%v", err)
	}
	set := signerSet{roots: a.Roots, learned: learned, recovery: a.Recovery, revoked: revoked}
	if _, _, _, err := decide(e, KindServerList, payload, sigs, set, a.ListID, ScopeList, l.IssuedAt); err != nil {
		return ServerList{}, fmt.Errorf("%w: %w", ErrRejected, err)
	}
	return l, nil
}

// ErrNotSelfSigned is returned when a reply or info is signed by a key
// other than the one it names or expects.
var ErrNotSelfSigned = errors.New("not signed by the expected host key")
