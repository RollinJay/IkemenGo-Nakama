package cli

import (
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/api"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/creator"
	"github.com/ikemen-engine/Ikemen-GO/nakama/hostproto"
)

var hostCodeHelp = `Host codes let other people ask to host servers for your game. They need only your game's
folder (or its data/online/servers.json) and the code; you still check and approve each one.

  ikemen-host hostcode new [--note n] [--uses 10] [--days 30] [--region id[:label]]... [--server id]
      Make a host code (HOST-XXXX-XXXX-XXXX) and print it with a message to send.
      --note    a private note only you see (such as who it is for)
      --uses    how many hosts can be approved with it (1 to 100, default 10)
      --days    how long it works (1 to 60 days, default 30; never past your publishing
                key's permission)
      --region  only hosts in this region may use it; repeat for more regions (default: any).
                A label is optional for the usual regions: ` + regionIDList() + `
      --server  your server whose settings hosts get (default: your list's main server)
  ikemen-host hostcode list
      Show your host codes: code, note, uses, expiry and status.
  ikemen-host hostcode cancel <id>
      Stop a host code from working (its id is hc_..., shown by list).

Requests from hosts arrive while ikemen-host runs; see them with: ikemen-host requests list`

const requestsHelp = `Requests are what hosts send with a host code. Nothing is listed until you accept it.

  ikemen-host requests list
      Show the requests: who, which server, region, address, which code, when, status.
  ikemen-host requests check <request-id>
      Run the same checks as for a reply code (their server is tested from here).
  ikemen-host requests accept <request-id> [--allow-name]
      Check again and add the host to your list (this publishes the list).
      --allow-name  allow a reserved word or your own name in their names
  ikemen-host requests decline <request-id> [--reason "a short reason"]
      Say no; the host sees the reason (at most 200 characters).`

// regionIDList lists the shared region table's ids ("us-west, us-east, ...").
func regionIDList() string {
	return strings.Join(hostproto.RegionIDs(), ", ")
}

// wantsHelp tells whether args ask for help (help, -h, --help).
func wantsHelp(args []string) bool {
	return slices.ContainsFunc(args, func(s string) bool { return s == "help" || s == "-h" || s == "--help" || s == "-help" })
}

// regionList is the repeatable --region id[:label] flag.
type regionList []hostproto.InviteRegion

func (l *regionList) String() string {
	var ids []string
	for _, r := range *l {
		ids = append(ids, r.ID)
	}
	return strings.Join(ids, ",")
}

func (l *regionList) Set(v string) error {
	id, label, _ := strings.Cut(v, ":")
	id, label = strings.TrimSpace(id), strings.TrimSpace(label)
	if label == "" {
		label = api.Regions[id]
	}
	if !hostproto.ValidRegionID(id) {
		return fmt.Errorf("region %q: use a region id of lowercase letters, digits and dashes (such as sa or us-east)", id)
	}
	if label == "" {
		return fmt.Errorf("region %q: add its name, such as --region %s:\"My Region\"", id, id)
	}
	*l = append(*l, hostproto.InviteRegion{ID: id, Label: label})
	return nil
}

func cmdHostCode(a *app, args []string) int {
	if wantsHelp(args) {
		fmt.Fprintln(a.out, hostCodeHelp)
		return 0
	}
	fs := a.flags("hostcode")
	server := fs.String("server", "", "your server whose settings hosts get")
	note := fs.String("note", "", "a private note only you see")
	uses := fs.Int("uses", creator.DefaultHostCodeUses, "how many hosts can be approved with it (1-100)")
	days := fs.Int("days", int(creator.DefaultHostCodeTTL.Hours()/24), "how many days it works (1-60)")
	var regions regionList
	fs.Var(&regions, "region", "only this region (id or id:label); repeat for more")
	pos, err := parse(fs, args)
	if err != nil || len(pos) == 0 {
		return a.usageErr("hostcode")
	}
	switch pos[0] {
	case "new":
		if len(pos) != 1 {
			return a.usageErr("hostcode")
		}
		if regions == nil {
			regions = regionList{}
		}
		body := map[string]any{"server": *server, "note": *note, "uses": *uses, "days": *days, "regions": []hostproto.InviteRegion(regions)}
		var res api.HostCodeAnswer
		if err := a.call(http.MethodPost, "/api/hostcodes", body, &res); err != nil {
			return a.fail(err)
		}
		a.result(res, func() {
			fmt.Fprintln(a.out, res.Code)
			fmt.Fprintf(a.errw, "\nHost code %s: %d uses, works until %s.\n", res.Record.ID, res.Record.MaxUses,
				res.Record.ExpiresAt.Local().Format("2006-01-02 15:04"))
			fmt.Fprintln(a.errw, "A message to send with it:\n\n"+res.Message)
			fmt.Fprintln(a.errw, "\nRequests from hosts arrive while ikemen-host runs: ikemen-host requests list")
		})
	case "list":
		var l []creator.HostCodeRecord
		if err := a.call(http.MethodGet, "/api/hostcodes", nil, &l); err != nil {
			return a.fail(err)
		}
		a.result(l, func() {
			if len(l) == 0 {
				fmt.Fprintln(a.errw, "No host codes yet. Make one with: ikemen-host hostcode new")
			}
			for _, r := range l {
				where := "any region"
				if len(r.Regions) > 0 {
					var ids []string
					for _, x := range r.Regions {
						ids = append(ids, x.ID)
					}
					where = strings.Join(ids, ",")
				}
				fmt.Fprintf(a.out, "%s  %s  %-9s %d of %d used  until %s  %s  %s\n", r.ID, r.Code, r.Status, len(r.UsedBy), r.MaxUses,
					r.ExpiresAt.Local().Format("2006-01-02"), where, r.Note)
			}
		})
	case "cancel":
		if len(pos) != 2 {
			return a.usageErr("hostcode")
		}
		if err := a.call(http.MethodDelete, "/api/hostcodes/"+url.PathEscape(pos[1]), nil, nil); err != nil {
			return a.fail(err)
		}
		fmt.Fprintln(a.out, "Cancelled: the host code no longer works.")
	default:
		return a.usageErr("hostcode")
	}
	return 0
}

func cmdRequests(a *app, args []string) int {
	if wantsHelp(args) {
		fmt.Fprintln(a.out, requestsHelp)
		return 0
	}
	fs := a.flags("requests")
	allowName := fs.Bool("allow-name", false, "allow a reserved word or your name in the host's names")
	reason := fs.String("reason", "", "a short reason the host sees (at most 200 characters)")
	pos, err := parse(fs, args)
	if err != nil || len(pos) == 0 {
		return a.usageErr("requests")
	}
	one := func() (string, bool) {
		if len(pos) != 2 {
			return "", false
		}
		return "/api/requests/" + url.PathEscape(pos[1]) + "/" + pos[0], true
	}
	switch pos[0] {
	case "list":
		if len(pos) != 1 {
			return a.usageErr("requests")
		}
		var res api.RequestsAnswer
		if err := a.call(http.MethodGet, "/api/requests", nil, &res); err != nil {
			return a.fail(err)
		}
		a.result(res, func() {
			if len(res.Requests) == 0 {
				fmt.Fprintln(a.errw, "No requests yet.")
			}
			for _, r := range res.Requests {
				line := fmt.Sprintf("%s  %-8s %s  %s (%s) at %s:%d, region %s, from %s, code %s", r.RequestID, r.Status,
					r.ReceivedAt.Local().Format("2006-01-02 15:04"), r.ServerID, r.ServerName, r.Host, r.Port, r.Region, r.Operator, r.CodeID)
				if r.Reason != "" {
					line += "  (" + r.Reason + ")"
				}
				fmt.Fprintln(a.out, line)
			}
			if res.Pending > 0 {
				fmt.Fprintf(a.errw, "%d waiting for you: ikemen-host requests check <id>, then accept or decline.\n", res.Pending)
			}
		})
	case "check":
		path, ok := one()
		if !ok {
			return a.usageErr("requests")
		}
		var rep creator.ApprovalReport
		if err := a.call(http.MethodPost, path, nil, &rep); err != nil {
			return a.fail(err)
		}
		a.result(rep, func() {
			printReport(a.out, rep)
			switch {
			case rep.OK:
				fmt.Fprintln(a.out, "Every check passed: ikemen-host requests accept "+pos[1])
			case rep.NameOnly:
				fmt.Fprintln(a.out, "Only a name needs your OK: ikemen-host requests accept "+pos[1]+" --allow-name")
			}
		})
		if !rep.OK && !rep.NameOnly {
			return 1
		}
	case "accept":
		path, ok := one()
		if !ok {
			return a.usageErr("requests")
		}
		var res map[string]any
		if err := a.call(http.MethodPost, path, map[string]any{"allow_names": *allowName}, &res); err != nil {
			return a.fail(err)
		}
		a.result(res, func() { fmt.Fprintf(a.out, "Added; published list seq %v.\n", res["seq"]) })
	case "decline":
		path, ok := one()
		if !ok {
			return a.usageErr("requests")
		}
		if err := a.call(http.MethodPost, path, map[string]any{"reason": *reason}, nil); err != nil {
			return a.fail(err)
		}
		fmt.Fprintln(a.out, "Declined. The host sees it the next time their app asks.")
	default:
		return a.usageErr("requests")
	}
	return 0
}
