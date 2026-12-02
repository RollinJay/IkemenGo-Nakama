package cli

import (
	"errors"
	"os"
	"os/exec"
	"runtime"
)

// errNoDisplay means there is no desktop to open a browser on (a server over SSH).
var errNoDisplay = errors.New("no desktop session to open a browser in")

// openBrowser opens url in the user's browser (spec §4.1): rundll32 on Windows, open on macOS,
// xdg-open on Linux when there is a display.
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
