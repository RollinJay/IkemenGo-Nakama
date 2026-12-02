package api

import (
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// webJS returns the web UI's scripts (nakama/host/web/js).
func webJS(t *testing.T) map[string]string {
	t.Helper()
	dir := filepath.Join("..", "..", "web", "js")
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, e := range ents {
		if strings.HasSuffix(e.Name(), ".js") {
			b, err := os.ReadFile(filepath.Join(dir, e.Name()))
			if err != nil {
				t.Fatal(err)
			}
			out[e.Name()] = string(b)
		}
	}
	if len(out) < 5 {
		t.Fatalf("found only %d scripts in %s", len(out), dir)
	}
	return out
}

// firstArg returns the text of a call's first argument (up to the first comma or closing
// parenthesis outside brackets and strings).
func firstArg(s string) string {
	depth := 0
	var quote byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case quote != 0:
			if c == '\\' {
				i++
			} else if c == quote {
				quote = 0
			}
		case c == '\'' || c == '"' || c == '`':
			quote = c
		case c == '(' || c == '[' || c == '{':
			depth++
		case c == ')' || c == ']' || c == '}':
			if depth == 0 {
				return s[:i]
			}
			depth--
		case c == ',' && depth == 0:
			return s[:i]
		}
	}
	return s
}

// splitPlus splits an expression on its top-level "+".
func splitPlus(s string) []string {
	var out []string
	depth, start := 0, 0
	var quote byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case quote != 0:
			if c == '\\' {
				i++
			} else if c == quote {
				quote = 0
			}
		case c == '\'' || c == '"' || c == '`':
			quote = c
		case c == '(' || c == '[' || c == '{':
			depth++
		case c == ')' || c == ']' || c == '}':
			depth--
		case c == '+' && depth == 0:
			out = append(out, strings.TrimSpace(s[start:i]))
			start = i + 1
		}
	}
	return append(out, strings.TrimSpace(s[start:]))
}

// jsPath turns a path expression into a request path: string literals stay, a query string
// (q(...), or a parenthesized suffix) is dropped, and any other expression is one path
// segment ("x").
func jsPath(expr string) string {
	var b strings.Builder
	for _, part := range splitPlus(expr) {
		switch {
		case len(part) >= 2 && (part[0] == '\'' || part[0] == '"') && part[len(part)-1] == part[0]:
			b.WriteString(part[1 : len(part)-1])
		case strings.HasPrefix(part, "q(") || strings.HasPrefix(part, "("):
		default:
			b.WriteString("x")
		}
	}
	p, _, _ := strings.Cut(b.String(), "?")
	return p
}

type jsCall struct{ file, method, path string }

func jsCalls(t *testing.T) []jsCall {
	call := regexp.MustCompile(`\bapi\.(get|post|put|del)\(`)
	methods := map[string]string{"get": "GET", "post": "POST", "put": "PUT", "del": "DELETE"}
	var out []jsCall
	for name, body := range webJS(t) {
		for _, m := range call.FindAllStringSubmatchIndex(body, -1) {
			arg := firstArg(body[m[1]:])
			out = append(out, jsCall{name, methods[body[m[2]:m[3]]], jsPath(arg)})
		}
		// The event stream is read with fetch (api.js).
		if strings.Contains(body, "fetch('/api/events'") {
			out = append(out, jsCall{name, "GET", "/api/events"})
		}
	}
	return out
}

// TestWebUICallsAreRouted reads every API call in the web UI's scripts and checks that the
// API routes it (method and path), so the UI and the API cannot drift apart unnoticed.
func TestWebUICallsAreRouted(t *testing.T) {
	e := newEnv(t, false)
	mux, ok := e.srv.mux(false).(*http.ServeMux)
	if !ok {
		t.Fatal("the API's handler is not a ServeMux")
	}
	// Answered by Auth in front of the mux.
	byAuth := map[string]bool{"POST /api/logout": true}
	calls := jsCalls(t)
	if len(calls) < 50 {
		t.Fatalf("found only %d API calls in the scripts", len(calls))
	}
	for _, c := range calls {
		if !strings.HasPrefix(c.path, "/api/") {
			t.Errorf("%s: %s %q is not an API path", c.file, c.method, c.path)
			continue
		}
		if byAuth[c.method+" "+c.path] {
			continue
		}
		req := httptest.NewRequest(c.method, "http://127.0.0.1"+c.path, nil)
		_, pattern := mux.Handler(req)
		if pattern == "" || pattern == "/api/" || !strings.HasPrefix(pattern, c.method+" ") {
			t.Errorf("%s: %s %s is not routed by the API (pattern %q)", c.file, c.method, c.path, pattern)
		}
	}
}

// TestWebUIUsesHostCodeRoutes: the Regional hosts page calls every host code and requests
// route (the contract test above checks the other direction: every call is routed).
func TestWebUIUsesHostCodeRoutes(t *testing.T) {
	have := map[string]bool{}
	for _, c := range jsCalls(t) {
		have[c.method+" "+c.path] = true
	}
	for _, want := range []string{
		"POST /api/hostcodes", "GET /api/hostcodes", "DELETE /api/hostcodes/x",
		"GET /api/requests", "POST /api/requests/x/check", "POST /api/requests/x/accept", "POST /api/requests/x/decline",
	} {
		if !have[want] {
			t.Errorf("no script calls %s", want)
		}
	}
}

// TestWebUIFlowsMatchAPI checks that the UI's wizard flows have exactly the API's steps, in
// order (wizard.js FLOWS against FlowSteps).
func TestWebUIFlowsMatchAPI(t *testing.T) {
	src := webJS(t)["wizard.js"]
	stepID := regexp.MustCompile(`\{ id: '([a-z]+)'`)
	for flow, want := range FlowSteps {
		i := strings.Index(src, "\n  "+flow+": {")
		if i < 0 {
			t.Errorf("wizard.js has no flow %q", flow)
			continue
		}
		block := src[i+1:]
		if j := strings.Index(block, "\n  },"); j >= 0 {
			block = block[:j]
		}
		var got []string
		for _, m := range stepID.FindAllStringSubmatch(block, -1) {
			got = append(got, m[1])
		}
		if !slices.Equal(got, want) {
			t.Errorf("flow %s: the UI has %v, the API %v", flow, got, want)
		}
	}
}

func TestJSPath(t *testing.T) {
	for in, want := range map[string]string{
		`'/api/servers/' + seg(v.id) + '/' + act`:                                        "/api/servers/x/x",
		`'/api/ranking/describe' + (serverID ? '?server=' + encodeURIComponent(s) : '')`: "/api/ranking/describe",
		`'/api/ports' + q({ server: serverID })`:                                         "/api/ports",
		`'/api/state'`:                                                                   "/api/state",
	} {
		if got := jsPath(in); got != want {
			t.Errorf("jsPath(%s) = %q, want %q", in, got, want)
		}
	}
}

// TestCheckChangesNothing: a step posted with "check": true saves no answer, no token, no
// host setting and does not move wizard.json's step (the UI's Check button).
func TestCheckChangesNothing(t *testing.T) {
	e := newEnv(t, false)
	if r := e.step("computer", map[string]any{"flow": "creator", "check": false}); !r.OK {
		t.Fatalf("computer: %+v", r.Checks)
	}
	hostBefore, _ := os.ReadFile(e.st.Path("host.json"))
	wizBefore, _ := os.ReadFile(e.st.Path("wizard.json"))
	r := e.step("public", map[string]any{"flow": "creator", "check": true, "token": "abcdefgh-1234-5678",
		"public": map[string]any{"kind": "duckdns", "name": "mygame"}})
	if !r.OK {
		t.Fatalf("public check: %+v", r.Checks)
	}
	if _, err := e.st.DuckDNSToken(); err == nil {
		t.Error("a check stored the DuckDNS token")
	}
	e.step("ports", map[string]any{"flow": "creator", "check": true, "relay": false, "ports": map[string]any{"caddy_https": 18999}})
	hostAfter, _ := os.ReadFile(e.st.Path("host.json"))
	wizAfter, _ := os.ReadFile(e.st.Path("wizard.json"))
	if string(hostBefore) != string(hostAfter) {
		t.Errorf("a check changed host.json")
	}
	if string(wizBefore) != string(wizAfter) {
		t.Errorf("a check changed wizard.json")
	}
	var ws WizardState
	json.Unmarshal(wizAfter, &ws)
	if ws.Step != "computer" {
		t.Errorf("step = %q, want computer", ws.Step)
	}
}

// TestUIPortChecked: the Settings card and the wizard's ports step refuse a UI port below
// 1024 or one another program uses, and save nothing then.
func TestUIPortChecked(t *testing.T) {
	e := newEnv(t, false)
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	taken := busy.Addr().(*net.TCPAddr).Port
	for _, p := range []int{80, 70000, taken} {
		if code, _ := e.do("POST", "/api/settings", map[string]any{"ui_port": p}); code != http.StatusBadRequest {
			t.Errorf("settings ui_port %d: %d, want 400", p, code)
		}
		r := e.step("ports", map[string]any{"flow": "creator", "ports": map[string]any{"ui": p}})
		if r.OK {
			t.Errorf("ports step accepted ui port %d", p)
		}
	}
	host, err := e.st.LoadHost()
	if err != nil {
		t.Fatal(err)
	}
	if host.UIPort == 80 || host.UIPort == 70000 || host.UIPort == taken {
		t.Errorf("a refused UI port was saved: %d", host.UIPort)
	}
}

func TestNewerVersion(t *testing.T) {
	for _, c := range []struct {
		tag, cur string
		want     bool
	}{
		{"v1.2.0", "v1.1.9", true}, {"v1.2.0", "v1.2.0", false}, {"v1.2.0", "1.10.0", false},
		{"v2.0.0", "dev", true}, {"nightly", "v1.0.0", false}, {"v1.0.1", "v1.0.0-rc1", true},
	} {
		if got := newerVersion(c.tag, c.cur); got != c.want {
			t.Errorf("newerVersion(%s, %s) = %v", c.tag, c.cur, got)
		}
	}
}
