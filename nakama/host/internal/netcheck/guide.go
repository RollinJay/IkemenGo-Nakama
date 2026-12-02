package netcheck

import (
	"fmt"
	"net/netip"
)

// Forward is one port forward the router needs (spec §5.1).
type Forward struct {
	Protocol     string     `json:"protocol"` // "tcp" or "udp"
	ExternalPort int        `json:"external_port"`
	InternalIP   netip.Addr `json:"internal_ip"`
	InternalPort int        `json:"internal_port"`
	Required     bool       `json:"required"`
	Purpose      string     `json:"purpose"`
}

// Forwards lists the forwards for a server on lanIP: TCP externalPort (443, or the alternate
// port) to Caddy's caddyPort, which is required, and UDP relayPort to the same port when the
// relay is on (relayPort > 0), which is optional. Nothing else is ever forwarded.
func Forwards(lanIP netip.Addr, caddyPort, externalPort, relayPort int) []Forward {
	out := []Forward{{
		Protocol: "tcp", ExternalPort: externalPort, InternalIP: lanIP, InternalPort: caddyPort, Required: true,
		Purpose: "Players, the certificate check and the creator's approval check all use it.",
	}}
	if relayPort > 0 {
		out = append(out, Forward{
			Protocol: "udp", ExternalPort: relayPort, InternalIP: lanIP, InternalPort: relayPort,
			Purpose: "UDP relay for fights that can't connect directly. Optional: without it they use the relay over HTTPS.",
		})
	}
	return out
}

// NeverForward is shown in bold next to the forwards (spec §5.1).
const NeverForward = "Never forward Nakama's own ports (such as 7350 and 7351) or the database port."

// DHCPReservationText explains why and how to reserve the LAN address (spec §5.2). It contains
// the MAC address, so it is shown on this computer only.
func DHCPReservationText(ip netip.Addr, mac string) string {
	who := "this computer"
	if mac != "" {
		who = "this computer (" + mac + ")"
	}
	return fmt.Sprintf("In your router's settings find \"DHCP reservation\", \"Static lease\" or \"Address reservation\" "+
		"and reserve %s for %s. Otherwise the port forward breaks when the computer gets a new address.", ip, who)
}

// BrandHint says where a router brand usually keeps its port forwarding and address
// reservation settings. The menus differ between models and firmware versions.
type BrandHint struct {
	Brand       string `json:"brand"`
	Forwarding  string `json:"forwarding"`
	Reservation string `json:"reservation"`
}

// BrandHints is the short per-brand table of spec §5.2 (text only).
var BrandHints = []BrandHint{
	{"Netgear", "Advanced > Advanced Setup > Port Forwarding / Port Triggering", "Advanced > Setup > LAN Setup > Address Reservation"},
	{"TP-Link", "Advanced > NAT Forwarding > Virtual Servers (or Port Forwarding)", "Advanced > Network > DHCP Server > Address Reservation"},
	{"ASUS", "WAN > Virtual Server / Port Forwarding", "LAN > DHCP Server > Manually Assigned IP"},
	{"Linksys", "Security > Apps and Gaming > Single Port Forwarding", "Connectivity > Local Network > DHCP Reservations"},
	{"Xfinity", "Xfinity app > WiFi > View WiFi equipment > Advanced settings > Port forwarding", "Port forwarding in the app reserves the address for the device"},
	{"AT&T", "Firewall > NAT/Gaming (add a Custom Service for the port)", "Home Network > IP Allocation"},
	{"Fritz!Box", "Internet > Permit Access > Port Sharing", "Home Network > Network > the device > \"Always assign this network device the same IPv4 address\""},
	{"Huawei", "Advanced > NAT > Port Mapping (or Forward Rules > Port Mapping)", "LAN > DHCP Server > Static IP / Address reservation"},
}
