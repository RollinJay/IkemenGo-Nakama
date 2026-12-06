package main

import (
	"encoding/json"
	"reflect"
	"testing"

	lua "github.com/yuin/gopher-lua"
)

// A script's tournament payload keeps its lists (scores = {2, 1} arrives
// as [2, 1]), sends nested tables as objects and an empty table as {}.
func TestNakamaRPCPayloadArrays(t *testing.T) {
	l := lua.NewState()
	defer l.Close()
	if err := l.DoString(`p = {id = 't1', set = 'W1-1', gen = 3, winner = 'a', scores = {2, 1}, rules = {rounds = 2}, empty = {}}`); err != nil {
		t.Fatal(err)
	}
	out, err := nakamaRPCPayload(l.GetGlobal("p"))
	if err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got["scores"], []any{2.0, 1.0}) {
		t.Errorf("scores = %#v, want [2 1]", got["scores"])
	}
	if !reflect.DeepEqual(got["rules"], map[string]any{"rounds": 2.0}) {
		t.Errorf("rules = %#v, want an object", got["rules"])
	}
	if got["gen"] != 3.0 || got["set"] != "W1-1" || got["winner"] != "a" {
		t.Errorf("fields lost: %s", body)
	}
	// The payload itself: an empty table is the empty object, a list or
	// another value is refused.
	if err := l.DoString(`e = {} lst = {1, 2}`); err != nil {
		t.Fatal(err)
	}
	empty, err := nakamaRPCPayload(l.GetGlobal("e"))
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := json.Marshal(empty); string(b) != "{}" {
		t.Errorf("empty payload = %s, want {}", b)
	}
	if _, err := nakamaRPCPayload(l.GetGlobal("lst")); err == nil {
		t.Error("a list payload was taken")
	}
	if _, err := nakamaRPCPayload(lua.LString("x")); err == nil {
		t.Error("a string payload was taken")
	}
}

// The "rpc" event carries the id, the tag, the decoded answer and the
// server's error code (from the error body newNakamaRPCError reads).
func TestNakamaRPCEventPayload(t *testing.T) {
	ok := nakamaRPCEventPayload("ikemen_tournament_claim", "claim:1", []byte(`{"result":"recorded","set":"W1-1"}`), nil)
	if ok["id"] != "ikemen_tournament_claim" || ok["tag"] != "claim:1" || ok["code"] != int64(0) {
		t.Errorf("success payload %#v", ok)
	}
	answer, _ := ok["answer"].(map[string]any)
	if answer["result"] != "recorded" {
		t.Errorf("answer %#v", ok["answer"])
	}
	err := newNakamaRPCError("ikemen_tournament_claim", 400, []byte(`{"code":9,"message":"The tournament is not running"}`))
	bad := nakamaRPCEventPayload("ikemen_tournament_claim", "", nil, err)
	if bad["code"] != int64(9) {
		t.Errorf("code = %#v, want 9", bad["code"])
	}
	if _, has := bad["answer"]; has {
		t.Errorf("a failed call has an answer: %#v", bad)
	}
	// A failure with no server code (no answer at all) is code 0, and the
	// event's error says what happened.
	none := nakamaRPCEventPayload("ikemen_tournament_floor", "f", nil, errTestNoAnswer{})
	if none["code"] != int64(0) {
		t.Errorf("code without a server error = %#v", none["code"])
	}
}

type errTestNoAnswer struct{}

func (errTestNoAnswer) Error() string { return "timeout" }

// nakama.rpc calls tournament RPCs only, with a table, and says why it did
// not call.
func TestNakamaRPCRefusesOtherIDs(t *testing.T) {
	for _, id := range []string{"ikemen_submit_result", "ikemen_tournament_", "ikemen_lobby_find", "",
		"ikemen_tournament_/../ikemen_submit_result", "ikemen_tournament_floor/x", "ikemen_tournament_floor?x",
		"ikemen_tournament_floor%2F", "ikemen_tournament_Floor", "ikemen_tournament_floor "} {
		if nakamaRPCAllowed(id) {
			t.Errorf("%q allowed", id)
		}
	}
	if !nakamaRPCAllowed("ikemen_tournament_floor") {
		t.Error("ikemen_tournament_floor refused")
	}
	// Phase 4's series RPCs need no change here.
	for _, id := range []string{"ikemen_tournament_series_save", "ikemen_tournament_series_delete", "ikemen_tournament_series_get",
		"ikemen_tournament_series_list", "ikemen_tournament_delete"} {
		if !nakamaRPCAllowed(id) {
			t.Errorf("%s refused", id)
		}
	}
	prev := sys.nakama
	sys.nakama = nil
	defer func() { sys.nakama = prev }()
	l := lua.NewState()
	defer l.Close()
	defer rankedClaims.setListener(nil)
	nakamaScriptInit(l)
	if err := l.DoString(`
		local ok, msg = nakama.rpc('ikemen_submit_result', {})
		assert(ok == false and msg:find('ikemen_tournament_') ~= nil, 'other id: ' .. tostring(msg))
		ok, msg = nakama.rpc('ikemen_tournament_floor', 'x')
		assert(ok == false and msg:find('table') ~= nil, 'string payload: ' .. tostring(msg))
		ok, msg = nakama.rpc('ikemen_tournament_floor', {id = 't'})
		assert(ok == false and msg:find('not connected') ~= nil, 'offline: ' .. tostring(msg))
	`); err != nil {
		t.Fatal(err)
	}
	// A client that is not connected (reconnecting) refuses too.
	sys.nakama = &NakamaClient{}
	if err := l.DoString(`
		local ok, msg = nakama.rpc('ikemen_tournament_floor', {id = 't'})
		assert(ok == false and msg:find('not connected') ~= nil, 'disconnected client: ' .. tostring(msg))
	`); err != nil {
		t.Fatal(err)
	}
}
