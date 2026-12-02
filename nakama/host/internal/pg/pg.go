// Package pg runs a server's PostgreSQL from the zonky binaries (spec §3.11): initdb, the
// server's command line, stop, readiness, the roles, CREATE DATABASE and the ranked data
// reset. On Linux and macOS it talks to the database over a Unix socket in a private folder
// (SocketDir); on Windows, and when that folder's path is too long for a socket, over
// 127.0.0.1. The cluster's superuser is AdminUser, which only ikemen-host uses; Nakama
// connects as User, an ordinary role that owns the nakama database and nothing else.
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

// User is the role Nakama connects as: LOGIN, not a superuser, no CREATEROLE or CREATEDB,
// owner of the nakama database only.
const User = "nakama"

// AdminUser is the cluster's superuser (initdb's bootstrap user). Only ikemen-host connects
// as it, with AdminPassword, which Nakama never gets. Clusters made before AdminUser existed
// had User as their superuser; MigrateRoles turns them into this layout.
const AdminUser = "ikemen_admin"

// Database is the database Nakama uses.
const Database = "nakama"

// MaxConnections is PostgreSQL's max_connections for a server.
const MaxConnections = 60

// Instance is one server's PostgreSQL.
type Instance struct {
	Root     string // the PostgreSQL program folder, holding bin/, lib/ and share/
	DataDir  string // servers/<id>/pg
	Port     int
	Password string // the nakama role's password (ServerSecrets.DBPassword)
	// AdminPassword is AdminUser's password (ServerSecrets.DBAdminPassword).
	AdminPassword string
	// SocketDir is a private folder (run/pg) for the server's Unix socket on Linux and macOS.
	// With it PostgreSQL listens on no TCP port at all, so another local user can neither take
	// the port before PostgreSQL binds it nor reach the server. "" (and always on Windows)
	// means TCP on 127.0.0.1.
	SocketDir string
	// CheckListener, when set, is called before each connection attempt of WaitReady over
	// TCP: it fails when another user's program listens on Port (it took the port before
	// PostgreSQL bound it), so the password never goes to that program.
	CheckListener func() error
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
	if len(in.Password) < 16 || len(in.AdminPassword) < 16 {
		return errors.New("pg: the database password is missing")
	}
	if in.UsesSocket() && !filepath.IsAbs(in.SocketDir) {
		return errors.New("pg: the socket folder must be absolute")
	}
	return nil
}

// maxSocketPath is the longest Unix socket path that works on Linux (107) and macOS (103).
const maxSocketPath = 103

// SocketFits reports whether a socket for port in dir fits in a Unix socket address.
func SocketFits(dir string, port int) bool {
	return len(filepath.Join(dir, ".s.PGSQL."+strconv.Itoa(port))) <= maxSocketPath
}

// UsesSocket reports whether the server listens on a Unix socket in SocketDir instead of TCP.
func (in Instance) UsesSocket() bool { return in.SocketDir != "" && in.goos() != "windows" }

// socketDirSetting is SocketDir as a unix_socket_directories value: double-quoted, so a space
// or comma in the path is part of the name.
func (in Instance) socketDirSetting() string {
	return `"` + strings.ReplaceAll(in.SocketDir, `"`, `""`) + `"`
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

// InitdbArgs is initdb's command line with the password file (AdminUser's) at pwfile.
func (in Instance) InitdbArgs(pwfile string) []string {
	return []string{"-D", in.DataDir, "-U", AdminUser, "--pwfile=" + pwfile, "-A", "scram-sha-256", "-E", "UTF8", "--locale=C"}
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
	if err := privfile.Write(pwfile, []byte(in.AdminPassword+"\n")); err != nil {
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
// (`postgres`, a direct child): only the Unix socket in SocketDir and no TCP port, or, without
// SocketDir, 127.0.0.1 only and no Unix socket.
func (in Instance) ServerArgs() []string {
	if in.UsesSocket() {
		return []string{"-D", in.DataDir, "-p", strconv.Itoa(in.Port),
			"-c", "listen_addresses=", "-c", "unix_socket_directories=" + in.socketDirSetting(),
			"-c", "unix_socket_permissions=0700", "-c", "max_connections=" + strconv.Itoa(MaxConnections)}
	}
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

// safeSearchPath is the search_path of every ikemen-host connection, sent in the startup
// packet so that it overrides a per-database setting: the nakama role owns the nakama
// database and could otherwise ALTER DATABASE nakama SET search_path = public, pg_catalog and
// put its own format(), = or other functions in front of the built-in ones, to run them as
// AdminUser (a superuser) when ikemen-host next connects there.
const safeSearchPath = "pg_catalog, pg_temp"

// dsn is lib/pq's connection string for database db as user with password: over the Unix
// socket in SocketDir, or over 127.0.0.1.
func (in Instance) dsn(user, password, db string) string {
	host := "127.0.0.1"
	if in.UsesSocket() {
		host = in.SocketDir
	}
	var b strings.Builder
	for _, kv := range [][2]string{{"host", host}, {"port", strconv.Itoa(in.Port)}, {"user", user},
		{"password", password}, {"dbname", db}, {"sslmode", "disable"}, {"connect_timeout", "5"},
		{"application_name", "ikemen-host"}, {"search_path", safeSearchPath}} {
		if b.Len() > 0 {
			b.WriteByte(' ')
		}
		b.WriteString(kv[0] + "='" + strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(kv[1]) + "'")
	}
	return b.String()
}

// Address is Nakama's database address (a URL) for user with password and database db.
func (in Instance) Address(user, password, db string) string {
	u := url.URL{User: url.UserPassword(user, password), Path: "/" + db}
	q := url.Values{}
	if in.UsesSocket() {
		q.Set("host", in.SocketDir)
		q.Set("port", strconv.Itoa(in.Port))
	} else {
		u.Host = net.JoinHostPort("127.0.0.1", strconv.Itoa(in.Port))
	}
	q.Set("sslmode", "disable")
	u.RawQuery = q.Encode()
	if u.Host == "" {
		// url.URL drops the "//" of an empty host; the address needs "user:pw@/db".
		return u.User.String() + "@" + u.EscapedPath() + "?" + u.RawQuery
	}
	return strings.TrimPrefix(u.String(), "//")
}

// NakamaAddress is Nakama's database address: User on the nakama database.
func (in Instance) NakamaAddress() string { return in.Address(User, in.Password, Database) }

// openAs opens database db as user. The caller closes it.
func (in Instance) openAs(user, password, db string) (*sql.DB, error) {
	if err := in.check(); err != nil {
		return nil, err
	}
	c, err := pq.NewConnector(in.dsn(user, password, db))
	if err != nil {
		return nil, errors.New("pg: bad connection settings")
	}
	d := sql.OpenDB(c)
	d.SetMaxOpenConns(2)
	return d, nil
}

// Open opens database db as AdminUser. The caller closes it.
func (in Instance) Open(db string) (*sql.DB, error) {
	return in.openAs(AdminUser, in.AdminPassword, db)
}

// Ping connects to the postgres database once. A refused login (a cluster whose roles
// MigrateRoles has not set up yet) still means the server accepts connections.
func (in Instance) Ping(ctx context.Context) error {
	d, err := in.Open("postgres")
	if err != nil {
		return err
	}
	defer d.Close()
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	err = d.PingContext(ctx)
	if isAuthErr(err) {
		return nil
	}
	return cleanErr(err)
}

// WaitReady pings until the server answers, ctx ends, timeout passes or exited closes.
func (in Instance) WaitReady(ctx context.Context, timeout time.Duration, exited <-chan struct{}) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	t := time.NewTicker(200 * time.Millisecond)
	defer t.Stop()
	var last error
	for {
		if !in.UsesSocket() && in.CheckListener != nil {
			if err := in.CheckListener(); err != nil {
				return fmt.Errorf("pg: PostgreSQL's port: %w", err)
			}
		}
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

// EnsureDatabase creates database name, owned by User, when pg_database does not list it.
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
	if _, err := d.ExecContext(ctx, "CREATE DATABASE "+pq.QuoteIdentifier(name)+" OWNER "+pq.QuoteIdentifier(User)); err != nil {
		return cleanErr(err)
	}
	return nil
}

// resetRankedSQL are the four statements of hosting.md's ranked reset, with $1 = the game id.
var resetRankedSQL = []string{
	"DELETE FROM public.storage WHERE collection = 'ikemen_rating' AND key = $1",
	"DELETE FROM public.storage WHERE collection = 'ikemen_rating_pairs' AND value->>'game' = $1",
	"DELETE FROM public.storage WHERE collection = 'ikemen_ranking_state' AND key = $1",
	"DELETE FROM public.leaderboard_record WHERE leaderboard_id = 'ikemen_rating.' || $1",
}

// ResetRanked deletes game's ranked data (ratings, rating pairs, ranking state and leaderboard
// entries) in one transaction. Nakama must be stopped: its caches would write them back. It
// returns the number of rows deleted. It connects as User, never as AdminUser: User owns these
// tables, so module code could have put a trigger on them, and a trigger runs as whoever
// deletes the rows.
func (in Instance) ResetRanked(ctx context.Context, game string) (int64, error) {
	if !hostproto.ValidGameID(game) {
		return 0, fmt.Errorf("pg: invalid game id %q", game)
	}
	d, err := in.openAs(User, in.Password, Database)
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
