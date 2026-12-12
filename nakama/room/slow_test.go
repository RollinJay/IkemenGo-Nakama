package room

import (
	"context"
	"testing"
	"time"
)

// Only the player on whose side the reason is hears that the connection is
// slower than it could be.
func TestWhoIsSlow(t *testing.T) {
	type player struct {
		hide, strict, blocked bool
		hears                 string
	}
	for name, tc := range map[string][2]player{ // the host and a guest
		"the guest hides":     {{}, {hide: true, hears: slowHide}},
		"the host hides":      {{hide: true, hears: slowHide}, {}},
		"both hide":           {{hide: true, hears: slowHide}, {hide: true, hears: slowHide}},
		"the guest's router":  {{}, {strict: true, hears: slowRouter}},
		"the host's router":   {{strict: true, hears: slowRouter}, {}},
		"the guest's network": {{}, {blocked: true, hears: slowBlocked}},
		"one each":            {{strict: true, hears: slowRouter}, {hide: true, hears: slowHide}},
		"nobody":              {},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFakeNet()
			node, stun := startNode(t), []string{fakeSTUNAt(f, 1), fakeSTUNAt(f, 2)}
			relays := []string{startRelay(t).url}
			key, code, _ := NewRoom()
			config := func(ip string, p player) Config {
				c := f.conn("192.168.1.2", 50000, f.router(ip, p.strict))
				if p.blocked {
					c.router.net = newFakeNet()
				}
				return Config{Relays: relays, STUN: stun, YggdrasilPeers: []string{node}, NoLAN: true, Hide: p.hide, Conn: c}
			}
			host := start(t, func(ctx context.Context, c Config) error { return Host(ctx, key, forward(startServer(t)), c) }, config("60.0.0.1", tc[0]))
			host.wait(t, "found", 20*time.Second)
			guest := start(t, func(ctx context.Context, c Config) error { return Join(ctx, code, c) }, config("70.0.0.1", tc[1]))
			guest.wait(t, "ready", 60*time.Second)
			until := time.Now().Add(slowPatience + 6*time.Second)
			for i, s := range []*side{host, guest} {
				who, heard := []string{"host", "guest"}[i], ""
				for time.Now().Before(until) || len(s.events) > 0 {
					select {
					case e := <-s.events:
						if e.Event == "slow" {
							heard += e.Cause
						}
					case <-time.After(50 * time.Millisecond):
					}
				}
				if heard != tc[i].hears {
					t.Errorf("the %s hears %q, not %q", who, heard, tc[i].hears)
				}
			}
		})
	}
}

// Of two guests too, who reach the host directly but not each other; and no
// longer once their match is over.
func TestWhichGuestIsSlow(t *testing.T) {
	t.Parallel()
	f := newFakeNet()
	stun := []string{fakeSTUNAt(f, 1), fakeSTUNAt(f, 2)}
	key, code, _ := NewRoom()
	host := start(t, func(ctx context.Context, c Config) error { return Host(ctx, key, forward(startServer(t)), c) },
		Config{Relays: []string{}, YggdrasilPeers: []string{}, NoLAN: true, Match: testMatch(t), Conn: f.conn("60.0.0.1", 47650, nil)})
	var sides []*side
	var games []*game
	for i, ip := range []string{"70.0.0.1", "80.0.0.1"} {
		m := testMatch(t)
		s := start(t, func(ctx context.Context, c Config) error { return Join(ctx, code+"@60.0.0.1", c) },
			Config{Relays: []string{}, YggdrasilPeers: []string{}, STUN: stun, NoLAN: true, Match: m, Conn: f.conn("192.168.1.2", 50000, f.router(ip, i == 1))})
		s.wait(t, "ready", 10*time.Second)
		host.wait(t, "guest", 5*time.Second)
		sides, games = append(sides, s), append(games, newGame(t, m))
	}
	for until := time.Now().Add(slowPatience + 6*time.Second); time.Now().Before(until); time.Sleep(100 * time.Millisecond) {
		games[0].send(games[1].at, "x")
		games[1].send(games[0].at, "x")
	}
	if e := sides[1].wait(t, "slow", time.Second); e.Cause != slowRouter {
		t.Errorf("%+v", e)
	}
	if e := sides[1].wait(t, "slow", meshUsed+5*time.Second); e.Cause != "" {
		t.Errorf("after the match: %+v", e)
	}
	for _, s := range []*side{host, sides[0]} {
		for len(s.events) > 0 {
			if e := <-s.events; e.Event == "slow" {
				t.Errorf("another heard %+v", e)
			}
		}
	}
}
