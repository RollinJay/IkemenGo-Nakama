package inbox

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/creator"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/creator/creatortest"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/probe"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/probe/probetest"
	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/regional"
	"github.com/ikemen-engine/Ikemen-GO/nakama/hostproto"
)

// logBuf collects the join service's log lines.
type logBuf struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *logBuf) Logf(format string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	fmt.Fprintf(&l.b, format+"\n", args...)
}

func (l *logBuf) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// world is a creator with an open host code, and a volunteer machine.
type world struct {
	env    *probetest.Env
	c      *creatortest.Creator
	rec    creator.HostCodeRecord
	logs   *logBuf
	prober probe.Prober
	clock  time.Time
	h      *Handler
	got    []creator.HostRequest
	mu     sync.Mutex
}

func newWorld(t *testing.T) *world {
	t.Helper()
	env := probetest.New(t)
	oldHTTP, oldEmb := regional.HTTPClient, regional.EmbeddedModules
	regional.HTTPClient = env.Client
	regional.EmbeddedModules = os.DirFS(creatortest.ModulesDir())
	t.Cleanup(func() { regional.HTTPClient, regional.EmbeddedModules = oldHTTP, oldEmb })
	w := &world{env: env, logs: &logBuf{}, prober: probe.NewProber(env.Client()), clock: time.Now()}
	w.c = creatortest.NewCreator(t, env, "creator.ikemen.test")
	rec, err := creator.NewHostCode(w.c.St, creator.HostCodeOptions{Note: "private note"})
	if err != nil {
		t.Fatal(err)
	}
	w.rec = rec
	w.h = NewHandler(w.c.St, Options{Logf: w.logs.Logf, Now: w.now, OnRequest: func(r creator.HostRequest) {
		w.mu.Lock()
		w.got = append(w.got, r)
		w.mu.Unlock()
	}})
	return w
}

func (w *world) now() time.Time {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.clock
}

func (w *world) advance(d time.Duration) {
	w.mu.Lock()
	w.clock = w.clock.Add(d)
	w.mu.Unlock()
}

// do sends one request to the handler from ip (RemoteAddr) with the given headers.
func (w *world) do(method, path, ip string, hdr map[string]string, body []byte) (int, map[string]string, http.Header) {
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	r := httptest.NewRequest(method, "http://creator.ikemen.test"+path, rd)
	r.RemoteAddr = net.JoinHostPort(ip, "40000")
	for k, v := range hdr {
		r.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	w.h.ServeHTTP(rec, r)
	out := map[string]string{}
	json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out, rec.Header()
}

// join sets a volunteer up from an invite code and returns its reply code.
func (w *world) join(t *testing.T, name, invite, region string) string {
	t.Helper()
	v := creatortest.NewVolunteer(t, w.env, name)
	cfg, err := regional.SetupFromInvite(context.Background(), v.St, invite, w.c.Fingerprint(t), regional.JoinAnswers{
		Region: region, RegionLabel: "Region " + region, Operator: "Volunteer", PublicHost: v.Host.Name,
		PublicPort: v.Host.Port, PublishConsent: true})
	if err != nil {
		t.Fatal(err)
	}
	v.Serve(t, cfg.ID)
	reply, err := regional.Reply(v.St, cfg.ID)
	if err != nil {
		t.Fatal(err)
	}
	return reply
}

// craft makes a reply to the code from a made-up host (it fails the remote checks, which the
// join service does not run).
func (w *world) craft(t *testing.T, serverID, region string) string {
	t.Helper()
	_, key, _ := ed25519.GenerateKey(rand.Reader)
	ls, _ := creator.LoadListState(w.c.St)
	raw, _, _ := w.c.St.Settings(w.c.ID)
	r := hostproto.Reply{V: 1, InviteID: w.rec.ID, ListID: ls.ListID, SettingsDigest: hostproto.SettingsDigest(raw),
		CreatedAt: time.Now().UTC(), HostKey: hostproto.FormatPublicKey(key.Public().(ed25519.PublicKey)), Operator: "Someone",
		Server: hostproto.ReplyServer{ID: serverID, Name: "Server " + serverID, Region: region, RegionLabel: "Somewhere",
			Host: serverID + ".ikemen.test", Port: 443, SSL: true, ServerKey: "0123456789abcdef0123"},
		PublishConsent: true}
	b, _ := json.Marshal(r)
	e, err := hostproto.Sign(hostproto.KindReply, b, key)
	if err != nil {
		t.Fatal(err)
	}
	c, err := hostproto.EncodeCode(e)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func body(reply string) []byte {
	b, _ := json.Marshal(map[string]string{"reply": reply})
	return b
}

func TestRoutes(t *testing.T) {
	w := newWorld(t)
	code := map[string]string{HeaderCode: w.rec.Code}

	// Only the three routes; everything else is 404 (wrong methods too).
	for _, c := range []struct{ method, path string }{
		{"GET", "/"}, {"GET", "/healthcheck"}, {"GET", "/v2/account"}, {"GET", Prefix}, {"GET", Prefix + "invite/"},
		{"POST", PathInvite}, {"GET", PathReq}, {"PUT", PathReq}, {"DELETE", PathStatus + strings.Repeat("a", 32)},
		{"GET", PathStatus}, {"GET", PathStatus + "abc"}, {"GET", PathStatus + strings.Repeat("A", 32)},
		{"GET", PathStatus + strings.Repeat("a", 32) + "/x"}, {"GET", "/.well-known/ikemen/join/v2/invite"},
		{"GET", "/.well-known/ikemen/servers.json"}, {"GET", Prefix + "../../servers.json"},
	} {
		st, out, hdr := w.do(c.method, c.path, "198.51.100.1", code, nil)
		if st != http.StatusNotFound || out["error"] == "" || hdr.Get("Cache-Control") != "no-store" {
			t.Errorf("%s %s: %d %v", c.method, c.path, st, out)
		}
	}

	// The invite: only with the right code in the header.
	for name, hdr := range map[string]map[string]string{
		"no header":      nil,
		"wrong code":     {HeaderCode: hostproto.NewHostCode()},
		"garbage":        {HeaderCode: "hello"},
		"long header":    {HeaderCode: strings.Repeat("A", 65)},
		"in another one": {"Authorization": w.rec.Code},
	} {
		st, out, _ := w.do("GET", PathInvite, "198.51.100.2", hdr, nil)
		if st != http.StatusForbidden || out["error"] != msgBadCode {
			t.Errorf("%s: %d %v", name, st, out)
		}
	}
	// A code in the URL is never read.
	if st, _, _ := w.do("GET", PathInvite+"?code="+w.rec.Code, "198.51.100.3", nil, nil); st != http.StatusForbidden {
		t.Errorf("code in the query: %d", st)
	}
	typed := strings.ToLower(strings.ReplaceAll(w.rec.Code, "-", " "))
	st, out, hdr := w.do("GET", PathInvite, "198.51.100.3", map[string]string{HeaderCode: typed}, nil)
	if st != http.StatusOK || !strings.HasPrefix(out["invite"], hostproto.PrefixInvite) ||
		hdr.Get("Content-Type") != "application/json; charset=utf-8" || hdr.Get("Cache-Control") != "no-store" {
		t.Fatalf("invite: %d %v %v", st, out, hdr)
	}
	e, _ := hostproto.DecodeCode(out["invite"])
	roots, recovery, _ := w.c.St.CreatorPublic()
	ls, _ := creator.LoadListState(w.c.St)
	if inv, err := hostproto.OpenInviteTrusted(e, hostproto.TrustAnchors{Roots: roots, Recovery: recovery, ListID: ls.ListID}, hostproto.TrustState{}, time.Now()); err != nil || inv.InviteID != w.rec.ID {
		t.Fatalf("the served invite: %v", err)
	}

	// A request: bodies are checked; a good one is stored and reported.
	reply := w.craft(t, "demo-x1", "sa")
	for name, c := range map[string]struct {
		body []byte
		want int
	}{
		"not JSON":       {[]byte("reply=IKH1"), http.StatusBadRequest},
		"empty":          {[]byte(`{}`), http.StatusBadRequest},
		"unknown fields": {[]byte(`{"reply":"x","more":1}`), http.StatusBadRequest},
		"two values":     {[]byte(`{"reply":"x"}{"reply":"y"}`), http.StatusBadRequest},
		"not a reply":    {body("IKH1-REP-garbage"), http.StatusBadRequest},
		"an invite":      {body(out["invite"]), http.StatusBadRequest},
		"too large":      {body(strings.Repeat("A", MaxBody)), http.StatusRequestEntityTooLarge},
	} {
		st, o, _ := w.do("POST", PathReq, "198.51.100.4", code, c.body)
		if st != c.want || o["error"] == "" {
			t.Errorf("%s: %d %v", name, st, o)
		}
	}
	if st, _, _ := w.do("POST", PathReq, "198.51.100.4", nil, body(reply)); st != http.StatusForbidden {
		t.Errorf("request without a code: %d", st)
	}
	st, out, _ = w.do("POST", PathReq, "198.51.100.4", code, body(reply))
	if st != http.StatusAccepted || len(out["request_id"]) != 32 || out["status"] != "pending" {
		t.Fatalf("request: %d %v", st, out)
	}
	id := out["request_id"]
	if len(w.got) != 1 || w.got[0].RequestID != id {
		t.Fatalf("OnRequest: %+v", w.got)
	}
	st, out, _ = w.do("GET", PathStatus+id, "198.51.100.5", nil, nil)
	if st != http.StatusOK || out["status"] != "pending" {
		t.Fatalf("status: %d %v", st, out)
	}
	if st, _, _ := w.do("GET", PathStatus+strings.Repeat("0", 32), "198.51.100.5", nil, nil); st != http.StatusNotFound {
		t.Fatalf("unknown status: %d", st)
	}

	// A region the code does not allow: the sender sees why.
	w2, err := creator.NewHostCode(w.c.St, creator.HostCodeOptions{Regions: []hostproto.InviteRegion{{ID: "eu", Label: "Europe"}}})
	if err != nil {
		t.Fatal(err)
	}
	other := w.craft(t, "demo-x2", "sa")
	if st, o, _ := w.do("POST", PathReq, "198.51.100.6", map[string]string{HeaderCode: w2.Code}, body(other)); st != http.StatusBadRequest || !strings.Contains(o["error"], "another invite") {
		t.Errorf("reply for another code: %d %v", st, o)
	}

	// A code that exists but is closed says why; once no code is open, every code gets the
	// generic answer (and the status still works).
	if err := creator.CancelHostCode(w.c.St, w.rec.ID); err != nil {
		t.Fatal(err)
	}
	if st, o, _ := w.do("GET", PathInvite, "198.51.100.7", code, nil); st != http.StatusForbidden || !strings.Contains(o["error"], "cancelled") {
		t.Errorf("cancelled: %d %v", st, o)
	}
	if err := creator.CancelHostCode(w.c.St, w2.ID); err != nil {
		t.Fatal(err)
	}
	if st, o, _ := w.do("GET", PathInvite, "198.51.100.7", code, nil); st != http.StatusForbidden || o["error"] != msgBadCode {
		t.Errorf("no open code: %d %v", st, o)
	}
	if st, o, _ := w.do("GET", PathStatus+id, "198.51.100.7", nil, nil); st != http.StatusOK || o["status"] != "pending" {
		t.Errorf("status with no open code: %d %v", st, o)
	}

	// The logs never hold the code (in any spelling) nor a whole reply.
	logs := w.logs.String()
	for _, s := range []string{w.rec.Code, typed, strings.ReplaceAll(w.rec.Code, "-", ""), w2.Code, reply[:40], w.rec.Note} {
		if strings.Contains(strings.ToUpper(logs), strings.ToUpper(s)) {
			t.Errorf("the log holds %q:\n%s", s, logs)
		}
	}
	if !strings.Contains(logs, "host request from sa/demo-x1 (code "+w.rec.ID+")") {
		t.Errorf("log:\n%s", logs)
	}
}

func TestWrongCodeLimits(t *testing.T) {
	w := newWorld(t)
	good := map[string]string{HeaderCode: w.rec.Code}
	wrong := map[string]string{HeaderCode: hostproto.NewHostCode()}

	// Ten wrong codes from one address: then even the right code waits an hour there.
	for i := 0; i < PerIPWrongCodes; i++ {
		if st, _, _ := w.do("GET", PathInvite, "198.51.100.10", wrong, nil); st != http.StatusForbidden {
			t.Fatalf("wrong code %d: %d", i, st)
		}
	}
	if st, _, _ := w.do("GET", PathInvite, "198.51.100.10", good, nil); st != http.StatusTooManyRequests {
		t.Fatalf("after 10 wrong codes: %d", st)
	}
	if st, _, _ := w.do("POST", PathReq, "198.51.100.10", good, body("x")); st != http.StatusTooManyRequests {
		t.Fatalf("request after 10 wrong codes: %d", st)
	}
	if st, _, _ := w.do("GET", PathInvite, "198.51.100.11", good, nil); st != http.StatusOK {
		t.Fatalf("another address: %d", st)
	}
	w.advance(WrongCodeWindow + time.Second)
	if st, _, _ := w.do("GET", PathInvite, "198.51.100.10", good, nil); st != http.StatusOK {
		t.Fatalf("an hour later: %d", st)
	}

	// IPv6: one /64 counts as one address.
	for i := 0; i < PerIPWrongCodes; i++ {
		w.do("GET", PathInvite, fmt.Sprintf("2001:db8:1:2::%x", i+1), wrong, nil)
	}
	if st, _, _ := w.do("GET", PathInvite, "2001:db8:1:2::ffff", good, nil); st != http.StatusTooManyRequests {
		t.Fatalf("same /64: %d", st)
	}
	if st, _, _ := w.do("GET", PathInvite, "2001:db8:1:3::1", good, nil); st != http.StatusOK {
		t.Fatalf("another /64: %d", st)
	}

	// 300 wrong codes overall (from many addresses): every code check waits for the rest of
	// the hour, the status still answers.
	w.advance(WrongCodeWindow + time.Second)
	for i := 0; i < GlobalWrongCodes; i++ {
		w.do("GET", PathInvite, fmt.Sprintf("10.%d.%d.1", i/250, i%250), wrong, nil)
	}
	if st, _, _ := w.do("GET", PathInvite, "192.0.2.200", good, nil); st != http.StatusTooManyRequests {
		t.Fatalf("after 300 wrong codes: %d", st)
	}
	if st, _, _ := w.do("GET", PathStatus+strings.Repeat("0", 32), "192.0.2.200", nil, nil); st != http.StatusNotFound {
		t.Fatalf("status during the lockout: %d", st)
	}
	w.advance(WrongCodeWindow)
	if st, _, _ := w.do("GET", PathInvite, "192.0.2.200", good, nil); st != http.StatusOK {
		t.Fatalf("after the hour: %d", st)
	}
}

func TestPerAddressRequestLimit(t *testing.T) {
	w := newWorld(t)
	path := PathStatus + strings.Repeat("0", 32)
	for i := 0; i < PerIPRequests; i++ {
		if st, _, _ := w.do("GET", path, "198.51.100.20", nil, nil); st != http.StatusNotFound {
			t.Fatalf("request %d: %d", i, st)
		}
	}
	if st, o, _ := w.do("GET", path, "198.51.100.20", nil, nil); st != http.StatusTooManyRequests || o["error"] != msgTooMany {
		t.Fatalf("31st request: %d %v", st, o)
	}
	if st, _, _ := w.do("GET", path, "198.51.100.21", nil, nil); st != http.StatusNotFound {
		t.Fatalf("another address: %d", st)
	}
	w.advance(PerIPWindow)
	if st, _, _ := w.do("GET", path, "198.51.100.20", nil, nil); st != http.StatusNotFound {
		t.Fatalf("10 minutes later: %d", st)
	}
	// Pending requests per address (5) hold across restarts: they are stored.
	for i := 0; i < creator.MaxPendingRequestsPerIP; i++ {
		if st, o, _ := w.do("POST", PathReq, "198.51.100.22", map[string]string{HeaderCode: w.rec.Code}, body(w.craft(t, fmt.Sprintf("demo-p%d", i), "sa"))); st != http.StatusAccepted {
			t.Fatalf("request %d: %d %v", i, st, o)
		}
	}
	h2 := NewHandler(w.c.St, Options{}) // a restart: the in-memory limits are gone
	r := httptest.NewRequest("POST", "http://x"+PathReq, bytes.NewReader(body(w.craft(t, "demo-p9", "sa"))))
	r.RemoteAddr = "198.51.100.22:1"
	r.Header.Set(HeaderCode, w.rec.Code)
	rec := httptest.NewRecorder()
	h2.ServeHTTP(rec, r)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("sixth pending request after a restart: %d %s", rec.Code, rec.Body)
	}
}

func TestClientIP(t *testing.T) {
	for _, c := range []struct {
		remote string
		xff    []string
		want   string
	}{
		{"127.0.0.1:5000", nil, "127.0.0.1"},
		{"127.0.0.1:5000", []string{"203.0.113.5"}, "203.0.113.5"},
		// A client's own X-Forwarded-For comes first; Caddy's entry is the last.
		{"127.0.0.1:5000", []string{"1.1.1.1, 203.0.113.6"}, "203.0.113.6"},
		{"127.0.0.1:5000", []string{"1.1.1.1", "203.0.113.7"}, "203.0.113.7"},
		{"127.0.0.1:5000", []string{"2001:db8::1"}, "2001:db8::1"},
		{"127.0.0.1:5000", []string{"::ffff:203.0.113.8"}, "203.0.113.8"},
		{"127.0.0.1:5000", []string{"203.0.113.9, garbage"}, "127.0.0.1"},
		{"[::1]:5000", []string{""}, "::1"},
	} {
		r := httptest.NewRequest("GET", "http://x/", nil)
		r.RemoteAddr = c.remote
		for _, v := range c.xff {
			r.Header.Add("X-Forwarded-For", v)
		}
		if got := ClientIP(r); got != c.want {
			t.Errorf("ClientIP(%s, %v) = %q, want %q", c.remote, c.xff, got, c.want)
		}
	}
	if LimitKey("2001:db8:1:2:3:4:5:6") != "2001:db8:1:2::/64" || LimitKey("203.0.113.1") != "203.0.113.1" {
		t.Fatal("LimitKey")
	}

	// The limits follow the forwarded address, not the loopback connection.
	w := newWorld(t)
	wrong := map[string]string{HeaderCode: hostproto.NewHostCode(), "X-Forwarded-For": "203.0.113.50"}
	for i := 0; i < PerIPWrongCodes; i++ {
		w.do("GET", PathInvite, "127.0.0.1", wrong, nil)
	}
	good := map[string]string{HeaderCode: w.rec.Code, "X-Forwarded-For": "203.0.113.50"}
	if st, _, _ := w.do("GET", PathInvite, "127.0.0.1", good, nil); st != http.StatusTooManyRequests {
		t.Fatalf("same forwarded address: %d", st)
	}
	good["X-Forwarded-For"] = "203.0.113.50, 203.0.113.51"
	if st, _, _ := w.do("GET", PathInvite, "127.0.0.1", good, nil); st != http.StatusOK {
		t.Fatalf("another forwarded address: %d", st)
	}
}

func TestConcurrencyCap(t *testing.T) {
	w := newWorld(t)
	for i := 0; i < MaxConcurrent; i++ {
		w.h.sem <- struct{}{}
	}
	if st, o, _ := w.do("GET", PathInvite, "198.51.100.30", map[string]string{HeaderCode: w.rec.Code}, nil); st != http.StatusServiceUnavailable || o["error"] != msgBusy {
		t.Fatalf("full: %d %v", st, o)
	}
	<-w.h.sem
	if st, _, _ := w.do("GET", PathInvite, "198.51.100.30", map[string]string{HeaderCode: w.rec.Code}, nil); st != http.StatusOK {
		t.Fatalf("a slot free: %d", st)
	}
}

func TestLimiterBounded(t *testing.T) {
	l := newLimiter()
	now := time.Now()
	for i := 0; i < maxTracked; i++ {
		l.allow(strconv.Itoa(i), now)
	}
	if l.allow("new", now) {
		t.Fatal("a new address was tracked past the bound")
	}
	if !l.allow("new", now.Add(PerIPWindow)) || len(l.perIP) > maxTracked {
		t.Fatalf("ended windows were not dropped: %d", len(l.perIP))
	}
}

// freeTestPort returns a free port of the UI + inbox test range (17381-17389).
func freeTestPort(t *testing.T) int {
	t.Helper()
	for p := 17381; p <= 17389; p++ {
		l, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(p)))
		if err == nil {
			l.Close()
			return p
		}
	}
	t.Skip("no free test port in 17381-17389")
	return 0
}

func TestRunListensOnLoopbackOnly(t *testing.T) {
	w := newWorld(t)
	for _, addr := range []string{"0.0.0.0:17389", "[::]:17389", ":17389", "192.0.2.1:17389", "localhost:17389", "127.0.0.1:7350"} {
		if err := Run(context.Background(), w.c.St, Options{Addr: addr}); err == nil {
			t.Errorf("Run(%s) started", addr)
		}
	}
	// Default address: host.json's inbox_port (17381 in test mode).
	if a, err := Addr(w.c.St); err != nil || a != "127.0.0.1:17381" {
		t.Fatalf("Addr = %q, %v", a, err)
	}
	port := freeTestPort(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Run(ctx, w.c.St, Options{Addr: "127.0.0.1:" + strconv.Itoa(port)}) }()
	base := "http://127.0.0.1:" + strconv.Itoa(port)
	var resp *http.Response
	var err error
	for i := 0; i < 100; i++ {
		resp, err = http.Get(base + "/")
		if err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("GET /: %d", resp.StatusCode)
	}
	// Headers beyond 8 KiB are refused by the server itself.
	req, _ := http.NewRequest("GET", base+PathInvite, nil)
	req.Header.Set("X-Filler", strings.Repeat("a", 16<<10))
	if resp, err := http.DefaultClient.Do(req); err == nil {
		resp.Body.Close()
		if resp.StatusCode != http.StatusRequestHeaderFieldsTooLarge {
			t.Errorf("16 KiB header: %d", resp.StatusCode)
		}
	}
	// A client that sends its headers too slowly is cut off (ReadHeaderTimeout 5 s).
	c, err := net.Dial("tcp", "127.0.0.1:"+strconv.Itoa(port))
	if err != nil {
		t.Fatal(err)
	}
	c.Write([]byte("GET " + PathInvite + " HTTP/1.1\r\nHost: x\r\n"))
	c.SetReadDeadline(time.Now().Add(9 * time.Second))
	start := time.Now()
	io.ReadAll(c)
	c.Close()
	if d := time.Since(start); d > 8*time.Second {
		t.Errorf("a slow client was kept for %v", d)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if _, err := net.Dial("tcp", "127.0.0.1:"+strconv.Itoa(port)); err == nil {
		t.Fatal("still listening after the context ended")
	}
}

// trapBody fails the test when the handler reads it.
type trapBody struct{ read bool }

func (b *trapBody) Read(p []byte) (int, error) { b.read = true; return 0, io.EOF }

// A request with a wrong (or closed) code is answered before its body is read, so nobody
// without a code can hold one of the few slots with a slow body; the wrong code counts.
func TestWrongCodeBodyNotRead(t *testing.T) {
	w := newWorld(t)
	// Another open code: with none open at all, every code is answered as unknown.
	if _, err := creator.NewHostCode(w.c.St, creator.HostCodeOptions{}); err != nil {
		t.Fatal(err)
	}
	for _, code := range []string{"HOST-0000-0000-0000", w.rec.Code} {
		if code == w.rec.Code {
			if err := creator.CancelHostCode(w.c.St, w.rec.ID); err != nil {
				t.Fatal(err)
			}
		}
		tb := &trapBody{}
		r := httptest.NewRequest("POST", "http://creator.ikemen.test"+PathReq, tb)
		r.RemoteAddr = "198.51.100.40:40000"
		r.Header.Set(HeaderCode, code)
		rec := httptest.NewRecorder()
		w.h.ServeHTTP(rec, r)
		if rec.Code != http.StatusForbidden || tb.read {
			t.Fatalf("%d, body read %v", rec.Code, tb.read)
		}
	}
	w.h.lim.mu.Lock()
	n := w.h.lim.wrongs["198.51.100.40"].n
	w.h.lim.mu.Unlock()
	if n != 1 {
		t.Fatalf("wrong codes counted: %d (only the unknown one counts)", n)
	}
}
