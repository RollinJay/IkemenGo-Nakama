// Command osreaders runs IKEMEN Server Host's real operating-system readers once and prints what
// they found (spec §7.4): the firewall check (Windows Defender's network profiles and program
// rules, the macOS application firewall, ufw or firewalld) and the Smart App Control state. It
// changes nothing and needs no administrator rights. The host-smoke workflow runs it on every
// OS to show that the readers return a value on a real system:
//
//	go run ./nakama/host/tools/osreaders -strict
//
// With -strict it fails when a reader that should answer on this OS did not (Windows: the
// firewall, at least one network profile and the Smart App Control state; macOS: the
// application firewall's state). Linux distributions differ too much to require an answer.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/firewall"
)

// result is what the readers returned.
type result struct {
	Firewall        firewall.Report   `json:"firewall"`
	SmartAppControl firewall.SACState `json:"smart_app_control"`
	SACError        string            `json:"smart_app_control_error,omitempty"`
}

func main() {
	if err := run(os.Args[1:], os.Stdout, os.Stderr); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return
		}
		fmt.Fprintln(os.Stderr, "osreaders:", err)
		os.Exit(1)
	}
}

func run(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("osreaders", flag.ContinueOnError)
	fs.SetOutput(stderr)
	strict := fs.Bool("strict", false, "fail when a reader that should answer on this OS did not")
	root := fs.String("root", "", "the data root whose program paths the firewall rules are looked up for (default: a temporary folder)")
	caddyPort := fs.Int("caddy-port", 18443, "Caddy's HTTPS port")
	relayPort := fs.Int("relay-port", 17363, "the UDP relay's port (0: relay off)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *root == "" {
		dir, err := os.MkdirTemp("", "osreaders-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(dir)
		*root = dir
	}
	// The Windows check gives each command its own deadline (up to 100 s in all).
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	if *strict {
		firewall.Debugf = func(format string, args ...any) { fmt.Fprintf(stderr, format+"\n", args...) }
	}
	var r result
	var err error
	r.Firewall, err = firewall.Check(ctx, firewall.Params{Root: *root, CaddyPort: *caddyPort, RelayPort: *relayPort})
	if err != nil {
		return fmt.Errorf("firewall check: %w", err)
	}
	r.SmartAppControl, err = firewall.SmartAppControl()
	if err != nil {
		r.SACError = err.Error()
	}
	out, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	fmt.Fprintln(stdout, string(out))
	if *strict {
		if problems := check(runtime.GOOS, r); len(problems) > 0 {
			if runtime.GOOS == "windows" {
				windowsDiagnostics(stderr)
			}
			return errors.New("readers did not answer: " + strings.Join(problems, "; "))
		}
	}
	return nil
}

// check lists what a reader failed to return on goos.
func check(goos string, r result) []string {
	var p []string
	for _, f := range r.Firewall.Findings {
		if f.ID == "test_mode" {
			p = append(p, "test mode: set IKEMEN_HOST_TEST_OS_READERS=1 (or leave IKEMEN_HOST_TEST unset)")
		}
	}
	switch goos {
	case "windows":
		if r.Firewall.Firewall != "windows-defender" {
			p = append(p, fmt.Sprintf("firewall %q, want windows-defender", r.Firewall.Firewall))
		}
		if len(r.Firewall.NetworkProfiles) == 0 {
			p = append(p, "no network profile was read")
		}
		if r.SACError != "" {
			p = append(p, "Smart App Control: "+r.SACError)
		} else if r.SmartAppControl == firewall.SACUnknown {
			p = append(p, "Smart App Control state unknown")
		}
	case "darwin":
		if r.Firewall.Firewall != "macos" || r.Firewall.Enabled == "unknown" {
			p = append(p, fmt.Sprintf("macOS firewall %q enabled %q", r.Firewall.Firewall, r.Firewall.Enabled))
		}
	}
	return p
}

// diagScript runs each cmdlet the firewall reader uses, with its time, output and errors, so a
// failed -strict run on a CI image shows why.
const diagScript = `$ErrorActionPreference = 'Continue'
"PowerShell $($PSVersionTable.PSVersion) on $([Environment]::OSVersion.VersionString), $env:PROCESSOR_ARCHITECTURE"
foreach ($c in 'Get-NetConnectionProfile', 'Get-NetFirewallProfile', 'Get-NetFirewallApplicationFilter') {
  $sw = [Diagnostics.Stopwatch]::StartNew()
  try { $r = @(& $c -ErrorAction Stop); "$c : $($r.Count) item(s) in $($sw.ElapsedMilliseconds) ms" } catch { "$c FAILED after $($sw.ElapsedMilliseconds) ms: $_" }
  if ($c -eq 'Get-NetConnectionProfile') { $r | Format-List Name, InterfaceAlias, NetworkCategory | Out-String -Width 200 }
  if ($c -eq 'Get-NetFirewallProfile') { $r | Format-Table Name, Enabled | Out-String -Width 200 }
}
'Get-NetAdapter:'; Get-NetAdapter | Format-Table Name, Status, InterfaceDescription | Out-String -Width 200
'NlaSvc:'; Get-Service NlaSvc, netprofm | Format-Table Name, Status | Out-String -Width 200`

// windowsDiagnostics prints what diagScript finds (Windows only; errors are printed too).
func windowsDiagnostics(w io.Writer) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	out, err := exec.CommandContext(ctx, "powershell", "-NoProfile", "-NonInteractive", "-Command", diagScript).CombinedOutput()
	fmt.Fprintf(w, "--- Windows reader diagnostics (err %v) ---\n%s\n--- end ---\n", err, out)
}
