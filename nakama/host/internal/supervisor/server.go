package supervisor

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"sync"
	"time"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/nakamarun"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/pg"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/privfile"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/store"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/wakelock"
	"github.com/ikemen-engine/Ikemen-GO/nakama/hostproto"
	"github.com/ikemen-engine/Ikemen-GO/nakama/rankcheck"
)

// Timeouts of the start and stop sequence (spec §2.4.2).
const (
	pgReadyTimeout   = 30 * time.Second
	healthTimeout    = 60 * time.Second
	migrateTimeout   = 5 * time.Minute
	nakamaStopGrace  = 15 * time.Second
	pgStopTimeout    = 75 * time.Second
	recoverResetTime = 10 * time.Minute
)

// ErrListOnly is returned when asked to start a list-only (creator-external) server, which
// this machine does not run.
var ErrListOnly = errors.New("supervisor: a list-only server is not run by ikemen-host")

// server is one server's running parts.
type server struct {
	id   string
	opMu sync.Mutex // serializes start, stop and restart

	// Guarded by Supervisor.mu.
	state   map[Component]State
	lastErr string
	started time.Time
	want    bool // the user wants it running (restart after a crash)
	backoff time.Duration
	wake    chan struct{} // closed to cut a crash-restart wait short (StopServer)

	// Guarded by opMu.
	inst     pg.Instance
	pgProc   *proc           // Linux/macOS: the postgres child
	pgExit   <-chan struct{} // closed when the PostgreSQL server exited
	nakama   *proc
	stopping bool
	inputs   string // startInputs of the running Nakama
}

func (s *Supervisor) serverFor(id string) *server {
	s.mu.Lock()
	defer s.mu.Unlock()
	sv := s.servers[id]
	if sv == nil {
		sv = &server{id: id, state: map[Component]State{Postgres: Stopped, Nakama: Stopped}, backoff: minBackoff}
		s.servers[id] = sv
	}
	return sv
}

// setState records a component's state and announces the server's status.
func (s *Supervisor) setState(sv *server, c Component, st State) {
	s.mu.Lock()
	sv.state[c] = st
	if c == Nakama {
		if st == Running {
			sv.started = time.Now()
		} else {
			sv.started = time.Time{}
		}
	}
	s.mu.Unlock()
	s.emit(Event{Type: EventStatus, Server: sv.id, Component: c, Status: s.serverStatus(sv.id)})
}

func (s *Supervisor) setError(sv *server, err error) {
	s.mu.Lock()
	if err == nil {
		sv.lastErr = ""
	} else {
		sv.lastErr = s.red.Redact(err.Error())
	}
	s.mu.Unlock()
}

// StartServer runs one server's start sequence (spec §2.4.2): initdb when needed, PostgreSQL,
// the nakama database, the modules, the ranking check, Nakama's config, the migration, Nakama,
// its /healthcheck, then Caddy when the server's site is new. ctx bounds the sequence only;
// the processes keep running until StopServer or the end of Run.
func (s *Supervisor) StartServer(ctx context.Context, id string) error {
	if !hostproto.ValidServerID(id) {
		return fmt.Errorf("supervisor: invalid server id %q", id)
	}
	sv := s.serverFor(id)
	s.mu.Lock()
	if s.stopping {
		s.mu.Unlock()
		return errors.New("supervisor: stopping")
	}
	sv.want = true
	s.mu.Unlock()
	sv.opMu.Lock()
	defer sv.opMu.Unlock()
	if sv.nakama != nil && !sv.nakama.exited() {
		return nil
	}
	err := s.startLocked(ctx, sv)
	if err != nil {
		s.setError(sv, err)
		s.logf(id, "start failed: %v", s.red.Redact(err.Error()))
		s.stopLocked(sv)
		s.setState(sv, Postgres, Failed)
		s.setState(sv, Nakama, Failed)
		return err
	}
	return nil
}

func (s *Supervisor) startLocked(ctx context.Context, sv *server) error {
	id := sv.id
	c, err := s.st.LoadServer(id)
	if err != nil {
		return err
	}
	if c.Role == store.RoleCreatorExternal {
		return ErrListOnly
	}
	host, err := s.st.LoadHost()
	if err != nil {
		return err
	}
	api, console, pgPort := c.Ports.NakamaAPI, c.Ports.NakamaConsole, c.Ports.Postgres
	if console == 0 {
		console = api + 1
	}
	for _, p := range []int{api - 2, api - 1, api, console - 3, console, pgPort} {
		if err := store.CheckPort(p); err != nil {
			return err
		}
	}
	nakamaExe := host.Programs["nakama"].Path
	pgRoot := host.Programs["postgresql"].Path
	if nakamaExe == "" || pgRoot == "" {
		return errors.New("Nakama and PostgreSQL must be installed first (Programs)")
	}
	secrets, err := s.st.Secrets(id)
	if err != nil {
		return err
	}
	var settings *hostproto.GameSettings
	raw, gs, err := s.st.Settings(id)
	if err == nil {
		settings = &gs
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	} else {
		raw = nil
		s.logf(id, "no settings.json: the modules' default ranking and ranked rules apply")
	}
	inputs := startInputs(c, raw, host)
	s.refreshSecrets()
	s.setError(sv, nil)
	sv.stopping = false
	s.setState(sv, Postgres, Starting)
	s.setState(sv, Nakama, Starting)
	s.logf(id, "starting")

	// 1-4: PostgreSQL and the nakama database.
	if sv.inst, err = s.pgInstance(id, pgRoot, pgPort, secrets); err != nil {
		return err
	}
	pgOut := s.sinkFor(id, Postgres)
	if !sv.inst.Initialized() {
		s.logf(id, "creating the PostgreSQL data folder (initdb)")
	}
	if err := sv.inst.EnsureInit(ctx, pgOut, func(cmd *exec.Cmd) { setProcAttrs(cmd, Postgres) }); err != nil {
		return err
	}
	pgOut.lw.Flush()
	if err := s.startPostgres(ctx, sv); err != nil {
		return err
	}
	if err := sv.inst.WaitReady(ctx, pgReadyTimeout, sv.pgExit); err != nil {
		return err
	}
	if err := s.migrateRoles(ctx, sv); err != nil {
		return err
	}
	if err := sv.inst.EnsureDatabase(ctx, pg.Database); err != nil {
		return err
	}
	s.setState(sv, Postgres, Running)
	go s.watch(sv, Postgres, sv.pgExit)

	// 5-6: modules and the ranking check.
	modDir, digest, err := DeployModules(s.st, c)
	if err != nil {
		return fmt.Errorf("modules: %w", err)
	}
	s.logf(id, "modules deployed (%s)", digest)
	params := nakamarun.Params{ServerID: id, DataDir: s.st.Path("servers", id, "nakama-data"), ModulesDir: modDir,
		APIPort: api, ConsolePort: console, PGPort: pgPort, PGSocketDir: sv.inst.SocketDir, ServerKey: c.ServerKey, Secrets: secrets, Settings: settings}
	if host.Relay.Enabled && c.PublicHost != "" {
		secret, err := s.st.RelaySecret()
		if err != nil {
			return err
		}
		params.RelayAddr = net.JoinHostPort(c.PublicHost, strconv.Itoa(host.Relay.Port))
		params.RelaySecret = secret
	}
	s.rankingCheck(id, modDir, params)

	// 7-8: config and migration.
	ymlPath, dbPath, err := nakamarun.WriteConfig(s.st.Path("servers", id), params)
	if err != nil {
		return err
	}
	mctx, cancel := context.WithTimeout(ctx, migrateTimeout)
	err = s.runOnce(mctx, id, Nakama, nakamarun.Command(context.Background(), nakamaExe, nakamarun.MigrateArgs(ymlPath, dbPath)))
	cancel()
	if err != nil {
		return fmt.Errorf("database migration: %w", err)
	}

	// 9-10: Nakama and its healthcheck.
	if err := checkFree(api-2, api-1, api, console-3, console); err != nil {
		return err
	}
	p, err := s.spawn(id, Nakama, nakamarun.Command(context.Background(), nakamaExe, nakamarun.ServerArgs(ymlPath, dbPath, c.ExtraNakamaArgs)), true)
	if err != nil {
		return err
	}
	sv.nakama = p
	if err := nakamarun.WaitHealthy(ctx, api, healthTimeout, p.done); err != nil {
		return err
	}
	if err := checkListenerOwner(api, p.pid()); err != nil {
		return fmt.Errorf("Nakama's API port: %w", err)
	}
	sv.inputs = inputs
	s.setState(sv, Nakama, Running)
	go s.watch(sv, Nakama, p.done)
	if sv.inst.UsesSocket() {
		s.logf(id, "running: Nakama on 127.0.0.1:%d, PostgreSQL on a private socket (port %d)", api, pgPort)
	} else {
		s.logf(id, "running: Nakama on 127.0.0.1:%d, PostgreSQL on 127.0.0.1:%d", api, pgPort)
	}

	// 11: Caddy, when this server's site is new.
	if c.PublicHost != "" && !s.caddyHasSite(c.PublicHost) {
		if err := s.ReloadCaddy(); err != nil {
			s.logf(id, "caddy: %v", err)
		}
	}
	if err := wakelock.Hold(); err != nil {
		s.logf("", "cannot keep this computer awake: %v", err)
	}
	s.serverStarted(id)
	return nil
}

// pgInstance is server id's PostgreSQL. On Linux and macOS it listens only on a Unix socket in
// the private run/pg folder (no TCP port another local user could take first or reach); when
// that path is too long for a socket, or on Windows, it listens on 127.0.0.1.
func (s *Supervisor) pgInstance(id, pgRoot string, port int, secrets store.ServerSecrets) (pg.Instance, error) {
	in := pg.Instance{Root: pgRoot, DataDir: s.st.Path("servers", id, "pg"), Port: port,
		Password: secrets.DBPassword, AdminPassword: secrets.DBAdminPassword, TempDir: s.st.Path("run")}
	if runtime.GOOS == "windows" {
		return in, nil // the port's owner is checked after pg_ctl start, before any login
	}
	dir := s.st.Path("run", "pg")
	if !pg.SocketFits(dir, port) {
		s.logf(id, "PostgreSQL: the data folder's path is too long for a Unix socket; using 127.0.0.1:%d", port)
		// On TCP, the readiness pings carry the admin password: never to another user's program.
		in.CheckListener = func() error { return checkListenerOwner(port, 0) }
		return in, nil
	}
	if err := privfile.MkdirPrivate(dir); err != nil {
		return in, err
	}
	in.SocketDir = dir
	return in, nil
}

// migrateRoles sets up the database roles (pg.MigrateRoles): Nakama's role is no superuser.
func (s *Supervisor) migrateRoles(ctx context.Context, sv *server) error {
	migrated, err := sv.inst.MigrateRoles(ctx)
	if err != nil {
		return fmt.Errorf("database roles: %w", err)
	}
	if migrated {
		s.logf(sv.id, "PostgreSQL: Nakama's database user is no longer a superuser; ikemen-host has its own admin user now")
	}
	return nil
}

// startPostgres starts the PostgreSQL server: a direct child on Linux and macOS, through
// `pg_ctl start -w` on Windows (then the server's pid from postmaster.pid is watched, and the
// TCP port must belong to it).
func (s *Supervisor) startPostgres(ctx context.Context, sv *server) error {
	in := sv.inst
	if !in.UsesSocket() {
		if err := checkFree(in.Port); err != nil {
			return err
		}
	}
	if !in.UsesPGCtlStart() {
		p, err := s.spawn(sv.id, Postgres, in.Command(context.Background(), "postgres", in.ServerArgs()...), true)
		if err != nil {
			return err
		}
		sv.pgProc, sv.pgExit = p, p.done
		return nil
	}
	sctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	p, err := s.spawn(sv.id, Postgres, in.Command(context.Background(), "pg_ctl", in.StartArgs()...), false)
	if err != nil {
		return err
	}
	select {
	case <-p.done:
	case <-sctx.Done():
		p.stop(5 * time.Second)
		return errors.New("pg_ctl start did not finish")
	}
	if p.err != nil {
		return fmt.Errorf("pg_ctl start: %w", p.err)
	}
	pid := in.PostmasterPID()
	if pid == 0 {
		return errors.New("PostgreSQL started but wrote no postmaster.pid")
	}
	done, err := watchPID(pid)
	if err != nil {
		return fmt.Errorf("cannot watch PostgreSQL (pid %d): %w", pid, err)
	}
	sv.pgExit = done
	if err := checkListenerOwner(in.Port, pid); err != nil {
		return fmt.Errorf("PostgreSQL's port: %w", err)
	}
	if f := s.writePidFile(sv.id, Postgres, pid, in.Bin("postgres")); f != "" {
		go func() { <-done; os.Remove(f) }()
	}
	return nil
}

// rankingCheck runs rankcheck on the deployed modules with the server's runtime env and logs
// its problems and lines (spec §2.4.2 step 6). Modules without ikemen_ranking.lua are only noted.
func (s *Supervisor) rankingCheck(id, modDir string, p nakamarun.Params) {
	env := map[string]string{}
	if items, err := nakamarun.Env(p); err == nil {
		for _, kv := range items {
			if k, v, ok := cutEnv(kv); ok && k != "IKEMEN_UDP_RELAY_SECRET" {
				env[k] = v
			}
		}
	}
	problems, lines, err := rankcheck.Check(modDir, env)
	if err != nil {
		s.logf(id, "ranking check: %v", err)
		return
	}
	for _, l := range lines {
		s.logf(id, "ikemen ranking: %s", l)
	}
	for _, pr := range problems {
		s.logf(id, "ranking check: WARNING %s", pr)
	}
}

func cutEnv(kv string) (string, string, bool) {
	for i := 0; i < len(kv); i++ {
		if kv[i] == '=' {
			return kv[:i], kv[i+1:], true
		}
	}
	return "", "", false
}

// watch reacts to a component that exits on its own: the server is marked failed, its other
// parts are stopped, and it is started again with backoff (5 s doubling to 5 min) while the
// user wants it running.
func (s *Supervisor) watch(sv *server, c Component, exited <-chan struct{}) {
	if exited == nil {
		return
	}
	<-exited
	sv.opMu.Lock()
	if sv.stopping || (c == Nakama && sv.nakama != nil && sv.nakama.wasExpected()) ||
		(c == Postgres && sv.pgProc != nil && sv.pgProc.wasExpected()) {
		sv.opMu.Unlock()
		return
	}
	// A stale watcher of an earlier run.
	if (c == Nakama && (sv.nakama == nil || sv.nakama.done != exited)) || (c == Postgres && sv.pgExit != exited) {
		sv.opMu.Unlock()
		return
	}
	err := fmt.Errorf("%s exited unexpectedly", c)
	s.mu.Lock()
	ranFor := time.Since(sv.started) // read before stopLocked clears it
	if sv.started.IsZero() {
		ranFor = 0
	}
	s.mu.Unlock()
	s.logf(sv.id, "%v; stopping the server", err)
	s.stopLocked(sv)
	s.setError(sv, err)
	s.setState(sv, c, Failed)
	sv.opMu.Unlock()

	if ranFor > recoverResetTime {
		s.mu.Lock()
		sv.backoff = minBackoff
		s.mu.Unlock()
	}
	s.retryStart(sv)
}

// retryStart starts sv again after a crash or a failed start, waiting the server's backoff
// (5 s doubling to 5 min) before each attempt, until an attempt succeeds or the user no
// longer wants the server running (StopServer, the end of Run). A restart that fails is
// tried again, so a passing problem (a slow disk, a port still held for a moment) never
// leaves a server down.
func (s *Supervisor) retryStart(sv *server) {
	for {
		s.mu.Lock()
		want, stopping, ctx := sv.want, s.stopping, s.runCtx
		wait := sv.backoff
		sv.backoff = nextBackoff(sv.backoff)
		sv.wake = make(chan struct{})
		wake := sv.wake
		s.mu.Unlock()
		if !want || stopping {
			return
		}
		if ctx == nil {
			ctx = context.Background()
		}
		s.logf(sv.id, "starting it again in %s", wait)
		select {
		case <-time.After(wait):
		case <-wake:
			return
		case <-ctx.Done():
			return
		}
		s.mu.Lock()
		want = sv.want && !s.stopping
		s.mu.Unlock()
		if !want {
			return
		}
		if err := s.StartServer(ctx, sv.id); err == nil || ctx.Err() != nil || errors.Is(err, ErrListOnly) {
			return
		}
	}
}

// StopServer stops a server: Nakama (interrupt, then a kill after 15 s), then PostgreSQL
// (pg_ctl stop -m fast).
func (s *Supervisor) StopServer(id string) error {
	if !hostproto.ValidServerID(id) {
		return fmt.Errorf("supervisor: invalid server id %q", id)
	}
	sv := s.serverFor(id)
	s.mu.Lock()
	sv.want = false
	if sv.wake != nil {
		close(sv.wake)
		sv.wake = nil
	}
	s.mu.Unlock()
	sv.opMu.Lock()
	defer sv.opMu.Unlock()
	err := s.stopLocked(sv)
	s.setError(sv, err)
	return err
}

func (s *Supervisor) stopLocked(sv *server) error {
	sv.stopping = true
	var errs []error
	if p := sv.nakama; p != nil {
		if !p.exited() {
			s.logf(sv.id, "stopping Nakama")
		}
		p.stop(nakamaStopGrace)
		sv.nakama = nil
	}
	s.setState(sv, Nakama, Stopped)
	if sv.pgExit != nil {
		if err := s.stopPostgres(sv); err != nil {
			errs = append(errs, err)
		}
	}
	sv.pgProc, sv.pgExit = nil, nil
	s.setState(sv, Postgres, Stopped)
	if !s.anyRunning() {
		wakelock.Release()
	}
	return errors.Join(errs...)
}

// stopPostgres runs pg_ctl stop -m fast -w; a direct child that is still there afterwards is
// interrupted, then killed.
func (s *Supervisor) stopPostgres(sv *server) error {
	select {
	case <-sv.pgExit:
		return nil
	default:
	}
	s.logf(sv.id, "stopping PostgreSQL")
	if sv.pgProc != nil {
		sv.pgProc.expect()
	}
	ctx, cancel := context.WithTimeout(context.Background(), pgStopTimeout)
	defer cancel()
	err := s.runOnce(ctx, sv.id, Postgres, sv.inst.Command(context.Background(), "pg_ctl", sv.inst.StopArgs()...))
	select {
	case <-sv.pgExit:
		return nil
	case <-time.After(10 * time.Second):
	}
	if sv.pgProc != nil {
		sv.pgProc.stop(15 * time.Second)
		return nil
	}
	if err != nil {
		return fmt.Errorf("PostgreSQL did not stop: %w", err)
	}
	return errors.New("PostgreSQL did not stop")
}

// startInputs is a digest of what a server's Nakama is started from: its server.json (except
// the enabled flag and a pending-settings note, which change nothing in the running server), its
// settings.json and the machine's relay settings, which Nakama gets in its environment.
func startInputs(c store.ServerConfig, settings []byte, host store.HostConfig) string {
	c.Enabled, c.PendingSettings = false, ""
	b, _ := json.Marshal(c)
	h := sha256.New()
	h.Write(b)
	h.Write([]byte{0})
	h.Write(settings)
	fmt.Fprintf(h, "\x00relay %t %d", host.Relay.Enabled, host.Relay.Port)
	return hex.EncodeToString(h.Sum(nil))
}

// currentInputs is startInputs of what the files hold now ("" when they cannot be read).
func (s *Supervisor) currentInputs(id string) string {
	c, err := s.st.LoadServer(id)
	if err != nil {
		return ""
	}
	host, err := s.st.LoadHost()
	if err != nil {
		return ""
	}
	raw, _, err := s.st.Settings(id)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return ""
	}
	if err != nil {
		raw = nil
	}
	return startInputs(c, raw, host)
}

// StartUpdated starts a server like StartServer, but when the server already runs with older
// settings than its files now hold (server.json, settings.json, or the relay in host.json, as
// after the wizard is gone through again), it restarts it so the new settings take effect. It
// reports whether it restarted the server.
func (s *Supervisor) StartUpdated(ctx context.Context, id string) (bool, error) {
	if !hostproto.ValidServerID(id) {
		return false, fmt.Errorf("supervisor: invalid server id %q", id)
	}
	sv := s.serverFor(id)
	sv.opMu.Lock()
	stale := sv.nakama != nil && !sv.nakama.exited() && sv.inputs != s.currentInputs(id)
	sv.opMu.Unlock()
	if stale {
		s.logf(id, "its settings changed; restarting it")
		return true, s.RestartServer(ctx, id)
	}
	return false, s.StartServer(ctx, id)
}

// RestartServer stops and starts a server.
func (s *Supervisor) RestartServer(ctx context.Context, id string) error {
	if err := s.StopServer(id); err != nil {
		s.logf(id, "stop: %v", err)
	}
	return s.StartServer(ctx, id)
}

func (s *Supervisor) isRunning(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	sv := s.servers[id]
	return sv != nil && sv.state[Nakama] == Running
}

// withPostgresOnly stops the server, runs f with only its PostgreSQL running, and starts the
// server again if it was running before.
func (s *Supervisor) withPostgresOnly(ctx context.Context, id string, f func(in pg.Instance) error) error {
	wasRunning := s.isRunning(id)
	if err := s.StopServer(id); err != nil {
		return err
	}
	ferr := func() error {
		sv := s.serverFor(id)
		sv.opMu.Lock()
		defer sv.opMu.Unlock()
		c, err := s.st.LoadServer(id)
		if err != nil {
			return err
		}
		host, err := s.st.LoadHost()
		if err != nil {
			return err
		}
		secrets, err := s.st.Secrets(id)
		if err != nil {
			return err
		}
		sv.stopping = false
		if sv.inst, err = s.pgInstance(id, host.Programs["postgresql"].Path, c.Ports.Postgres, secrets); err != nil {
			return err
		}
		if !sv.inst.Initialized() {
			return errors.New("the server has no database yet")
		}
		if err := store.CheckPort(c.Ports.Postgres); err != nil {
			return err
		}
		defer s.stopLocked(sv)
		if err := s.startPostgres(ctx, sv); err != nil {
			return err
		}
		if err := sv.inst.WaitReady(ctx, pgReadyTimeout, sv.pgExit); err != nil {
			return err
		}
		if err := s.migrateRoles(ctx, sv); err != nil {
			return err
		}
		return f(sv.inst)
	}()
	if wasRunning {
		if err := s.StartServer(ctx, id); err != nil {
			return errors.Join(ferr, err)
		}
	}
	return ferr
}

// ResetRanked deletes game's ranked data on a server (spec §3.11 ranked reset): Nakama is
// stopped, the four DELETEs run in one transaction, and the server starts again if it was
// running.
func (s *Supervisor) ResetRanked(ctx context.Context, id, game string) error {
	if !hostproto.ValidGameID(game) {
		return fmt.Errorf("supervisor: invalid game id %q", game)
	}
	return s.withPostgresOnly(ctx, id, func(in pg.Instance) error {
		n, err := in.ResetRanked(ctx, game)
		if err != nil {
			return err
		}
		s.logf(id, "ranked data of %s reset (%d rows deleted)", game, n)
		return nil
	})
}

// Backup stops the server, copies servers/<id>/pg, settings.json and server.json into
// backups/<id>-<date>.zip, and starts the server again if it was running (spec §1.5: the v1
// backup is stop, copy, start). It returns the zip's path.
func (s *Supervisor) Backup(ctx context.Context, id string) (string, error) {
	if !hostproto.ValidServerID(id) {
		return "", fmt.Errorf("supervisor: invalid server id %q", id)
	}
	wasRunning := s.isRunning(id)
	if err := s.StopServer(id); err != nil {
		return "", err
	}
	// Hold the server's lock while copying, so a start from elsewhere (the UI) waits until
	// the copy is complete instead of changing the database under it.
	sv := s.serverFor(id)
	sv.opMu.Lock()
	path, err := backupZip(s.st, id, time.Now())
	sv.opMu.Unlock()
	if err == nil {
		s.logf(id, "backup written: %s", path)
	}
	if wasRunning {
		if serr := s.StartServer(ctx, id); serr != nil {
			return path, errors.Join(err, serr)
		}
	}
	return path, err
}
