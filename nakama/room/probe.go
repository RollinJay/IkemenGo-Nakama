package room

import (
	"crypto/rand"
	"encoding/binary"
	"net"
	"sort"
	"sync"
	"time"
)

// Round trips. Of the ways between two computers that work (directly, by
// the TURN server, by Yggdrasil), the packets take the one with the
// shortest round trip, whatever it is: for players far apart, the relay's
// own network can be quicker than the internet between their homes.
//
// One of the two (a guest, to the host; to another guest, the one that
// begins) sends a probe, a hello "q" with a number, by each way, and the
// other answers at once with "r" to where it came from, which is the same
// way back. The other computer follows: packets to a computer go to where
// its packets come from (tunnel.heardFrom).

const (
	probeKeep   = 5                // round trips kept for each way
	probeFresh  = 12 * time.Second // a way whose last answer is older does not count
	probeWait   = 3 * time.Second  // an answer later than this is not counted
	probeMost   = 256              // probes waiting for an answer
	probeWays   = 512              // ways with round trips
	answersEach = 100              // answers to probes in a second, at most
	waysMost    = 16               // ways that work, to one computer

	probeEvery  = time.Second     // while ways are looked for
	probeLater  = 5 * time.Second // then
	switchFloor = 4 * time.Millisecond
	// relayWorth: when the direct way's round trip is shorter, no relay is
	// looked for (its own way to Cloudflare takes about this long).
	relayWorth = 30 * time.Millisecond
)

// wayCost is what a way costs besides its round trip: a relay is somebody
// else's, which carries the packets for free, and Yggdrasil is slow to
// recover when a computer on the way goes.
func wayCost(a *net.UDPAddr) time.Duration {
	switch way(a) {
	case wayTurn:
		return 3 * time.Millisecond
	case wayYggdrasil:
		return 15 * time.Millisecond
	}
	return 0
}

type probes struct {
	mu   sync.Mutex
	out  map[uint64]sentProbe
	ways map[string]*wayTimes

	second   time.Time
	answered int
}

type sentProbe struct {
	to string
	at time.Time
}

type wayTimes struct {
	rtt  []time.Duration
	last time.Time // of the last answer
}

// probe sends a probe by a way.
func (e *endpoint) probe(to *net.UDPAddr) {
	var b [8]byte
	_, _ = rand.Read(b[:])
	p := &e.probes
	p.mu.Lock()
	if p.out == nil {
		p.out = map[uint64]sentProbe{}
	}
	if len(p.out) >= probeMost {
		for k, s := range p.out {
			if time.Since(s.at) > probeWait {
				delete(p.out, k)
			}
		}
	}
	full := len(p.out) >= probeMost
	if !full {
		p.out[binary.BigEndian.Uint64(b[:])] = sentProbe{to.String(), time.Now()}
	}
	p.mu.Unlock()
	if !full {
		e.sendHello(hello{T: "q", C: b[:]}, to)
	}
}

// mayAnswer tells whether a probe may be answered: nobody can have us send
// many answers.
func (p *probes) mayAnswer() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if time.Since(p.second) > time.Second {
		p.second, p.answered = time.Now(), 0
	}
	p.answered++
	return p.answered <= answersEach
}

// answer takes the answer to a probe.
func (p *probes) answer(c []byte) {
	if len(c) != 8 {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	n := binary.BigEndian.Uint64(c)
	s, ok := p.out[n]
	if !ok {
		return
	}
	delete(p.out, n)
	d := time.Since(s.at)
	if d > probeWait {
		return
	}
	if p.ways == nil {
		p.ways = map[string]*wayTimes{}
	}
	w := p.ways[s.to]
	if w == nil {
		if len(p.ways) >= probeWays {
			for k, o := range p.ways {
				if time.Since(o.last) > probeFresh {
					delete(p.ways, k)
				}
			}
			if len(p.ways) >= probeWays {
				return
			}
		}
		w = &wayTimes{}
		p.ways[s.to] = w
	}
	w.rtt = append(w.rtt, d)
	if len(w.rtt) > probeKeep {
		w.rtt = w.rtt[1:]
	}
	w.last = time.Now()
}

// roundTrip is a way's round trip, the middle of the last ones; ok when it
// answered within the time given.
func (e *endpoint) roundTrip(to *net.UDPAddr, within time.Duration) (d time.Duration, ok bool) {
	p := &e.probes
	p.mu.Lock()
	defer p.mu.Unlock()
	w := p.ways[to.String()]
	if w == nil || len(w.rtt) == 0 || time.Since(w.last) > within {
		return 0, false
	}
	all := append([]time.Duration(nil), w.rtt...)
	sort.Slice(all, func(i, j int) bool { return all[i] < all[j] })
	return all[len(all)/2], true
}

// fastest is the way that packets are to take, of the one they take now and
// others that work: the one with the shortest round trip (and wayCost),
// when it is clearly shorter than the one now. faster: a relay that is
// taken while a direct way works too.
func (e *endpoint) fastest(now *net.UDPAddr, ways []*net.UDPAddr) (best *net.UDPAddr, faster bool) {
	score := func(a *net.UDPAddr) (time.Duration, bool) {
		d, ok := e.roundTrip(a, probeFresh)
		return d + wayCost(a), ok
	}
	best = now
	bestScore, nowOK := score(now)
	directOK := nowOK && way(now) == wayDirect
	found := nowOK
	for _, a := range ways {
		s, ok := score(a)
		if !ok {
			continue
		}
		if way(a) == wayDirect {
			directOK = true
		}
		if a.String() == now.String() {
			continue
		}
		if !found || s < bestScore {
			best, bestScore, found = a, s, true
		}
	}
	if nowOK && best != now {
		nowScore, _ := score(now)
		if nowScore-bestScore < max(switchFloor, nowScore/20) {
			best = now // not worth the change
		}
	}
	return best, directOK && isRelayed(best)
}

// worksLately tells whether a way answered a probe a moment ago.
func (e *endpoint) worksLately(to *net.UDPAddr) bool {
	_, ok := e.roundTrip(to, directQuiet+probeLater)
	return ok
}

// wayList keeps the ways that work to one computer.
type wayList map[string]*net.UDPAddr

func (w wayList) add(a *net.UDPAddr) {
	if w[a.String()] == nil && len(w) < waysMost {
		w[a.String()] = a
	}
}

func (w wayList) list() (out []*net.UDPAddr) {
	for _, a := range w {
		out = append(out, a)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].String() < out[j].String() })
	return out
}
