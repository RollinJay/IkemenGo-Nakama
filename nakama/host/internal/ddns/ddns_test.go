package ddns

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

const token = "a1b2c3d4-e5f6-7788-99aa-bbccddeeff00"

func TestName(t *testing.T) {
	cases := []struct {
		host, name string
		ok         bool
	}{
		{"mygame.duckdns.org", "mygame", true},
		{"sub.mygame.duckdns.org", "mygame", true},
		{"SUB.MyGame.DuckDNS.org.", "mygame", true},
		{"mygame.example.org", "", false},
		{"duckdns.org", "", false},
		{"-bad-.duckdns.org", "-bad-", false},
	}
	for _, c := range cases {
		n, ok := Name(c.host)
		if ok != c.ok || (ok && n != c.name) {
			t.Errorf("Name(%q) = %q %v", c.host, n, ok)
		}
	}
}

func TestUpdate(t *testing.T) {
	var mu sync.Mutex
	var queries []string
	answer := "OK\n203.0.113.7\n\nUPDATED"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		queries = append(queries, r.URL.RawQuery)
		a := answer
		mu.Unlock()
		if a == "500" {
			http.Error(w, "oops", 500)
			return
		}
		w.Write([]byte(a))
	}))
	defer srv.Close()
	u := &Updater{Names: []string{"mygame", "other"}, Token: token, URL: srv.URL}
	res, err := u.Update(context.Background())
	if err != nil || res.IP != "203.0.113.7" || !res.Changed {
		t.Fatalf("update: %+v %v", res, err)
	}
	if q := queries[0]; !strings.Contains(q, "domains=mygame%2Cother") || !strings.Contains(q, "token="+token) || !strings.Contains(q, "verbose=true") {
		t.Errorf("query: %s", q)
	}
	for _, c := range []struct {
		answer string
		want   error
		check  func(Result) bool
	}{
		{"OK\n203.0.113.7\n\nNOCHANGE", nil, func(r Result) bool { return !r.Changed && r.IP == "203.0.113.7" }},
		{"OK", nil, func(r Result) bool { return r.IP == "" }},
		{"KO", ErrRefused, nil},
		{"<html>", nil, nil},
		{"500", nil, nil},
	} {
		mu.Lock()
		answer = c.answer
		mu.Unlock()
		res, err := u.Update(context.Background())
		switch {
		case c.check != nil:
			if err != nil || !c.check(res) {
				t.Errorf("answer %q: %+v %v", c.answer, res, err)
			}
		case c.want != nil:
			if !errors.Is(err, c.want) {
				t.Errorf("answer %q: %v", c.answer, err)
			}
		default:
			if err == nil {
				t.Errorf("answer %q accepted", c.answer)
			}
		}
		if err != nil && strings.Contains(err.Error(), token) {
			t.Errorf("the token is in the error: %v", err)
		}
	}
}

// TestTokenNeverInErrors: a network error (*url.Error, which prints the URL) does not show the
// token.
func TestTokenNeverInErrors(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close() // connection refused from now on
	u := &Updater{Names: []string{"mygame"}, Token: token, URL: url}
	_, err := u.Update(context.Background())
	if err == nil {
		t.Fatal("no error")
	}
	if strings.Contains(err.Error(), token) || strings.Contains(err.Error(), "token=") {
		t.Errorf("the token is in the error: %v", err)
	}
	var log bytes.Buffer
	u.Log, u.Interval = &log, time.Hour
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	if err := u.Run(ctx); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(log.String(), "failed") || strings.Contains(log.String(), token) {
		t.Errorf("log: %s", log.String())
	}
}

func TestRefusesBadConfig(t *testing.T) {
	for _, u := range []*Updater{
		{Names: nil, Token: token},
		{Names: []string{"my game"}, Token: token},
		{Names: []string{"mygame&token=x"}, Token: token},
		{Names: []string{"mygame"}, Token: "short"},
		{Names: []string{"mygame"}, Token: "tok&en=x-0123456789"},
	} {
		if _, err := u.Update(context.Background()); err == nil {
			t.Errorf("%+v accepted", u.Names)
		}
	}
}
