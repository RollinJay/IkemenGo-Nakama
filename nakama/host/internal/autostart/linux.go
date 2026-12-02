package autostart

import (
	"bufio"
	"context"
	"errors"
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/store"
)

// systemdUnit is the user unit of spec §4.4.
func systemdUnit(exe string, args []string) string {
	words := make([]string, 0, len(args)+1)
	for _, w := range append([]string{exe}, args...) {
		words = append(words, systemdQuote(w))
	}
	return "[Unit]\n" +
		"Description=IKEMEN Server Host\n" +
		"\n" +
		"[Service]\n" +
		"Type=simple\n" +
		"ExecStart=" + strings.Join(words, " ") + "\n" +
		"Restart=on-failure\n" +
		"RestartSec=10\n" +
		"KillMode=mixed\n" +
		"TimeoutStopSec=60\n" +
		"\n" +
		"[Install]\n" +
		"WantedBy=default.target\n"
}

// systemdQuote writes one ExecStart word: "%" and "$" are doubled (specifiers and variables),
// and a word with spaces, quotes, backslashes or ";" is double-quoted with C escapes.
func systemdQuote(s string) string {
	s = strings.ReplaceAll(s, "%", "%%")
	s = strings.ReplaceAll(s, "$", "$$")
	if s != "" && !strings.ContainsAny(s, " \t\"'\\;") {
		return s
	}
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `"`, `\"`)
	return `"` + s + `"`
}

// desktopEntry is the XDG autostart file used without systemd (it needs a desktop login).
func desktopEntry(exe string, args []string) string {
	words := make([]string, 0, len(args)+1)
	for _, w := range append([]string{exe}, args...) {
		words = append(words, desktopQuote(w))
	}
	return "[Desktop Entry]\n" +
		"Type=Application\n" +
		"Name=IKEMEN Server Host\n" +
		"Comment=Starts IKEMEN Server Host at login\n" +
		"Exec=" + strings.Join(words, " ") + "\n" +
		"Terminal=false\n" +
		"NoDisplay=true\n" +
		"X-GNOME-Autostart-enabled=true\n"
}

// desktopQuote writes one Exec argument (Desktop Entry Specification, "The Exec key"): an
// argument with reserved characters is double-quoted with `"`, "`", "$" and "\" escaped by a
// backslash; then, as for every string value, each backslash is doubled, and "%" is "%%".
func desktopQuote(s string) string {
	if s != "" && !strings.ContainsAny(s, " \t\n\"'\\><~|&;$*?#()`") {
		return strings.ReplaceAll(s, "%", "%%")
	}
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		if strings.ContainsRune("\"`$\\", r) {
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	b.WriteByte('"')
	return strings.ReplaceAll(strings.ReplaceAll(b.String(), `\`, `\\`), "%", "%%")
}

func (e env) unitPath() string {
	if e.dir != "" {
		return filepath.Join(e.dir, e.names.unit)
	}
	return filepath.Join(e.configDir, "systemd", "user", e.names.unit)
}

func (e env) desktopPath() string {
	if e.dir != "" {
		return filepath.Join(e.dir, e.names.desktop)
	}
	return filepath.Join(e.configDir, "autostart", e.names.desktop)
}

// systemdAvailable reports whether this system runs systemd and its user manager answers.
func systemdAvailable(ctx context.Context, run runner) bool {
	if fi, err := os.Stat("/run/systemd/system"); err != nil || !fi.IsDir() {
		return false
	}
	_, err := run(ctx, "systemctl", "--user", "show-environment")
	return err == nil
}

func (e env) linuxMechanism(ctx context.Context) string {
	switch e.mechanism {
	case Systemd, XDGAutostart:
		return e.mechanism
	}
	if e.dir != "" {
		return Systemd // no systemctl call in the test folder mode
	}
	if e.hasSystemd(ctx) {
		return Systemd
	}
	return XDGAutostart
}

func (e env) enableLinux(ctx context.Context, exe string, args []string) error {
	if e.linuxMechanism(ctx) == XDGAutostart {
		if err := writeFile(e.desktopPath(), []byte(desktopEntry(exe, args))); err != nil {
			return err
		}
		if e.dir == "" {
			// One mechanism at a time.
			e.disableSystemd(ctx)
		}
		return nil
	}
	if err := writeFile(e.unitPath(), []byte(systemdUnit(exe, args))); err != nil {
		return err
	}
	if e.dir != "" {
		return nil
	}
	if out, err := e.run(ctx, "systemctl", "--user", "daemon-reload"); err != nil {
		return cmdError("systemctl --user daemon-reload", out, err)
	}
	if out, err := e.run(ctx, "systemctl", "--user", "enable", e.names.unit); err != nil {
		return cmdError("systemctl --user enable", out, err)
	}
	return removeFile(e.desktopPath())
}

// disableSystemd disables and removes the unit if it is there; it reports what failed.
func (e env) disableSystemd(ctx context.Context) error {
	path := e.unitPath()
	if !exists(path) {
		return nil
	}
	var errs []error
	if out, err := e.run(ctx, "systemctl", "--user", "disable", e.names.unit); err != nil {
		errs = append(errs, cmdError("systemctl --user disable", out, err))
	}
	if err := removeFile(path); err != nil {
		errs = append(errs, err)
	}
	if out, err := e.run(ctx, "systemctl", "--user", "daemon-reload"); err != nil {
		errs = append(errs, cmdError("systemctl --user daemon-reload", out, err))
	}
	return errors.Join(errs...)
}

func (e env) disableLinux(ctx context.Context) error {
	if e.dir != "" {
		return errors.Join(removeFile(e.unitPath()), removeFile(e.desktopPath()))
	}
	return errors.Join(e.disableSystemd(ctx), removeFile(e.desktopPath()))
}

func (e env) statusLinux(ctx context.Context) (bool, string, error) {
	if exists(e.unitPath()) {
		if e.dir != "" {
			return true, Systemd, nil
		}
		out, _ := e.run(ctx, "systemctl", "--user", "is-enabled", e.names.unit)
		return strings.TrimSpace(string(out)) == "enabled", Systemd, nil
	}
	if f, err := os.Open(e.desktopPath()); err == nil {
		defer f.Close()
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			line := strings.ReplaceAll(sc.Text(), " ", "")
			if line == "Hidden=true" || line == "X-GNOME-Autostart-enabled=false" {
				return false, XDGAutostart, nil
			}
		}
		return true, XDGAutostart, nil
	}
	return false, "", nil
}

// LingerEnabled reports whether systemd keeps this user's services running without a login
// (loginctl's Linger).
func LingerEnabled() (bool, error) {
	if !linuxReal() {
		return false, ErrUnsupported
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	return lingerEnabled(ctx, runCommand, currentUser())
}

// EnableLinger asks logind, without sudo, to keep this user's services running without a
// login (loginctl enable-linger); polkit allows it for an active local session. The UI shows
// the result and, when it fails, the command for the user to run (spec §4.4).
func EnableLinger() error {
	if !linuxReal() {
		return ErrUnsupported
	}
	if store.TestMode() {
		return ErrTestMode
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if out, err := runCommand(ctx, "loginctl", "enable-linger"); err != nil {
		return cmdError("loginctl enable-linger", out, err)
	}
	return nil
}

func lingerEnabled(ctx context.Context, run runner, name string) (bool, error) {
	out, err := run(ctx, "loginctl", "show-user", name, "--property=Linger", "--value")
	if err != nil {
		return false, cmdError("loginctl show-user", out, err)
	}
	return strings.TrimSpace(string(out)) == "yes", nil
}

func linuxReal() bool { return runtime.GOOS == "linux" }

func currentUser() string {
	if u, err := user.Current(); err == nil {
		return u.Username
	}
	return os.Getenv("USER")
}
