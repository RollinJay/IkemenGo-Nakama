package room

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/netip"
	"testing"
	"time"
)

// What a guest can reach in the room's network: the game server, and
// nothing else of the host's computer, its network or the other guests.
func TestGuestsReachTheServerOnly(t *testing.T) {
	t.Parallel()
	f := newFakeNet()
	srv := startServer(t)
	// Another program of the host's computer, on every address it has.
	secret, err := net.Listen("tcp", ":0")
	if err != nil {
		t.Fatal(err)
	}
	defer secret.Close()
	reached := make(chan string, 10)
	go func() {
		for {
			c, err := secret.Accept()
			if err != nil {
				return
			}
			reached <- c.RemoteAddr().String()
			c.Close()
		}
	}()
	port := secret.Addr().(*net.TCPAddr).Port

	key, code, _ := NewRoom()
	start(t, func(ctx context.Context, c Config) error { return Host(ctx, key, forward(srv), c) },
		Config{Relays: []string{}, YggdrasilPeers: []string{}, NoLAN: true, Conn: f.conn("60.0.0.1", 47650, nil), Info: json.RawMessage(`{}`)})

	plain, _, _ := ParseCode(code)
	keys, _ := deriveKeys(plain)
	var links []*link
	for i := range 2 {
		conn := f.conn("60.0.0.2", 50000+i, nil)
		e, err := newEndpoint(conn, keys)
		if err != nil {
			t.Fatal(err)
		}
		defer e.close()
		hellos := make(chan heardHello, 16)
		e.onHello = func(h heardHello) {
			select {
			case hellos <- h:
			default:
			}
		}
		go e.run()
		hosts := newTargets()
		hosts.add(&net.UDPAddr{IP: net.IPv4(60, 0, 0, 1).To4(), Port: 47650}, true)
		l, err := guestConnect(t.Context(), e, &Config{NoLAN: true}, newSlowness(&Config{}), plain, hosts, hellos)
		if err != nil || l == nil {
			t.Fatal("no connection", err)
		}
		defer l.t.close()
		links = append(links, l)
	}
	guest, other := links[0], links[1]
	otherServer, err := other.t.net.listenTCP(netip.MustParseAddrPort("0.0.0.0:80"))
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			c, err := otherServer.Accept()
			if err != nil {
				return
			}
			reached <- "guest from " + c.RemoteAddr().String()
			c.Close()
		}
	}()

	dial := func(a string) error {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		c, err := guest.t.net.dialTCP(ctx, netip.MustParseAddrPort(a))
		if err == nil {
			c.Close()
		}
		return err
	}
	if err := dial(fmt.Sprintf("%s:%d", hostIP, serverPort)); err != nil {
		t.Fatalf("the server itself: %v", err)
	}
	ips := []string{hostIP.String(), "127.0.0.1", "192.168.1.1", "10.77.0.3", "10.77.0.2", "8.8.8.8"}
	if addrs, _ := net.InterfaceAddrs(); len(addrs) > 0 {
		for _, a := range addrs {
			if n, ok := a.(*net.IPNet); ok && n.IP.To4() != nil {
				ips = append(ips, n.IP.String())
			}
		}
	}
	done := make(chan string, 100)
	n := 0
	for _, ip := range ips {
		for _, p := range []int{port, 22, 80, 443, srv.Listener.Addr().(*net.TCPAddr).Port} {
			if ip == hostIP.String() && p == serverPort {
				continue
			}
			n++
			go func() {
				a := fmt.Sprintf("%s:%d", ip, p)
				if dial(a) == nil {
					done <- a
					return
				}
				done <- ""
			}()
		}
	}
	for range n {
		if a := <-done; a != "" {
			t.Errorf("a guest reached %s", a)
		}
	}
	select {
	case r := <-reached:
		t.Errorf("something else was reached by %s", r)
	default:
	}
}
