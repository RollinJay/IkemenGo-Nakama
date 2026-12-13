package room

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"net"
	"net/netip"
	"strconv"
	"sync"
	"time"
)

// A router gives the room's socket an address of its own choice on the
// internet. A STUN server (RFC 8489) says which, as it does for any video
// call: it sees that address, and not what it is for.

var defaultSTUN = []string{
	"stun.cloudflare.com:3478",
	"stun.l.google.com:19302", // when the first does not answer
}

const (
	stunCookie = 0x2112A442
	stunTries  = 3
	stunWait   = 500 * time.Millisecond
	stunFresh  = 15 * time.Second
)

type stunClient struct {
	servers []string
	send    func([]byte, *net.UDPAddr) error

	mu      sync.Mutex
	pending map[[12]byte]stunPending

	asking sync.Mutex
	asked  time.Time
	is     *net.UDPAddr
}

type stunPending struct {
	server string
	ch     chan *net.UDPAddr
}

func newSTUN(servers []string, send func([]byte, *net.UDPAddr) error) *stunClient {
	if servers == nil {
		servers = defaultSTUN
	}
	return &stunClient{servers: servers, send: send, pending: map[[12]byte]stunPending{}}
}

// isSTUN tells a STUN server's answer from WireGuard's packets.
func isSTUN(pkt []byte) bool {
	return len(pkt) >= 20 && pkt[0] == 1 && pkt[1] == 1 && binary.BigEndian.Uint32(pkt[4:]) == stunCookie
}

func (s *stunClient) handle(pkt []byte, from *net.UDPAddr) {
	tx := [12]byte(pkt[8:20])
	s.mu.Lock()
	p, ok := s.pending[tx]
	ok = ok && p.server == from.String()
	if ok {
		delete(s.pending, tx)
	}
	s.mu.Unlock()
	if !ok {
		return
	}
	for b := pkt[20:]; len(b) >= 4; {
		kind, n := binary.BigEndian.Uint16(b), int(binary.BigEndian.Uint16(b[2:]))
		b = b[4:]
		if n > len(b) {
			return
		}
		if kind == 0x0020 && n == 8 && b[1] == 1 { // XOR-MAPPED-ADDRESS, IPv4
			ip := make(net.IP, 4)
			binary.BigEndian.PutUint32(ip, binary.BigEndian.Uint32(b[4:])^stunCookie)
			p.ch <- &net.UDPAddr{IP: ip, Port: int(binary.BigEndian.Uint16(b[2:]) ^ stunCookie>>16)} // buffered, and sent once
			return
		}
		b = b[min(len(b), (n+3)&^3):]
	}
}

// address is this socket's on the internet, or nil when nobody tells.
func (s *stunClient) address(ctx context.Context) *net.UDPAddr {
	s.asking.Lock()
	defer s.asking.Unlock()
	if !s.asked.IsZero() && time.Since(s.asked) < stunFresh {
		return s.is
	}
	s.is = nil
	for _, server := range s.servers {
		if s.is = s.ask(ctx, server); s.is != nil || ctx.Err() != nil {
			break
		}
	}
	s.asked = time.Now()
	return s.is
}

func (s *stunClient) ask(ctx context.Context, server string) *net.UDPAddr {
	host, portText, err := net.SplitHostPort(server)
	if err != nil {
		return nil
	}
	port, _ := strconv.Atoi(portText)
	resolve, cancel := context.WithTimeout(ctx, 3*time.Second)
	ips, err := net.DefaultResolver.LookupNetIP(resolve, "ip4", host)
	cancel()
	if err != nil || len(ips) == 0 {
		return nil
	}
	to := net.UDPAddrFromAddrPort(netip.AddrPortFrom(ips[0].Unmap(), uint16(port)))
	to.IP = to.IP.To4()
	ch := make(chan *net.UDPAddr, stunTries)
	for range stunTries {
		var tx [12]byte
		_, _ = rand.Read(tx[:])
		pkt := binary.BigEndian.AppendUint32([]byte{0, 1, 0, 0}, stunCookie)
		pkt = append(pkt, tx[:]...)
		s.mu.Lock()
		s.pending[tx] = stunPending{to.String(), ch}
		s.mu.Unlock()
		defer func() {
			s.mu.Lock()
			delete(s.pending, tx)
			s.mu.Unlock()
		}()
		_ = s.send(pkt, to)
		t := time.NewTimer(stunWait)
		select {
		case a := <-ch:
			t.Stop()
			return a
		case <-t.C:
		case <-ctx.Done():
			t.Stop()
			return nil
		}
	}
	return nil
}
