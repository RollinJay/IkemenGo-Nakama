package room

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math/big"
)

// Nostr's relays (meet.go) only pass on messages signed with a key, in the
// manner of Bitcoin's Schnorr signatures (BIP 340). Anyone may make one up,
// and each program makes a new one whenever it looks for a room. Nothing
// rests on it: the notes have their own encryption. So this arithmetic is
// plain and does not hide from a stopwatch what its key is.

var (
	secpP, _  = new(big.Int).SetString("FFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFEFFFFFC2F", 16)
	secpN, _  = new(big.Int).SetString("FFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFEBAAEDCE6AF48A03BBFD25E8CD0364141", 16)
	secpGx, _ = new(big.Int).SetString("79BE667EF9DCBBAC55A06295CE870B07029BFCDB2DCE28D959F2815B16F81798", 16)
	secpGy, _ = new(big.Int).SetString("483ADA7726A3C4655DA4FBFC0E1108A8FD17B448A68554199C47D08FFB10D4B8", 16)
)

// secpPoint is a point of the curve; nil is the one at infinity.
type secpPoint struct{ x, y *big.Int }

func secpAdd(a, b *secpPoint) *secpPoint {
	if a == nil {
		return b
	}
	if b == nil {
		return a
	}
	top, bottom := new(big.Int), new(big.Int)
	if a.x.Cmp(b.x) == 0 {
		if a.y.Cmp(b.y) != 0 || a.y.Sign() == 0 {
			return nil
		}
		top.Mul(a.x, a.x).Mul(top, big.NewInt(3))
		bottom.Lsh(a.y, 1)
	} else {
		top.Sub(b.y, a.y)
		bottom.Sub(b.x, a.x)
	}
	bottom.ModInverse(bottom.Mod(bottom, secpP), secpP)
	slope := top.Mod(top.Mul(top, bottom), secpP)
	x := new(big.Int).Mul(slope, slope)
	x.Sub(x, a.x).Sub(x, b.x).Mod(x, secpP)
	y := new(big.Int).Sub(a.x, x)
	y.Mul(y, slope).Sub(y, a.y).Mod(y, secpP)
	return &secpPoint{x, y}
}

func secpMul(k *big.Int, p *secpPoint) (sum *secpPoint) {
	for i := k.BitLen() - 1; i >= 0; i-- {
		sum = secpAdd(sum, sum)
		if k.Bit(i) == 1 {
			sum = secpAdd(sum, p)
		}
	}
	return sum
}

func secpHash(tag string, parts ...[]byte) []byte {
	t := sha256.Sum256([]byte(tag))
	h := sha256.New()
	h.Write(t[:])
	h.Write(t[:])
	for _, p := range parts {
		h.Write(p)
	}
	return h.Sum(nil)
}

func bytes32(n *big.Int) []byte { return n.FillBytes(make([]byte, 32)) }

// nostrKey signs the messages of one meeting.
type nostrKey struct {
	d      *big.Int
	public []byte
}

func nostrKeyOf(d *big.Int) *nostrKey {
	p := secpMul(d, &secpPoint{secpGx, secpGy})
	if p.y.Bit(0) == 1 {
		d = new(big.Int).Sub(secpN, d)
	}
	return &nostrKey{d, bytes32(p.x)}
}

func newNostrKey() (*nostrKey, error) {
	for {
		var b [32]byte
		if _, err := rand.Read(b[:]); err != nil {
			return nil, err
		}
		if d := new(big.Int).SetBytes(b[:]); d.Sign() > 0 && d.Cmp(secpN) < 0 {
			return nostrKeyOf(d), nil
		}
	}
}

func (k *nostrKey) sign(message, random []byte) []byte {
	masked := bytes32(k.d)
	for i, b := range secpHash("BIP0340/aux", random) {
		masked[i] ^= b
	}
	n := new(big.Int).SetBytes(secpHash("BIP0340/nonce", masked, k.public, message))
	n.Mod(n, secpN)
	if n.Sign() == 0 {
		n.SetInt64(1) // never, in practice
	}
	r := secpMul(n, &secpPoint{secpGx, secpGy})
	if r.y.Bit(0) == 1 {
		n.Sub(secpN, n)
	}
	e := new(big.Int).SetBytes(secpHash("BIP0340/challenge", bytes32(r.x), k.public, message))
	e.Mul(e, k.d).Add(e, n).Mod(e, secpN)
	return append(bytes32(r.x), bytes32(e)...)
}

// event is a message for a relay to pass on at once to who listens to the
// topic, and not to keep (NIP-01: ephemeral). topic and content must need no
// escaping in JSON.
func (k *nostrKey) event(topic, content string, at int64) (string, error) {
	var random [32]byte
	if _, err := rand.Read(random[:]); err != nil {
		return "", err
	}
	kind := nostrKind(topic)
	public := hex.EncodeToString(k.public)
	id := sha256.Sum256(fmt.Appendf(nil, `[0,"%s",%d,%d,[["x","%s"]],"%s"]`, public, at, kind, topic, content))
	return fmt.Sprintf(`["EVENT",{"id":"%x","pubkey":"%s","created_at":%d,"kind":%d,"tags":[["x","%s"]],"content":"%s","sig":"%x"}]`,
		id, public, at, kind, topic, content, k.sign(id[:], random[:])), nil
}

func nostrKind(topic string) int {
	h := sha256.Sum256([]byte(topic))
	return 20000 + (int(h[0])<<8|int(h[1]))%10000
}
