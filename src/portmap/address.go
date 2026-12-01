package portmap

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
)

// ExternalAddress asks the routers for their public (WAN) address with
// read-only queries that map nothing: NAT-PMP's external address request to
// each gateway and UPnP's GetExternalIPAddress through each connection
// service that answers the search. It returns the first address given and
// the method that gave it ("natpmp" or "upnp").
//
// Unlike Map it does not judge the address: a router behind another NAT
// reports a private or shared one, which is what a caller classifying the
// connection wants to know. Of opt, only Gateways, Routers, PCPPort,
// SSDPAddr and Logf are used.
func ExternalAddress(ctx context.Context, opt Options) (net.IP, string, error) {
	opt = opt.withDefaults()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	type result struct {
		ip     net.IP
		method string
		err    error
	}
	results := make(chan result, len(opt.Gateways)+1)
	for _, gw := range opt.Gateways {
		go func(gw netip.Addr) {
			ip, err := natpmpAddressOf(ctx, gw, opt)
			results <- result{ip, "natpmp", err}
		}(gw)
	}
	go func() {
		ip, err := upnpAddress(ctx, opt)
		results <- result{ip, "upnp", err}
	}()
	var errs []error
	for range len(opt.Gateways) + 1 {
		r := <-results
		if r.err == nil {
			return r.ip, r.method, nil
		}
		errs = append(errs, r.err)
	}
	return nil, "", fmt.Errorf("%w: %w", ErrNoRouter, errors.Join(errs...))
}

// natpmpAddressOf asks one gateway for its public address with NAT-PMP.
func natpmpAddressOf(ctx context.Context, gw netip.Addr, opt Options) (net.IP, error) {
	server := net.UDPAddrFromAddrPort(netip.AddrPortFrom(gw, uint16(opt.PCPPort)))
	conn, err := net.DialUDP("udp4", nil, server)
	if err != nil {
		return nil, fmt.Errorf("nat-pmp %s: %w", server, err)
	}
	defer conn.Close()
	ip, err := natpmpExternalAddress(ctx, conn)
	if err == nil && (ip == nil || ip.IsUnspecified()) {
		err = errors.New("the router reported no external address")
	}
	if err != nil {
		return nil, fmt.Errorf("nat-pmp %s: %w", server, err)
	}
	opt.Logf("portmap: NAT-PMP: %s reports the public address %s", server, ip)
	return ip, nil
}

// upnpAddress searches for UPnP routers and asks each connection service
// for its public address until one has it.
func upnpAddress(ctx context.Context, opt Options) (net.IP, error) {
	answers := make(chan ssdpAnswer, 16)
	searchCtx, stop := context.WithCancel(ctx)
	defer stop()
	go discoverUPnP(searchCtx, opt, answers)
	seen := map[string]bool{}
	var errs []error
	for answer := range answers {
		if seen[answer.location] {
			continue
		}
		seen[answer.location] = true
		services, err := fetchUPnPServices(ctx, answer)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		for _, svc := range services {
			ip, err := svc.externalIP(ctx)
			if err == nil {
				opt.Logf("portmap: UPnP: %s reports the public address %s", svc.controlURL, ip)
				return ip, nil
			}
			errs = append(errs, err)
		}
	}
	if len(errs) == 0 {
		return nil, errors.New("upnp: no router answered the search")
	}
	return nil, fmt.Errorf("upnp: %w", errors.Join(errs...))
}

// Gateways returns the routers this machine sends its traffic to: the
// default routes' gateways where the system tells them (DefaultGateways), or
// else the first and last address of each local IPv4 network, where home
// routers sit.
func Gateways() []netip.Addr { return gatewayGuesses() }

// DefaultGateways returns the default routes' IPv4 gateways as the system
// tells them, or nil where it does not (iOS, some Android versions).
func DefaultGateways() []netip.Addr { return systemGateways() }
