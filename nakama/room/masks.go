package room

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"net/netip"
)

// masks are the addresses that the room's players see of each other, in
// 10.0.0.0/8: they tell nothing of where a player is, mean nothing outside
// the room, and a player has a new one for each match. Everyone in the room
// can tell whose an address is, since it is the player's number and a turn,
// enciphered with a key that comes from the room's code.
type masks []byte

const maskRounds = 6

func (k masks) half(round, half uint32) uint32 {
	h := hmac.New(sha256.New, k)
	h.Write([]byte{byte(round), byte(half >> 8), byte(half)})
	return uint32(binary.BigEndian.Uint16(h.Sum(nil))) & 0xfff
}

// of is a player's address in a turn.
func (k masks) of(n int, turn byte) netip.Addr {
	l, r := uint32(turn)<<4|uint32(n)>>12, uint32(n)&0xfff
	for i := range uint32(maskRounds) {
		l, r = r, l^k.half(i, r)
	}
	return netip.AddrFrom4([4]byte{10, byte(l >> 4), byte(l<<4 | r>>8), byte(r)})
}

// whose tells the number of the player with that address; 0: none.
func (k masks) whose(ip netip.Addr) int {
	b := ip.As4()
	if b[0] != 10 {
		return 0
	}
	l, r := uint32(b[1])<<4|uint32(b[2])>>4, uint32(b[2])&0xf<<8|uint32(b[3])
	for i := uint32(maskRounds); i > 0; i-- {
		l, r = r^k.half(i-1, l), l
	}
	if n := int(l&0xf<<12 | r); n >= hostNumber && n <= lastGuest {
		return n
	}
	return 0
}

// seemly tells whether an address looks like a computer's: some programs
// take one that ends in 0 or 255 for a network's.
func seemly(ip netip.Addr) bool { b := ip.As4(); return b[3] != 0 && b[3] != 255 }
