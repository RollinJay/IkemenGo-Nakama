package main

import (
	"fmt"
	"testing"
)

// A peer's signal chooses where a session sends its hellos: candidates that
// cannot be the peer (unspecified, multicast, broadcast, bad ports) are
// dropped, and at most p2pMaxRemoteCandidates are kept.
func TestP2PUsableCandidates(t *testing.T) {
	in := []P2PCandidate{
		{Type: "srflx", Address: "203.0.113.5", Port: 40000},
		{Type: "host", Address: "192.168.1.20", Port: 7500},
		{Type: "host", Address: "127.0.0.1", Port: 7500}, // two games on one machine
		{Type: "host6", Address: "2001:db8::1", Port: 7500},
		{Type: "host", Address: "0.0.0.0", Port: 7500},
		{Type: "host6", Address: "::", Port: 7500},
		{Type: "host", Address: "224.0.0.251", Port: 5353},
		{Type: "host6", Address: "ff02::1", Port: 7500},
		{Type: "host", Address: "255.255.255.255", Port: 7500},
		{Type: "host", Address: "192.168.1.21", Port: 0},
		{Type: "host", Address: "192.168.1.22", Port: 70000},
		{Type: "host", Address: "not an address", Port: 7500},
	}
	got := p2pUsableCandidates(in)
	if len(got) != 4 {
		t.Fatalf("kept %v, want the first 4", got)
	}
	for i := range got {
		if got[i] != in[i] {
			t.Fatalf("kept %v, want %v", got[i], in[i])
		}
	}
	var many []P2PCandidate
	for i := 0; i < 200; i++ {
		many = append(many, P2PCandidate{Type: "host", Address: fmt.Sprintf("10.0.%d.%d", i/250, i%250+1), Port: 7500})
	}
	if n := len(p2pUsableCandidates(many)); n != p2pMaxRemoteCandidates {
		t.Fatalf("kept %d candidates, want %d", n, p2pMaxRemoteCandidates)
	}
}

// Predicted ports are sprayed only at the NAT of one of the peer's
// server-reflexive candidates, and never on watch links.
func TestP2PPeerNATMustBeACandidate(t *testing.T) {
	remote := []P2PCandidate{{Type: "srflx", Address: "203.0.113.5", Port: 40000}, {Type: "host", Address: "192.168.1.20", Port: 7500}}
	if !p2pNATMatchesCandidates(&P2PNATInfo{Type: "symmetric", IP: "203.0.113.5", Port: 40001}, remote) {
		t.Error("the peer's own NAT refused")
	}
	for _, ip := range []string{"198.51.100.9", "192.168.1.20", "255.255.255.255", "bad"} {
		if p2pNATMatchesCandidates(&P2PNATInfo{Type: "symmetric", IP: ip, Port: 40001}, remote) {
			t.Errorf("NAT at %s accepted", ip)
		}
	}

	signalFrom := func(p *NakamaP2P, nat *P2PNATInfo, cands []P2PCandidate) P2PSignal {
		other, err := NewNakamaP2P(p.matchID, 0, func(P2PSignal) error { return nil })
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(other.Close)
		other.SetPurpose(p.purpose)
		s := other.localSignal()
		s.Candidates, s.NAT = cands, nat
		return s
	}
	for _, c := range []struct {
		purpose string
		nat     string
		want    bool
	}{{"", "203.0.113.5", true}, {"", "198.51.100.9", false}, {p2pPurposeWatch, "203.0.113.5", false}} {
		p, err := NewNakamaP2P("nat-match", 0, func(P2PSignal) error { return nil })
		if err != nil {
			t.Fatal(err)
		}
		p.SetPurpose(c.purpose)
		bad := append([]P2PCandidate{{Type: "host", Address: "224.0.0.1", Port: 9}}, remote...)
		if err := p.HandleSignal(signalFrom(p, &P2PNATInfo{Type: "symmetric", IP: c.nat, Port: 40001}, bad)); err != nil {
			t.Fatal(err)
		}
		p.mu.Lock()
		gotNAT, gotRemote := p.peerNAT != nil, append([]P2PCandidate(nil), p.remote...)
		p.mu.Unlock()
		p.Close()
		if gotNAT != c.want {
			t.Errorf("purpose %q NAT %s: kept %v, want %v", c.purpose, c.nat, gotNAT, c.want)
		}
		if len(gotRemote) != len(remote) {
			t.Errorf("remote candidates %v, want %v", gotRemote, remote)
		}
	}
}
