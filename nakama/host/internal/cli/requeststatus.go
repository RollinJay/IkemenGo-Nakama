package cli

import (
	"fmt"
	"net/http"
	"net/url"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/regional"
)

// cmdRequestStatus is "request-status <server-id> [--send]": the request a server set up with a
// host code sent to the game's creator (asked again from the creator's site while it is
// pending). --send sends it (again), with your consent to be listed.
func cmdRequestStatus(a *app, args []string) int {
	fs := a.flags("request-status")
	send := fs.Bool("send", false, "send the request (again); this agrees that your server's address is listed for every player")
	pos, err := parse(fs, args)
	if err != nil || len(pos) != 1 {
		return a.usageErr("request-status")
	}
	c, done, err := a.client()
	if err != nil {
		return a.fail(err)
	}
	defer done()
	var rs regional.RequestState
	if *send {
		err = c.Do(a.ctx, http.MethodPost, "/api/join/send", map[string]any{"server": pos[0], "consent": true}, &rs)
	} else {
		err = c.Do(a.ctx, http.MethodGet, "/api/join/request?server="+url.QueryEscape(pos[0])+"&check=1", nil, &rs)
	}
	if err != nil {
		return a.fail(err)
	}
	a.result(rs, func() { fmt.Fprintln(a.out, requestLine(rs)) })
	return 0
}

// requestLine says where a host code request stands, in plain words.
func requestLine(rs regional.RequestState) string {
	line := ""
	switch {
	case !rs.Sent:
		line = "Not sent yet. Send it with: ikemen-host request-status <server-id> --send"
	case rs.Status == regional.RequestApproved:
		line = "Approved: the creator added your server to the game's list."
	case rs.Status == regional.RequestDeclined:
		line = "Declined by the creator"
		if rs.Reason != "" {
			line += ": " + rs.Reason
		} else {
			line += "."
		}
	case rs.Status == regional.RequestExpired:
		line = "Your request expired before the creator looked at it. Send it again with --send."
	default:
		line = "Waiting for approval (sent " + rs.SentAt.Local().Format("2006-01-02 15:04") + ")."
	}
	if rs.LastError != "" {
		line += "\nLast check: " + rs.LastError
	}
	return line
}
