package api

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/privfile"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/store"
)

const testPort = 17389

// authed is a handler behind Auth that answers 200 "ok".
func authed(t *testing.T) (*Auth, http.Handler) {
	t.Helper()
	a, err := NewAuth(testPort)
	if err != nil {
		t.Fatal(err)
	}
	return a, a.Wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("ok")) }))
}

func req(method, path string, hdr map[string]string) *http.Request {
	r := httptest.NewRequest(method, "http://127.0.0.1:"+strconv.Itoa(testPort)+path, nil)
	for k, v := range hdr {
		if k == "Host" {
			r.Host = v
			continue
		}
		r.Header.Set(k, v)
	}
	return r
}

func serve(h http.Handler, r *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

// login swaps a launch token for a session cookie and the session's secret.
func login(t *testing.T, a *Auth, h http.Handler) (sid, secret string) {
	t.Helper()
	w := serve(h, req("GET", "/launch?t="+a.NewLaunchToken(), nil))
	loc := w.Header().Get("Location")
	if w.Code != http.StatusSeeOther || !strings.HasPrefix(loc, "/#s=") || len(loc) != len("/#s=")+64 {
		t.Fatalf("launch: %d %v", w.Code, w.Header())
	}
	return sessionCookie(t, a, w), strings.TrimPrefix(loc, "/#s=")
}

func sessionCookie(t *testing.T, a *Auth, w *httptest.ResponseRecorder) string {
	t.Helper()
	for _, c := range w.Result().Cookies() {
		if c.Name == a.CookieName() {
			if !c.HttpOnly || c.SameSite != http.SameSiteStrictMode || c.Path != "/" {
				t.Fatalf("cookie flags: %+v", c)
			}
			return c.Value
		}
	}
	t.Fatal("no session cookie")
	return ""
}

// apiHeaders are the headers api.js sends with every request.
func apiHeaders(a *Auth, sid, secret string) map[string]string {
	return map[string]string{"Cookie": a.CookieName() + "=" + sid, SessionHeader: secret, "Origin": a.Origin(), HeaderName: "1"}
}

func TestAuthChecks(t *testing.T) {
	a, h := authed(t)
	origin := a.Origin()
	sid, secret := login(t, a, h)
	cookie := a.CookieName() + "=" + sid
	good := apiHeaders(a, sid, secret)
	_ = origin
	with := func(m map[string]string, k, v string) map[string]string {
		n := map[string]string{}
		for kk, vv := range m {
			n[kk] = vv
		}
		if v == "" {
			delete(n, k)
		} else {
			n[k] = v
		}
		return n
	}
	cases := []struct {
		name   string
		method string
		path   string
		hdr    map[string]string
		want   int
	}{
		{"no cookie, API", "GET", "/api/state", nil, 401},
		{"no cookie, page", "GET", "/", nil, 401},
		{"bad cookie", "GET", "/api/state", map[string]string{"Cookie": a.CookieName() + "=00"}, 401},
		{"cookie of another port", "GET", "/api/state", map[string]string{"Cookie": "ikh_7380=" + sid}, 401},
		{"wrong Host (DNS rebinding)", "GET", "/api/state", with(good, "Host", "evil.example:17389"), 403},
		{"wrong Host port", "GET", "/api/state", with(good, "Host", "127.0.0.1:7380"), 403},
		{"localhost Host", "GET", "/api/state", with(good, "Host", "localhost:17389"), 200},
		{"GET ok", "GET", "/api/state", good, 200},
		{"page with the cookie only", "GET", "/", map[string]string{"Cookie": cookie}, 200},
		// A cookie alone (captured by another program on 127.0.0.1) opens nothing.
		{"GET with the cookie only", "GET", "/api/state", map[string]string{"Cookie": cookie}, 401},
		{"POST with a forged Origin but no secret", "POST", "/api/servers/x/console-password", with(good, SessionHeader, ""), 401},
		{"wrong secret", "GET", "/api/state", with(good, SessionHeader, strings.Repeat("0", 64)), 401},
		{"secret of another length", "GET", "/api/state", with(good, SessionHeader, secret[:63]), 401},
		// Every API GET needs the header and an own Origin (or Sec-Fetch-Site: same-origin):
		// an <img> on another local page cannot reach /api/fs/list.
		{"GET without X-Ikemen-Host", "GET", "/api/fs/list", with(good, HeaderName, ""), 403},
		{"GET from another local port", "GET", "/api/fs/list", with(good, "Origin", "http://127.0.0.1:8000"), 403},
		{"GET without Origin, same-site", "GET", "/api/fs/list", with(with(good, "Origin", ""), "Sec-Fetch-Site", "same-site"), 403},
		{"GET without Origin, same-origin fetch", "GET", "/api/state", with(with(good, "Origin", ""), "Sec-Fetch-Site", "same-origin"), 200},
		{"POST ok", "POST", "/api/publish", good, 200},
		{"POST localhost origin", "POST", "/api/publish", with(good, "Origin", "http://localhost:17389"), 200},
		{"POST without Origin", "POST", "/api/publish", with(good, "Origin", ""), 403},
		{"POST without Origin, same-origin fetch", "POST", "/api/publish", with(with(good, "Origin", ""), "Sec-Fetch-Site", "same-origin"), 200},
		{"POST without Origin, same-site fetch", "POST", "/api/publish", with(with(good, "Origin", ""), "Sec-Fetch-Site", "same-site"), 403},
		{"POST from another local port", "POST", "/api/publish", with(good, "Origin", "http://127.0.0.1:8000"), 403},
		{"POST from a web site", "POST", "/api/publish", with(good, "Origin", "https://example.org"), 403},
		{"POST without X-Ikemen-Host", "POST", "/api/publish", with(good, HeaderName, ""), 403},
		{"DELETE without X-Ikemen-Host", "DELETE", "/api/invites/x", with(good, HeaderName, ""), 403},
		{"events without Origin", "GET", "/api/events", with(good, "Origin", ""), 403},
		{"events without header", "GET", "/api/events", with(good, HeaderName, ""), 403},
		{"events ok", "GET", "/api/events", good, 200},
		{"hand-off without proof", "GET", "/api/launch?nonce=00112233445566778899aabbccddeeff", nil, 401},
		{"hand-off bad nonce", "GET", "/api/launch?nonce=zz", nil, 400},
	}
	for _, c := range cases {
		w := serve(h, req(c.method, c.path, c.hdr))
		if w.Code != c.want {
			t.Errorf("%s: %d, want %d (%s)", c.name, w.Code, c.want, w.Body.String())
		}
		if w.Header().Get("Content-Security-Policy") != "default-src 'self'; frame-ancestors 'none'" ||
			w.Header().Get("X-Content-Type-Options") != "nosniff" || w.Header().Get("Referrer-Policy") != "no-referrer" {
			t.Errorf("%s: security headers missing: %v", c.name, w.Header())
		}
	}
}

func TestLaunchTokenSingleUseAndExpiry(t *testing.T) {
	a, h := authed(t)
	now := time.Now()
	a.now = func() time.Time { return now }
	var warned []string
	a.SetWarn(func(f string, args ...any) { warned = append(warned, f) })
	tok := a.NewLaunchToken()
	w := serve(h, req("GET", "/launch?t="+tok, nil))
	if w.Code != http.StatusSeeOther {
		t.Fatalf("first use: %d", w.Code)
	}
	sid := sessionCookie(t, a, w)
	full := apiHeaders(a, sid, strings.TrimPrefix(w.Header().Get("Location"), "/#s="))
	if w := serve(h, req("GET", "/api/state", full)); w.Code != 200 {
		t.Fatalf("the new session: %d", w.Code)
	}
	// A second use (someone raced the browser with a token read from a command line) is
	// refused, ends the session the first use opened, and is reported.
	if w := serve(h, req("GET", "/launch?t="+tok, nil)); w.Code != http.StatusUnauthorized || !strings.Contains(w.Body.String(), "already used") {
		t.Fatalf("reuse: %d", w.Code)
	}
	if w := serve(h, req("GET", "/api/state", full)); w.Code != 401 {
		t.Fatalf("the first session after a reuse: %d", w.Code)
	}
	if len(warned) != 1 {
		t.Fatalf("reuse warnings: %q", warned)
	}
	old := a.NewLaunchToken()
	now = now.Add(LaunchTokenTTL + time.Second)
	if w := serve(h, req("GET", "/launch?t="+old, nil)); w.Code != http.StatusUnauthorized {
		t.Fatalf("expired token: %d", w.Code)
	}
	if w := serve(h, req("GET", "/launch?t=", nil)); w.Code != http.StatusUnauthorized {
		t.Fatalf("empty token: %d", w.Code)
	}
	if w := serve(h, req("PUT", "/launch?t="+a.NewLaunchToken(), nil)); w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("PUT /launch: %d", w.Code)
	}
	// POST takes the token from the form only, not from the address.
	if w := serve(h, req("POST", "/launch?t="+a.NewLaunchToken(), nil)); w.Code != http.StatusUnauthorized {
		t.Fatalf("POST /launch with the token in the address: %d", w.Code)
	}
}

// The launch file the browser opener writes POSTs the token; the answer signs the page in
// with a same-site refresh to /#s=<secret>.
func TestLaunchFilePost(t *testing.T) {
	a, h := authed(t)
	tok := a.NewLaunchToken()
	page := string(LaunchFile(a.Origin(), tok))
	if !strings.Contains(page, `method="post" action="`+a.Origin()+`/launch"`) || !strings.Contains(page, `value="`+tok+`"`) {
		t.Fatalf("launch file: %s", page)
	}
	r := httptest.NewRequest("POST", a.Origin()+"/launch", strings.NewReader("t="+tok))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("Origin", "null") // a file:// page
	w := serve(h, r)
	if w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("POST /launch: %d %v", w.Code, w.Header())
	}
	sid := sessionCookie(t, a, w)
	m := regexp.MustCompile(`content="0;url=/#s=([0-9a-f]{64})"`).FindStringSubmatch(w.Body.String())
	if m == nil {
		t.Fatalf("no refresh to the page: %s", w.Body.String())
	}
	if w := serve(h, req("GET", "/api/state", apiHeaders(a, sid, m[1]))); w.Code != 200 {
		t.Fatalf("session from the launch file: %d", w.Code)
	}
}

func TestSessionIdleExpiryAndLogout(t *testing.T) {
	a, h := authed(t)
	now := time.Now()
	a.now = func() time.Time { return now }
	sid, secret := login(t, a, h)
	ck := apiHeaders(a, sid, secret)
	now = now.Add(11 * time.Hour)
	if w := serve(h, req("GET", "/api/state", ck)); w.Code != 200 {
		t.Fatalf("within 12 h: %d", w.Code)
	}
	now = now.Add(11 * time.Hour) // 11 h after the last use: still fine
	if w := serve(h, req("GET", "/api/state", ck)); w.Code != 200 {
		t.Fatalf("idle 11 h: %d", w.Code)
	}
	now = now.Add(SessionIdle + time.Minute)
	if w := serve(h, req("GET", "/api/state", ck)); w.Code != 401 {
		t.Fatalf("idle more than 12 h: %d", w.Code)
	}
	sid, secret = login(t, a, h)
	full := apiHeaders(a, sid, secret)
	if w := serve(h, req("POST", "/api/logout", full)); w.Code != 200 {
		t.Fatalf("logout: %d", w.Code)
	}
	if w := serve(h, req("GET", "/api/state", full)); w.Code != 401 {
		t.Fatalf("after logout: %d", w.Code)
	}
}

// supervisorRoot writes run/supervisor.json for a against a fresh data folder.
func supervisorRoot(t *testing.T, a *Auth) string {
	t.Helper()
	t.Setenv("IKEMEN_HOST_TEST", "1")
	st, err := store.Open(filepath.Join(t.TempDir(), "data"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if err := a.WriteSupervisorFile(st); err != nil {
		t.Fatal(err)
	}
	if err := privfile.Verify(filepath.Join(st.Root, "run", "supervisor.json")); err != nil {
		t.Fatalf("supervisor.json is not private: %v", err)
	}
	return st.Root
}

// listenOn serves h on a loopback port and returns the port.
func listenOn(t *testing.T, h http.Handler) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: h}
	go srv.Serve(l)
	t.Cleanup(func() { srv.Close() })
	return l.Addr().(*net.TCPAddr).Port
}

func TestHandoff(t *testing.T) {
	// The real supervisor on a loopback port.
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	a, err := NewAuth(port)
	if err != nil {
		t.Fatal(err)
	}
	h := a.Wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("ok")) }))
	srv := &http.Server{Handler: h}
	go srv.Serve(l)
	t.Cleanup(func() { srv.Close() })
	root := supervisorRoot(t, a)
	gotPort, token, err := Handoff(context.Background(), root)
	if err != nil || gotPort != port || len(token) != 64 {
		t.Fatalf("hand-off: %d %q %v", gotPort, token, err)
	}
	// The token opens a session once.
	c, err := Dial(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := c.Raw(context.Background(), "POST", "/x", "", nil)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("a dialled client's POST: %v %v", resp, err)
	}
	resp.Body.Close()

	// A program squatting on the port answers with a token but cannot prove the secret: the
	// second instance refuses it.
	squatter := listenOn(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(handoffAnswer{Token: strings.Repeat("ab", 32), MAC: strings.Repeat("cd", 32)})
	}))
	f, _ := ReadSupervisorFile(root)
	f.Port = squatter
	b, _ := json.Marshal(f)
	if err := privfile.Write(filepath.Join(root, "run", "supervisor.json"), b); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Handoff(context.Background(), root); !errors.Is(err, ErrHandoff) {
		t.Fatalf("squatter accepted: %v", err)
	}
	// A squatter that replays a real answer for another nonce is refused too.
	nonce := make([]byte, 16)
	tok := make([]byte, 32)
	secret, _ := f.secretBytes()
	replay := listenOn(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(handoffAnswer{Token: hex.EncodeToString(tok), MAC: hex.EncodeToString(ServerProof(secret, nonce, tok))})
	}))
	f.Port = replay
	b, _ = json.Marshal(f)
	privfile.Write(filepath.Join(root, "run", "supervisor.json"), b)
	if _, _, err := Handoff(context.Background(), root); !errors.Is(err, ErrHandoff) {
		t.Fatalf("replayed answer accepted: %v", err)
	}
	// No supervisor.json: not running.
	os.Remove(filepath.Join(root, "run", "supervisor.json"))
	if _, _, err := Handoff(context.Background(), root); !errors.Is(err, ErrNotRunning) {
		t.Fatalf("missing file: %v", err)
	}
}

func TestHandoffNonceSingleUse(t *testing.T) {
	a, h := authed(t)
	nonce := make([]byte, 16)
	nonce[0] = 7
	proof := hex.EncodeToString(ClientProof(a.secret, nonce))
	r := func() int {
		return serve(h, req("GET", "/api/launch?nonce="+hex.EncodeToString(nonce), map[string]string{ProofHeader: proof})).Code
	}
	if c := r(); c != 200 {
		t.Fatalf("first: %d", c)
	}
	if c := r(); c != 401 {
		t.Fatalf("replayed nonce: %d", c)
	}
	// A proof made with another secret is refused.
	other, _ := NewAuth(testPort)
	nonce[0] = 8
	bad := hex.EncodeToString(ClientProof(other.secret, nonce))
	if c := serve(h, req("GET", "/api/launch?nonce="+hex.EncodeToString(nonce), map[string]string{ProofHeader: bad})).Code; c != 401 {
		t.Fatalf("wrong secret: %d", c)
	}
}

func TestRemoveSupervisorFileOnlyOwn(t *testing.T) {
	a, _ := authed(t)
	root := supervisorRoot(t, a)
	f, _ := ReadSupervisorFile(root)
	f.PID = os.Getpid() + 1
	b, _ := json.Marshal(f)
	privfile.Write(filepath.Join(root, "run", "supervisor.json"), b)
	RemoveSupervisorFile(root)
	if _, err := os.Stat(filepath.Join(root, "run", "supervisor.json")); err != nil {
		t.Fatal("another process's supervisor.json was removed")
	}
}

// The folder picker never makes Windows open a network or device path (an NTLM login to the
// host it names).
func TestLocalDrivePath(t *testing.T) {
	for p, want := range map[string]bool{
		`C:\Users\x`: true, `d:/games`: true, `C:\`: true,
		`\\attacker.example\s`: false, `\\?\C:\x`: false, `\\.\PhysicalDrive0`: false, `\??\C:\x`: false,
		`//attacker/s`: false, `C:x`: false, `1:\x`: false, `\Users`: false,
	} {
		if got := localDrivePath(p, "windows"); got != want {
			t.Errorf("%q: %v, want %v", p, got, want)
		}
	}
	if !localDrivePath("/home/x", "linux") {
		t.Error("linux path refused")
	}
}
