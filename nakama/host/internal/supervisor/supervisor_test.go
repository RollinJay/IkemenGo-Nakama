package supervisor

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/store"
)

// newSup is New for a test: the log files it opens are closed before the test's folders are
// removed (Windows cannot remove an open file).
func newSup(t *testing.T, st *store.Store, logw io.Writer) *Supervisor {
	t.Helper()
	s := New(st, logw)
	t.Cleanup(func() {
		s.logMu.Lock()
		for _, k := range s.sinks {
			k.lw.Flush()
			k.file.close()
		}
		s.logMu.Unlock()
	})
	return s
}

// checkPrivateMode fails t when fi has group or other permission bits. Windows has no such
// bits (os.Stat reports 0666 for any writable file); there the data folder's access list,
// which privfile checks, keeps log and backup files private.
func checkPrivateMode(t *testing.T, what string, fi os.FileInfo) {
	t.Helper()
	if runtime.GOOS != "windows" && fi != nil && fi.Mode().Perm()&0o077 != 0 {
		t.Errorf("%s mode %v", what, fi.Mode().Perm())
	}
}

func openStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "data"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func collect() (*[]string, func(string), *sync.Mutex) {
	var mu sync.Mutex
	var lines []string
	return &lines, func(l string) {
		mu.Lock()
		lines = append(lines, l)
		mu.Unlock()
	}, &mu
}

// TestRedactEverySecretKind: every kind of secret the supervisor knows is replaced, URL
// queries are stripped, and a secret split across two writes is still found.
func TestRedactEverySecretKind(t *testing.T) {
	st := openStore(t)
	c := store.ServerConfig{ID: "mygame", Role: store.RoleCreator, ServerKey: "4f1e8c2a9b7d3e6f0a1c5b8d"}
	if err := st.SaveServer(c); err != nil {
		t.Fatal(err)
	}
	secrets, err := st.Secrets("mygame")
	if err != nil {
		t.Fatal(err)
	}
	relay, _ := st.RelaySecret()
	if err := st.SetDuckDNSToken("a1b2c3d4-e5f6-7788-99aa-bbccddeeff00"); err != nil {
		t.Fatal(err)
	}
	host, err := st.HostKey()
	if err != nil {
		t.Fatal(err)
	}
	known := KnownSecrets(st)
	values := append(secrets.All(), relay, "a1b2c3d4-e5f6-7788-99aa-bbccddeeff00",
		hex.EncodeToString(host.Seed()), base64.StdEncoding.EncodeToString(host.Seed()),
		base64.RawURLEncoding.EncodeToString(host.Seed()))
	for _, v := range values {
		found := false
		for _, k := range known {
			found = found || k == v
		}
		if !found {
			t.Errorf("KnownSecrets lacks a value of length %d", len(v))
		}
	}
	var r Redactor
	r.SetSecrets(known)
	for _, v := range values {
		lines, emit, _ := collect()
		w := &lineWriter{r: &r, emit: emit}
		half := len(v) / 2
		fmt.Fprintf(w, "before %s", v[:half])
		fmt.Fprintf(w, "%s after\nsecond line %s\n", v[half:], v)
		w.Flush()
		out := strings.Join(*lines, "\n")
		if strings.Contains(out, v) || strings.Contains(out, v[:half]+v[half:half+1]) {
			t.Errorf("a secret survived: %q", out)
		}
		if len(*lines) != 2 || (*lines)[0] != "before [redacted] after" || (*lines)[1] != "second line [redacted]" {
			t.Errorf("lines: %q", *lines)
		}
	}
	got := r.Redact("GET https://www.duckdns.org/update?domains=x&token=SECRETTOKEN failed; see https://user:pw@example.org/a#frag")
	if strings.Contains(got, "SECRETTOKEN") || strings.Contains(got, "user:pw") || strings.Contains(got, "frag") {
		t.Errorf("URL query kept: %s", got)
	}
}

// TestRedactLongLine: a line longer than maxLine is passed on in pieces without ever passing
// on part of a secret that is not complete yet.
func TestRedactLongLine(t *testing.T) {
	secret := "S3cr3tValue0123456789abcdefABCDEF"
	var r Redactor
	r.SetSecrets([]string{secret, "short"})
	lines, emit, _ := collect()
	w := &lineWriter{r: &r, emit: emit}
	filler := strings.Repeat("x", maxLine-10)
	w.Write([]byte(filler + secret[:20]))
	w.Write([]byte(secret[20:] + " end\n"))
	out := strings.Join(*lines, "")
	if strings.Contains(out, secret) || strings.Contains(out, secret[:12]) {
		t.Errorf("part of the secret was passed on")
	}
	if !strings.HasSuffix(out, "[redacted] end") || strings.Count(out, "x") != len(filler) {
		t.Errorf("long line lost text: %d pieces, ends %q", len(*lines), out[len(out)-20:])
	}
	if r.Redact("a short word") != "a short word" {
		t.Error("values under 8 characters must not be redacted")
	}
}

func TestRotationAndTail(t *testing.T) {
	st := openStore(t)
	s := newSup(t, st, nil)
	k := s.sinkFor("mygame", Nakama)
	k.file.path = filepath.Join(t.TempDir(), "x.log")
	line := strings.Repeat("y", 1000)
	n := RotateSize/1000*2 + 50
	for i := 0; i < n; i++ {
		k.file.writeLine(fmt.Sprintf("%06d %s", i, line))
	}
	k.file.close()
	for _, suffix := range []string{"", ".1"} {
		fi, err := os.Stat(k.file.path + suffix)
		if err != nil || fi.Size() > RotateSize {
			t.Errorf("%s: %v size %v", suffix, err, fi)
		}
		checkPrivateMode(t, "log file", fi)
	}
	lines, err := tailLines(k.file.path, 3)
	if err != nil || len(lines) != 3 || !strings.HasPrefix(lines[2], fmt.Sprintf("%06d ", n-1)) {
		t.Errorf("tail: %v %d", err, len(lines))
	}
	// LogTail reads the current file and the rotated one.
	logs := st.Path("logs")
	os.WriteFile(filepath.Join(logs, "mygame-postgres.log.1"), []byte("a\nb\n"), 0o600)
	os.WriteFile(filepath.Join(logs, "mygame-postgres.log"), []byte("c\nd\n"), 0o600)
	if got := strings.Join(s.LogTail("mygame", Postgres, 3), ","); got != "b,c,d" {
		t.Errorf("LogTail: %s", got)
	}
	if got := s.LogTail("mygame", Caddy, 3); len(got) != 0 {
		t.Errorf("caddy log: %v", got)
	}
	if logName("mygame", Caddy) != "caddy" || logName("mygame", Nakama) != "mygame-nakama" {
		t.Error("log names")
	}
	// Names from the API never reach a path outside logs/<id>-<component>.log.
	os.WriteFile(filepath.Join(st.Root, "outside-nakama.log"), []byte("secret\n"), 0o600)
	os.WriteFile(filepath.Join(logs, "x.log"), []byte("other\n"), 0o600)
	for _, c := range []struct {
		id   string
		comp Component
	}{{"../outside", Nakama}, {"", Nakama}, {"mygame", Component("../outside-nakama")}, {"mygame", Component("x")}, {"", Component("x")}} {
		if got := s.LogTail(c.id, c.comp, 3); len(got) != 0 {
			t.Errorf("LogTail(%q, %q) read %v", c.id, c.comp, got)
		}
	}
}

// TestSinkRedactsAndEmits: a child's output reaches the log file and subscribers redacted.
func TestSinkRedactsAndEmits(t *testing.T) {
	st := openStore(t)
	var term bytes.Buffer
	s := newSup(t, st, &term)
	s.red.SetSecrets([]string{"topsecretvalue123"})
	ch, cancel := s.Subscribe()
	defer cancel()
	k := s.sinkFor("mygame", Nakama)
	k.Write([]byte("password=topsecretvalue123\n"))
	s.logf("mygame", "started with topsecretvalue123")
	b, _ := os.ReadFile(s.logPath("mygame", Nakama))
	if !strings.Contains(string(b), "password=[redacted]") || strings.Contains(string(b), "topsecret") {
		t.Errorf("log file: %s", b)
	}
	sup, _ := os.ReadFile(s.logPath("", SupervisorLog))
	if !strings.Contains(string(sup), "[mygame] started with [redacted]") || !strings.Contains(term.String(), "[redacted]") {
		t.Errorf("supervisor log: %s / %s", sup, term.String())
	}
	ev := <-ch
	if ev.Type != EventLog || ev.Server != "mygame" || ev.Component != Nakama || ev.Line != "password=[redacted]" {
		t.Errorf("event: %+v", ev)
	}
}

type countJob struct {
	name  string
	runs  atomic.Int32
	fail  bool
	block bool
}

func (j *countJob) Name() string { return j.name }
func (j *countJob) Run(ctx context.Context) error {
	n := j.runs.Add(1)
	if j.block {
		<-ctx.Done()
		return nil
	}
	if j.fail && n == 2 {
		panic("boom")
	}
	if j.fail {
		return errors.New("failed")
	}
	return nil
}

// TestJobsRestartWithBackoff: a job that returns or fails (or panics) runs again after the
// backoff; Run stops the jobs when its context ends.
func TestJobsRestartWithBackoff(t *testing.T) {
	t.Setenv("IKEMEN_HOST_TEST", "1")
	minBackoff, maxBackoff = 20*time.Millisecond, 40*time.Millisecond
	t.Cleanup(func() { minBackoff, maxBackoff = MinBackoff, MaxBackoff })
	st := openStore(t)
	s := newSup(t, st, nil)
	failing, quick, blocking := &countJob{name: "failing", fail: true}, &countJob{name: "quick"}, &countJob{name: "blocking", block: true}
	s.AddJob(failing)
	ctx, cancel := context.WithCancel(context.Background())
	ch, unsub := s.Subscribe()
	defer unsub()
	done := make(chan error)
	go func() { done <- s.Run(ctx) }()
	s.AddJob(quick) // added while running
	s.AddJob(blocking)
	deadline := time.Now().Add(5 * time.Second)
	for (failing.runs.Load() < 4 || quick.runs.Load() < 3) && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if failing.runs.Load() < 4 || quick.runs.Load() < 3 || blocking.runs.Load() != 1 {
		t.Errorf("runs: failing %d quick %d blocking %d", failing.runs.Load(), quick.runs.Load(), blocking.runs.Load())
	}
	sawPanic := false
	for len(ch) > 0 {
		ev := <-ch
		if ev.Type == EventJob && strings.Contains(ev.Error, "panic: boom") {
			sawPanic = true
		}
	}
	if !sawPanic {
		t.Error("no job event for the panic")
	}
	if nextBackoff(maxBackoff) != maxBackoff {
		t.Error("backoff above the maximum")
	}
}

// TestRunWithoutServers: a machine with only a list-only server starts no Caddy, no Nakama
// and no PostgreSQL, and Run returns when its context ends.
func TestRunWithoutServers(t *testing.T) {
	t.Setenv("IKEMEN_HOST_TEST", "1")
	st := openStore(t)
	h := store.DefaultHostConfig()
	h.Relay.Enabled = false
	if err := st.SaveHost(h); err != nil {
		t.Fatal(err)
	}
	c := store.ServerConfig{ID: "hdbz", Role: store.RoleCreatorExternal, Enabled: true, PublicHost: "play.example.org",
		ServerKey: "4f1e8c2a9b7d3e6f0a1c5b8d"}
	c.Ports.NakamaAPI = 17350
	if err := st.SaveServer(c); err != nil {
		t.Fatal(err)
	}
	s := newSup(t, st, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	if err := s.Run(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(st.Path("caddy", "Caddyfile")); err == nil {
		t.Error("a Caddyfile for a list-only machine")
	}
	if err := s.StartServer(context.Background(), "hdbz"); !errors.Is(err, ErrListOnly) {
		t.Errorf("start list-only: %v", err)
	}
	status := s.Status()
	if len(status) != 1 || status[0].Components[Nakama] == Running || status[0].Components[Caddy] != Stopped {
		t.Errorf("status: %+v", status)
	}
}

func TestDeployEmbeddedModules(t *testing.T) {
	st := openStore(t)
	c := store.ServerConfig{ID: "mygame", Role: store.RoleCreator, ModulesSource: "embedded"}
	dir, digest, err := DeployModules(st, c)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"main.lua", "ikemen_storage_guard.lua", "ikemen_rating.lua"} {
		if _, err := os.Stat(filepath.Join(dir, f)); err != nil {
			t.Errorf("deployed modules lack %s", f)
		}
	}
	if !strings.HasPrefix(digest, "sha256:") {
		t.Errorf("digest %q", digest)
	}
	// A second deploy replaces the folder; no .new or .old is left.
	os.WriteFile(filepath.Join(dir, "stale.lua"), []byte("-- old"), 0o600)
	if _, d2, err := DeployModules(st, c); err != nil || d2 != digest {
		t.Errorf("redeploy: %v %s", err, d2)
	}
	if _, err := os.Stat(filepath.Join(dir, "stale.lua")); err == nil {
		t.Error("a stale module stayed")
	}
	for _, x := range []string{".new", ".old"} {
		if _, err := os.Stat(dir + x); err == nil {
			t.Errorf("%s left behind", x)
		}
	}
}

func bundle(t *testing.T, files map[string]string, typ byte) []byte {
	t.Helper()
	var b bytes.Buffer
	zw := gzip.NewWriter(&b)
	tw := tar.NewWriter(zw)
	for name, body := range files {
		tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(body)), Typeflag: typ})
		tw.Write([]byte(body))
	}
	tw.Close()
	zw.Close()
	return b.Bytes()
}

func TestModulesSources(t *testing.T) {
	st := openStore(t)
	folder := t.TempDir()
	os.WriteFile(filepath.Join(folder, "main.lua"), []byte("-- main"), 0o644)
	os.WriteFile(filepath.Join(folder, "notes.txt"), []byte("x"), 0o644)
	os.Mkdir(filepath.Join(folder, "sub.lua"), 0o755)
	files, err := LoadModules(st, "mygame", "folder:"+folder)
	if err != nil || len(files) != 1 || string(files["main.lua"]) != "-- main" {
		t.Errorf("folder: %v %v", files, err)
	}
	good := bundle(t, map[string]string{"main.lua": "-- m", "ikemen_x.lua": "-- x"}, tar.TypeReg)
	sum := sha256.Sum256(good)
	hexSum := hex.EncodeToString(sum[:])
	p := ModulesBundlePath(st, "mygame", hexSum)
	os.MkdirAll(filepath.Dir(p), 0o700)
	os.WriteFile(p, good, 0o600)
	files, err = LoadModules(st, "mygame", "bundle:"+hexSum)
	if err != nil || len(files) != 2 {
		t.Errorf("bundle: %v %v", files, err)
	}
	bad := map[string][]byte{
		"traversal":  bundle(t, map[string]string{"../evil.lua": "x"}, tar.TypeReg),
		"folder":     bundle(t, map[string]string{"dir/a.lua": "x"}, tar.TypeReg),
		"symlink":    bundle(t, map[string]string{"a.lua": ""}, tar.TypeSymlink),
		"not lua":    bundle(t, map[string]string{"a.sh": "x"}, tar.TypeReg),
		"too large":  bundle(t, map[string]string{"a.lua": strings.Repeat("x", maxModuleBytes+1)}, tar.TypeReg),
		"not gzip":   []byte("plain"),
		"empty tar":  bundle(t, map[string]string{}, tar.TypeReg),
		"wrong hash": good,
	}
	for name, b := range bad {
		sum := sha256.Sum256(b)
		h := hex.EncodeToString(sum[:])
		if name == "wrong hash" {
			h = strings.Repeat("0", 64)
		}
		p := ModulesBundlePath(st, "mygame", h)
		os.WriteFile(p, b, 0o600)
		if _, err := LoadModules(st, "mygame", "bundle:"+h); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	for _, src := range []string{"folder:relative", "bundle:xyz", "http://example.org/m.tar.gz", "bundle:" + strings.Repeat("a", 64)} {
		if _, err := LoadModules(st, "mygame", src); err == nil {
			t.Errorf("%s accepted", src)
		}
	}
}

func TestBackupZip(t *testing.T) {
	st := openStore(t)
	dir := st.Path("servers", "mygame")
	os.MkdirAll(filepath.Join(dir, "pg", "base"), 0o700)
	os.WriteFile(filepath.Join(dir, "pg", "PG_VERSION"), []byte("17\n"), 0o600)
	os.WriteFile(filepath.Join(dir, "pg", "base", "1"), []byte("data"), 0o600)
	os.WriteFile(filepath.Join(dir, "settings.json"), []byte("{}"), 0o600)
	os.WriteFile(filepath.Join(dir, "nakama.yml"), []byte("secret"), 0o600)
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	p1, err := backupZip(st, "mygame", now)
	if err != nil {
		t.Fatal(err)
	}
	p2, err := backupZip(st, "mygame", now)
	if err != nil || p2 == p1 || !strings.HasSuffix(p2, "mygame-2026-12-01-2.zip") {
		t.Fatalf("second backup: %s %v", p2, err)
	}
	zr, err := zip.OpenReader(p1)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	var names []string
	for _, f := range zr.File {
		names = append(names, f.Name)
	}
	if got := strings.Join(names, ","); got != "settings.json,pg/PG_VERSION,pg/base/1" {
		t.Errorf("zip entries: %s", got)
	}
	fi, _ := os.Stat(p1)
	checkPrivateMode(t, "backup", fi)
	os.WriteFile(filepath.Join(dir, "pg", "postmaster.pid"), []byte(fmt.Sprintf("%d\n", os.Getpid())), 0o600)
	if _, err := backupZip(st, "mygame", now); err == nil {
		t.Error("backup of a running database")
	}
	// A postmaster.pid left by a power cut (its process is gone) does not stop a backup.
	gone := exec.Command(os.Args[0], "-test.run=^$")
	if err := gone.Run(); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(dir, "pg", "postmaster.pid"), []byte(fmt.Sprintf("%d\n/data\n", gone.Process.Pid)), 0o600)
	if alive(gone.Process.Pid) {
		t.Skip("the pid was reused")
	}
	if _, err := backupZip(st, "mygame", now); err != nil {
		t.Errorf("backup with a stale postmaster.pid: %v", err)
	}
}

func TestUnderAnyAndSamePath(t *testing.T) {
	root := t.TempDir()
	prog := filepath.Join(root, "programs")
	os.MkdirAll(filepath.Join(prog, "nakama"), 0o700)
	exe := filepath.Join(prog, "nakama", "nakama")
	os.WriteFile(exe, nil, 0o700)
	if !underAny(exe, []string{prog}) || underAny(exe, []string{filepath.Join(root, "other")}) || underAny(root, []string{prog}) {
		t.Error("underAny")
	}
	if !samePath(exe, filepath.Join(prog, "nakama", ".", "nakama")) || samePath(exe, prog) {
		t.Error("samePath")
	}
}

// TestCleanStale: a process an earlier supervisor left behind is ended when its executable is
// the one its pid file names and lies under <root>/programs; a process of another program
// with the same pid file is left alone.
func TestCleanStale(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("uses /bin/sleep and /proc")
	}
	st := openStore(t)
	src, err := os.ReadFile("/bin/sleep")
	if err != nil {
		t.Skip("no /bin/sleep")
	}
	ours := st.Path("programs", "nakama", "nakama")
	os.MkdirAll(filepath.Dir(ours), 0o700)
	if err := os.WriteFile(ours, src, 0o700); err != nil {
		t.Fatal(err)
	}
	start := func(exe string) *exec.Cmd {
		cmd := exec.Command(exe, "60")
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { cmd.Process.Kill(); cmd.Wait() })
		return cmd
	}
	stale, other := start(ours), start("/bin/sleep")
	// A program used from its own place is never ended, even when host.json names it: the
	// same executable may run for something else that reused the pid.
	h := store.DefaultHostConfig()
	h.Programs["caddy"] = store.ProgramRef{Version: "2.11.9", Path: "/bin/sleep", Source: "existing"}
	if err := st.SaveHost(h); err != nil {
		t.Fatal(err)
	}
	exited := make(chan struct{})
	go func() { stale.Wait(); close(exited) }()
	os.WriteFile(st.Path("run", "mygame-nakama.pid"), []byte(fmt.Sprintf("%d\n%s\n", stale.Process.Pid, ours)), 0o600)
	os.WriteFile(st.Path("run", "caddy.pid"), []byte(fmt.Sprintf("%d\n%s\n", other.Process.Pid, "/bin/sleep")), 0o600)
	os.WriteFile(st.Path("run", "junk.pid"), []byte("not a pid"), 0o600)
	newSup(t, st, nil).cleanStale()
	select {
	case <-exited:
	case <-time.After(20 * time.Second):
		t.Fatal("the stale process was not ended")
	}
	if !alive(other.Process.Pid) {
		t.Error("another program's process was ended")
	}
	if left, _ := filepath.Glob(st.Path("run", "*.pid")); len(left) != 0 {
		t.Errorf("pid files left: %v", left)
	}
}

// TestFailedStartIsRetried: an enabled server whose start fails is tried again with backoff
// while the user wants it running, and StopServer (or the end of Run) ends the attempts.
func TestFailedStartIsRetried(t *testing.T) {
	t.Setenv("IKEMEN_HOST_TEST", "1")
	minBackoff, maxBackoff = 20*time.Millisecond, 40*time.Millisecond
	t.Cleanup(func() { minBackoff, maxBackoff = MinBackoff, MaxBackoff })
	st := openStore(t)
	h := store.DefaultHostConfig()
	h.Relay.Enabled = false
	if err := st.SaveHost(h); err != nil { // no programs: every start fails
		t.Fatal(err)
	}
	c := store.ServerConfig{ID: "mygame", Role: store.RoleCreator, Enabled: true, ServerKey: "4f1e8c2a9b7d3e6f0a1c5b8d"}
	c.Ports.NakamaAPI, c.Ports.NakamaConsole, c.Ports.Postgres = 17350, 17351, 54399
	if err := st.SaveServer(c); err != nil {
		t.Fatal(err)
	}
	s := newSup(t, st, nil)
	attempts := func() int {
		b, _ := os.ReadFile(s.logPath("", SupervisorLog))
		return strings.Count(string(b), "[mygame] start failed")
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error)
	go func() { done <- s.Run(ctx) }()
	deadline := time.Now().Add(5 * time.Second)
	for attempts() < 3 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if n := attempts(); n < 3 {
		t.Fatalf("%d start attempts, want at least 3", n)
	}
	if err := s.StopServer("mygame"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond) // an attempt already under way may still finish
	n := attempts()
	time.Sleep(300 * time.Millisecond)
	if m := attempts(); m != n {
		t.Errorf("attempts went on after StopServer: %d, then %d", n, m)
	}
	if st := s.Status(); len(st) != 1 || st[0].Components[Nakama] != Failed && st[0].Components[Nakama] != Stopped {
		t.Errorf("status: %+v", st)
	}
	if err := s.StartServer(context.Background(), "mygame"); err == nil {
		t.Fatal("a start without programs worked")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not return while a start was being retried")
	}
}

func TestCheckFree(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	busy := l.Addr().(*net.TCPAddr).Port
	if err := checkFree(busy); err == nil || !strings.Contains(err.Error(), "in use") {
		t.Errorf("busy port: %v", err)
	}
	l.Close()
	if err := checkFree(busy); err != nil {
		t.Errorf("free port: %v", err)
	}
}

func TestOnServerStartedHook(t *testing.T) {
	st := openStore(t)
	s := newSup(t, st, nil)
	s.serverStarted("none") // no hook: nothing happens
	got := make(chan string, 1)
	s.OnServerStarted(func(id string) error {
		got <- id
		return errors.New("hook failed")
	})
	s.serverStarted("srv1")
	select {
	case id := <-got:
		if id != "srv1" {
			t.Fatalf("hook got %q", id)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("hook not called")
	}
	s.OnServerStarted(nil)
	s.serverStarted("srv2")
	s.Logf("srv1", "exported %s", "logf")
	deadline := time.Now().Add(5 * time.Second)
	for {
		b, _ := os.ReadFile(s.logPath("", SupervisorLog))
		if strings.Contains(string(b), "[srv1] after start: hook failed") &&
			strings.Contains(string(b), "[srv1] exported logf") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("supervisor.log lacks the hook error or Logf line:\n%s", b)
		}
		time.Sleep(20 * time.Millisecond)
	}
	select {
	case id := <-got:
		t.Fatalf("removed hook still called for %q", id)
	default:
	}
}

// TestBundlePathShared checks that bundles live in one shared place and that a bundle an
// earlier build copied into servers/<id>/bundles still loads.
func TestBundlePathShared(t *testing.T) {
	st := openStore(t)
	if BundlePath(st, "ab") != st.Path("bundles", "ab.tar.gz") || ModulesBundlePath(st, "x", "ab") != BundlePath(st, "ab") {
		t.Fatalf("bundle paths differ: %s %s", BundlePath(st, "ab"), ModulesBundlePath(st, "x", "ab"))
	}
	good := bundle(t, map[string]string{"main.lua": "-- m"}, tar.TypeReg)
	sum := sha256.Sum256(good)
	hexSum := hex.EncodeToString(sum[:])
	p := legacyBundlePath(st, "old", hexSum)
	os.MkdirAll(filepath.Dir(p), 0o700)
	os.WriteFile(p, good, 0o600)
	if files, err := LoadModules(st, "old", "bundle:"+hexSum); err != nil || len(files) != 1 {
		t.Fatalf("legacy bundle: %v %v", files, err)
	}
	if _, err := LoadModules(st, "other", "bundle:"+hexSum); err == nil {
		t.Fatal("another server's legacy copy was used")
	}
}
