package main

import (
	"bytes"
	"errors"
	"log"
	"strings"
	"testing"
)

// A realtime error envelope from the server (a lobby's refused
// match_join_attempt) reaches the scripts (status().error and the "error"
// event) as the server's message alone; the code goes to the log.
func TestNakamaServerErrorText(t *testing.T) {
	var logged bytes.Buffer
	defer log.SetOutput(log.Writer())
	log.SetOutput(&logged)
	n := NewNakamaClient(NakamaConfig{Host: "127.0.0.1"})
	var events []NakamaEvent
	n.SetEventHandler(func(ev NakamaEvent) { events = append(events, ev) })
	n.handleJSON([]byte(`{"error":{"code":5,"message":"This lobby has a test AI: only testers may join"}}`))
	if len(events) != 1 || events[0].Type != "error" {
		t.Fatalf("events %+v", events)
	}
	const want = "This lobby has a test AI: only testers may join"
	if got := n.Status().LastError; got != want {
		t.Errorf("status().error = %q, want %q", got, want)
	}
	var se *NakamaServerError
	if !errors.As(events[0].Error, &se) || se.Code != 5 || events[0].Error.Error() != want {
		t.Errorf("event error = %#v", events[0].Error)
	}
	if !strings.Contains(logged.String(), "error 5: "+want) {
		t.Errorf("the code is not in the log: %q", logged.String())
	}
	if got := (&NakamaServerError{Code: 13}).Error(); got != "nakama error 13" {
		t.Errorf("no message: %q", got)
	}
}

// A failed HTTP request shows the server's message when its body has one;
// any other body keeps the status and body.
func TestNakamaHTTPErrorText(t *testing.T) {
	var logged bytes.Buffer
	defer log.SetOutput(log.Writer())
	log.SetOutput(&logged)
	err := nakamaHTTPError("authentication", 401, []byte(`{"error":"User account banned.","message":"User account banned.","code":16}`))
	if err.Error() != "User account banned." {
		t.Errorf("banned account: %q", err.Error())
	}
	if !strings.Contains(logged.String(), "HTTP 401") {
		t.Errorf("the status is not in the log: %q", logged.String())
	}
	err = nakamaHTTPError("authentication", 502, []byte(` <html>bad gateway</html> `))
	if err.Error() != "nakama authentication failed: HTTP 502: <html>bad gateway</html>" {
		t.Errorf("non-JSON body: %q", err.Error())
	}
}
