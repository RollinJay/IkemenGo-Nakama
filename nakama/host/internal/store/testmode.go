package store

import (
	"fmt"
	"os"
)

// TestMode reports whether IKEMEN_HOST_TEST=1 is set (spec §7). In test mode the defaults use
// the fixed test ports and CheckPort refuses the production ports.
func TestMode() bool { return os.Getenv("IKEMEN_HOST_TEST") == "1" }

// CheckPort refuses, in test mode, every port that production servers on a developer's PC may
// use: 80, 443, 7348-7362, 8080 and 8443. Outside test mode it accepts any port 1-65535.
func CheckPort(port int) error {
	if port < 1 || port > 65535 {
		return fmt.Errorf("store: port %d out of range", port)
	}
	if !TestMode() {
		return nil
	}
	if port == 80 || port == 443 || port == 8080 || port == 8443 || (port >= 7348 && port <= 7362) {
		return fmt.Errorf("store: port %d is refused in test mode (IKEMEN_HOST_TEST=1)", port)
	}
	return nil
}
