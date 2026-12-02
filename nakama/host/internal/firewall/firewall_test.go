package firewall

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf16"
)

// fakeEnv answers commands from a table keyed by the command line (the -EncodedCommand script
// is keyed as "powershell <script>"); anything else fails like a missing program.
type fakeEnv struct {
	goos   string
	out    map[string]string
	fail   map[string]bool // commands that exit with an error (their output is still returned)
	tools  []string        // programs lookPath finds
	called []string
}

func (f *fakeEnv) env() env {
	return env{
		goos: f.goos,
		run: func(_ context.Context, name string, args ...string) ([]byte, error) {
			key := strings.Join(append([]string{name}, args...), " ")
			if i := slices.Index(args, "-EncodedCommand"); i >= 0 {
				key = "powershell <script>"
				f.called = append(f.called, "powershell "+decodeCommand(args[i+1]))
			} else {
				f.called = append(f.called, key)
			}
			out, ok := f.out[key]
			if !ok {
				return nil, exec.ErrNotFound
			}
			if f.fail[key] {
				return []byte(out), errors.New("exit status 1")
			}
			return []byte(out), nil
		},
		lookPath: func(name string) (string, error) {
			if slices.Contains(f.tools, name) {
				return "/usr/sbin/" + name, nil
			}
			return "", exec.ErrNotFound
		},
	}
}

func decodeCommand(s string) string {
	b, _ := base64.StdEncoding.DecodeString(s)
	u := make([]uint16, len(b)/2)
	for i := range u {
		u[i] = binary.LittleEndian.Uint16(b[2*i:])
	}
	return string(utf16.Decode(u))
}

func ids(r Report) []string {
	var out []string
	for _, f := range r.Findings {
		out = append(out, f.ID)
	}
	return out
}

const winRoot = `C:\Users\Example\AppData\Local\ikemen-host`

var winParams = Params{Root: winRoot, CaddyPort: 8443, RelayPort: 17360}

func psJSON(category, rules string) string {
	return `{"profiles":{"name":"HomeNet","interface":"Wi-Fi","category":"` + category + `"},` +
		`"firewall":[{"name":"Domain","enabled":"True"},{"name":"Private","enabled":"True"},{"name":"Public","enabled":"True"}],` +
		`"rules":` + rules + `}`
}

func TestWindowsPowerShell(t *testing.T) {
	caddy := winRoot + `\programs\caddy\caddy.exe`
	host := winRoot + `\bin\ikemen-host.exe`
	allowCaddy := `{"program":"` + strings.ReplaceAll(caddy, `\`, `\\`) + `","name":"caddy","enabled":"True","action":"Allow","profile":"Private"}`
	blockHost := `{"program":"` + strings.ReplaceAll(strings.ToUpper(host), `\`, `\\`) + `","name":"ikemen-host","enabled":"True","action":"Block","profile":"Any"}`
	allowHost := `{"program":"` + strings.ReplaceAll(host, `\`, `\\`) + `","name":"ikemen-host","enabled":"True","action":"Allow","profile":"Private, Public"}`
	allowBg := strings.Replace(allowHost, `ikemen-host.exe`, `ikemen-host-bg.exe`, 1)
	for _, c := range []struct {
		name     string
		out      string
		ids      []string
		states   []string // caddy, ikemen-host, ikemen-host-bg
		commands int
	}{
		{"no rules yet, private network", psJSON("Private", `[]`), []string{"prompt"}, []string{"not_listed", "not_listed", "not_listed"}, 0},
		{"allow rules", psJSON("Private", "["+allowCaddy+","+allowHost+","+allowBg+"]"), nil, []string{"allowed", "allowed", "allowed"}, 0},
		{"a block rule", psJSON("Private", "["+allowCaddy+","+blockHost+","+allowBg+"]"), []string{"block_rule"}, []string{"allowed", "blocked", "allowed"}, 2},
		{"public network", psJSON("Public", "["+allowCaddy+","+allowHost+","+allowBg+"]"), []string{"network_public", "rule_other_profile"}, []string{"blocked", "allowed", "allowed"}, 2},
		{"numeric category, one rule as an object", strings.Replace(psJSON("x", allowCaddy), `"x"`, `1`, 1), []string{"prompt"}, []string{"allowed", "not_listed", "not_listed"}, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := &fakeEnv{goos: "windows", out: map[string]string{"powershell <script>": "\ufeff" + c.out + "\r\n"}}
			r := check(context.Background(), winParams, f.env())
			if r.Firewall != "windows-defender" || r.Enabled != "yes" {
				t.Fatalf("report = %+v", r)
			}
			if got := ids(r); !slices.Equal(got, c.ids) {
				t.Fatalf("findings = %v, want %v", got, c.ids)
			}
			var states []string
			for _, p := range r.Programs {
				states = append(states, p.State)
			}
			if !slices.Equal(states, c.states) || len(r.Commands) != c.commands {
				t.Fatalf("states %v, commands %q", states, r.Commands)
			}
			if r.Programs[0].Path != caddy || r.Programs[1].Path != host {
				t.Fatalf("paths = %q, %q", r.Programs[0].Path, r.Programs[1].Path)
			}
			for _, cmd := range r.Commands {
				if !strings.HasPrefix(cmd, "netsh advfirewall firewall ") || !strings.Contains(cmd, `program="`+winRoot) {
					t.Fatalf("command %q", cmd)
				}
			}
			if !strings.Contains(f.called[0], `'`+caddy+`'`) {
				t.Fatalf("script does not name caddy's path: %s", f.called[0])
			}
		})
	}
}

func TestWindowsFirewallOff(t *testing.T) {
	out := strings.ReplaceAll(psJSON("Public", `[]`), `"True"`, `"False"`)
	f := &fakeEnv{goos: "windows", out: map[string]string{"powershell <script>": out}}
	r := check(context.Background(), winParams, f.env())
	if r.Enabled != "no" || !slices.Equal(ids(r), []string{"firewall_off"}) {
		t.Fatalf("report = %+v", r)
	}
}

// The script quotes paths for PowerShell: a quote in a user name stays inside the string.
func TestWindowsScriptQuoting(t *testing.T) {
	f := &fakeEnv{goos: "windows", out: map[string]string{"powershell <script>": psJSON("Private", `[]`)}}
	check(context.Background(), Params{Root: `C:\Users\O'Example\ikemen-host`, CaddyPort: 8443}, f.env())
	if !strings.Contains(f.called[0], `@('C:\Users\O''Example\ikemen-host\programs\caddy\caddy.exe')`) {
		t.Fatalf("script: %s", f.called[0])
	}
}

const netshOut = "\r\n" +
	"Rule Name:                            caddy.exe\r\n" +
	"----------------------------------------------------------------------\r\n" +
	"Enabled:                              Yes\r\n" +
	"Direction:                            In\r\n" +
	"Profiles:                             Private\r\n" +
	"Grouping:                             \r\n" +
	"LocalIP:                              Any\r\n" +
	"RemoteIP:                             Any\r\n" +
	"Protocol:                             TCP\r\n" +
	"LocalPort:                            Any\r\n" +
	"RemotePort:                           Any\r\n" +
	"Edge traversal:                       Defer to user\r\n" +
	"Program:                              " + winRoot + `\programs\caddy\caddy.exe` + "\r\n" +
	"InterfaceTypes:                       Any\r\n" +
	"Security:                             NotRequired\r\n" +
	"Rule source:                          Local Setting\r\n" +
	"Action:                               %s\r\n" +
	"\r\n" +
	"Rule Name:                            Core Networking - DNS (UDP-Out)\r\n" +
	"----------------------------------------------------------------------\r\n" +
	"Enabled:                              Yes\r\n" +
	"Profiles:                             Domain,Private,Public\r\n" +
	"Program:                              %SystemRoot%\\system32\\svchost.exe\r\n" +
	"Action:                               Allow\r\n" +
	"Ok.\r\n"

func TestParseNetsh(t *testing.T) {
	rules := parseNetsh([]byte(strings.Replace(netshOut, "%s", "Block", 1)))
	if len(rules) != 2 {
		t.Fatalf("rules = %+v", rules)
	}
	r := rules[0]
	if r.Name != "caddy.exe" || !r.Enabled || r.Action != "block" || r.Profiles != "Private" || !samePath(r.Program, winRoot+`\programs\caddy\caddy.exe`) {
		t.Fatalf("rule = %+v", r)
	}
	if rules[1].Program != `%SystemRoot%\system32\svchost.exe` || rules[1].Action != "allow" {
		t.Fatalf("rule = %+v", rules[1])
	}
}

// Without PowerShell, the rules come from netsh and the profile from the plain query.
func TestWindowsNetshFallback(t *testing.T) {
	const plain = "powershell -NoProfile -NonInteractive -Command Get-NetConnectionProfile | Select-Object -ExpandProperty NetworkCategory"
	for _, c := range []struct {
		category string
		action   string // of the caddy rule netsh lists; "" none
		netsh    bool
		ids      []string
		state    string
	}{
		{"Private", "Allow", true, nil, "allowed"},
		{"Private", "Block", true, []string{"block_rule"}, "blocked"},
		{"Public", "Allow", true, []string{"network_public", "rule_other_profile"}, "blocked"},
		{"Public", "", true, []string{"network_public", "prompt"}, "not_listed"},
		{"Public", "", false, []string{"unreadable", "network_public", "prompt"}, "not_listed"},
	} {
		out := map[string]string{
			"powershell <script>": "Get-NetConnectionProfile : not recognized",
			plain:                 c.category + "\r\n",
		}
		if c.netsh {
			text := "No rules match the specified criteria.\r\n"
			if c.action != "" {
				text = strings.Replace(netshOut, "%s", c.action, 1)
			}
			out["netsh advfirewall firewall show rule name=all dir=in verbose"] = text
		}
		f := &fakeEnv{goos: "windows", out: out, fail: map[string]bool{"powershell <script>": true}}
		r := check(context.Background(), Params{Root: winRoot, CaddyPort: 8443}, f.env())
		if got := ids(r); !slices.Equal(got, c.ids) || r.Programs[0].State != c.state || len(r.Programs) != 1 {
			t.Errorf("%s %q netsh %v: findings %v, programs %+v", c.category, c.action, c.netsh, got, r.Programs)
		}
	}
}

func TestParseNetworkCategories(t *testing.T) {
	got := parseNetworkCategories([]byte("Private\r\nPublic\r\n\r\n2\r\nsomething else\r\n"))
	want := []NetworkProfile{{Category: "Private"}, {Category: "Public"}, {Category: "DomainAuthenticated"}}
	if !slices.Equal(got, want) {
		t.Fatalf("got %+v", got)
	}
}

func TestMac(t *testing.T) {
	const sf = socketfilterfw
	caddy := "/Users/example/Library/Application Support/ikemen-host/programs/caddy/caddy"
	host := "/Users/example/Library/Application Support/ikemen-host/bin/ikemen-host"
	p := Params{Root: "/Users/example/Library/Application Support/ikemen-host", CaddyPort: 8443, RelayPort: 17360}
	for _, c := range []struct {
		name string
		out  map[string]string
		ids  []string
		cmds []string
	}{
		{"off", map[string]string{sf + " --getglobalstate": "Firewall is disabled. (State = 0)\n"}, []string{"local_network"}, nil},
		{"on, not listed yet", map[string]string{
			sf + " --getglobalstate":         "Firewall is enabled. (State = 1)\n",
			sf + " --getblockall":            "Firewall has block all state set to disabled.\n",
			sf + " --getappblocked " + caddy: "The application " + caddy + " is not part of the firewall\n",
			sf + " --getappblocked " + host:  "The application " + host + " is not part of the firewall\n",
		}, []string{"prompt", "local_network"}, nil},
		{"on, one blocked", map[string]string{
			sf + " --getglobalstate":         "Firewall is enabled. (State = 1)\n",
			sf + " --getblockall":            "Block all INCOMING connections: DISABLED\n",
			sf + " --getappblocked " + caddy: "The application " + caddy + " is permitted\n",
			sf + " --getappblocked " + host:  "The application " + host + " is blocked\n",
		}, []string{"app_blocked", "local_network"}, []string{"sudo " + sf + " --unblockapp '" + host + "'"}},
		{"block all", map[string]string{sf + " --getglobalstate": "Firewall is enabled. (State = 2)\n"}, []string{"block_all", "local_network"}, []string{"sudo " + sf + " --setblockall off"}},
		{"unreadable", map[string]string{}, []string{"unreadable", "local_network"}, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := &fakeEnv{goos: "darwin", out: c.out}
			r := check(context.Background(), p, f.env())
			if got := ids(r); !slices.Equal(got, c.ids) || !slices.Equal(r.Commands, c.cmds) {
				t.Fatalf("findings %v, commands %q", got, r.Commands)
			}
		})
	}
}

func TestLinux(t *testing.T) {
	p := Params{Root: "/home/example/.local/share/ikemen-host", CaddyPort: 8443, RelayPort: 17360}
	for _, c := range []struct {
		name     string
		f        fakeEnv
		firewall string
		enabled  string
		ids      []string
		cmds     []string
	}{
		{"ufw needs root", fakeEnv{tools: []string{"ufw"}, out: map[string]string{"/usr/sbin/ufw status": "ERROR: You need to be root to run this script\n"}, fail: map[string]bool{"/usr/sbin/ufw status": true}},
			"ufw", "unknown", []string{"unreadable"}, []string{"sudo ufw allow 8443/tcp", "sudo ufw allow 17360/udp"}},
		{"ufw inactive", fakeEnv{tools: []string{"ufw"}, out: map[string]string{"/usr/sbin/ufw status": "Status: inactive\n"}},
			"ufw", "no", nil, nil},
		{"ufw active, one port open", fakeEnv{tools: []string{"ufw"}, out: map[string]string{"/usr/sbin/ufw status": "Status: active\n\nTo                         Action      From\n--                         ------      ----\n" +
			"22/tcp                     ALLOW       Anywhere\n8443/tcp                   ALLOW       Anywhere\n17360/udp                  DENY        Anywhere\n8443/tcp (v6)              ALLOW       Anywhere (v6)\n"}},
			"ufw", "yes", []string{"ports_closed"}, []string{"sudo ufw allow 17360/udp"}},
		{"ufw active, all open", fakeEnv{tools: []string{"ufw"}, out: map[string]string{"/usr/sbin/ufw status": "Status: active\n\n8443                       ALLOW       Anywhere\n17360/udp                  ALLOW       Anywhere\n"}},
			"ufw", "yes", nil, nil},
		{"firewalld running", fakeEnv{tools: []string{"firewall-cmd"}, out: map[string]string{"/usr/sbin/firewall-cmd --state": "running\n", "/usr/sbin/firewall-cmd --list-ports": "17360/udp\n"}},
			"firewalld", "yes", []string{"ports_closed"}, []string{"sudo firewall-cmd --permanent --add-port=8443/tcp", "sudo firewall-cmd --reload"}},
		{"firewalld not running", fakeEnv{tools: []string{"firewall-cmd"}, out: map[string]string{"/usr/sbin/firewall-cmd --state": "not running\n"}, fail: map[string]bool{"/usr/sbin/firewall-cmd --state": true}},
			"firewalld", "no", nil, nil},
		{"neither", fakeEnv{}, "none", "unknown", []string{"no_firewall_tool"}, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			c.f.goos = "linux"
			r := check(context.Background(), p, c.f.env())
			if r.Firewall != c.firewall || r.Enabled != c.enabled || !slices.Equal(ids(r), c.ids) || !slices.Equal(r.Commands, c.cmds) {
				t.Fatalf("report = %+v", r)
			}
			for _, call := range c.f.called {
				if strings.Contains(call, "sudo") {
					t.Fatalf("ran %q", call)
				}
			}
		})
	}
}

func TestCheckInTestModeReadsNothing(t *testing.T) {
	t.Setenv("IKEMEN_HOST_TEST", "1")
	t.Setenv("IKEMEN_HOST_TEST_OS_READERS", "")
	r, err := Check(context.Background(), Params{Root: "/nonexistent", CaddyPort: 18443})
	if err != nil || r.Firewall != "unknown" || !slices.Equal(ids(r), []string{"test_mode"}) {
		t.Fatalf("report = %+v, err %v", r, err)
	}
	if s, err := SmartAppControl(); s != SACUnknown || err != nil {
		t.Fatalf("SmartAppControl = %s, %v", s, err)
	}
}

func TestSACFromValue(t *testing.T) {
	for _, c := range []struct {
		v     uint64
		found bool
		want  SACState
	}{{0, true, SACOff}, {1, true, SACOn}, {2, true, SACEvaluation}, {7, true, SACUnknown}, {0, false, SACNotPresent}} {
		if got := sacFromValue(c.v, c.found); got != c.want {
			t.Errorf("sacFromValue(%d, %v) = %s", c.v, c.found, got)
		}
	}
	if SACOff.Advice() != "" || !strings.Contains(SACOn.Advice(), "VPS") {
		t.Fatal("advice")
	}
}

func TestHelpers(t *testing.T) {
	if got := winJoin(`C:\data\`, "programs", "caddy"); got != `C:\data\programs\caddy` {
		t.Fatal(got)
	}
	if got := winJoin(`D:/x y`, "bin"); got != `D:\x y\bin` {
		t.Fatal(got)
	}
	for in, want := range map[string]string{"/usr/bin/x": "/usr/bin/x", "/a b/c": "'/a b/c'", "/it's": `'/it'\''s'`, "": "''"} {
		if got := shellQuote(in); got != want {
			t.Errorf("shellQuote(%q) = %s", in, got)
		}
	}
	for _, c := range []struct {
		profiles, category string
		want               bool
	}{{"Any", "Public", true}, {"Private", "Public", false}, {"Private, Public", "Public", true}, {"Domain,Private", "DomainAuthenticated", true}, {"", "Private", true}} {
		if got := appliesTo(c.profiles, c.category); got != c.want {
			t.Errorf("appliesTo(%q, %q) = %v", c.profiles, c.category, got)
		}
	}
}

func TestExpandWinEnv(t *testing.T) {
	getenv := func(k string) string {
		return map[string]string{"LOCALAPPDATA": `C:\Users\Example\AppData\Local`, "USERPROFILE": `C:\Users\Example`}[k]
	}
	for in, want := range map[string]string{
		`%LOCALAPPDATA%\ikemen-host\bin\ikemen-host.exe`: `C:\Users\Example\AppData\Local\ikemen-host\bin\ikemen-host.exe`,
		`%NOPE%\%USERPROFILE%\x`:                         `%NOPE%\C:\Users\Example\x`,
		`C:\plain\caddy.exe`:                             `C:\plain\caddy.exe`,
		`50%\x%`:                                         `50%\x%`,
		`%%`:                                             `%%`,
		`%USERPROFILE`:                                   `%USERPROFILE`,
	} {
		if got := expandWinEnv(in, getenv); got != want {
			t.Errorf("expandWinEnv(%q) = %q, want %q", in, got, want)
		}
	}
}

// A rule netsh lists with a %VARIABLE% in its program path counts for that program.
func TestWindowsNetshExpandsVariables(t *testing.T) {
	out := strings.Replace(netshOut, "%s", "Block", 1)
	out = strings.Replace(out, winRoot, `%LOCALAPPDATA%\ikemen-host`, 1)
	f := &fakeEnv{goos: "windows", out: map[string]string{
		"powershell <script>": "not available",
		"netsh advfirewall firewall show rule name=all dir=in verbose": out,
	}, fail: map[string]bool{"powershell <script>": true}}
	e := f.env()
	e.getenv = func(k string) string {
		if k == "LOCALAPPDATA" {
			return `C:\Users\Example\AppData\Local`
		}
		return ""
	}
	r := check(context.Background(), Params{Root: winRoot, CaddyPort: 8443}, e)
	if r.Programs[0].State != "blocked" || !slices.Contains(ids(r), "block_rule") {
		t.Fatalf("programs %+v, findings %v", r.Programs, ids(r))
	}
}

// The script writes UTF-8 and expands the rules' program paths, so a non-ASCII user name or a
// %VARIABLE% in a rule still matches.
func TestWindowsScriptOutput(t *testing.T) {
	f := &fakeEnv{goos: "windows", out: map[string]string{"powershell <script>": psJSON("Private", `[]`)}}
	check(context.Background(), winParams, f.env())
	for _, want := range []string{"[Console]::OutputEncoding = New-Object System.Text.UTF8Encoding $false", "program = [Environment]::ExpandEnvironmentVariables($f.Program)"} {
		if !strings.Contains(f.called[0], want) {
			t.Fatalf("script lacks %q:\n%s", want, f.called[0])
		}
	}
}

// parsePSSingleQuoted reads a PowerShell single-quoted string the way PowerShell's tokenizer
// does: U+0027 and U+2018 to U+201B all open and close it, and a quote character followed by
// another one stands for the second. It returns the value and the text after the string.
func parsePSSingleQuoted(s string) (val, rest string, ok bool) {
	isQ := func(r rune) bool { return r == '\'' || (r >= '\u2018' && r <= '\u201b') }
	rs := []rune(s)
	if len(rs) == 0 || !isQ(rs[0]) {
		return "", "", false
	}
	var b strings.Builder
	for i := 1; i < len(rs); i++ {
		if isQ(rs[i]) {
			if i+1 < len(rs) && isQ(rs[i+1]) {
				i++
				b.WriteRune(rs[i])
				continue
			}
			return b.String(), string(rs[i+1:]), true
		}
		b.WriteRune(rs[i])
	}
	return "", "", false
}

func TestPSQuoteTypographicQuotes(t *testing.T) {
	for _, in := range []string{
		`C:\Users\x\AppData\Local\ikemen-host\bin\ikemen-host.exe`,
		`C:\Users\O'Brien\bin\ikemen-host.exe`,
		"C:\\Users\\O\u2019Brien\\AppData\\Local\\ikemen-host\\bin\\ikemen-host.exe",
		"C:\\a\u2018b\u201ac\u201bd\\'\u2019\\x.exe",
		"\u2019; Remove-Item x; \u2019",
		"",
	} {
		got, rest, ok := parsePSSingleQuoted(psQuote(in) + ", 'next'")
		if !ok || got != in || rest != ", 'next'" {
			t.Errorf("psQuote(%q) = %s: read back %q, rest %q", in, psQuote(in), got, rest)
		}
	}
}

// TestRunningCopyChecked covers the wizard before autostart: the relay runs inside the
// downloaded ikemen-host, so Windows' block rule is on that path, not on <root>\bin.
func TestRunningCopyChecked(t *testing.T) {
	caddy := winRoot + `\programs\caddy\caddy.exe`
	dl := `C:\Users\Example\Downloads\ikemen-host\ikemen-host.exe`
	allowCaddy := `{"program":"` + strings.ReplaceAll(caddy, `\`, `\\`) + `","name":"caddy","enabled":"True","action":"Allow","profile":"Private"}`
	blockDL := `{"program":"` + strings.ReplaceAll(dl, `\`, `\\`) + `","name":"ikemen-host","enabled":"True","action":"Block","profile":"Any"}`
	f := &fakeEnv{goos: "windows", out: map[string]string{"powershell <script>": psJSON("Private", "["+allowCaddy+","+blockDL+"]")}}
	e := f.env()
	e.executable = func() string { return dl }
	r := check(context.Background(), winParams, e)
	if len(r.Programs) != 4 || r.Programs[3].Path != dl || r.Programs[3].State != "blocked" {
		t.Fatalf("programs = %+v", r.Programs)
	}
	if !strings.Contains(f.called[0], psQuote(dl)) {
		t.Fatalf("the script does not look for the running copy: %s", f.called[0])
	}
	if got := ids(r); !slices.Contains(got, "block_rule") {
		t.Fatalf("findings = %v", got)
	}
	found := false
	for _, c := range r.Commands {
		found = found || strings.Contains(c, `program="`+dl+`"`)
	}
	if !found {
		t.Fatalf("no fix for the running copy: %q", r.Commands)
	}

	// Running from bin (any letter case): no extra entry.
	e.executable = func() string { return strings.ToUpper(winRoot) + `\BIN\ikemen-host-bg.exe` }
	if r := check(context.Background(), winParams, e); len(r.Programs) != 3 {
		t.Fatalf("bin copy listed twice: %+v", r.Programs)
	}
	// Relay off: ikemen-host receives nothing, so it is not checked wherever it runs.
	e.executable = func() string { return dl }
	if r := check(context.Background(), Params{Root: winRoot, CaddyPort: 8443}, e); len(r.Programs) != 1 {
		t.Fatalf("relay off: %+v", r.Programs)
	}

	// macOS asks about the running copy too.
	const sf = socketfilterfw
	mdl := "/Users/example/Downloads/ikemen-host"
	mf := &fakeEnv{goos: "darwin", out: map[string]string{
		sf + " --getglobalstate":       "Firewall is enabled. (State = 1)\n",
		sf + " --getblockall":          "Block all INCOMING connections: DISABLED\n",
		sf + " --getappblocked " + mdl: "The application " + mdl + " is blocked\n",
	}}
	me := mf.env()
	me.executable = func() string { return mdl }
	mr := check(context.Background(), Params{Root: "/Users/example/Library/Application Support/ikemen-host", CaddyPort: 8443, RelayPort: 17360}, me)
	if !slices.Contains(mr.Commands, "sudo "+sf+" --unblockapp "+mdl) {
		t.Fatalf("mac commands = %q", mr.Commands)
	}
}

// TestWindowsSlowPowerShellLeavesFallbacksTime: a full query that runs out its time (Windows on
// ARM can take half a minute) must not leave the fallbacks a spent deadline.
func TestWindowsSlowPowerShellLeavesFallbacksTime(t *testing.T) {
	oldPS, oldFB := psTimeout, fallbackTimeout
	psTimeout, fallbackTimeout = 50*time.Millisecond, 5*time.Second
	t.Cleanup(func() { psTimeout, fallbackTimeout = oldPS, oldFB })
	const plain = "powershell -NoProfile -NonInteractive -Command Get-NetConnectionProfile | Select-Object -ExpandProperty NetworkCategory"
	f := &fakeEnv{goos: "windows", out: map[string]string{
		plain: "Private\r\n",
		"netsh advfirewall firewall show rule name=all dir=in verbose": "No rules match the specified criteria.\r\n",
	}}
	base := f.env()
	e := base
	e.run = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		if slices.Contains(args, "-EncodedCommand") {
			<-ctx.Done() // the full query hangs until its deadline
			return nil, ctx.Err()
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return base.run(ctx, name, args...)
	}
	r := check(context.Background(), Params{Root: winRoot, CaddyPort: 8443}, e)
	if len(r.NetworkProfiles) != 1 || r.NetworkProfiles[0].Category != "Private" {
		t.Fatalf("profiles %+v: the fallback had no time", r.NetworkProfiles)
	}
	if slices.Contains(ids(r), "unreadable") {
		t.Fatalf("netsh had no time: %v", ids(r))
	}
}

// TestParsePSCLIXML: PowerShell with redirected output can wrap the JSON in its CLIXML stream
// (seen on a Windows on ARM VM): "#< CLIXML", the JSON, then progress records as XML.
func TestParsePSCLIXML(t *testing.T) {
	out := "#< CLIXML\r\n" +
		`{"profiles":[{"name":"Network","interface":"Ethernet 5","category":"Public"}],"firewall":[{"name":"Domain","enabled":"True"},{"name":"Private","enabled":"True"},{"name":"Public","enabled":"True"}],"rules":[]}` +
		"\r\n<Objs Version=\"1.1.0.1\" xmlns=\"http://schemas.microsoft.com/powershell/2004/04\"><Obj S=\"progress\" RefId=\"0\"><TN RefId=\"0\"><T>System.Management.Automation.PSCustomObject</T></TN></Obj></Objs>\r\n"
	r, err := parsePS([]byte(out))
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Profiles) != 1 || r.Profiles[0].Category != "Public" || len(r.Firewall) != 3 {
		t.Fatalf("%+v", r)
	}
	if !strings.Contains(psScript, "$ProgressPreference = 'SilentlyContinue'") {
		t.Error("the script lets PowerShell write progress records")
	}
}
