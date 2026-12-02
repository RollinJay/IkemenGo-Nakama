package cli

import (
	"bufio"
	"bytes"
	"context"
	"flag"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/api"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/store"
)

// syncBuf is a goroutine-safe output buffer.
type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

type testIO struct {
	out, err syncBuf
	opened   []string
	mu       sync.Mutex
}

func (io *testIO) env(tty bool) Env {
	return Env{Stdin: strings.NewReader(""), Stdout: &io.out, Stderr: &io.err, Version: "test",
		Desktop: []byte("[Desktop Entry]\nExec=ikemen-host\nTerminal=true\n"),
		OpenBrowser: func(u string) error {
			io.mu.Lock()
			defer io.mu.Unlock()
			io.opened = append(io.opened, u)
			return nil
		},
		StdoutTTY: func() bool { return tty }, StdinTTY: func() bool { return false }, Exe: "/opt/ikemen-host"}
}

func (io *testIO) openedCount() int {
	io.mu.Lock()
	defer io.mu.Unlock()
	return len(io.opened)
}

func testRoot(t *testing.T) string {
	t.Helper()
	t.Setenv("IKEMEN_HOST_TEST", "1")
	return filepath.Join(t.TempDir(), "data")
}

func TestParseInterspersed(t *testing.T) {
	fs := flag.NewFlagSet("x", flag.ContinueOnError)
	yes := fs.Bool("yes", false, "")
	n := fs.Int("n", 0, "")
	pos, err := parse(fs, []string{"a", "--yes", "b", "-n", "5", "c"})
	if err != nil || strings.Join(pos, ",") != "a,b,c" || !*yes || *n != 5 {
		t.Fatalf("%v %v %v %v", pos, err, *yes, *n)
	}
	if _, err := parse(fs, []string{"--nope"}); err == nil {
		t.Fatal("unknown flag accepted")
	}
}

func TestMainBasics(t *testing.T) {
	var io testIO
	if c := Main([]string{"frobnicate"}, io.env(false)); c != 2 {
		t.Fatalf("unknown command: %d", c)
	}
	if c := Main([]string{"version"}, io.env(false)); c != 0 || !strings.Contains(io.out.String(), "ikemen-host test") {
		t.Fatalf("version: %d %q", c, io.out.String())
	}
	var j testIO
	if c := Main([]string{"--json", "version"}, j.env(false)); c != 0 || !strings.Contains(j.out.String(), `"version": "test"`) {
		t.Fatalf("json version: %q", j.out.String())
	}
	var h testIO
	if c := Main([]string{"--help"}, h.env(false)); c != 0 || !strings.Contains(h.out.String(), "setup creator") {
		t.Fatalf("help: %q", h.out.String())
	}
	var u testIO
	if c := Main([]string{"logs", "only-one"}, u.env(false)); c != 2 {
		t.Fatalf("bad usage: %d", c)
	}
}

func TestStatusWithoutSupervisor(t *testing.T) {
	root := testRoot(t)
	var io testIO
	if c := Main([]string{"--data", root, "status"}, io.env(false)); c != 0 || !strings.Contains(io.out.String(), "not running") {
		t.Fatalf("status: %d %q %q", c, io.out.String(), io.err.String())
	}
}

func TestSetupRefusesInlineSecrets(t *testing.T) {
	root := testRoot(t)
	dir := t.TempDir()
	f := filepath.Join(dir, "a.json")
	os.WriteFile(f, []byte(`{"game":"demo","public":{"kind":"duckdns","name":"x","token":"0123-abcd"}}`), 0o600)
	var io testIO
	if c := Main([]string{"--data", root, "setup", "creator", "--answers", f}, io.env(false)); c != 1 || !strings.Contains(io.err.String(), "public.token") {
		t.Fatalf("inline token: %d %q", c, io.err.String())
	}
	// Without a terminal and without answers, nothing is asked.
	var io2 testIO
	if c := Main([]string{"--data", root, "setup", "creator"}, io2.env(false)); c != 1 || !strings.Contains(io2.err.String(), "--answers") {
		t.Fatalf("no answers, no terminal: %d %q", c, io2.err.String())
	}
	// A passphrase is never taken without a file or a terminal.
	os.WriteFile(f, []byte(`{"game":"demo","root_key":{"backup_out":"r.ikkey"},"recovery_key":{"skip":true,"skip_understood":true}}`), 0o600)
	var io3 testIO
	if c := Main([]string{"--data", root, "setup", "creator", "--answers", f}, io3.env(false)); c != 1 || !strings.Contains(io3.err.String(), "passphrase") {
		t.Fatalf("no passphrase source: %d %q", c, io3.err.String())
	}
}

func TestResolveAnswerPaths(t *testing.T) {
	a := api.Answers{GameDir: "game", RootKey: api.RootKeyAnswers{BackupOut: "/abs/root.ikkey", PassphraseFile: "p.txt"}}
	resolveAnswerPaths(&a, "/base")
	if a.GameDir != filepath.Join("/base", "game") || a.RootKey.BackupOut != "/abs/root.ikkey" || a.RootKey.PassphraseFile != filepath.Join("/base", "p.txt") {
		t.Fatalf("%+v", a)
	}
}

func TestReadSecretFile(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "p")
	os.WriteFile(p, []byte("correct horse battery\r\n"), 0o600)
	if s, err := readSecretFile(p); err != nil || s != "correct horse battery" {
		t.Fatalf("%q %v", s, err)
	}
	os.WriteFile(p, []byte("two\nlines\n"), 0o600)
	if _, err := readSecretFile(p); err == nil {
		t.Fatal("two lines accepted")
	}
}

func TestTestResolveOnlyLoopbackTestNames(t *testing.T) {
	t.Setenv(TestResolveEnv, "a.ikemen.test=127.0.0.1, b.example.org=127.0.0.1, c.ikemen.test=192.0.2.1, bad, D.ikemen.test=::1")
	m := testResolve()
	if len(m) != 2 || m["a.ikemen.test"].String() != "127.0.0.1" || m["d.ikemen.test"].String() != "::1" {
		t.Fatalf("%v", m)
	}
}

// freeUIPort is a free test UI port (17383-17388).
func freeUIPort(t *testing.T) int {
	t.Helper()
	for p := 17383; p <= 17388; p++ {
		l, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(p))
		if err == nil {
			l.Close()
			return p
		}
	}
	t.Skip("no free test UI port")
	return 0
}

// quietHost turns the relay off so a run binds no UDP port.
func quietHost(t *testing.T, root string) {
	t.Helper()
	st, err := store.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	h, _ := st.LoadHost()
	h.Relay.Enabled = false
	if err := st.SaveHost(h); err != nil {
		t.Fatal(err)
	}
	st.Close()
}

func TestRunBindFailureOpensNoBrowser(t *testing.T) {
	root := testRoot(t)
	quietHost(t, root)
	port := freeUIPort(t)
	l, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(port))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	var io testIO
	if c := Main([]string{"--data", root, "run", "--ui-port", strconv.Itoa(port)}, io.env(true)); c != 1 {
		t.Fatalf("run on a busy port: %d", c)
	}
	if io.openedCount() != 0 {
		t.Fatal("a browser was opened after the bind failed")
	}
	if !strings.Contains(io.err.String(), "in use by another program") {
		t.Fatalf("message: %q", io.err.String())
	}
	if _, err := os.Stat(filepath.Join(root, "run", "supervisor.json")); err == nil {
		t.Fatal("supervisor.json written after the bind failed")
	}
}

// runInBackground runs `run` in a goroutine and waits until it answers.
func runInBackground(t *testing.T, root string, port int, tty bool, extra ...string) (*testIO, chan int) {
	t.Helper()
	io := &testIO{}
	done := make(chan int, 1)
	go func() {
		done <- Main(append([]string{"--data", root, "run", "--ui-port", strconv.Itoa(port)}, extra...), io.env(tty))
	}()
	deadline := time.Now().Add(20 * time.Second)
	for {
		if _, _, err := api.Handoff(context.Background(), root); err == nil {
			return io, done
		}
		select {
		case c := <-done:
			t.Fatalf("run exited with %d: %s %s", c, io.out.String(), io.err.String())
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("run did not answer")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func quit(t *testing.T, root string, done chan int) {
	t.Helper()
	var io testIO
	if c := Main([]string{"--data", root, "quit"}, io.env(false)); c != 0 {
		t.Fatalf("quit: %d %s", c, io.err.String())
	}
	select {
	case c := <-done:
		if c != 0 {
			t.Fatalf("run returned %d", c)
		}
	case <-time.After(60 * time.Second):
		t.Fatal("run did not stop")
	}
}

func TestRunTokenOnlyOnTerminal(t *testing.T) {
	for _, tty := range []bool{false, true} {
		root := testRoot(t)
		quietHost(t, root)
		port := freeUIPort(t)
		io, done := runInBackground(t, root, port, tty, "--no-browser")
		has := strings.Contains(io.out.String()+io.err.String(), "/launch?t=")
		if has != tty {
			t.Errorf("tty %v: launch link printed: %v (%q)", tty, has, io.out.String())
		}
		if io.openedCount() != 0 {
			t.Errorf("--no-browser opened a browser")
		}
		// A second run with --no-browser (a LaunchAgent at login) exits 0 at once.
		var second testIO
		if c := Main([]string{"--data", root, "run", "--no-browser"}, second.env(false)); c != 0 ||
			!strings.Contains(second.err.String(), "already running") {
			t.Errorf("second run: %d %q", c, second.err.String())
		}
		// A second plain ikemen-host opens the running one through the hand-off.
		var third testIO
		if c := Main([]string{"--data", root}, third.env(false)); c != 0 || third.openedCount() != 1 ||
			!strings.HasPrefix(third.opened[0], "http://127.0.0.1:"+strconv.Itoa(port)+"/launch?t=") {
			t.Errorf("hand-off open: %d %v %q", c, third.opened, third.err.String())
		}
		// open --print prints a working one-time link.
		var pr testIO
		if c := Main([]string{"--data", root, "open", "--print"}, pr.env(false)); c != 0 {
			t.Fatalf("open --print: %d", c)
		}
		link := strings.TrimSpace(pr.out.String())
		resp, err := (&http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}).Get(link)
		if err != nil || resp.StatusCode != http.StatusSeeOther {
			t.Fatalf("printed link: %v %v", resp, err)
		}
		resp.Body.Close()
		// Commands go through the running supervisor.
		var st testIO
		if c := Main([]string{"--data", root, "status"}, st.env(false)); c != 0 || !strings.Contains(st.out.String(), "Supervisor: running") {
			t.Errorf("status through the API: %d %q", c, st.out.String())
		}
		quit(t, root, done)
		if _, err := os.Stat(filepath.Join(root, "run", "supervisor.json")); err == nil {
			t.Error("supervisor.json left behind")
		}
	}
}

func TestInstallDesktop(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	var io testIO
	env := io.env(false)
	if runtime.GOOS != "linux" {
		if c := Main([]string{"install-desktop"}, env); c != 1 {
			t.Fatalf("install-desktop off Linux: %d", c)
		}
		return
	}
	if c := Main([]string{"install-desktop"}, env); c != 0 {
		t.Fatalf("install-desktop: %d %s", c, io.err.String())
	}
	b, err := os.ReadFile(filepath.Join(os.Getenv("XDG_DATA_HOME"), "applications", "ikemen-host.desktop"))
	if err != nil || !strings.Contains(string(b), "Exec=/opt/ikemen-host") || !strings.Contains(string(b), "Terminal=true") {
		t.Fatalf("%s %v", b, err)
	}
}

func TestModulesBundle(t *testing.T) {
	out := t.TempDir()
	var io testIO
	if c := Main([]string{"--json", "modules", "bundle", "--out", out}, io.env(false)); c != 0 {
		t.Fatalf("modules bundle: %d %s", c, io.err.String())
	}
	if !strings.Contains(io.out.String(), "sha256:") {
		t.Fatalf("%s", io.out.String())
	}
}

func TestInterviewCreator(t *testing.T) {
	answers := strings.Join([]string{
		"/games/demo",   // game folder
		"demo",          // game id
		"DemoOnline1",   // build
		"Demo Fighters", // title
		"Demo Maker",    // public name
		"",              // region: default us-west
		"domain",        // public name kind
		"game.example.org",
		"n",                  // relay
		"",                   // autostart: default no
		"/backup/root.ikkey", // root backup
		"/backup/rec.ikkey",  // recovery file
		"",                   // write servers.json: default yes
		"y",                  // add menu items
	}, "\n") + "\n"
	var out syncBuf
	a := &app{env: Env{StdinTTY: func() bool { return true }}, out: &out, errw: &out, in: bufio.NewReader(strings.NewReader(answers)), ctx: context.Background()}
	var ans api.Answers
	if err := a.interview(api.FlowCreator, &ans); err != nil {
		t.Fatal(err)
	}
	if ans.GameDir != "/games/demo" || ans.Game != "demo" || ans.Region != "us-west" || ans.Public.Kind != "domain" ||
		ans.Public.Host != "game.example.org" || *ans.Relay || *ans.Autostart || ans.RootKey.BackupOut != "/backup/root.ikkey" ||
		!*ans.WriteGameProfile || !*ans.AddMenuItems {
		t.Fatalf("%+v", ans)
	}
}
