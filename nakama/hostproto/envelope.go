package hostproto

import (
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
)

// Kind names what an envelope's payload is. It is part of the signed
// message, so a signature for one kind never verifies as another.
type Kind string

const (
	KindServerList  Kind = "ikemen-host/server-list/v1"
	KindInvite      Kind = "ikemen-host/invite/v1"
	KindReply       Kind = "ikemen-host/reply/v1"
	KindServerInfo  Kind = "ikemen-host/server-info/v1"
	KindDelegation  Kind = "ikemen-host/delegation/v1"   // §3.1
	KindReleaseSums Kind = "ikemen-host/release-sums/v1" // fork CI signs SHA256SUMS.txt
)

func (k Kind) known() bool {
	switch k {
	case KindServerList, KindInvite, KindReply, KindServerInfo, KindDelegation, KindReleaseSums:
		return true
	}
	return false
}

// Limits of envelopes.
const (
	MaxEnvelopeBytes = 512 << 10 // UnmarshalEnvelope's input
	MaxSignatures    = 4
)

// Errors that callers may test with errors.Is. Every error of this package
// that rejects input wraps one of these or describes a validation failure.
var (
	ErrBadEnvelope   = errors.New("malformed envelope")
	ErrWrongKind     = errors.New("envelope is of another kind")
	ErrNotTrusted    = errors.New("no valid signature by a trusted key")
	ErrBadSignature  = errors.New("signature does not verify")
	ErrFingerprint   = errors.New("this code was not made by the person whose fingerprint you typed")
	ErrRejected      = errors.New("list rejected")
	ErrReservedName  = errors.New("name uses a reserved word")
	ErrSecretPresent = errors.New("a secret value is in the data")
)

// Signature is one signature of an envelope.
type Signature struct {
	Key string `json:"k"` // FormatPublicKey
	Sig string `json:"s"` // base64url (no padding) of 64 bytes
}

// Envelope carries a payload, the exact JSON bytes that were signed, and
// 1 to MaxSignatures signatures over Kind || 0x00 || payload. Lists and
// invites signed by a publishing key carry the root-signed delegation.
type Envelope struct {
	Format     Kind        `json:"format"`
	Payload    string      `json:"payload"`              // base64url (no padding) of the payload JSON bytes
	Sigs       []Signature `json:"sigs"`                 // 1..4
	Delegation *Envelope   `json:"delegation,omitempty"` // KindDelegation, only on lists and invites; never nested
}

// signedMessage is what a signature covers: the kind, a zero byte and the
// payload bytes exactly as carried (no JSON canonicalisation).
func signedMessage(kind Kind, payload []byte) []byte {
	msg := make([]byte, 0, len(kind)+1+len(payload))
	msg = append(msg, kind...)
	msg = append(msg, 0)
	return append(msg, payload...)
}

// Sign makes an envelope of kind for payload (valid JSON) with each key in
// order (1 to MaxSignatures distinct keys). Ed25519 signatures are
// deterministic, so the same input gives the same envelope.
func Sign(kind Kind, payload []byte, keys ...ed25519.PrivateKey) (Envelope, error) {
	if !kind.known() {
		return Envelope{}, fmt.Errorf("%w: unknown kind %q", ErrBadEnvelope, kind)
	}
	if len(keys) < 1 || len(keys) > MaxSignatures {
		return Envelope{}, fmt.Errorf("%w: %d signing keys (1 to %d)", ErrBadEnvelope, len(keys), MaxSignatures)
	}
	if !json.Valid(payload) {
		return Envelope{}, fmt.Errorf("%w: payload is not JSON", ErrBadEnvelope)
	}
	msg := signedMessage(kind, payload)
	e := Envelope{Format: kind, Payload: b64.EncodeToString(payload)}
	seen := map[string]bool{}
	for _, k := range keys {
		if len(k) != ed25519.PrivateKeySize {
			return Envelope{}, fmt.Errorf("%w: a signing key is not an Ed25519 private key", ErrBadEnvelope)
		}
		pub := FormatPublicKey(k.Public().(ed25519.PublicKey))
		if seen[pub] {
			return Envelope{}, fmt.Errorf("%w: the same key signs twice", ErrBadEnvelope)
		}
		seen[pub] = true
		e.Sigs = append(e.Sigs, Signature{Key: pub, Sig: b64.EncodeToString(ed25519.Sign(k, msg))})
	}
	return e, nil
}

// parsedSig is a Signature read from text.
type parsedSig struct {
	key ed25519.PublicKey
	sig []byte
}

// check validates the envelope's shape (its kind, payload encoding and
// signature entries, and the delegation rules) and returns the payload
// bytes and the parsed signatures. It verifies nothing.
func (e Envelope) check() ([]byte, []parsedSig, error) {
	if !e.Format.known() {
		return nil, nil, fmt.Errorf("%w: unknown format %q", ErrBadEnvelope, e.Format)
	}
	payload, err := b64.DecodeString(e.Payload)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: payload is not base64url", ErrBadEnvelope)
	}
	if !json.Valid(payload) {
		return nil, nil, fmt.Errorf("%w: payload is not JSON", ErrBadEnvelope)
	}
	if len(e.Sigs) < 1 || len(e.Sigs) > MaxSignatures {
		return nil, nil, fmt.Errorf("%w: %d signatures (1 to %d)", ErrBadEnvelope, len(e.Sigs), MaxSignatures)
	}
	sigs := make([]parsedSig, 0, len(e.Sigs))
	seen := map[string]bool{}
	for i, s := range e.Sigs {
		k, err := ParsePublicKey(s.Key)
		if err != nil {
			return nil, nil, fmt.Errorf("%w: signature %d: %v", ErrBadEnvelope, i+1, err)
		}
		if seen[s.Key] {
			return nil, nil, fmt.Errorf("%w: signature %d: the same key signs twice", ErrBadEnvelope, i+1)
		}
		seen[s.Key] = true
		sig, err := b64.DecodeString(s.Sig)
		if err != nil || len(sig) != ed25519.SignatureSize {
			return nil, nil, fmt.Errorf("%w: signature %d is not 64 bytes of base64url", ErrBadEnvelope, i+1)
		}
		sigs = append(sigs, parsedSig{k, sig})
	}
	if e.Delegation != nil {
		if e.Format != KindServerList && e.Format != KindInvite {
			return nil, nil, fmt.Errorf("%w: only lists and invites carry a delegation", ErrBadEnvelope)
		}
		if e.Delegation.Format != KindDelegation {
			return nil, nil, fmt.Errorf("%w: the delegation is not a delegation envelope", ErrBadEnvelope)
		}
		if e.Delegation.Delegation != nil {
			return nil, nil, fmt.Errorf("%w: nested delegation", ErrBadEnvelope)
		}
		if _, _, err := e.Delegation.check(); err != nil {
			return nil, nil, fmt.Errorf("delegation: %w", err)
		}
	}
	return payload, sigs, nil
}

// open checks the shape and that the envelope is of kind.
func (e Envelope) open(kind Kind) ([]byte, []parsedSig, error) {
	payload, sigs, err := e.check()
	if err != nil {
		return nil, nil, err
	}
	if e.Format != kind {
		return nil, nil, fmt.Errorf("%w: %q, want %q", ErrWrongKind, e.Format, kind)
	}
	return payload, sigs, nil
}

// validSigners returns the keys whose signatures verify, in envelope order.
func validSigners(kind Kind, payload []byte, sigs []parsedSig) []ed25519.PublicKey {
	msg := signedMessage(kind, payload)
	var out []ed25519.PublicKey
	for _, s := range sigs {
		if ed25519.Verify(s.key, msg, s.sig) {
			out = append(out, s.key)
		}
	}
	return out
}

// Verify returns the payload when the envelope is of kind and at least one
// signature is valid and by a key in trusted; signer is the first such key.
// Verify does not look at a delegation: VerifyList and OpenInvite apply the
// delegation rules.
func (e Envelope) Verify(kind Kind, trusted []ed25519.PublicKey) (payload []byte, signer ed25519.PublicKey, err error) {
	payload, sigs, err := e.open(kind)
	if err != nil {
		return nil, nil, err
	}
	msg := signedMessage(kind, payload)
	for _, s := range sigs {
		if keyIn(s.key, trusted) && ed25519.Verify(s.key, msg, s.sig) {
			return payload, s.key, nil
		}
	}
	return nil, nil, ErrNotTrusted
}

// VerifySelf checks a self-signed envelope (reply, server info): exactly
// one signature, valid for the key it names. The caller compares signer
// with the key it expects.
func (e Envelope) VerifySelf(kind Kind) (payload []byte, signer ed25519.PublicKey, err error) {
	payload, sigs, err := e.open(kind)
	if err != nil {
		return nil, nil, err
	}
	if len(sigs) != 1 {
		return nil, nil, fmt.Errorf("%w: a self-signed envelope has one signature, not %d", ErrBadEnvelope, len(sigs))
	}
	if !ed25519.Verify(sigs[0].key, signedMessage(kind, payload), sigs[0].sig) {
		return nil, nil, ErrBadSignature
	}
	return payload, sigs[0].key, nil
}

// MarshalEnvelope is the envelope's JSON and a newline, as files and HTTP
// responses carry it.
func MarshalEnvelope(e Envelope) []byte {
	b, err := json.Marshal(e)
	if err != nil {
		// Envelope holds only strings and slices of them.
		panic(err)
	}
	return append(b, '\n')
}

// UnmarshalEnvelope reads an envelope of at most MaxEnvelopeBytes and
// checks its shape: a known format, base64url JSON payload, 1 to 4
// well-formed signatures by distinct keys, and a delegation only on lists
// and invites, one level deep. It verifies no signature.
func UnmarshalEnvelope(b []byte) (Envelope, error) {
	if len(b) > MaxEnvelopeBytes {
		return Envelope{}, fmt.Errorf("%w: more than %d bytes", ErrBadEnvelope, MaxEnvelopeBytes)
	}
	var e Envelope
	if err := json.Unmarshal(b, &e); err != nil {
		return Envelope{}, fmt.Errorf("%w: %v", ErrBadEnvelope, err)
	}
	if _, _, err := e.check(); err != nil {
		return Envelope{}, err
	}
	return e, nil
}

// PayloadBytes returns the envelope's payload bytes after the shape check,
// without verifying any signature (for display before verification, and
// for the cache's payload hash check).
func (e Envelope) PayloadBytes() ([]byte, error) {
	payload, _, err := e.check()
	return payload, err
}
