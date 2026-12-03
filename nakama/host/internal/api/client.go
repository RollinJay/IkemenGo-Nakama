package api

import (
	"bufio"
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Handoff asks the supervisor that holds the data folder root for a one-time launch token
// (spec §2.4.6): it proves it read the control secret from run/supervisor.json and accepts the
// token only with the supervisor's proof back. It returns the UI port and the token.
func Handoff(ctx context.Context, root string) (port int, token string, err error) {
	f, err := ReadSupervisorFile(root)
	if err != nil {
		return 0, "", err
	}
	secret, err := f.secretBytes()
	if err != nil {
		return 0, "", err
	}
	nonce := make([]byte, 16)
	if _, err := rand.Read(nonce); err != nil {
		return 0, "", err
	}
	u := "http://127.0.0.1:" + strconv.Itoa(f.Port) + "/api/launch?nonce=" + hex.EncodeToString(nonce)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return 0, "", err
	}
	req.Header.Set(ProofHeader, hex.EncodeToString(ClientProof(secret, nonce)))
	resp, err := loopbackClient(10 * time.Second).Do(req)
	if err != nil {
		return 0, "", fmt.Errorf("%w (%v)", ErrNotRunning, err)
	}
	defer resp.Body.Close()
	var a handoffAnswer
	if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&a) != nil {
		return 0, "", ErrHandoff
	}
	tb, err := hex.DecodeString(a.Token)
	mb, err2 := hex.DecodeString(a.MAC)
	if err != nil || err2 != nil || len(tb) != 32 || !hmac.Equal(mb, ServerProof(secret, nonce, tb)) {
		return 0, "", ErrHandoff
	}
	return f.Port, a.Token, nil
}

// LaunchURL is the browser address for a launch token.
func LaunchURL(port int, token string) string {
	return "http://127.0.0.1:" + strconv.Itoa(port) + "/launch?t=" + token
}

// loopbackClient talks to 127.0.0.1 only: no proxy, no redirects.
func loopbackClient(timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout:       timeout,
		Transport:     &http.Transport{Proxy: nil, DisableCompression: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// Client calls the API: in this process (the CLI while no supervisor runs) or over the
// loopback UI port of the running supervisor (after the hand-off, with a session cookie and
// the headers the UI's checks want).
type Client struct {
	local  http.Handler
	base   string
	origin string
	hc     *http.Client
	cookie *http.Cookie
	secret string // the session's secret, sent as SessionHeader
}

// NewLocalClient calls h (Server.LocalHandler) directly, in this process.
func NewLocalClient(h http.Handler) *Client { return &Client{local: h} }

// Dial connects to the supervisor running for root: the hand-off, then /launch for a session.
func Dial(ctx context.Context, root string) (*Client, error) {
	port, token, err := Handoff(ctx, root)
	if err != nil {
		return nil, err
	}
	c := &Client{base: "http://127.0.0.1:" + strconv.Itoa(port), hc: loopbackClient(0)}
	c.origin = c.base
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, LaunchURL(port, token), nil)
	if err != nil {
		return nil, err
	}
	resp, err := loopbackClient(10 * time.Second).Do(req)
	if err != nil {
		return nil, err
	}
	resp.Body.Close()
	if loc, err := url.Parse(resp.Header.Get("Location")); err == nil {
		if v, ok := strings.CutPrefix(loc.Fragment, "s="); ok && len(v) == 64 {
			c.secret = v
		}
	}
	name := "ikh_" + strconv.Itoa(port)
	for _, ck := range resp.Cookies() {
		if ck.Name == name {
			c.cookie = &http.Cookie{Name: ck.Name, Value: ck.Value}
		}
	}
	if c.cookie == nil || c.secret == "" {
		return nil, ErrHandoff
	}
	return c, nil
}

// Remote tells whether the client talks to a running supervisor.
func (c *Client) Remote() bool { return c.local == nil }

// Close ends a remote session.
func (c *Client) Close() {
	if c.local == nil && c.cookie != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		c.Do(ctx, http.MethodPost, "/api/logout", nil, nil)
	}
}

// Raw sends one request and returns the response (the caller closes its body).
func (c *Client) Raw(ctx context.Context, method, path, contentType string, body io.Reader) (*http.Response, error) {
	base := c.base
	if c.local != nil {
		base = "http://127.0.0.1"
	}
	req, err := http.NewRequestWithContext(ctx, method, base+path, body)
	if err != nil {
		return nil, err
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if c.local != nil {
		rec := newRecorder()
		c.local.ServeHTTP(rec, req)
		return rec.response(), nil
	}
	req.AddCookie(c.cookie)
	req.Header.Set(SessionHeader, c.secret)
	req.Header.Set("Origin", c.origin)
	req.Header.Set(HeaderName, "1")
	return c.hc.Do(req)
}

// Do sends in as JSON (nil: no body) and decodes the answer into out (nil: discarded). An
// error answer becomes an *Error.
func (c *Client) Do(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	ct := ""
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body, ct = bytes.NewReader(b), "application/json"
	}
	resp, err := c.Raw(ctx, method, path, ct, body)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return decodeAnswer(resp, out)
}

func decodeAnswer(resp *http.Response, out any) error {
	b, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode >= 300 {
		e := &Error{Status: resp.StatusCode}
		if json.Unmarshal(b, e) != nil || e.Code == "" {
			e.Code = http.StatusText(resp.StatusCode)
			e.Detail = strings.TrimSpace(string(b))
		}
		return e
	}
	if out == nil || len(b) == 0 {
		return nil
	}
	// Numbers inside untyped values stay exact (a list seq is a large integer).
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	return dec.Decode(out)
}

// Events streams the supervisor's server-sent events (GET /api/events) to f until ctx ends or
// f returns false. Only a remote client has events.
func (c *Client) Events(ctx context.Context, f func(Event) bool) error {
	if c.local != nil {
		return errors.New("api: events need a running supervisor")
	}
	resp, err := c.Raw(ctx, http.MethodGet, "/api/events", "", nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return decodeAnswer(resp, nil)
	}
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		line, ok := strings.CutPrefix(sc.Text(), "data: ")
		if !ok {
			continue
		}
		var ev Event
		if json.Unmarshal([]byte(line), &ev) != nil {
			continue
		}
		if !f(ev) {
			return nil
		}
	}
	if ctx.Err() != nil {
		return nil
	}
	return sc.Err()
}

// recorder is a minimal http.ResponseWriter for in-process calls.
type recorder struct {
	hdr  http.Header
	code int
	buf  bytes.Buffer
}

func newRecorder() *recorder { return &recorder{hdr: http.Header{}} }

func (r *recorder) Header() http.Header { return r.hdr }

func (r *recorder) WriteHeader(code int) {
	if r.code == 0 {
		r.code = code
	}
}

func (r *recorder) Write(b []byte) (int, error) {
	r.WriteHeader(http.StatusOK)
	return r.buf.Write(b)
}

func (r *recorder) Flush() {}

func (r *recorder) response() *http.Response {
	if r.code == 0 {
		r.code = http.StatusOK
	}
	return &http.Response{StatusCode: r.code, Status: http.StatusText(r.code), Header: r.hdr,
		Body: io.NopCloser(bytes.NewReader(r.buf.Bytes()))}
}
