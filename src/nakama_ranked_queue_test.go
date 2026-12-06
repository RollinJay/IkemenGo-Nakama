package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestRankedRetryDelay(t *testing.T) {
	want := []time.Duration{0, 5 * time.Second, 15 * time.Second, 60 * time.Second, 60 * time.Second, 60 * time.Second}
	for sends, w := range want {
		if got := rankedRetryDelay(sends); got != w {
			t.Fatalf("after %d sends: %v, want %v", sends, got, w)
		}
	}
}

func testPendingClaim(id string, created int64) rankedPendingClaim {
	return rankedPendingClaim{
		SetID: id, MatchID: id, Set: 1, Winner: "w", UserID: "u",
		Server:  rankedPendingServer{Host: "127.0.0.1", Port: 7350, ServerKey: "defaultkey"},
		Created: created,
	}
}

// The file: written, read back, claims a day old left out, a broken file
// ignored, no claims no file.
func TestRankedPendingFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "save", "ranked_pending.json")
	now := time.Unix(1_800_000_000, 0)
	fresh := testPendingClaim("a.lv", now.Add(-time.Hour).Unix())
	fresh.Sends = 3
	fresh.Server.DeviceID = "profile-device"
	old := testPendingClaim("b.lv#2", now.Add(-25*time.Hour).Unix())
	old.Set = 2
	if err := writeRankedPending(path, []rankedPendingClaim{fresh, old}); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("file: %v %v", info, err)
	}
	claims, expired, err := readRankedPending(path, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(claims) != 1 || claims[0] != fresh {
		t.Fatalf("claims %+v", claims)
	}
	if len(expired) != 1 || expired[0] != old {
		t.Fatalf("expired %+v", expired)
	}
	// No file: no claims, no error.
	if err := writeRankedPending(path, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the file is still there: %v", err)
	}
	if c, e, err := readRankedPending(path, now); err != nil || c != nil || e != nil {
		t.Fatalf("missing file: %v %v %v", c, e, err)
	}
	// Broken files: an error and no claims.
	for _, text := range []string{"{", `{"version": 2, "claims": []}`, `[1, 2]`} {
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if c, _, err := readRankedPending(path, now); err == nil || c != nil {
			t.Fatalf("%q: %v %v", text, c, err)
		}
	}
	// A claim without what sending it needs is left out.
	if err := os.WriteFile(path, []byte(`{"version":1,"claims":[{"set_id":"x"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if c, _, err := readRankedPending(path, now); err != nil || len(c) != 0 {
		t.Fatalf("incomplete claim: %v %v", c, err)
	}
}

func TestClassifyRankedAnswer(t *testing.T) {
	cases := []struct {
		body   string
		err    error
		status string
		final  bool
	}{
		{`{"accepted":true,"status":"open"}`, nil, "open", false},
		{`{"accepted":true,"status":"settled"}`, nil, "settled", true},
		{`{"accepted":true,"status":"disputed","reason":"claims_disagree"}`, nil, "disputed", true},
		{`not json`, nil, "error", false},
		{``, errors.New("dial tcp: connection refused"), "error", false},
		{``, &NakamaRPCError{Code: 14, Message: "unavailable"}, "error", false},
		{``, &NakamaRPCError{Code: 10, Message: "retry"}, "error", false},
		{``, &NakamaRPCError{Code: 16, Message: "no session"}, "error", false},
		{``, &NakamaRPCError{Code: 9, Message: "ranked set x is void: it takes no more claims"}, "void", true},
		{``, &NakamaRPCError{Code: 9, Message: "ranked set x is settled: it takes no more claims"}, "settled", true},
		{``, &NakamaRPCError{Code: 9, Message: "ranked set x#2 is disputed: it takes no more claims"}, "disputed", true},
		{``, &NakamaRPCError{Code: 9, Message: "your claim for this set is already recorded, with the other winner"}, "refused", true},
		{``, &NakamaRPCError{Code: 9, Message: "match m is not a ranked session"}, "refused", true},
		{``, &NakamaRPCError{Code: 7, Message: "you were not a player"}, "refused", true},
		{``, &NakamaRPCError{Code: 5, Message: "no set"}, "refused", true},
		{``, &NakamaRPCError{Code: 3, Message: "bad"}, "refused", true},
	}
	for _, c := range cases {
		status, final := classifyRankedAnswer([]byte(c.body), c.err)
		if status != c.status || final != c.final {
			t.Fatalf("%q %v: %s %v, want %s %v", c.body, c.err, status, final, c.status, c.final)
		}
	}
}

// testQueue is a queue with a clock the test moves and a send that answers
// from a script.
type testQueue struct {
	q       *rankedClaimQueue
	mu      sync.Mutex
	now     time.Time
	sent    []string
	answers []string // "" for no answer (an error)
	events  chan rankedAnswer
}

func newTestQueue(t *testing.T, path string, answers ...string) *testQueue {
	return newTestQueueOf(t, &rankedClaimQueue{path: path}, answers...)
}

// newTestQueueOf is newTestQueue for a queue made by the test (the
// tournament queue's kind and classify, for example).
func newTestQueueOf(t *testing.T, q *rankedClaimQueue, answers ...string) *testQueue {
	tq := &testQueue{now: time.Unix(1_800_000_000, 0), answers: answers, events: make(chan rankedAnswer, 32)}
	tq.q = q
	tq.q.now = func() time.Time {
		tq.mu.Lock()
		defer tq.mu.Unlock()
		return tq.now
	}
	tq.q.send = func(c *rankedQueued) ([]byte, error) {
		tq.mu.Lock()
		defer tq.mu.Unlock()
		tq.sent = append(tq.sent, c.SetID)
		if len(tq.answers) == 0 {
			return nil, errors.New("no answer")
		}
		a := tq.answers[0]
		tq.answers = tq.answers[1:]
		if a == "" {
			return nil, errors.New("connection refused")
		}
		return []byte(a), nil
	}
	tq.q.setListener(func(a rankedAnswer) { tq.events <- a })
	return tq
}

func (tq *testQueue) advance(d time.Duration) {
	tq.mu.Lock()
	tq.now = tq.now.Add(d)
	tq.mu.Unlock()
	tq.q.kickWorker()
}

func (tq *testQueue) event(t *testing.T) rankedAnswer {
	t.Helper()
	select {
	case a := <-tq.events:
		return a
	case <-time.After(5 * time.Second):
		t.Fatalf("no answer")
	}
	return rankedAnswer{}
}

func (tq *testQueue) noEvent(t *testing.T) {
	t.Helper()
	select {
	case a := <-tq.events:
		t.Fatalf("unexpected send: %+v", a)
	case <-time.After(150 * time.Millisecond):
	}
}

// A claim goes at once, then 5, 15 and 60 seconds later, kept in the file
// meanwhile, until its answer is final.
func TestRankedClaimQueueSchedule(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ranked_pending.json")
	tq := newTestQueue(t, path, `{"status":"open"}`, "", "", `{"status":"open"}`, `{"status":"settled","result":{"won":true}}`)
	tq.q.add(testPendingClaim("s.lv", 0), nil)
	if a := tq.event(t); a.Status != "open" || a.Final || a.Sends != 1 {
		t.Fatalf("first send: %+v", a)
	}
	if c, _, _ := readRankedPending(path, tq.now); len(c) != 1 || c[0].Sends != 1 {
		t.Fatalf("file after the first send: %+v", c)
	}
	tq.advance(4 * time.Second)
	tq.noEvent(t)
	tq.advance(time.Second)
	if a := tq.event(t); a.Status != "error" || a.Final || a.Sends != 2 {
		t.Fatalf("after 5 s: %+v", a)
	}
	tq.advance(14 * time.Second)
	tq.noEvent(t)
	tq.advance(time.Second)
	if a := tq.event(t); a.Status != "error" || a.Sends != 3 {
		t.Fatalf("after 15 s more: %+v", a)
	}
	tq.advance(59 * time.Second)
	tq.noEvent(t)
	tq.advance(time.Second)
	if a := tq.event(t); a.Status != "open" || a.Sends != 4 {
		t.Fatalf("after 60 s more: %+v", a)
	}
	// Connecting again sends it at once.
	tq.q.reconnected()
	a := tq.event(t)
	if a.Status != "settled" || !a.Final || a.Sends != 5 {
		t.Fatalf("after reconnecting: %+v", a)
	}
	if p := a.luaPayload(); p["set_id"] != "s.lv" || p["final"] != true || p["status"] != "settled" {
		t.Fatalf("payload %v", p)
	}
	if len(tq.q.pending()) != 0 {
		t.Fatalf("still queued: %+v", tq.q.pending())
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the file is still there: %v", err)
	}
}

// Claims left by an earlier run go when the game starts; those a day old
// are dropped, and so is a claim that becomes a day old.
func TestRankedClaimQueueResume(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ranked_pending.json")
	now := time.Unix(1_800_000_000, 0)
	keep := testPendingClaim("keep.lv", now.Add(-23*time.Hour-59*time.Minute).Unix())
	keep.Sends = 7
	old := testPendingClaim("old.lv", now.Add(-48*time.Hour).Unix())
	if err := writeRankedPending(path, []rankedPendingClaim{keep, old}); err != nil {
		t.Fatal(err)
	}
	tq := newTestQueue(t, path, `{"status":"open"}`)
	tq.q.resume()
	a := tq.event(t)
	if a.SetID != "keep.lv" || a.Status != "open" || a.Sends != 8 {
		t.Fatalf("resumed: %+v", a)
	}
	if c, _, _ := readRankedPending(path, now); len(c) != 1 || c[0].SetID != "keep.lv" {
		t.Fatalf("file: %+v", c)
	}
	// Its next send would come after its day: it is dropped instead.
	tq.advance(60 * time.Second)
	if a := tq.event(t); a.Status != "expired" || !a.Final {
		t.Fatalf("a day old: %+v", a)
	}
	if len(tq.q.pending()) != 0 {
		t.Fatalf("still queued")
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the file is still there: %v", err)
	}
	// A broken file is ignored.
	if err := os.WriteFile(path, []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	tq2 := newTestQueue(t, path)
	tq2.q.resume()
	tq2.noEvent(t)
	if len(tq2.q.pending()) != 0 {
		t.Fatalf("claims from a broken file")
	}
	// ... and replaced at the next change.
	tq2.answers = []string{`{"status":"disputed"}`}
	tq2.q.add(testPendingClaim("new.lv", 0), nil)
	if a := tq2.event(t); a.Status != "disputed" || !a.Final {
		t.Fatalf("new claim: %+v", a)
	}
}

// A claim of the same set (from the same account) replaces the queued one.
func TestRankedClaimQueueReplaces(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ranked_pending.json")
	tq := newTestQueue(t, path, `{"status":"open"}`, `{"status":"open"}`)
	tq.q.add(testPendingClaim("s.lv", 0), nil)
	tq.event(t)
	tq.q.add(testPendingClaim("s.lv", 0), nil)
	tq.event(t)
	if p := tq.q.pending(); len(p) != 1 || p[0].Sends != 1 {
		t.Fatalf("pending %+v", p)
	}
}

func testTournamentClaim(set string, gen int, created int64) rankedPendingClaim {
	return rankedPendingClaim{
		SetID: tournamentSetID(RankedSetTournament{ID: "t1", Set: set, Gen: gen}), MatchID: "t1",
		Winner: "a", UserID: "u", Kind: "tournament",
		Tournament: &tournamentClaimInfo{ID: "t1", Set: set, Gen: gen, Winner: "a", Scores: []int{2, 1}},
		Server:     rankedPendingServer{Host: "127.0.0.1", Port: 7350, ServerKey: "defaultkey"},
		Created:    created,
	}
}

// testTournamentQueue is a tournament queue (its kind, file name, RPC and
// classify) on a file of the test's.
func testTournamentQueue(path string) *rankedClaimQueue {
	return &rankedClaimQueue{
		kind: tournamentClaims.kind, name: tournamentClaims.name, call: tournamentClaims.call,
		classify: tournamentClaims.classify, path: path,
	}
}

// Each queue has its own file in save/: the ranked queue keeps
// ranked_pending.json, tournament sets go to tournament_claims.json (not
// the setups' tournament_pending.json).
func TestClaimQueueFileNames(t *testing.T) {
	if got := rankedClaims.fileName(); got != "ranked_pending.json" {
		t.Errorf("ranked queue file %q", got)
	}
	if got := (&rankedClaimQueue{}).fileName(); got != "ranked_pending.json" {
		t.Errorf("a queue with no name: %q", got)
	}
	if got := tournamentClaims.fileName(); got != "tournament_claims.json" {
		t.Errorf("tournament queue file %q", got)
	}
	if rankedClaims.rpcID() != "ikemen_submit_result" || tournamentClaims.rpcID() != "ikemen_tournament_claim" {
		t.Errorf("rpc ids %q %q", rankedClaims.rpcID(), tournamentClaims.rpcID())
	}
	if rankedClaims.label() != "Ranked" || tournamentClaims.label() != "Tournament" {
		t.Errorf("labels %q %q", rankedClaims.label(), tournamentClaims.label())
	}
}

// A tournament claim keeps its kind and set through the file (version 1),
// and its payload is ikemen_tournament_claim's. One without its set is
// left out, and the score is left out after a forfeit.
func TestTournamentClaimFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "save", "tournament_claims.json")
	now := time.Unix(1_800_000_000, 0)
	c := testTournamentClaim("W1-1", 3, now.Add(-time.Hour).Unix())
	if err := writeRankedPending(path, []rankedPendingClaim{c}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"version": 1`) || !strings.Contains(string(data), `"kind": "tournament"`) {
		t.Fatalf("file %s", data)
	}
	claims, _, err := readRankedPending(path, now)
	if err != nil || len(claims) != 1 {
		t.Fatalf("read %v %v", claims, err)
	}
	got := claims[0]
	if got.Kind != "tournament" || got.SetID != "t:t1:W1-1:3" || got.Tournament == nil ||
		!reflect.DeepEqual(*got.Tournament, *c.Tournament) {
		t.Fatalf("read back %+v %+v", got, got.Tournament)
	}
	body, err := json.Marshal(got.tournamentClaim())
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != `{"id":"t1","set":"W1-1","gen":3,"winner":"a","scores":[2,1]}` {
		t.Fatalf("payload %s", body)
	}
	forfeit := c
	forfeit.Tournament = &tournamentClaimInfo{ID: "t1", Set: "W1-1", Gen: 3, Winner: "b"}
	if body, _ := json.Marshal(forfeit.tournamentClaim()); string(body) != `{"id":"t1","set":"W1-1","gen":3,"winner":"b"}` {
		t.Fatalf("forfeit payload %s", body)
	}
	// A ranked claim has neither field in the file.
	if body, _ := json.Marshal(testPendingClaim("r.lv", 1)); strings.Contains(string(body), "kind") || strings.Contains(string(body), "tournament") {
		t.Fatalf("ranked claim %s", body)
	}
	// A tournament claim without what sending it needs is left out.
	broken := c
	broken.Tournament = nil
	half := c
	half.Tournament = &tournamentClaimInfo{ID: "t1", Set: "W1-1"}
	if err := writeRankedPending(path, []rankedPendingClaim{broken, half}); err != nil {
		t.Fatal(err)
	}
	if claims, _, err := readRankedPending(path, now); err != nil || len(claims) != 0 {
		t.Fatalf("incomplete tournament claims: %+v %v", claims, err)
	}
}

func TestClassifyTournamentAnswer(t *testing.T) {
	cases := []struct {
		body   string
		err    error
		status string
		final  bool
	}{
		{`{"result":"recorded","set":"W1-1","gen":1}`, nil, "recorded", true},
		{`{"result":"recorded","already":true}`, nil, "recorded", true},
		{`{"result":"disputed"}`, nil, "disputed", true},
		{`{"result":"superseded","reason":"changed"}`, nil, "superseded", true},
		{`{"result":"superseded","reason":"recorded","winner":"b"}`, nil, "superseded", true},
		{`{"result":"waiting"}`, nil, "waiting", false},
		{`{"result":"waiting","already":true}`, nil, "waiting", false},
		{`{}`, nil, "error", false},
		{`not json`, nil, "error", false},
		{``, errors.New("dial tcp: connection refused"), "error", false},
		{``, &NakamaRPCError{Code: 3, Message: "winner must be a or b"}, "refused", true},
		{``, &NakamaRPCError{Code: 5, Message: "no tournament"}, "refused", true},
		{``, &NakamaRPCError{Code: 7, Message: "not a player"}, "refused", true},
		{``, &NakamaRPCError{Code: 9, Message: "The tournament is not running"}, "refused", true},
		{``, &NakamaRPCError{Code: 8, Message: "too many requests"}, "error", false},
		{``, &NakamaRPCError{Code: 10, Message: "aborted"}, "error", false},
		{``, &NakamaRPCError{Code: 14, Message: "unavailable"}, "error", false},
		{``, &NakamaRPCError{Code: 16, Message: "no session"}, "error", false},
	}
	for _, c := range cases {
		status, final := classifyTournamentAnswer([]byte(c.body), c.err)
		if status != c.status || final != c.final {
			t.Fatalf("%q %v: %s %v, want %s %v", c.body, c.err, status, final, c.status, c.final)
		}
	}
}

// A tournament claim that waits for the other player's goes again at the
// ranked delays; recorded ends it and empties the file. The answers carry
// the set (tournament_result's id, set, gen and the server's answer).
func TestTournamentClaimQueueWaitingThenRecorded(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tournament_claims.json")
	tq := newTestQueueOf(t, testTournamentQueue(path), `{"result":"waiting"}`, `{"result":"waiting","already":true}`,
		`{"result":"recorded"}`)
	tq.q.add(testTournamentClaim("W1-1", 1, 0), nil)
	a := tq.event(t)
	if a.Status != "waiting" || a.Final || a.Sends != 1 || a.Tournament == nil || a.Tournament.Set != "W1-1" {
		t.Fatalf("first send: %+v", a)
	}
	p := a.tournamentLuaPayload()
	if p["set_id"] != "t:t1:W1-1:1" || p["id"] != "t1" || p["set"] != "W1-1" || p["gen"] != 1 || p["status"] != "waiting" ||
		p["final"] != false || p["sends"] != 1 {
		t.Fatalf("payload %v", p)
	}
	if answer, _ := p["answer"].(map[string]any); answer["result"] != "waiting" {
		t.Fatalf("payload answer %v", p["answer"])
	}
	if c, _, _ := readRankedPending(path, tq.now); len(c) != 1 || c[0].Kind != "tournament" {
		t.Fatalf("file after waiting: %+v", c)
	}
	tq.advance(4 * time.Second)
	tq.noEvent(t)
	tq.advance(time.Second)
	if a := tq.event(t); a.Status != "waiting" || a.Final || a.Sends != 2 {
		t.Fatalf("after 5 s: %+v", a)
	}
	tq.advance(15 * time.Second)
	if a := tq.event(t); a.Status != "recorded" || !a.Final || a.Sends != 3 {
		t.Fatalf("after 15 s more: %+v", a)
	}
	if len(tq.q.pending()) != 0 {
		t.Fatalf("still queued: %+v", tq.q.pending())
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the file is still there: %v", err)
	}
	// A refusal ends a claim too.
	tq.q.mu.Lock()
	tq.q.send = func(c *rankedQueued) ([]byte, error) {
		return nil, &NakamaRPCError{Code: 7, Message: "not a player"}
	}
	tq.q.mu.Unlock()
	tq.q.add(testTournamentClaim("W1-2", 1, 0), nil)
	if a := tq.event(t); a.Status != "refused" || !a.Final {
		t.Fatalf("refused: %+v", a)
	}
}

// Tournament claims left by an earlier run go when the game starts; a
// ranked claim in the tournament file (or a tournament claim in the
// ranked file) is never sent by the other queue.
func TestTournamentClaimQueueResume(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "tournament_claims.json")
	now := time.Unix(1_800_000_000, 0)
	keep := testTournamentClaim("W2-1", 4, now.Add(-time.Hour).Unix())
	keep.Sends = 2
	stray := testPendingClaim("r.lv", now.Add(-time.Hour).Unix())
	if err := writeRankedPending(path, []rankedPendingClaim{keep, stray}); err != nil {
		t.Fatal(err)
	}
	tq := newTestQueueOf(t, testTournamentQueue(path), `{"result":"recorded"}`)
	tq.q.resume()
	a := tq.event(t)
	if a.SetID != "t:t1:W2-1:4" || a.Status != "recorded" || !a.Final || a.Sends != 3 {
		t.Fatalf("resumed: %+v", a)
	}
	tq.noEvent(t)
	if len(tq.q.pending()) != 0 {
		t.Fatalf("still queued: %+v", tq.q.pending())
	}
	tq.mu.Lock()
	sent := append([]string(nil), tq.sent...)
	tq.mu.Unlock()
	if len(sent) != 1 || sent[0] != "t:t1:W2-1:4" {
		t.Fatalf("sent %v", sent)
	}

	rpath := filepath.Join(dir, "ranked_pending.json")
	if err := writeRankedPending(rpath, []rankedPendingClaim{testTournamentClaim("W2-2", 1, now.Add(-time.Hour).Unix())}); err != nil {
		t.Fatal(err)
	}
	rq := newTestQueue(t, rpath, `{"status":"settled"}`)
	rq.q.resume()
	rq.noEvent(t)
	if len(rq.q.pending()) != 0 {
		t.Fatalf("the ranked queue took a tournament claim: %+v", rq.q.pending())
	}
}
