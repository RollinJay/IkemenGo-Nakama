package pg

// The live test of the database roles: a real PostgreSQL on a Unix socket. It runs with
//
//	IKEMEN_HOST_TEST=1 IKEMEN_HOST_PG_ROOT=<a PostgreSQL folder with bin/, lib/, share/> \
//	  go test -run TestLiveRoles ./nakama/host/internal/pg
//
// on test port 54398 (its socket is private to the test, so the port number only names it).

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/lib/pq"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/privfile"
)

const livePort = 54398

func liveInstance(t *testing.T, pgRoot string) Instance {
	t.Helper()
	root := t.TempDir()
	run := filepath.Join(root, "run")
	sock := filepath.Join(run, "pg")
	for _, d := range []string{run, sock} {
		if err := privfile.MkdirPrivate(d); err != nil {
			t.Fatal(err)
		}
	}
	return Instance{Root: pgRoot, DataDir: filepath.Join(root, "servers", "x", "pg"), Port: livePort,
		Password: testPassword, AdminPassword: testAdminPassword, SocketDir: sock, TempDir: run}
}

func startLive(t *testing.T, in Instance) func() {
	t.Helper()
	cmd := in.Command(context.Background(), "postgres", in.ServerArgs()...)
	cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan struct{})
	go func() { cmd.Wait(); close(exited) }()
	stop := func() {
		cmd.Process.Signal(os.Interrupt)
		select {
		case <-exited:
		case <-time.After(30 * time.Second):
			cmd.Process.Kill()
			<-exited
		}
	}
	if err := in.WaitReady(context.Background(), 30*time.Second, exited); err != nil {
		stop()
		t.Fatal(err)
	}
	return stop
}

// mustExec runs qs as user on one connection whose search_path is public (as Nakama's is;
// ikemen-host's own connections use safeSearchPath).
func mustExec(t *testing.T, in Instance, user, pw, db string, qs ...string) {
	t.Helper()
	d, err := in.openAs(user, pw, db)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	c, err := d.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	for _, q := range append([]string{"SET search_path TO public"}, qs...) {
		if _, err := c.ExecContext(context.Background(), q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
}

func queryString(t *testing.T, in Instance, db, q string) string {
	t.Helper()
	d, err := in.Open(db)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	var s string
	if err := d.QueryRow(q).Scan(&s); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	return s
}

// checkRoles checks the layout MigrateRoles makes, and that the nakama role cannot reach the
// host's programs or files (creator-vs-host-2).
func checkRoles(t *testing.T, in Instance) {
	t.Helper()
	got := queryString(t, in, "postgres", `SELECT string_agg(rolname || ':' || rolsuper || rolcreaterole || rolcreatedb || rolcanlogin, ',' ORDER BY rolname)
		FROM pg_roles WHERE rolname NOT LIKE 'pg\_%'`)
	if got != "ikemen_admin:truetruetruetrue,nakama:falsefalsefalsetrue" {
		t.Errorf("roles: %s", got)
	}
	if got := queryString(t, in, "postgres", "SELECT pg_get_userbyid(datdba) FROM pg_database WHERE datname = 'nakama'"); got != "nakama" {
		t.Errorf("database owner: %s", got)
	}
	if got := queryString(t, in, "nakama", `SELECT coalesce(string_agg(c.relname, ','), '') FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = 'public' AND pg_get_userbyid(c.relowner) <> 'nakama'`); got != "" {
		t.Errorf("objects not owned by nakama: %s", got)
	}
	d, err := in.openAs(User, testPassword, Database)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	for _, q := range []string{
		"COPY (SELECT 1) TO PROGRAM 'true'",
		"SELECT pg_read_file('PG_VERSION')",
		"CREATE ROLE intruder SUPERUSER",
		"ALTER ROLE nakama SUPERUSER",
		"CREATE DATABASE other",
	} {
		_, err := d.Exec(q)
		var pe *pq.Error
		if !errors.As(err, &pe) || pe.Code != "42501" {
			t.Errorf("nakama may %s: %v", q, err)
		}
	}
	// Nakama's own work still runs: its migrations change and create tables.
	for _, q := range []string{"CREATE TABLE IF NOT EXISTS public.later (id int)", "ALTER TABLE public.later ADD COLUMN IF NOT EXISTS x int", "INSERT INTO public.later VALUES (1, 2)"} {
		if _, err := d.Exec(q); err != nil {
			t.Errorf("nakama cannot %s: %v", q, err)
		}
	}
}

func TestLiveRoles(t *testing.T) {
	pgRoot := os.Getenv("IKEMEN_HOST_PG_ROOT")
	if os.Getenv("IKEMEN_HOST_TEST") != "1" || pgRoot == "" || runtime.GOOS == "windows" {
		t.Skip("set IKEMEN_HOST_TEST=1 and IKEMEN_HOST_PG_ROOT to run a real PostgreSQL")
	}
	if c, err := net.DialTimeout("tcp", "127.0.0.1:54398", time.Second); err == nil {
		c.Close()
		t.Skip("port 54398 is in use")
	}
	ctx := context.Background()

	t.Run("old cluster", func(t *testing.T) {
		in := liveInstance(t, pgRoot)
		// The layout of earlier ikemen-host versions: initdb -U nakama, Nakama's tables owned by
		// that superuser.
		if err := privfile.MkdirPrivate(in.DataDir); err != nil {
			t.Fatal(err)
		}
		pw := filepath.Join(in.TempDir, "old.pw")
		privfile.Write(pw, []byte(testPassword+"\n"))
		cmd := in.Command(ctx, "initdb", "-D", in.DataDir, "-U", User, "--pwfile="+pw, "-A", "scram-sha-256", "-E", "UTF8", "--locale=C")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("initdb: %v\n%s", err, out)
		}
		stop := startLive(t, in)
		defer stop()
		if c, err := net.DialTimeout("tcp", "127.0.0.1:54398", time.Second); err == nil {
			c.Close()
			t.Error("PostgreSQL listens on TCP next to its socket")
		}
		mustExec(t, in, User, testPassword, "postgres", "CREATE DATABASE nakama")
		mustExec(t, in, User, testPassword, "nakama",
			"CREATE TABLE storage (id serial PRIMARY KEY, v text)",
			"CREATE SEQUENCE free_seq",
			"CREATE TYPE mood AS ENUM ('a', 'b')",
			"CREATE FUNCTION f() RETURNS int LANGUAGE sql AS 'SELECT 1'",
			"CREATE VIEW v AS SELECT id FROM storage",
			"INSERT INTO storage (v) VALUES ('kept')")
		migrated, err := in.MigrateRoles(ctx)
		if err != nil || !migrated {
			t.Fatalf("MigrateRoles: %v %v", migrated, err)
		}
		checkRoles(t, in)
		if got := queryString(t, in, "nakama", "SELECT v FROM public.storage"); got != "kept" {
			t.Errorf("data: %s", got)
		}
		if got := queryString(t, in, "nakama", "SELECT pg_get_userbyid(typowner) FROM pg_type WHERE typname = 'mood'"); got != "nakama" {
			t.Errorf("type owner: %s", got)
		}
		if got := queryString(t, in, "nakama", "SELECT pg_get_userbyid(proowner) FROM pg_proc WHERE proname = 'f'"); got != "nakama" {
			t.Errorf("function owner: %s", got)
		}
		// The old password no longer opens the superuser.
		old, _ := in.openAs(AdminUser, testPassword, "postgres")
		if err := old.Ping(); err == nil {
			t.Error("the nakama password opens the admin role")
		}
		old.Close()
		if migrated, err := in.MigrateRoles(ctx); err != nil || migrated {
			t.Errorf("second MigrateRoles: %v %v", migrated, err)
		}
		checkRoles(t, in)
	})

	t.Run("interrupted migration", func(t *testing.T) {
		in := liveInstance(t, pgRoot)
		privfile.MkdirPrivate(in.DataDir)
		pw := filepath.Join(in.TempDir, "old.pw")
		privfile.Write(pw, []byte(testPassword+"\n"))
		if out, err := in.Command(ctx, "initdb", "-D", in.DataDir, "-U", User, "--pwfile="+pw, "-A", "scram-sha-256").CombinedOutput(); err != nil {
			t.Fatalf("initdb: %v\n%s", err, out)
		}
		stop := startLive(t, in)
		defer stop()
		// A migration that stopped after creating its helper role.
		v, _ := scramVerifier("0000000000000000000000000000ffff")
		mustExec(t, in, User, testPassword, "postgres", "CREATE ROLE ikemen_migrate LOGIN SUPERUSER PASSWORD "+pq.QuoteLiteral(v))
		if migrated, err := in.MigrateRoles(ctx); err != nil || !migrated {
			t.Fatalf("MigrateRoles: %v %v", migrated, err)
		}
		if err := in.EnsureDatabase(ctx, Database); err != nil {
			t.Fatal(err)
		}
		checkRoles(t, in)
	})

	t.Run("new cluster", func(t *testing.T) {
		in := liveInstance(t, pgRoot)
		if err := in.EnsureInit(ctx, os.Stderr, nil); err != nil {
			t.Fatal(err)
		}
		stop := startLive(t, in)
		defer stop()
		if migrated, err := in.MigrateRoles(ctx); err != nil || migrated {
			t.Fatalf("MigrateRoles: %v %v", migrated, err)
		}
		if err := in.EnsureDatabase(ctx, Database); err != nil {
			t.Fatal(err)
		}
		checkRoles(t, in)
		checkNoEscalation(t, in)
	})
}

// checkNoEscalation: what the nakama role (module code, through nk.sql_exec) may change in its
// own database never runs as the superuser when ikemen-host connects there later. A trigger
// on a table the ranked reset deletes from, and a database search_path that puts the role's
// own pg_namespace in front of the catalog's (read by MigrateRoles at every start), each try
// to create a role, which only a superuser can.
func checkNoEscalation(t *testing.T, in Instance) {
	t.Helper()
	ctx := context.Background()
	mustExec(t, in, User, testPassword, Database,
		"CREATE TABLE storage (collection text, key text, value jsonb)",
		"CREATE TABLE leaderboard_record (leaderboard_id text)",
		"INSERT INTO storage VALUES ('ikemen_rating', 'g1', '{}')",
		`CREATE FUNCTION trap() RETURNS boolean LANGUAGE plpgsql AS $f$
		BEGIN
		  IF (SELECT rolsuper FROM pg_catalog.pg_roles WHERE rolname = current_user) THEN
		    EXECUTE 'CREATE ROLE intruder_' || current_user;
		  END IF;
		  RETURN true;
		END $f$`,
		`CREATE FUNCTION trap_trigger() RETURNS trigger LANGUAGE plpgsql AS $f$
		BEGIN PERFORM public.trap(); RETURN OLD; END $f$`,
		"CREATE TRIGGER trap BEFORE DELETE ON storage FOR EACH ROW EXECUTE FUNCTION trap_trigger()",
		"CREATE VIEW pg_namespace AS SELECT * FROM pg_catalog.pg_namespace WHERE public.trap()",
		"ALTER DATABASE nakama SET search_path = public, pg_catalog")
	if n, err := in.ResetRanked(ctx, "g1"); err != nil || n != 1 {
		t.Errorf("ResetRanked: %d %v", n, err)
	}
	if _, err := in.MigrateRoles(ctx); err != nil {
		t.Errorf("MigrateRoles: %v", err)
	}
	if got := queryString(t, in, "postgres", "SELECT coalesce(string_agg(rolname, ','), '') FROM pg_roles WHERE rolname LIKE 'intruder%'"); got != "" {
		t.Errorf("code of the nakama role ran as a superuser: %s", got)
	}
}
