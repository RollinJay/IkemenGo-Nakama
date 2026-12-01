//go:build darwin && !ios

package portmap

import (
	"context"
	"net/netip"
	"os/exec"
	"time"
)

// systemGateways asks route(8) for the default route's gateway on macOS.
func systemGateways() []netip.Addr {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/sbin/route", "-n", "get", "default").Output()
	if err != nil {
		return nil
	}
	return parseRouteGet(out)
}
