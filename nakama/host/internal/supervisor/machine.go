package supervisor

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"strconv"
	"time"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/caddy"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/ddns"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/privfile"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/relay"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/store"
)

// DuckDNSURLEnv names a fake DuckDNS endpoint for tests. In test mode (IKEMEN_HOST_TEST=1)
// the DuckDNS updates run only when it is set, so a test never contacts the real DuckDNS.
const DuckDNSURLEnv = "IKEMEN_HOST_DUCKDNS_URL"

// startRelay runs the UDP relay until ctx ends, restarting it with backoff if it fails.
func (s *Supervisor) startRelay(ctx context.Context, port int) {
	if err := store.CheckPort(port); err != nil {
		s.setMachine(Relay, Failed, err.Error())
		s.logf("", "relay: %v", err)
		return
	}
	secret, err := s.st.RelaySecret()
	if err != nil {
		s.setMachine(Relay, Failed, err.Error())
		s.logf("", "relay: %v", err)
		return
	}
	k := s.sinkFor("", Relay)
	s.hostWG.Add(1)
	go func() {
		defer s.hostWG.Done()
		backoff := minBackoff
		for ctx.Err() == nil {
			s.setMachine(Relay, Starting, "")
			r, err := relay.Start(port, secret)
			if err != nil {
				s.setMachine(Relay, Failed, err.Error())
				fmt.Fprintf(k, "udp relay: %v (again in %s)\n", err, backoff)
			} else {
				s.setMachine(Relay, Running, "")
				fmt.Fprintf(k, "udp relay: listening on UDP port %d\n", port)
				t := time.NewTicker(5 * time.Minute)
			serve:
				for {
					select {
					case <-ctx.Done():
						break serve
					case <-r.Done():
						break serve
					case <-t.C:
						st := r.Stats()
						fmt.Fprintf(k, "udp relay: sessions %d, joins %d, forwarded %d, dropped %d, refused %d\n",
							st.Sessions, st.Joins, st.Forwarded, st.Dropped, st.Refused)
					}
				}
				t.Stop()
				rerr := r.Close()
				if ctx.Err() != nil {
					fmt.Fprintf(k, "udp relay: stopped\n")
					s.setMachine(Relay, Stopped, "")
					return
				}
				s.setMachine(Relay, Failed, fmt.Sprint(rerr))
				fmt.Fprintf(k, "udp relay: stopped serving: %v (again in %s)\n", rerr, backoff)
				backoff = minBackoff
			}
			select {
			case <-ctx.Done():
			case <-time.After(backoff):
			}
			backoff = nextBackoff(backoff)
		}
		s.setMachine(Relay, Stopped, "")
	}()
}

// startDDNS runs the DuckDNS updates for the names in host.json when a token is stored.
func (s *Supervisor) startDDNS(ctx context.Context, host store.HostConfig) {
	if len(host.DuckDNS.Names) == 0 {
		return
	}
	token, err := s.st.DuckDNSToken()
	if err != nil {
		s.logf("", "duckdns: no token stored, so the names are not updated")
		return
	}
	u := &ddns.Updater{Names: host.DuckDNS.Names, Token: token, Log: s.sinkFor("", DDNS)}
	if store.TestMode() {
		u.URL = os.Getenv(DuckDNSURLEnv)
		if u.URL == "" {
			s.logf("", "duckdns: not contacted in test mode (set %s to a fake endpoint)", DuckDNSURLEnv)
			return
		}
	}
	s.hostWG.Add(1)
	go func() {
		defer s.hostWG.Done()
		s.setMachine(DDNS, Running, "")
		err := u.Run(ctx)
		if err != nil && ctx.Err() == nil {
			s.setMachine(DDNS, Failed, err.Error())
			s.logf("", "duckdns: %v", err)
			return
		}
		s.setMachine(DDNS, Stopped, "")
	}()
}

// caddyState is the running Caddy and the Caddyfile it was started with.
type caddyState struct {
	p       *proc
	file    []byte
	sites   map[string]bool // public hosts in the Caddyfile
	backoff time.Duration
	quit    chan struct{} // closed when this Caddy is stopped on purpose
	started time.Time
}

// caddyOptions builds the Caddyfile inputs from host.json and the servers: one site for every
// server this machine runs (not list-only ones) that has a public host and an API port.
func (s *Supervisor) caddyOptions() (caddy.Options, store.HostConfig, error) {
	host, err := s.st.LoadHost()
	if err != nil {
		return caddy.Options{}, host, err
	}
	o := caddy.Options{HTTPSPort: host.Caddy.HTTPSPort, HTTPPort: host.Caddy.HTTPPort,
		StorageDir: s.st.Path("caddy", "data"), ACME: host.Caddy.ACME, Email: host.Caddy.Email,
		TestMode: store.TestMode()}
	servers, err := s.st.Servers()
	if err != nil {
		return o, host, err
	}
	for _, c := range servers {
		if c.Role == store.RoleCreatorExternal || c.PublicHost == "" || c.Ports.NakamaAPI == 0 {
			continue
		}
		o.Sites = append(o.Sites, caddy.Site{ID: c.ID, Host: c.PublicHost, APIPort: c.Ports.NakamaAPI,
			PublicDir: s.st.Path("public", c.ID)})
	}
	return o, host, nil
}

// ReloadCaddy regenerates the Caddyfile and restarts Caddy when it changed or is not running.
// With no site to serve, Caddy is stopped (a list-only creator's machine never binds the HTTPS
// port).
func (s *Supervisor) ReloadCaddy() error {
	s.caddyMu.Lock()
	defer s.caddyMu.Unlock()
	o, host, err := s.caddyOptions()
	if err != nil {
		return err
	}
	if len(o.Sites) == 0 {
		s.stopCaddyLocked()
		return nil
	}
	for _, p := range []int{o.HTTPSPort, o.HTTPPort} {
		if err := store.CheckPort(p); err != nil {
			s.setMachine(Caddy, Failed, err.Error())
			return err
		}
	}
	file, err := caddy.Generate(o)
	if err != nil {
		s.setMachine(Caddy, Failed, err.Error())
		return err
	}
	if cs := s.caddyRun; cs != nil && cs.p != nil && !cs.p.exited() && bytes.Equal(cs.file, file) {
		return nil
	}
	for _, sub := range []string{"", "data", "xdg-data", "xdg-config", "xdg-cache"} {
		dir := s.st.Path("caddy", sub)
		if sub == "data" {
			if err := privfile.MkdirPrivate(dir); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
	}
	path := s.st.Path("caddy", "Caddyfile")
	if err := privfile.Write(path, file); err != nil {
		return err
	}
	exe := host.Programs["caddy"].Path
	if exe == "" {
		err := errors.New("Caddy is not installed (Programs)")
		s.setMachine(Caddy, Failed, err.Error())
		return err
	}
	token := ""
	if o.ACME == caddy.ACMEDNSDuckDNS && !o.TestMode {
		if token, err = s.st.DuckDNSToken(); err != nil {
			err = errors.New("the alternate-port path needs the DuckDNS token")
			s.setMachine(Caddy, Failed, err.Error())
			return err
		}
	}
	s.stopCaddyLocked()
	sites := map[string]bool{}
	for _, site := range o.Sites {
		sites[site.Host] = true
	}
	cs := &caddyState{file: file, sites: sites, backoff: minBackoff, quit: make(chan struct{})}
	s.caddyRun = cs
	return s.startCaddyLocked(cs, exe, path, token, o.HTTPSPort)
}

func (s *Supervisor) startCaddyLocked(cs *caddyState, exe, path, token string, port int) error {
	s.setMachine(Caddy, Starting, "")
	cmd := exec.Command(exe, caddy.Args(path)...)
	cmd.Env = caddy.Env(os.Environ(), s.st.Path("caddy"), token)
	cmd.Dir = s.st.Path("caddy")
	if err := checkFree(port); err != nil {
		s.setMachine(Caddy, Failed, err.Error())
		return fmt.Errorf("caddy: %w", err)
	}
	p, err := s.spawn("", Caddy, cmd, true)
	if err != nil {
		s.setMachine(Caddy, Failed, err.Error())
		return err
	}
	cs.p, cs.started = p, time.Now()
	if err := waitListening(port, 15*time.Second, p.done); err != nil {
		p.stop(10 * time.Second)
		s.setMachine(Caddy, Failed, err.Error())
		return fmt.Errorf("caddy: %w", err)
	}
	s.setMachine(Caddy, Running, "")
	s.logf("", "caddy: serving HTTPS on port %d", port)
	go s.watchCaddy(cs, exe, path, token, port)
	return nil
}

// watchCaddy restarts Caddy with backoff (5 s doubling to 5 min; back to 5 s after it ran for
// 10 min) when it exits on its own, until it is stopped on purpose.
func (s *Supervisor) watchCaddy(cs *caddyState, exe, path, token string, port int) {
	<-cs.p.done
	if cs.p.wasExpected() {
		return
	}
	if time.Since(cs.started) > recoverResetTime {
		cs.backoff = minBackoff
	}
	s.setMachine(Caddy, Failed, fmt.Sprintf("caddy exited: %v", cs.p.err))
	s.logf("", "caddy exited: %v", cs.p.err)
	for {
		s.logf("", "caddy: starting it again in %s", cs.backoff)
		select {
		case <-time.After(cs.backoff):
		case <-cs.quit:
			return
		}
		cs.backoff = nextBackoff(cs.backoff)
		s.caddyMu.Lock()
		s.mu.Lock()
		stopping := s.stopping
		s.mu.Unlock()
		if s.caddyRun != cs || stopping {
			s.caddyMu.Unlock()
			return
		}
		err := s.startCaddyLocked(cs, exe, path, token, port) // on success it watches the new process
		s.caddyMu.Unlock()
		if err == nil {
			return
		}
		s.logf("", "caddy: %v", err)
	}
}

func (s *Supervisor) stopCaddy() {
	s.caddyMu.Lock()
	defer s.caddyMu.Unlock()
	s.stopCaddyLocked()
}

func (s *Supervisor) stopCaddyLocked() {
	if cs := s.caddyRun; cs != nil {
		close(cs.quit)
		if cs.p != nil {
			cs.p.stop(10 * time.Second)
			<-cs.p.done
		}
	}
	s.caddyRun = nil
	s.setMachine(Caddy, Stopped, "")
}

// caddyHasSite reports whether the running Caddy serves host.
func (s *Supervisor) caddyHasSite(host string) bool {
	s.caddyMu.Lock()
	defer s.caddyMu.Unlock()
	cs := s.caddyRun
	return cs != nil && cs.p != nil && !cs.p.exited() && cs.sites[host]
}

// waitListening waits until something accepts TCP connections on 127.0.0.1:port.
func waitListening(port int, timeout time.Duration, exited <-chan struct{}) error {
	deadline := time.Now().Add(timeout)
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	for {
		c, err := net.DialTimeout("tcp", addr, time.Second)
		if err == nil {
			c.Close()
			return nil
		}
		select {
		case <-exited:
			return errors.New("it exited while starting (see the caddy log)")
		default:
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("nothing listens on port %d after %s", port, timeout)
		}
		time.Sleep(200 * time.Millisecond)
	}
}
