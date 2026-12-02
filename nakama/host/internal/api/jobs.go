package api

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/creator"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/netcheck"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/probe"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/publicinfo"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/regional"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/store"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/supervisor"
)

// EnsureJobs adds the jobs each server's role needs to the running supervisor (spec §2.4.3):
// the publisher and the host poller once there is a creator (or list-only creator) server,
// InfoJob for every server, MirrorJob for every regional server, and the UPnP job (idle while
// UPnP is off). It is idempotent: setup steps call it again after adding a server.
func (s *Server) EnsureJobs() {
	if !s.cfg.Live || s.cfg.Sup == nil {
		return
	}
	servers, err := s.st.Servers()
	if err != nil {
		s.logf("jobs: %v", err)
		return
	}
	hasCreator := false
	for _, c := range servers {
		switch c.Role {
		case store.RoleCreator, store.RoleCreatorExternal:
			hasCreator = true
			s.addJob("info:"+c.ID, publicinfo.InfoJob(s.st, c.ID))
		case store.RoleRegional:
			s.addJob("info:"+c.ID, publicinfo.InfoJob(s.st, c.ID))
			s.addJob("mirror:"+c.ID, regional.MirrorJob(s.st, c.ID, s.restarter()))
		}
	}
	if hasCreator {
		s.addJob("publisher", creator.PublisherJob(s.st))
		s.addJob("poll", creator.PollJob(s.st, lazyProber{s}))
	}
	s.addJob("upnp", s.upnp)
	s.addJob("update-check", updateJob{s})
}

func (s *Server) addJob(key string, j supervisor.Job) {
	s.jobsMu.Lock()
	defer s.jobsMu.Unlock()
	if s.jobs[key] {
		return
	}
	s.jobs[key] = true
	s.cfg.Sup.AddJob(j)
}

// Watch follows the supervisor's status events until ctx ends: each time a server's Nakama
// starts running, its signed info.json is written at once (InfoJob alone would wait for its
// next minute tick, and a creator's approval check may come sooner). The program runs it next
// to the supervisor.
func (s *Server) Watch(ctx context.Context) {
	if !s.cfg.Live || s.cfg.Sup == nil {
		return
	}
	ch, stop := s.cfg.Sup.Subscribe()
	defer stop()
	running := map[string]bool{}
	for {
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-ch:
			if !ok {
				return
			}
			if ev.Type != supervisor.EventStatus || ev.Status == nil || ev.Status.ID == "" {
				continue
			}
			id := ev.Status.ID
			now := ev.Status.Components[supervisor.Nakama] == supervisor.Running
			if now && !running[id] {
				if _, err := publicinfo.WriteInfo(s.st, id); err != nil {
					s.logf("info %s: %v", id, err)
				}
			}
			running[id] = now
		}
	}
}

// lazyProber builds its client at each check, so a client that depends on files written later
// (a test CA in test mode) sees them.
type lazyProber struct{ s *Server }

func (p lazyProber) Check(ctx context.Context, host string, port int, serverKey string, hostKey ed25519.PublicKey) (probe.ProbeResult, error) {
	return p.s.prober().Check(ctx, host, port, serverKey, hostKey)
}

// restarter is the Restarter the regional flows get: it puts a downloaded modules bundle where
// the supervisor deploys it from, then restarts the server when the supervisor runs (otherwise
// the new settings apply at its next start).
type restarter struct{ s *Server }

func (s *Server) restarter() regional.Restarter { return restarter{s} }

func (r restarter) RestartServer(ctx context.Context, id string) error {
	if err := SyncBundle(r.s.st, id); err != nil {
		return err
	}
	if !r.s.cfg.Live || r.s.cfg.Sup == nil {
		return nil
	}
	return r.s.cfg.Sup.RestartServer(ctx, id)
}

// SyncBundle copies a regional server's modules bundle from where the regional flows keep it
// (<root>/bundles/<hex>.tar.gz) to where the supervisor deploys it from
// (servers/<id>/bundles/<hex>.tar.gz). Servers that do not run a bundle are left alone.
func SyncBundle(st *store.Store, id string) error {
	c, err := st.LoadServer(id)
	if err != nil {
		return err
	}
	hexSum, ok := strings.CutPrefix(c.ModulesSource, "bundle:")
	if !ok {
		return nil
	}
	if !publicinfo.ValidBundleHex(hexSum) {
		return fmt.Errorf("modules source %q is not a bundle name", c.ModulesSource)
	}
	dst := supervisor.ModulesBundlePath(st, id, hexSum)
	if fileExists(dst) {
		return nil
	}
	src := publicinfo.BundlePath(st, hexSum)
	in, err := os.Open(src)
	if err != nil {
		return fmt.Errorf("modules bundle: %w", err)
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".bundle-*")
	if err != nil {
		return err
	}
	_, err = io.Copy(tmp, in)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), dst)
	}
	if err != nil {
		os.Remove(tmp.Name())
	}
	return err
}

// SyncBundles runs SyncBundle for every server (before the supervisor starts them).
func SyncBundles(st *store.Store) error {
	servers, err := st.Servers()
	if err != nil {
		return err
	}
	var errs []error
	for _, c := range servers {
		if err := SyncBundle(st, c.ID); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", c.ID, err))
		}
	}
	return errors.Join(errs...)
}

// upnpJob runs netcheck.PortMapper while host.json has UPnP on (spec §5.5), and rebuilds it
// when the setting or the ports change.
type upnpJob struct {
	s    *Server
	wake chan struct{}

	mu     sync.Mutex
	mapper *netcheck.PortMapper
}

func newUPnPJob(s *Server) *upnpJob { return &upnpJob{s: s, wake: make(chan struct{}, 1)} }

// Name implements supervisor.Job.
func (u *upnpJob) Name() string { return "upnp" }

func (u *upnpJob) poke() {
	select {
	case u.wake <- struct{}{}:
	default:
	}
}

func (u *upnpJob) status() []netcheck.MapStatus {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.mapper == nil {
		return nil
	}
	return u.mapper.Status()
}

func (u *upnpJob) setMapper(m *netcheck.PortMapper) {
	u.mu.Lock()
	u.mapper = m
	u.mu.Unlock()
}

// Run implements supervisor.Job.
func (u *upnpJob) Run(ctx context.Context) error {
	for {
		host, err := u.s.st.LoadHost()
		reqs := u.s.portRequests(host)
		if err != nil || !host.UPnP || len(reqs) == 0 {
			u.setMapper(nil)
			select {
			case <-ctx.Done():
				return nil
			case <-u.wake:
				continue
			}
		}
		m := &netcheck.PortMapper{Requests: reqs}
		u.setMapper(m)
		mctx, cancel := context.WithCancel(ctx)
		done := make(chan error, 1)
		go func() { done <- m.Run(mctx) }()
		select {
		case <-ctx.Done():
			cancel()
			<-done
			return nil
		case <-u.wake:
			cancel()
			<-done
		case err := <-done:
			cancel()
			if ctx.Err() != nil {
				return nil
			}
			if err != nil {
				return err
			}
			select {
			case <-ctx.Done():
				return nil
			case <-u.wake:
			case <-time.After(time.Minute):
			}
		}
	}
}

// portRequests are the automatic forwards this machine needs: TCP from each public port to
// Caddy, and UDP for the relay when it is on (spec §5.1, §5.5).
func (s *Server) portRequests(host store.HostConfig) []netcheck.PortRequest {
	servers, err := s.st.Servers()
	if err != nil {
		return nil
	}
	var out []netcheck.PortRequest
	seen := map[int]bool{}
	for _, c := range servers {
		if c.Role == store.RoleCreatorExternal || c.PublicHost == "" {
			continue
		}
		ext := c.PublicPort
		if ext == 0 {
			ext = 443
		}
		if seen[ext] {
			continue
		}
		seen[ext] = true
		out = append(out, netcheck.PortRequest{Protocol: "tcp", ExternalPort: ext, InternalPort: host.Caddy.HTTPSPort})
	}
	if len(out) > 0 && host.Relay.Enabled {
		out = append(out, netcheck.PortRequest{Protocol: "udp", ExternalPort: host.Relay.Port, InternalPort: host.Relay.Port})
	}
	return out
}
