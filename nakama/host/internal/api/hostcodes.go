package api

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/creator"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/inbox"
	"github.com/ikemen-engine/Ikemen-GO/nakama/hostproto"
)

// EventRequests is the server-sent event sent when a host's request arrived through the join
// service (the UI refreshes its requests list and badge).
const EventRequests = "requests"

// HostCodeAnswer is POST /api/hostcodes' answer: the code, its record and the ready-to-paste
// message for the host (which needs no fingerprint).
type HostCodeAnswer struct {
	Code    string                 `json:"code"`
	Record  creator.HostCodeRecord `json:"record"`
	Message string                 `json:"message"`
}

// HostCodeMessage is the message a creator sends with a host code.
func HostCodeMessage(title, code string) string {
	if title == "" {
		title = "the game"
	}
	return "Want to host " + title + " servers? Get IKEMEN Server Host (" + ReleasesURL + "), choose 'Host for a game', pick your " +
		title + " game folder and type the host code " + code
}

// postHostCode is POST /api/hostcodes {server, note, uses, days, regions:[{id,label}]}.
func (s *Server) postHostCode(r *http.Request) (any, error) {
	var in struct {
		Server  string                   `json:"server"`
		Note    string                   `json:"note"`
		Uses    int                      `json:"uses"`
		Days    int                      `json:"days"`
		Regions []hostproto.InviteRegion `json:"regions"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	if in.Days < 0 || time.Duration(in.Days)*24*time.Hour > creator.MaxHostCodeTTL {
		return nil, badRequest("a host code is valid for 1-%d days", int(creator.MaxHostCodeTTL/(24*time.Hour)))
	}
	if in.Uses < 0 || in.Uses > creator.MaxHostCodeUses {
		return nil, badRequest("a host code can be used 1-%d times", creator.MaxHostCodeUses)
	}
	for i := range in.Regions {
		if in.Regions[i].Label == "" {
			in.Regions[i].Label = Regions[in.Regions[i].ID]
		}
	}
	s.opMu.Lock()
	defer s.opMu.Unlock()
	rec, err := creator.NewHostCode(s.st, creator.HostCodeOptions{ServerID: in.Server, Note: in.Note, Regions: in.Regions,
		MaxUses: in.Uses, TTL: time.Duration(in.Days) * 24 * time.Hour})
	if err != nil {
		return nil, err
	}
	title := ""
	if _, gs, err := s.st.Settings(rec.ServerID); err == nil {
		title = gs.Title
	}
	return HostCodeAnswer{Code: rec.Code, Record: rec, Message: HostCodeMessage(title, rec.Code)}, nil
}

// getHostCodes is GET /api/hostcodes: [creator.HostCodeRecord], newest first.
func (s *Server) getHostCodes(r *http.Request) (any, error) {
	l, err := creator.ListHostCodes(s.st)
	if err != nil {
		return nil, err
	}
	if l == nil {
		l = []creator.HostCodeRecord{}
	}
	return l, nil
}

// deleteHostCode is DELETE /api/hostcodes/{id}: cancels the code.
func (s *Server) deleteHostCode(r *http.Request) (any, error) {
	s.opMu.Lock()
	defer s.opMu.Unlock()
	err := creator.CancelHostCode(s.st, r.PathValue("id"))
	if errors.Is(err, creator.ErrNoHostCode) {
		return nil, errf(http.StatusNotFound, "no_host_code", "there is no such host code")
	}
	return nil, err
}

// RequestsAnswer is GET /api/requests' answer.
type RequestsAnswer struct {
	Requests []creator.HostRequest `json:"requests"` // newest first
	Pending  int                   `json:"pending"`  // the badge
	// InboxPort is where the join service listens (127.0.0.1), for the list-only Caddy snippet.
	InboxPort int `json:"inbox_port"`
	// CaddySnippet is the block a list-only creator adds to their own Caddy site.
	CaddySnippet string `json:"caddy_snippet"`
}

// getRequests is GET /api/requests.
func (s *Server) getRequests(r *http.Request) (any, error) {
	l, err := creator.ListRequests(s.st)
	if err != nil {
		return nil, err
	}
	if l == nil {
		l = []creator.HostRequest{}
	}
	out := RequestsAnswer{Requests: l}
	for _, x := range l {
		if x.Status == creator.RequestPending {
			out.Pending++
		}
	}
	if host, err := s.st.LoadHost(); err == nil {
		out.InboxPort = host.InboxPort
		out.CaddySnippet = creator.JoinCaddySnippet(host.InboxPort)
	}
	return out, nil
}

func (s *Server) request(r *http.Request) (creator.HostRequest, error) {
	req, err := creator.GetRequest(s.st, r.PathValue("id"))
	if errors.Is(err, creator.ErrNoRequest) {
		return req, errf(http.StatusNotFound, "no_request", "there is no such request")
	}
	return req, err
}

// requestAction is POST /api/requests/{id}/check|accept|decline.
//
//	check                -> creator.ApprovalReport (the same report as a reply code)
//	accept {allow_names, reply_digest} -> {ok, seq, servers}: adds the host and publishes
//	                     (reply_digest, from check: refused when the request changed since)
//	decline {reason}     -> {ok}: the host sees the reason (at most 200 characters)
func (s *Server) requestAction(r *http.Request) (any, error) {
	var in struct {
		AllowNames bool   `json:"allow_names"`
		Reason     string `json:"reason"`
		// ReplyDigest (accept) is the check's reply_digest: the request must still hold the
		// reply that was checked, not one the host sent meanwhile.
		ReplyDigest string `json:"reply_digest"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	req, err := s.request(r)
	if err != nil {
		return nil, err
	}
	switch r.PathValue("action") {
	case "check":
		ctx, cancel := ctxFor(r, 2*time.Minute)
		defer cancel()
		return creator.CheckReply(ctx, s.st, req.Reply, s.prober())
	case "accept":
		if req.Status != creator.RequestPending {
			return nil, errf(http.StatusConflict, "not_pending", "the request is %s already", req.Status)
		}
		if in.ReplyDigest != "" && in.ReplyDigest != creator.ReplyDigest(req.Reply) {
			return nil, errf(http.StatusConflict, "request_changed", "the host sent a new request since you checked it; check it again")
		}
		ctx, cancel := ctxFor(r, 2*time.Minute)
		defer cancel()
		s.opMu.Lock()
		defer s.opMu.Unlock()
		l, err := creator.AcceptReply(ctx, s.st, req.Reply, s.prober(), in.AllowNames)
		if err != nil {
			return nil, err
		}
		s.events.publish(Event{Type: EventRequests})
		return map[string]any{"ok": true, "seq": l.Seq, "servers": l.Servers}, nil
	case "decline":
		s.opMu.Lock()
		defer s.opMu.Unlock()
		if err := creator.DeclineRequest(s.st, req.RequestID, strings.TrimSpace(in.Reason)); err != nil {
			if errors.Is(err, creator.ErrNoRequest) {
				return nil, errf(http.StatusNotFound, "no_request", "there is no such request")
			}
			return nil, err
		}
		s.events.publish(Event{Type: EventRequests})
		return nil, nil
	}
	return nil, errf(http.StatusNotFound, "no_action", "unknown request action")
}

// inboxJob is the join service the supervisor keeps running once there is a creator server;
// each new request becomes an EventRequests event.
func (s *Server) inboxJob() inbox.Job {
	return inbox.Job{St: s.st, O: inbox.Options{
		Logf:      s.logf,
		OnRequest: func(creator.HostRequest) { s.events.publish(Event{Type: EventRequests}) },
	}}
}
