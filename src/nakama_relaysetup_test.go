package main

import (
	"io"
	"strings"
	"testing"
)

// What nakama-room relay prints becomes the setup's state for the menus.
func TestReadRelaySetup(t *testing.T) {
	var seen []relaySetupState
	st := readRelaySetup(strings.NewReader(`{"event":"step","text":"Checking the token"}
not json
{"event":"step","text":"Making a key for Cloudflare's TURN server"}
{"event":"done","url":"https://nakama-room-relay.rooms-x.workers.dev/","ready":true}
`), func(s relaySetupState) { seen = append(seen, s) })
	if len(seen) != 3 || seen[0].Text != "Checking the token" || st.State != "done" || !st.Ready || st.URL != "https://nakama-room-relay.rooms-x.workers.dev/" {
		t.Errorf("%+v %+v", seen, st)
	}
	for out, want := range map[string]string{
		`{"event":"failed","text":"Cloudflare did not accept the token."}`: "failed",
		`{"event":"done","url":"http://plain.example/"}`:                   "failed",
		`{"event":"step","text":"Checking the token"}`:                     "working",
	} {
		if st := readRelaySetup(strings.NewReader(out), func(relaySetupState) {}); st.State != want {
			t.Errorf("%s: %+v", out, st)
		}
	}
	if err := startRelaySetup("two words"); err == nil {
		t.Error("a token with a space")
	}

	// Set up again, it asks about the keys that it no longer uses.
	for out, want := range map[string]relaySetupState{
		`{"event":"ask","ask":"old_keys","count":2}`:                                               {State: "asking", OldKeys: 2},
		`{"event":"ask","ask":"something new","count":2}`:                                          {State: "asking"},
		`{"event":"ask","ask":"old_keys","count":2}` + "\n" + `{"event":"step","text":"Removing"}`: {State: "working", Text: "Removing"},
	} {
		if st := readRelaySetup(strings.NewReader(out), func(relaySetupState) {}); st != want {
			t.Errorf("%s: %+v", out, st)
		}
	}
	r, w := io.Pipe()
	relaySetup.mu.Lock()
	relaySetup.st, relaySetup.answer = relaySetupState{State: "asking", OldKeys: 1}, w
	relaySetup.mu.Unlock()
	got := make(chan string)
	go func() { b, _ := io.ReadAll(r); got <- string(b) }()
	if err := answerRelaySetup(true); err != nil {
		t.Fatal(err)
	}
	if a := <-got; a != "remove\n" || currentRelaySetup().State != "working" {
		t.Errorf("%q %+v", a, currentRelaySetup())
	}
	if err := answerRelaySetup(false); err == nil {
		t.Error("answered twice")
	}
	relaySetup.mu.Lock()
	relaySetup.st = relaySetupState{}
	relaySetup.mu.Unlock()
}
