package cli

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"time"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/api"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/privfile"
)

// errNoDisplay means there is no desktop to open a browser on (a server over SSH).
var errNoDisplay = errors.New("no desktop session to open a browser in")

// openBrowser opens url (a launch file's path, see writeLaunchFile) in the user's browser
// (spec §4.1): rundll32 on Windows, open on macOS, xdg-open on Linux when there is a display.
func openBrowser(url string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	case "darwin":
		cmd = exec.Command("open", url)
	default:
		if os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
			return errNoDisplay
		}
		cmd = exec.Command("xdg-open", url)
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	go cmd.Wait()
	return nil
}

// launchFileMaxAge is how long a launch file is kept: its token is dead long before.
const launchFileMaxAge = 2 * api.LaunchTokenTTL

// writeLaunchFile writes the page that signs the browser in (api.LaunchFile) into root's
// private run/ folder and returns its path. The browser opener gets this path, never the
// token: another local user can read a program's command line, but not this file. Launch
// files older than launchFileMaxAge are removed first.
func writeLaunchFile(root string, port int, token string, now time.Time) (string, error) {
	dir := filepath.Join(root, "run")
	if old, err := filepath.Glob(filepath.Join(dir, "launch-*.html")); err == nil {
		for _, p := range old {
			if fi, err := os.Lstat(p); err == nil && now.Sub(fi.ModTime()) > launchFileMaxAge {
				os.Remove(p)
			}
		}
	}
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	p := filepath.Join(dir, "launch-"+hex.EncodeToString(b)+".html")
	if err := privfile.Write(p, api.LaunchFile("http://127.0.0.1:"+strconv.Itoa(port), token)); err != nil {
		return "", err
	}
	return p, nil
}

// openLaunch opens the UI of the supervisor on port with a launch token, through a launch file.
func (a *app) openLaunch(root string, port int, token string) error {
	p, err := writeLaunchFile(root, port, token, time.Now())
	if err != nil {
		return err
	}
	return a.env.OpenBrowser(p)
}
