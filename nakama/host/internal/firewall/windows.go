package firewall

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf16"
)

// Windows Defender Firewall (spec §4.3). One PowerShell call reads the connection profiles, the
// firewall profiles and the inbound rules on our programs; PowerShell's enum names are the same
// in every Windows language. When PowerShell fails, the rules come from
// "netsh advfirewall firewall show rule name=all dir=in verbose", whose labels are English only
// on English Windows. The script writes UTF-8 (the console's code page would turn a non-ASCII
// user name in a path into "?") and rules' program paths with their %VARIABLES% expanded, as
// the filter compares them.

const psScript = `$ErrorActionPreference = 'SilentlyContinue'
$ProgressPreference = 'SilentlyContinue'
[Console]::OutputEncoding = New-Object System.Text.UTF8Encoding $false
$progs = @(%s)
$o = [ordered]@{}
$o.profiles = @(Get-NetConnectionProfile | ForEach-Object { [pscustomobject]@{ name = [string]$_.Name; interface = [string]$_.InterfaceAlias; category = [string]$_.NetworkCategory } })
$o.firewall = @(Get-NetFirewallProfile | ForEach-Object { [pscustomobject]@{ name = [string]$_.Name; enabled = [string]$_.Enabled } })
$o.rules = @(Get-NetFirewallApplicationFilter | Where-Object { $progs -contains [Environment]::ExpandEnvironmentVariables($_.Program) } | ForEach-Object { $f = $_; $_ | Get-NetFirewallRule | Where-Object { [string]$_.Direction -eq 'Inbound' } | ForEach-Object { [pscustomobject]@{ program = [Environment]::ExpandEnvironmentVariables($f.Program); name = [string]$_.DisplayName; enabled = [string]$_.Enabled; action = [string]$_.Action; profile = [string]$_.Profile } } })
$o | ConvertTo-Json -Compress -Depth 4`

// The Windows check's deadlines: the full PowerShell query, then each fallback (variables for
// the tests).
var (
	psTimeout = 60 * time.Second
	// Get-NetConnectionProfile alone took 23 s on a Windows on ARM VM whose NlaSvc was stopped.
	fallbackTimeout = 45 * time.Second
)

// Debugf, when set, receives why a Windows command of the check failed (the command's time,
// error and the start of its output). Nothing secret is in that output: profile names, firewall
// states and program paths. The osreaders tool sets it for CI.
var Debugf func(format string, args ...any)

func debugf(format string, args ...any) {
	if Debugf != nil {
		Debugf(format, args...)
	}
}

// clip returns at most n bytes of b, for a debug line.
func clip(b []byte, n int) string {
	if len(b) > n {
		return string(b[:n]) + "…"
	}
	return string(b)
}

// psQuote quotes s as a PowerShell single-quoted string. PowerShell also ends such a string at
// the typographic single quotes U+2018 to U+201B (a profile such as C:\Users\O’Brien), and reads
// any doubled quote character as that one character, so each of them is doubled too.
func psQuote(s string) string { return "'" + psQuoter.Replace(s) + "'" }

var psQuoter = strings.NewReplacer("'", "''", "\u2018", "\u2018\u2018", "\u2019", "\u2019\u2019",
	"\u201a", "\u201a\u201a", "\u201b", "\u201b\u201b")

// encodeCommand is PowerShell's -EncodedCommand form of a script: base64 of UTF-16LE. It
// avoids every quoting problem of passing a script on the command line.
func encodeCommand(script string) string {
	u := utf16.Encode([]rune(script))
	b := make([]byte, 2*len(u))
	for i, c := range u {
		binary.LittleEndian.PutUint16(b[2*i:], c)
	}
	return base64.StdEncoding.EncodeToString(b)
}

// psResult is the script's output. PowerShell writes a one-element array as an object in some
// versions, so every list is read with flexList.
type psResult struct {
	Profiles flexList[NetworkProfile] `json:"profiles"`
	Firewall flexList[struct {
		Name    string `json:"name"`
		Enabled string `json:"enabled"`
	}] `json:"firewall"`
	Rules flexList[struct {
		Program string `json:"program"`
		Name    string `json:"name"`
		Enabled string `json:"enabled"`
		Action  string `json:"action"`
		Profile string `json:"profile"`
	}] `json:"rules"`
}

// flexList reads a JSON array, a single object, or null.
type flexList[T any] []T

func (l *flexList[T]) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if len(b) == 0 || string(b) == "null" {
		*l = nil
		return nil
	}
	if b[0] == '[' {
		var v []T
		err := json.Unmarshal(b, &v)
		*l = v
		return err
	}
	var v T
	if err := json.Unmarshal(b, &v); err != nil {
		return err
	}
	*l = []T{v}
	return nil
}

// networkCategoryNames maps NetworkCategory numbers (older PowerShell writes enums as numbers)
// to names.
var networkCategoryNames = map[string]string{"0": "Public", "1": "Private", "2": "DomainAuthenticated"}

func (p *NetworkProfile) UnmarshalJSON(b []byte) error {
	var raw struct {
		Name      string          `json:"name"`
		Interface string          `json:"interface"`
		Category  json.RawMessage `json:"category"`
	}
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	cat := strings.Trim(strings.TrimSpace(string(raw.Category)), `"`)
	if n, ok := networkCategoryNames[cat]; ok {
		cat = n
	}
	*p = NetworkProfile{Name: raw.Name, Interface: raw.Interface, Category: cat}
	return nil
}

// parsePS reads the script's JSON output: the first JSON object in it. PowerShell may wrap it
// in its CLIXML stream ("#< CLIXML", then progress records as XML after the JSON) when output
// is redirected, so whatever follows the object is ignored.
func parsePS(out []byte) (psResult, error) {
	var r psResult
	out = bytes.TrimPrefix(bytes.TrimSpace(out), []byte("\xef\xbb\xbf"))
	i := bytes.IndexByte(out, '{')
	if i < 0 {
		return r, fmt.Errorf("no JSON in PowerShell's output")
	}
	err := json.NewDecoder(bytes.NewReader(out[i:])).Decode(&r)
	return r, err
}

// parseNetworkCategories reads the spec's plain form,
// Get-NetConnectionProfile | Select-Object -ExpandProperty NetworkCategory: one category a line.
func parseNetworkCategories(out []byte) []NetworkProfile {
	var ps []NetworkProfile
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		c := strings.TrimSpace(sc.Text())
		if n, ok := networkCategoryNames[c]; ok {
			c = n
		}
		switch c {
		case "Public", "Private", "DomainAuthenticated":
			ps = append(ps, NetworkProfile{Category: c})
		}
	}
	return ps
}

var netshField = regexp.MustCompile(`^([^:]+?):\s+(.*?)\s*$`)

// parseNetsh reads "netsh advfirewall firewall show rule name=all dir=in verbose" (English
// labels). Each rule starts with "Rule Name:", then a line of dashes, then its fields.
func parseNetsh(out []byte) []Rule {
	var rules []Rule
	var cur *Rule
	sc := bufio.NewScanner(bytes.NewReader(out))
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		line := strings.TrimRight(sc.Text(), "\r")
		m := netshField.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		label, value := strings.ToLower(strings.TrimSpace(m[1])), m[2]
		switch label {
		case "rule name":
			rules = append(rules, Rule{Name: value, Action: "unknown"})
			cur = &rules[len(rules)-1]
		case "enabled":
			if cur != nil {
				cur.Enabled = strings.EqualFold(value, "yes")
			}
		case "profiles":
			if cur != nil {
				cur.Profiles = value
			}
		case "program":
			if cur != nil {
				cur.Program = value
			}
		case "action":
			if cur != nil {
				cur.Action = normAction(value)
			}
		}
	}
	return rules
}

func normAction(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "allow", "bypass":
		return "allow"
	case "block":
		return "block"
	}
	return "unknown"
}

// expandWinEnv expands the %VARIABLE%s in a rule's program path (rules made through the
// "Allow an app" dialog or a policy may keep %USERPROFILE% and the like); an unknown variable
// stays as it is.
func expandWinEnv(s string, getenv func(string) string) string {
	if getenv == nil || !strings.Contains(s, "%") {
		return s
	}
	var b strings.Builder
	for {
		i := strings.IndexByte(s, '%')
		if i < 0 {
			break
		}
		j := strings.IndexByte(s[i+1:], '%')
		if j < 0 {
			break
		}
		name := s[i+1 : i+1+j]
		if v := getenv(name); name != "" && v != "" {
			b.WriteString(s[:i])
			b.WriteString(v)
			s = s[i+j+2:]
			continue
		}
		b.WriteString(s[:i+1])
		s = s[i+1:]
	}
	b.WriteString(s)
	return b.String()
}

// samePath compares Windows paths: case-insensitive, either slash, %LOCALAPPDATA%-style
// variables left as they are.
func samePath(a, b string) bool {
	norm := func(s string) string { return strings.ToLower(strings.ReplaceAll(strings.TrimSpace(s), "/", `\`)) }
	return norm(a) == norm(b)
}

// appliesTo reports whether a rule's profiles include category ("Any" or a list).
func appliesTo(profiles, category string) bool {
	p := strings.ToLower(profiles)
	if p == "" || p == "any" || p == "all" {
		return true
	}
	c := strings.ToLower(category)
	if c == "domainauthenticated" {
		c = "domain"
	}
	for _, f := range strings.FieldsFunc(p, func(r rune) bool { return r == ',' || r == ' ' }) {
		if f == c {
			return true
		}
	}
	return false
}

func checkWindows(ctx context.Context, p Params, e env) Report {
	r := Report{OS: "windows", Firewall: "windows-defender", Enabled: "unknown"}
	progs := programs(p, ".exe", winJoin)
	quoted := make([]string, len(progs))
	for i, pr := range progs {
		quoted[i] = psQuote(pr.Path)
	}
	var rules []Rule
	// Each command gets its own deadline: Get-NetFirewallApplicationFilter walks every rule
	// and can take half a minute on a slow PC (Windows on ARM), and a first query that ran out
	// the time must not leave the fallbacks none.
	pctx, cancel := context.WithTimeout(ctx, psTimeout)
	start := time.Now()
	out, err := e.run(pctx, "powershell", "-NoProfile", "-NonInteractive", "-EncodedCommand",
		encodeCommand(fmt.Sprintf(psScript, strings.Join(quoted, ", "))))
	cancel()
	res, perr := parsePS(out)
	if err != nil || perr != nil {
		debugf("firewall: the PowerShell query failed after %s: run error %v, parse error %v, output %q",
			time.Since(start).Round(time.Millisecond), err, perr, clip(out, 600))
	}
	if err == nil && perr == nil {
		r.NetworkProfiles = res.Profiles
		on, off := 0, 0
		for _, f := range res.Firewall {
			if strings.EqualFold(f.Enabled, "true") {
				on++
			} else if strings.EqualFold(f.Enabled, "false") {
				off++
			}
		}
		switch {
		case on > 0:
			r.Enabled = "yes"
		case off > 0:
			r.Enabled = "no"
		}
		for _, x := range res.Rules {
			rules = append(rules, Rule{Name: x.Name, Enabled: strings.EqualFold(x.Enabled, "true"), Action: normAction(x.Action), Profiles: x.Profile, Program: x.Program})
		}
	} else {
		// Fallback: the spec's plain profile query, and netsh for the rules.
		fctx, cancel := context.WithTimeout(ctx, fallbackTimeout)
		start := time.Now()
		if out, err := e.run(fctx, "powershell", "-NoProfile", "-NonInteractive", "-Command",
			"Get-NetConnectionProfile | Select-Object -ExpandProperty NetworkCategory"); err == nil {
			r.NetworkProfiles = parseNetworkCategories(out)
		} else {
			debugf("firewall: the network profile query failed after %s: %v, output %q",
				time.Since(start).Round(time.Millisecond), err, clip(out, 300))
		}
		cancel()
		nctx, cancel := context.WithTimeout(ctx, fallbackTimeout)
		out, nerr := e.run(nctx, "netsh", "advfirewall", "firewall", "show", "rule", "name=all", "dir=in", "verbose")
		cancel()
		if nerr != nil {
			r.Findings = append(r.Findings, Finding{ID: "unreadable", Severity: "warn",
				Text: "Could not read the Windows firewall rules. If players can't connect, check Windows Security > Firewall & network protection > Allow an app through firewall."})
		} else {
			rules = parseNetsh(out)
			for i := range rules {
				rules[i].Program = expandWinEnv(rules[i].Program, e.getenv)
			}
		}
	}

	if r.Enabled == "no" {
		r.Findings = append(r.Findings, Finding{ID: "firewall_off", Severity: "info", Text: "Windows Firewall is off, so it does not block the server."})
	}
	var public []string
	for _, np := range r.NetworkProfiles {
		if np.Category == "Public" {
			name := np.Name
			if name == "" {
				name = np.Interface
			}
			public = append(public, name)
		}
	}
	if len(public) > 0 && r.Enabled != "no" {
		r.Findings = append(r.Findings, Finding{ID: "network_public", Severity: "warn", Text: "Windows treats this network as Public, so it will block your server even if you click Allow for private networks. " +
			"Settings > Network & internet > " + strings.Join(public, ", ") + " > Private network."})
	}
	category := "Private"
	if len(public) > 0 {
		category = "Public"
	}

	needPrompt := false
	for i := range progs {
		pr := &progs[i]
		for _, rule := range rules {
			if samePath(rule.Program, pr.Path) {
				pr.Rules = append(pr.Rules, rule)
			}
		}
		blocked := slices.ContainsFunc(pr.Rules, func(x Rule) bool { return x.Enabled && x.Action == "block" && appliesTo(x.Profiles, category) })
		allowed := slices.ContainsFunc(pr.Rules, func(x Rule) bool { return x.Enabled && x.Action == "allow" && appliesTo(x.Profiles, category) })
		name := pr.Path[strings.LastIndexByte(pr.Path, '\\')+1:]
		fix := []string{
			fmt.Sprintf(`netsh advfirewall firewall delete rule name=all dir=in program="%s"`, pr.Path),
			fmt.Sprintf(`netsh advfirewall firewall add rule name="IKEMEN Server Host (%s)" dir=in action=allow program="%s" enable=yes profile=private`, name, pr.Path),
		}
		switch {
		case blocked:
			pr.State = "blocked"
			r.Findings = append(r.Findings, Finding{ID: "block_rule", Severity: "error", Text: fmt.Sprintf(
				"Windows Firewall blocks %s (%s), probably because Cancel was clicked when Windows asked. Allow it in Windows Security > Firewall & network protection > Allow an app through firewall, or run the commands below in an admin terminal.", name, pr.Purpose)})
			r.Commands = append(r.Commands, fix...)
		case allowed:
			pr.State = "allowed"
		case len(pr.Rules) > 0:
			// Windows does not ask again once a program has a rule, so it is blocked here.
			pr.State = "blocked"
			r.Findings = append(r.Findings, Finding{ID: "rule_other_profile", Severity: "warn", Text: fmt.Sprintf(
				"Windows Firewall allows %s only on other network types than this %s network. Allow it in Windows Security > Firewall & network protection > Allow an app through firewall, or run the commands below in an admin terminal.", name, strings.ToLower(category))})
			r.Commands = append(r.Commands, fix...)
		default:
			pr.State = "not_listed"
			needPrompt = true
		}
	}
	r.Programs = progs
	if needPrompt && r.Enabled != "no" {
		r.Findings = append(r.Findings, Finding{ID: "prompt", Severity: "info", Text: "Windows will ask whether caddy and ikemen-host may use the network. Tick the network type shown above and click Allow. " +
			"Windows will ask for an administrator's approval for this one time. If you click Cancel, Windows adds a block rule and will not ask again."})
	}
	return r
}
