package store

import (
	"errors"
	"fmt"
	"net"
	"strconv"
)

// portSearch describes where FreeServerPorts and FreeCaddyPort look.
type portSearch struct {
	apiStart, apiStep int
	pgStart, pgStep   int
	caddyFirst        int // tried first
	caddyNext         int // then counting up from here
}

func defaultPortSearch() portSearch {
	if TestMode() {
		// The fixed test instances of spec §7: api 17350, 17450, ...; PostgreSQL 54399, 54398, ...
		return portSearch{apiStart: 17350, apiStep: 100, pgStart: 54399, pgStep: -1, caddyFirst: 18443, caddyNext: 18444}
	}
	return portSearch{apiStart: 7350, apiStep: 10, pgStart: 54330, pgStep: 1, caddyFirst: 8443, caddyNext: 8444}
}

const portTries = 200

// FreeServerPorts picks ports for a new server: the first Nakama API port from 7350 in steps of
// 10 whose whole block api-2..api+1 is free, and the first free PostgreSQL port from 54330.
// Ports of servers already in the store count as taken even while those servers are stopped.
// In test mode the search starts at the test ports (17350 step 100, 54399 down).
func (s *Store) FreeServerPorts() (api, pg int, err error) {
	taken, err := s.takenPorts()
	if err != nil {
		return 0, 0, err
	}
	return freeServerPorts(defaultPortSearch(), taken, portFree)
}

func (s *Store) takenPorts() (map[int]bool, error) {
	taken := map[int]bool{}
	servers, err := s.Servers()
	if err != nil {
		return nil, err
	}
	for _, c := range servers {
		if a := c.Ports.NakamaAPI; a != 0 {
			for p := a - 2; p <= a+1; p++ {
				taken[p] = true
			}
		}
		taken[c.Ports.NakamaConsole] = true
		taken[c.Ports.Postgres] = true
	}
	if h, err := s.LoadHost(); err == nil {
		for _, p := range []int{h.UIPort, h.InboxPort, h.Caddy.HTTPSPort, h.Caddy.HTTPPort, h.Relay.Port} {
			taken[p] = true
		}
	}
	return taken, nil
}

func freeServerPorts(ps portSearch, taken map[int]bool, free func(int) bool) (api, pg int, err error) {
	usable := func(p int) bool { return !taken[p] && CheckPort(p) == nil && free(p) }
	for i := 0; i < portTries && api == 0; i++ {
		a := ps.apiStart + i*ps.apiStep
		if a-2 < 1 || a+1 > 65535 {
			break
		}
		ok := true
		for p := a - 2; p <= a+1 && ok; p++ {
			ok = usable(p)
		}
		if ok {
			api = a
		}
	}
	for i := 0; i < portTries && pg == 0; i++ {
		p := ps.pgStart + i*ps.pgStep
		if p < 1 || p > 65535 {
			break
		}
		if p < api-2 || p > api+1 {
			if usable(p) {
				pg = p
			}
		}
	}
	if api == 0 || pg == 0 {
		return 0, 0, errors.New("store: no free ports found for a new server")
	}
	return api, pg, nil
}

// FreeCaddyPort returns 8443 if it is free, else the first free port from 8444 (18443 and
// 18444 up in test mode).
func FreeCaddyPort() (int, error) {
	return freeCaddyPort(defaultPortSearch(), portFree)
}

func freeCaddyPort(ps portSearch, free func(int) bool) (int, error) {
	if CheckPort(ps.caddyFirst) == nil && free(ps.caddyFirst) {
		return ps.caddyFirst, nil
	}
	for p := ps.caddyNext; p < ps.caddyNext+portTries && p <= 65535; p++ {
		if CheckPort(p) == nil && free(p) {
			return p, nil
		}
	}
	return 0, errors.New("store: no free port found for Caddy")
}

// portFree reports whether a TCP listener can bind port on both the loopback and the wildcard
// address (Windows lets a wildcard bind succeed while another program holds 127.0.0.1:port).
func portFree(port int) bool {
	for _, host := range []string{"127.0.0.1", ""} {
		l, err := net.Listen("tcp", net.JoinHostPort(host, strconv.Itoa(port)))
		if err != nil {
			return false
		}
		l.Close()
	}
	return true
}

// CheckInboxPort checks host.json's inbox_port, where the creator's join service listens on
// 127.0.0.1 behind Caddy: CheckPort, 1024 or above, never a port a server of this program
// uses by default (80, 443, 8080, 8443, 7348-7362: Caddy and the Nakama blocks), and not
// another port of host.json.
func CheckInboxPort(c HostConfig) error {
	p := c.InboxPort
	if err := CheckPort(p); err != nil {
		return err
	}
	if p < 1024 || p == 8080 || p == 8443 || (p >= 7348 && p <= 7362) {
		return fmt.Errorf("store: port %d cannot be the inbox port (choose 1024-65535, not 7348-7362, 8080 or 8443)", p)
	}
	for _, o := range []int{c.UIPort, c.Caddy.HTTPSPort, c.Caddy.HTTPPort, c.Relay.Port} {
		if o == p {
			return fmt.Errorf("store: the inbox port %d is already another port of this program", p)
		}
	}
	return nil
}
