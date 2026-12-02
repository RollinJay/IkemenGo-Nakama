// Package autostart starts the supervisor at login without admin rights (spec §4.4): a systemd
// user unit on Linux (an XDG autostart entry without systemd), a LaunchAgent on macOS, and a
// Task Scheduler logon task on Windows, with the HKCU Run key as the fallback when schtasks is
// refused.
//
// Enable is only called with the stable copy of the program in <root>/bin, so autostart never
// points into Downloads or a versioned folder (and on macOS never into a privacy-protected one).
//
// IKEMEN_HOST_AUTOSTART_DIR (tests): the unit, plist, task XML or .reg text is written into that
// folder instead of its real place, and no systemctl, launchctl, schtasks or registry call is
// made. In test mode (IKEMEN_HOST_TEST=1) Enable and Disable refuse to run without it.
// IKEMEN_HOST_AUTOSTART_MECHANISM forces one mechanism ("systemd", "xdg-autostart",
// "task-scheduler" or "hkcu-run"), for tests of the fallbacks.
package autostart

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/user"
	"path"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/store"
)

// Mechanisms, as Status reports them.
const (
	Systemd       = "systemd"
	XDGAutostart  = "xdg-autostart"
	Launchd       = "launchd"
	TaskScheduler = "task-scheduler"
	HKCURun       = "hkcu-run"
)

var (
	// ErrTestMode is returned in test mode when IKEMEN_HOST_AUTOSTART_DIR is not set.
	ErrTestMode = errors.New("autostart: test mode (IKEMEN_HOST_TEST=1) writes only to IKEMEN_HOST_AUTOSTART_DIR")
	// ErrNotStable is returned for an executable that is not the stable copy in <root>/bin.
	ErrNotStable = errors.New("autostart: the program must be the copy in <data folder>/bin")
	// ErrUnsupported is returned on systems without a mechanism (android, ios, others).
	ErrUnsupported = errors.New("autostart: not supported on this system")
)

// names are the entries autostart creates. Tests of the real systemd path use a unique unit
// name, so they never touch the real one.
type names struct {
	unit     string // systemd user unit
	desktop  string // XDG autostart file
	label    string // launchd label (the plist is <label>.plist)
	task     string // Task Scheduler task
	runValue string // HKCU Run value
}

var defaultNames = names{
	unit:     "ikemen-host.service",
	desktop:  "ikemen-host.desktop",
	label:    "org.ikemen.host",
	task:     "IKEMEN Server Host",
	runValue: "IKEMEN Server Host",
}

// runner runs a command and returns its combined output.
type runner func(ctx context.Context, name string, args ...string) ([]byte, error)

// env is what autostart reads and changes the system through; tests replace parts of it.
type env struct {
	goos      string
	names     names
	dir       string // IKEMEN_HOST_AUTOSTART_DIR
	mechanism string // IKEMEN_HOST_AUTOSTART_MECHANISM
	home      string
	configDir string // Linux: $XDG_CONFIG_HOME or ~/.config
	run       runner
	// hasSystemd reports whether a systemd user manager is reachable (Linux).
	hasSystemd func(ctx context.Context) bool
	uid        string // macOS: for gui/<uid>
	winUser    string // Windows: DOMAIN\user, for the logon trigger
	reg        regOps // Windows: the HKCU Run key
	tempDir    string
	retryWait  time.Duration // macOS: between bootstrap attempts
	xpcService string        // macOS: XPC_SERVICE_NAME, the launchd job this process runs as
}

func realEnv() (env, error) {
	e := env{
		goos:       runtime.GOOS,
		names:      defaultNames,
		dir:        os.Getenv("IKEMEN_HOST_AUTOSTART_DIR"),
		mechanism:  os.Getenv("IKEMEN_HOST_AUTOSTART_MECHANISM"),
		run:        runCommand,
		reg:        realRegistry{},
		tempDir:    os.TempDir(),
		retryWait:  time.Second,
		xpcService: os.Getenv("XPC_SERVICE_NAME"),
	}
	e.hasSystemd = func(ctx context.Context) bool { return systemdAvailable(ctx, e.run) }
	if u, err := user.Current(); err == nil {
		e.uid, e.winUser = u.Uid, u.Username
	} else {
		e.uid = strconv.Itoa(os.Getuid())
	}
	if e.dir != "" {
		return e, nil
	}
	if store.TestMode() {
		return e, ErrTestMode
	}
	var err error
	if e.home, err = os.UserHomeDir(); err != nil {
		return e, err
	}
	e.configDir = os.Getenv("XDG_CONFIG_HOME")
	if e.configDir == "" || !filepath.IsAbs(e.configDir) {
		e.configDir = filepath.Join(e.home, ".config")
	}
	return e, nil
}

// Enable makes the program start at login with args. exe is <root>/bin/ikemen-host (on
// Windows <root>\bin\ikemen-host-bg.exe), args typically ["--data", root, "run",
// "--no-browser"]. It does not start the program now on Linux and Windows; on macOS launchd
// starts it at once (RunAtLoad), and a second supervisor stops at the store lock.
func Enable(exe string, args []string) error {
	e, err := realEnv()
	if err != nil {
		return err
	}
	return e.enable(context.Background(), exe, args)
}

// Disable removes every autostart entry Enable may have made (all mechanisms of this OS).
// In test mode without IKEMEN_HOST_AUTOSTART_DIR there is nothing to remove, so it does
// nothing, matching Status.
func Disable() error {
	e, err := realEnv()
	if errors.Is(err, ErrTestMode) {
		return nil
	}
	if err != nil {
		return err
	}
	return e.disable(context.Background())
}

// Status reports whether autostart is on and through which mechanism (Systemd, XDGAutostart,
// Launchd, TaskScheduler or HKCURun); the mechanism is "" when it is off.
func Status() (bool, string, error) {
	e, err := realEnv()
	if errors.Is(err, ErrTestMode) {
		return false, "", nil
	}
	if err != nil {
		return false, "", err
	}
	return e.status(context.Background())
}

func (e env) enable(ctx context.Context, exe string, args []string) error {
	if err := e.validate(exe, args); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	switch e.goos {
	case "linux":
		return e.enableLinux(ctx, exe, args)
	case "darwin":
		return e.enableMac(ctx, exe, args)
	case "windows":
		return e.enableWindows(ctx, exe, args)
	}
	return ErrUnsupported
}

func (e env) disable(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	switch e.goos {
	case "linux":
		return e.disableLinux(ctx)
	case "darwin":
		return e.disableMac(ctx)
	case "windows":
		return e.disableWindows(ctx)
	}
	return ErrUnsupported
}

func (e env) status(ctx context.Context) (bool, string, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	switch e.goos {
	case "linux":
		return e.statusLinux(ctx)
	case "darwin":
		return e.statusMac(ctx)
	case "windows":
		return e.statusWindows(ctx)
	}
	return false, "", nil
}

// validate checks that exe is an absolute path in a folder named bin, that it is ikemen-host,
// and that nothing has a control character (each format is one line per entry).
func (e env) validate(exe string, args []string) error {
	// The target OS's path rules, whatever OS this runs on (tests make every OS's files).
	abs, dir, base := path.IsAbs(exe), path.Base(path.Dir(exe)), path.Base(exe)
	if e.goos == "windows" {
		w := strings.ReplaceAll(exe, "/", `\`)
		abs = len(w) > 3 && (w[1] == ':' && w[2] == '\\' || strings.HasPrefix(w, `\\`))
		i := strings.LastIndexByte(w, '\\')
		dir, base = w[:max(i, 0)], w[i+1:]
		dir = dir[strings.LastIndexByte(dir, '\\')+1:]
	}
	if !abs || !strings.EqualFold(dir, "bin") || !strings.HasPrefix(strings.ToLower(base), "ikemen-host") {
		return fmt.Errorf("%w: %s", ErrNotStable, exe)
	}
	for _, s := range append([]string{exe}, args...) {
		if strings.ContainsFunc(s, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
			return fmt.Errorf("autostart: control character in %q", s)
		}
	}
	return nil
}

// writeFile writes data to path (0644; the folder 0755), through a temporary file.
func writeFile(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".autostart-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o644); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// removeFile removes path; a missing file is fine.
func removeFile(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// cmdError adds a command's output to its error.
func cmdError(what string, out []byte, err error) error {
	msg := strings.TrimSpace(string(out))
	if len(msg) > 300 {
		msg = msg[:300]
	}
	if msg == "" {
		return fmt.Errorf("autostart: %s: %w", what, err)
	}
	return fmt.Errorf("autostart: %s: %w: %s", what, err, msg)
}
