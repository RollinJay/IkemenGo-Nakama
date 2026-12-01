// Package ddns keeps DuckDNS names pointing at this connection's public address. The token
// travels only in the query of an HTTPS request to DuckDNS; every error is passed through
// safehttp.RedactURL so the token never reaches a log or the UI.
package ddns

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/safehttp"
)

// DefaultURL is DuckDNS's update endpoint.
const DefaultURL = "https://www.duckdns.org/update"

// DefaultInterval is how often Run updates.
const DefaultInterval = 5 * time.Minute

var (
	nameRE  = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	tokenRE = regexp.MustCompile(`^[A-Za-z0-9-]{8,64}$`)
)

// ErrRefused is returned when DuckDNS answers KO (a wrong token or a name of another account).
var ErrRefused = errors.New("ddns: DuckDNS refused the update (check the token and the name)")

// Name returns the DuckDNS name (the label before .duckdns.org) of a host such as
// "sub.name.duckdns.org" or "name.duckdns.org", and false for other hosts.
func Name(host string) (string, bool) {
	h := strings.TrimSuffix(strings.ToLower(host), ".")
	rest, ok := strings.CutSuffix(h, ".duckdns.org")
	if !ok {
		return "", false
	}
	labels := strings.Split(rest, ".")
	n := labels[len(labels)-1]
	return n, nameRE.MatchString(n)
}

// Updater updates DuckDNS names.
type Updater struct {
	Names []string // DuckDNS names, without .duckdns.org
	Token string
	// URL is the update endpoint; "" means DefaultURL. Tests point it at a fake server.
	URL string
	// Client makes the request; nil means a client with a 30 s timeout that follows no
	// redirects and uses no proxy.
	Client *http.Client
	// Interval is Run's period; 0 means DefaultInterval.
	Interval time.Duration
	// Log receives one line per update result; nil discards them.
	Log io.Writer
}

// Result is DuckDNS's answer.
type Result struct {
	IP      string // the IPv4 address DuckDNS saw (and set)
	Changed bool   // DuckDNS reported UPDATED rather than NOCHANGE
}

func (u *Updater) client() *http.Client {
	if u.Client != nil {
		return u.Client
	}
	return &http.Client{
		Timeout:   30 * time.Second,
		Transport: &http.Transport{Proxy: nil, TLSHandshakeTimeout: 10 * time.Second},
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return errors.New("ddns: redirects are not followed")
		},
	}
}

func (u *Updater) check() error {
	if len(u.Names) == 0 {
		return errors.New("ddns: no DuckDNS names")
	}
	for _, n := range u.Names {
		if !nameRE.MatchString(n) {
			return fmt.Errorf("ddns: invalid DuckDNS name %q", n)
		}
	}
	if !tokenRE.MatchString(u.Token) {
		return errors.New("ddns: the DuckDNS token is missing or malformed")
	}
	return nil
}

// Update sets the names to the address DuckDNS sees the request come from.
func (u *Updater) Update(ctx context.Context) (Result, error) {
	if err := u.check(); err != nil {
		return Result{}, err
	}
	base := u.URL
	if base == "" {
		base = DefaultURL
	}
	q := url.Values{}
	q.Set("domains", strings.Join(u.Names, ","))
	q.Set("token", u.Token)
	q.Set("ip", "")
	q.Set("verbose", "true")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"?"+q.Encode(), nil)
	if err != nil {
		return Result{}, errors.New("ddns: bad update URL")
	}
	resp, err := u.client().Do(req)
	if err != nil {
		return Result{}, fmt.Errorf("ddns: %w", safehttp.RedactURL(err))
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return Result{}, fmt.Errorf("ddns: DuckDNS answered %s", resp.Status)
	}
	return parseAnswer(io.LimitReader(resp.Body, 4096))
}

// parseAnswer reads DuckDNS's verbose answer: "OK" or "KO", then the IPv4 address, the IPv6
// address and "UPDATED" or "NOCHANGE", one per line.
func parseAnswer(r io.Reader) (Result, error) {
	sc := bufio.NewScanner(r)
	var lines []string
	for sc.Scan() {
		lines = append(lines, strings.TrimSpace(sc.Text()))
	}
	if len(lines) == 0 {
		return Result{}, errors.New("ddns: empty answer from DuckDNS")
	}
	switch lines[0] {
	case "OK":
	case "KO":
		return Result{}, ErrRefused
	default:
		return Result{}, errors.New("ddns: unexpected answer from DuckDNS")
	}
	var res Result
	if len(lines) > 1 && net.ParseIP(lines[1]) != nil {
		res.IP = lines[1]
	}
	for _, l := range lines[1:] {
		if l == "UPDATED" {
			res.Changed = true
		}
	}
	return res, nil
}

// Name is the job name ("ddns").
func (u *Updater) Name() string { return "ddns" }

// Run updates at once and then every Interval until ctx ends. A failed update is logged and
// retried at the next tick; Run returns only when ctx ends (or with a configuration error).
func (u *Updater) Run(ctx context.Context) error {
	if err := u.check(); err != nil {
		return err
	}
	every := u.Interval
	if every <= 0 {
		every = DefaultInterval
	}
	lw := u.Log
	if lw == nil {
		lw = io.Discard
	}
	lg := log.New(lw, "", 0)
	last := ""
	for {
		res, err := u.Update(ctx)
		switch {
		case ctx.Err() != nil:
			return nil
		case err != nil:
			lg.Printf("duckdns: update of %s failed: %v", strings.Join(u.Names, ", "), err)
			last = ""
		case res.IP != last || res.Changed:
			lg.Printf("duckdns: %s point at %s", strings.Join(u.Names, ", "), res.IP)
			last = res.IP
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(every):
		}
	}
}
