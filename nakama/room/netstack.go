package room

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"os"
	"sync"
	"time"

	"github.com/tailscale/wireguard-go/tun"
	"gvisor.dev/gvisor/pkg/buffer"
	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/adapters/gonet"
	"gvisor.dev/gvisor/pkg/tcpip/header"
	"gvisor.dev/gvisor/pkg/tcpip/link/channel"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv4"
	"gvisor.dev/gvisor/pkg/tcpip/stack"
	"gvisor.dev/gvisor/pkg/tcpip/transport/tcp"
	"gvisor.dev/gvisor/pkg/tcpip/transport/udp"
)

// netstack is the program's own TCP/IP (gVisor's), with one IPv4 address,
// whose packets go through WireGuard. wireguard-go has one much like it
// (tun/netstack), whose TCP takes long to recover on a bad connection and
// cannot be told otherwise.
type netstack struct {
	link   *channel.Endpoint
	stack  *stack.Stack
	events chan tun.Event
	ctx    context.Context
	cancel context.CancelFunc
	once   sync.Once
}

func newNetstack(ip netip.Addr) (*netstack, error) {
	s := &netstack{
		link: channel.New(1024, tunnelMTU, ""),
		stack: stack.New(stack.Options{
			NetworkProtocols:   []stack.NetworkProtocolFactory{ipv4.NewProtocol},
			TransportProtocols: []stack.TransportProtocolFactory{tcp.NewProtocol, udp.NewProtocol},
			HandleLocal:        true,
		}),
		events: make(chan tun.Event, 1),
	}
	s.ctx, s.cancel = context.WithCancel(context.Background())
	// RACK, the default way to notice a loss, misses some (Tailscale turns
	// it off as well: google/gvisor#16670), and each next try would come
	// twice as long after the last: players would be gone by then.
	sack, recovery, most := tcpip.TCPSACKEnabled(true), tcpip.TCPRecovery(0), tcpip.TCPMaxRTOOption(2*time.Second)
	for _, o := range []tcpip.SettableTransportProtocolOption{&sack, &recovery, &most} {
		if err := s.stack.SetTransportProtocolOption(tcp.ProtocolNumber, o); err != nil {
			return nil, errors.New(err.String())
		}
	}
	if err := s.stack.CreateNIC(1, s.link); err != nil {
		return nil, errors.New(err.String())
	}
	a := tcpip.ProtocolAddress{Protocol: ipv4.ProtocolNumber, AddressWithPrefix: tcpip.AddrFromSlice(ip.AsSlice()).WithPrefix()}
	if err := s.stack.AddProtocolAddress(1, a, stack.AddressProperties{}); err != nil {
		return nil, errors.New(err.String())
	}
	s.stack.AddRoute(tcpip.Route{Destination: header.IPv4EmptySubnet, NIC: 1})
	s.events <- tun.EventUp
	return s, nil
}

func fullAddress(a netip.AddrPort) tcpip.FullAddress {
	return tcpip.FullAddress{NIC: 1, Addr: tcpip.AddrFromSlice(a.Addr().AsSlice()), Port: a.Port()}
}

func (s *netstack) listenTCP(a netip.AddrPort) (net.Listener, error) {
	return gonet.ListenTCP(s.stack, fullAddress(a), ipv4.ProtocolNumber)
}

func (s *netstack) dialTCP(ctx context.Context, a netip.AddrPort) (net.Conn, error) {
	return gonet.DialContextTCP(ctx, s.stack, fullAddress(a), ipv4.ProtocolNumber)
}

func (s *netstack) listenUDP(a netip.AddrPort) (net.PacketConn, error) {
	l := fullAddress(a)
	return gonet.DialUDP(s.stack, &l, nil, ipv4.ProtocolNumber)
}

func (s *netstack) linkUDP(from, to netip.AddrPort) (net.Conn, error) {
	l, r := fullAddress(from), fullAddress(to)
	return gonet.DialUDP(s.stack, &l, &r, ipv4.ProtocolNumber)
}

func (s *netstack) dialUDP(a netip.AddrPort) (net.Conn, error) {
	r := fullAddress(a)
	return gonet.DialUDP(s.stack, nil, &r, ipv4.ProtocolNumber)
}

// What follows is the network adapter (tun.Device) that WireGuard takes it
// for.

func (s *netstack) Read(slab []byte, packets []tun.ReadPacket) (int, error) {
	p := s.link.ReadContext(s.ctx)
	if p == nil {
		return 0, os.ErrClosed
	}
	defer p.DecRef()
	v := p.ToView()
	defer v.Release()
	packets[0] = tun.ReadPacket{Offset: tun.ReadPacketSpacing, Size: copy(slab[tun.ReadPacketSpacing:len(slab)-tun.ReadPacketSpacing], v.AsSlice())}
	return 1, nil
}

func (s *netstack) Write(packets [][]byte, offset int) (int, error) {
	for _, b := range packets {
		if b = b[offset:]; len(b) == 0 || b[0]>>4 != 4 {
			continue
		}
		p := stack.NewPacketBuffer(stack.PacketBufferOptions{Payload: buffer.MakeWithData(b)})
		s.link.InjectInbound(ipv4.ProtocolNumber, p)
		p.DecRef()
	}
	return len(packets), nil
}

func (s *netstack) Close() error {
	s.once.Do(func() {
		s.cancel()
		s.stack.RemoveNIC(1)
		s.stack.Close()
		s.link.Close()
		close(s.events)
	})
	return nil
}

func (s *netstack) File() *os.File           { return nil }
func (s *netstack) Name() (string, error)    { return "room", nil }
func (s *netstack) MTU() (int, error)        { return tunnelMTU, nil }
func (s *netstack) BatchSize() int           { return 1 }
func (s *netstack) Events() <-chan tun.Event { return s.events }
