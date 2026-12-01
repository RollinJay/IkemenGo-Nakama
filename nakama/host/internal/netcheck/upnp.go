package netcheck

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/ikemen-engine/Ikemen-GO/src/portmap"
)

// PortRequest is one automatic forward PortMapper asks the router for.
type PortRequest struct {
	Protocol     string `json:"protocol"` // "tcp" or "udp"
	ExternalPort int    `json:"external_port"`
	InternalPort int    `json:"internal_port"`
}

// MapStatus is the state of one PortRequest.
type MapStatus struct {
	PortRequest
	Mapped     bool   `json:"mapped"`
	Method     string `json:"method,omitempty"` // "pcp", "natpmp" or "upnp"
	ExternalIP string `json:"external_ip,omitempty"`
	// Problem is "" (mapped, or not tried yet), "taken" (the router forwards the port elsewhere),
	// "other_port" (the router offered another external port), "no_router" (nothing mapped
	// it) or "test_mode".
	Problem string `json:"problem,omitempty"`
	// Message is the text the Ports page shows for Problem (spec §5.5).
	Message string    `json:"message,omitempty"`
	Updated time.Time `json:"updated,omitzero"`
}

// PortMapper is the optional UPnP / NAT-PMP / PCP forwarding of spec §5.5, run as a supervisor
// job (Name and Run). Each request must get exactly its external port: a port the router
// forwards to another machine is never replaced, and another external port offered is removed
// at once. Mappings last an hour, portmap renews them while Run runs, and they are removed when
// it returns. Requests that failed are tried again every RetryEvery.
type PortMapper struct {
	Requests []PortRequest
	// Router names the routers to ask; zero: this machine's. Test mode refuses anything but
	// loopback fakes (as QuickWAN does).
	Router portmap.Options
	// RetryEvery is the wait before failed requests are tried again. Default 10 min.
	RetryEvery time.Duration

	mu     sync.Mutex
	status []MapStatus
}

// Name implements the supervisor's Job interface.
func (p *PortMapper) Name() string { return "upnp" }

// Status returns the state of each request, in the order of Requests.
func (p *PortMapper) Status() []MapStatus {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.status == nil {
		out := make([]MapStatus, len(p.Requests))
		for i, r := range p.Requests {
			out[i] = MapStatus{PortRequest: r}
		}
		return out
	}
	return append([]MapStatus(nil), p.status...)
}

func (p *PortMapper) set(i int, s MapStatus) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.status == nil {
		p.status = make([]MapStatus, len(p.Requests))
		for j, r := range p.Requests {
			p.status[j] = MapStatus{PortRequest: r}
		}
	}
	s.Updated = time.Now().UTC()
	p.status[i] = s
}

// Run maps every request, keeps the mappings until ctx ends, then removes them. It returns nil
// when ctx ends; it does not return early for requests the router refused, which stay in Status
// and are tried again.
func (p *PortMapper) Run(ctx context.Context) error {
	if err := routerQueryAllowed(p.Router); err != nil {
		for i, r := range p.Requests {
			p.set(i, MapStatus{PortRequest: r, Problem: "test_mode", Message: err.Error()})
		}
		<-ctx.Done()
		return nil
	}
	retry := p.RetryEvery
	if retry <= 0 {
		retry = 10 * time.Minute
	}
	maps := make([]*portmap.Mapping, len(p.Requests))
	defer func() {
		for _, m := range maps {
			if m != nil {
				_ = m.Close()
			}
		}
	}()
	for {
		pending := false
		for i, r := range p.Requests {
			if maps[i] != nil {
				continue
			}
			m, st := p.mapOne(ctx, r)
			maps[i] = m
			p.set(i, st)
			pending = pending || m == nil
			if ctx.Err() != nil {
				return nil
			}
		}
		if !pending {
			<-ctx.Done()
			return nil
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(retry):
		}
	}
}

func (p *PortMapper) mapOne(ctx context.Context, r PortRequest) (*portmap.Mapping, MapStatus) {
	if r.ExternalPort == 0 {
		// No external port named: the same as inside, and still only that one (portmap's
		// ExternalPort 0 would take any port the router picks, which players can't use).
		r.ExternalPort = r.InternalPort
	}
	opt := p.Router
	opt.Protocol, opt.ExternalPort = r.Protocol, r.ExternalPort
	if opt.Description == "" {
		opt.Description = "IKEMEN Server Host"
	}
	mctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	m, err := portmap.Map(mctx, r.InternalPort, opt)
	if err != nil {
		st := MapStatus{PortRequest: r}
		st.Problem, st.Message = describeMapError(r, err)
		return nil, st
	}
	return m, MapStatus{PortRequest: r, Mapped: true, Method: m.Method, ExternalIP: m.ExternalIP.String()}
}

// describeMapError turns portmap's errors into the Ports page's texts (spec §5.5).
func describeMapError(r PortRequest, err error) (problem, message string) {
	var taken *portmap.PortTakenError
	var other *portmap.PortMismatchError
	switch {
	case errors.As(err, &taken):
		if taken.InternalClient != "" {
			return "taken", fmt.Sprintf("Port %d is already forwarded to %s:%d. The app does not replace another forward; change it on the router by hand.",
				r.ExternalPort, taken.InternalClient, taken.InternalPort)
		}
		return "taken", fmt.Sprintf("Port %d is already forwarded to another device. The app does not replace another forward; change it on the router by hand.", r.ExternalPort)
	case errors.As(err, &other):
		return "other_port", fmt.Sprintf("Your router offered port %d instead of %d, which players can't use; please forward it by hand.", other.Granted, r.ExternalPort)
	}
	msg := "The router did not set up the forward automatically (UPnP, NAT-PMP and PCP); please forward it by hand."
	if r.ExternalPort < 1024 {
		msg += fmt.Sprintf(" Most routers only allow automatic forwards of ports 1024 and up, so %d usually needs a manual forward.", r.ExternalPort)
	}
	return "no_router", msg
}
