// Package firewall reads the local firewall's state and turns it into advice (spec §4.3) and
// reads Windows' Smart App Control state (§4.8). It never changes anything and never needs
// admin rights: the fixes it suggests are commands for the user to run in an admin terminal.
//
// In test mode (IKEMEN_HOST_TEST=1) the real firewall and registry are not read unless
// IKEMEN_HOST_TEST_OS_READERS=1 is set too (the CI jobs that test the readers).
package firewall

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/store"
)

// Params says what the server needs to receive.
type Params struct {
	// Root is the data root. Windows and macOS rules are looked for on the version-free program
	// paths under it: <root>/programs/caddy/caddy[.exe] and <root>/bin/ikemen-host[-bg][.exe]
	// (spec §3.10).
	Root string
	// CaddyPort is the TCP port Caddy listens on (HostConfig.Caddy.HTTPSPort).
	CaddyPort int
	// RelayPort is the UDP relay's port, or 0 when the relay is off.
	RelayPort int
	// Running is the ikemen-host program that is running now, which is where the relay listens
	// and so the path Windows asks about and puts a block rule on. Until autostart copies the
	// program into <root>/bin (and for hosts that never turn autostart on) it is the downloaded
	// copy. Empty means Check reads it from the running process.
	Running string
}

// Report is what Check found.
type Report struct {
	OS string `json:"os"`
	// Firewall is "windows-defender", "macos", "ufw", "firewalld", "none" or "unknown".
	Firewall string `json:"firewall"`
	// Enabled is "yes", "no" or "unknown".
	Enabled string `json:"enabled"`
	// NetworkProfiles are Windows' connection profiles (the category decides which rules apply).
	NetworkProfiles []NetworkProfile `json:"network_profiles,omitempty"`
	// Programs are the rules or states found for each program that receives connections.
	Programs []ProgramState `json:"programs,omitempty"`
	// Findings are what the user should know or fix, most important first.
	Findings []Finding `json:"findings"`
	// Commands fix the problems found, for an admin terminal. The app never runs them.
	Commands []string `json:"commands,omitempty"`
}

// Finding is one line of advice.
type Finding struct {
	ID       string `json:"id"`
	Severity string `json:"severity"` // "info", "warn" or "error"
	Text     string `json:"text"`
}

// NetworkProfile is one Windows network connection and its category.
type NetworkProfile struct {
	Name      string `json:"name"`
	Interface string `json:"interface"`
	// Category is "Public", "Private" or "DomainAuthenticated".
	Category string `json:"category"`
}

// Rule is one inbound firewall rule for a program.
type Rule struct {
	Name    string `json:"name"`
	Enabled bool   `json:"enabled"`
	Action  string `json:"action"` // "allow", "block" or "unknown"
	// Profiles is where it applies: "Any", or a list such as "Private, Public".
	Profiles string `json:"profiles"`
	Program  string `json:"program"`
}

// ProgramState is what the firewall says about one program.
type ProgramState struct {
	Path string `json:"path"`
	// Purpose names what it receives, such as "TCP 8443 (players)".
	Purpose string `json:"purpose"`
	Rules   []Rule `json:"rules,omitempty"` // Windows
	// State is "allowed", "blocked", "not_listed" (no rule yet) or "unknown".
	State string `json:"state"`
}

// runner runs a command and returns its combined output.
type runner func(ctx context.Context, name string, args ...string) ([]byte, error)

// env is what a check reads the system through; tests replace it.
type env struct {
	goos     string
	run      runner
	lookPath func(string) (string, error)
	getenv   func(string) string // Windows: expands %VARIABLES% in netsh's program paths
	// executable returns the running program's path ("" when unknown); nil in tests.
	executable func() string
}

func realEnv() env {
	return env{goos: runtime.GOOS, run: runCommand, lookPath: lookPath, getenv: os.Getenv, executable: runningExecutable}
}

// runningExecutable is this program's path with symbolic links resolved, or "".
func runningExecutable() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	if p, err := filepath.EvalSymlinks(exe); err == nil {
		exe = p
	}
	return exe
}

// realReadersAllowed reports whether the real system may be read: always outside test mode,
// and in test mode only with IKEMEN_HOST_TEST_OS_READERS=1.
func realReadersAllowed() bool {
	return !store.TestMode() || os.Getenv("IKEMEN_HOST_TEST_OS_READERS") == "1"
}

// Check reads the firewall's state for the programs and ports in p and says what to do
// (spec §4.3). Problems reading the state become findings, not errors.
func Check(ctx context.Context, p Params) (Report, error) {
	if !realReadersAllowed() {
		return Report{OS: runtime.GOOS, Firewall: "unknown", Enabled: "unknown", Findings: []Finding{{
			ID: "test_mode", Severity: "info", Text: "Test mode (IKEMEN_HOST_TEST=1): the firewall was not read.",
		}}}, nil
	}
	return check(ctx, p, realEnv()), nil
}

func check(ctx context.Context, p Params, e env) Report {
	if e.goos != "windows" { // Windows sets a deadline per command (checkWindows)
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
	}
	if p.Running == "" && e.executable != nil {
		p.Running = e.executable()
	}
	switch e.goos {
	case "windows":
		return checkWindows(ctx, p, e)
	case "darwin":
		return checkMac(ctx, p, e)
	case "linux":
		return checkLinux(ctx, p, e)
	}
	return Report{OS: e.goos, Firewall: "unknown", Enabled: "unknown", Findings: []Finding{{
		ID: "unsupported", Severity: "info", Text: "This system's firewall is not checked. Make sure it lets TCP " + strconv.Itoa(p.CaddyPort) + " in.",
	}}}
}

// programs lists the programs that receive connections from outside: Caddy always, and
// ikemen-host (the UDP relay runs inside it) when the relay is on: the copies in <root>/bin,
// and the running copy when it is somewhere else (during the setup wizard, before autostart
// copies it into bin, it is the downloaded one). join builds paths in the target OS's form.
func programs(p Params, exe string, join func(...string) string) []ProgramState {
	out := []ProgramState{{
		Path:    join(p.Root, "programs", "caddy", "caddy"+exe),
		Purpose: "TCP " + strconv.Itoa(p.CaddyPort) + " (players)",
	}}
	if p.RelayPort > 0 {
		purpose := "UDP " + strconv.Itoa(p.RelayPort) + " (relay)"
		out = append(out, ProgramState{Path: join(p.Root, "bin", "ikemen-host"+exe), Purpose: purpose})
		if exe != "" {
			out = append(out, ProgramState{Path: join(p.Root, "bin", "ikemen-host-bg"+exe), Purpose: purpose})
		}
		if p.Running != "" {
			same := func(x ProgramState) bool { return x.Path == p.Running }
			if exe != "" {
				same = func(x ProgramState) bool { return samePath(x.Path, p.Running) }
			}
			if !slices.ContainsFunc(out, same) {
				out = append(out, ProgramState{Path: p.Running, Purpose: "UDP " + strconv.Itoa(p.RelayPort) + " (relay, the copy running now)"})
			}
		}
	}
	return out
}

// winJoin joins Windows path elements with backslashes, whatever OS this runs on.
func winJoin(parts ...string) string {
	var b strings.Builder
	for i, s := range parts {
		s = strings.ReplaceAll(s, "/", `\`)
		if i > 0 {
			s = strings.TrimLeft(s, `\`)
			if !strings.HasSuffix(b.String(), `\`) {
				b.WriteByte('\\')
			}
		}
		b.WriteString(s)
	}
	return b.String()
}

// unixJoin joins Unix path elements.
func unixJoin(parts ...string) string { return filepath.ToSlash(filepath.Join(parts...)) }

// shellQuote quotes s for a POSIX shell.
func shellQuote(s string) string {
	if s != "" && strings.IndexFunc(s, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("/._-+=:@%", r))
	}) < 0 {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
