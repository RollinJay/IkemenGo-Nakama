// Package supervisor is the long-running part of ikemen-host (spec §2.4.2): it runs each
// server's PostgreSQL and Nakama, the machine's Caddy, UDP relay and DuckDNS updates, and the
// jobs other packages add (list publishing, mirroring, polling), and it is the only writer of
// the logs, which it redacts.
package supervisor

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"time"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/caddy"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/store"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/wakelock"
)

// Component is a part of a server, or of the machine.
type Component string

// Components. Postgres and Nakama belong to one server; Caddy, Relay and DDNS serve the whole
// machine; SupervisorLog names the supervisor's own log.
const (
	Postgres      Component = "postgres"
	Nakama        Component = "nakama"
	Caddy         Component = "caddy"
	Relay         Component = "relay"
	DDNS          Component = "ddns"
	SupervisorLog Component = "supervisor"
)

// State is a component's state.
type State string

// States.
const (
	Stopped  State = "stopped"
	Starting State = "starting"
	Running  State = "running"
	Failed   State = "failed"
)

// ServerStatus is one server's state. Components holds the server's postgres and nakama and
// the machine's caddy, relay and ddns.
type ServerStatus struct {
	ID           string
	Components   map[Component]State
	LastError    string
	Started      time.Time // when it last reached running (zero when not running)
	CertExpiry   time.Time
	CertObtained bool // Caddy holds a certificate for the public host from an ACME CA
	// KeptAwake reports the wake lock (§4.7); WakeLockError says why it could not be held.
	KeptAwake     bool
	WakeLockError string
}

// Job is long-running work the supervisor keeps going (T4's publisher, poller, mirror...).
type Job interface {
	Name() string
	Run(ctx context.Context) error // long-running; restarted with backoff 5s..5min on error/return
}

// Event types.
const (
	EventStatus = "status" // a server's or the machine's state changed (Status set)
	EventLog    = "log"    // one redacted log line
	EventJob    = "job"    // a job stopped (Error set when it failed) or was restarted
)

// Event is a status change, a log line or a job result, for the UI's server-sent events.
type Event struct {
	Type      string        `json:"type"`
	Time      time.Time     `json:"time"`
	Server    string        `json:"server,omitempty"`
	Component Component     `json:"component,omitempty"`
	Line      string        `json:"line,omitempty"`
	Status    *ServerStatus `json:"status,omitempty"`
	Job       string        `json:"job,omitempty"`
	Error     string        `json:"error,omitempty"`
}

// Backoff of restarted jobs, servers and Caddy.
const (
	MinBackoff = 5 * time.Second
	MaxBackoff = 5 * time.Minute
)

// The backoff in use (tests shorten it).
var minBackoff, maxBackoff = MinBackoff, MaxBackoff

// Supervisor runs everything on one data root.
type Supervisor struct {
	st   *store.Store
	logw io.Writer

	red   Redactor
	logMu sync.Mutex
	sinks map[string]*sink

	mu       sync.Mutex
	running  bool
	stopping bool
	runCtx   context.Context
	jobs     []Job
	jobWG    sync.WaitGroup
	servers  map[string]*server
	machine  map[Component]State
	machErr  map[Component]string
	subs     map[int]chan Event
	nextSub  int
	hostWG   sync.WaitGroup // relay and DuckDNS goroutines
	// machMu guards the running relay and DuckDNS updates (ReloadMachine changes them).
	machMu     sync.Mutex
	machClosed bool // Run has ended: ReloadMachine starts nothing
	relayRun   *machRun
	ddnsRun    *machRun
	startWG    sync.WaitGroup // Run's start of the enabled servers
	caddyMu    sync.Mutex     // serializes ReloadCaddy and Caddy restarts
	caddyRun   *caddyState

	hookMu    sync.Mutex
	onStarted func(id string) error
}

// New returns a supervisor for st. logw (the terminal, or nil) also receives the
// supervisor's own log lines, redacted.
func New(st *store.Store, logw io.Writer) *Supervisor {
	s := &Supervisor{
		st:      st,
		logw:    logw,
		sinks:   map[string]*sink{},
		servers: map[string]*server{},
		machine: map[Component]State{Caddy: Stopped, Relay: Stopped, DDNS: Stopped},
		machErr: map[Component]string{},
		subs:    map[int]chan Event{},
	}
	s.refreshSecrets()
	return s
}

// logf writes a line to the supervisor's log (and the terminal), prefixed with the server id.
func (s *Supervisor) logf(id, format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	if id != "" {
		msg = "[" + id + "] " + msg
	}
	s.sinkFor("", SupervisorLog).Write([]byte(msg + "\n"))
}

// Logf writes a line to supervisor.log (and the terminal), prefixed with the server id when id
// is not empty, so code outside the supervisor (the host's flows) logs to the same place. Like
// every supervisor line it passes through the redactor before it is written.
func (s *Supervisor) Logf(id, format string, args ...any) { s.logf(id, format, args...) }

// OnServerStarted sets f to run each time a server's Nakama passes its healthcheck (the
// host uses it to write the server's signed info.json with publicinfo.WriteInfo). f runs on
// its own goroutine, after the start has finished, so it may call back into the supervisor;
// its error is logged. A nil f removes the hook.
func (s *Supervisor) OnServerStarted(f func(id string) error) {
	s.hookMu.Lock()
	s.onStarted = f
	s.hookMu.Unlock()
}

// serverStarted runs the OnServerStarted hook for id, if any.
func (s *Supervisor) serverStarted(id string) {
	s.hookMu.Lock()
	f := s.onStarted
	s.hookMu.Unlock()
	if f == nil {
		return
	}
	go func() {
		if err := f(id); err != nil {
			s.logf(id, "after start: %v", s.red.Redact(err.Error()))
		}
	}()
}

// emit sends an event to every subscriber that has room; slow subscribers miss events.
func (s *Supervisor) emit(ev Event) {
	if ev.Time.IsZero() {
		ev.Time = time.Now()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, ch := range s.subs {
		select {
		case ch <- ev:
		default:
		}
	}
}

// Subscribe returns a channel of events and a function that ends the subscription.
func (s *Supervisor) Subscribe() (<-chan Event, func()) {
	ch := make(chan Event, 256)
	s.mu.Lock()
	id := s.nextSub
	s.nextSub++
	s.subs[id] = ch
	s.mu.Unlock()
	var once sync.Once
	return ch, func() {
		once.Do(func() {
			s.mu.Lock()
			delete(s.subs, id)
			s.mu.Unlock()
			close(ch)
		})
	}
}

// KnownSecrets collects every secret value on this machine for log redaction: each server's
// secrets, the relay secret, the DuckDNS token and the publishing and host key seeds (hex and
// base64). Missing ones are skipped; nothing new is created except what Secrets/RelaySecret
// create on first use anyway.
func KnownSecrets(st *store.Store) []string {
	var out []string
	if servers, err := st.Servers(); err == nil {
		for _, c := range servers {
			if x, err := st.Secrets(c.ID); err == nil {
				out = append(out, x.All()...)
			}
		}
	}
	if r, err := st.RelaySecret(); err == nil {
		out = append(out, r)
	}
	if t, err := st.DuckDNSToken(); err == nil {
		out = append(out, t)
	}
	if priv, _, err := st.PublishingKey(); err == nil {
		out = append(out, seedForms(priv.Seed())...)
	}
	if _, err := os.Stat(st.Path("keys", "host_ed25519.json")); err == nil {
		if priv, err := st.HostKey(); err == nil {
			out = append(out, seedForms(priv.Seed())...)
		}
	}
	return out
}

func seedForms(seed []byte) []string {
	return []string{hex.EncodeToString(seed), base64.StdEncoding.EncodeToString(seed),
		base64.RawStdEncoding.EncodeToString(seed), base64.URLEncoding.EncodeToString(seed),
		base64.RawURLEncoding.EncodeToString(seed)}
}

func (s *Supervisor) refreshSecrets() { s.red.SetSecrets(KnownSecrets(s.st)) }

// Redact returns text with this machine's secrets and URL queries removed (for messages other
// packages show).
func (s *Supervisor) Redact(text string) string { return s.red.Redact(text) }

// SetWakeLock turns keeping the computer awake on or off (a dashboard setting; on by default).
func (s *Supervisor) SetWakeLock(on bool) {
	wakelock.SetEnabled(on)
	if on && s.anyRunning() {
		if err := wakelock.Hold(); err != nil {
			s.logf("", "cannot keep this computer awake: %v", err)
		}
	}
}

// AddJob adds a job. Jobs added before Run start with it; jobs added while Run is active
// start at once.
func (s *Supervisor) AddJob(j Job) {
	s.mu.Lock()
	s.jobs = append(s.jobs, j)
	ctx, running := s.runCtx, s.running && !s.stopping
	s.mu.Unlock()
	if running {
		s.startJob(ctx, j)
	}
}

// Run starts the UDP relay, the DuckDNS updates, Caddy, every enabled server and the jobs,
// then blocks until ctx ends, when it stops everything (servers first) and returns nil.
func (s *Supervisor) Run(ctx context.Context) error {
	s.mu.Lock()
	if s.running {
		s.mu.Unlock()
		return errors.New("supervisor: already running")
	}
	s.running, s.stopping, s.runCtx = true, false, ctx
	jobs := append([]Job(nil), s.jobs...)
	s.mu.Unlock()

	s.cleanStale()
	s.refreshSecrets()
	host, err := s.st.LoadHost()
	if err != nil {
		s.logf("", "host.json: %v", err)
	}
	s.logf("", "supervisor started (data folder %s)", s.st.Root)
	s.machMu.Lock()
	s.machClosed = false
	s.applyRelay(ctx, host)
	s.applyDDNS(ctx, host)
	s.machMu.Unlock()
	if err := s.ReloadCaddy(); err != nil {
		s.logf("", "caddy: %v", err)
	}
	servers, err := s.st.Servers()
	if err != nil {
		s.logf("", "cannot list the servers: %v", err)
	}
	s.startWG.Add(1)
	go func() {
		defer s.startWG.Done()
		for _, c := range servers {
			if !c.Enabled || c.Role == store.RoleCreatorExternal || ctx.Err() != nil {
				continue
			}
			if err := s.StartServer(ctx, c.ID); err != nil && ctx.Err() == nil && !errors.Is(err, ErrListOnly) {
				// An enabled server keeps being tried (with backoff) in the background, so a
				// passing problem at boot does not leave it down until the user looks.
				sv := s.serverFor(c.ID)
				s.startWG.Add(1)
				go func() {
					defer s.startWG.Done()
					s.retryStart(sv)
				}()
			}
		}
	}()
	for _, j := range jobs {
		s.startJob(ctx, j)
	}

	<-ctx.Done()
	s.shutdown()
	return nil
}

// shutdown stops the servers, Caddy, the relay, the DuckDNS updates and the jobs.
func (s *Supervisor) shutdown() {
	// Run's context has ended, so a server start in progress fails at its next wait; let it
	// finish before the servers are listed and stopped.
	s.startWG.Wait()
	s.mu.Lock()
	s.stopping = true
	ids := make([]string, 0, len(s.servers))
	for id := range s.servers {
		ids = append(ids, id)
	}
	s.mu.Unlock()
	s.logf("", "stopping")
	var wg sync.WaitGroup
	for _, id := range ids {
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			if err := s.StopServer(id); err != nil {
				s.logf(id, "stop: %v", err)
			}
		}(id)
	}
	wg.Wait()
	s.stopCaddy()
	s.stopMachineParts()
	s.hostWG.Wait()
	s.jobWG.Wait()
	wakelock.Release()
	s.removePidFiles()
	s.logf("", "stopped")
	s.logMu.Lock()
	for _, k := range s.sinks {
		k.lw.Flush()
		k.file.close()
	}
	s.logMu.Unlock()
	s.mu.Lock()
	s.running, s.stopping, s.runCtx = false, false, nil
	s.mu.Unlock()
}

// startJob runs j until ctx ends, restarting it with backoff (5 s doubling to 5 min; back to
// 5 s after it ran for 10 min) whenever it returns.
func (s *Supervisor) startJob(ctx context.Context, j Job) {
	s.jobWG.Add(1)
	go func() {
		defer s.jobWG.Done()
		backoff := minBackoff
		for ctx.Err() == nil {
			began := time.Now()
			err := runJob(ctx, j)
			if ctx.Err() != nil {
				return
			}
			ev := Event{Type: EventJob, Job: j.Name()}
			if err != nil {
				ev.Error = s.red.Redact(err.Error())
				s.logf("", "job %s: %s (again in %s)", j.Name(), ev.Error, backoff)
			} else {
				s.logf("", "job %s returned (again in %s)", j.Name(), backoff)
			}
			s.emit(ev)
			if time.Since(began) > 10*time.Minute {
				backoff = minBackoff
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(backoff):
			}
			backoff = nextBackoff(backoff)
		}
	}()
}

// runJob runs j, turning a panic into an error so one job cannot end the supervisor.
func runJob(ctx context.Context, j Job) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("panic: %v", r)
		}
	}()
	return j.Run(ctx)
}

func nextBackoff(d time.Duration) time.Duration {
	d *= 2
	if d > maxBackoff {
		d = maxBackoff
	}
	return d
}

// setMachine records a machine component's state.
func (s *Supervisor) setMachine(c Component, st State, errText string) {
	s.mu.Lock()
	s.machine[c] = st
	if st == Failed {
		s.machErr[c] = s.red.Redact(errText)
	} else {
		delete(s.machErr, c)
	}
	s.mu.Unlock()
	s.emit(Event{Type: EventStatus, Component: c})
}

// MachineStatus returns the state of Caddy, the relay and the DuckDNS updates, and the last
// error of each failed one.
func (s *Supervisor) MachineStatus() (map[Component]State, map[Component]string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := make(map[Component]State, len(s.machine))
	for k, v := range s.machine {
		st[k] = v
	}
	errs := make(map[Component]string, len(s.machErr))
	for k, v := range s.machErr {
		errs[k] = v
	}
	return st, errs
}

// Status returns every configured server's state, sorted by id.
func (s *Supervisor) Status() []ServerStatus {
	configs, _ := s.st.Servers()
	wl := wakelock.Status()
	var out []ServerStatus
	for _, c := range configs {
		out = append(out, s.statusOf(c, wl))
	}
	return out
}

func (s *Supervisor) statusOf(c store.ServerConfig, wl wakelock.State) ServerStatus {
	s.mu.Lock()
	st := ServerStatus{ID: c.ID, Components: map[Component]State{Postgres: Stopped, Nakama: Stopped}}
	if sv := s.servers[c.ID]; sv != nil {
		for k, v := range sv.state {
			st.Components[k] = v
		}
		st.LastError, st.Started = sv.lastErr, sv.started
	}
	for k, v := range s.machine {
		st.Components[k] = v
	}
	s.mu.Unlock()
	st.KeptAwake, st.WakeLockError = wl.Held, wl.Error
	if c.PublicHost != "" {
		if cert, ok, err := caddy.CertObtained(s.st.Path("caddy", "data"), c.PublicHost); err == nil && ok {
			st.CertExpiry, st.CertObtained = cert.NotAfter, cert.ACME
		}
	}
	return st
}

// serverStatus is statusOf by id.
func (s *Supervisor) serverStatus(id string) *ServerStatus {
	c, err := s.st.LoadServer(id)
	if err != nil {
		return nil
	}
	st := s.statusOf(c, wakelock.Status())
	return &st
}

func (s *Supervisor) anyRunning() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, sv := range s.servers {
		if sv.state[Nakama] == Running {
			return true
		}
	}
	return false
}

var errNotChild = errors.New("supervisor: not supported on this system")
