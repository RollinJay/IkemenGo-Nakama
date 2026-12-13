package room

import (
	"encoding/binary"
	"net"
	"strings"
	"sync"
)

// The ways to another player, from the best to the last: directly; by an
// address that a TURN server lends one of the two, or each of them
// (turn.go); and by Yggdrasil (yggdrasil.go).
const (
	wayDirect = iota
	wayTurn
	wayYggdrasil
)

// way is how packets to an address go.
func way(a *net.UDPAddr) int {
	switch {
	case isYggdrasil(a):
		return wayYggdrasil
	case isRelayed(a):
		return wayTurn
	}
	return wayDirect
}

// isRelayed tells whether an address stands for a way by a relay. No real
// computer has such an address.
func isRelayed(a *net.UDPAddr) bool {
	ip := a.IP.To4()
	return ip != nil && (ip[0] == relayIP || ip[0] == turnIP)
}

func isYggdrasil(a *net.UDPAddr) bool {
	ip := a.IP.To4()
	return ip != nil && ip[0] == relayIP
}

// turnIP is the network of the addresses that stand for the ways by a TURN
// server.
const turnIP = 241

// turnPrefix begins an address that a TURN server lends a player, in what
// it tells the others.
const turnPrefix = "turn:"

// detours are the ways by a TURN server that there are.
type detours struct {
	mu   sync.Mutex
	list []*detour // of 241.x.y.z, where x.y.z is the place here
	of   map[detourKey]*net.UDPAddr
}

type detour struct {
	at   *net.UDPAddr // where packets are sent,
	ours bool         // from the address that we are lent; otherwise from our own, to one that the other is
}

type detourKey struct {
	at   string
	ours bool
}

const detoursMost = 2048

// add returns the address that stands for a way.
func (d *detours) add(at *net.UDPAddr, ours bool) *net.UDPAddr {
	d.mu.Lock()
	defer d.mu.Unlock()
	k := detourKey{at.String(), ours}
	a := d.of[k]
	if a == nil && len(d.list) < detoursMost {
		if d.of == nil {
			d.of = map[detourKey]*net.UDPAddr{}
		}
		a = &net.UDPAddr{IP: make(net.IP, 4), Port: 1}
		binary.BigEndian.PutUint32(a.IP, turnIP<<24|uint32(len(d.list)+1))
		d.list = append(d.list, &detour{at, ours})
		d.of[k] = a
	}
	return a
}

func (d *detours) known(at *net.UDPAddr, ours bool) *net.UDPAddr {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.of[detourKey{at.String(), ours}]
}

func (d *detours) what(a *net.UDPAddr) *detour {
	n := int(binary.BigEndian.Uint32(a.IP.To4())&0xffffff) - 1
	d.mu.Lock()
	defer d.mu.Unlock()
	if n < 0 || n >= len(d.list) {
		return nil
	}
	return d.list[n]
}

// ways are how to get to where another player says they are (places). With
// try, also by an address of our own at the TURN server, as those who hide
// do always.
func (e *endpoint) ways(c *Config, place string, try bool) (out []*net.UDPAddr) {
	at, lent := strings.CutPrefix(place, turnPrefix)
	for _, a := range addresses([]string{at}) {
		if !c.usable(a) {
			continue
		}
		switch {
		case e.hide:
		case lent:
			out = append(out, e.detours.add(a, false))
		default:
			out = append(out, a)
		}
		if e.turn != nil && (e.hide || try) {
			out = append(out, e.detours.add(a, true))
		}
	}
	// No more detours: there is no such way.
	for i := 0; i < len(out); i++ {
		if out[i] == nil {
			out = append(out[:i], out[i+1:]...)
			i--
		}
	}
	return out
}
