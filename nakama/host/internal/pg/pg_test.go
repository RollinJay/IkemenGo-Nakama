package pg

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/privfile"
)

const testPassword = "0123456789abcdef0123456789abcdef"

func testInstance(t *testing.T) Instance {
	t.Helper()
	root := t.TempDir()
	run := filepath.Join(root, "run")
	if err := privfile.MkdirPrivate(run); err != nil {
		t.Fatal(err)
	}
	return Instance{Root: filepath.Join(root, "postgresql"), DataDir: filepath.Join(root, "servers", "x", "pg"),
		Port: 54399, Password: testPassword, TempDir: run}
}

// TestCommandLines checks that the password is never on a command line and that PostgreSQL
// never gets a log file of its own (no -l, no logging_collector): its output goes to the
// supervisor's pipe.
func TestCommandLines(t *testing.T) {
	in := testInstance(t)
	for name, args := range map[string][]string{
		"initdb": in.InitdbArgs("/run/pw"),
		"server": in.ServerArgs(),
		"start":  in.StartArgs(),
		"stop":   in.StopArgs(),
	} {
		line := strings.Join(args, " ")
		if strings.Contains(line, testPassword) {
			t.Errorf("%s: the password is on the command line: %s", name, line)
		}
		for _, a := range args {
			if a == "-l" || strings.Contains(a, "logging_collector") || strings.Contains(a, "log_directory") {
				t.Errorf("%s: a log file option: %s", name, line)
			}
		}
	}
	for _, want := range []string{"listen_addresses=127.0.0.1", "unix_socket_directories=", "max_connections=60", "-p 54399"} {
		if !strings.Contains(strings.Join(in.ServerArgs(), " "), strings.TrimPrefix(want, "-p ")) {
			t.Errorf("server args lack %s", want)
		}
	}
	if got := strings.Join(in.InitdbArgs("/run/pw"), " "); !strings.Contains(got, "-U nakama --pwfile=/run/pw -A scram-sha-256 -E UTF8 --locale=C") {
		t.Errorf("initdb args: %s", got)
	}
	if got := strings.Join(in.StopArgs(), " "); !strings.HasPrefix(got, "stop -D ") || !strings.Contains(got, "-m fast -w") {
		t.Errorf("stop args: %s", got)
	}
	start := in.StartArgs()
	if start[0] != "start" || !strings.Contains(start[len(start)-1], "listen_addresses=127.0.0.1") {
		t.Errorf("start args: %v", start)
	}
	in.GOOS = "windows"
	if !in.UsesPGCtlStart() || !strings.HasSuffix(in.Bin("postgres"), "postgres.exe") {
		t.Error("windows start method")
	}
	in.GOOS = "linux"
	if in.UsesPGCtlStart() {
		t.Error("linux uses pg_ctl start")
	}
}

func TestEnvDropsPGVariables(t *testing.T) {
	env := strings.Join(testInstance(t).env([]string{"PATH=/bin", "PGDATA=/other", "PGPORT=5432", "pgpassword=x", "LC_ALL=de_DE"}), " ")
	if env != "PATH=/bin LC_ALL=C" {
		t.Errorf("env: %s", env)
	}
}

func TestDSN(t *testing.T) {
	in := testInstance(t)
	got := in.dsn("postgres")
	if !strings.HasPrefix(got, "postgres://nakama:"+testPassword+"@127.0.0.1:54399/postgres?") || !strings.Contains(got, "sslmode=disable") {
		t.Errorf("dsn: %s", got)
	}
}

func TestPostmasterPID(t *testing.T) {
	in := testInstance(t)
	if in.PostmasterPID() != 0 {
		t.Error("pid without a file")
	}
	os.MkdirAll(in.DataDir, 0o700)
	os.WriteFile(filepath.Join(in.DataDir, "postmaster.pid"), []byte("4242\n/data\n"), 0o600)
	if in.PostmasterPID() != 4242 {
		t.Error("pid not read")
	}
	if in.MajorVersion() != "" {
		t.Error("version without PG_VERSION")
	}
}

// TestEnsureInit runs a stand-in initdb that checks its password file: private, holding the
// password, and gone afterwards.
func TestEnsureInit(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell stand-in")
	}
	in := testInstance(t)
	bin := filepath.Join(in.Root, "bin")
	os.MkdirAll(bin, 0o755)
	script := `#!/bin/sh
set -e
data=""; pw=""
while [ $# -gt 0 ]; do
  case "$1" in
    -D) data="$2"; shift ;;
    --pwfile=*) pw="${1#--pwfile=}" ;;
  esac
  shift
done
mode=$(stat -c %a "$pw" 2>/dev/null || stat -f %Lp "$pw")
[ "$mode" = "600" ] || { echo "pwfile mode $mode"; exit 3; }
grep -q '^` + testPassword + `$' "$pw" || { echo "pwfile content"; exit 4; }
echo "$pw" > "$data/../pwfile-path"
echo 17 > "$data/PG_VERSION"
echo "initdb done"
`
	if err := os.WriteFile(filepath.Join(bin, "initdb"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := in.EnsureInit(context.Background(), &out, nil); err != nil {
		t.Fatalf("EnsureInit: %v (%s)", err, out.String())
	}
	if !strings.Contains(out.String(), "initdb done") || in.MajorVersion() != "17" {
		t.Errorf("output %q, version %q", out.String(), in.MajorVersion())
	}
	pw, _ := os.ReadFile(filepath.Join(in.DataDir, "..", "pwfile-path"))
	if _, err := os.Stat(strings.TrimSpace(string(pw))); !os.IsNotExist(err) {
		t.Errorf("the password file is still there: %v", err)
	}
	if fi, _ := os.Stat(in.DataDir); fi.Mode().Perm() != 0o700 {
		t.Errorf("data folder mode %v", fi.Mode().Perm())
	}
	// Initialized: initdb does not run again.
	os.Remove(filepath.Join(bin, "initdb"))
	if err := in.EnsureInit(context.Background(), &out, nil); err != nil {
		t.Errorf("second EnsureInit: %v", err)
	}
}

func TestEnsureInitRefuses(t *testing.T) {
	in := testInstance(t)
	os.MkdirAll(in.DataDir, 0o700)
	os.WriteFile(filepath.Join(in.DataDir, "stray"), []byte("x"), 0o600)
	if err := in.EnsureInit(context.Background(), nil, nil); err == nil || !strings.Contains(err.Error(), "not empty") {
		t.Errorf("non-empty data folder: %v", err)
	}
	bad := testInstance(t)
	bad.Password = "short"
	if err := bad.EnsureInit(context.Background(), nil, nil); err == nil {
		t.Error("short password accepted")
	}
	rel := testInstance(t)
	rel.DataDir = "pg"
	if err := rel.EnsureInit(context.Background(), nil, nil); err == nil {
		t.Error("relative data folder accepted")
	}
}

func TestResetRankedSQL(t *testing.T) {
	if len(resetRankedSQL) != 4 {
		t.Fatal("four statements")
	}
	for _, q := range resetRankedSQL {
		if !strings.Contains(q, "$1") || strings.Count(q, "$") != 1 {
			t.Errorf("statement without exactly one parameter: %s", q)
		}
	}
	in := testInstance(t)
	for _, game := range []string{"", "Bad Game", "x'; DROP TABLE storage; --"} {
		if _, err := in.ResetRanked(context.Background(), game); err == nil {
			t.Errorf("game %q accepted", game)
		}
	}
	if err := in.EnsureDatabase(context.Background(), "bad name"); err == nil {
		t.Error("bad database name accepted")
	}
}
