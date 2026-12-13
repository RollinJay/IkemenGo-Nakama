// Package room connects friends' computers with a room code, the way a
// Radmin or Hamachi network does, without a server of its own and without a
// network adapter: only the host's game server is reachable through it, on a
// port of the guest's own computer (127.0.0.1).
//
// The players learn each other's addresses from sealed notes (meet.go), on
// the local network, or by an address given with the code, and exchange keys
// that only who has the code can read (endpoint.go). Then they are in a
// WireGuard network inside this program (wireguard.go), through which each
// connection of a guest is carried to the host's server.
package room

import (
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/sha256"
	"encoding/base32"
	"encoding/hex"
	"errors"
	"strings"

	"golang.org/x/crypto/scrypt"
)

// Digits and letters without I, L, O and U, which are easily misread.
const codeAlphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

// codeLen letters of 5 bits: 80 bits, too many to guess. What a
// relay sees of a room (meet.go) derives from the code, so it could check a
// guess without asking anyone; scrypt makes each guess slow as well.
//
// The code is a fingerprint of the host's WireGuard key, so whoever has it
// can be sure to reach that host: another guest, who has the code too, has
// no other key that it fits.
const codeLen = 16

var errBadCode = errors.New("a room code has 16 letters and digits, such as ABCD-EFGH-JKMN-PQRS")

// NewRoom returns the key of a new room's host and the room's code.
func NewRoom() (*ecdh.PrivateKey, string, error) {
	key, err := newKey()
	if err != nil {
		return nil, "", err
	}
	plain := codeOf(key.PublicKey().Bytes())
	var b strings.Builder
	for i := 0; i < codeLen; i += 4 {
		if i > 0 {
			b.WriteByte('-')
		}
		b.WriteString(plain[i : i+4])
	}
	return key, b.String(), nil
}

// codeOf is the code, without dashes, of the room whose host has this key.
func codeOf(public []byte) string {
	sum := sha256.Sum256(append([]byte("nakama-room host/v1\x00"), public...))
	return base32.NewEncoding(codeAlphabet).EncodeToString(sum[:codeLen*5/8])
}

// ParseCode splits what a player typed into the code and, after an "@", the
// host's address when it was given along ("" when not).
func ParseCode(text string) (code, addr string, err error) {
	code, addr, _ = strings.Cut(strings.TrimSpace(text), "@")
	var b strings.Builder
	for _, r := range strings.ToUpper(code) {
		switch r {
		case ' ', '-', '\t':
			continue
		case 'O':
			r = '0'
		case 'I', 'L':
			r = '1'
		}
		if !strings.ContainsRune(codeAlphabet, r) {
			return "", "", errBadCode
		}
		b.WriteRune(r)
	}
	if b.Len() != codeLen {
		return "", "", errBadCode
	}
	return b.String(), strings.TrimSpace(addr), nil
}

// roomKeys is what a code stands for.
type roomKeys struct {
	host  string // under what the relays know the host's notes,
	guest string // and the guests'
	relay []byte // the host's key in Yggdrasil (its seed)
	masks masks  // the players' addresses
	meet  []byte // seals the notes
	hello []byte // seals the hellos
	psk   []byte // WireGuard's preshared key
}

func deriveKeys(code string) (*roomKeys, error) {
	master, err := scrypt.Key([]byte(code), []byte("nakama-room/v1"), 1<<15, 8, 1, 32)
	if err != nil {
		return nil, err
	}
	k := &roomKeys{}
	var host, guest, mask []byte
	for info, out := range map[string]*[]byte{"meet host": &host, "meet guest": &guest, "meet": &k.meet, "yggdrasil host": &k.relay, "addresses": &mask, "hello": &k.hello, "wireguard": &k.psk} {
		if *out, err = hkdf.Expand(sha256.New, master, info, 32); err != nil {
			return nil, err
		}
	}
	k.masks = masks(mask)
	k.host, k.guest = hex.EncodeToString(host), hex.EncodeToString(guest)
	return k, nil
}
