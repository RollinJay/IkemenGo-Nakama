package portmap

import (
	"bufio"
	"bytes"
	"net/netip"
	"strings"
)

// parseRouteGet reads the gateway from the output of macOS's
// "route -n get default":
//
//	   route to: default
//	destination: default
//	       mask: default
//	    gateway: 192.168.0.1
//	  interface: en0
//
// A default route through an interface (a VPN) has no gateway line, or one
// naming a link (link#12), and gives nothing.
func parseRouteGet(out []byte) []netip.Addr {
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		k, v, ok := strings.Cut(sc.Text(), ":")
		if !ok || strings.TrimSpace(k) != "gateway" {
			continue
		}
		a, err := netip.ParseAddr(strings.TrimSpace(v))
		if err != nil || !a.Unmap().Is4() || a.IsUnspecified() {
			return nil
		}
		return []netip.Addr{a.Unmap()}
	}
	return nil
}
