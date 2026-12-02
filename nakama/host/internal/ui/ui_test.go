package ui

import (
	"context"
	"encoding/json"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/ui/uitest"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/web"
)

func get(t *testing.T, h http.Handler, method, p string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, p, nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

// webFiles returns every file of package web except Go sources.
func webFiles(t *testing.T) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := fs.WalkDir(web.FS, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || strings.HasSuffix(p, ".go") {
			return err
		}
		b, err := fs.ReadFile(web.FS, p)
		out[p] = string(b)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestEmbeddedFilesPresent(t *testing.T) {
	files := webFiles(t)
	for _, want := range []string{"index.html", "app.css", "favicon.svg", "js/main.js", "js/api.js", "js/dom.js", "js/ui.js", "js/wizard.js", "js/steps.js", "js/ranking.js", "js/regional.js", "js/dashboard.js"} {
		if _, ok := files[want]; !ok {
			t.Errorf("%s is not embedded", want)
		}
	}
	served := map[string]bool{}
	for _, f := range Files() {
		served[f] = true
	}
	for f := range files {
		if !served[f] {
			t.Errorf("%s is embedded but not served", f)
		}
	}
	// Every module a script imports and every file index.html names exists.
	imp := regexp.MustCompile(`(?m)^\s*import\s[^'"]*['"](\./[^'"]+)['"]`)
	for name, body := range files {
		if !strings.HasSuffix(name, ".js") {
			continue
		}
		for _, m := range imp.FindAllStringSubmatch(body, -1) {
			target := path.Join(path.Dir(name), m[1])
			if _, ok := files[target]; !ok {
				t.Errorf("%s imports %s, which is not embedded", name, target)
			}
		}
	}
	ref := regexp.MustCompile(`(?:src|href)="([^"#][^"]*)"`)
	for _, m := range ref.FindAllStringSubmatch(files["index.html"], -1) {
		if _, ok := files[m[1]]; !ok {
			t.Errorf("index.html names %s, which is not embedded", m[1])
		}
	}
}

func TestContentTypesAndHeaders(t *testing.T) {
	h := Handler()
	cases := map[string]string{
		"/":              "text/html; charset=utf-8",
		"/index.html":    "text/html; charset=utf-8",
		"/app.css":       "text/css; charset=utf-8",
		"/js/main.js":    "text/javascript; charset=utf-8",
		"/js/ranking.js": "text/javascript; charset=utf-8",
		"/favicon.svg":   "image/svg+xml",
	}
	for p, ct := range cases {
		w := get(t, h, http.MethodGet, p)
		if w.Code != http.StatusOK {
			t.Errorf("GET %s: %d", p, w.Code)
			continue
		}
		if got := w.Header().Get("Content-Type"); got != ct {
			t.Errorf("GET %s: Content-Type %q, want %q", p, got, ct)
		}
		for k, v := range map[string]string{
			"Content-Security-Policy": ContentSecurityPolicy, "X-Content-Type-Options": "nosniff",
			"Referrer-Policy": "no-referrer", "X-Frame-Options": "DENY", "Cache-Control": "no-cache",
		} {
			if got := w.Header().Get(k); got != v {
				t.Errorf("GET %s: %s %q, want %q", p, k, got, v)
			}
		}
		if w.Header().Get("ETag") == "" {
			t.Errorf("GET %s: no ETag", p)
		}
	}
	// The spec's CSP is kept (it is only made stricter).
	for _, part := range []string{"default-src 'self'", "frame-ancestors 'none'"} {
		if !strings.Contains(ContentSecurityPolicy, part) {
			t.Errorf("CSP lacks %q", part)
		}
	}
	for _, p := range []string{"/embed.go", "/js/", "/js", "/nope.js", "/../web/index.html", "/js/../embed.go", "/%2e%2e/etc/passwd"} {
		if w := get(t, h, http.MethodGet, p); w.Code != http.StatusNotFound {
			t.Errorf("GET %s: %d, want 404", p, w.Code)
		}
	}
	for _, m := range []string{http.MethodPost, http.MethodPut, http.MethodDelete} {
		w := get(t, h, m, "/")
		if w.Code != http.StatusMethodNotAllowed || w.Header().Get("Allow") != "GET, HEAD" {
			t.Errorf("%s /: %d %q", m, w.Code, w.Header().Get("Allow"))
		}
	}
	if w := get(t, h, http.MethodHead, "/app.css"); w.Code != http.StatusOK || w.Body.Len() != 0 {
		t.Errorf("HEAD: %d, %d bytes", w.Code, w.Body.Len())
	}
	// Revalidation answers 304.
	w := get(t, h, http.MethodGet, "/app.css")
	r := httptest.NewRequest(http.MethodGet, "/app.css", nil)
	r.Header.Set("If-None-Match", w.Header().Get("ETag"))
	w2 := httptest.NewRecorder()
	h.ServeHTTP(w2, r)
	if w2.Code != http.StatusNotModified {
		t.Errorf("If-None-Match: %d, want 304", w2.Code)
	}
}

// TestNoExternalURLs: the page works offline and loads nothing from the internet. The only
// absolute URLs allowed are the SVG namespace (an identifier, never fetched) and links to this
// computer (127.0.0.1).
func TestNoExternalURLs(t *testing.T) {
	url := regexp.MustCompile(`(?i)(?:[a-z][a-z0-9+.-]*:)?//([a-z0-9._-]+)`)
	allowed := map[string]bool{"www.w3.org": true, "127.0.0.1": true}
	for name, body := range webFiles(t) {
		for i, line := range strings.Split(body, "\n") {
			code := line
			if strings.HasSuffix(name, ".js") {
				// "// comment" lines start with a space after the slashes; a URL never does.
				code = regexp.MustCompile(`//\s.*$`).ReplaceAllString(code, "")
			}
			for _, m := range url.FindAllStringSubmatch(code, -1) {
				host := strings.ToLower(m[1])
				if !strings.Contains(host, ".") && host != "localhost" {
					continue // not a host ("a//b" in a regexp or a path)
				}
				if !allowed[host] {
					t.Errorf("%s:%d: external URL %q", name, i+1, m[0])
				}
			}
			if strings.HasSuffix(name, ".css") && (strings.Contains(code, "@import") || regexp.MustCompile(`url\(\s*['"]?(https?:|//)`).MatchString(code)) {
				t.Errorf("%s:%d: remote CSS resource", name, i+1)
			}
		}
	}
	// The SVG namespace appears only as the createElementNS argument and the svg file's xmlns.
	for name, body := range webFiles(t) {
		if strings.Contains(body, "www.w3.org") && name != "js/dom.js" && name != "favicon.svg" {
			t.Errorf("%s mentions www.w3.org", name)
		}
	}
}

// TestNoHTMLFromStrings is the static scan of §7.1 T5: the UI never turns strings into HTML or
// code, so server-supplied text can only ever be text.
func TestNoHTMLFromStrings(t *testing.T) {
	jsBad := []*regexp.Regexp{
		regexp.MustCompile(`\.innerHTML\b`), regexp.MustCompile(`\.outerHTML\b`), regexp.MustCompile(`insertAdjacentHTML`),
		regexp.MustCompile(`document\.write`), regexp.MustCompile(`\beval\s*\(`), regexp.MustCompile(`new\s+Function\b`),
		regexp.MustCompile(`setAttribute\(\s*['"]on`), regexp.MustCompile(`(?i)javascript:`), regexp.MustCompile(`srcdoc`),
		regexp.MustCompile(`createContextualFragment`), regexp.MustCompile(`DOMParser`), regexp.MustCompile(`setTimeout\(\s*['"\x60]`),
		regexp.MustCompile(`setAttribute\(\s*['"]style`), regexp.MustCompile(`\.cssText\b`), regexp.MustCompile(`localStorage|sessionStorage`),
	}
	htmlBad := []*regexp.Regexp{
		regexp.MustCompile(`(?i)<script(?:\s+type="module")?\s*>`), // inline script
		regexp.MustCompile(`(?i)\son[a-z]+\s*=`), regexp.MustCompile(`(?i)\sstyle\s*=`), regexp.MustCompile(`(?i)<style`),
	}
	fetchCalls := regexp.MustCompile(`\bfetch\(`)
	for name, body := range webFiles(t) {
		var bad []*regexp.Regexp
		switch {
		case strings.HasSuffix(name, ".js"):
			bad = jsBad
		case strings.HasSuffix(name, ".html"), strings.HasSuffix(name, ".svg"):
			bad = htmlBad
		}
		for i, line := range strings.Split(body, "\n") {
			for _, re := range bad {
				if re.MatchString(line) {
					t.Errorf("%s:%d: %s: %s", name, i+1, re, strings.TrimSpace(line))
				}
			}
		}
		// Only api.js talks to the server, so every request goes through its header logic.
		if strings.HasSuffix(name, ".js") && name != "js/api.js" && fetchCalls.MatchString(body) {
			t.Errorf("%s calls fetch directly; use api.js", name)
		}
	}
	api := webFiles(t)["js/api.js"]
	if n := strings.Count(api, "fetch("); n != 2 || strings.Count(api, "...BASE_HEADERS") != 2 || !strings.Contains(api, `'X-Ikemen-Host': '1'`) {
		t.Errorf("api.js: every fetch must send BASE_HEADERS with X-Ikemen-Host (fetch calls %d)", n)
	}
	if strings.Count(api, "credentials: 'same-origin'") != 2 {
		t.Error("api.js: every fetch must send same-origin credentials")
	}
	if strings.Contains(api, "EventSource") && !strings.Contains(api, "EventSource cannot send") {
		t.Error("api.js: EventSource cannot send X-Ikemen-Host")
	}
}

// TestUIEndpointsExist: every /api path the scripts use is part of the contract the fake (and
// so the real API) answers.
func TestUIEndpointsExist(t *testing.T) {
	known := uitest.Endpoints()
	lit := regexp.MustCompile(`['"\x60](/api/[a-z/-]*)`)
	placeholder := regexp.MustCompile(`\\\{[a-z]+\\\}`)
	matches := func(p string) bool {
		for _, e := range known {
			_, ep, _ := strings.Cut(e, " ")
			for _, alt := range expand(ep) {
				// A full path ("/api/wizard/start" for "/api/wizard/{step}"), or the literal
				// start of one that the script completes ("/api/servers/" + id + "/logs").
				re := regexp.MustCompile("^" + placeholder.ReplaceAllString(regexp.QuoteMeta(alt), "[^/]+") + "$")
				if re.MatchString(p) || strings.HasPrefix(alt, p) {
					return true
				}
			}
		}
		return false
	}
	n := 0
	for name, body := range webFiles(t) {
		for _, m := range lit.FindAllStringSubmatch(body, -1) {
			n++
			if !matches(m[1]) {
				t.Errorf("%s uses %s, which the API contract does not have", name, m[1])
			}
		}
	}
	if n < 30 {
		t.Errorf("found only %d API paths in the scripts", n)
	}
}

// expand turns "/api/x/a|b" into "/api/x/a" and "/api/x/b".
func expand(p string) []string {
	i := strings.LastIndex(p, "/")
	last := p[i+1:]
	if !strings.Contains(last, "|") {
		return []string{p}
	}
	var out []string
	for _, a := range strings.Split(last, "|") {
		out = append(out, p[:i+1]+a)
	}
	return out
}

func TestScriptsParse(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed; syntax not checked")
	}
	dir := t.TempDir()
	for name, body := range webFiles(t) {
		if !strings.HasSuffix(name, ".js") {
			continue
		}
		p := filepath.Join(dir, strings.ReplaceAll(name, "/", "_")+".mjs")
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command(node, "--check", p).CombinedOutput(); err != nil {
			t.Errorf("%s: %v\n%s", name, err, out)
		}
	}
}

func TestFakeAPI(t *testing.T) {
	f, err := uitest.New(uitest.Creator)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(uitest.Handler(f, Handler()))
	defer srv.Close()
	do := func(method, p string, hdr bool, body string) (int, map[string]any) {
		req, _ := http.NewRequest(method, srv.URL+p, strings.NewReader(body))
		if hdr {
			req.Header.Set("X-Ikemen-Host", "1")
		}
		req.Header.Set("Content-Type", "application/json")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var m map[string]any
		b, _ := io.ReadAll(res.Body)
		_ = json.Unmarshal(b, &m)
		return res.StatusCode, m
	}
	if code, _ := do("GET", "/api/state", false, ""); code != http.StatusForbidden {
		t.Errorf("no X-Ikemen-Host: %d, want 403", code)
	}
	code, st := do("GET", "/api/state", true, "")
	if code != 200 || st["servers"] == nil || st["keys"] == nil {
		t.Fatalf("state: %d %v", code, st)
	}
	code, d := do("GET", "/api/ranking/describe", true, "")
	if code != 200 || d["schema"] == nil || d["preset_order"] == nil {
		t.Errorf("describe: %d", code)
	}
	code, rep := do("POST", "/api/approve/check", true, `{"code":"IKH1-REP-x"}`)
	if code != 200 || rep["lines"] == nil || rep["name_only"] != true {
		t.Errorf("approve/check: %d %v", code, rep)
	}
	code, inv := do("POST", "/api/invites", true, `{"server":"mygame-us-west","region":"eu","label":"Europe","lock_region":true,"days":14}`)
	if code != 200 || !strings.HasPrefix(inv["code"].(string), "IKH1-INV-") {
		t.Errorf("invites: %d %v", code, inv)
	}
	if code, _ := do("POST", "/api/nope", true, "{}"); code != 404 {
		t.Errorf("unknown endpoint: %d", code)
	}
	// The UI is served next to the fake.
	res, err := http.Get(srv.URL + "/")
	if err != nil || res.StatusCode != 200 {
		t.Fatalf("GET /: %v", err)
	}
	res.Body.Close()
}

// TestDevServer serves the UI with the fake API for manual checks and screenshots:
//
//	IKEMEN_UI_DEV_ADDR=127.0.0.1:17381 IKEMEN_UI_DEV_SCENARIO=creator IKEMEN_UI_DEV_SECONDS=300 \
//	  go test -run TestDevServer -v ./nakama/host/internal/ui
func TestDevServer(t *testing.T) {
	addr := os.Getenv("IKEMEN_UI_DEV_ADDR")
	if addr == "" {
		t.Skip("set IKEMEN_UI_DEV_ADDR to serve the UI with the fake API")
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil || host != "127.0.0.1" {
		t.Fatalf("IKEMEN_UI_DEV_ADDR must be 127.0.0.1:<port>, got %q", addr)
	}
	if n, err := strconv.Atoi(port); err != nil || !devPortOK(n) {
		t.Fatalf("IKEMEN_UI_DEV_ADDR: port %s is not a test port (use 17380-17389)", port)
	}
	sc := uitest.Scenario(os.Getenv("IKEMEN_UI_DEV_SCENARIO"))
	if sc == "" {
		sc = uitest.FirstRun
	}
	f, err := uitest.New(sc)
	if err != nil {
		t.Fatal(err)
	}
	secs, _ := strconv.Atoi(os.Getenv("IKEMEN_UI_DEV_SECONDS"))
	if secs <= 0 {
		secs = 120
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	s := &http.Server{Handler: uitest.Handler(f, Handler()), ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = s.Serve(ln) }()
	t.Logf("serving %s scenario on http://%s/ for %d s", sc, addr, secs)
	time.Sleep(time.Duration(secs) * time.Second)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = s.Shutdown(ctx)
}

// devPortOK limits the dev server to the UI test ports, so it can never take a port a real
// server on this machine uses (7348-7362, 80, 443, 8080, 8443 and the like).
func devPortOK(n int) bool { return n >= 17380 && n <= 17389 }

func TestDevPortOK(t *testing.T) {
	for _, p := range []int{80, 443, 7348, 7350, 7351, 7360, 7380, 8080, 8443, 17379, 17390} {
		if devPortOK(p) {
			t.Errorf("port %d accepted", p)
		}
	}
	if !devPortOK(17381) {
		t.Error("17381 refused")
	}
}

// TestLinksAreChecked: the only places that set a link to something other than an internal
// "#/..." page are the three audited ones (a blob: download made in dom.js, the router's own
// http://<address>/ page after a strict pattern check, and the Nakama console on 127.0.0.1),
// and no script sets src, srcdoc, action or formaction from data.
func TestLinksAreChecked(t *testing.T) {
	hrefSet := regexp.MustCompile(`\.href\s*=[^=]`)
	allowed := map[string]int{"js/dom.js": 1, "js/steps.js": 1, "js/dashboard.js": 1}
	bad := regexp.MustCompile(`(?:\.(?:src|srcdoc|action|formAction)\s*=[^=])|setAttribute\(\s*['"](?:href|src|srcdoc|action|formaction|xlink:href)['"]|['"\[]\s*innerHTML\s*['"\]]`)
	for name, body := range webFiles(t) {
		if !strings.HasSuffix(name, ".js") {
			continue
		}
		if n := len(hrefSet.FindAllString(body, -1)); n != allowed[name] {
			t.Errorf("%s sets .href %d times, want %d (audit any new link)", name, n, allowed[name])
		}
		for i, line := range strings.Split(body, "\n") {
			if bad.MatchString(line) {
				t.Errorf("%s:%d: %s", name, i+1, strings.TrimSpace(line))
			}
		}
	}
	dom := webFiles(t)["js/dom.js"]
	for _, want := range []string{"k === 'href' && !String(v).startsWith('#')", "k === 'style'", "k.startsWith('on') && typeof v === 'function'"} {
		if !strings.Contains(dom, want) {
			t.Errorf("dom.js h() lost its %q guard", want)
		}
	}
	steps := webFiles(t)["js/steps.js"]
	if !strings.Contains(steps, `/^http:\/\/(\d{1,3}\.){3}\d{1,3}\/$|^http:\/\/\[[0-9a-f:]+\]\/$/i.test(url)`) {
		t.Error("steps.js routerLink lost its address check")
	}
	if !strings.Contains(webFiles(t)["js/dashboard.js"], "'http://127.0.0.1:' + Number(") {
		t.Error("dashboard.js: the console link must stay on 127.0.0.1 with a numeric port")
	}
}

// TestFakeWizardResume: the wizard state the API returns carries the last step done with Next
// ("step"), which the pages use to resume; a Check alone does not move it.
func TestFakeWizardResume(t *testing.T) {
	f, err := uitest.New(uitest.FirstRun)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(uitest.Handler(f, Handler()))
	defer srv.Close()
	post := func(p, body string) {
		req, _ := http.NewRequest(http.MethodPost, srv.URL+p, strings.NewReader(body))
		req.Header.Set("X-Ikemen-Host", "1")
		req.Header.Set("Content-Type", "application/json")
		res, err := http.DefaultClient.Do(req)
		if err != nil || res.StatusCode != 200 {
			t.Fatalf("POST %s: %v", p, err)
		}
		res.Body.Close()
	}
	step := func() any {
		req, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/state", nil)
		req.Header.Set("X-Ikemen-Host", "1")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var st struct {
			Wizard map[string]any `json:"wizard"`
		}
		if err := json.NewDecoder(res.Body).Decode(&st); err != nil {
			t.Fatal(err)
		}
		return st.Wizard["step"]
	}
	post("/api/wizard/computer", `{"flow":"creator","check":false,"data_dir":"/x"}`)
	if s := step(); s != "computer" {
		t.Errorf("after Next: step %v", s)
	}
	post("/api/wizard/programs", `{"flow":"creator","check":true}`)
	if s := step(); s != "computer" {
		t.Errorf("a Check moved the step to %v", s)
	}
}
