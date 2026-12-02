package programs

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

var versionRE = regexp.MustCompile(`\d+\.\d+(?:\.\d+)?`)

// ProbeVersion runs the program and returns the version it reports: `nakama --version`
// ("3.41.0+cab8af58" gives "3.41.0"), `caddy version` ("v2.11.9 h1:…" gives "2.11.9") and
// `bin/postgres --version` ("postgres (PostgreSQL) 17.12" gives "17.12"). For PostgreSQL, path
// is the folder holding bin/ or the postgres executable.
func ProbeVersion(p Program, path string) (string, error) {
	exe, args := path, []string{"--version"}
	switch p {
	case Nakama:
	case Caddy:
		args = []string{"version"}
	case PostgreSQL:
		if fi, err := os.Stat(path); err == nil && fi.IsDir() {
			exe = filepath.Join(path, "bin", "postgres")
			if runtime.GOOS == "windows" {
				exe += ".exe"
			}
		}
	default:
		return "", fmt.Errorf("programs: unknown program %q", p)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.Env = append(os.Environ(), "NAKAMA_TELEMETRY=0")
	hideWindow(cmd)
	out, err := cmd.Output()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) && len(ee.Stderr) > 0 {
			return "", fmt.Errorf("programs: %s: %w: %s", filepath.Base(exe), err, firstLine(string(ee.Stderr)))
		}
		return "", fmt.Errorf("programs: %s: %w", filepath.Base(exe), err)
	}
	return parseVersion(p, string(out))
}

func parseVersion(p Program, out string) (string, error) {
	line := firstLine(out)
	if p == PostgreSQL && !strings.Contains(line, "PostgreSQL") {
		return "", fmt.Errorf("programs: not a PostgreSQL server: %q", line)
	}
	v := versionRE.FindString(line)
	if v == "" {
		return "", fmt.Errorf("programs: no version in %q", line)
	}
	return v, nil
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexAny(s, "\r\n"); i >= 0 {
		s = s[:i]
	}
	if len(s) > 200 {
		s = s[:200]
	}
	return s
}

// DuckDNSModule is the Caddy module the alternate-port path (a certificate through DuckDNS)
// needs. The stock Caddy that ikemen-host downloads does not have it.
const DuckDNSModule = "dns.providers.duckdns"

// CaddyHasModule runs `caddy list-modules` with the Caddy at exe and reports whether module is
// in its list.
func CaddyHasModule(exe, module string) (bool, error) {
	if exe == "" {
		return false, errors.New("programs: Caddy is not installed")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "list-modules")
	hideWindow(cmd)
	out, err := cmd.Output()
	if err != nil {
		return false, fmt.Errorf("programs: %s list-modules: %w", filepath.Base(exe), err)
	}
	for _, line := range strings.Split(string(out), "\n") {
		if strings.TrimSpace(line) == module {
			return true, nil
		}
	}
	return false, nil
}
