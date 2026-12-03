package cli

import (
	"bufio"
	"bytes"
	"context"
	"flag"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/api"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/privfile"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/regional"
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
	base := t.TempDir() // absolute on every OS ("/base" is not on Windows)
	abs := filepath.Join(base, "abs", "root.ikkey")
	a := api.Answers{GameDir: "game", RootKey: api.RootKeyAnswers{BackupOut: abs, PassphraseFile: "p.txt"}}
	resolveAnswerPaths(&a, base)
	if a.GameDir != filepath.Join(base, "game") || a.RootKey.BackupOut != abs || a.RootKey.PassphraseFile != filepath.Join(base, "p.txt") {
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
		// run answers the hand-off before it prints the link; give it a moment (slower on Windows).
		for end := time.Now().Add(10 * time.Second); tty && time.Now().Before(end) && !strings.Contains(io.out.String(), "Press Ctrl-C"); {
			time.Sleep(20 * time.Millisecond)
		}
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
		// The browser opener gets the path of a private launch file, never the token: another
		// local user can read a command line.
		if c := Main([]string{"--data", root}, third.env(false)); c != 0 || third.openedCount() != 1 ||
			!strings.HasPrefix(third.opened[0], filepath.Join(root, "run", "launch-")) || strings.Contains(third.opened[0], "?") {
			t.Errorf("hand-off open: %d %v %q", c, third.opened, third.err.String())
		} else {
			if err := privfile.Verify(third.opened[0]); err != nil {
				t.Errorf("launch file: %v", err)
			}
			page, _ := os.ReadFile(third.opened[0])
			m := regexp.MustCompile(`action="(http://127\.0\.0\.1:` + strconv.Itoa(port) + `/launch)".*name="t" value="([0-9a-f]{64})"`).FindStringSubmatch(string(page))
			if m == nil {
				t.Fatalf("launch file: %s", page)
			}
			resp, err := http.PostForm(m[1], url.Values{"t": {m[2]}})
			if err != nil || resp.StatusCode != 200 {
				t.Fatalf("the launch file's POST: %v %v", resp, err)
			}
			resp.Body.Close()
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

// A key file output whose folder cannot be written is refused before any key is made: the
// recovery key's file exists only in the keys step's answer.
func TestKeyOutputsCheckedBeforeKeys(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("folder modes are POSIX")
	}
	if os.Geteuid() == 0 {
		t.Skip("root writes into read-only folders")
	}
	dir := t.TempDir()
	if err := checkKeyOut(filepath.Join(dir, "sub", "root.ikkey")); err != nil {
		t.Fatalf("writable folder refused: %v", err)
	}
	if ents, _ := os.ReadDir(filepath.Join(dir, "sub")); len(ents) != 0 {
		t.Fatalf("the write test left files: %v", ents)
	}
	os.WriteFile(filepath.Join(dir, "old.ikkey"), []byte("x"), 0o600)
	if err := checkKeyOut(filepath.Join(dir, "old.ikkey")); err == nil || !strings.Contains(err.Error(), "exists") {
		t.Fatalf("existing file: %v", err)
	}
	ro := filepath.Join(dir, "ro")
	os.Mkdir(ro, 0o500)
	t.Cleanup(func() { os.Chmod(ro, 0o700) })
	if err := checkKeyOut(filepath.Join(ro, "rec.ikkey")); err == nil || !strings.Contains(err.Error(), "cannot be written") {
		t.Fatalf("read-only folder: %v", err)
	}

	// The setup stops before the keys step, and no key is made.
	root := testRoot(t)
	os.WriteFile(filepath.Join(dir, "root.pass"), []byte("a-long-root-passphrase\n"), 0o600)
	os.WriteFile(filepath.Join(dir, "rec.pass"), []byte("a-long-recovery-passphrase\n"), 0o600)
	f := filepath.Join(dir, "a.json")
	os.WriteFile(f, []byte(`{"game":"demo","root_key":{"backup_out":"root.ikkey","passphrase_file":"root.pass","keep_on_disk":false},
"recovery_key":{"out":"ro/rec.ikkey","passphrase_file":"rec.pass"}}`), 0o600)
	var io testIO
	if c := Main([]string{"--data", root, "setup", "creator", "--answers", f}, io.env(false)); c != 1 || !strings.Contains(io.err.String(), "cannot be written") {
		t.Fatalf("setup with an unwritable recovery output: %d %q", c, io.err.String())
	}
	if _, err := os.Stat(filepath.Join(root, "keys", "root.ikkey")); err == nil {
		t.Fatal("a root key was made before the outputs were checked")
	}
	if _, err := os.Stat(filepath.Join(dir, "root.ikkey")); err == nil {
		t.Fatal("a root key backup was written")
	}
}

// replace-creator shows the current and the new fingerprint side by side before anything
// changes (spec §6.2 5).
func TestReplaceCreatorShowsBothFingerprints(t *testing.T) {
	root := testRoot(t)
	st, err := store.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	link := &store.CreatorLink{ListID: "demo", CreatorName: "Demo Maker", Fingerprint: "AAAA-BBBB-CCCC-DDDD"}
	if err := st.SaveServer(store.ServerConfig{ID: "demo-sa", Role: store.RoleRegional, Creator: link}); err != nil {
		t.Fatal(err)
	}
	st.Close()
	var io testIO
	c := Main([]string{"--data", root, "replace-creator", "demo-sa", "IKH1-INV-bogus", "--fingerprint", "wwww-xxxx-yyyy-zzzz", "--confirm", "REPLACE"}, io.env(false))
	e := io.err.String()
	if c != 1 || !strings.Contains(e, "Current creator: Demo Maker, fingerprint AAAA-BBBB-CCCC-DDDD") || !strings.Contains(e, "New fingerprint: WWWW-XXXX-YYYY-ZZZZ") {
		t.Fatalf("replace-creator: %d %q", c, e)
	}
	var io2 testIO
	if c := Main([]string{"--data", root, "replace-creator", "nope", "IKH1-INV-bogus", "--fingerprint", "wwww", "--confirm", "REPLACE"}, io2.env(false)); c != 1 || !strings.Contains(io2.err.String(), "not a regional server") {
		t.Fatalf("unknown server: %d %q", c, io2.err.String())
	}
}

// A data folder locked by a command (not a supervisor) gets a plain explanation, not
// "no supervisor is running".
func TestRunWhileACommandHoldsTheFolder(t *testing.T) {
	root := testRoot(t)
	st, err := store.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	var io testIO
	if c := Main([]string{"--data", root}, io.env(true)); c != 1 || !strings.Contains(io.err.String(), "another ikemen-host command is using") || io.openedCount() != 0 {
		t.Fatalf("locked by a command: %d %q opened %d", c, io.err.String(), io.openedCount())
	}
	var io2 testIO
	if c := Main([]string{"--data", root, "run", "--no-browser"}, io2.env(false)); c != 0 {
		t.Fatalf("run --no-browser while locked: %d %q", c, io2.err.String())
	}
}

// apply-pending shows the custom-modules review before asking for --accept-custom-modules;
// lines from the creator's bundle never reach the terminal with control characters.
func TestPrintPendingReview(t *testing.T) {
	var b strings.Builder
	printPendingReview(&b, regional.PendingInfo{Changed: []string{"modules"}, Review: &regional.ModulesReview{
		Note:    "the fork's signed build nightly is a pre-release or test build, not a stable release",
		Added:   []string{"extra.lua"},
		Changed: []string{"ikemen_ranking.lua"},
		Flags:   []regional.ModuleFlag{{File: "ikemen_ranking.lua", Line: 3, Pattern: "http", Text: "nk.http_request(\x1b[2Jx)"}},
		Files: []regional.ModuleFile{
			{Name: "extra.lua", Status: "added", Text: "local nk = require(\"nakama\")\n\tnk.sql_exec(\"x\x1b[2J\")\n"},
			{Name: "ikemen_ranking.lua", Status: "changed", Diff: "--- a\n+++ b\n@@ -1,1 +1,1 @@\n-old line\n+new line"},
		},
	}})
	out := b.String()
	if !strings.Contains(out, "custom") || !strings.Contains(out, "changed: ikemen_ranking.lua") || !strings.Contains(out, "ikemen_ranking.lua:3") {
		t.Fatalf("review:\n%s", out)
	}
	// creator-vs-host-1: the whole new file and the real diff are printed, never a verdict.
	for _, want := range []string{"Why it is reviewed: the fork's signed build nightly", "===== extra.lua (new file, whole code) =====\nlocal nk = require(\"nakama\")\n\tnk.sql_exec(\"x?[2J\")\n",
		"+new line\n", "cannot prove this code is safe"} {
		if !strings.Contains(out, want) {
			t.Errorf("review lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "No risky") {
		t.Error("the review gives a safety verdict")
	}
	if strings.ContainsRune(out, 0x1b) {
		t.Fatalf("control character printed: %q", out)
	}
	b.Reset()
	printPendingReview(&b, regional.PendingInfo{Changed: []string{"modules"}, Official: true, OfficialTag: "v1.2.3"})
	if !strings.Contains(b.String(), "official fork release (v1.2.3)") {
		t.Fatalf("official: %s", b.String())
	}
}
