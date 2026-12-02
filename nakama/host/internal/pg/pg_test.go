package pg

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/privfile"
)

const (
	testPassword      = "0123456789abcdef0123456789abcdef"
	testAdminPassword = "fedcba9876543210fedcba9876543210"
)

func testInstance(t *testing.T) Instance {
	t.Helper()
	root := t.TempDir()
	run := filepath.Join(root, "run")
	if err := privfile.MkdirPrivate(run); err != nil {
		t.Fatal(err)
	}
	return Instance{Root: filepath.Join(root, "postgresql"), DataDir: filepath.Join(root, "servers", "x", "pg"),
		Port: 54399, Password: testPassword, AdminPassword: testAdminPassword, TempDir: run}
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
		if strings.Contains(line, testPassword) || strings.Contains(line, testAdminPassword) {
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
	if got := strings.Join(in.InitdbArgs("/run/pw"), " "); !strings.Contains(got, "-U ikemen_admin --pwfile=/run/pw -A scram-sha-256 -E UTF8 --locale=C") {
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
	got := in.dsn(AdminUser, testAdminPassword, "postgres")
	want := "host='127.0.0.1' port='54399' user='ikemen_admin' password='" + testAdminPassword + "' dbname='postgres' sslmode='disable'"
	if !strings.HasPrefix(got, want) {
		t.Errorf("dsn: %s", got)
	}
	if got := in.dsn("u", `a'b\c`, "d"); !strings.Contains(got, `password='a\'b\\c'`) {
		t.Errorf("quoting: %s", got)
	}
	in.SocketDir, in.GOOS = "/data/My Root/run/pg", "linux"
	if got := in.dsn(User, testPassword, "nakama"); !strings.HasPrefix(got, "host='/data/My Root/run/pg' port='54399' user='nakama'") {
		t.Errorf("socket dsn: %s", got)
	}
	if got := in.NakamaAddress(); got != "nakama:"+testPassword+"@/nakama?host=%2Fdata%2FMy+Root%2Frun%2Fpg&port=54399&sslmode=disable" {
		t.Errorf("socket address: %s", got)
	}
	in.GOOS = "windows" // never a socket there
	if got := in.NakamaAddress(); got != "nakama:"+testPassword+"@127.0.0.1:54399/nakama?sslmode=disable" {
		t.Errorf("windows address: %s", got)
	}
}

// TestSocketServerArgs: with a socket folder PostgreSQL listens on no TCP address at all
// (host-machine-4: nothing another local user could bind first), only on a 0700 socket.
func TestSocketServerArgs(t *testing.T) {
	in := testInstance(t)
	in.SocketDir, in.GOOS = `/data/a "b"/run/pg`, "linux"
	got := strings.Join(in.ServerArgs(), "\x00")
	for _, want := range []string{"listen_addresses=\x00", `unix_socket_directories="/data/a ""b""/run/pg"`, "unix_socket_permissions=0700"} {
		if !strings.Contains(got+"\x00", want) {
			t.Errorf("socket server args lack %q: %q", want, got)
		}
	}
	if strings.Contains(got, "127.0.0.1") {
		t.Errorf("socket server args still listen on TCP: %q", got)
	}
	in.SocketDir = "run/pg"
	if err := in.check(); err == nil {
		t.Error("relative socket folder accepted")
	}
	if !SocketFits("/home/someone/.local/share/ikemen-host/run/pg", 65535) || SocketFits("/"+strings.Repeat("x", 90), 5432) {
		t.Error("SocketFits")
	}
}

// TestScramVerifier checks the verifier against PostgreSQL's format and RFC 7677's test
// vector (password "pencil", salt W22ZaJ0SNY7soEsUEjb6gQ==, 4096 iterations).
func TestScramVerifier(t *testing.T) {
	v, err := scramVerifier(testPassword)
	if err != nil || !regexp.MustCompile(`^SCRAM-SHA-256\$4096:[A-Za-z0-9+/]{22}==\$[A-Za-z0-9+/]{43}=:[A-Za-z0-9+/]{43}=$`).MatchString(v) {
		t.Fatalf("verifier %q: %v", v, err)
	}
	if strings.Contains(v, testPassword) {
		t.Error("the verifier holds the password")
	}
	if w, _ := scramVerifier(testPassword); w == v {
		t.Error("the salt is not random")
	}
	salt, _ := base64.StdEncoding.DecodeString("W22ZaJ0SNY7soEsUEjb6gQ==")
	salted, _ := pbkdf2.Key(sha256.New, "pencil", salt, 4096, 32)
	h := hmac.New(sha256.New, salted)
	h.Write([]byte("Client Key"))
	stored := sha256.Sum256(h.Sum(nil))
	if base64.StdEncoding.EncodeToString(stored[:]) != "WG5d8oPm3OtcPnkdi4Uo7BkeZkBFzpcXkuLmtbsT4qY=" {
		t.Error("StoredKey differs from RFC 7677")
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
grep -q '^` + testAdminPassword + `$' "$pw" || { echo "pwfile content"; exit 4; }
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

// WaitReady over TCP stops at once when CheckListener finds another user's listener, before
// any login (which would carry the admin password) is tried.
func TestWaitReadyCheckListener(t *testing.T) {
	in := testInstance(t)
	calls := 0
	in.CheckListener = func() error { calls++; return errors.New("another user's program") }
	err := in.WaitReady(context.Background(), 5*time.Second, nil)
	if err == nil || !strings.Contains(err.Error(), "another user's program") || calls != 1 {
		t.Fatalf("WaitReady: %v (%d checks)", err, calls)
	}
}
