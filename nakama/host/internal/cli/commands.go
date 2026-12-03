package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	iofs "io/fs"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	ikemenmodules "github.com/ikemen-engine/Ikemen-GO/nakama/modules"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/api"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/creator"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/publicinfo"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/regional"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/store"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/supervisor"
)

// ---- status, start/stop/restart, logs, backup ----

func cmdStatus(a *app, args []string) int {
	if pos, err := parse(a.flags("status"), args); err != nil || len(pos) > 0 {
		return a.usageErr("status")
	}
	var st api.State
	if err := a.call(http.MethodGet, "/api/state", nil, &st); err != nil {
		return a.fail(err)
	}
	a.result(st, func() {
		run := "not running (start it with: ikemen-host run)"
		if st.Running {
			run = "running"
		}
		fmt.Fprintf(a.out, "ikemen-host %s, data folder %s\nSupervisor: %s\n", st.Version, st.DataDir, run)
		if len(st.Servers) == 0 {
			fmt.Fprintln(a.out, "No servers yet: ikemen-host setup creator | setup creator-external | setup join <code>")
		}
		for _, v := range st.Servers {
			c := v.Config
			fmt.Fprintf(a.out, "\n%s (%s, %s) %s\n", c.ID, c.Role, c.RegionLabel, publicLink(c.PublicHost, c.PublicPort))
			if v.Status != nil {
				var parts []string
				for _, comp := range []supervisor.Component{supervisor.Postgres, supervisor.Nakama, supervisor.Caddy, supervisor.Relay} {
					if s, ok := v.Status.Components[comp]; ok {
						parts = append(parts, string(comp)+" "+string(s))
					}
				}
				fmt.Fprintf(a.out, "  %s\n", strings.Join(parts, ", "))
				if v.Status.LastError != "" {
					fmt.Fprintf(a.out, "  last error: %s\n", v.Status.LastError)
				}
				if !v.Status.CertExpiry.IsZero() {
					fmt.Fprintf(a.out, "  certificate until %s\n", v.Status.CertExpiry.Format("2006-01-02"))
				}
			} else if !c.Enabled {
				fmt.Fprintln(a.out, "  stopped")
			}
			if v.Mirror != nil {
				switch {
				case v.Mirror.Listed:
					fmt.Fprintf(a.out, "  Listed since %s\n", v.Mirror.ListedSince.Format("2006-01-02"))
				case v.Mirror.Paused:
					fmt.Fprintln(a.out, "  Paused by the creator")
				case v.Request != nil && v.Request.Status == "declined":
					reason := v.Request.Reason
					if reason == "" {
						reason = "no reason given"
					}
					fmt.Fprintf(a.out, "  Declined by the creator: %s\n", reason)
				case v.Request != nil && v.Request.Status == "expired":
					fmt.Fprintln(a.out, "  Your request expired; send it again with: ikemen-host request-status "+c.ID+" --send")
				default:
					fmt.Fprintln(a.out, "  Waiting for approval")
				}
			}
			if v.Pending {
				fmt.Fprintf(a.out, "  An update from the creator needs your OK: ikemen-host apply-pending %s --review\n", c.ID)
			}
		}
		if cv := st.Creator; cv != nil {
			fmt.Fprintf(a.out, "\nCreator fingerprint: %s\n", cv.Fingerprint)
			if d := cv.Delegation; d != nil {
				state := "valid"
				if d.Expired {
					state = "EXPIRED: renew it with ikemen-host key delegate"
				} else if d.RenewSoon {
					state = "renew soon: ikemen-host key delegate"
				}
				fmt.Fprintf(a.out, "Publishing key valid until %s (%s)\n", d.ExpiresAt.Format("2006-01-02"), state)
			}
			fmt.Fprintf(a.out, "Signed list: seq %d, %d regional host(s)\n", cv.List.Seq, cv.List.Hosts)
			if cv.List.LastError != "" {
				fmt.Fprintf(a.out, "Last publish error: %s\n", cv.List.LastError)
			}
		}
		if st.Awake.Held {
			fmt.Fprintln(a.out, "\nThis computer is kept awake while the servers run (closing a laptop lid or choosing Sleep still stops them).")
		} else if st.Awake.Error != "" {
			fmt.Fprintln(a.out, "\nCannot keep this computer awake: "+st.Awake.Error)
		}
	})
	return 0
}

func publicLink(host string, port int) string {
	if host == "" {
		return ""
	}
	if port == 0 || port == 443 {
		return "https://" + host
	}
	return "https://" + host + ":" + strconv.Itoa(port)
}

// serverIDs is the named server, or every server for "all" or nothing.
func (a *app) serverIDs(c *api.Client, arg string) ([]string, error) {
	if arg != "" && arg != "all" {
		return []string{arg}, nil
	}
	var st api.State
	if err := c.Do(a.ctx, http.MethodGet, "/api/state", nil, &st); err != nil {
		return nil, err
	}
	var ids []string
	for _, v := range st.Servers {
		if v.Config.Role != "creator-external" {
			ids = append(ids, v.Config.ID)
		}
	}
	return ids, nil
}

func cmdServers(action string) func(a *app, args []string) int {
	return func(a *app, args []string) int {
		pos, err := parse(a.flags(action), args)
		if err != nil || len(pos) > 1 {
			return a.usageErr(action)
		}
		c, done, err := a.client()
		if err != nil {
			return a.fail(err)
		}
		defer done()
		arg := ""
		if len(pos) == 1 {
			arg = pos[0]
		}
		ids, err := a.serverIDs(c, arg)
		if err != nil {
			return a.fail(err)
		}
		code := 0
		out := map[string]any{}
		for _, id := range ids {
			var res map[string]any
			if err := c.Do(a.ctx, http.MethodPost, "/api/servers/"+url.PathEscape(id)+"/"+action, nil, &res); err != nil {
				code = a.fail(fmt.Errorf("%s: %w", id, err))
				continue
			}
			out[id] = res
			if !a.json {
				msg := action + ": done"
				if n, _ := res["note"].(string); n != "" {
					msg = action + ": " + n
				}
				fmt.Fprintf(a.out, "%s %s\n", id, msg)
			}
		}
		if a.json {
			a.printJSON(out)
		}
		return code
	}
}

func cmdLogs(a *app, args []string) int {
	fs := a.flags("logs")
	n := fs.Int("n", 200, "lines")
	follow := fs.Bool("f", false, "keep printing new lines")
	pos, err := parse(fs, args)
	if err != nil || len(pos) != 2 {
		return a.usageErr("logs")
	}
	id, comp := pos[0], pos[1]
	c, done, err := a.client()
	if err != nil {
		return a.fail(err)
	}
	defer done()
	var res struct {
		Lines []string `json:"lines"`
	}
	q := url.Values{"component": {comp}, "n": {strconv.Itoa(*n)}}
	if err := c.Do(a.ctx, http.MethodGet, "/api/servers/"+url.PathEscape(id)+"/logs?"+q.Encode(), nil, &res); err != nil {
		return a.fail(err)
	}
	for _, l := range res.Lines {
		fmt.Fprintln(a.out, l)
	}
	if !*follow {
		return 0
	}
	if !c.Remote() {
		return a.fail(errors.New("-f needs a running supervisor (ikemen-host run)"))
	}
	machine := comp == "caddy" || comp == "relay" || comp == "ddns" || comp == "supervisor" || comp == api.HostLogComponent
	err = c.Events(a.ctx, func(ev api.Event) bool {
		if ev.Type == supervisor.EventLog && string(ev.Component) == comp && (machine || ev.Server == id) {
			fmt.Fprintln(a.out, ev.Line)
		}
		return true
	})
	if err != nil {
		return a.fail(err)
	}
	return 0
}

func cmdBackup(a *app, args []string) int {
	pos, err := parse(a.flags("backup"), args)
	if err != nil || len(pos) != 1 {
		return a.usageErr("backup")
	}
	var res map[string]any
	if err := a.call(http.MethodPost, "/api/servers/"+url.PathEscape(pos[0])+"/backup", nil, &res); err != nil {
		return a.fail(err)
	}
	a.result(res, func() { fmt.Fprintf(a.out, "Backup written to %v\n", res["path"]) })
	return 0
}

// ---- programs ----

func cmdPrograms(a *app, args []string) int {
	fs := a.flags("programs")
	version := fs.String("version", "", "install: this version instead of the manifest's default")
	pos, err := parse(fs, args)
	if err != nil || len(pos) == 0 {
		return a.usageErr("programs")
	}
	switch pos[0] {
	case "list":
		var rows []api.ProgramView
		if err := a.call(http.MethodGet, "/api/programs", nil, &rows); err != nil {
			return a.fail(err)
		}
		a.result(rows, func() {
			for _, r := range rows {
				inst := "not installed"
				if r.Installed.Path != "" {
					inst = r.Installed.Version + " (" + r.Installed.Source + ", " + r.Installed.Path + ")"
				}
				fmt.Fprintf(a.out, "%-10s %s; manifest %s, %s license", r.Program, inst, r.Default, r.License)
				if r.Update {
					fmt.Fprint(a.out, "; update available")
				}
				fmt.Fprintln(a.out)
			}
		})
	case "install":
		prog := "all"
		if len(pos) > 1 {
			prog = pos[1]
		}
		var res map[string]any
		if err := a.call(http.MethodPost, "/api/programs/install", map[string]string{"program": prog, "version": *version}, &res); err != nil {
			return a.fail(err)
		}
		a.result(res, func() { fmt.Fprintln(a.out, "Installed (sha256 checked).") })
	case "use":
		if len(pos) != 3 {
			return a.usageErr("programs")
		}
		p, err := filepath.Abs(pos[2])
		if err != nil {
			return a.fail(err)
		}
		var res map[string]any
		if err := a.call(http.MethodPost, "/api/programs/use", map[string]string{"program": pos[1], "path": p}, &res); err != nil {
			return a.fail(err)
		}
		a.result(res, func() {
			fmt.Fprintf(a.out, "Using %s (%v)\n", p, res["version"])
			if w, _ := res["warning"].(string); w != "" {
				fmt.Fprintln(a.out, "Note: "+w)
			}
		})
	default:
		return a.usageErr("programs")
	}
	return 0
}

// ---- ranking ----

func readJSONFile(path string) (json.RawMessage, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if !json.Valid(b) {
		return nil, fmt.Errorf("%s is not valid JSON", path)
	}
	return b, nil
}

func cmdRanking(a *app, args []string) int {
	fs := a.flags("ranking")
	server := fs.String("server", "", "the server whose modules check it")
	rankingFile := fs.String("ranking", "", "set: the ranking (IKEMEN_RANKING) JSON file")
	rulesFile := fs.String("rules", "", "the ranked rules (IKEMEN_RANKED_RULES) JSON file")
	noPublish := fs.Bool("no-publish", false, "set: do not publish a new list")
	pos, err := parse(fs, args)
	if err != nil || len(pos) == 0 {
		return a.usageErr("ranking")
	}
	switch pos[0] {
	case "describe":
		var raw json.RawMessage
		if err := a.call(http.MethodGet, "/api/ranking/describe?server="+url.QueryEscape(*server), nil, &raw); err != nil {
			return a.fail(err)
		}
		var buf bytes.Buffer
		json.Indent(&buf, raw, "", "  ")
		buf.WriteByte('\n')
		a.out.Write(buf.Bytes())
	case "check":
		if len(pos) != 2 {
			return a.usageErr("ranking")
		}
		body, err := rankingFiles(pos[1], *rulesFile)
		if err != nil {
			return a.fail(err)
		}
		body["server"] = *server
		var res struct {
			OK       bool     `json:"ok"`
			Problems []string `json:"problems"`
			Lines    []string `json:"lines"`
		}
		if err := a.call(http.MethodPost, "/api/ranking/check", body, &res); err != nil {
			return a.fail(err)
		}
		a.result(res, func() {
			for _, l := range res.Lines {
				fmt.Fprintln(a.out, l)
			}
			for _, p := range res.Problems {
				fmt.Fprintln(a.out, "problem: "+p)
			}
		})
		if !res.OK {
			return 1
		}
	case "set":
		if len(pos) != 2 || *rankingFile == "" {
			return a.usageErr("ranking")
		}
		body, err := rankingFiles(*rankingFile, *rulesFile)
		if err != nil {
			return a.fail(err)
		}
		body["server"], body["publish"] = pos[1], !*noPublish
		var res map[string]any
		if err := a.call(http.MethodPost, "/api/ranking/save", body, &res); err != nil {
			return a.fail(err)
		}
		a.result(res, func() {
			if ch, _ := res["changed"].(bool); !ch {
				fmt.Fprintln(a.out, "Nothing changed.")
				return
			}
			fmt.Fprintln(a.out, "Saved.")
			if seq, ok := res["seq"]; ok {
				fmt.Fprintf(a.out, "Published list seq %v: regional hosts follow.\n", seq)
			}
			if e, _ := res["publish_error"].(string); e != "" {
				fmt.Fprintln(a.out, "Publishing failed: "+e)
			}
			if r, _ := res["restarted"].(bool); r {
				fmt.Fprintln(a.out, "Nakama restarted with the new settings.")
			}
		})
	default:
		return a.usageErr("ranking")
	}
	return 0
}

// rankingFiles reads a ranking file (the IKEMEN_RANKING object, or an object with ranking,
// ranked_rules and ranked_env) and an optional rules file.
func rankingFiles(rankingPath, rulesPath string) (map[string]any, error) {
	raw, err := readJSONFile(rankingPath)
	if err != nil {
		return nil, err
	}
	body := map[string]any{}
	var wrap map[string]json.RawMessage
	if json.Unmarshal(raw, &wrap) == nil && wrap["ranking"] != nil {
		body["ranking"] = wrap["ranking"]
		if wrap["ranked_rules"] != nil {
			body["ranked_rules"] = wrap["ranked_rules"]
		}
		if wrap["ranked_env"] != nil {
			body["ranked_env"] = wrap["ranked_env"]
		}
	} else {
		body["ranking"] = raw
	}
	if rulesPath != "" {
		rules, err := readJSONFile(rulesPath)
		if err != nil {
			return nil, err
		}
		body["ranked_rules"] = rules
	}
	return body, nil
}

func cmdRankedReset(a *app, args []string) int {
	fs := a.flags("ranked-reset")
	game := fs.String("game", "", "the game id whose ranked data is deleted")
	confirm := fs.String("confirm", "", `"RESET <game>"`)
	pos, err := parse(fs, args)
	if err != nil || len(pos) != 1 || *game == "" {
		return a.usageErr("ranked-reset")
	}
	if *confirm == "" {
		if a.env.StdinTTY == nil || !a.env.StdinTTY() {
			return a.usageErr("ranked-reset")
		}
		fmt.Fprintf(a.errw, "This deletes every rating, ranked result and claim of %s on %s. It cannot be undone.\n", *game, pos[0])
		if *confirm, err = a.ask("Type RESET "+*game+" to confirm", ""); err != nil {
			return a.fail(err)
		}
	}
	if err := a.call(http.MethodPost, "/api/ranked-reset", map[string]string{"server": pos[0], "game": *game, "confirm": *confirm}, nil); err != nil {
		return a.fail(err)
	}
	fmt.Fprintln(a.out, "Ranked data deleted; the server is running again.")
	return 0
}

// ---- ports, autostart ----

func cmdPorts(a *app, args []string) int {
	fs := a.flags("ports")
	server := fs.String("server", "", "the server to check")
	upnp := fs.String("upnp", "", "on or off: automatic forwarding through the router (UPnP/NAT-PMP)")
	check := fs.Bool("check", false, "check the running server's reachability")
	pos, err := parse(fs, args)
	if err != nil || len(pos) > 0 {
		return a.usageErr("ports")
	}
	c, done, err := a.client()
	if err != nil {
		return a.fail(err)
	}
	defer done()
	if *upnp != "" {
		if *upnp != "on" && *upnp != "off" {
			return a.usageErr("ports")
		}
		if err := c.Do(a.ctx, http.MethodPost, "/api/ports/upnp", map[string]bool{"enable": *upnp == "on"}, nil); err != nil {
			return a.fail(err)
		}
		if *upnp == "on" {
			fmt.Fprintln(a.errw, "UPnP is on. Most routers refuse to open port 443 automatically; you will probably need the manual steps.")
		}
	}
	id := *server
	if id == "" && *check {
		ids, err := a.serverIDs(c, "")
		if err != nil {
			return a.fail(err)
		}
		if len(ids) > 0 {
			id = ids[0]
		}
	}
	q := url.Values{"server": {id}}
	if *check {
		q.Set("check", "1")
	}
	var res api.StepResult
	if err := c.Do(a.ctx, http.MethodGet, "/api/ports?"+q.Encode(), nil, &res); err != nil {
		return a.fail(err)
	}
	a.result(res, func() {
		var d struct {
			Forwards []struct {
				Protocol     string `json:"protocol"`
				ExternalPort int    `json:"external_port"`
				InternalIP   string `json:"internal_ip"`
				InternalPort int    `json:"internal_port"`
				Required     bool   `json:"required"`
				Purpose      string `json:"purpose"`
			} `json:"forwards"`
			NeverForward string `json:"never_forward"`
			Gateway      *struct {
				AdminURL string `json:"admin_url"`
			} `json:"gateway"`
			DHCP     string `json:"dhcp_reservation"`
			Firewall *struct {
				Commands []string `json:"commands"`
			} `json:"firewall"`
		}
		remarshal(res.Data, &d)
		fmt.Fprintln(a.out, "Forward these on your router:")
		for _, f := range d.Forwards {
			need := "optional"
			if f.Required {
				need = "required"
			}
			fmt.Fprintf(a.out, "  %s %d -> %s:%d (%s; %s)\n", strings.ToUpper(f.Protocol), f.ExternalPort, f.InternalIP, f.InternalPort, need, f.Purpose)
		}
		fmt.Fprintln(a.out, d.NeverForward)
		if d.Gateway != nil {
			fmt.Fprintln(a.out, "Router settings: "+d.Gateway.AdminURL)
		}
		if d.DHCP != "" {
			fmt.Fprintln(a.out, d.DHCP)
		}
		a.printStep("checks", res)
		if d.Firewall != nil && len(d.Firewall.Commands) > 0 {
			fmt.Fprintln(a.out, "Firewall commands to run yourself (as administrator):")
			for _, cmd := range d.Firewall.Commands {
				fmt.Fprintln(a.out, "  "+cmd)
			}
		}
	})
	return 0
}

func cmdAutostart(a *app, args []string) int {
	pos, err := parse(a.flags("autostart"), args)
	if err != nil || len(pos) != 1 {
		return a.usageErr("autostart")
	}
	switch pos[0] {
	case "status":
		var st api.State
		if err := a.call(http.MethodGet, "/api/state", nil, &st); err != nil {
			return a.fail(err)
		}
		a.result(st.Auto, func() {
			if st.Auto.On {
				fmt.Fprintln(a.out, "on ("+st.Auto.Mechanism+")")
			} else {
				fmt.Fprintln(a.out, "off")
			}
		})
	case "on", "off":
		var res api.StepResult
		if err := a.call(http.MethodPost, "/api/autostart", map[string]bool{"enable": pos[0] == "on"}, &res); err != nil {
			return a.fail(err)
		}
		a.result(res, func() { a.printStep("autostart", res) })
		if !res.OK {
			return 1
		}
	default:
		return a.usageErr("autostart")
	}
	return 0
}

// ---- creator: invites, approval, hosts, publishing ----

func cmdInvite(a *app, args []string) int {
	fs := a.flags("invite")
	server := fs.String("server", "", "the creator's server whose settings the invite carries")
	region := fs.String("region", "", "the suggested region id (e.g. sa)")
	label := fs.String("label", "", "the region's name (e.g. South America)")
	note := fs.String("note", "", "a private note only you see")
	days := fs.Int("days", 14, "validity in days (at most 60)")
	unlocked := fs.Bool("unlocked", false, "let the host choose another region id")
	out := fs.String("out", "", "also save the code to this .ikinvite file")
	pos, err := parse(fs, args)
	if err != nil || len(pos) == 0 {
		return a.usageErr("invite")
	}
	switch pos[0] {
	case "create":
		if *region == "" {
			return a.usageErr("invite")
		}
		lock := !*unlocked
		body := map[string]any{"server": *server, "region": *region, "label": *label, "lock_region": lock, "note": *note, "days": *days}
		var res api.InviteAnswer
		if err := a.call(http.MethodPost, "/api/invites", body, &res); err != nil {
			return a.fail(err)
		}
		if *out != "" {
			if err := writeNewFile(*out, []byte(res.Code+"\n")); err != nil {
				return a.fail(err)
			}
		}
		a.result(res, func() {
			fmt.Fprintln(a.out, res.Code)
			fmt.Fprintln(a.errw, "\n"+res.Message)
			fmt.Fprintf(a.errw, "\nTell them your fingerprint ANOTHER way (voice, a different app): %s\nTheir app asks them to type its first 12 characters.\n", res.Fingerprint)
		})
	case "list":
		var l []creator.InviteRecord
		if err := a.call(http.MethodGet, "/api/invites", nil, &l); err != nil {
			return a.fail(err)
		}
		a.result(l, func() {
			for _, r := range l {
				fmt.Fprintf(a.out, "%s  %-8s %s (%s)  until %s  %s %s\n", r.InviteID, r.Status, r.Region.ID, r.Region.Label,
					r.ExpiresAt.Format("2006-01-02"), r.Note, r.UsedBy)
			}
		})
	case "revoke":
		if len(pos) != 2 {
			return a.usageErr("invite")
		}
		if err := a.call(http.MethodDelete, "/api/invites/"+url.PathEscape(pos[1]), nil, nil); err != nil {
			return a.fail(err)
		}
		fmt.Fprintln(a.out, "Revoked: a reply to it is refused.")
	default:
		return a.usageErr("invite")
	}
	return 0
}

func cmdApprove(a *app, args []string) int {
	fs := a.flags("approve")
	yes := fs.Bool("yes", false, "add the host without asking")
	allowName := fs.Bool("allow-name", false, "allow a reserved word or your name in the host's names")
	pos, err := parse(fs, args)
	if err != nil || len(pos) != 1 {
		return a.usageErr("approve")
	}
	code, err := readCode(pos[0])
	if err != nil {
		return a.fail(err)
	}
	c, done, err := a.client()
	if err != nil {
		return a.fail(err)
	}
	defer done()
	var rep creator.ApprovalReport
	if err := c.Do(a.ctx, http.MethodPost, "/api/approve/check", map[string]string{"code": code}, &rep); err != nil {
		return a.fail(err)
	}
	if !a.json || !*yes {
		printReport(a.errw, rep)
	}
	addable := rep.OK || (rep.NameOnly && *allowName)
	if !addable {
		if a.json {
			a.printJSON(rep)
		}
		return a.fail(errors.New("the host cannot be added (see the failed checks)"))
	}
	if !*yes {
		if a.env.StdinTTY == nil || !a.env.StdinTTY() {
			return a.fail(errors.New("no terminal to ask; add --yes to add the host"))
		}
		ok, err := a.askYes("Add this host to the signed list", false)
		if err != nil {
			return a.fail(err)
		}
		if !ok {
			fmt.Fprintln(a.errw, "Not added.")
			return 1
		}
	}
	var res map[string]any
	if err := c.Do(a.ctx, http.MethodPost, "/api/approve/accept", map[string]any{"code": code, "allow_names": *allowName}, &res); err != nil {
		return a.fail(err)
	}
	a.result(res, func() { fmt.Fprintf(a.out, "Added; published list seq %v.\n", res["seq"]) })
	return 0
}

func printReport(w io.Writer, rep creator.ApprovalReport) {
	if r := rep.Reply; r != nil {
		fmt.Fprintf(w, "Host %s (%s) at %s:%d, region %s (%s), operator %s\n", r.Server.ID, r.Server.Name, r.Server.Host, r.Server.Port,
			r.Server.Region, r.Server.RegionLabel, r.Operator)
	}
	if inv := rep.Invite; inv != nil && inv.Note != "" {
		fmt.Fprintf(w, "Your note on the invite: %s\n", inv.Note)
	}
	if hc := rep.HostCode; hc != nil && hc.Note != "" {
		fmt.Fprintf(w, "Your note on the host code: %s\n", hc.Note)
	}
	for _, l := range rep.Lines {
		mark := "ok  "
		switch l.State {
		case creator.CheckWarn:
			mark = "warn"
		case creator.CheckFail:
			mark = "FAIL"
		}
		line := "  [" + mark + "] " + l.Label
		if l.Detail != "" {
			line += ": " + l.Detail
		}
		fmt.Fprintln(w, line)
	}
	if rep.Info != nil {
		fmt.Fprintln(w, "(Values from info.json are reported by the host itself.)")
	}
	if rep.RTT > 0 {
		fmt.Fprintf(w, "Round trip: %s\n", rep.RTT.Round(time.Millisecond))
	}
}

func cmdHosts(a *app, args []string) int {
	pos, err := parse(a.flags("hosts"), args)
	if err != nil || len(pos) == 0 {
		return a.usageErr("hosts")
	}
	switch pos[0] {
	case "list":
		var l []creator.HostStatus
		if err := a.call(http.MethodGet, "/api/hosts", nil, &l); err != nil {
			return a.fail(err)
		}
		a.result(l, func() {
			for _, h := range l {
				e := h.Entry
				line := fmt.Sprintf("%-16s %-8s %-14s %s:%d  by %s", e.ID, e.Status, e.RegionLabel, e.Host, e.Port, e.Operator)
				if h.Own {
					line += "  (your server)"
				} else if p := h.Poll; p != nil {
					line += fmt.Sprintf("  polled %s: healthy %v, digests match %v, mirrored seq %d", p.PolledAt.Format("01-02 15:04"), p.Healthy, p.DigestMatch, p.MirroredSeq)
					if !p.CreatorSeenAt.IsZero() {
						line += ", saw your list " + p.CreatorSeenAt.Format("01-02 15:04")
					}
					if p.Problem != "" {
						line += " (" + p.Problem + ")"
					}
				}
				fmt.Fprintln(a.out, line)
			}
		})
	case "pause", "resume", "remove":
		if len(pos) != 2 {
			return a.usageErr("hosts")
		}
		var res map[string]any
		if err := a.call(http.MethodPost, "/api/hosts/"+url.PathEscape(pos[1])+"/"+pos[0], nil, &res); err != nil {
			return a.fail(err)
		}
		a.result(res, func() {
			fmt.Fprintf(a.out, "%s: %s; list seq %v\n", pos[1], pos[0], res["seq"])
			if e, _ := res["publish_error"].(string); e != "" {
				fmt.Fprintln(a.out, "Publishing failed (it is retried): "+e)
			}
		})
	default:
		return a.usageErr("hosts")
	}
	return 0
}

func cmdPublish(a *app, args []string) int {
	fs := a.flags("publish")
	exportDir := fs.String("export-dir", "", "also write servers.json, info.json and the modules here")
	pos, err := parse(fs, args)
	if err != nil || len(pos) > 0 {
		return a.usageErr("publish")
	}
	dir := ""
	if *exportDir != "" {
		if dir, err = filepath.Abs(*exportDir); err != nil {
			return a.fail(err)
		}
	}
	var res map[string]any
	if err := a.call(http.MethodPost, "/api/publish", map[string]string{"export_dir": dir}, &res); err != nil {
		return a.fail(err)
	}
	a.result(res, func() {
		fmt.Fprintf(a.out, "Published list seq %v (%v servers).\n", res["seq"], res["servers"])
		if dir != "" {
			fmt.Fprintln(a.out, "Files for your web server are in "+dir)
		}
	})
	return 0
}

// ---- regional ----

func cmdReply(a *app, args []string) int {
	fs := a.flags("reply")
	consent := fs.Bool("consent", false, "agree that your server's address is listed for every player")
	pos, err := parse(fs, args)
	if err != nil || len(pos) != 1 {
		return a.usageErr("reply")
	}
	c, done, err := a.client()
	if err != nil {
		return a.fail(err)
	}
	defer done()
	if *consent {
		if err := c.Do(a.ctx, http.MethodPost, "/api/join/consent", map[string]any{"server": pos[0], "consent": true}, nil); err != nil {
			return a.fail(err)
		}
	}
	var res map[string]string
	if err := c.Do(a.ctx, http.MethodGet, "/api/join/reply?server="+url.QueryEscape(pos[0]), nil, &res); err != nil {
		return a.fail(err)
	}
	a.result(res, func() { fmt.Fprintln(a.out, res["code"]) })
	return 0
}

func cmdApplyPending(a *app, args []string) int {
	fs := a.flags("apply-pending")
	review := fs.Bool("review", false, "only show what the update changes")
	accept := fs.Bool("accept-custom-modules", false, "I reviewed the custom server code and accept to run it")
	pos, err := parse(fs, args)
	if err != nil || len(pos) != 1 {
		return a.usageErr("apply-pending")
	}
	c, done, err := a.client()
	if err != nil {
		return a.fail(err)
	}
	defer done()
	var rev struct {
		Pending bool                  `json:"pending"`
		Review  *regional.PendingInfo `json:"review,omitempty"`
	}
	if err := c.Do(a.ctx, http.MethodGet, "/api/settings/pending?server="+url.QueryEscape(pos[0]), nil, &rev); err != nil {
		return a.fail(err)
	}
	if a.json {
		a.printJSON(rev)
		if *review {
			return 0
		}
	}
	if !rev.Pending || rev.Review == nil {
		fmt.Fprintln(a.errw, "Nothing waits for your OK.")
		return 0
	}
	p := *rev.Review
	if !a.json {
		// The review in full: custom code whole or as diffs (--json gives the same as JSON).
		printPendingReview(a.out, p)
	}
	if *review {
		return 0
	}
	if p.Review != nil && !*accept {
		fmt.Fprintf(a.errw, "This update brings custom server code that runs on this computer. Read the review above, then run again with --accept-custom-modules to apply it:\n  ikemen-host apply-pending %s --accept-custom-modules\n", pos[0])
		return 1
	}
	var res struct {
		Restarted bool `json:"restarted"`
	}
	body := map[string]any{"server": pos[0], "digest": p.Digest, "accept_custom_modules": p.Review != nil && *accept}
	if err := c.Do(a.ctx, http.MethodPost, "/api/settings/apply-pending", body, &res); err != nil {
		return a.fail(err)
	}
	if res.Restarted {
		fmt.Fprintln(a.out, "Applied the creator's update. The server is restarting.")
	} else {
		fmt.Fprintln(a.out, "Applied the creator's update. It is used the next time the server starts.")
	}
	return 0
}

// printPendingReview shows what an update waiting for the volunteer's OK changes. File names
// and lines come from the creator's bundle: control characters are not printed as such.
func printPendingReview(w io.Writer, p regional.PendingInfo) {
	clean := func(s string) string {
		return strings.Map(func(r rune) rune {
			if unicode.IsControl(r) {
				return '?'
			}
			return r
		}, s)
	}
	// cleanCode keeps the code's tabs and line ends, nothing else that is a control character.
	cleanCode := func(s string) string {
		return strings.Map(func(r rune) rune {
			if unicode.IsControl(r) && r != '\n' && r != '\t' {
				return '?'
			}
			return r
		}, s)
	}
	fmt.Fprintf(w, "The creator's update changes: %s\n", clean(strings.Join(p.Changed, ", ")))
	switch {
	case p.Review != nil:
		fmt.Fprintln(w, "The new server code is custom (not an official fork release). It runs as code on this computer,")
		fmt.Fprintln(w, "with access to your network and your server's whole database (every player's data).")
		if p.Review.Note != "" {
			fmt.Fprintf(w, "Why it is reviewed: %s.\n", clean(p.Review.Note))
		}
		for _, f := range p.Review.Added {
			fmt.Fprintf(w, "  added:   %s\n", clean(f))
		}
		for _, f := range p.Review.Changed {
			fmt.Fprintf(w, "  changed: %s\n", clean(f))
		}
		for _, f := range p.Review.Removed {
			fmt.Fprintf(w, "  removed: %s\n", clean(f))
		}
		if len(p.Review.Flags) > 0 {
			fmt.Fprintln(w, "  Lines worth a look:")
			for _, f := range p.Review.Flags {
				fmt.Fprintf(w, "    %s:%d (%s) %s\n", clean(f.File), f.Line, clean(f.Pattern), clean(f.Text))
			}
		}
		fmt.Fprintln(w, "Automatic checks cannot prove this code is safe: they only point at some lines. Read the code:")
		for _, f := range p.Review.Files {
			if f.Status == "added" {
				fmt.Fprintf(w, "\n===== %s (new file, whole code) =====\n%s", clean(f.Name), cleanCode(f.Text))
			} else {
				fmt.Fprintf(w, "\n===== %s (changed: differences from this app's own file) =====\n%s", clean(f.Name), cleanCode(f.Diff))
			}
			if s := f.Text + f.Diff; s != "" && !strings.HasSuffix(s, "\n") {
				fmt.Fprintln(w)
			}
		}
	case slices.Contains(p.Changed, "modules"):
		tag := ""
		if p.OfficialTag != "" {
			tag = " (" + clean(p.OfficialTag) + ")"
		}
		fmt.Fprintf(w, "The new server code is an official fork release%s.\n", tag)
	}
}

func cmdReplaceCreator(a *app, args []string) int {
	fs := a.flags("replace-creator")
	fp := fs.String("fingerprint", "", "the new creator's full fingerprint (16 characters)")
	confirm := fs.String("confirm", "", "REPLACE")
	pos, err := parse(fs, args)
	if err != nil || len(pos) != 2 || *fp == "" {
		return a.usageErr("replace-creator")
	}
	code, err := readCode(pos[1])
	if err != nil {
		return a.fail(err)
	}
	if *confirm == "" && (a.env.StdinTTY == nil || !a.env.StdinTTY()) {
		return a.usageErr("replace-creator")
	}
	c, done, err := a.client()
	if err != nil {
		return a.fail(err)
	}
	defer done()
	// The old and the new fingerprint side by side (spec §6.2 5), before anything changes.
	var state api.State
	if err := c.Do(a.ctx, http.MethodGet, "/api/state", nil, &state); err != nil {
		return a.fail(err)
	}
	var link *store.CreatorLink
	for _, v := range state.Servers {
		if v.Config.ID == pos[0] {
			link = v.Config.Creator
		}
	}
	if link == nil {
		return a.fail(fmt.Errorf("%s is not a regional server here", pos[0]))
	}
	fmt.Fprintf(a.errw, "WARNING: this moves %s to a different creator key.\n", pos[0])
	fmt.Fprintf(a.errw, "  Current creator: %s, fingerprint %s\n", link.CreatorName, link.Fingerprint)
	fmt.Fprintf(a.errw, "  New fingerprint: %s\n", strings.ToUpper(*fp))
	fmt.Fprintln(a.errw, "A real creator normally changes keys without this. Only continue if the creator told you so in person, and the new fingerprint came from them another way.")
	if *confirm == "" {
		if *confirm, err = a.ask("Type REPLACE to continue", ""); err != nil {
			return a.fail(err)
		}
	}
	body := map[string]string{"server": pos[0], "code": code, "fingerprint": *fp, "confirm": *confirm}
	if err := c.Do(a.ctx, http.MethodPost, "/api/join/replace-creator", body, nil); err != nil {
		return a.fail(err)
	}
	fmt.Fprintln(a.out, "The server now follows the new creator key. Settings that differ wait for your OK (ikemen-host apply-pending).")
	return 0
}

// ---- game folder ----

func cmdGame(a *app, args []string) int {
	fs := a.flags("game")
	dir := fs.String("dir", "", "the game folder")
	server := fs.String("server", "", "the creator's server (default: the list's)")
	items := fs.String("items", "", "add-menu-items: comma-separated items (default: every missing one)")
	mode := fs.String("mode", "", "install-engine: new, update or plan-update")
	tag := fs.String("tag", "", "install-engine: release tag (default: the latest tagged release)")
	nightly := fs.Bool("nightly", false, "install-engine: allow the moving nightly build")
	platforms := fs.String("platforms", "", "comma-separated: windows, linux, macos, android, ios")
	apk := fs.String("apk", "", "zip: the fork's Android APK")
	out := fs.String("out", "", "zip: output folder (default: the data folder's dist/)")
	exclude := fs.String("exclude", "", "zip: comma-separated patterns to leave out")
	pos, err := parse(fs, args)
	if err != nil || len(pos) != 1 || *dir == "" {
		return a.usageErr("game")
	}
	d, err := filepath.Abs(*dir)
	if err != nil {
		return a.fail(err)
	}
	split := func(s string) []string {
		var out []string
		for _, p := range strings.Split(s, ",") {
			if p = strings.TrimSpace(p); p != "" {
				out = append(out, p)
			}
		}
		return out
	}
	body := map[string]any{"dir": d, "server": *server}
	switch pos[0] {
	case "inspect", "write-profile", "write-local-profile":
	case "add-menu-items":
		body["items"] = split(*items)
	case "install-engine":
		if *mode == "" {
			return a.usageErr("game")
		}
		body["engine"] = api.EngineAnswers{Mode: *mode, Tag: *tag, NightlyOK: *nightly, Platforms: split(*platforms)}
	case "zip":
		z := api.ZipAnswers{AndroidAPK: *apk, OutDir: *out, Exclude: split(*exclude), Platforms: split(*platforms)}
		if z.AndroidAPK != "" {
			z.AndroidAPK, _ = filepath.Abs(z.AndroidAPK)
		}
		if z.OutDir != "" {
			z.OutDir, _ = filepath.Abs(z.OutDir)
		}
		body["zip"] = z
	default:
		return a.usageErr("game")
	}
	var res json.RawMessage
	if err := a.call(http.MethodPost, "/api/game/"+pos[0], body, &res); err != nil {
		return a.fail(err)
	}
	if a.json || pos[0] == "inspect" {
		var buf bytes.Buffer
		json.Indent(&buf, res, "", "  ")
		buf.WriteByte('\n')
		a.out.Write(buf.Bytes())
		return 0
	}
	var sr api.StepResult
	if json.Unmarshal(res, &sr) == nil && sr.Checks != nil {
		a.printStep(pos[0], sr)
		if !sr.OK {
			return 1
		}
		return 0
	}
	var m map[string]any
	json.Unmarshal(res, &m)
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if k != "ok" {
			fmt.Fprintf(a.out, "%s: %v\n", k, m[k])
		}
	}
	return 0
}

// ---- keys ----

// keyForm is a key operation's request: the files as file parts, the rest as fields.
type keyForm struct {
	fields map[string][]string
	files  map[string][]byte
}

func (k *keyForm) set(name, v string) {
	if k.fields == nil {
		k.fields = map[string][]string{}
	}
	k.fields[name] = append(k.fields[name], v)
}

func (k *keyForm) file(name, path string) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if k.files == nil {
		k.files = map[string][]byte{}
	}
	k.files[name] = b
	return nil
}

func (k *keyForm) encode() (string, io.Reader, error) {
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	for name, vs := range k.fields {
		for _, v := range vs {
			if err := w.WriteField(name, v); err != nil {
				return "", nil, err
			}
		}
	}
	for name, b := range k.files {
		fw, err := w.CreateFormFile(name, name+".ikkey")
		if err != nil {
			return "", nil, err
		}
		fw.Write(b)
	}
	if err := w.Close(); err != nil {
		return "", nil, err
	}
	return w.FormDataContentType(), &buf, nil
}

// postKey sends a key form and decodes a JSON answer (out) or saves a file answer (saveTo).
func (a *app) postKey(path string, k *keyForm, out any, saveTo string) error {
	c, done, err := a.client()
	if err != nil {
		return err
	}
	defer done()
	ct, body, err := k.encode()
	if err != nil {
		return err
	}
	resp, err := c.Raw(a.ctx, http.MethodPost, path, ct, body)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 || saveTo == "" {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		if resp.StatusCode >= 300 {
			e := &api.Error{Status: resp.StatusCode}
			if json.Unmarshal(b, e) != nil || e.Code == "" {
				e.Code = http.StatusText(resp.StatusCode)
			}
			return e
		}
		if out != nil {
			return json.Unmarshal(b, out)
		}
		return nil
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	return writeNewFile(saveTo, b)
}

func cmdKey(a *app, args []string) int {
	fs := a.flags("key")
	passFile := fs.String("passphrase-file", "", "the root key's passphrase, from a file (else asked)")
	rootFile := fs.String("root-file", "", "the root key's backup file (when it is not kept on this computer)")
	recFile := fs.String("recovery", "", "the recovery key file")
	recPassFile := fs.String("recovery-passphrase-file", "", "the recovery key's passphrase, from a file (else asked)")
	newPassFile := fs.String("new-passphrase-file", "", "a new root key's passphrase, from a file (else asked)")
	out := fs.String("out", "", "where to save a key file")
	days := fs.Int("days", 120, "delegate: validity in days (at most 120)")
	newRoot := fs.Bool("new-root", false, "recover: add a new root key")
	var revoke strList
	fs.Var(&revoke, "revoke", "recover: a key to revoke (repeatable)")
	pos, err := parse(fs, args)
	if err != nil || len(pos) == 0 {
		return a.usageErr("key")
	}
	k := &keyForm{}
	rootPass := func() error {
		p, err := a.passphrase(*passFile, "Root key passphrase", false)
		if err == nil {
			k.set("passphrase", p)
			if *rootFile != "" {
				err = k.file("file", *rootFile)
			}
		}
		return err
	}
	recovery := func(required bool) error {
		if *recFile == "" {
			if required {
				return errors.New("give the recovery key file with --recovery")
			}
			return nil
		}
		if err := k.file("recovery_file", *recFile); err != nil {
			return err
		}
		p, err := a.passphrase(*recPassFile, "Recovery key passphrase", false)
		k.set("recovery_passphrase", p)
		return err
	}
	newPass := func() error {
		p, err := a.passphrase(*newPassFile, "New root key passphrase (12 or more characters)", *newPassFile == "")
		k.set("new_passphrase", p)
		return err
	}
	needOut := func() error {
		if *out == "" {
			return errors.New("give --out <file> for the new key file")
		}
		return checkKeyOut(*out)
	}
	saveNewRoot := func(res map[string]any) error {
		var d struct {
			File []byte `json:"new_root_file"`
		}
		remarshal(res, &d)
		if len(d.File) == 0 {
			return nil
		}
		if err := writeNewFile(*out, d.File); err != nil {
			return err
		}
		fmt.Fprintln(a.errw, "New root key saved to "+*out+". Keep it with your other backups.")
		return nil
	}
	note := func() { fmt.Fprintln(a.errw, api.KeyChangeNote) }
	switch pos[0] {
	case "fingerprint":
		var res map[string]any
		if err := a.call(http.MethodGet, "/api/key", nil, &res); err != nil {
			return a.fail(err)
		}
		var cv struct {
			Creator *api.CreatorView `json:"creator"`
		}
		remarshal(res, &cv)
		if cv.Creator == nil || cv.Creator.Fingerprint == "" {
			return a.fail(errors.New("no creator keys here"))
		}
		a.result(cv.Creator, func() { fmt.Fprintln(a.out, cv.Creator.Fingerprint) })
	case "delegate":
		if err := rootPass(); err != nil {
			return a.fail(err)
		}
		if err := recovery(false); err != nil {
			return a.fail(err)
		}
		k.set("days", strconv.Itoa(*days))
		var res map[string]any
		if err := a.postKey("/api/key/delegate", k, &res, ""); err != nil {
			return a.fail(err)
		}
		a.result(res, func() {
			var d struct {
				Delegation creator.DelegationInfo `json:"delegation"`
			}
			remarshal(res, &d)
			fmt.Fprintf(a.out, "The publishing key is delegated until %s; the list was published.\n", d.Delegation.ExpiresAt.Format("2006-01-02"))
		})
	case "backup":
		if err := needOut(); err != nil {
			return a.fail(err)
		}
		if err := rootPass(); err != nil {
			return a.fail(err)
		}
		if err := a.postKey("/api/key/root", k, nil, *out); err != nil {
			return a.fail(err)
		}
		fmt.Fprintln(a.out, "Root key backup saved to "+*out)
	case "recovery":
		if err := needOut(); err != nil {
			return a.fail(err)
		}
		p, err := a.passphrase(*recPassFile, "Recovery key passphrase (12 or more characters)", *recPassFile == "")
		if err != nil {
			return a.fail(err)
		}
		k.set("passphrase", p)
		if err := a.postKey("/api/key/recovery", k, nil, *out); err != nil {
			return a.fail(err)
		}
		fmt.Fprintln(a.out, "Recovery key saved to "+*out+". Move it somewhere other than this computer; zips made from now on ship its public key.")
	case "import":
		if len(pos) != 2 {
			return a.usageErr("key")
		}
		if err := k.file("file", pos[1]); err != nil {
			return a.fail(err)
		}
		if err := a.postKey("/api/key/import", k, nil, ""); err != nil {
			return a.fail(err)
		}
		fmt.Fprintln(a.out, "The root key is on this computer again (encrypted).")
	case "add-root":
		if err := needOut(); err != nil {
			return a.fail(err)
		}
		if *recFile == "" || *rootFile != "" || *passFile != "" {
			if err := rootPass(); err != nil {
				return a.fail(err)
			}
		}
		if err := recovery(false); err != nil {
			return a.fail(err)
		}
		if err := newPass(); err != nil {
			return a.fail(err)
		}
		var res map[string]any
		if err := a.postKey("/api/key/add-root", k, &res, ""); err != nil {
			return a.fail(err)
		}
		if err := saveNewRoot(res); err != nil {
			return a.fail(err)
		}
		note()
	case "recover":
		if err := recovery(true); err != nil {
			return a.fail(err)
		}
		for _, r := range revoke {
			k.set("revoke", r)
		}
		if *newRoot {
			if err := needOut(); err != nil {
				return a.fail(err)
			}
			k.set("new_root", "true")
			if err := newPass(); err != nil {
				return a.fail(err)
			}
		}
		var res map[string]any
		if err := a.postKey("/api/key/recover", k, &res, ""); err != nil {
			return a.fail(err)
		}
		if *newRoot {
			if err := saveNewRoot(res); err != nil {
				return a.fail(err)
			}
		}
		fmt.Fprintln(a.out, "Recovery list published.")
		note()
	case "revoke-publishing":
		if err := rootPass(); err != nil {
			return a.fail(err)
		}
		if err := recovery(false); err != nil {
			return a.fail(err)
		}
		if err := a.postKey("/api/key/revoke-publishing", k, nil, ""); err != nil {
			return a.fail(err)
		}
		fmt.Fprintln(a.out, "The old publishing key is revoked and a new one is delegated.")
		note()
	default:
		return a.usageErr("key")
	}
	return 0
}

// ---- install-desktop, modules ----

// cmdInstallDesktop installs the Linux launcher (spec §4.2): ikemen-host.desktop with Exec=
// this program's absolute path, so a file manager can start it in a terminal.
func cmdInstallDesktop(a *app, args []string) int {
	if pos, err := parse(a.flags("install-desktop"), args); err != nil || len(pos) > 0 {
		return a.usageErr("install-desktop")
	}
	if runtime.GOOS != "linux" {
		return a.fail(errors.New("install-desktop is for Linux desktops"))
	}
	exe, err := filepath.Abs(a.env.Exe)
	if err != nil {
		return a.fail(err)
	}
	if strings.ContainsAny(exe, "\"`$\\\n %") {
		return a.fail(errors.New("the program's path has characters a .desktop file cannot hold; move it to a plain folder"))
	}
	dir := os.Getenv("XDG_DATA_HOME")
	if dir == "" || !filepath.IsAbs(dir) {
		home, err := os.UserHomeDir()
		if err != nil {
			return a.fail(err)
		}
		dir = filepath.Join(home, ".local", "share")
	}
	var lines []string
	for _, l := range strings.Split(string(a.env.Desktop), "\n") {
		if strings.HasPrefix(l, "Exec=") {
			l = "Exec=" + exe
		}
		lines = append(lines, l)
	}
	path := filepath.Join(dir, "applications", "ikemen-host.desktop")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return a.fail(err)
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")), 0o644); err != nil {
		return a.fail(err)
	}
	fmt.Fprintln(a.out, "Installed "+path)
	return 0
}

// cmdModules builds the fork modules' deterministic bundle (the release workflow's
// Ikemen_GO-<version>-nakama-modules.tar.gz).
func cmdModules(a *app, args []string) int {
	fs := a.flags("modules")
	out := fs.String("out", "", "output folder")
	pos, err := parse(fs, args)
	if err != nil || len(pos) != 1 || pos[0] != "bundle" || *out == "" {
		return a.usageErr("modules")
	}
	tmp, err := os.MkdirTemp("", "ikemen-modules-")
	if err != nil {
		return a.fail(err)
	}
	defer os.RemoveAll(tmp)
	ents, err := fsReadDir()
	if err != nil {
		return a.fail(err)
	}
	for name, b := range ents {
		if err := os.WriteFile(filepath.Join(tmp, name), b, 0o644); err != nil {
			return a.fail(err)
		}
	}
	sum, digest, err := publicinfo.BuildModulesBundle(tmp, *out)
	if err != nil {
		return a.fail(err)
	}
	res := map[string]string{"sha256": sum, "modules_digest": digest, "file": filepath.Join(*out, sum+".tar.gz")}
	a.result(res, func() { fmt.Fprintf(a.out, "%s\n%s\n%s\n", res["file"], sum, digest) })
	return 0
}

// fsReadDir reads the embedded fork modules.
func fsReadDir() (map[string][]byte, error) {
	ents, err := iofs.ReadDir(ikemenmodules.FS, ".")
	if err != nil {
		return nil, err
	}
	out := map[string][]byte{}
	for _, e := range ents {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".lua") {
			continue
		}
		b, err := iofs.ReadFile(ikemenmodules.FS, e.Name())
		if err != nil {
			return nil, err
		}
		out[e.Name()] = b
	}
	return out, nil
}
