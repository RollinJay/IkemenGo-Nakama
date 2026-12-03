// Package inbox is the creator's join service for host codes: the only part of ikemen-host that
// the internet reaches (through Caddy, which proxies /.well-known/ikemen/join/* of the creator's
// site to it). A regional host's app fetches the invite minted for its host code, sends its
// reply as a request, and polls the request's status:
//
//	GET  /.well-known/ikemen/join/v1/invite        header Ikemen-Host-Code → 200 {"invite":"IKH1-INV-…"}
//	POST /.well-known/ikemen/join/v1/request       header Ikemen-Host-Code, body {"reply":"IKH1-REP-…"}
//	                                               → 202 {"request_id":"<32 hex>","status":"pending"}
//	GET  /.well-known/ikemen/join/v1/status/{id}   → 200 {"status":"pending|approved|declined|expired","reason":"…"}
//
// Every answer is JSON with Cache-Control: no-store; errors are {"error":"<plain sentence>"}.
// The server listens on 127.0.0.1 only; it serves those three routes and answers 404 to
// everything else. Host codes travel only in the Ikemen-Host-Code header, are compared in
// constant time (creator.findCode) and never logged. Rate limits, a body limit, timeouts and a
// concurrency cap bound what one address or everyone together can do.
package inbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/creator"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/store"
)

// Paths and the header.
const (
	Prefix     = "/.well-known/ikemen/join/v1/"
	PathInvite = Prefix + "invite"
	PathReq    = Prefix + "request"
	PathStatus = Prefix + "status/" // + request id
	// CaddyPath is what Caddy proxies to the join service.
	CaddyPath  = "/.well-known/ikemen/join/*"
	HeaderCode = "Ikemen-Host-Code"
)

// Limits (spec host codes §3).
const (
	MaxBody          = 64 << 10
	MaxHeaderBytes   = 8 << 10
	MaxConcurrent    = 32
	PerIPRequests    = 30 // requests per address
	PerIPWindow      = 10 * time.Minute
	PerIPWrongCodes  = 10 // wrong host codes per address
	GlobalWrongCodes = 300
	WrongCodeWindow  = time.Hour
	// maxTracked bounds the addresses the limiter remembers; beyond it new addresses are
	// refused until old windows end.
	maxTracked = 20000
)

// The answers' sentences (plain words: a host reads them in its app).
const (
	msgBadCode   = "This host code is not right. Check it with the game's creator."
	msgTooMany   = "Too many tries from your address. Please wait a while and try again."
	msgBusy      = "The creator's server is busy. Please try again in a minute."
	msgNotFound  = "Not found."
	msgTooLarge  = "The request is too large."
	msgBadBody   = `The request must be JSON like {"reply":"IKH1-REP-…"}.`
	msgFull      = "The creator has too many requests waiting. Please try again later."
	msgCantServe = "The game's creator cannot hand out invites right now. Please tell them."
	msgFailed    = "Something went wrong on the creator's side. Please try again later."
	msgNoRequest = "There is no such request."
)

// Options configure the join service.
type Options struct {
	// Addr is the listen address; it must be a loopback address. Empty: 127.0.0.1 and
	// host.json's inbox_port.
	Addr string
	// Logf receives one line per event, never a host code or a whole reply.
	Logf func(format string, args ...any)
	// OnRequest is called after a request was stored (the UI refreshes its badge).
	OnRequest func(creator.HostRequest)
	// Now is the limiter's clock (tests).
	Now func() time.Time
}

func (o *Options) defaults() {
	if o.Logf == nil {
		o.Logf = func(string, ...any) {}
	}
	if o.OnRequest == nil {
		o.OnRequest = func(creator.HostRequest) {}
	}
	if o.Now == nil {
		o.Now = time.Now
	}
}

// Handler is the join service's HTTP handler.
type Handler struct {
	st   *store.Store
	o    Options
	sem  chan struct{}
	lim  *limiter
	reID *regexp.Regexp
}

// NewHandler returns the join service over the creator files of st.
func NewHandler(st *store.Store, o Options) *Handler {
	o.defaults()
	return &Handler{st: st, o: o, sem: make(chan struct{}, MaxConcurrent), lim: newLimiter(), reID: regexp.MustCompile(`^[0-9a-f]{32}$`)}
}

type errorBody struct {
	Error string `json:"error"`
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	b, err := json.Marshal(v)
	if err != nil {
		code, b = http.StatusInternalServerError, []byte(`{"error":"`+msgFailed+`"}`)
	}
	h := w.Header()
	h.Set("Content-Type", "application/json; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(code)
	w.Write(append(b, '\n'))
}

func fail(w http.ResponseWriter, code int, msg string) { writeJSON(w, code, errorBody{msg}) }

// ClientIP is the requester's address: the last X-Forwarded-For entry (the one Caddy adds;
// only Caddy and local programs reach the loopback listener), else the connection's.
func ClientIP(r *http.Request) string {
	if xff := r.Header.Values("X-Forwarded-For"); len(xff) > 0 {
		parts := strings.Split(xff[len(xff)-1], ",")
		if a, err := netip.ParseAddr(strings.TrimSpace(parts[len(parts)-1])); err == nil {
			return a.Unmap().String()
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	if a, err := netip.ParseAddr(host); err == nil {
		return a.Unmap().String()
	}
	return host
}

// LimitKey is the key the limits count an address under: the address itself for IPv4, its
// /64 network for IPv6 (one home connection gets a whole /64).
func LimitKey(ip string) string {
	a, err := netip.ParseAddr(ip)
	if err != nil || !a.Is6() {
		return ip
	}
	p, err := a.Prefix(64)
	if err != nil {
		return ip
	}
	return p.String()
}

// ServeHTTP routes the three paths; everything else is 404.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	select {
	case h.sem <- struct{}{}:
		defer func() { <-h.sem }()
	default:
		fail(w, http.StatusServiceUnavailable, msgBusy)
		return
	}
	path := r.URL.Path
	var route func(http.ResponseWriter, *http.Request, string)
	switch {
	case path == PathInvite && r.Method == http.MethodGet:
		route = h.invite
	case path == PathReq && r.Method == http.MethodPost:
		route = h.request
	case strings.HasPrefix(path, PathStatus) && r.Method == http.MethodGet && h.reID.MatchString(path[len(PathStatus):]):
		route = h.status
	default:
		fail(w, http.StatusNotFound, msgNotFound)
		return
	}
	ip := LimitKey(ClientIP(r))
	if !h.lim.allow(ip, h.o.Now()) {
		fail(w, http.StatusTooManyRequests, msgTooMany)
		return
	}
	route(w, r, ip)
}

// codeErr answers a host code problem. Unknown codes (and no open code at all) get one
// generic message and count as wrong; a code that exists gets its reason.
func (h *Handler) codeErr(w http.ResponseWriter, ip string, err error) {
	switch {
	case errors.Is(err, creator.ErrNoHostCode):
		h.lim.wrong(ip, h.o.Now())
		fail(w, http.StatusForbidden, msgBadCode)
	case errors.Is(err, creator.ErrHostCodeCancelled):
		fail(w, http.StatusForbidden, "This host code was cancelled by the game's creator.")
	case errors.Is(err, creator.ErrHostCodeExpired):
		fail(w, http.StatusForbidden, "This host code has expired. Ask the game's creator for a new one.")
	case errors.Is(err, creator.ErrHostCodeUsedUp):
		fail(w, http.StatusForbidden, "This host code has been used up. Ask the game's creator for a new one.")
	default:
		h.o.Logf("host codes: %v", err)
		fail(w, http.StatusServiceUnavailable, msgCantServe)
	}
}

// code returns the request's host code header, or answers (429 or 403) and returns false.
func (h *Handler) code(w http.ResponseWriter, r *http.Request, ip string) (string, bool) {
	if !h.lim.mayTryCode(ip, h.o.Now()) {
		fail(w, http.StatusTooManyRequests, msgTooMany)
		return "", false
	}
	code := r.Header.Get(HeaderCode)
	if code == "" || len(code) > 64 {
		h.codeErr(w, ip, creator.ErrNoHostCode)
		return "", false
	}
	n, err := creator.OpenHostCodes(h.st)
	if err != nil {
		h.codeErr(w, ip, err)
		return "", false
	}
	if n == 0 {
		h.codeErr(w, ip, creator.ErrNoHostCode)
		return "", false
	}
	return code, true
}

func (h *Handler) invite(w http.ResponseWriter, r *http.Request, ip string) {
	code, ok := h.code(w, r, ip)
	if !ok {
		return
	}
	inv, rec, err := creator.HostInvite(h.st, code)
	if err != nil {
		h.codeErr(w, ip, err)
		return
	}
	h.o.Logf("host code %s: invite fetched", rec.ID)
	writeJSON(w, http.StatusOK, map[string]string{"invite": inv})
}

func (h *Handler) request(w http.ResponseWriter, r *http.Request, ip string) {
	code, ok := h.code(w, r, ip)
	if !ok {
		return
	}
	if r.ContentLength > MaxBody {
		fail(w, http.StatusRequestEntityTooLarge, msgTooLarge)
		return
	}
	// The code first: a wrong one is answered (and counted) before the body is read, so
	// nobody without a code can hold a connection open with a slow body.
	if err := creator.CheckHostCode(h.st, code); err != nil {
		h.codeErr(w, ip, err)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, MaxBody))
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			fail(w, http.StatusRequestEntityTooLarge, msgTooLarge)
		} else {
			fail(w, http.StatusBadRequest, msgBadBody)
		}
		return
	}
	var in struct {
		Reply string `json:"reply"`
	}
	dec := json.NewDecoder(strings.NewReader(string(body)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil || in.Reply == "" || dec.More() {
		fail(w, http.StatusBadRequest, msgBadBody)
		return
	}
	req, err := creator.AddRequest(h.st, code, in.Reply, ip)
	switch {
	case err == nil:
	case errors.Is(err, creator.ErrRequestRefused):
		fail(w, http.StatusBadRequest, sentence(err.Error()))
		return
	case errors.Is(err, creator.ErrTooManyRequests):
		fail(w, http.StatusTooManyRequests, msgFull)
		return
	default:
		h.codeErr(w, ip, err)
		return
	}
	h.o.Logf("host request from %s/%s (code %s)", req.Region, req.ServerID, req.CodeID)
	h.o.OnRequest(req)
	writeJSON(w, http.StatusAccepted, map[string]string{"request_id": req.RequestID, "status": req.Status})
}

func (h *Handler) status(w http.ResponseWriter, r *http.Request, ip string) {
	id := r.URL.Path[len(PathStatus):]
	s, reason, err := creator.RequestStatus(h.st, id)
	switch {
	case errors.Is(err, creator.ErrNoRequest):
		fail(w, http.StatusNotFound, msgNoRequest)
		return
	case err != nil:
		h.o.Logf("host requests: %v", err)
		fail(w, http.StatusServiceUnavailable, msgFailed)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": s, "reason": reason})
}

// sentence turns an error text into a sentence: the first letter upper-case, a full stop.
func sentence(s string) string {
	s = strings.TrimPrefix(s, "creator: ")
	if s == "" {
		return msgFailed
	}
	s = strings.ToUpper(s[:1]) + s[1:]
	if !strings.HasSuffix(s, ".") {
		s += "."
	}
	return s
}

// Addr is the listen address for st: 127.0.0.1 and host.json's inbox_port (checked).
func Addr(st *store.Store) (string, error) {
	host, err := st.LoadHost()
	if err != nil {
		return "", err
	}
	if err := store.CheckInboxPort(host); err != nil {
		return "", err
	}
	return net.JoinHostPort("127.0.0.1", strconv.Itoa(host.InboxPort)), nil
}

// checkLoopback refuses a listen address that is not a loopback IP and port.
func checkLoopback(addr string) error {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("inbox: %w", err)
	}
	a, err := netip.ParseAddr(host)
	if err != nil || !a.IsLoopback() {
		return fmt.Errorf("inbox: %s is not a loopback address; the join service listens only behind Caddy", host)
	}
	p, err := strconv.Atoi(port)
	if err != nil {
		return fmt.Errorf("inbox: port %q", port)
	}
	return store.CheckPort(p)
}

// NewServer returns the join service's http.Server (its handler, timeouts and header limit).
func NewServer(st *store.Store, o Options) *http.Server {
	return &http.Server{
		Handler:           NewHandler(st, o),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       30 * time.Second,
		MaxHeaderBytes:    MaxHeaderBytes,
		ErrorLog:          log.New(io.Discard, "", 0),
	}
}

// Run serves the join service on o.Addr (default: 127.0.0.1 and host.json's inbox_port) until
// ctx ends. It refuses any address that is not loopback.
func Run(ctx context.Context, st *store.Store, o Options) error {
	o.defaults()
	addr := o.Addr
	if addr == "" {
		var err error
		if addr, err = Addr(st); err != nil {
			return err
		}
	}
	if err := checkLoopback(addr); err != nil {
		return err
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("inbox: cannot listen on %s (another program uses the port? change inbox_port): %w", addr, err)
	}
	srv := NewServer(st, o)
	o.Logf("the host code service listens on %s", addr)
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ln) }()
	select {
	case <-ctx.Done():
		sctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if srv.Shutdown(sctx) != nil {
			srv.Close()
		}
		<-done
		return nil
	case err := <-done:
		return err
	}
}

// Job is the supervisor job that keeps the join service running (name "inbox"); the API adds
// it once the data folder has a creator server.
type Job struct {
	St *store.Store
	O  Options
}

// Name is the job's name.
func (j Job) Name() string { return "inbox" }

// Run serves until ctx ends; an error (a port in use) makes the supervisor retry later.
func (j Job) Run(ctx context.Context) error { return Run(ctx, j.St, j.O) }

// limiter holds the in-memory rate limits: requests per address, wrong codes per address and
// wrong codes overall, in fixed windows.
type limiter struct {
	mu     sync.Mutex
	perIP  map[string]*window
	wrongs map[string]*window
	global window
}

type window struct {
	start time.Time
	n     int
}

// hit counts one event in w (a window of length d) and returns the count.
func (w *window) hit(now time.Time, d time.Duration) int {
	if now.Sub(w.start) >= d || now.Before(w.start) {
		w.start, w.n = now, 0
	}
	w.n++
	return w.n
}

// count is the events in the current window.
func (w *window) count(now time.Time, d time.Duration) int {
	if now.Sub(w.start) >= d || now.Before(w.start) {
		return 0
	}
	return w.n
}

func newLimiter() *limiter {
	return &limiter{perIP: map[string]*window{}, wrongs: map[string]*window{}}
}

// prune drops ended windows when a map grew large; it reports whether there is room.
func prune(m map[string]*window, now time.Time, d time.Duration) bool {
	if len(m) < maxTracked {
		return true
	}
	for k, w := range m {
		if w.count(now, d) == 0 {
			delete(m, k)
		}
	}
	return len(m) < maxTracked
}

// allow counts a request from ip and tells whether it is within PerIPRequests per PerIPWindow.
func (l *limiter) allow(ip string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	w := l.perIP[ip]
	if w == nil {
		if !prune(l.perIP, now, PerIPWindow) {
			return false
		}
		w = &window{start: now}
		l.perIP[ip] = w
	}
	return w.hit(now, PerIPWindow) <= PerIPRequests
}

// mayTryCode tells whether ip may have a host code checked: fewer than PerIPWrongCodes wrong
// codes from it and fewer than GlobalWrongCodes overall in the current hour.
func (l *limiter) mayTryCode(ip string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.global.count(now, WrongCodeWindow) >= GlobalWrongCodes {
		return false
	}
	w := l.wrongs[ip]
	return w == nil || w.count(now, WrongCodeWindow) < PerIPWrongCodes
}

// wrong counts a wrong code from ip.
func (l *limiter) wrong(ip string, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.global.hit(now, WrongCodeWindow)
	w := l.wrongs[ip]
	if w == nil {
		if !prune(l.wrongs, now, WrongCodeWindow) {
			return
		}
		w = &window{start: now}
		l.wrongs[ip] = w
	}
	w.hit(now, WrongCodeWindow)
}
