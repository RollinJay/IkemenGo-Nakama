// Package hostproto holds the formats and the trust rules that ikemen-host
// and the engine share: Ed25519 keys and fingerprints, signed envelopes, the
// copy-paste invite and reply codes, the payload types (game settings,
// invites, replies, signed server lists, server info, delegations, release
// sums, the servers.json directory) and VerifyList, the one implementation
// of the server-list trust rules.
//
// It uses the standard library only, so the engine can import it on every
// platform it builds for, Android and iOS included.
package hostproto

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base32"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
)

const publicKeyPrefix = "ed25519:"

// FingerprintTypedMin is how many fingerprint characters a volunteer must
// type (60 bits).
const FingerprintTypedMin = 12

var b64 = base64.RawURLEncoding.Strict()

// FormatPublicKey is the text form of a public key:
// "ed25519:" + base64url (no padding) of the 32 bytes.
func FormatPublicKey(pub ed25519.PublicKey) string {
	return publicKeyPrefix + b64.EncodeToString(pub)
}

// ParsePublicKey reads the text form of FormatPublicKey. Only the canonical
// form is accepted, so equal keys have equal text.
func ParsePublicKey(s string) (ed25519.PublicKey, error) {
	rest, ok := strings.CutPrefix(s, publicKeyPrefix)
	if !ok {
		return nil, errors.New("public key: missing ed25519: prefix")
	}
	if len(rest) != 43 {
		return nil, errors.New("public key: wrong length")
	}
	b, err := b64.DecodeString(rest)
	if err != nil || len(b) != ed25519.PublicKeySize {
		return nil, errors.New("public key: not 32 bytes of base64url")
	}
	return ed25519.PublicKey(b), nil
}

// ParsePublicKeys parses a list of key strings (directory.keys,
// invite.creator_keys and the like). Duplicates are an error.
func ParsePublicKeys(list []string) ([]ed25519.PublicKey, error) {
	out := make([]ed25519.PublicKey, 0, len(list))
	seen := map[string]bool{}
	for i, s := range list {
		k, err := ParsePublicKey(s)
		if err != nil {
			return nil, fmt.Errorf("key %d: %w", i+1, err)
		}
		if seen[s] {
			return nil, fmt.Errorf("key %d: listed twice", i+1)
		}
		seen[s] = true
		out = append(out, k)
	}
	return out, nil
}

// KeyID is a short id for a key in file names and logs: the first 16 hex
// characters of sha256(pub).
func KeyID(pub ed25519.PublicKey) string {
	sum := sha256.Sum256(pub)
	return hex.EncodeToString(sum[:])[:16]
}

// Fingerprint is the key's fingerprint shown to people: base32 (RFC 4648,
// no padding) of the first 10 bytes of sha256(pub), 16 characters in
// groups of four, "ABCD-EFGH-IJKL-MNOP" (80 bits).
func Fingerprint(pub ed25519.PublicKey) string {
	s := fingerprintChars(pub)
	return s[0:4] + "-" + s[4:8] + "-" + s[8:12] + "-" + s[12:16]
}

func fingerprintChars(pub ed25519.PublicKey) string {
	sum := sha256.Sum256(pub)
	return base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(sum[:10])
}

// FingerprintPrefixMatches tells whether typed, with dashes, spaces and case
// ignored, is a prefix of pub's fingerprint at least FingerprintTypedMin
// characters long.
func FingerprintPrefixMatches(pub ed25519.PublicKey, typed string) bool {
	if len(pub) != ed25519.PublicKeySize {
		return false
	}
	t := normalizeFingerprint(typed)
	return len(t) >= FingerprintTypedMin && strings.HasPrefix(fingerprintChars(pub), t)
}

// keyIn tells whether k is one of keys.
func keyIn(k ed25519.PublicKey, keys []ed25519.PublicKey) bool {
	for _, e := range keys {
		if k.Equal(e) {
			return true
		}
	}
	return false
}
