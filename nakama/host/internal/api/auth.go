package api

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/privfile"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/store"
)

// Auth timing and header names (spec §2.4.6).
const (
	LaunchTokenTTL = 60 * time.Second // a launch token is single use and valid this long
	SessionIdle    = 12 * time.Hour   // a session cookie ends after this long unused
	nonceTTL       = 5 * time.Minute  // hand-off nonces are remembered this long (no replay)

	// HeaderName must be "1" on every /api/ request.
	HeaderName = "X-Ikemen-Host"
	// SessionHeader carries the session's secret on every /api/ request. The page gets it in
	// the address fragment of /launch's answer and keeps it in sessionStorage, which belongs to
	// the UI's own origin (port), so a session cookie captured by another program listening
	// on 127.0.0.1 is useless without it.
	SessionHeader = "X-Ikemen-Session"
	// ProofHeader carries the second instance's proof that it read the control secret.
	ProofHeader = "X-Ikemen-Proof"

	maxSessions = 64
	usedTTL     = 10 * time.Minute // a used launch token is remembered this long (reuse alarm)
)

// The hand-off HMAC labels: the client proves it read run/supervisor.json, the supervisor
// proves the same back, and neither proof can be mistaken for the other.
const (
	clientLabel = "ikemen-host/handoff-client/v1\x00"
	serverLabel = "ikemen-host/handoff-server/v1\x00"
)

var (
	// ErrHandoff means the program on the UI port did not prove it knows the control secret:
	// it is not this data folder's supervisor (or the file is stale).
	ErrHandoff = errors.New("api: the program on the UI port is not this data folder's ikemen-host")
	// ErrNotRunning means no supervisor holds this data folder (no run/supervisor.json).
	ErrNotRunning = errors.New("api: no ikemen-host supervisor is running for this data folder")
)

// Auth holds the UI's credentials: the control secret that never leaves run/supervisor.json,
// the one-time launch tokens and the session cookies.
type Auth struct {
	port   int
	secret []byte

	mu       sync.Mutex
	tokens   map[string]time.Time // launch token -> expiry
	used     map[string]usedToken // launch tokens already swapped for a session
	sessions map[string]*session  // session id -> its secret and last use
	nonces   map[string]time.Time // hand-off nonces already answered
	now      func() time.Time
	warn     func(format string, args ...any)
}

// session is one signed-in page: the cookie names it, the header proves the page holds its
// secret.
type session struct {
	secret string
	last   time.Time
}

// usedToken remembers which session a launch token opened, so a second use of the token (a
// program that read it and raced the browser, or the browser after such a program) ends it.
type usedToken struct {
	session string
	at      time.Time
}

// NewAuth makes the credentials of a UI listening on 127.0.0.1:port, with a fresh 32-byte
// control secret.
func NewAuth(port int) (*Auth, error) {
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return nil, err
	}
	return &Auth{port: port, secret: secret, tokens: map[string]time.Time{}, used: map[string]usedToken{},
		sessions: map[string]*session{}, nonces: map[string]time.Time{}, now: time.Now,
		warn: func(string, ...any) {}}, nil
}

// Port is the UI port.
func (a *Auth) Port() int { return a.port }

// CookieName is the session cookie's name, ikh_<port>: cookies are not port-scoped, so the
// name keeps two data folders' UIs apart.
func (a *Auth) CookieName() string { return "ikh_" + strconv.Itoa(a.port) }

// Origin is the UI's own origin.
func (a *Auth) Origin() string { return "http://127.0.0.1:" + strconv.Itoa(a.port) }

func randomHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err) // crypto/rand does not fail on supported systems
	}
	return hex.EncodeToString(b)
}

// NewLaunchToken returns a one-time launch token (32 random bytes, valid LaunchTokenTTL).
func (a *Auth) NewLaunchToken() string {
	t := randomHex(32)
	a.mu.Lock()
	defer a.mu.Unlock()
	a.gcLocked()
	a.tokens[t] = a.now().Add(LaunchTokenTTL)
	return t
}

// LaunchURL is the address the browser opens: /launch with a fresh launch token.
func (a *Auth) LaunchURL() string { return a.Origin() + "/launch?t=" + a.NewLaunchToken() }

// SetWarn sets where Auth reports a launch token used twice (ikemen-host's log).
func (a *Auth) SetWarn(f func(format string, args ...any)) {
	if f != nil {
		a.mu.Lock()
		a.warn = f
		a.mu.Unlock()
	}
}

// launchResult is what a launch token is good for.
type launchResult int

const (
	launchBad    launchResult = iota // unknown or expired
	launchOK                         // first use: a new session
	launchReused                     // already used: the session it opened was ended
)

// useLaunchToken swaps a launch token for a new session (id and secret). A token presented a
// second time ends the session its first use opened: one of the two users was not the
// browser this program opened, and it cannot tell which.
func (a *Auth) useLaunchToken(t string) (launchResult, string, string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.gcLocked()
	if u, ok := a.used[t]; ok {
		delete(a.sessions, u.session)
		return launchReused, "", ""
	}
	exp, ok := a.tokens[t]
	if !ok {
		return launchBad, "", ""
	}
	delete(a.tokens, t)
	if !a.now().Before(exp) {
		return launchBad, "", ""
	}
	id, secret := a.newSessionLocked()
	a.used[t] = usedToken{session: id, at: a.now()}
	return launchOK, id, secret
}

// newSession opens a session and returns its id (the cookie) and secret (the header).
func (a *Auth) newSession() (id, secret string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.gcLocked()
	return a.newSessionLocked()
}

func (a *Auth) newSessionLocked() (string, string) {
	id, secret := randomHex(32), randomHex(32)
	if len(a.sessions) >= maxSessions { // drop the least recently used
		var oldID string
		var oldT time.Time
		for k, s := range a.sessions {
			if oldID == "" || s.last.Before(oldT) {
				oldID, oldT = k, s.last
			}
		}
		delete(a.sessions, oldID)
	}
	a.sessions[id] = &session{secret: secret, last: a.now()}
	return id, secret
}

// validSession reports whether id is a live session. With needSecret, the request must also
// carry the session's secret (every /api/ request); only a valid request counts as a use.
func (a *Auth) validSession(id, secret string, needSecret bool) bool {
	if id == "" {
		return false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	s, ok := a.sessions[id]
	if !ok {
		return false
	}
	now := a.now()
	if now.Sub(s.last) > SessionIdle {
		delete(a.sessions, id)
		return false
	}
	if needSecret && subtle.ConstantTimeCompare([]byte(secret), []byte(s.secret)) != 1 {
		return false
	}
	s.last = now
	return true
}

func (a *Auth) endSession(id string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.sessions, id)
}

func (a *Auth) gcLocked() {
	now := a.now()
	for k, exp := range a.tokens {
		if !now.Before(exp) {
			delete(a.tokens, k)
		}
	}
	for k, s := range a.sessions {
		if now.Sub(s.last) > SessionIdle {
			delete(a.sessions, k)
		}
	}
	for k, u := range a.used {
		if now.Sub(u.at) > usedTTL {
			delete(a.used, k)
		}
	}
	for k, t := range a.nonces {
		if now.Sub(t) > nonceTTL {
			delete(a.nonces, k)
		}
	}
}

func mac(secret []byte, label string, parts ...[]byte) []byte {
	m := hmac.New(sha256.New, secret)
	io.WriteString(m, label)
	for _, p := range parts {
		m.Write(p)
	}
	return m.Sum(nil)
}

// ClientProof is what a second ikemen-host sends with its nonce to show it read the control
// secret from run/supervisor.json.
func ClientProof(secret, nonce []byte) []byte { return mac(secret, clientLabel, nonce) }

// ServerProof is what the supervisor answers: HMAC(control secret, nonce || token).
func ServerProof(secret, nonce, token []byte) []byte { return mac(secret, serverLabel, nonce, token) }

// handoffAnswer is GET /api/launch's answer.
type handoffAnswer struct {
	Token string `json:"token"`
	MAC   string `json:"mac"`
}

// handoff answers GET /api/launch?nonce=: only a caller that proves it knows the control secret
// gets a launch token, and the answer proves the same back, so neither a program squatting on
// the port nor another local user learns anything usable.
func (a *Auth) handoff(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, &Error{Status: http.StatusMethodNotAllowed, Code: "method"})
		return
	}
	nonce, err := hex.DecodeString(r.URL.Query().Get("nonce"))
	if err != nil || len(nonce) != 16 {
		writeError(w, &Error{Status: http.StatusBadRequest, Code: "bad_nonce"})
		return
	}
	proof, err := hex.DecodeString(r.Header.Get(ProofHeader))
	if err != nil || !hmac.Equal(proof, ClientProof(a.secret, nonce)) {
		writeError(w, &Error{Status: http.StatusUnauthorized, Code: "bad_proof"})
		return
	}
	key := hex.EncodeToString(nonce)
	a.mu.Lock()
	a.gcLocked()
	_, seen := a.nonces[key]
	if !seen {
		a.nonces[key] = a.now()
	}
	a.mu.Unlock()
	if seen {
		writeError(w, &Error{Status: http.StatusUnauthorized, Code: "nonce_reused"})
		return
	}
	token := a.NewLaunchToken()
	tb, _ := hex.DecodeString(token)
	writeJSON(w, http.StatusOK, handoffAnswer{Token: token, MAC: hex.EncodeToString(ServerProof(a.secret, nonce, tb))})
}

// hostOK is the DNS-rebinding defence: the Host header must name the loopback UI itself.
func (a *Auth) hostOK(host string) bool {
	p := strconv.Itoa(a.port)
	h := strings.ToLower(host)
	return h == "127.0.0.1:"+p || h == "localhost:"+p
}

// originOK is the cross-site request defence for every /api/ request: the
// Origin must be the UI's own (127.0.0.1 or localhost), or, without an Origin, the browser must
// say the request is same-origin; and the custom header must be present (a form or an <img>
// cannot set it).
func (a *Auth) originOK(r *http.Request) bool {
	if r.Header.Get(HeaderName) != "1" {
		return false
	}
	p := strconv.Itoa(a.port)
	switch o := strings.ToLower(r.Header.Get("Origin")); o {
	case "http://127.0.0.1:" + p, "http://localhost:" + p:
		return true
	case "":
		return r.Header.Get("Sec-Fetch-Site") == "same-origin"
	}
	return false
}

// securityHeaders are on every response (spec §2.4.6).
func securityHeaders(h http.Header) {
	h.Set("Content-Security-Policy", "default-src 'self'; frame-ancestors 'none'")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Frame-Options", "DENY")
}

// Wrap puts the UI's checks in front of next: the security headers on every response, the
// Host check on every request, /launch and the hand-off, the session cookie on everything
// else, and on every /api/ request (GET included) the session's secret header plus the
// Origin (or Sec-Fetch-Site) and X-Ikemen-Host checks.
func (a *Auth) Wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		securityHeaders(w.Header())
		if !a.hostOK(r.Host) {
			writeError(w, &Error{Status: http.StatusForbidden, Code: "bad_host",
				Detail: "open the app at http://127.0.0.1:" + strconv.Itoa(a.port) + "/"})
			return
		}
		switch r.URL.Path {
		case "/launch":
			a.launch(w, r)
			return
		case "/api/launch":
			a.handoff(w, r)
			return
		}
		isAPI := strings.HasPrefix(r.URL.Path, "/api/")
		c, err := r.Cookie(a.CookieName())
		if err != nil || !a.validSession(c.Value, r.Header.Get(SessionHeader), isAPI) {
			if isAPI {
				writeError(w, &Error{Status: http.StatusUnauthorized, Code: "no_session",
					Detail: "open the app with: ikemen-host open"})
				return
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(http.StatusUnauthorized)
			io.WriteString(w, signInPage)
			return
		}
		if isAPI && !a.originOK(r) {
			writeError(w, &Error{Status: http.StatusForbidden, Code: "bad_origin"})
			return
		}
		if r.URL.Path == "/api/logout" && r.Method == http.MethodPost {
			a.endSession(c.Value)
			http.SetCookie(w, &http.Cookie{Name: a.CookieName(), Value: "", Path: "/", MaxAge: -1,
				HttpOnly: true, SameSite: http.SameSiteStrictMode})
			writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
			return
		}
		next.ServeHTTP(w, r)
	})
}

// launch swaps a one-time launch token for a fresh session: the cookie, and the session's
// secret in the address fragment of / (the page moves it into sessionStorage and clears the
// address). GET /launch?t= is the link printed in a terminal; POST /launch (form field t) is
// what the private launch file the browser opener writes sends, so the token never appears
// on a command line. Either way the token is useless afterwards, and a second use ends the
// session the first one opened.
func (a *Auth) launch(w http.ResponseWriter, r *http.Request) {
	var t string
	switch r.Method {
	case http.MethodGet:
		t = r.URL.Query().Get("t")
	case http.MethodPost:
		r.Body = http.MaxBytesReader(w, r.Body, 4096)
		t = r.PostFormValue("t")
	default:
		writeError(w, &Error{Status: http.StatusMethodNotAllowed, Code: "method"})
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	res, id, secret := launchBad, "", ""
	if len(t) == 64 {
		res, id, secret = a.useLaunchToken(t)
	}
	switch res {
	case launchBad:
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusUnauthorized)
		io.WriteString(w, expiredPage)
		return
	case launchReused:
		a.mu.Lock()
		warn := a.warn
		a.mu.Unlock()
		warn("a sign-in link was used twice; the page it signed in was signed out. If you did not open the link twice, another program on this computer may have read it: run ikemen-host open again")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusUnauthorized)
		io.WriteString(w, reusedPage)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: a.CookieName(), Value: id, Path: "/",
		HttpOnly: true, SameSite: http.SameSiteStrictMode})
	to := "/#s=" + secret
	if r.Method == http.MethodGet {
		http.Redirect(w, r, to, http.StatusSeeOther)
		return
	}
	// After a POST from the launch file (a file:// page, another site), a redirect would
	// still count as cross-site and the browser would hold back the Strict cookie; a refresh
	// from this page is a same-site navigation.
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	fmt.Fprintf(w, launchedPage, html.EscapeString(to), html.EscapeString(to))
}

// LaunchFile is the page the browser opener writes into the private run/ folder: it sends
// the launch token to /launch in a POST form, so the token is never on a command line.
func LaunchFile(origin, token string) []byte {
	return []byte(fmt.Sprintf(launchFilePage, html.EscapeString(origin+"/launch"), html.EscapeString(token)))
}

const launchFilePage = `<!doctype html><html lang="en"><head><meta charset="utf-8"><title>IKEMEN Server Host</title>
<meta name="referrer" content="no-referrer"></head>
<body><h1>IKEMEN Server Host</h1>
<form id="f" method="post" action="%s"><input type="hidden" name="t" value="%s">
<p>Opening IKEMEN Server Host&hellip; <button type="submit">Open it</button></p></form>
<script>document.getElementById('f').submit();</script>
</body></html>
`

const launchedPage = `<!doctype html><html lang="en"><head><meta charset="utf-8"><title>IKEMEN Server Host</title>
<meta http-equiv="refresh" content="0;url=%s"></head>
<body><h1>IKEMEN Server Host</h1><p><a href="%s">Continue</a></p></body></html>
`

const reusedPage = `<!doctype html><html lang="en"><head><meta charset="utf-8"><title>IKEMEN Server Host</title></head>
<body><h1>IKEMEN Server Host</h1><p>This link was already used, so the page it signed in was signed out for safety.
If you did not open the link twice, another program on this computer may have read it.
In a terminal, run <code>ikemen-host open</code>.</p></body></html>
`

const signInPage = `<!doctype html><html lang="en"><head><meta charset="utf-8"><title>IKEMEN Server Host</title></head>
<body><h1>IKEMEN Server Host</h1><p>This page needs a fresh sign-in link. In a terminal, run <code>ikemen-host open</code>.</p></body></html>
`

const expiredPage = `<!doctype html><html lang="en"><head><meta charset="utf-8"><title>IKEMEN Server Host</title></head>
<body><h1>IKEMEN Server Host</h1><p>This link was already used or has expired. In a terminal, run <code>ikemen-host open</code>.</p></body></html>
`

// SupervisorFile is run/supervisor.json (0600 in the private run/ folder): the supervisor's
// pid, its UI port and the control secret, which never leaves this file.
type SupervisorFile struct {
	V         int       `json:"v"`
	PID       int       `json:"pid"`
	Port      int       `json:"port"`
	Secret    string    `json:"secret"`
	StartedAt time.Time `json:"started_at"`
}

func supervisorFilePath(root string) string { return filepath.Join(root, "run", "supervisor.json") }

// WriteSupervisorFile writes run/supervisor.json for this process.
func (a *Auth) WriteSupervisorFile(st *store.Store) error {
	f := SupervisorFile{V: 1, PID: os.Getpid(), Port: a.port, Secret: hex.EncodeToString(a.secret),
		StartedAt: time.Now().UTC().Truncate(time.Second)}
	b, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	return privfile.Write(supervisorFilePath(st.Root), append(b, '\n'))
}

// RemoveSupervisorFile removes run/supervisor.json when this process wrote it.
func RemoveSupervisorFile(root string) {
	if f, err := ReadSupervisorFile(root); err == nil && f.PID == os.Getpid() {
		os.Remove(supervisorFilePath(root))
	}
}

// ReadSupervisorFile reads run/supervisor.json after checking that it is private.
func ReadSupervisorFile(root string) (SupervisorFile, error) {
	p := supervisorFilePath(root)
	if _, err := os.Stat(p); err != nil {
		return SupervisorFile{}, ErrNotRunning
	}
	if err := privfile.Verify(p); err != nil {
		return SupervisorFile{}, fmt.Errorf("api: %s: %w", p, err)
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return SupervisorFile{}, err
	}
	var f SupervisorFile
	if err := json.Unmarshal(b, &f); err != nil {
		return SupervisorFile{}, fmt.Errorf("api: %s: %w", p, err)
	}
	if f.Port < 1 || f.Port > 65535 || len(f.Secret) != 64 {
		return SupervisorFile{}, fmt.Errorf("api: %s is not valid", p)
	}
	return f, nil
}

// secretBytes decodes the control secret.
func (f SupervisorFile) secretBytes() ([]byte, error) {
	b, err := hex.DecodeString(f.Secret)
	if err != nil || len(b) != 32 {
		return nil, errors.New("api: bad control secret")
	}
	return b, nil
}
