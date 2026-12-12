package room

import (
	"context"
	"net"
	"sync"
	"time"
)

// Players who cannot connect directly play by a detour: by Yggdrasil, or,
// two guests, by the host. Their matches have more delay, and whoever is the
// reason hears why, so that they can do something about it. The others do
// not: there is nothing that they could do.

// Why a computer cannot be connected to directly.
const (
	slowHide    = "hide"    // its player hides its address
	slowRouter  = "router"  // its router gives every connection another port
	slowBlocked = "blocked" // its network lets nothing of this kind through
	slowUnknown = "unknown" // neither of the two finds a reason on its side
)

const (
	// slowPatience is how long a direct way may take to be found.
	slowPatience = 10 * time.Second
	faultFresh   = time.Minute
)

// blame is what a player hears who is connected to another by a detour,
// given the reasons that each found on its own side.
func blame(mine, theirs string) string {
	if mine == "" && theirs == "" {
		return slowUnknown
	}
	return mine
}

// fault finds the reason on our side, if there is one; known tells whether
// it has found out yet.
type fault struct {
	mu      sync.Mutex
	why     string
	at      time.Time
	finding bool
}

func (e *endpoint) fault() (why string, known bool) {
	if e.hide {
		return slowHide, true
	}
	if e.open.Load() {
		return "", true
	}
	f := &e.faults
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.finding && (f.at.IsZero() || time.Since(f.at) > faultFresh) {
		f.finding = true
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			why := e.stun.fault(ctx)
			f.mu.Lock()
			f.why, f.at, f.finding = why, time.Now(), false
			f.mu.Unlock()
		}()
	}
	return f.why, !f.at.IsZero()
}

// fault asks every server, rather than the first that answers: a router that
// shows them different ports shows the other players yet others, which they
// cannot know.
func (s *stunClient) fault(ctx context.Context) string {
	var first *net.UDPAddr
	for _, server := range s.servers {
		a := s.ask(ctx, server)
		switch {
		case a == nil:
		case first == nil:
			first = a
		case a.String() != first.String():
			return slowRouter
		}
	}
	if first == nil && len(s.servers) > 0 {
		return slowBlocked
	}
	return ""
}

// slowness is what our player has heard of it.
type slowness struct {
	c *Config

	mu   sync.Mutex
	why  map[int]string // by the other player's number
	said string
}

func newSlowness(c *Config) *slowness { return &slowness{c: c, why: map[int]string{}} }

// set tells why our player is the reason for the detour to another; "": it
// is not.
func (s *slowness) set(n int, why string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if why == "" {
		delete(s.why, n)
	} else {
		s.why[n] = why
	}
	say := ""
	for _, is := range []string{slowUnknown, slowBlocked, slowRouter, slowHide} {
		for _, w := range s.why {
			if w == is {
				say = is // the last is what a player can change most easily
			}
		}
	}
	if say != s.said {
		s.said = say
		s.c.event(Event{Event: "slow", Cause: say})
	}
}

// none: our player is connected to nobody.
func (s *slowness) none() {
	s.mu.Lock()
	var all []int
	for n := range s.why {
		all = append(all, n)
	}
	s.mu.Unlock()
	for _, n := range all {
		s.set(n, "")
	}
}

// What a guest and the host say in their signs of life (tunnel.pulse): that
// all is well, or that the guest comes by the relay, with the reason on the
// side of the one who says it.
const (
	pulseHere = "here"
	pulseSlow = "slow "
	pulseBye  = "bye"
)

// linkSlow is the guest's side of it.
type linkSlow struct {
	e     *endpoint
	s     *slowness
	l     *link
	since time.Time // the link goes by the relay
}

// say is the next sign of life.
func (x *linkSlow) say() string {
	if !x.l.t.relayed(x.l.to) {
		x.since = time.Time{}
		x.s.set(hostNumber, "")
		return pulseHere
	}
	if x.since.IsZero() {
		x.since = time.Now()
	}
	mine, known := x.e.fault()
	if !known || mine != slowHide && time.Since(x.since) < slowPatience {
		return pulseHere
	}
	if mine != "" {
		x.s.set(hostNumber, mine)
	}
	return pulseSlow + mine
}

// hear hears the host's.
func (x *linkSlow) hear(theirs string) {
	if mine, known := x.e.fault(); known && !x.since.IsZero() {
		x.s.set(hostNumber, blame(mine, theirs))
	}
}
