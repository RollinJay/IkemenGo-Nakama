package api

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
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

	// HeaderName must be "1" on every POST, PUT and DELETE and on GET /api/events.
	HeaderName = "X-Ikemen-Host"
	// ProofHeader carries the second instance's proof that it read the control secret.
	ProofHeader = "X-Ikemen-Proof"

	maxSessions = 64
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
	sessions map[string]time.Time // session id -> last use
	nonces   map[string]time.Time // hand-off nonces already answered
	now      func() time.Time
}

// NewAuth makes the credentials of a UI listening on 127.0.0.1:port, with a fresh 32-byte
// control secret.
func NewAuth(port int) (*Auth, error) {
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return nil, err
	}
	return &Auth{port: port, secret: secret, tokens: map[string]time.Time{},
		sessions: map[string]time.Time{}, nonces: map[string]time.Time{}, now: time.Now}, nil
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

func (a *Auth) consumeLaunchToken(t string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	exp, ok := a.tokens[t]
	if !ok {
		return false
	}
	delete(a.tokens, t)
	return a.now().Before(exp)
}

func (a *Auth) newSession() string {
	id := randomHex(32)
	a.mu.Lock()
	defer a.mu.Unlock()
	a.gcLocked()
	if len(a.sessions) >= maxSessions { // drop the least recently used
		var oldID string
		var oldT time.Time
		for k, t := range a.sessions {
			if oldID == "" || t.Before(oldT) {
				oldID, oldT = k, t
			}
		}
		delete(a.sessions, oldID)
	}
	a.sessions[id] = a.now()
	return id
}

func (a *Auth) validSession(id string) bool {
	if id == "" {
		return false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	last, ok := a.sessions[id]
	if !ok {
		return false
	}
	now := a.now()
	if now.Sub(last) > SessionIdle {
		delete(a.sessions, id)
		return false
	}
	a.sessions[id] = now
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
	for k, last := range a.sessions {
		if now.Sub(last) > SessionIdle {
			delete(a.sessions, k)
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

// originOK is the cross-site request defence for unsafe methods and the event stream: the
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
// else, and the Origin (or Sec-Fetch-Site) plus X-Ikemen-Host check on unsafe methods and the
// event stream.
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
		c, err := r.Cookie(a.CookieName())
		if err != nil || !a.validSession(c.Value) {
			if strings.HasPrefix(r.URL.Path, "/api/") {
				writeError(w, &Error{Status: http.StatusUnauthorized, Code: "no_session",
					Detail: "open the app with: ikemen-host open"})
				return
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(http.StatusUnauthorized)
			io.WriteString(w, signInPage)
			return
		}
		unsafe := r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions
		if (unsafe || r.URL.Path == "/api/events") && !a.originOK(r) {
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

// launch swaps a one-time launch token for a fresh session cookie and sends the browser to /,
// so the token leaves the address bar at once and is useless afterwards.
func (a *Auth) launch(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, &Error{Status: http.StatusMethodNotAllowed, Code: "method"})
		return
	}
	t := r.URL.Query().Get("t")
	if len(t) != 64 || !a.consumeLaunchToken(t) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusUnauthorized)
		io.WriteString(w, expiredPage)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: a.CookieName(), Value: a.newSession(), Path: "/",
		HttpOnly: true, SameSite: http.SameSiteStrictMode})
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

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
