// Package netcheck finds out how this computer sits on its network and whether players can
// reach it (spec §5.2-§5.5): LAN addresses and the gateway, the router's WAN address and what it
// says about CGNAT and double NAT, the local TLS chain and hairpin NAT, the port-forwarding
// guidance, and optional automatic forwarding through src/portmap.
//
// Nothing here talks to a third party. In test mode (IKEMEN_HOST_TEST=1) router queries and
// mappings go only to routers on loopback addresses (the tests' fakes), and the TLS checks dial
// only loopback addresses and never a production port.
package netcheck

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strings"
	"time"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/store"
	"github.com/ikemen-engine/Ikemen-GO/src/portmap"
)

// WANState classifies the router's WAN address (spec §5.3).
type WANState string

const (
	// WANOK: the router has a public address (equal to the DNS address when one was given).
	WANOK WANState = "ok"
	// WANCGNAT: the provider shares one public address among many homes (100.64.0.0/10, or
	// DS-Lite's 192.0.0.0/24): nobody can reach a server at home.
	WANCGNAT WANState = "cgnat"
	// WANDoubleNAT: the router's WAN address is private (RFC 1918): another router is in front.
	WANDoubleNAT WANState = "double_nat"
	// WANMismatch: the router's address is public but differs from the DNS address, so DNS is
	// stale or a VPN is in use.
	WANMismatch WANState = "mismatch"
	// WANUnknown: no router answered and nothing was typed, or the address means nothing here.
	WANUnknown WANState = "unknown"
)

var (
	cgnatRanges = []netip.Prefix{
		netip.MustParsePrefix("100.64.0.0/10"), // shared address space (RFC 6598)
		netip.MustParsePrefix("192.0.0.0/24"),  // DS-Lite: the carrier's AFTR does the NAT (RFC 6333)
	}
	privateRanges = []netip.Prefix{
		netip.MustParsePrefix("10.0.0.0/8"),
		netip.MustParsePrefix("172.16.0.0/12"),
		netip.MustParsePrefix("192.168.0.0/16"),
	}
	// Addresses no router reports as a real WAN address. The documentation ranges (TEST-NET)
	// count as public, as in src/portmap, so tests can use them.
	meaninglessRanges = []netip.Prefix{
		netip.MustParsePrefix("0.0.0.0/8"),
		netip.MustParsePrefix("127.0.0.0/8"),
		netip.MustParsePrefix("169.254.0.0/16"),
		netip.MustParsePrefix("198.18.0.0/15"),
		netip.MustParsePrefix("224.0.0.0/4"),
		netip.MustParsePrefix("240.0.0.0/4"),
	}
)

func inAny(a netip.Addr, ps []netip.Prefix) bool {
	for _, p := range ps {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

// ClassifyWAN classifies the router's WAN address, compared with the public host's DNS
// address when dnsIP is not nil (spec §5.3). Only IPv4 is judged; an IPv6 or missing routerWAN
// is WANUnknown.
func ClassifyWAN(routerWAN, dnsIP net.IP) WANState {
	r, ok := addr4(routerWAN)
	if !ok {
		return WANUnknown
	}
	switch {
	case inAny(r, cgnatRanges):
		return WANCGNAT
	case inAny(r, privateRanges):
		return WANDoubleNAT
	case inAny(r, meaninglessRanges):
		return WANUnknown
	}
	if dnsIP == nil {
		return WANOK
	}
	if d, ok := addr4(dnsIP); ok && d == r {
		return WANOK
	}
	return WANMismatch
}

func addr4(ip net.IP) (netip.Addr, bool) {
	ip4 := ip.To4()
	if ip4 == nil {
		return netip.Addr{}, false
	}
	a, ok := netip.AddrFromSlice(ip4)
	return a, ok
}

// Advice is the text the UI shows for the state (spec §5.3). It is empty for WANOK.
func (s WANState) Advice() string {
	switch s {
	case WANCGNAT:
		return "Your internet provider shares one public address among many homes, so nobody can reach a server at your home. Ask your provider for a public IPv4 address, or use a VPS."
	case WANDoubleNAT:
		return "Your router is behind another router or modem that also does NAT, so a port forward on your router alone does not reach this computer. Put the modem in bridge mode, forward the ports on both devices, or use a VPS."
	case WANMismatch:
		return "Your router's public address is not the address your public name points to. If you just changed the name or your address changed, wait a few minutes and check again. A VPN on this computer or on the router also causes this."
	case WANUnknown:
		return "Your router did not say what its public address is (UPnP and NAT-PMP may simply be off). You can copy the \"WAN IP\" or \"Internet IP\" from your router's status page into the field to check it, or carry on."
	}
	return ""
}

// WANReport is the result of QuickWAN.
type WANReport struct {
	State     WANState `json:"state"`
	RouterWAN string   `json:"router_wan,omitempty"`
	// Source is where RouterWAN came from: "natpmp" or "upnp" (the router), "typed" (the user),
	// or "none".
	Source string `json:"source"`
	Advice string `json:"advice,omitempty"`
	// Detail says why the router gave no address, when it did not.
	Detail string `json:"detail,omitempty"`
}

// WANOptions adjusts QuickWAN.
type WANOptions struct {
	// Typed is the WAN address the user copied from the router's status page. When it is set,
	// the router is not asked.
	Typed string
	// Router names the routers to ask (portmap's Gateways, Routers, PCPPort, SSDPAddr). The zero
	// value asks this machine's routers, which test mode refuses: tests pass fakes on loopback
	// addresses.
	Router portmap.Options
	// Timeout bounds the router queries. Default 4 s.
	Timeout time.Duration
}

// ErrBadAddress is returned by QuickWAN for a typed address that is not an IPv4 address.
var ErrBadAddress = errors.New("netcheck: not an IPv4 address")

// QuickWAN classifies the connection before anything is downloaded (spec §1.1 step 1, §5.3):
// from the address the user typed, or else from the router's answer to read-only UPnP and
// NAT-PMP queries, which map nothing. With no answer the state is WANUnknown and Detail says
// why; the only error is a typed address that does not parse.
func QuickWAN(ctx context.Context, opt WANOptions) (WANReport, error) {
	if t := strings.TrimSpace(opt.Typed); t != "" {
		ip := net.ParseIP(t)
		if ip == nil || ip.To4() == nil {
			return WANReport{}, fmt.Errorf("%w: %q", ErrBadAddress, t)
		}
		return report(ip.To4(), "typed", ""), nil
	}
	if err := routerQueryAllowed(opt.Router); err != nil {
		return report(nil, "none", err.Error()), nil
	}
	timeout := opt.Timeout
	if timeout <= 0 {
		timeout = 4 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	ip, method, err := portmap.ExternalAddress(ctx, opt.Router)
	if err != nil {
		return report(nil, "none", "the router did not answer (UPnP and NAT-PMP)"), nil
	}
	return report(ip, method, ""), nil
}

func report(ip net.IP, source, detail string) WANReport {
	st := ClassifyWAN(ip, nil)
	r := WANReport{State: st, Source: source, Advice: st.Advice(), Detail: detail}
	if ip != nil {
		r.RouterWAN = ip.String()
	}
	return r
}

// errTestModeRouter is why router queries are skipped in test mode.
var errTestModeRouter = errors.New("netcheck: test mode (IKEMEN_HOST_TEST=1) only asks routers on loopback addresses")

// routerQueryAllowed refuses, in test mode, any portmap options that could reach a real router:
// every gateway, router and the SSDP address must be explicit loopback addresses.
func routerQueryAllowed(o portmap.Options) error {
	if !store.TestMode() {
		return nil
	}
	if o.Gateways == nil || o.Routers == nil || o.SSDPAddr == "" {
		return errTestModeRouter
	}
	for _, a := range append(append([]netip.Addr(nil), o.Gateways...), o.Routers...) {
		if !a.IsLoopback() {
			return errTestModeRouter
		}
	}
	ap, err := netip.ParseAddrPort(o.SSDPAddr)
	if err != nil || !ap.Addr().IsLoopback() {
		return errTestModeRouter
	}
	return nil
}
