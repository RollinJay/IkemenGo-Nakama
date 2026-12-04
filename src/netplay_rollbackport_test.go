package main

import (
	"net"
	"strings"
	"testing"
)

// peerAddrConn gives a pipe the other game's address, as a TCP connection
// would have.
type peerAddrConn struct {
	net.Conn
	remote net.Addr
}

func (c peerAddrConn) RemoteAddr() net.Addr { return c.remote }

// rollbackPortPair runs synchronizeNetplayConfig for a rollback session
// between a host and a guest that sees the host at hostIP, and returns both
// connections and errors.
func rollbackPortPair(t *testing.T, host, guest *System, hostIP, guestIP string) (*NetConnection, *NetConnection, error, error) {
	t.Helper()
	a, b := net.Pipe()
	t.Cleanup(func() { a.Close(); b.Close() })
	hc := &NetConnection{conn: peerAddrConn{a, &net.TCPAddr{IP: net.ParseIP(guestIP), Port: 50000}}, host: true, rollback: true}
	gc := &NetConnection{conn: peerAddrConn{b, &net.TCPAddr{IP: net.ParseIP(hostIP), Port: 7500}}, rollback: true}
	errs := make(chan error, 1)
	go func() {
		_, err := guest.synchronizeNetplayConfig(gc)
		if err != nil {
			b.Close()
		}
		errs <- err
	}()
	_, herr := host.synchronizeNetplayConfig(hc)
	if herr != nil {
		a.Close()
	}
	return hc, gc, herr, <-errs
}

// holdUDPPort binds a UDP port as another program would and returns it.
func holdUDPPort(t *testing.T) int {
	t.Helper()
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero, Port: 0})
	if err != nil {
		t.Skipf("cannot bind a UDP port: %v", err)
	}
	t.Cleanup(func() { conn.Close() })
	return conn.LocalAddr().(*net.UDPAddr).Port
}

// The host's rollback port is bound only when the match starts. When
// another program holds it, a host on the guest's PC agrees on another free
// port, and a remote guest is told before the match instead of the host
// failing at startup and the guest waiting for it.
func TestRollbackPortBusyOnHost(t *testing.T) {
	busy := holdUDPPort(t)

	host := rulesTestSystem(2, 99, 100, false)
	guest := rulesTestSystem(2, 99, 100, false)
	host.cfg.Netplay.Rollback.Port = busy
	guest.cfg.Netplay.Rollback.Port = busy // busy for the guest too
	hc, gc, herr, gerr := rollbackPortPair(t, host, guest, "127.0.0.1", "127.0.0.1")
	if herr != nil || gerr != nil {
		t.Fatalf("localhost sync: host %v, guest %v", herr, gerr)
	}
	if hc.rollbackLocalPort == busy || gc.rollbackLocalPort == busy || hc.rollbackLocalPort == gc.rollbackLocalPort {
		t.Errorf("localhost ports host %d guest %d, want two free ports other than %d",
			hc.rollbackLocalPort, gc.rollbackLocalPort, busy)
	}
	if hc.rollbackRemotePort != gc.rollbackLocalPort || gc.rollbackRemotePort != hc.rollbackLocalPort {
		t.Errorf("ports not agreed: host %d->%d, guest %d->%d",
			hc.rollbackLocalPort, hc.rollbackRemotePort, gc.rollbackLocalPort, gc.rollbackRemotePort)
	}
	endSessions(t, host, guest)

	host = rulesTestSystem(2, 99, 100, false)
	guest = rulesTestSystem(2, 99, 100, false)
	host.cfg.Netplay.Rollback.Port = busy
	guest.cfg.Netplay.Rollback.Port = 7550
	_, _, herr, gerr = rollbackPortPair(t, host, guest, "192.0.2.1", "192.0.2.2")
	if herr == nil || !strings.Contains(herr.Error(), "another program uses it") {
		t.Errorf("remote guest: host error %v, want the busy port named", herr)
	}
	// The guest is told why, rather than that the connection closed.
	if gerr == nil || !strings.Contains(gerr.Error(), "another program on the host's PC") {
		t.Errorf("remote guest: guest error %v, want the host's busy port named", gerr)
	}

	// A port out of range is reported as invalid, not as busy (nor moved
	// for a guest on this PC).
	for _, ip := range []string{"192.0.2.1", "127.0.0.1"} {
		host = rulesTestSystem(2, 99, 100, false)
		guest = rulesTestSystem(2, 99, 100, false)
		host.cfg.Netplay.Rollback.Port = 70000
		guest.cfg.Netplay.Rollback.Port = 7550
		_, _, herr, _ = rollbackPortPair(t, host, guest, ip, ip)
		if herr == nil || !strings.Contains(herr.Error(), "invalid local rollback UDP port 70000") {
			t.Errorf("guest at %s, port 70000: host error %v, want it called invalid", ip, herr)
		}
		endSessions(t, host, guest)
	}
}

// This game's Nakama P2P socket on the rollback port is used for the match
// (preMatchSetup) while the game is in a Nakama match; one left open after
// the match, or on another port, does not make the port free.
func TestRollbackPortBusyNakamaP2P(t *testing.T) {
	p2p, err := NewNakamaP2P("m", 0, func(P2PSignal) error { return nil })
	if err != nil {
		t.Skipf("cannot bind a UDP port: %v", err)
	}
	t.Cleanup(p2p.Close)
	port := p2p.LocalPort()
	other := holdUDPPort(t)

	s := &System{nakama: &NakamaClient{p2p: p2p}}
	nc := &NetConnection{}
	if !s.rollbackPortBusy(nc, port) {
		t.Errorf("P2P socket left open after the match: port %d not busy", port)
	}
	s.nakama.matchID = "m"
	if s.rollbackPortBusy(nc, port) {
		t.Errorf("P2P socket of the current match: port %d busy", port)
	}
	if !s.rollbackPortBusy(nc, other) {
		t.Errorf("P2P socket on port %d: port %d held by another program not busy", port, other)
	}
}

// A guest on the host's PC whose own port is busy takes another one; a
// free port is kept as before.
func TestRollbackPortBusyOnGuest(t *testing.T) {
	busy := holdUDPPort(t)
	// A port that was free a moment ago.
	freeConn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero, Port: 0})
	if err != nil {
		t.Skipf("cannot bind a UDP port: %v", err)
	}
	free := freeConn.LocalAddr().(*net.UDPAddr).Port
	freeConn.Close()

	host := rulesTestSystem(2, 99, 100, false)
	guest := rulesTestSystem(2, 99, 100, false)
	host.cfg.Netplay.Rollback.Port = free
	guest.cfg.Netplay.Rollback.Port = busy
	hc, gc, herr, gerr := rollbackPortPair(t, host, guest, "127.0.0.1", "127.0.0.1")
	if herr != nil || gerr != nil {
		t.Fatalf("sync: host %v, guest %v", herr, gerr)
	}
	if hc.rollbackLocalPort != free {
		t.Errorf("host moved off its free port %d to %d", free, hc.rollbackLocalPort)
	}
	if gc.rollbackLocalPort == busy || gc.rollbackLocalPort == free || hc.rollbackRemotePort != gc.rollbackLocalPort {
		t.Errorf("guest port %d (host sees %d), want a free port other than %d and %d",
			gc.rollbackLocalPort, hc.rollbackRemotePort, busy, free)
	}
	endSessions(t, host, guest)
}
