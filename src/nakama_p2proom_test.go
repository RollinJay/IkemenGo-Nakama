package main

import (
	"context"
	"encoding/binary"
	"fmt"
	"net"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeRoom is what nakama-room does with the players' datagrams
// (nakama/room's Match): player n has the address 10.77.0.n.
type fakeRoom struct {
	t     *testing.T
	mu    sync.Mutex
	conns map[byte]*net.UDPConn
	ports map[string]bool // the games' ports, as the room saw them
	n     int
}

func (f *fakeRoom) player(n byte) string {
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		f.t.Fatal(err)
	}
	f.t.Cleanup(func() { conn.Close() })
	f.mu.Lock()
	f.conns[n] = conn
	f.mu.Unlock()
	go func() {
		buf := make([]byte, 64<<10)
		for {
			k, from, err := conn.ReadFromUDP(buf)
			if err != nil {
				return
			}
			if k == 20 && binary.BigEndian.Uint32(buf[4:]) == stunMagicCookie {
				answer := append([]byte{1, 1, 0, 12}, buf[4:20]...)
				answer = append(answer, 0, 0x20, 0, 8, 0, 1)
				answer = binary.BigEndian.AppendUint16(answer, uint16(from.Port)^stunMagicCookie>>16)
				answer = binary.BigEndian.AppendUint32(answer, binary.BigEndian.Uint32([]byte{10, 77, 0, n})^stunMagicCookie)
				_, _ = conn.WriteToUDP(answer, from)
				continue
			}
			f.mu.Lock()
			f.n++
			to := f.conns[buf[3]]
			if buf[0] != 10 || buf[1] != 77 {
				f.t.Errorf("a datagram for %v", net.IP(buf[:4]))
				to = nil
			}
			f.mu.Unlock()
			if to == nil {
				continue
			}
			port := int(binary.BigEndian.Uint16(buf[4:]))
			copy(buf, []byte{10, 77, 0, n})
			binary.BigEndian.PutUint16(buf[4:], uint16(from.Port))
			_, _ = to.WriteToUDP(buf[:k], &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port})
		}
	}()
	return p2pRoomPrefix + conn.LocalAddr().String()
}

// In a friends' room the players only learn each other's addresses in it.
func TestP2PInARoom(t *testing.T) {
	f := &fakeRoom{t: t, conns: map[byte]*net.UDPConn{}}
	servers := []string{f.player(2), f.player(3)}
	var all [2]*NakamaP2P
	var mu sync.Mutex
	var said []string
	for i := range all {
		p, err := newNakamaP2PFor([]string{"stun.example:1", servers[i]}, "match", 0, func(s P2PSignal) error {
			mu.Lock()
			for _, c := range s.Candidates {
				said = append(said, c.Address)
			}
			other := all[1-i]
			mu.Unlock()
			if other != nil {
				go func() { _ = other.HandleSignal(s) }()
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(p.Close)
		p.SetPeer(fmt.Sprint("player", i), fmt.Sprint("player", 1-i))
		if at := p.UDPConn().LocalAddr().(*net.UDPAddr); !at.IP.IsLoopback() {
			t.Errorf("other computers can reach the game, at %v", at)
		}
		mu.Lock()
		all[i] = p
		mu.Unlock()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	for i, p := range all {
		if err := p.Start(ctx, []string{"stun.example:1", servers[i]}); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range all {
		if err := p.Wait(ctx); err != nil {
			t.Fatal(err)
		}
	}
	a, to, err := all[0].OpenGameplay()
	if err != nil {
		t.Fatal(err)
	}
	b, _, err := all[1].OpenGameplay()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(to.String(), "10.77.0.3:") || !strings.HasPrefix(all[1].RemoteAddr().String(), "10.77.0.2:") {
		t.Errorf("the players are at %v and %v", to, all[1].RemoteAddr())
	}
	if _, err := a.WriteTo([]byte("inputs"), to); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 100)
	_ = b.SetReadDeadline(time.Now().Add(5 * time.Second))
	if n, _, err := b.ReadFrom(buf); err != nil || string(buf[:n]) != "inputs" {
		t.Errorf("%q %v", buf[:n], err)
	}
	time.Sleep(time.Second)
	all[0].startRouterPort()
	all[0].startIPv6()
	mu.Lock()
	defer mu.Unlock()
	if len(said) == 0 {
		t.Error("no addresses")
	}
	for _, c := range append(said, all[0].LocalCandidates()[0].Address) {
		if !strings.HasPrefix(c, "10.77.0.") {
			t.Errorf("a player said it is at %s", c)
		}
	}
	if n := len(all[0].LocalCandidates()); n != 1 {
		t.Errorf("%d addresses", n)
	}
}

// Without its connection, a match in a room does not start.
func TestP2PRoomNotReady(t *testing.T) {
	for _, server := range []string{"room:", "room:192.0.2.1:3478", "room:127.0.0.1:0", "room:localhost:1"} {
		p, err := NewNakamaP2P("match", 0, func(s P2PSignal) error { t.Errorf("%+v", s); return nil })
		if err != nil {
			t.Fatal(err)
		}
		if err := p.Start(context.Background(), []string{"stun.example:1", server}); err == nil {
			t.Errorf("%s: it starts", server)
		}
		p.Close()
	}
}

// A player hears that the relay makes their matches slower only when the
// reason may be theirs.
func TestSlowCause(t *testing.T) {
	seen := []P2PCandidate{{Type: "host"}, {Type: "srflx"}}
	mapped := append([]P2PCandidate{{Type: "upnp"}}, seen...)
	cone, symmetric := &P2PNATInfo{Type: "cone"}, &P2PNATInfo{Type: "symmetric"}
	for _, tc := range []struct {
		nat  *P2PNATInfo
		c    []P2PCandidate
		want string
	}{
		{cone, seen, ""}, {nil, seen, ""}, {symmetric, seen, slowRouter}, {symmetric, mapped, ""}, {nil, seen[:1], slowBlocked}, {nil, nil, slowBlocked},
	} {
		if got := p2pFault(tc.nat, tc.c); got != tc.want {
			t.Errorf("%+v, %v: %q", tc.nat, tc.c, got)
		}
	}
	if p := (&NakamaP2P{}); p.SlowCause() != "" {
		t.Error("slow without a session")
	}
	for in, want := range map[string]string{"": "", "hide": "hide", "new": slowUnknown} {
		if got := slowCause(in); got != want {
			t.Errorf("%q: %q", in, got)
		}
	}
}
