package api

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/caddy"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/ddns"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/firewall"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/netcheck"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/programs"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/store"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/supervisor"
	"github.com/ikemen-engine/Ikemen-GO/nakama/hostproto"
)

// timeNow is the clock (tests replace it).
var timeNow = time.Now

const minFreeDisk = 2 << 30 // 2 GiB (spec §1.1 step 1)

// stepComputer is "This computer" (spec §1.1 step 1): the system, administrator rights, free
// disk space, the data folder, Smart App Control on Windows and, before anything is
// downloaded, whether people can reach this computer at all (QuickWAN).
func (s *Server) stepComputer(ctx context.Context, ws *WizardState, _ Secrets) (StepResult, error) {
	var r StepResult
	goos, arch := runtime.GOOS, runtime.GOARCH
	switch {
	case goos == "android" || goos == "ios":
		r.add("system", "This computer can host", levelFail, "Phones and tablets cannot host: Android and iOS can't run Nakama or PostgreSQL.")
	case arch == "arm" || arch == "386":
		r.add("system", "This computer can host", levelFail, "32-bit systems are not supported (there is no 32-bit Nakama, for example for 32-bit Raspberry Pi OS). Use a 64-bit system.")
	default:
		r.add("system", "This computer can host", levelOK, goos+"/"+arch+". (Phones and tablets cannot host: Android and iOS can't run Nakama or PostgreSQL.)")
	}
	if s.cfg.OS.IsAdmin() {
		if goos == "windows" {
			r.add("admin", "Runs as a normal user", levelWarn, "ikemen-host runs as administrator. It works, but run it as your normal user instead.")
		} else {
			r.add("admin", "Runs as a normal user", levelFail, "The database (PostgreSQL) refuses to run as root. Create a normal user and run ikemen-host as that user: adduser ikemen; loginctl enable-linger ikemen")
		}
	} else {
		r.add("admin", "Runs as a normal user", levelOK, "")
	}
	free, err := s.cfg.OS.DiskFree(s.st.Root)
	switch {
	case err != nil:
		r.add("disk", "Free disk space", levelWarn, "could not read the free space: "+err.Error())
	case free < minFreeDisk:
		r.add("disk", "Free disk space", levelFail, fmt.Sprintf("%.1f GB free; at least 2 GB are needed", float64(free)/1e9))
	default:
		r.add("disk", "Free disk space", levelOK, fmt.Sprintf("%.1f GB free", float64(free)/1e9))
	}
	folder := "Secrets in " + s.st.Root + " are private to you. To use another folder, start ikemen-host with --data <folder>."
	if goos == "windows" && !isASCII(s.st.Root) {
		r.add("data_folder", "Data folder", levelWarn, "PostgreSQL may fail in a folder whose path has non-English letters. Start ikemen-host with --data C:\\IkemenHost instead, and let ikemen-host make that folder itself.")
	} else {
		r.add("data_folder", "Data folder", levelOK, folder)
	}
	if goos == "windows" {
		if sac, err := s.cfg.OS.SmartAppControl(); err == nil && sac != firewall.SACOff && sac != "" {
			level := levelWarn
			if sac == firewall.SACOn {
				level = levelFail
			}
			r.add("smart_app_control", "Smart App Control", level, sac.Advice())
		}
	}
	data := map[string]any{"os": goos, "arch": arch, "data_dir": s.st.Root, "free_bytes": free}
	if ws.Flow != FlowExternal {
		rep, err := s.cfg.OS.QuickWAN(ctx, netcheck.WANOptions{Typed: ws.Answers.WANIP})
		if err != nil {
			r.addErr("wan", "People can reach this computer", err)
		} else {
			data["wan"] = rep
			switch rep.State {
			case netcheck.WANOK:
				r.add("wan", "People can reach this computer", levelOK, "The router has a public address.")
			case netcheck.WANUnknown:
				r.add("wan", "People can reach this computer", levelWarn, "The router did not say its internet (WAN) address. Copy the WAN IP from the router's status page into the field to check, or go on.")
			default:
				r.add("wan", "People can reach this computer", levelWarn, rep.State.Advice()+" Use a rented server (VPS) instead.")
			}
		}
	}
	r.Data = data
	return r.finish(), nil
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

// printable reports printable ASCII of n characters, min <= n <= max, with no leading,
// trailing or double spaces (the §3.4 text rules).
func printable(s string, min, max int) bool {
	if len(s) < min || len(s) > max || strings.HasPrefix(s, " ") || strings.HasSuffix(s, " ") || strings.Contains(s, "  ") {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] > 0x7e {
			return false
		}
	}
	return true
}

// progressPublisher sends download progress as events, at most every quarter second per program.
func (s *Server) progressPublisher() func(p programs.Program, done, total int64) {
	var mu sync.Mutex
	last := map[programs.Program]time.Time{}
	return func(p programs.Program, done, total int64) {
		mu.Lock()
		now := time.Now()
		if done != total && now.Sub(last[p]) < 250*time.Millisecond {
			mu.Unlock()
			return
		}
		last[p] = now
		mu.Unlock()
		s.events.publish(Event{Type: EventProgress, Program: string(p), Done: done, Total: total})
	}
}

// installer is the programs installer of this data folder.
func (s *Server) installer() *programs.Installer {
	return &programs.Installer{St: s.st, Progress: s.progressPublisher()}
}

// anyServerRunning reports whether a server's Nakama or PostgreSQL runs.
func (s *Server) anyServerRunning() bool {
	if !s.cfg.Live || s.cfg.Sup == nil {
		return false
	}
	for _, x := range s.cfg.Sup.Status() {
		for _, c := range []supervisor.Component{supervisor.Postgres, supervisor.Nakama} {
			if st := x.Components[c]; st == supervisor.Running || st == supervisor.Starting {
				return true
			}
		}
	}
	return false
}

// ensurePrograms installs (or checks) Nakama, PostgreSQL and Caddy (spec §1.1 step 2). Nakama
// must be nakamaVersion ("" means the manifest's default); a regional host's copy must match
// exactly, a creator's other version only warns.
//
// With check, nothing is downloaded or saved: the lines say what is installed and what the
// step would still download.
func (s *Server) ensurePrograms(ctx context.Context, a Answers, nakamaVersion string, strictNakama, check bool, r *StepResult) error {
	host, err := s.st.LoadHost()
	if err != nil {
		return err
	}
	inst := s.installer()
	man := programs.Embedded()
	for _, p := range programs.All {
		want := ""
		if p == programs.Nakama {
			want = nakamaVersion
		}
		label := "Program " + string(p)
		if a.Programs == "existing" && a.ProgramPaths[string(p)] != "" {
			if check {
				found, err := programs.ProbeVersion(p, a.ProgramPaths[string(p)])
				if err != nil {
					r.addErr(string(p), label, err)
				} else if want != "" && found != want && strictNakama {
					r.add(string(p), label, levelFail, fmt.Sprintf("this game's servers run Nakama %s; that copy is %s", want, found))
				} else {
					r.add(string(p), label, levelOK, "your copy ("+found+") is used")
				}
				continue
			}
			ref, found, err := inst.UseExisting(p, a.ProgramPaths[string(p)])
			if err != nil {
				r.addErr(string(p), label, err)
				continue
			}
			level, detail := levelOK, "using "+ref.Path+" ("+found+")"
			if want != "" && found != want {
				if strictNakama {
					r.add(string(p), label, levelFail, fmt.Sprintf("this game's servers run Nakama %s; that copy is %s", want, found))
					continue
				}
				level, detail = levelWarn, detail+"; the manifest's version is "+want
			}
			host.Programs[string(p)] = ref
			r.add(string(p), label, level, detail)
			continue
		}
		wantVersion := want
		if wantVersion == "" {
			wantVersion = man.Default(p)
		}
		if cur := host.Programs[string(p)]; cur.Path != "" && fileExists(cur.Path) && cur.Version == wantVersion {
			r.add(string(p), label, levelOK, "installed ("+cur.Version+")")
			continue
		}
		if check {
			r.add(string(p), label, levelFail, "not downloaded yet ("+wantVersion+"); press Download or Next")
			continue
		}
		ref, err := inst.Install(ctx, p, want)
		if err != nil {
			r.addErr(string(p), label, err)
			continue
		}
		if fileExists(programs.Dir(s.st, p) + ".new") {
			if s.anyServerRunning() {
				r.add(string(p), label, levelWarn, "downloaded "+ref.Version+"; it is used after the servers are stopped and started again")
				continue
			}
			if err := inst.Swap(p); err != nil {
				r.addErr(string(p), label, err)
				continue
			}
		}
		host.Programs[string(p)] = ref
		r.add(string(p), label, levelOK, "installed "+ref.Version+" (sha256 checked)")
	}
	if check {
		return nil
	}
	if runtime.GOOS == "windows" {
		if pg := host.Programs["postgresql"].Path; pg != "" {
			missing, _ := programs.MissingVCRuntime(pg)
			if len(missing) > 0 {
				if exe, err := os.Executable(); err == nil {
					programs.CopyVCRuntime(pg, filepath.Dir(exe))
				}
				missing, _ = programs.MissingVCRuntime(pg)
			}
			if len(missing) > 0 {
				r.add("vcruntime", "Microsoft Visual C++ runtime", levelFail, "PostgreSQL needs "+strings.Join(missing, ", ")+
					". Install the Microsoft Visual C++ Redistributable (x64), or use the ikemen-host zip that ships these files next to the program.")
			}
		}
	}
	return s.st.SaveHost(host)
}

func (s *Server) stepPrograms(ctx context.Context, ws *WizardState, _ Secrets) (StepResult, error) {
	var r StepResult
	nakamaVersion, strict := "", false
	if ws.Flow == FlowJoin {
		if ws.Answers.Invite == "" || ws.Join == nil {
			r.add("invite", "Invite code", levelFail, "paste the invite code first")
			return r.finish(), nil
		}
		nakamaVersion, strict = ws.Join.NakamaVersion, true
	}
	if err := s.ensurePrograms(ctx, ws.Answers, nakamaVersion, strict, ws.check, &r); err != nil {
		return r, err
	}
	man := programs.Embedded()
	rows := []map[string]any{}
	for _, p := range programs.All {
		info := man.Programs[p]
		row := map[string]any{"program": p, "license": info.License, "home": info.Home, "default": info.Default}
		if as, err := man.Asset(p, "", runtime.GOOS, runtime.GOARCH); err == nil {
			row["url"], row["size"] = as.URL, as.Size
		}
		rows = append(rows, row)
	}
	r.Data = map[string]any{"programs": rows}
	return r.finish(), nil
}

var duckLabelRE = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// lookupHost resolves a public name (not in test mode, where no real DNS is asked).
func lookupHost(ctx context.Context, host string) ([]net.IP, error) {
	if store.TestMode() {
		return nil, errors.New("not resolved in test mode")
	}
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	addrs, err := net.DefaultResolver.LookupIP(ctx, "ip4", host)
	if err != nil {
		return nil, err
	}
	return addrs, nil
}

// stepPublic is "Public name (HTTPS)" (spec §1.1 step 6): a DuckDNS name (optionally on the
// alternate port), an own domain, a VPS, or in test mode a *.ikemen.test name.
func (s *Server) stepPublic(ctx context.Context, ws *WizardState, sec Secrets) (StepResult, error) {
	var r StepResult
	p := &ws.Answers.Public
	if p.Kind == "" {
		p.Kind = "duckdns"
	}
	host, err := s.st.LoadHost()
	if err != nil {
		return r, err
	}
	port := 443
	var name string
	switch p.Kind {
	case "duckdns":
		p.Name = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(p.Name)), ".duckdns.org")
		p.Sub = strings.ToLower(strings.TrimSpace(p.Sub))
		if !duckLabelRE.MatchString(p.Name) || (p.Sub != "" && !duckLabelRE.MatchString(p.Sub)) {
			r.add("name", "DuckDNS name", levelFail, "a DuckDNS name has letters, digits and dashes only")
			return r.finish(), nil
		}
		name = p.Name + ".duckdns.org"
		if p.Sub != "" {
			name = p.Sub + "." + name
		}
		if sec.Token != "" {
			if !printable(sec.Token, 8, 128) || strings.Contains(sec.Token, " ") {
				r.add("token", "DuckDNS token", levelFail, "that does not look like a DuckDNS token")
				return r.finish(), nil
			}
			if !ws.check {
				if err := s.st.SetDuckDNSToken(sec.Token); err != nil {
					return r, err
				}
			}
		}
		token, err := s.st.DuckDNSToken()
		if ws.check && sec.Token != "" {
			token, err = sec.Token, nil
		}
		if err != nil {
			r.add("token", "DuckDNS token", levelFail, "copy the token from duckdns.org into the token field")
			return r.finish(), nil
		}
		r.add("token", "DuckDNS token", levelOK, "stored in the data folder's secrets")
		host.DuckDNS.Names = []string{p.Name}
		if p.AltPort {
			port = p.Port
			if port == 0 || port == 443 {
				port = 8443
			}
			if port < 1024 || port > 65535 {
				r.add("port", "External port", levelFail, "the alternate port must be 1024-65535")
				return r.finish(), nil
			}
			// The certificate then comes through DuckDNS, which only a Caddy build with the
			// DuckDNS add-on can do; the Caddy this app downloads has no such add-on, and a
			// Caddy without it refuses to start at all, for every server on this computer.
			if ok, _ := caddyHasDuckDNS(host.Programs["caddy"].Path); !ok {
				r.add("alt_port", "Caddy with the DuckDNS add-on", levelFail, noDuckDNSCaddyAdvice)
				return r.finish(), nil
			}
			r.add("alt_port", "Caddy with the DuckDNS add-on", levelOK, "your Caddy can get the certificate through DuckDNS")
			host.Caddy.ACME = caddy.ACMEDNSDuckDNS
		} else {
			host.Caddy.ACME = caddy.ACMETLSALPN
		}
		if ws.check {
			// A check changes nothing: DuckDNS is told the address when the step is saved.
		} else if store.TestMode() && os.Getenv(supervisor.DuckDNSURLEnv) == "" {
			r.add("duckdns", "DuckDNS updated", levelWarn, "DuckDNS is not contacted in test mode")
		} else {
			u := &ddns.Updater{Names: host.DuckDNS.Names, Token: token}
			if store.TestMode() {
				u.URL = os.Getenv(supervisor.DuckDNSURLEnv)
			}
			res, err := u.Update(ctx)
			if err != nil {
				r.add("duckdns", "DuckDNS updated", levelFail, s.redact(err.Error()))
				return r.finish(), nil
			}
			r.add("duckdns", "DuckDNS updated", levelOK, "DuckDNS points "+p.Name+" at "+res.IP)
		}
	case "domain", "vps":
		name = strings.ToLower(strings.TrimSpace(p.Host))
		if !hostproto.ValidHost(name) {
			r.add("name", "Public name", levelFail, "type a host name such as game.example.org")
			return r.finish(), nil
		}
		host.DuckDNS.Names = []string{}
		host.Caddy.ACME = caddy.ACMETLSALPN
		if p.Kind == "vps" && !store.TestMode() {
			host.Caddy.HTTPSPort = 443 // players reach Caddy on 443 directly (§5.1)
		}
	case "test":
		name = strings.ToLower(strings.TrimSpace(p.Host))
		if !store.TestMode() || !strings.HasSuffix(name, ".ikemen.test") || !hostproto.ValidHost(name) {
			r.add("name", "Public name", levelFail, "test names (*.ikemen.test) need test mode (IKEMEN_HOST_TEST=1)")
			return r.finish(), nil
		}
		port = p.Port
		if port < 1024 || port > 65535 {
			r.add("port", "External port", levelFail, "a test name needs its port (1024-65535)")
			return r.finish(), nil
		}
		host.DuckDNS.Names = []string{}
		host.Caddy.ACME = caddy.ACMETLSALPN
	default:
		r.add("kind", "Public name", levelFail, "choose a DuckDNS name, your own domain or a rented server (VPS)")
		return r.finish(), nil
	}
	if p.Kind != "vps" && host.Caddy.HTTPSPort == 443 {
		// Only a VPS listens on 443 itself; at home the router forwards 443 to Caddy's
		// usual port, so a 443 left from an earlier VPS choice goes back to it.
		host.Caddy.HTTPSPort = store.DefaultHostConfig().Caddy.HTTPSPort
	}
	p.Host, p.Port = name, port
	if !ws.check {
		if err := s.st.SaveHost(host); err != nil {
			return r, err
		}
		s.applyHostChange(&r)
	}
	data := map[string]any{"host": name, "port": port}
	if p.Kind != "test" {
		if ips, err := lookupHost(ctx, name); err != nil {
			r.add("dns", "The name resolves", levelWarn, "no address yet: "+err.Error())
		} else {
			list := make([]string, 0, len(ips))
			for _, ip := range ips {
				list = append(list, ip.String())
			}
			data["addresses"] = list
			r.add("dns", "The name resolves", levelOK, name+" points at "+strings.Join(list, ", "))
		}
	}
	r.add("public", "Public name", levelOK, publicURL(name, port))
	r.Data = data
	return r.finish(), nil
}

func netIP(s string) net.IP { return net.ParseIP(s) }

func publicURL(host string, port int) string {
	if port == 443 || port == 0 {
		return "https://" + host
	}
	return "https://" + host + ":" + strconv.Itoa(port)
}

// stepPorts is "Ports and router" (spec §1.1 step 7, §5): Caddy's port (the next free one
// when 8443 is taken), the relay and UPnP settings, the forwarding table and the firewall.
func (s *Server) stepPorts(ctx context.Context, ws *WizardState, _ Secrets) (StepResult, error) {
	var r StepResult
	a := ws.Answers
	host, err := s.st.LoadHost()
	if err != nil {
		return r, err
	}
	vps := a.Public.Kind == "vps" && !store.TestMode()
	if !s.chooseCaddyPort(vps, a.Ports.CaddyHTTPS, &host, &r) {
		return r.finish(), nil
	}
	if a.Ports.CaddyHTTP != 0 {
		host.Caddy.HTTPPort = a.Ports.CaddyHTTP
	}
	if a.Relay != nil {
		host.Relay.Enabled = *a.Relay
	}
	if a.Ports.Relay != 0 {
		host.Relay.Port = a.Ports.Relay
	}
	if a.UPnP != nil {
		host.UPnP = *a.UPnP
	}
	if a.Ports.UI != 0 && a.Ports.UI != host.UIPort {
		// The same rule as the Settings card: a port the next start can use.
		if err := s.checkUIPort(a.Ports.UI); err != nil {
			r.addErr("ui_port", "Port for this page", err)
			return r.finish(), nil
		}
		host.UIPort = a.Ports.UI
	}
	if !ws.check {
		if err := s.st.SaveHost(host); err != nil {
			r.addErr("ports", "Ports", err)
			return r.finish(), nil
		}
		s.upnp.poke()
		s.applyHostChange(&r)
	}
	ext := a.Public.Port
	if ext == 0 {
		ext = 443
	}
	r.add("caddy_port", "Port for Caddy", levelOK, fmt.Sprintf("Caddy listens on port %d", host.Caddy.HTTPSPort))
	data := s.networkGuide(ctx, host, ext, &r)
	r.Data = data
	return r.finish(), nil
}

func portFree(port int) bool { return probePort(port) == portIsFree }

// What a test bind of a port found.
const (
	portIsFree   = "free"
	portIsBusy   = "busy"   // another program listens there
	portIsDenied = "denied" // this user may not listen there (Linux below 1024)
)

// probePort binds port for a moment to see whether it is free (tests replace it).
var probePort = func(port int) string {
	l, err := net.Listen("tcp", net.JoinHostPort("", strconv.Itoa(port)))
	if err == nil {
		l.Close()
		return portIsFree
	}
	if errors.Is(err, os.ErrPermission) {
		return portIsDenied
	}
	return portIsBusy
}

// vpsPortAdvice tells a VPS user how to let Caddy listen on 443 (the Ports page shows the
// commands).
const vpsPortAdvice = "This server does not let ordinary programs use port 443 yet. Run one of the two commands shown on this page once, as an administrator; the server then listens on 443 when it starts."

// chooseCaddyPort sets Caddy's HTTPS port for the Ports step: the port typed, or on a VPS
// always 443 (players reach Caddy there directly, so another port would leave the server
// unreachable), or else the current port, moved to the next free one when another program
// holds it. It reports false when the step cannot go on.
func (s *Server) chooseCaddyPort(vps bool, typed int, host *store.HostConfig, r *StepResult) bool {
	switch {
	case typed != 0:
		host.Caddy.HTTPSPort = typed
	case vps:
		was := host.Caddy.HTTPSPort
		host.Caddy.HTTPSPort = 443
		if was == 443 && s.caddyRunning() {
			break // our own Caddy holds 443
		}
		switch probePort(443) {
		case portIsBusy:
			r.add("caddy_port", "Port for Caddy", levelFail, "Another program on this server already uses port 443 (often a web server such as nginx or Apache). Stop it or remove it, then try again.")
			return false
		case portIsDenied:
			// Only Caddy needs 443, and the setcap command allows Caddy alone, so this
			// program's own test cannot pass; Caddy's start shows whether it worked.
			r.add("caddy_port_admin", "Port 443 allowed", levelWarn, vpsPortAdvice)
		}
	case !s.caddyRunning() && !portFree(host.Caddy.HTTPSPort):
		p, err := store.FreeCaddyPort()
		if err != nil {
			r.addErr("caddy_port", "Port for Caddy", err)
			return false
		}
		host.Caddy.HTTPSPort = p
	}
	return true
}

// autostartNowAdvice: turning autostart on starts no second copy now, so the copy running
// this page is still the one that runs the servers until the next login.
const autostartNowAdvice = "The background copy starts the next time you log in or restart this computer. Until then the server runs in this window: " +
	"closing it (or ending your SSH session) takes the server offline. To switch now, close this window, then start the background copy " +
	"with: ikemen-host run --background (or log out and back in)."

// Optional supervisor calls (the real supervisor has them).
type machineReloader interface{ ReloadMachine() error }

type serverUpdater interface {
	StartUpdated(ctx context.Context, id string) (bool, error)
}

// noDuckDNSCaddyAdvice says what to do when the alternate port is chosen with a Caddy that
// has no DuckDNS add-on.
const noDuckDNSCaddyAdvice = "The alternate port needs Caddy with the DuckDNS add-on, and the Caddy on this computer does not have it. " +
	"Download the caddy-duckdns file for your system from the IKEMEN release page, unpack it, then run: ikemen-host programs use caddy <the caddy program from it>. " +
	"Or untick the alternate port and use a rented server (VPS) instead."

// caddyHasDuckDNS reports whether the Caddy at exe has the DuckDNS add-on (tests replace it).
var caddyHasDuckDNS = func(exe string) (bool, error) {
	return programs.CaddyHasModule(exe, programs.DuckDNSModule)
}

// applyHostChange makes the running supervisor use host.json as just saved: the relay and the
// DuckDNS updates are started, moved or stopped, and Caddy is regenerated (it restarts only
// when its file changed). Without a running supervisor, nothing runs yet to change.
func (s *Server) applyHostChange(r *StepResult) {
	if !s.cfg.Live || s.cfg.Sup == nil {
		return
	}
	if m, ok := s.cfg.Sup.(machineReloader); ok {
		if err := m.ReloadMachine(); err != nil {
			r.add("reload", "Relay and DuckDNS updated", levelWarn, s.redact(err.Error()))
		}
	}
	if err := s.cfg.Sup.ReloadCaddy(); err != nil {
		r.add("caddy_reload", "Caddy uses the new settings", levelWarn, s.redact(err.Error()))
	}
}

func (s *Server) caddyRunning() bool {
	if !s.cfg.Live || s.cfg.Sup == nil {
		return false
	}
	comps, _ := s.cfg.Sup.MachineStatus()
	return comps[supervisor.Caddy] == supervisor.Running
}

// networkGuide is the Ports page's guidance (spec §5.2): this computer's LAN address and
// gateway, the forwards, the DHCP reservation and router hints, and the firewall check.
// Everything stays on this computer.
func (s *Server) networkGuide(ctx context.Context, host store.HostConfig, ext int, r *StepResult) map[string]any {
	data := map[string]any{"never_forward": netcheck.NeverForward, "brand_hints": netcheck.BrandHints,
		"upnp_note": "Most routers refuse to open port 443 automatically; you will probably need the manual steps."}
	relayPort := 0
	if host.Relay.Enabled {
		relayPort = host.Relay.Port
	}
	if addrs, err := s.cfg.OS.LANAddresses(); err == nil && len(addrs) > 0 {
		lan := addrs[0]
		data["lan"] = lan
		data["forwards"] = netcheck.Forwards(lan.IP, host.Caddy.HTTPSPort, ext, relayPort)
		if lan.MAC != "" {
			data["dhcp_reservation"] = netcheck.DHCPReservationText(lan.IP, lan.MAC)
		}
	}
	if gw, guessed, ok := netcheck.Gateway(); ok {
		data["gateway"] = map[string]any{"address": gw.String(), "guessed": guessed, "admin_url": netcheck.RouterAdminURL(gw)}
	}
	rep, err := s.cfg.OS.Firewall(ctx, firewall.Params{Root: s.st.Root, CaddyPort: host.Caddy.HTTPSPort, RelayPort: relayPort})
	if err == nil {
		data["firewall"] = rep
		for _, f := range rep.Findings {
			level := levelOK
			if f.Severity == "warn" || f.Severity == "error" {
				level = levelWarn
			}
			r.add("firewall_"+f.ID, "Firewall", level, f.Text)
		}
	} else {
		r.add("firewall", "Firewall", levelWarn, "could not read the firewall: "+err.Error())
	}
	return data
}

// stepAutostart is "Start with this computer" (spec §1.1 step 9, §4.4).
func (s *Server) stepAutostart(ctx context.Context, ws *WizardState, _ Secrets) (StepResult, error) {
	var r StepResult
	if ws.check {
		on, mech, err := s.cfg.OS.AutostartStatus()
		switch {
		case err != nil:
			r.add("autostart", "Start with this computer", levelWarn, err.Error())
		case on:
			r.add("autostart", "Start with this computer", levelOK, "on ("+mech+")")
		default:
			r.add("autostart", "Start with this computer", levelOK, "off")
		}
		r.Data = map[string]any{"on": err == nil && on}
		return r.finish(), nil
	}
	s.setAutostart(boolOr(ws.Answers.Autostart, false), &r)
	return r.finish(), nil
}

// setAutostart turns autostart on (after copying this program into <root>/bin) or off. On
// Linux it also asks logind to keep the user's services running without a login.
func (s *Server) setAutostart(enable bool, r *StepResult) {
	defer s.forgetAutostart()
	host, err := s.st.LoadHost()
	if err != nil {
		r.addErr("autostart", "Start with this computer", err)
		return
	}
	if enable {
		exe, err := s.cfg.OS.CopySelf(s.st.Root)
		if err != nil {
			r.addErr("copy", "Copy of ikemen-host in the data folder", err)
			return
		}
		r.add("copy", "Copy of ikemen-host in the data folder", levelOK, exe)
		if err := s.cfg.OS.AutostartEnable(exe, []string{"--data", s.st.Root, "run", "--no-browser"}); err != nil {
			r.addErr("autostart", "Start with this computer", err)
			return
		}
		if runtime.GOOS == "linux" {
			if on, err := s.cfg.OS.LingerEnabled(); err == nil && on {
				r.add("linger", "Runs without a login", levelOK, "")
			} else if err := s.cfg.OS.EnableLinger(); err != nil {
				r.add("linger", "Runs without a login", levelWarn, "To keep the server running when you are logged out, run: loginctl enable-linger $USER")
			} else {
				r.add("linger", "Runs without a login", levelOK, "")
			}
		}
		host.Autostart = true
	} else {
		if err := s.cfg.OS.AutostartDisable(); err != nil {
			r.addErr("autostart", "Start with this computer", err)
			return
		}
		host.Autostart = false
	}
	if err := s.st.SaveHost(host); err != nil {
		r.addErr("autostart", "Start with this computer", err)
		return
	}
	on, mech, err := s.cfg.OS.AutostartStatus()
	switch {
	case err != nil:
		r.add("autostart", "Start with this computer", levelWarn, err.Error())
	case enable && !on:
		r.add("autostart", "Start with this computer", levelFail, "the autostart entry was not found afterwards")
	case enable:
		r.add("autostart", "Start with this computer", levelOK, "on ("+mech+"). The server is online only while this computer is on and awake.")
		if !s.cfg.Background {
			// A copy started in the background (autostart, run --background) has no window
			// to close: only the foreground copy needs this advice.
			r.add("autostart_now", "Until you log in again", levelWarn, autostartNowAdvice)
		}
	default:
		r.add("autostart", "Start with this computer", levelOK, "off")
	}
}
