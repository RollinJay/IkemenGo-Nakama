package room

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"
)

// Players far apart. The internet in memory takes as long between two
// places as the distance that a case gives, and the room is to take the
// way with the shortest round trip: directly, or by the TURN server (whose
// own network can be quicker than the internet between two homes).

// One way, in milliseconds.
type distances struct {
	direct, hostToRelay, guestToRelay int
}

func (d distances) set(f *fakeNet, host, guest string) {
	ms := func(n int) time.Duration { return time.Duration(n) * time.Millisecond }
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.legs == nil {
		f.legs = map[[2]string]time.Duration{}
	}
	f.legs[[2]string{host, guest}] = ms(d.direct)
	f.legs[[2]string{host, "198.51.100.9"}] = ms(d.hostToRelay)
	f.legs[[2]string{guest, "198.51.100.9"}] = ms(d.guestToRelay)
}

// gamePing is the round trip of a game's packet between two players, the
// middle of several.
func gamePing(t *testing.T, a, b *game) time.Duration {
	t.Helper()
	trip := func(from, to *game, text string) bool {
		ip := from.at.Addr().As4()
		want := append(binary.BigEndian.AppendUint16(ip[:], from.at.Port()), text...)
		from.send(to.at, text)
		for until := time.Now().Add(2 * time.Second); time.Now().Before(until); {
			if bytes.Equal(to.read(time.Until(until)), want) {
				return true
			}
		}
		return false
	}
	var all []time.Duration
	for n := range 7 {
		began := time.Now()
		if trip(a, b, fmt.Sprint("ping ", n)) && trip(b, a, fmt.Sprint("pong ", n)) {
			all = append(all, time.Since(began))
		}
		time.Sleep(20 * time.Millisecond)
	}
	if len(all) < 4 {
		t.Fatalf("only %d of 7 pings came back", len(all))
	}
	sort.Slice(all, func(i, j int) bool { return all[i] < all[j] })
	return all[len(all)/2]
}

// settledWay waits until the guest has not changed its way for a while,
// and returns the last ("direct", "turn" or "yggdrasil").
func settledWay(t *testing.T, s *side, first Event, quiet, most time.Duration, hides bool) string {
	t.Helper()
	name := func(e Event) string {
		if e.Event == "direct" {
			return "direct"
		}
		return e.By
	}
	now := name(first)
	deadline := time.After(most)
	for {
		select {
		case e := <-s.events:
			switch e.Event {
			case "direct", "relayed":
				now = name(e)
			case "slow":
				if e.Cause != "" && !hides {
					t.Errorf("the player is told that they are slow (%s)", e.Cause)
				}
			}
		case <-time.After(quiet):
			return now
		case <-deadline:
			return now
		}
	}
}

func TestFarPlayers(t *testing.T) {
	if testing.Short() {
		t.Skip("about a minute")
	}
	cases := []struct {
		name  string
		d     distances
		hide  bool
		want  string
		lends bool // a TURN address is taken
	}{
		{name: "same city", d: distances{direct: 6, hostToRelay: 7, guestToRelay: 7}, want: "direct"},
		{name: "across a country, good route", d: distances{direct: 35, hostToRelay: 20, guestToRelay: 20}, want: "direct", lends: true},
		{name: "across a country, poor route", d: distances{direct: 55, hostToRelay: 20, guestToRelay: 20}, want: "turn", lends: true},
		{name: "across an ocean, relay a little quicker", d: distances{direct: 60, hostToRelay: 27, guestToRelay: 27}, want: "turn", lends: true},
		{name: "across an ocean, about the same", d: distances{direct: 55, hostToRelay: 27, guestToRelay: 27}, want: "direct", lends: true},
		{name: "other side of the world, poor route", d: distances{direct: 150, hostToRelay: 55, guestToRelay: 55}, want: "turn", lends: true},
		{name: "other side of the world, both hide", d: distances{direct: 150, hostToRelay: 55, guestToRelay: 55}, hide: true, want: "turn", lends: true},
	}
	results := make([]string, len(cases))
	t.Run("cases", func(t *testing.T) {
		for i, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				f := newFakeNet()
				tc.d.set(f, "60.0.0.1", "70.0.0.1")
				stun, turn := fakeSTUN(f), startTurn(t, f)
				relays := []string{startRelay(t).url}
				key, code, _ := NewRoom()
				config := func(ip string) Config {
					r := f.router(ip, false)
					return Config{Relays: relays, STUN: stun, YggdrasilPeers: []string{}, NoLAN: true, Hide: tc.hide, Match: testMatch(t),
						Conn: f.conn("192.168.1.2", 47650, r), Turn: turn.url, turn: turn.dial(r)}
				}
				hc, gc := config("60.0.0.1"), config("70.0.0.1")
				host := start(t, func(ctx context.Context, c Config) error { return Host(ctx, key, forward(startServer(t)), c) }, hc)
				host.wait(t, "found", 20*time.Second)
				guest := start(t, func(ctx context.Context, c Config) error { return Join(ctx, code, c) }, gc)
				guest.wait(t, "ready", 60*time.Second)
				var first Event
				for first.Event != "direct" && first.Event != "relayed" {
					first = <-guest.events
				}
				got := settledWay(t, guest, first, 12*time.Second, 50*time.Second, tc.hide)
				h, g := newGame(t, hc.Match), newGame(t, gc.Match)
				ping := gamePing(t, h, g)
				direct := 2 * time.Duration(tc.d.direct) * time.Millisecond
				relay := 2 * time.Duration(tc.d.hostToRelay+tc.d.guestToRelay) * time.Millisecond
				results[i] = fmt.Sprintf("%-38s direct %4v  relay %4v  -> %-6s game ping %v", tc.name, direct, relay, got, ping.Round(time.Millisecond))
				if got != tc.want {
					t.Errorf("by %s, not %s", got, tc.want)
				}
				// The game's packets take the chosen way: their round trip is
				// its own, and the other way's would be longer.
				want, other := direct, relay
				if got != "direct" {
					want, other = relay, direct
				}
				if tc.hide {
					other = time.Hour
				}
				if ping < want-5*time.Millisecond || ping > want+25*time.Millisecond || ping > other+5*time.Millisecond {
					t.Errorf("game ping %v, not about %v", ping, want)
				}
				if lent := turn.lent.Load() > 0; lent != tc.lends {
					t.Errorf("TURN addresses taken: %v", lent)
				}
			})
		}
	})
	t.Log("one way's round trip, and the room's choice:\n" + strings.Join(results, "\n"))
}

// Two guests far from each other take the quicker way between them, too.
func TestFarGuests(t *testing.T) {
	if testing.Short() {
		t.Skip("about a minute")
	}
	f := newFakeNet()
	ms := func(n int) time.Duration { return time.Duration(n) * time.Millisecond }
	f.legs = map[[2]string]time.Duration{
		{"70.0.0.1", "80.0.0.1"}:     ms(150), // the guests, directly
		{"60.0.0.1", "70.0.0.1"}:     ms(80),  // the host is far from both
		{"60.0.0.1", "80.0.0.1"}:     ms(80),
		{"70.0.0.1", "198.51.100.9"}: ms(40),
		{"80.0.0.1", "198.51.100.9"}: ms(40),
		{"60.0.0.1", "198.51.100.9"}: ms(40),
	}
	stun, turn := fakeSTUN(f), startTurn(t, f)
	relays := []string{startRelay(t).url}
	key, code, _ := NewRoom()
	config := func(ip string) Config {
		r := f.router(ip, false)
		return Config{Relays: relays, STUN: stun, YggdrasilPeers: []string{}, NoLAN: true, Match: testMatch(t),
			Conn: f.conn("192.168.1.2", 47650, r), Turn: turn.url, turn: turn.dial(r)}
	}
	hc := config("60.0.0.1")
	host := start(t, func(ctx context.Context, c Config) error { return Host(ctx, key, forward(startServer(t)), c) }, hc)
	host.wait(t, "found", 20*time.Second)
	var games []*game
	for _, ip := range []string{"70.0.0.1", "80.0.0.1"} {
		c := config(ip)
		guest := start(t, func(ctx context.Context, c Config) error { return Join(ctx, code, c) }, c)
		guest.wait(t, "ready", 60*time.Second)
		games = append(games, newGame(t, c.Match))
	}
	a, b := games[0], games[1]
	// They play: they meet, and then measure the ways between them.
	deadline := time.Now().Add(60 * time.Second)
	var ping time.Duration
	for time.Now().Before(deadline) {
		ping = gamePing(t, a, b)
		if ping < 200*time.Millisecond {
			break
		}
	}
	t.Logf("guests: directly 300ms, by the host 320ms, by the relay 160ms: game ping %v", ping.Round(time.Millisecond))
	if ping < 155*time.Millisecond || ping > 190*time.Millisecond {
		t.Errorf("game ping %v, not about 160ms", ping)
	}
	if n := f.between("70.0.0.1", "198.51.100.9"); n == 0 {
		t.Error("nothing went by the relay")
	}
}
