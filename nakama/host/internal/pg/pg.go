// Package pg runs a server's PostgreSQL from the zonky binaries (spec §3.11): initdb, the
// server's command line, stop, readiness, CREATE DATABASE and the ranked data reset. It talks
// to the database with lib/pq over 127.0.0.1 only.
package pg

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/lib/pq"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/privfile"
	"github.com/ikemen-engine/Ikemen-GO/nakama/hostproto"
)

// User is the database user initdb creates; Nakama connects as it.
const User = "nakama"

// Database is the database Nakama uses.
const Database = "nakama"

// MaxConnections is PostgreSQL's max_connections for a server.
const MaxConnections = 60

// Instance is one server's PostgreSQL.
type Instance struct {
	Root     string // the PostgreSQL program folder, holding bin/, lib/ and share/
	DataDir  string // servers/<id>/pg
	Port     int
	Password string // the nakama user's password (ServerSecrets.DBPassword)
	// TempDir is a private folder (run/) for the short-lived password file of initdb.
	TempDir string
	// GOOS selects the start method; "" means this computer's.
	GOOS string
}

func (in Instance) goos() string {
	if in.GOOS != "" {
		return in.GOOS
	}
	return runtime.GOOS
}

// Bin returns the path of a PostgreSQL program (initdb, pg_ctl, postgres).
func (in Instance) Bin(name string) string {
	if in.goos() == "windows" {
		name += ".exe"
	}
	return filepath.Join(in.Root, "bin", name)
}

func (in Instance) check() error {
	if !filepath.IsAbs(in.Root) || !filepath.IsAbs(in.DataDir) {
		return errors.New("pg: program and data folders must be absolute")
	}
	if in.Port < 1 || in.Port > 65535 {
		return fmt.Errorf("pg: port %d out of range", in.Port)
	}
	if len(in.Password) < 16 {
		return errors.New("pg: the database password is missing")
	}
	return nil
}

// Initialized reports whether DataDir holds a database cluster (PG_VERSION exists).
func (in Instance) Initialized() bool {
	_, err := os.Stat(filepath.Join(in.DataDir, "PG_VERSION"))
	return err == nil
}

// MajorVersion returns the cluster's PG_VERSION ("17"), or "" when there is none.
func (in Instance) MajorVersion() string {
	b, err := os.ReadFile(filepath.Join(in.DataDir, "PG_VERSION"))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// InitdbArgs is initdb's command line with the password file at pwfile.
func (in Instance) InitdbArgs(pwfile string) []string {
	return []string{"-D", in.DataDir, "-U", User, "--pwfile=" + pwfile, "-A", "scram-sha-256", "-E", "UTF8", "--locale=C"}
}

// Command returns an exec.Cmd for a PostgreSQL program. The caller sets the output and
// process attributes and runs it.
func (in Instance) Command(ctx context.Context, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, in.Bin(name), args...)
	cmd.Env = in.env(os.Environ())
	return cmd
}

// env drops PG* variables that would change what the programs do (a PGDATA or PGPORT of the
// user's own PostgreSQL) and sets the locale programs fall back to.
func (in Instance) env(base []string) []string {
	var env []string
	for _, kv := range base {
		k, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(strings.ToUpper(k), "PG") || strings.EqualFold(k, "LC_ALL") {
			continue
		}
		env = append(env, kv)
	}
	return append(env, "LC_ALL=C")
}

// EnsureInit runs initdb when DataDir holds no cluster yet. The password reaches initdb in a
// private temporary file in TempDir, deleted afterwards; initdb's output goes to out.
func (in Instance) EnsureInit(ctx context.Context, out io.Writer, prepare func(*exec.Cmd)) error {
	if err := in.check(); err != nil {
		return err
	}
	if in.Initialized() {
		return nil
	}
	if ents, err := os.ReadDir(in.DataDir); err == nil && len(ents) > 0 {
		return fmt.Errorf("pg: %s is not empty but holds no database (no PG_VERSION); move it away", in.DataDir)
	}
	if err := privfile.MkdirPrivate(in.DataDir); err != nil {
		return err
	}
	if in.TempDir == "" {
		return errors.New("pg: no private folder for the password file")
	}
	pwfile := filepath.Join(in.TempDir, "initdb-"+strconv.Itoa(os.Getpid())+"-"+strconv.FormatInt(time.Now().UnixNano(), 36)+".pw")
	if err := privfile.Write(pwfile, []byte(in.Password+"\n")); err != nil {
		return err
	}
	defer os.Remove(pwfile)
	cmd := in.Command(ctx, "initdb", in.InitdbArgs(pwfile)...)
	cmd.Stdout, cmd.Stderr = out, out
	if prepare != nil {
		prepare(cmd)
	}
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("pg: initdb: %w", err)
	}
	if !in.Initialized() {
		return errors.New("pg: initdb finished but wrote no PG_VERSION")
	}
	return nil
}

// ServerArgs is the command line that runs the server in the foreground on Linux and macOS
// (`postgres`, a direct child): 127.0.0.1 only, no Unix socket.
func (in Instance) ServerArgs() []string {
	return []string{"-D", in.DataDir, "-p", strconv.Itoa(in.Port),
		"-c", "listen_addresses=127.0.0.1", "-c", "unix_socket_directories=", "-c", "max_connections=" + strconv.Itoa(MaxConnections)}
}

// StartArgs is the pg_ctl command line that starts the server on Windows. pg_ctl runs it with
// a restricted token (an administrator account works) and waits until it accepts connections.
// There is no -l: the server's output stays on the pipes pg_ctl inherited.
func (in Instance) StartArgs() []string {
	return []string{"start", "-D", in.DataDir, "-w", "-t", "60", "-o",
		"-p " + strconv.Itoa(in.Port) + " -c listen_addresses=127.0.0.1 -c max_connections=" + strconv.Itoa(MaxConnections)}
}

// StopArgs is the pg_ctl command line of a fast shutdown, waiting until it is done.
func (in Instance) StopArgs() []string {
	return []string{"stop", "-D", in.DataDir, "-m", "fast", "-w", "-t", "60"}
}

// UsesPGCtlStart reports whether the server starts through pg_ctl (Windows) rather than as a
// direct child.
func (in Instance) UsesPGCtlStart() bool { return in.goos() == "windows" }

// PostmasterPID reads the server's pid from postmaster.pid, 0 when there is none.
func (in Instance) PostmasterPID() int {
	b, err := os.ReadFile(filepath.Join(in.DataDir, "postmaster.pid"))
	if err != nil {
		return 0
	}
	line, _, _ := strings.Cut(string(b), "\n")
	pid, err := strconv.Atoi(strings.TrimSpace(line))
	if err != nil || pid <= 0 {
		return 0
	}
	return pid
}

// dsn is lib/pq's connection URL for database db.
func (in Instance) dsn(db string) string {
	u := url.URL{Scheme: "postgres", User: url.UserPassword(User, in.Password),
		Host: net.JoinHostPort("127.0.0.1", strconv.Itoa(in.Port)), Path: "/" + db}
	q := url.Values{}
	q.Set("sslmode", "disable")
	q.Set("connect_timeout", "5")
	q.Set("application_name", "ikemen-host")
	u.RawQuery = q.Encode()
	return u.String()
}

// Open opens database db. The caller closes it.
func (in Instance) Open(db string) (*sql.DB, error) {
	if err := in.check(); err != nil {
		return nil, err
	}
	c, err := pq.NewConnector(in.dsn(db))
	if err != nil {
		return nil, errors.New("pg: bad connection settings")
	}
	d := sql.OpenDB(c)
	d.SetMaxOpenConns(2)
	return d, nil
}

// Ping connects to the postgres database once.
func (in Instance) Ping(ctx context.Context) error {
	d, err := in.Open("postgres")
	if err != nil {
		return err
	}
	defer d.Close()
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return cleanErr(d.PingContext(ctx))
}

// WaitReady pings until the server answers, ctx ends, timeout passes or exited closes.
func (in Instance) WaitReady(ctx context.Context, timeout time.Duration, exited <-chan struct{}) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	t := time.NewTicker(200 * time.Millisecond)
	defer t.Stop()
	var last error
	for {
		if last = in.Ping(ctx); last == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("pg: PostgreSQL did not accept connections within %s: %v", timeout, last)
		case <-exited:
			return errors.New("pg: PostgreSQL exited while starting")
		case <-t.C:
		}
	}
}

// EnsureDatabase creates database name when pg_database does not list it.
func (in Instance) EnsureDatabase(ctx context.Context, name string) error {
	if name != Database && !hostproto.ValidGameID(name) {
		return fmt.Errorf("pg: invalid database name %q", name)
	}
	d, err := in.Open("postgres")
	if err != nil {
		return err
	}
	defer d.Close()
	var one int
	err = d.QueryRowContext(ctx, "SELECT 1 FROM pg_database WHERE datname = $1", name).Scan(&one)
	if err == nil {
		return nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return cleanErr(err)
	}
	if _, err := d.ExecContext(ctx, "CREATE DATABASE "+pq.QuoteIdentifier(name)); err != nil {
		return cleanErr(err)
	}
	return nil
}

// resetRankedSQL are the four statements of hosting.md's ranked reset, with $1 = the game id.
var resetRankedSQL = []string{
	"DELETE FROM storage WHERE collection = 'ikemen_rating' AND key = $1",
	"DELETE FROM storage WHERE collection = 'ikemen_rating_pairs' AND value->>'game' = $1",
	"DELETE FROM storage WHERE collection = 'ikemen_ranking_state' AND key = $1",
	"DELETE FROM leaderboard_record WHERE leaderboard_id = 'ikemen_rating.' || $1",
}

// ResetRanked deletes game's ranked data (ratings, rating pairs, ranking state and leaderboard
// entries) in one transaction. Nakama must be stopped: its caches would write them back. It
// returns the number of rows deleted.
func (in Instance) ResetRanked(ctx context.Context, game string) (int64, error) {
	if !hostproto.ValidGameID(game) {
		return 0, fmt.Errorf("pg: invalid game id %q", game)
	}
	d, err := in.Open(Database)
	if err != nil {
		return 0, err
	}
	defer d.Close()
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return 0, cleanErr(err)
	}
	defer tx.Rollback()
	var n int64
	for _, q := range resetRankedSQL {
		r, err := tx.ExecContext(ctx, q, game)
		if err != nil {
			return 0, cleanErr(err)
		}
		k, _ := r.RowsAffected()
		n += k
	}
	if err := tx.Commit(); err != nil {
		return 0, cleanErr(err)
	}
	return n, nil
}

// cleanErr keeps lib/pq's message and drops anything that could echo the connection URL.
func cleanErr(err error) error {
	if err == nil {
		return nil
	}
	var pe *pq.Error
	if errors.As(err, &pe) {
		return fmt.Errorf("pg: %s (%s)", pe.Message, pe.Code)
	}
	var ue *url.Error
	if errors.As(err, &ue) {
		return errors.New("pg: bad connection settings")
	}
	return fmt.Errorf("pg: %w", err)
}
