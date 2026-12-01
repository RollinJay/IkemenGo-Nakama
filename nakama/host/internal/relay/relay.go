// Package relay runs the UDP relay of P2P sessions inside ikemen-host (spec §3.11): one relay
// for every server on this machine, on 0.0.0.0:<relay port>, sharing the relay secret with
// each server's Nakama (IKEMEN_UDP_RELAY_SECRET).
package relay

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"strconv"
	"sync"
	"time"

	udprelay "github.com/ikemen-engine/Ikemen-GO/nakama/udp-relay/relay"
)

// Config returns the relay settings of spec §3.11 for secret.
func Config(secret string) udprelay.Config {
	return udprelay.Config{
		Secret:           []byte(secret),
		Idle:             60 * time.Second,
		PacketsPerSecond: 500,
		BytesPerSecond:   256 * 1024,
		MaxSessions:      4096,
	}
}

// Relay is a running relay.
type Relay struct {
	conn *net.UDPConn
	srv  *udprelay.Server
	done chan struct{}
	err  error

	closeOnce sync.Once
}

// Start listens on 0.0.0.0:port (every address, IPv4 and IPv6 where the system allows) and
// serves until Close.
func Start(port int, secret string) (*Relay, error) {
	if port < 1 || port > 65535 {
		return nil, fmt.Errorf("relay: port %d out of range", port)
	}
	return Listen(":"+strconv.Itoa(port), secret)
}

// Listen is Start on an explicit address ("127.0.0.1:0" in tests).
func Listen(addr, secret string) (*Relay, error) {
	if len(secret) < 16 {
		return nil, errors.New("relay: the relay secret is too short")
	}
	ua, err := net.ResolveUDPAddr("udp", addr)
	if err != nil {
		return nil, fmt.Errorf("relay: %w", err)
	}
	conn, err := net.ListenUDP("udp", ua)
	if err != nil {
		return nil, fmt.Errorf("relay: %w", err)
	}
	srv, err := udprelay.New(conn, Config(secret))
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("relay: %w", err)
	}
	r := &Relay{conn: conn, srv: srv, done: make(chan struct{})}
	go func() {
		r.err = srv.Serve()
		close(r.done)
	}()
	return r, nil
}

// Addr is the address the relay listens on.
func (r *Relay) Addr() *net.UDPAddr { return r.conn.LocalAddr().(*net.UDPAddr) }

// Stats returns the relay's counters.
func (r *Relay) Stats() udprelay.Stats { return r.srv.Stats() }

// Done is closed when the relay stopped serving.
func (r *Relay) Done() <-chan struct{} { return r.done }

// Close stops the relay and waits for it.
func (r *Relay) Close() error {
	r.closeOnce.Do(func() { r.conn.Close() })
	<-r.done
	return r.err
}

// Run serves on port until ctx ends, logging a counters line to logw every statsEvery
// (0: never). It returns nil when ctx ends.
func Run(ctx context.Context, port int, secret string, logw io.Writer, statsEvery time.Duration) error {
	r, err := Start(port, secret)
	if err != nil {
		return err
	}
	lg := log.New(logw, "", 0)
	lg.Printf("udp relay: listening on %s", r.Addr())
	var tick <-chan time.Time
	if statsEvery > 0 {
		t := time.NewTicker(statsEvery)
		defer t.Stop()
		tick = t.C
	}
	for {
		select {
		case <-ctx.Done():
			r.Close()
			lg.Printf("udp relay: stopped")
			return nil
		case <-r.Done():
			return fmt.Errorf("relay: stopped serving: %v", r.err)
		case <-tick:
			st := r.Stats()
			lg.Printf("udp relay: sessions %d, joins %d, forwarded %d, dropped %d, refused %d",
				st.Sessions, st.Joins, st.Forwarded, st.Dropped, st.Refused)
		}
	}
}
