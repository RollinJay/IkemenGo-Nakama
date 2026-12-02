package autostart

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"unicode/utf16"
)

var update = flag.Bool("update", false, "rewrite the golden files in testdata")

// The data roots of the golden files: each has a space, so quoting shows.
const (
	unixRoot = "/home/example/.local/share/ikemen host"
	macRoot  = "/Users/example/Library/Application Support/ikemen-host"
	winRoot  = `C:\Users\Example User\AppData\Local\ikemen-host`
)

func unixArgs(root string) (string, []string) {
	return root + "/bin/ikemen-host", []string{"--data", root, "run", "--no-browser"}
}

func winArgs() (string, []string) {
	return winRoot + `\bin\ikemen-host-bg.exe`, []string{"--data", winRoot, "run", "--no-browser"}
}

// golden compares got with testdata/name (rewritten with -update).
func golden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", name)
	if *update {
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Fatalf("%s differs from the golden file:\n--- got\n%s\n--- want\n%s", name, got, want)
	}
}

// fromUTF16 decodes a UTF-16LE file with its byte order mark.
func fromUTF16(t *testing.T, b []byte) string {
	t.Helper()
	if len(b) < 2 || b[0] != 0xff || b[1] != 0xfe || len(b)%2 != 0 {
		t.Fatalf("not UTF-16LE with a BOM: % x", b[:min(len(b), 8)])
	}
	u := make([]uint16, (len(b)-2)/2)
	for i := range u {
		u[i] = binary.LittleEndian.Uint16(b[2+2*i:])
	}
	return strings.ReplaceAll(string(utf16.Decode(u)), "\r\n", "\n")
}

// recorder is a fake runner: it records each command and fails those listed.
type recorder struct {
	calls []string
	fail  map[string]bool
	out   map[string]string
}

func (r *recorder) run(_ context.Context, name string, args ...string) ([]byte, error) {
	cmd := strings.Join(append([]string{name}, args...), " ")
	if i := slices.Index(args, "/XML"); i >= 0 {
		cmd = strings.Replace(cmd, args[i+1], "<xml>", 1)
	}
	r.calls = append(r.calls, cmd)
	for prefix := range r.fail {
		if strings.HasPrefix(cmd, prefix) {
			return []byte("ERROR: Access is denied."), errors.New("exit status 1")
		}
	}
	return []byte(r.out[cmd]), nil
}

// fakeReg is an in-memory Run key.
type fakeReg map[string]string

func (f fakeReg) setRun(name, value string) error { f[name] = value; return nil }
func (f fakeReg) deleteRun(name string) error     { delete(f, name); return nil }
func (f fakeReg) getRun(name string) (string, bool, error) {
	v, ok := f[name]
	return v, ok, nil
}

func testEnv(t *testing.T, goos string, rec *recorder) env {
	home := t.TempDir()
	return env{
		goos: goos, names: defaultNames, home: home, configDir: filepath.Join(home, ".config"),
		run: rec.run, hasSystemd: func(context.Context) bool { return true },
		uid: "501", winUser: `EXAMPLE-PC\Example User`, reg: fakeReg{}, tempDir: t.TempDir(),
	}
}

// The golden files: everything points into <root>/bin, and the plist logs to /dev/null.
func TestGoldenFiles(t *testing.T) {
	exe, args := unixArgs(unixRoot)
	golden(t, "ikemen-host.service", systemdUnit(exe, args))
	golden(t, "ikemen-host.desktop", desktopEntry(exe, args))
	exe, args = unixArgs(macRoot)
	golden(t, "org.ikemen.host.plist", launchAgentPlist("org.ikemen.host", exe, args))
	exe, args = winArgs()
	golden(t, "IKEMEN Server Host.xml", taskXML("IKEMEN Server Host", `EXAMPLE-PC\Example User`, exe, args))
	golden(t, "IKEMEN Server Host.reg", regFileText("IKEMEN Server Host", runValueData(exe, args)))
}

func TestGoldenFilesSayWhatTheSpecSays(t *testing.T) {
	for _, name := range []string{"ikemen-host.service", "ikemen-host.desktop", "org.ikemen.host.plist"} {
		b, _ := os.ReadFile(filepath.Join("testdata", name))
		if !strings.Contains(string(b), "/bin/ikemen-host") {
			t.Errorf("%s does not point into <root>/bin", name)
		}
	}
	unit, _ := os.ReadFile("testdata/ikemen-host.service")
	for _, line := range []string{`ExecStart="/home/example/.local/share/ikemen host/bin/ikemen-host" --data "/home/example/.local/share/ikemen host" run --no-browser`,
		"Restart=on-failure", "RestartSec=10", "KillMode=mixed", "TimeoutStopSec=60", "WantedBy=default.target"} {
		if !strings.Contains(string(unit), line+"\n") {
			t.Errorf("unit lacks %q", line)
		}
	}
	plist, _ := os.ReadFile("testdata/org.ikemen.host.plist")
	if strings.Count(string(plist), "<string>/dev/null</string>") != 2 || !strings.Contains(string(plist), "<key>SuccessfulExit</key>\n\t\t<false/>") {
		t.Error("plist logs or KeepAlive")
	}
	task, _ := os.ReadFile("testdata/IKEMEN Server Host.xml")
	for _, s := range []string{"<LogonType>InteractiveToken</LogonType>", "<RunLevel>LeastPrivilege</RunLevel>", "<DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries>",
		"<StopIfGoingOnBatteries>false</StopIfGoingOnBatteries>", "<ExecutionTimeLimit>PT0S</ExecutionTimeLimit>", "<Interval>PT1M</Interval>", "<Count>3</Count>",
		`<Command>C:\Users\Example User\AppData\Local\ikemen-host\bin\ikemen-host-bg.exe</Command>`,
		`<Arguments>--data &#34;C:\Users\Example User\AppData\Local\ikemen-host&#34; run --no-browser</Arguments>`,
		`<UserId>EXAMPLE-PC\Example User</UserId>`} {
		if !strings.Contains(string(task), s) {
			t.Errorf("task XML lacks %q", s)
		}
	}
	reg, _ := os.ReadFile("testdata/IKEMEN Server Host.reg")
	if !strings.Contains(string(reg), `"IKEMEN Server Host"="\"C:\\Users\\Example User\\AppData\\Local\\ikemen-host\\bin\\ikemen-host-bg.exe\" --data \"C:\\Users\\Example User\\AppData\\Local\\ikemen-host\" run --no-browser"`) {
		t.Errorf("reg text:\n%s", reg)
	}
}

// Enable, Status and Disable through the exported API, in IKEMEN_HOST_AUTOSTART_DIR.
func TestEnableInTheTestFolder(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("IKEMEN_HOST_TEST", "1")
	t.Setenv("IKEMEN_HOST_AUTOSTART_DIR", dir)
	t.Setenv("IKEMEN_HOST_AUTOSTART_MECHANISM", "")
	root := t.TempDir()
	exe := filepath.Join(root, "bin", "ikemen-host")
	args := []string{"--data", root, "run", "--no-browser"}
	want := map[string]struct{ file, mechanism string }{
		"linux":   {"ikemen-host.service", Systemd},
		"darwin":  {"org.ikemen.host.plist", Launchd},
		"windows": {"IKEMEN Server Host.xml", TaskScheduler},
	}[runtime.GOOS]
	if want.file == "" {
		t.Skip("no autostart on", runtime.GOOS)
	}
	if runtime.GOOS == "windows" {
		exe += "-bg.exe"
	}
	if err := Enable(exe, args); err != nil {
		t.Fatal(err)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 || entries[0].Name() != want.file {
		t.Fatalf("folder holds %v, want %s", entries, want.file)
	}
	if on, mech, err := Status(); !on || mech != want.mechanism || err != nil {
		t.Fatalf("Status = %v, %q, %v", on, mech, err)
	}
	if err := Disable(); err != nil {
		t.Fatal(err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatalf("left %v", entries)
	}
	if on, _, _ := Status(); on {
		t.Fatal("still on")
	}
}

func TestTestModeNeedsTheFolder(t *testing.T) {
	t.Setenv("IKEMEN_HOST_TEST", "1")
	t.Setenv("IKEMEN_HOST_AUTOSTART_DIR", "")
	exe, args := unixArgs(unixRoot)
	if err := Enable(exe, args); !errors.Is(err, ErrTestMode) {
		t.Fatalf("Enable err = %v", err)
	}
	if err := Disable(); err != nil { // nothing to remove: a no-op, like Status
		t.Fatalf("Disable err = %v", err)
	}
	if on, mech, err := Status(); on || mech != "" || err != nil {
		t.Fatalf("Status = %v %q %v", on, mech, err)
	}
	if err := EnableLinger(); err == nil {
		t.Fatal("EnableLinger ran in test mode")
	}
}

// Each OS's files in the test folder, through the internal env (any OS can make any OS's).
func TestTestFolderPerOS(t *testing.T) {
	for _, c := range []struct {
		goos, mechanism string
		exe             string
		args            []string
		file            string
		utf16           bool
		statusMech      string
	}{
		{"linux", "", unixRoot + "/bin/ikemen-host", []string{"--data", unixRoot, "run", "--no-browser"}, "ikemen-host.service", false, Systemd},
		{"linux", XDGAutostart, unixRoot + "/bin/ikemen-host", []string{"--data", unixRoot, "run", "--no-browser"}, "ikemen-host.desktop", false, XDGAutostart},
		{"darwin", "", macRoot + "/bin/ikemen-host", []string{"--data", macRoot, "run", "--no-browser"}, "org.ikemen.host.plist", false, Launchd},
		{"windows", "", winRoot + `\bin\ikemen-host-bg.exe`, []string{"--data", winRoot, "run", "--no-browser"}, "IKEMEN Server Host.xml", true, TaskScheduler},
		{"windows", HKCURun, winRoot + `\bin\ikemen-host-bg.exe`, []string{"--data", winRoot, "run", "--no-browser"}, "IKEMEN Server Host.reg", true, HKCURun},
	} {
		t.Run(c.goos+"/"+c.file, func(t *testing.T) {
			rec := &recorder{}
			e := testEnv(t, c.goos, rec)
			e.dir, e.mechanism = t.TempDir(), c.mechanism
			if err := e.enable(context.Background(), c.exe, c.args); err != nil {
				t.Fatal(err)
			}
			b, err := os.ReadFile(filepath.Join(e.dir, c.file))
			if err != nil {
				t.Fatal(err)
			}
			got := string(b)
			if c.utf16 {
				got = fromUTF16(t, b)
			}
			want, _ := os.ReadFile(filepath.Join("testdata", c.file))
			if got != string(want) {
				t.Fatalf("%s:\n%s\nwant\n%s", c.file, got, want)
			}
			if on, mech, _ := e.status(context.Background()); !on || mech != c.statusMech {
				t.Fatalf("status %v %q", on, mech)
			}
			if err := e.disable(context.Background()); err != nil {
				t.Fatal(err)
			}
			if entries, _ := os.ReadDir(e.dir); len(entries) != 0 {
				t.Fatalf("left %v", entries)
			}
			if len(rec.calls) != 0 || len(e.reg.(fakeReg)) != 0 {
				t.Fatalf("system calls in the test folder mode: %v, registry %v", rec.calls, e.reg)
			}
		})
	}
}

func TestValidate(t *testing.T) {
	for _, c := range []struct {
		goos, exe string
		args      []string
		ok        bool
	}{
		{"linux", "/data/bin/ikemen-host", nil, true},
		{"linux", "/home/example/Downloads/ikemen-host", nil, false},
		{"linux", "bin/ikemen-host", nil, false},
		{"linux", "/data/bin/sh", nil, false},
		{"linux", "/data/bin/ikemen-host", []string{"--data", "/x\nExecStartPre=/bin/evil"}, false},
		{"darwin", "/Users/example/Library/Application Support/ikemen-host/bin/ikemen-host", nil, true},
		{"windows", `C:\data\bin\ikemen-host-bg.exe`, nil, true},
		{"windows", `C:/data/BIN/Ikemen-Host-bg.exe`, nil, true},
		{"windows", `\\server\share\bin\ikemen-host-bg.exe`, nil, true},
		{"windows", `C:\Users\Example\Downloads\ikemen-host-bg.exe`, nil, false},
		{"windows", `bin\ikemen-host-bg.exe`, nil, false},
	} {
		err := env{goos: c.goos}.validate(c.exe, c.args)
		if (err == nil) != c.ok {
			t.Errorf("validate(%s, %q, %q) = %v", c.goos, c.exe, c.args, err)
		}
	}
}

func TestQuoting(t *testing.T) {
	for in, want := range map[string]string{
		"/plain/path": "/plain/path",
		"/a b":        `"/a b"`,
		`/a"b`:        `"/a\"b"`,
		`/a\b`:        `"/a\\b"`,
		"/50%":        "/50%%",
		"/$HOME x":    `"/$$HOME x"`,
		";":           `";"`,
		"":            `""`,
	} {
		if got := systemdQuote(in); got != want {
			t.Errorf("systemdQuote(%q) = %s, want %s", in, got, want)
		}
	}
	for in, want := range map[string]string{
		"/plain/path": "/plain/path",
		"/a b":        `"/a b"`,
		`/a"b`:        `"/a\\"b"`,
		`/a\b`:        `"/a\\\\b"`,
		"/$x":         `"/\\$x"`,
		"/50%":        "/50%%",
		"/50% x":      `"/50%% x"`,
	} {
		if got := desktopQuote(in); got != want {
			t.Errorf("desktopQuote(%q) = %s, want %s", in, got, want)
		}
	}
	for in, want := range map[string]string{
		"plain":       "plain",
		"a b":         `"a b"`,
		`C:\x y\`:     `"C:\x y\\"`,
		`C:\x\`:       `C:\x\`,
		`say "hi"`:    `"say \"hi\""`,
		`a\"b`:        `a\\\"b`,
		"":            `""`,
		"tab\there":   "\"tab\there\"",
		`C:\no space`: `"C:\no space"`,
	} {
		if got := escapeArg(in); got != want {
			t.Errorf("escapeArg(%q) = %s, want %s", in, got, want)
		}
	}
}

func TestLinuxWithSystemd(t *testing.T) {
	rec := &recorder{out: map[string]string{"systemctl --user is-enabled ikemen-host.service": "enabled\n"}}
	e := testEnv(t, "linux", rec)
	exe, args := unixArgs(unixRoot)
	// A desktop entry from an earlier run without systemd goes.
	os.MkdirAll(filepath.Join(e.configDir, "autostart"), 0o755)
	os.WriteFile(e.desktopPath(), []byte("[Desktop Entry]\n"), 0o644)
	if err := e.enable(context.Background(), exe, args); err != nil {
		t.Fatal(err)
	}
	want := []string{"systemctl --user daemon-reload", "systemctl --user enable ikemen-host.service"}
	if !slices.Equal(rec.calls, want) {
		t.Fatalf("calls = %q", rec.calls)
	}
	if exists(e.desktopPath()) || !exists(filepath.Join(e.configDir, "systemd", "user", "ikemen-host.service")) {
		t.Fatal("files")
	}
	if on, mech, _ := e.status(context.Background()); !on || mech != Systemd {
		t.Fatalf("status %v %s", on, mech)
	}
	rec.calls = nil
	if err := e.disable(context.Background()); err != nil {
		t.Fatal(err)
	}
	if want := []string{"systemctl --user disable ikemen-host.service", "systemctl --user daemon-reload"}; !slices.Equal(rec.calls, want) {
		t.Fatalf("calls = %q", rec.calls)
	}
	if on, _, _ := e.status(context.Background()); on || exists(e.unitPath()) {
		t.Fatal("still on")
	}
}

func TestLinuxWithoutSystemd(t *testing.T) {
	rec := &recorder{}
	e := testEnv(t, "linux", rec)
	e.hasSystemd = func(context.Context) bool { return false }
	exe, args := unixArgs(unixRoot)
	if err := e.enable(context.Background(), exe, args); err != nil {
		t.Fatal(err)
	}
	if on, mech, _ := e.status(context.Background()); !on || mech != XDGAutostart || len(rec.calls) != 0 {
		t.Fatalf("status %v %s, calls %q", on, mech, rec.calls)
	}
	if err := e.disable(context.Background()); err != nil || exists(e.desktopPath()) {
		t.Fatal(err)
	}
}

func TestLinuxEnableReportsSystemctl(t *testing.T) {
	rec := &recorder{fail: map[string]bool{"systemctl --user enable": true}}
	e := testEnv(t, "linux", rec)
	exe, args := unixArgs(unixRoot)
	if err := e.enable(context.Background(), exe, args); err == nil || !strings.Contains(err.Error(), "systemctl --user enable") {
		t.Fatalf("err = %v", err)
	}
}

func TestLinger(t *testing.T) {
	rec := &recorder{out: map[string]string{"loginctl show-user example --property=Linger --value": "yes\n"}}
	on, err := lingerEnabled(context.Background(), rec.run, "example")
	if !on || err != nil {
		t.Fatalf("lingerEnabled = %v, %v", on, err)
	}
}

func TestMac(t *testing.T) {
	rec := &recorder{}
	e := testEnv(t, "darwin", rec)
	exe, args := unixArgs(macRoot)
	if err := e.enable(context.Background(), exe, args); err != nil {
		t.Fatal(err)
	}
	plist := filepath.Join(e.home, "Library", "LaunchAgents", "org.ikemen.host.plist")
	want := []string{"launchctl bootout gui/501/org.ikemen.host", "launchctl bootstrap gui/501 " + plist}
	if !slices.Equal(rec.calls, want) {
		t.Fatalf("calls = %q", rec.calls)
	}
	if on, mech, _ := e.status(context.Background()); !on || mech != Launchd {
		t.Fatal("status")
	}
	rec.calls = nil
	if err := e.disable(context.Background()); err != nil || exists(plist) {
		t.Fatal(err)
	}
	if want := []string{"launchctl bootout gui/501/org.ikemen.host"}; !slices.Equal(rec.calls, want) {
		t.Fatalf("calls = %q", rec.calls)
	}
}

func TestWindowsTaskScheduler(t *testing.T) {
	rec := &recorder{out: map[string]string{`schtasks /Query /TN IKEMEN Server Host`: "\r\nFolder: \\\r\nTaskName      Next Run Time   Status\r\n============= =============== ======\r\nIKEMEN Server Host  N/A    Ready\r\n"}}
	e := testEnv(t, "windows", rec)
	e.reg.(fakeReg)["IKEMEN Server Host"] = "stale"
	exe, args := winArgs()
	if err := e.enable(context.Background(), exe, args); err != nil {
		t.Fatal(err)
	}
	if want := []string{`schtasks /Create /TN IKEMEN Server Host /XML <xml> /F`}; !slices.Equal(rec.calls, want) {
		t.Fatalf("calls = %q", rec.calls)
	}
	if len(e.reg.(fakeReg)) != 0 {
		t.Fatal("the Run value stayed beside the task")
	}
	if entries, _ := os.ReadDir(e.tempDir); len(entries) != 0 {
		t.Fatalf("temporary XML left: %v", entries)
	}
	if on, mech, _ := e.status(context.Background()); !on || mech != TaskScheduler {
		t.Fatal("status")
	}
	// A query that succeeds without naming the task (Wine) does not count.
	e2 := testEnv(t, "windows", &recorder{})
	if on, _, _ := e2.status(context.Background()); on {
		t.Fatal("an empty schtasks answer counted as the task")
	}
	rec.calls = nil
	if err := e.disable(context.Background()); err != nil {
		t.Fatal(err)
	}
	if want := []string{`schtasks /Query /TN IKEMEN Server Host`, `schtasks /Delete /TN IKEMEN Server Host /F`}; !slices.Equal(rec.calls, want) {
		t.Fatalf("calls = %q", rec.calls)
	}
}

// schtasks refused ("Access is denied" on managed PCs): the Run value is written instead.
func TestWindowsRunKeyFallback(t *testing.T) {
	rec := &recorder{fail: map[string]bool{"schtasks": true}}
	e := testEnv(t, "windows", rec)
	exe, args := winArgs()
	if err := e.enable(context.Background(), exe, args); err != nil {
		t.Fatal(err)
	}
	got := e.reg.(fakeReg)["IKEMEN Server Host"]
	if got != `"`+exe+`" --data "`+winRoot+`" run --no-browser` {
		t.Fatalf("Run value %q", got)
	}
	if on, mech, _ := e.status(context.Background()); !on || mech != HKCURun {
		t.Fatalf("status %v %s", on, mech)
	}
	if err := e.disable(context.Background()); err != nil || len(e.reg.(fakeReg)) != 0 {
		t.Fatalf("disable: %v, %v", err, e.reg)
	}
}

// bootstrap right after bootout can fail while launchd tears the old job down: it is tried
// three times, then reported.
func TestMacBootstrapRetries(t *testing.T) {
	rec := &recorder{fail: map[string]bool{"launchctl bootstrap": true}}
	e := testEnv(t, "darwin", rec)
	exe, args := unixArgs(macRoot)
	err := e.enable(context.Background(), exe, args)
	if err == nil || !strings.Contains(err.Error(), "launchctl bootstrap") {
		t.Fatalf("err = %v", err)
	}
	n := 0
	for _, c := range rec.calls {
		if strings.HasPrefix(c, "launchctl bootstrap ") {
			n++
		}
	}
	if n != 3 {
		t.Fatalf("calls = %q, want three bootstrap attempts", rec.calls)
	}
}

// TestTaskSchedulerReal registers the logon task for real from the generated XML under a unique
// task name, reads it back and deletes it (spec §7.4: the CI Windows jobs). The program is
// never run. Opt in with IKEMEN_HOST_AUTOSTART_TASK_TEST=1 on a disposable Windows machine.
func TestTaskSchedulerReal(t *testing.T) {
	if os.Getenv("IKEMEN_HOST_AUTOSTART_TASK_TEST") != "1" || runtime.GOOS != "windows" {
		t.Skip("set IKEMEN_HOST_AUTOSTART_TASK_TEST=1 on a disposable Windows machine")
	}
	t.Setenv("IKEMEN_HOST_TEST", "")
	t.Setenv("IKEMEN_HOST_AUTOSTART_DIR", "")
	e, err := realEnv()
	if err != nil {
		t.Fatal(err)
	}
	b := make([]byte, 6)
	rand.Read(b)
	e.names.task = "IKEMEN Server Host test " + hex.EncodeToString(b)
	e.names.runValue = e.names.task
	e.mechanism = ""
	root := `C:\ikemen-host-test ` + hex.EncodeToString(b)
	exe := root + `\bin\ikemen-host-bg.exe`
	args := []string{"--data", root, "run", "--no-browser"}
	ctx := context.Background()
	t.Cleanup(func() { e.disable(context.Background()) })
	if err := e.enable(ctx, exe, args); err != nil {
		t.Fatal(err)
	}
	if on, mech, err := e.status(ctx); !on || mech != TaskScheduler || err != nil {
		t.Fatalf("status %v %s %v (the task was refused and the Run key used?)", on, mech, err)
	}
	out, err := e.run(ctx, "schtasks", "/Query", "/TN", e.names.task, "/XML")
	if err != nil {
		t.Fatalf("schtasks /Query /XML: %v: %s", err, out)
	}
	text := string(out)
	if bytes.HasPrefix(out, []byte{0xff, 0xfe}) {
		text = fromUTF16(t, out)
	}
	// Task Scheduler leaves out elements that hold their default when it exports a task, and
	// LeastPrivilege is RunLevel's default: what must never appear is HighestAvailable.
	if strings.Contains(text, "HighestAvailable") {
		t.Errorf("the registered task runs with the highest privileges:\n%s", text)
	}
	for _, want := range []string{"<LogonTrigger>", "<LogonType>InteractiveToken</LogonType>",
		"<Command>" + exe + "</Command>", "<ExecutionTimeLimit>PT0S</ExecutionTimeLimit>", "<DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries>"} {
		if !strings.Contains(text, want) {
			t.Errorf("the registered task lacks %s:\n%s", want, text)
		}
	}
	if err := e.disable(ctx); err != nil {
		t.Fatal(err)
	}
	if on, _, _ := e.status(ctx); on {
		t.Fatal("the task is still there")
	}
}

// TestSystemdUserUnitReal installs a systemd user unit for real, under a unique test name, that
// would only run a script exiting 0, checks Status, and removes it. It never starts the unit and
// touches no other unit. Opt in with IKEMEN_HOST_AUTOSTART_SYSTEMD_TEST=1.
func TestSystemdUserUnitReal(t *testing.T) {
	if os.Getenv("IKEMEN_HOST_AUTOSTART_SYSTEMD_TEST") != "1" || runtime.GOOS != "linux" {
		t.Skip("set IKEMEN_HOST_AUTOSTART_SYSTEMD_TEST=1 to install and remove a test unit")
	}
	t.Setenv("IKEMEN_HOST_TEST", "")
	t.Setenv("IKEMEN_HOST_AUTOSTART_DIR", "")
	e, err := realEnv()
	if err != nil {
		t.Fatal(err)
	}
	if !e.hasSystemd(context.Background()) {
		t.Skip("no systemd user manager")
	}
	b := make([]byte, 6)
	rand.Read(b)
	e.names.unit = "ikemen-host-test-" + hex.EncodeToString(b) + ".service"
	e.names.desktop = "ikemen-host-test-" + hex.EncodeToString(b) + ".desktop"
	root := t.TempDir()
	exe := filepath.Join(root, "bin", "ikemen-host")
	os.MkdirAll(filepath.Dir(exe), 0o755)
	if err := os.WriteFile(exe, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if exists(e.unitPath()) {
			t.Errorf("cleaning up %s after a failure", e.names.unit)
			e.disable(context.Background())
		}
	})
	t.Logf("test unit %s", e.names.unit)
	ctx := context.Background()
	if err := e.enable(ctx, exe, []string{"--data", root, "run", "--no-browser"}); err != nil {
		t.Fatal(err)
	}
	if on, mech, err := e.status(ctx); !on || mech != Systemd || err != nil {
		t.Fatalf("status %v %s %v", on, mech, err)
	}
	if out, _ := e.run(ctx, "systemctl", "--user", "is-active", e.names.unit); strings.TrimSpace(string(out)) != "inactive" {
		t.Fatalf("the unit is %q; Enable must not start it", strings.TrimSpace(string(out)))
	}
	wants := filepath.Join(e.configDir, "systemd", "user", "default.target.wants", e.names.unit)
	if !exists(wants) {
		t.Fatalf("%s missing", wants)
	}
	if err := e.disable(ctx); err != nil {
		t.Fatal(err)
	}
	if on, _, _ := e.status(ctx); on || exists(e.unitPath()) || exists(wants) {
		t.Fatal("the unit is still there")
	}
}

// TestRunKeyReal writes the HKCU Run fallback into the real registry under a unique value name,
// reads it back and removes it. It is for a disposable Wine prefix (spec §7.3); opt in with
// IKEMEN_HOST_AUTOSTART_REG_TEST=1. IKEMEN_HOST_AUTOSTART_REG_KEEP=1 leaves the value for
// "wine reg query", and the test prints its name.
func TestRunKeyReal(t *testing.T) {
	if os.Getenv("IKEMEN_HOST_AUTOSTART_REG_TEST") != "1" || runtime.GOOS != "windows" {
		t.Skip("set IKEMEN_HOST_AUTOSTART_REG_TEST=1 in a disposable Windows or Wine prefix")
	}
	t.Setenv("IKEMEN_HOST_TEST", "")
	t.Setenv("IKEMEN_HOST_AUTOSTART_DIR", "")
	e, err := realEnv()
	if err != nil {
		t.Fatal(err)
	}
	b := make([]byte, 6)
	rand.Read(b)
	e.names.task = "IKEMEN Server Host test " + hex.EncodeToString(b)
	e.names.runValue = e.names.task
	e.mechanism = HKCURun
	root := `C:\ikemen-host-test ` + hex.EncodeToString(b)
	exe := root + `\bin\ikemen-host-bg.exe`
	args := []string{"--data", root, "run", "--no-browser"}
	ctx := context.Background()
	if err := e.enable(ctx, exe, args); err != nil {
		t.Fatal(err)
	}
	v, ok, err := e.reg.getRun(e.names.runValue)
	if !ok || err != nil || v != runValueData(exe, args) {
		t.Fatalf("Run value %q, %v, %v", v, ok, err)
	}
	if on, mech, err := e.status(ctx); !on || mech != HKCURun || err != nil {
		t.Fatalf("status %v %s %v", on, mech, err)
	}
	if os.Getenv("IKEMEN_HOST_AUTOSTART_REG_KEEP") == "1" {
		t.Logf("RUN VALUE NAME: %s", e.names.runValue)
		return
	}
	if err := e.reg.deleteRun(e.names.runValue); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := e.reg.getRun(e.names.runValue); ok {
		t.Fatal("still there")
	}
}

// Changing autostart from the page served by the LaunchAgent itself must not `launchctl
// bootout` that job: it would stop this very process and its servers. Only the plist changes.
func TestMacFromOwnJob(t *testing.T) {
	rec := &recorder{}
	e := testEnv(t, "darwin", rec)
	e.xpcService = "org.ikemen.host"
	exe, args := unixArgs(macRoot)
	plist := filepath.Join(e.home, "Library", "LaunchAgents", "org.ikemen.host.plist")
	for i := 0; i < 2; i++ { // turning it on again while on, too
		if err := e.enable(context.Background(), exe, args); err != nil {
			t.Fatal(err)
		}
	}
	if len(rec.calls) != 0 {
		t.Fatalf("calls = %q", rec.calls)
	}
	if on, _, _ := e.status(context.Background()); !on {
		t.Fatal("status")
	}
	if err := e.disable(context.Background()); err != nil || exists(plist) {
		t.Fatal(err)
	}
	if len(rec.calls) != 0 {
		t.Fatalf("calls = %q", rec.calls)
	}
	// Another launchd job's name (a Terminal window, say) changes nothing.
	e.xpcService = "application.com.apple.Terminal.1234"
	if err := e.enable(context.Background(), exe, args); err != nil {
		t.Fatal(err)
	}
	if len(rec.calls) != 2 {
		t.Fatalf("calls = %q", rec.calls)
	}
}
