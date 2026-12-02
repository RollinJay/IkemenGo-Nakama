package supervisor

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/caddy"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/ddns"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/privfile"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/programs"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/relay"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/store"
	udprelay "github.com/ikemen-engine/Ikemen-GO/nakama/udp-relay/relay"
)

// DuckDNSURLEnv names a fake DuckDNS endpoint for tests. In test mode (IKEMEN_HOST_TEST=1)
// the DuckDNS updates run only when it is set, so a test never contacts the real DuckDNS.
const DuckDNSURLEnv = "IKEMEN_HOST_DUCKDNS_URL"

// machRun is one running machine component (the relay or the DuckDNS updates): cancel ends
// it, done is closed once it has stopped, and key says which host.json settings it runs with.
type machRun struct {
	cancel context.CancelFunc
	done   chan struct{}
	key    string
}

func (m *machRun) stop() {
	if m != nil {
		m.cancel()
		<-m.done
	}
}

// ReloadMachine applies host.json's relay and DuckDNS settings while Run is active: the relay
// is started, moved to its new port or stopped, and the DuckDNS updates are started, restarted
// with the new names or token, or stopped. Parts whose settings did not change keep running.
// It does nothing when Run is not active (Run reads host.json when it starts).
func (s *Supervisor) ReloadMachine() error {
	s.mu.Lock()
	ctx, live := s.runCtx, s.running && !s.stopping
	s.mu.Unlock()
	if !live || ctx == nil {
		return nil
	}
	host, err := s.st.LoadHost()
	if err != nil {
		return err
	}
	s.refreshSecrets() // a new DuckDNS token is redacted from now on
	s.machMu.Lock()
	defer s.machMu.Unlock()
	if s.machClosed {
		return nil
	}
	s.applyRelay(ctx, host)
	s.applyDDNS(ctx, host)
	return nil
}

// applyRelay makes the running relay match host (machMu held).
func (s *Supervisor) applyRelay(parent context.Context, host store.HostConfig) {
	key := ""
	if host.Relay.Enabled {
		key = strconv.Itoa(host.Relay.Port)
	}
	if s.relayRun != nil && s.relayRun.key == key {
		return
	}
	if s.relayRun != nil {
		s.relayRun.stop()
		s.relayRun = nil
		s.setMachine(Relay, Stopped, "")
	}
	if key == "" {
		return
	}
	ctx, cancel := context.WithCancel(parent)
	run := &machRun{cancel: cancel, done: make(chan struct{}), key: key}
	s.relayRun = run
	s.startRelay(ctx, host.Relay.Port, run.done)
}

// applyDDNS makes the running DuckDNS updates match host (machMu held).
func (s *Supervisor) applyDDNS(parent context.Context, host store.HostConfig) {
	key := ""
	if len(host.DuckDNS.Names) > 0 {
		token, _ := s.st.DuckDNSToken()
		sum := sha256.Sum256([]byte(token))
		key = strings.Join(host.DuckDNS.Names, ",") + "|" + hex.EncodeToString(sum[:]) + "|" + os.Getenv(DuckDNSURLEnv)
	}
	if s.ddnsRun != nil && s.ddnsRun.key == key {
		return
	}
	if s.ddnsRun != nil {
		s.ddnsRun.stop()
		s.ddnsRun = nil
		s.setMachine(DDNS, Stopped, "")
	}
	if key == "" {
		return
	}
	ctx, cancel := context.WithCancel(parent)
	run := &machRun{cancel: cancel, done: make(chan struct{}), key: key}
	s.ddnsRun = run
	s.startDDNS(ctx, host, run.done)
}

// stopMachineParts stops the relay and the DuckDNS updates for good (the end of Run).
func (s *Supervisor) stopMachineParts() {
	s.machMu.Lock()
	defer s.machMu.Unlock()
	s.machClosed = true
	s.relayRun.stop()
	s.ddnsRun.stop()
	s.relayRun, s.ddnsRun = nil, nil
}

// startRelay runs the UDP relay until ctx ends, restarting it with backoff if it fails. done
// is closed when it has stopped (or did not start).
func (s *Supervisor) startRelay(ctx context.Context, port int, done chan struct{}) {
	if err := store.CheckPort(port); err != nil {
		s.setMachine(Relay, Failed, err.Error())
		s.logf("", "relay: %v", err)
		close(done)
		return
	}
	secret, err := s.st.RelaySecret()
	if err != nil {
		s.setMachine(Relay, Failed, err.Error())
		s.logf("", "relay: %v", err)
		close(done)
		return
	}
	k := s.sinkFor("", Relay)
	s.hostWG.Add(1)
	go func() {
		defer s.hostWG.Done()
		defer close(done)
		backoff := minBackoff
		for ctx.Err() == nil {
			s.setMachine(Relay, Starting, "")
			r, err := relayStart(port, secret)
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

// relayConn is a running UDP relay.
type relayConn interface {
	Stats() udprelay.Stats
	Done() <-chan struct{}
	Close() error
}

// relayStart starts the UDP relay on port (tests replace it, so they bind nothing).
var relayStart = func(port int, secret string) (relayConn, error) {
	r, err := relay.Start(port, secret)
	if err != nil {
		return nil, err
	}
	return r, nil
}

// ddnsClient is the DuckDNS updates' HTTP client (nil: ddns's own); tests replace it.
var ddnsClient *http.Client

// startDDNS runs the DuckDNS updates for the names in host.json when a token is stored. done
// is closed when they have stopped (or did not start).
func (s *Supervisor) startDDNS(ctx context.Context, host store.HostConfig, done chan struct{}) {
	if len(host.DuckDNS.Names) == 0 {
		close(done)
		return
	}
	token, err := s.st.DuckDNSToken()
	if err != nil {
		s.logf("", "duckdns: no token stored, so the names are not updated")
		close(done)
		return
	}
	u := &ddns.Updater{Names: host.DuckDNS.Names, Token: token, Log: s.sinkFor("", DDNS), Client: ddnsClient}
	if store.TestMode() {
		u.URL = os.Getenv(DuckDNSURLEnv)
		if u.URL == "" {
			s.logf("", "duckdns: not contacted in test mode (set %s to a fake endpoint)", DuckDNSURLEnv)
			close(done)
			return
		}
	}
	s.hostWG.Add(1)
	go func() {
		defer s.hostWG.Done()
		defer close(done)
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

// NoDuckDNSCaddy says why the alternate-port path cannot run with the installed Caddy.
const NoDuckDNSCaddy = "the alternate port needs Caddy with the DuckDNS add-on, and the installed Caddy does not have it. " +
	"Install that Caddy build with: ikemen-host programs use caddy <path to it>, or turn the alternate port off on the Public name page"

// caddyHasDuckDNS reports whether the Caddy at exe has the DuckDNS module (tests replace it).
var caddyHasDuckDNS = func(exe string) (bool, error) {
	return programs.CaddyHasModule(exe, programs.DuckDNSModule)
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
	listServer := creatorListServer(s.st)
	for _, c := range servers {
		if c.Role == store.RoleCreatorExternal || c.PublicHost == "" || c.Ports.NakamaAPI == 0 {
			continue
		}
		site := caddy.Site{ID: c.ID, Host: c.PublicHost, APIPort: c.Ports.NakamaAPI, PublicDir: s.st.Path("public", c.ID)}
		// The site that serves the creator's list also takes the host code requests.
		if c.Role == store.RoleCreator && c.ID == listServer && store.CheckInboxPort(host) == nil {
			site.InboxPort = host.InboxPort
		}
		o.Sites = append(o.Sites, site)
	}
	return o, host, nil
}

// creatorListServer is the creator's default server (creator/list.json default_server), whose
// site serves the list; "" when there is none. The supervisor reads only this field (package
// creator imports the supervisor, not the other way round).
func creatorListServer(st *store.Store) string {
	b, err := os.ReadFile(st.Path("creator", "list.json"))
	if err != nil {
		return ""
	}
	var ls struct {
		DefaultServer string `json:"default_server"`
	}
	if json.Unmarshal(b, &ls) != nil {
		return ""
	}
	return ls.DefaultServer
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
	if o.ACME == caddy.ACMEDNSDuckDNS && !o.TestMode {
		// Stock Caddy refuses a Caddyfile with `dns duckdns`, and with it every site on this
		// machine: say so instead of starting a Caddy that cannot load its file.
		if ok, err := caddyHasDuckDNS(host.Programs["caddy"].Path); err != nil || !ok {
			err := errors.New(NoDuckDNSCaddy)
			s.setMachine(Caddy, Failed, err.Error())
			return err
		}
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
