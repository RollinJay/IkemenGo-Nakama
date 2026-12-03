package ui

import (
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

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
	storage := jsBad[len(jsBad)-1]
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
				// The one exception: api.js keeps the session's secret in sessionStorage
				// (per origin, so per UI port), under its own key.
				if re == storage && name == "js/api.js" && !strings.Contains(line, "localStorage") &&
					(strings.Contains(line, "sessionStorage.setItem(SESSION_KEY,") || strings.Contains(line, "sessionStorage.getItem(SESSION_KEY)") || strings.HasPrefix(strings.TrimSpace(line), "//")) {
					continue
				}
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
	if n := strings.Count(api, "fetch("); n != 2 || strings.Count(api, "baseHeaders()") != 3 || !strings.Contains(api, `'X-Ikemen-Host': '1'`) ||
		!strings.Contains(api, `'X-Ikemen-Session': sessionSecret`) {
		t.Errorf("api.js: every fetch must send baseHeaders() with X-Ikemen-Host and X-Ikemen-Session (fetch calls %d)", n)
	}
	// The session secret lives in sessionStorage (this origin, this port), never in a cookie
	// or localStorage, and leaves the address bar at once.
	if !strings.Contains(api, "sessionStorage.setItem(SESSION_KEY") || strings.Contains(api, "localStorage") ||
		!strings.Contains(api, "history.replaceState(") {
		t.Error("api.js: the session secret must move from #s= into sessionStorage and leave the address")
	}
	if strings.Count(api, "credentials: 'same-origin'") != 2 {
		t.Error("api.js: every fetch must send same-origin credentials")
	}
	if strings.Contains(api, "EventSource") && !strings.Contains(api, "EventSource cannot send") {
		t.Error("api.js: EventSource cannot send X-Ikemen-Host")
	}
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
