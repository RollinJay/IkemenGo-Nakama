// Package hostproto is a TEMPORARY stand-in for github.com/ikemen-engine/Ikemen-GO/nakama/hostproto
// (task T1, built in parallel). It implements only the small subset of the spec §2.1 API that the
// T2a packages (store, forkrel) use, with the exact names, signatures and wire formats of the spec.
//
// At merge, delete this directory and switch the importers with:
//
//	grep -rl 'nakama/host/internal/store/hostproto' nakama/host | xargs sed -i 's#nakama/host/internal/store/hostproto#nakama/hostproto#'
//
// Nothing outside nakama/host/internal/{store,forkrel} may import this package.
package hostproto

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base32"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// Kind is the domain of a signed envelope.
type Kind string

// Envelope kinds (spec §2.1).
const (
	KindServerList  Kind = "ikemen-host/server-list/v1"
	KindInvite      Kind = "ikemen-host/invite/v1"
	KindReply       Kind = "ikemen-host/reply/v1"
	KindServerInfo  Kind = "ikemen-host/server-info/v1"
	KindDelegation  Kind = "ikemen-host/delegation/v1"
	KindReleaseSums Kind = "ikemen-host/release-sums/v1"
)

func knownKind(k Kind) bool {
	switch k {
	case KindServerList, KindInvite, KindReply, KindServerInfo, KindDelegation, KindReleaseSums:
		return true
	}
	return false
}

// Signature is one signature of an envelope.
type Signature struct {
	Key string `json:"k"`
	Sig string `json:"s"`
}

// Envelope is a signed payload.
type Envelope struct {
	Format     Kind        `json:"format"`
	Payload    string      `json:"payload"`
	Sigs       []Signature `json:"sigs"`
	Delegation *Envelope   `json:"delegation,omitempty"`
}

const keyPrefix = "ed25519:"

// FormatPublicKey returns "ed25519:" + base64url(pub).
func FormatPublicKey(pub ed25519.PublicKey) string {
	return keyPrefix + base64.RawURLEncoding.EncodeToString(pub)
}

// ParsePublicKey parses the text form of a public key.
func ParsePublicKey(s string) (ed25519.PublicKey, error) {
	rest, ok := strings.CutPrefix(s, keyPrefix)
	if !ok {
		return nil, errors.New("hostproto: public key must start with ed25519:")
	}
	b, err := base64.RawURLEncoding.DecodeString(rest)
	if err != nil || len(b) != ed25519.PublicKeySize {
		return nil, errors.New("hostproto: malformed public key")
	}
	return ed25519.PublicKey(b), nil
}

// KeyID is hex(sha256(pub))[:16].
func KeyID(pub ed25519.PublicKey) string {
	h := sha256.Sum256(pub)
	return hex.EncodeToString(h[:])[:16]
}

// Fingerprint is base32 (RFC 4648, no padding) of sha256(pub)[:10], grouped as ABCD-EFGH-IJKL-MNOP.
func Fingerprint(pub ed25519.PublicKey) string {
	h := sha256.Sum256(pub)
	s := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(h[:10])
	return s[0:4] + "-" + s[4:8] + "-" + s[8:12] + "-" + s[12:16]
}

func signedMessage(kind Kind, payload []byte) []byte {
	m := make([]byte, 0, len(kind)+1+len(payload))
	m = append(m, kind...)
	m = append(m, 0)
	return append(m, payload...)
}

// Sign signs payload under kind with every key.
func Sign(kind Kind, payload []byte, keys ...ed25519.PrivateKey) (Envelope, error) {
	if !knownKind(kind) {
		return Envelope{}, fmt.Errorf("hostproto: unknown kind %q", kind)
	}
	if len(keys) < 1 || len(keys) > 4 {
		return Envelope{}, errors.New("hostproto: an envelope needs 1 to 4 signatures")
	}
	msg := signedMessage(kind, payload)
	e := Envelope{Format: kind, Payload: base64.RawURLEncoding.EncodeToString(payload)}
	for _, k := range keys {
		if len(k) != ed25519.PrivateKeySize {
			return Envelope{}, errors.New("hostproto: bad private key")
		}
		pub := k.Public().(ed25519.PublicKey)
		e.Sigs = append(e.Sigs, Signature{
			Key: FormatPublicKey(pub),
			Sig: base64.RawURLEncoding.EncodeToString(ed25519.Sign(k, msg)),
		})
	}
	return e, nil
}

// Verify returns the payload when at least one signature is valid and its key is trusted.
func (e Envelope) Verify(kind Kind, trusted []ed25519.PublicKey) ([]byte, ed25519.PublicKey, error) {
	if e.Format != kind {
		return nil, nil, fmt.Errorf("hostproto: envelope is %q, want %q", e.Format, kind)
	}
	payload, err := base64.RawURLEncoding.DecodeString(e.Payload)
	if err != nil {
		return nil, nil, errors.New("hostproto: malformed payload")
	}
	if len(e.Sigs) < 1 || len(e.Sigs) > 4 {
		return nil, nil, errors.New("hostproto: an envelope needs 1 to 4 signatures")
	}
	msg := signedMessage(kind, payload)
	for _, s := range e.Sigs {
		pub, err := ParsePublicKey(s.Key)
		if err != nil {
			continue
		}
		trustedKey := false
		for _, t := range trusted {
			if bytes.Equal(t, pub) {
				trustedKey = true
				break
			}
		}
		if !trustedKey {
			continue
		}
		sig, err := base64.RawURLEncoding.DecodeString(s.Sig)
		if err != nil || len(sig) != ed25519.SignatureSize {
			continue
		}
		if ed25519.Verify(pub, msg, sig) {
			return payload, pub, nil
		}
	}
	return nil, nil, errors.New("hostproto: no valid signature by a trusted key")
}

// MarshalEnvelope is json.Marshal plus a newline.
func MarshalEnvelope(e Envelope) []byte {
	b, _ := json.Marshal(e)
	return append(b, '\n')
}

// UnmarshalEnvelope parses an envelope of at most 512 KiB with a known format.
func UnmarshalEnvelope(b []byte) (Envelope, error) {
	if len(b) > 512<<10 {
		return Envelope{}, errors.New("hostproto: envelope too large")
	}
	var e Envelope
	if err := json.Unmarshal(b, &e); err != nil {
		return Envelope{}, fmt.Errorf("hostproto: %w", err)
	}
	if !knownKind(e.Format) {
		return Envelope{}, fmt.Errorf("hostproto: unknown format %q", e.Format)
	}
	return e, nil
}

// ModulesRef names a modules bundle (§3.2).
type ModulesRef struct {
	Digest  string `json:"digest"`
	URL     string `json:"url"`
	SHA256  string `json:"sha256"`
	Release string `json:"release,omitempty"`
}

// GameSettings (§3.2). The real type lives in T1's package; this copy only parses.
type GameSettings struct {
	V                int               `json:"v"`
	Game             string            `json:"game"`
	Build            string            `json:"build"`
	Title            string            `json:"title"`
	CreatorName      string            `json:"creator_name"`
	NakamaVersion    string            `json:"nakama_version"`
	Modules          ModulesRef        `json:"modules"`
	Ranking          json.RawMessage   `json:"ranking"`
	RankedRules      json.RawMessage   `json:"ranked_rules"`
	RankedEnv        map[string]string `json:"ranked_env,omitempty"`
	StunServers      []string          `json:"stun_servers,omitempty"`
	RelayRecommended bool              `json:"relay_recommended"`
}

var (
	reGameID   = regexp.MustCompile(`^[a-z0-9_]{1,32}$`)
	reBuild    = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)
	reServerID = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)
	reDigits   = regexp.MustCompile(`^[0-9]{1,10}$`)
)

// ValidServerID reports whether s matches ^[a-z0-9][a-z0-9-]{0,31}$.
func ValidServerID(s string) bool { return reServerID.MatchString(s) }

// Validate checks the subset of §3.2 rules this stand-in knows.
func (s GameSettings) Validate() error {
	if s.V != 1 {
		return fmt.Errorf("hostproto: settings v %d not supported", s.V)
	}
	if !reGameID.MatchString(s.Game) {
		return errors.New("hostproto: bad game id")
	}
	if !reBuild.MatchString(s.Build) {
		return errors.New("hostproto: bad build")
	}
	for k, v := range s.RankedEnv {
		switch k {
		case "IKEMEN_RANKED_CLAIM_MINUTES", "IKEMEN_RANKED_REPLAY_DAYS", "IKEMEN_RANKED_REPLAY_MAX_BYTES":
		default:
			return fmt.Errorf("hostproto: ranked_env key %q not allowed", k)
		}
		if !reDigits.MatchString(v) {
			return fmt.Errorf("hostproto: ranked_env %s must be digits", k)
		}
	}
	return nil
}
