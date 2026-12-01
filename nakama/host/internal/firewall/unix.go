package firewall

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

const socketfilterfw = "/usr/libexec/ApplicationFirewall/socketfilterfw"

var macStateRE = regexp.MustCompile(`state = (\d)`)

// macState reads socketfilterfw --getglobalstate: "Firewall is enabled. (State = 1)",
// "Firewall is disabled. (State = 0)"; State 2 means only essential services may come in.
func macState(out []byte) (enabled string, blockAll bool) {
	s := strings.ToLower(string(out))
	if m := macStateRE.FindStringSubmatch(s); m != nil {
		switch m[1] {
		case "0":
			return "no", false
		case "1":
			return "yes", false
		case "2":
			return "yes", true
		}
	}
	switch {
	case strings.Contains(s, "disabled"):
		return "no", false
	case strings.Contains(s, "enabled"):
		return "yes", false
	}
	return "unknown", false
}

// macBlockAll reads socketfilterfw --getblockall: "Block all INCOMING connections: DISABLED",
// "Firewall has block all state set to enabled." and the like.
func macBlockAll(out []byte) bool {
	s := strings.ToLower(string(out))
	return strings.Contains(s, "block all") && strings.Contains(s, "enabled")
}

// macAppState reads socketfilterfw --getappblocked <path>.
func macAppState(out []byte) string {
	s := strings.ToLower(string(out))
	switch {
	case strings.Contains(s, "not part of the firewall"), strings.Contains(s, "not found"):
		return "not_listed"
	case strings.Contains(s, "permitted"), strings.Contains(s, "not blocked"), strings.Contains(s, "allowed"):
		return "allowed"
	case strings.Contains(s, "blocked"):
		return "blocked"
	}
	return "unknown"
}

func checkMac(ctx context.Context, p Params, e env) Report {
	r := Report{OS: "darwin", Firewall: "macos", Enabled: "unknown"}
	out, err := e.run(ctx, socketfilterfw, "--getglobalstate")
	blockAll := false
	if err == nil {
		r.Enabled, blockAll = macState(out)
	}
	if r.Enabled == "yes" && !blockAll {
		if out, err := e.run(ctx, socketfilterfw, "--getblockall"); err == nil {
			blockAll = macBlockAll(out)
		}
	}
	progs := programs(p, "", unixJoin)
	if r.Enabled == "yes" {
		for i := range progs {
			progs[i].State = "unknown"
			if out, err := e.run(ctx, socketfilterfw, "--getappblocked", progs[i].Path); err == nil {
				progs[i].State = macAppState(out)
			}
		}
		r.Programs = progs
	}
	switch {
	case blockAll:
		r.Findings = append(r.Findings, Finding{ID: "block_all", Severity: "error", Text: "The macOS firewall blocks all incoming connections, so nobody can reach the server. " +
			"Turn off \"Block all incoming connections\" in System Settings > Network > Firewall > Options."})
		r.Commands = append(r.Commands, "sudo "+socketfilterfw+" --setblockall off")
	case r.Enabled == "yes":
		prompt := false
		for _, pr := range progs {
			switch pr.State {
			case "blocked":
				r.Findings = append(r.Findings, Finding{ID: "app_blocked", Severity: "error", Text: fmt.Sprintf(
					"The macOS firewall blocks %s (%s). Allow it in System Settings > Network > Firewall > Options.", pr.Path, pr.Purpose)})
				r.Commands = append(r.Commands, "sudo "+socketfilterfw+" --unblockapp "+shellQuote(pr.Path))
			case "allowed":
			default:
				prompt = true
			}
		}
		if prompt {
			r.Findings = append(r.Findings, Finding{ID: "prompt", Severity: "info", Text: "macOS will ask whether caddy and ikemen-host may accept incoming connections. Click Allow."})
		}
	case r.Enabled == "unknown":
		r.Findings = append(r.Findings, Finding{ID: "unreadable", Severity: "info", Text: "Could not read the macOS firewall state. If macOS asks whether caddy or ikemen-host may accept incoming connections, click Allow."})
	}
	r.Findings = append(r.Findings, Finding{ID: "local_network", Severity: "info", Text: "macOS may also ask whether ikemen-host may find devices on your local network (it talks to your router). " +
		"Allow it; if you said no, type your router's WAN IP address in the check instead."})
	return r
}

// ufwState reads "ufw status": "Status: active" with its rules, or "Status: inactive". Without
// root, ufw prints "ERROR: You need to be root to run this script" and the state is unknown.
// allowed lists the "<port>/<proto>" and "<port>" entries with an ALLOW action.
func ufwState(out []byte) (enabled string, allowed map[string]bool) {
	allowed = map[string]bool{}
	enabled = "unknown"
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		low := strings.ToLower(line)
		switch {
		case low == "status: active":
			enabled = "yes"
		case low == "status: inactive":
			enabled = "no"
		default:
			f := strings.Fields(line)
			if len(f) >= 2 && strings.EqualFold(f[1], "allow") && !strings.Contains(line, "(v6)") {
				allowed[strings.ToLower(f[0])] = true
			}
		}
	}
	return enabled, allowed
}

// ufwAllows reports whether the rules let port/proto in from anywhere.
func ufwAllows(allowed map[string]bool, port int, proto string) bool {
	p := strconv.Itoa(port)
	return allowed[p] || allowed[p+"/"+proto]
}

// firewalldPorts reads "firewall-cmd --list-ports": "8443/tcp 17360/udp".
func firewalldPorts(out []byte) map[string]bool {
	ports := map[string]bool{}
	for _, f := range strings.Fields(string(out)) {
		ports[strings.ToLower(f)] = true
	}
	return ports
}

func checkLinux(ctx context.Context, p Params, e env) Report {
	r := Report{OS: "linux", Firewall: "none", Enabled: "unknown"}
	type port struct {
		n     int
		proto string
	}
	need := []port{{p.CaddyPort, "tcp"}}
	if p.RelayPort > 0 {
		need = append(need, port{p.RelayPort, "udp"})
	}
	if ufw, err := e.lookPath("ufw"); err == nil {
		r.Firewall = "ufw"
		out, _ := e.run(ctx, ufw, "status")
		var allowed map[string]bool
		r.Enabled, allowed = ufwState(out)
		var cmds []string
		for _, n := range need {
			if r.Enabled != "yes" || !ufwAllows(allowed, n.n, n.proto) {
				cmds = append(cmds, fmt.Sprintf("sudo ufw allow %d/%s", n.n, n.proto))
			}
		}
		switch r.Enabled {
		case "yes":
			if len(cmds) > 0 {
				r.Findings = append(r.Findings, Finding{ID: "ports_closed", Severity: "error", Text: "ufw is active and does not let the server's ports in. Run the commands below in a terminal."})
				r.Commands = cmds
			}
		case "unknown":
			r.Findings = append(r.Findings, Finding{ID: "unreadable", Severity: "info", Text: "ufw is installed; its state needs root to read. If it is active (sudo ufw status), run the commands below."})
			r.Commands = cmds
		}
		return r
	}
	if fwcmd, err := e.lookPath("firewall-cmd"); err == nil {
		r.Firewall = "firewalld"
		out, err := e.run(ctx, fwcmd, "--state")
		state := strings.TrimSpace(string(out))
		switch {
		case err == nil && state == "running":
			r.Enabled = "yes"
		case state == "not running":
			r.Enabled = "no"
		}
		open := map[string]bool{}
		if r.Enabled == "yes" {
			if out, err := e.run(ctx, fwcmd, "--list-ports"); err == nil {
				open = firewalldPorts(out)
			}
		}
		var cmds []string
		for _, n := range need {
			if !open[fmt.Sprintf("%d/%s", n.n, n.proto)] {
				cmds = append(cmds, fmt.Sprintf("sudo firewall-cmd --permanent --add-port=%d/%s", n.n, n.proto))
			}
		}
		if len(cmds) > 0 && r.Enabled != "no" {
			cmds = append(cmds, "sudo firewall-cmd --reload")
			sev, text := "error", "firewalld is running and does not let the server's ports in. Run the commands below in a terminal."
			if r.Enabled == "unknown" {
				sev, text = "info", "firewalld is installed; if it is running (firewall-cmd --state), run the commands below."
			}
			r.Findings = append(r.Findings, Finding{ID: "ports_closed", Severity: sev, Text: text})
			r.Commands = cmds
		}
		return r
	}
	r.Findings = append(r.Findings, Finding{ID: "no_firewall_tool", Severity: "info", Text: fmt.Sprintf(
		"Neither ufw nor firewalld was found. If this computer has another firewall (or a cloud provider's firewall), let TCP %d in%s.", p.CaddyPort, relayText(p))})
	return r
}

func relayText(p Params) string {
	if p.RelayPort > 0 {
		return fmt.Sprintf(" and UDP %d", p.RelayPort)
	}
	return ""
}
