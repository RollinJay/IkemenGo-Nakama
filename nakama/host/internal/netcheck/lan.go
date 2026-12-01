package netcheck

import (
	"cmp"
	"net"
	"net/netip"
	"slices"

	"github.com/ikemen-engine/Ikemen-GO/src/portmap"
)

// LANAddress is one IPv4 address of this computer on a local network (spec §5.2). It is shown
// on this computer only and never sent anywhere.
type LANAddress struct {
	Interface string       `json:"interface"`
	IP        netip.Addr   `json:"ip"`
	Prefix    netip.Prefix `json:"prefix"`
	MAC       string       `json:"mac,omitempty"` // "aa:bb:cc:dd:ee:ff"; empty when the interface has none
	// Gateway is the default gateway inside Prefix, when there is one: this is the address the
	// router forwards to.
	Gateway netip.Addr `json:"gateway,omitzero"`
}

// LANAddresses returns this computer's non-loopback, non-link-local IPv4 addresses on
// interfaces that are up. The address in the same subnet as a default gateway comes first,
// then private addresses, then the rest.
func LANAddresses() ([]LANAddress, error) {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	var in []ifaceAddrs
	for _, ifc := range ifaces {
		addrs, err := ifc.Addrs()
		if err != nil {
			continue
		}
		in = append(in, ifaceAddrs{iface: ifc, addrs: addrs})
	}
	return lanAddresses(in, portmap.DefaultGateways()), nil
}

type ifaceAddrs struct {
	iface net.Interface
	addrs []net.Addr
}

func lanAddresses(in []ifaceAddrs, gateways []netip.Addr) []LANAddress {
	var out []LANAddress
	for _, ia := range in {
		if ia.iface.Flags&net.FlagUp == 0 || ia.iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		for _, a := range ia.addrs {
			ipn, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			ip, ok := netip.AddrFromSlice(ipn.IP.To4())
			if !ok || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsUnspecified() {
				continue
			}
			ones, bits := ipn.Mask.Size()
			if bits != 32 {
				continue
			}
			l := LANAddress{Interface: ia.iface.Name, IP: ip, Prefix: netip.PrefixFrom(ip, ones).Masked()}
			if len(ia.iface.HardwareAddr) > 0 {
				l.MAC = ia.iface.HardwareAddr.String()
			}
			for _, gw := range gateways {
				if gw != ip && l.Prefix.Contains(gw) {
					l.Gateway = gw
					break
				}
			}
			out = append(out, l)
		}
	}
	rank := func(l LANAddress) int {
		switch {
		case l.Gateway.IsValid():
			return 0
		case l.IP.IsPrivate():
			return 1
		}
		return 2
	}
	slices.SortStableFunc(out, func(a, b LANAddress) int {
		if c := cmp.Compare(rank(a), rank(b)); c != 0 {
			return c
		}
		return cmp.Compare(a.Interface, b.Interface)
	})
	return out
}

// Gateway returns the router this computer sends its traffic to: the default route's gateway
// when the system tells it, else portmap's guess from the local networks. guessed reports the
// latter; the UI then says "probably".
func Gateway() (gw netip.Addr, guessed bool, ok bool) {
	if gws := portmap.DefaultGateways(); len(gws) > 0 {
		return gws[0], false, true
	}
	if gws := portmap.Gateways(); len(gws) > 0 {
		return gws[0], true, true
	}
	return netip.Addr{}, false, false
}

// RouterAdminURL is the usual address of the router's settings page.
func RouterAdminURL(gw netip.Addr) string {
	if !gw.IsValid() {
		return ""
	}
	if gw.Is6() {
		return "http://[" + gw.String() + "]/"
	}
	return "http://" + gw.String() + "/"
}
