package main

// Region priority searches (nakama_search.go): the first ticket, the
// replacement of tickets as the stages widen, and the races with matches,
// cancels and the server's answers. The connection is a net.Pipe whose
// output is read from the write queue; the timers and the clock are fakes.

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeSearchTimer struct {
	at      time.Time
	fn      func()
	stopped bool
}

func (t *fakeSearchTimer) Stop() bool { t.stopped = true; return true }

type fakeSearchClock struct {
	mu     sync.Mutex
	now    time.Time
	timers []*fakeSearchTimer
}

func (c *fakeSearchClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeSearchClock) After(d time.Duration, fn func()) searchTimer {
	c.mu.Lock()
	defer c.mu.Unlock()
	t := &fakeSearchTimer{at: c.now.Add(d), fn: fn}
	c.timers = append(c.timers, t)
	return t
}

// advance moves the clock and fires the timers that are due, in order.
func (c *fakeSearchClock) advance(d time.Duration) {
	c.mu.Lock()
	end := c.now.Add(d)
	c.mu.Unlock()
	for {
		c.mu.Lock()
		var next *fakeSearchTimer
		for _, t := range c.timers {
			if !t.stopped && !t.at.After(end) && (next == nil || t.at.Before(next.at)) {
				next = t
			}
		}
		if next == nil {
			c.now = end
			c.mu.Unlock()
			return
		}
		next.stopped = true
		if next.at.After(c.now) {
			c.now = next.at
		}
		c.mu.Unlock()
		next.fn()
	}
}

func (c *fakeSearchClock) live() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for _, t := range c.timers {
		if !t.stopped {
			n++
		}
	}
	return n
}

type searchEnv struct {
	t      *testing.T
	n      *NakamaClient
	clock  *fakeSearchClock
	events []NakamaEvent
	evMu   sync.Mutex
	rpcs   int
}

// newSearchEnv makes a connected client whose rules RPC answers with reply
// (or fails with err).
func newSearchEnv(t *testing.T, reply string, err error) *searchEnv {
	t.Helper()
	a, b := net.Pipe()
	t.Cleanup(func() { a.Close(); b.Close() })
	e := &searchEnv{t: t, clock: &fakeSearchClock{now: time.Unix(1800000000, 0)}}
	n := &NakamaClient{conn: a, writeQueue: make(chan []byte, 64), closed: make(chan struct{})}
	n.cfg.Region = "us-west"
	n.searchNow = e.clock.Now
	n.searchAfter = e.clock.After
	n.searchGo = func(f func()) { f() }
	n.regionRPC = func(context.Context) ([]byte, error) {
		e.rpcs++
		if err != nil {
			return nil, err
		}
		return []byte(reply), nil
	}
	n.SetEventHandler(func(ev NakamaEvent) {
		e.evMu.Lock()
		e.events = append(e.events, ev)
		e.evMu.Unlock()
	})
	e.n = n
	return e
}

type sentEnvelope struct {
	cid    string
	field  string
	ticket string // matchmaker_remove
	query  string
	str    map[string]string
}

func (e *searchEnv) next() (sentEnvelope, bool) {
	e.t.Helper()
	select {
	case body := <-e.n.writeQueue:
		var raw map[string]json.RawMessage
		if err := json.Unmarshal(body, &raw); err != nil {
			e.t.Fatal(err)
		}
		var out sentEnvelope
		_ = json.Unmarshal(raw["cid"], &out.cid)
		if v, ok := raw["matchmaker_add"]; ok {
			out.field = "add"
			var p struct {
				Query string            `json:"query"`
				Str   map[string]string `json:"string_properties"`
			}
			_ = json.Unmarshal(v, &p)
			out.query, out.str = p.Query, p.Str
		} else if v, ok := raw["matchmaker_remove"]; ok {
			out.field = "remove"
			var p struct {
				Ticket string `json:"ticket"`
			}
			_ = json.Unmarshal(v, &p)
			out.ticket = p.Ticket
		} else {
			out.field = string(body)
		}
		return out, true
	default:
		return sentEnvelope{}, false
	}
}

func (e *searchEnv) must(field string) sentEnvelope {
	e.t.Helper()
	s, ok := e.next()
	if !ok || s.field != field {
		e.t.Fatalf("want a %s, got %+v (sent: %v)", field, s, ok)
	}
	return s
}

func (e *searchEnv) none() {
	e.t.Helper()
	if s, ok := e.next(); ok {
		e.t.Fatalf("nothing should be sent, got %+v", s)
	}
}

func (e *searchEnv) reply(msg string) { e.n.handleJSON([]byte(msg)) }

func (e *searchEnv) ack(cid, ticket string) {
	e.reply(`{"cid":"` + cid + `","matchmaker_ticket":{"ticket":"` + ticket + `"}}`)
}

func (e *searchEnv) removed(cid string) { e.reply(`{"cid":"` + cid + `"}`) }

func (e *searchEnv) removeFailed(cid string) {
	e.reply(`{"cid":"` + cid + `","error":{"code":3,"message":"Matchmaker ticket not found"}}`)
}

func (e *searchEnv) matched(ticket string) {
	e.reply(`{"matchmaker_matched":{"ticket":"` + ticket + `","match_id":"m1","users":[],"self":{"presence":{"session_id":"s"}}}}`)
}

func (e *searchEnv) errors() int {
	e.evMu.Lock()
	defer e.evMu.Unlock()
	n := 0
	for _, ev := range e.events {
		if ev.Type == "error" {
			n++
		}
	}
	return n
}

const regionRulesDefault = `{"version":1,"own_seconds":20,"nearby_seconds":20,"open":"allowed","enforced":false}`

func (e *searchEnv) start(search string) sentEnvelope {
	e.t.Helper()
	if err := e.n.Matchmake(NakamaMatchmakerRequest{Mode: "unranked", Game: "g", GameBuild: "b", RegionSearch: search}); err != nil {
		e.t.Fatal(err)
	}
	return e.must("add")
}

// The first ticket goes out at once, keeps today's region term and carries
// the inputs outside its query; the search id is the same on every ticket
// of one search and new for the next search. The full flow then replaces
// the ticket at 21 s (near) and 41 s (world), and stops there.
func TestRegionSearchFlow(t *testing.T) {
	e := newSearchEnv(t, regionRulesDefault, nil)
	first := e.start("")
	if !strings.Contains(first.query, "+properties.region:us-west") || strings.Contains(first.query, "region_") {
		t.Fatalf("first query: %s", first.query)
	}
	id := first.str["region_search_id"]
	if first.str["region_client"] != "1" || first.str["region_search"] != "priority" || first.str["region_stage"] != "own" || len(id) != 16 {
		t.Fatalf("first inputs: %v", first.str)
	}
	if st := e.n.Status(); !st.Matchmaking || st.SearchStage != "own" || st.SearchForced != "" {
		t.Fatalf("status before the ack: %+v", st)
	}
	e.ack(first.cid, "T1")
	if e.n.ticket != "T1" || e.rpcs != 1 {
		t.Fatalf("ticket %q, rpcs %d", e.n.ticket, e.rpcs)
	}
	e.clock.advance(20 * time.Second)
	e.none()
	e.clock.advance(time.Second) // 21 s
	rm := e.must("remove")
	if rm.ticket != "T1" {
		t.Fatalf("removed %q", rm.ticket)
	}
	e.none() // never two live tickets: the add waits for the answer
	if st := e.n.Status(); !st.Matchmaking {
		t.Fatal("Matchmaking false between tickets")
	}
	e.removed(rm.cid)
	near := e.must("add")
	if near.str["region_stage"] != "near" || near.str["region_search_id"] != id || !strings.Contains(near.query, "+properties.region:us-west") {
		t.Fatalf("near ticket: %v %s", near.str, near.query)
	}
	if st := e.n.Status(); !st.Matchmaking || st.SearchStage != "near" {
		t.Fatalf("status in the gap: %+v", st)
	}
	e.ack(near.cid, "T2")
	e.clock.advance(19 * time.Second) // 40 s
	e.none()
	e.clock.advance(time.Second) // 41 s
	rm = e.must("remove")
	e.removed(rm.cid)
	world := e.must("add")
	if world.str["region_stage"] != "world" || world.str["region_search_id"] != id {
		t.Fatalf("world ticket: %v", world.str)
	}
	e.ack(world.cid, "T3")
	e.clock.advance(10 * time.Minute)
	e.none()
	if e.errors() != 0 {
		t.Fatalf("%d errors", e.errors())
	}
	e.matched("T3")
	e.none()
	if st := e.n.Status(); st.Matchmaking || st.SearchStage != "" {
		t.Fatalf("status after the match: %+v", st)
	}
	// The next search: a new id; the rules are kept for the connection.
	again := e.start("")
	if again.str["region_search_id"] == id || e.rpcs != 1 {
		t.Fatalf("second search id %q (first %q), rpcs %d", again.str["region_search_id"], id, e.rpcs)
	}
}

// A match before the timer: nothing is removed, no timer stays.
func TestRegionSearchMatchedBeforeTimer(t *testing.T) {
	e := newSearchEnv(t, regionRulesDefault, nil)
	first := e.start("")
	e.ack(first.cid, "T1")
	e.matched("T1")
	e.none()
	if e.clock.live() != 0 {
		t.Fatalf("%d timers left", e.clock.live())
	}
	e.clock.advance(time.Minute)
	e.none()
}

// A remove the server answers with an error (the ticket was matched a
// moment ago): no error reaches the game; the match ends the search, or
// after 5 s without one the next ticket goes.
func TestRegionSearchRemoveFails(t *testing.T) {
	e := newSearchEnv(t, regionRulesDefault, nil)
	first := e.start("")
	e.ack(first.cid, "T1")
	e.clock.advance(21 * time.Second)
	rm := e.must("remove")
	e.removeFailed(rm.cid)
	e.none()
	if e.errors() != 0 || e.n.Status().LastError != "" {
		t.Fatalf("remove error reported: %d %q", e.errors(), e.n.Status().LastError)
	}
	e.matched("T1")
	e.clock.advance(time.Minute)
	e.none()

	e = newSearchEnv(t, regionRulesDefault, nil)
	first = e.start("")
	e.ack(first.cid, "T1")
	e.clock.advance(21 * time.Second)
	rm = e.must("remove")
	e.removeFailed(rm.cid)
	e.clock.advance(4 * time.Second)
	e.none()
	e.clock.advance(time.Second)
	if near := e.must("add"); near.str["region_stage"] != "near" {
		t.Fatalf("after the wait: %v", near.str)
	}
	if e.errors() != 0 {
		t.Fatal("error reported")
	}
}

// A late match of the old ticket removes the live one.
func TestRegionSearchLateMatch(t *testing.T) {
	e := newSearchEnv(t, regionRulesDefault, nil)
	first := e.start("")
	e.ack(first.cid, "T1")
	e.clock.advance(21 * time.Second)
	rm := e.must("remove")
	e.removed(rm.cid)
	near := e.must("add")
	e.ack(near.cid, "T2")
	e.matched("T1")
	got := e.must("remove")
	if got.ticket != "T2" {
		t.Fatalf("removed %q, want T2", got.ticket)
	}
	// Its answer is dropped, an error too.
	e.removeFailed(got.cid)
	e.none()
	if e.errors() != 0 {
		t.Fatal("the quiet remove's error was reported")
	}
}

// A match while an add is unanswered: its ticket is removed when it arrives.
func TestRegionSearchMatchedDuringAdd(t *testing.T) {
	e := newSearchEnv(t, regionRulesDefault, nil)
	first := e.start("")
	e.ack(first.cid, "T1")
	e.clock.advance(21 * time.Second)
	rm := e.must("remove")
	e.removed(rm.cid)
	near := e.must("add")
	e.matched("T1")
	e.none()
	e.ack(near.cid, "T2")
	if got := e.must("remove"); got.ticket != "T2" {
		t.Fatalf("removed %q", got.ticket)
	}
	if e.n.ticket != "" {
		t.Fatalf("stray ticket kept as the live one: %q", e.n.ticket)
	}
}

// A cancel before the ack: the ticket is removed when it arrives; the
// answer to that remove is dropped.
func TestRegionSearchCancelBeforeAck(t *testing.T) {
	e := newSearchEnv(t, regionRulesDefault, nil)
	first := e.start("")
	if err := e.n.CancelMatchmaking(); err != nil {
		t.Fatal(err)
	}
	e.none()
	if e.n.Status().Matchmaking {
		t.Fatal("still matchmaking after the cancel")
	}
	e.ack(first.cid, "T1")
	rm := e.must("remove")
	if rm.ticket != "T1" {
		t.Fatalf("removed %q", rm.ticket)
	}
	e.removeFailed(rm.cid)
	if e.errors() != 0 {
		t.Fatal("the dropped remove's error was reported")
	}
	e.clock.advance(time.Minute)
	e.none()
	// A cancel with a live ticket removes it.
	second := e.start("")
	e.ack(second.cid, "T2")
	_ = e.n.CancelMatchmaking()
	if got := e.must("remove"); got.ticket != "T2" {
		t.Fatalf("removed %q", got.ticket)
	}
}

// Timer fires while a remove is unanswered coalesce into one add.
func TestRegionSearchTimersCoalesce(t *testing.T) {
	e := newSearchEnv(t, regionRulesDefault, nil)
	first := e.start("")
	e.ack(first.cid, "T1")
	e.clock.advance(21 * time.Second)
	rm := e.must("remove")
	e.n.searchTimerFired(e.n.search, regionStep{regionStageWorld, 40 * time.Second})
	e.n.searchTimerFired(e.n.search, regionStep{regionStageNear, 20 * time.Second})
	e.none()
	e.removed(rm.cid)
	if got := e.must("add"); got.str["region_stage"] != "world" {
		t.Fatalf("coalesced add asks %q", got.str["region_stage"])
	}
	e.none()
}

// A server whose modules predate region priority (the RPC is missing): one
// ticket, as before, and no stage on the screen.
func TestRegionSearchLegacyServer(t *testing.T) {
	e := newSearchEnv(t, "", &NakamaRPCError{ID: nakamaRegionInfoRPC, Status: http.StatusNotFound, Code: 5, Message: "not found"})
	first := e.start("open")
	e.ack(first.cid, "T1")
	if st := e.n.Status(); st.SearchStage != "" || !st.Matchmaking {
		t.Fatalf("legacy status: %+v", st)
	}
	e.clock.advance(5 * time.Minute)
	e.none()
	// A new search replaces the running one (its ticket is removed first);
	// the rules are cached, so it asks nothing.
	if err := e.n.Matchmake(NakamaMatchmakerRequest{Mode: "unranked", Game: "g", GameBuild: "b"}); err != nil {
		t.Fatal(err)
	}
	if rm := e.must("remove"); rm.ticket != "T1" {
		t.Fatalf("replaced search removed %q", rm.ticket)
	}
	e.must("add")
	if e.rpcs != 1 {
		t.Fatalf("rpcs %d", e.rpcs)
	}
}

// Any other RPC error: the default waits, re-sends even for OPEN (a server
// that turned OPEN off may have clamped it), asked again at the step, not
// cached.
func TestRegionSearchRulesUnknown(t *testing.T) {
	e := newSearchEnv(t, "", errors.New("timeout"))
	first := e.start("open")
	if first.str["region_stage"] != "world" || first.str["region_search"] != "open" {
		t.Fatalf("OPEN first ticket: %v", first.str)
	}
	e.ack(first.cid, "T1")
	e.clock.advance(21 * time.Second)
	rm := e.must("remove")
	e.removed(rm.cid)
	if got := e.must("add"); got.str["region_stage"] != "world" {
		t.Fatalf("OPEN re-send asks %q", got.str["region_stage"])
	}
	if e.rpcs != 2 {
		t.Fatalf("rules not asked again at the step: rpcs %d", e.rpcs)
	}
	e.n.CancelMatchmaking()
	e.start("")
	if e.rpcs != 3 {
		t.Fatalf("rules cached after an error: rpcs %d", e.rpcs)
	}
}

// OPEN on a server that allows it, and any search under "only": one ticket.
// Under "off" an OPEN search follows the stages, which the screen shows.
func TestRegionSearchOpenOnlyOff(t *testing.T) {
	e := newSearchEnv(t, regionRulesDefault, nil)
	first := e.start("open")
	e.ack(first.cid, "T1")
	e.clock.advance(5 * time.Minute)
	e.none()

	e = newSearchEnv(t, `{"version":1,"own_seconds":20,"nearby_seconds":20,"open":"only","enforced":false}`, nil)
	first = e.start("")
	e.ack(first.cid, "T1")
	if st := e.n.Status(); st.SearchForced != "only" {
		t.Fatalf("only status: %+v", st)
	}
	e.clock.advance(5 * time.Minute)
	e.none()
	// The rules are known now: the next search asks for worldwide at once.
	_ = e.n.CancelMatchmaking()
	e.must("remove")
	if got := e.start(""); got.str["region_stage"] != "world" {
		t.Fatalf("second search under only asks %q", got.str["region_stage"])
	}

	e = newSearchEnv(t, `{"version":1,"own_seconds":10,"nearby_seconds":0,"open":"off","enforced":true}`, nil)
	first = e.start("open")
	e.ack(first.cid, "T1")
	// Its first ticket asked for worldwide before the rules came; the
	// server holds it in its own region, and the screen says so.
	if st := e.n.Status(); st.SearchForced != "off" || st.SearchStage != "own" {
		t.Fatalf("off status after its rules came: %+v", st)
	}
	e.clock.advance(11 * time.Second)
	rm := e.must("remove")
	e.removed(rm.cid)
	resend := e.must("add")
	if resend.str["region_stage"] != "world" || resend.str["region_search"] != "open" {
		t.Fatalf("off re-send: %v", resend.str)
	}
	e.ack(resend.cid, "T2")
	_ = e.n.CancelMatchmaking()
	e.must("remove")
	if got := e.start("open"); got.str["region_stage"] != "own" {
		t.Fatalf("OPEN under a known off asks %q", got.str["region_stage"])
	}
	if st := e.n.Status(); st.SearchStage != "own" || st.SearchForced != "off" {
		t.Fatalf("off status: %+v", st)
	}
	// MY REGION FIRST under "off": the rule changes nothing for this player.
	_ = e.n.CancelMatchmaking()
	if st := e.n.Status(); st.SearchStage != "" {
		t.Fatalf("status after the cancel: %+v", st)
	}
	e.start("")
	if st := e.n.Status(); st.SearchStage != "own" || st.SearchForced != "" {
		t.Fatalf("off status of MY REGION FIRST: %+v", st)
	}
}

// The server refuses a ticket: the error is reported and the search ends.
func TestRegionSearchAddError(t *testing.T) {
	e := newSearchEnv(t, regionRulesDefault, nil)
	first := e.start("")
	e.reply(`{"cid":"` + first.cid + `","error":{"code":3,"message":"refused"}}`)
	if e.errors() != 1 || e.n.Status().Matchmaking {
		t.Fatalf("errors %d, matchmaking %v", e.errors(), e.n.Status().Matchmaking)
	}
	e.clock.advance(time.Minute)
	e.none()
}

// Region "" and test AI: today's single ticket, byte for byte, and no
// search, timer or RPC.
func TestRegionSearchTodayTicket(t *testing.T) {
	const want = `{"count_multiple":1,"max_count":2,"min_count":2,"numeric_properties":{"elo":0,"elo_range":100},` +
		`"query":"+properties.build:b +properties.game:g +properties.mode:unranked +properties.ranked_best_of:3 +properties.ranked_switch_sides:false +properties.ranked_winner_keeps_selection:false",` +
		`"string_properties":{"build":"b","game":"g","mode":"unranked","qm_client":"1","ranked_best_of":"3","ranked_client":"2","ranked_switch_sides":"false","ranked_winner_keeps_selection":"false","region":""}}`
	check := func(e *searchEnv, want string) {
		t.Helper()
		body := <-e.n.writeQueue
		var raw map[string]json.RawMessage
		if err := json.Unmarshal(body, &raw); err != nil {
			t.Fatal(err)
		}
		if got := string(raw["matchmaker_add"]); got != want {
			t.Errorf("ticket\n got %s\nwant %s", got, want)
		}
		if e.n.search != nil || e.rpcs != 0 || e.clock.live() != 0 {
			t.Errorf("search %v, rpcs %d, timers %d", e.n.search, e.rpcs, e.clock.live())
		}
	}
	e := newSearchEnv(t, regionRulesDefault, nil)
	e.n.cfg.Region = ""
	if err := e.n.Matchmake(NakamaMatchmakerRequest{Mode: "unranked", Game: "g", GameBuild: "b", EloRange: 100, RegionSearch: "open"}); err != nil {
		t.Fatal(err)
	}
	check(e, want)

	saved := sys.testAIFlag
	t.Cleanup(func() { sys.testAIFlag = saved })
	sys.testAIFlag.on, sys.testAIFlag.level = true, 4
	e = newSearchEnv(t, regionRulesDefault, nil)
	if err := e.n.Matchmake(NakamaMatchmakerRequest{Mode: "unranked", Game: "g", GameBuild: "b", EloRange: 100}); err != nil {
		t.Fatal(err)
	}
	withRegion := strings.Replace(want, `+properties.ranked_winner_keeps_selection:false"`, `+properties.ranked_winner_keeps_selection:false +properties.region:us-west"`, 1)
	withRegion = strings.Replace(withRegion, `"region":""}`, `"region":"us-west","test_ai_req":"4"}`, 1)
	check(e, withRegion)
}

// The inputs are outside the query in every ticket of a search.
func TestRegionSearchInputsOutsideQuery(t *testing.T) {
	e := newSearchEnv(t, regionRulesDefault, nil)
	first := e.start("open")
	var keys []string
	for k := range first.str {
		if strings.HasPrefix(k, "region_") {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	if strings.Join(keys, ",") != "region_client,region_search,region_search_id,region_stage" {
		t.Fatalf("inputs %v", keys)
	}
	if strings.Contains(first.query, "region_") {
		t.Fatalf("an input in the query: %s", first.query)
	}
}

// stagesOver runs a search's replacements for d, answering every request,
// and returns the stage each add asked for with the seconds it went at.
func (e *searchEnv) stagesOver(d time.Duration, ticket string) []string {
	e.t.Helper()
	start := e.clock.Now()
	var got []string
	n := 1
	for e.clock.Now().Sub(start) < d {
		e.clock.advance(time.Second)
		for {
			s, ok := e.next()
			if !ok {
				break
			}
			switch s.field {
			case "remove":
				e.removed(s.cid)
			case "add":
				n++
				got = append(got, s.str["region_stage"]+"@"+strconv.Itoa(int(e.clock.Now().Sub(start)/time.Second))+"s")
				e.ack(s.cid, ticket+string(rune('0'+n%10)))
			}
		}
	}
	return got
}

// Rules not read (an RPC error other than not-found): the search must reach
// worldwide on a server that runs longer waits under open "off", which
// clamps every ticket by its own clock. So the game keeps asking for
// worldwide every 20 s after its default timetable ends, up to the longest
// waits a server can set, and asks for the rules again at each step.
func TestRegionSearchRulesUnknownKeepsAsking(t *testing.T) {
	e := newSearchEnv(t, "", errors.New("timeout"))
	first := e.start("")
	e.ack(first.cid, "T1")
	got := e.stagesOver(22*time.Minute, "T")
	want := []string{"near@21s", "world@41s", "world@61s", "world@81s", "world@101s", "world@121s"}
	if len(got) < len(want) || strings.Join(got[:len(want)], " ") != strings.Join(want, " ") {
		t.Fatalf("asked %v, want %v first", got, want)
	}
	// Every 20 s up to the longest waits a server can set (300 + 300 s),
	// then nothing more.
	if last := got[len(got)-1]; len(got) != 30 || last != "world@601s" {
		t.Fatalf("asked %d tickets, the last %s: %v", len(got), last, got)
	}
	if e.rpcs != 1+len(got) {
		t.Fatalf("rpcs %d, want %d", e.rpcs, 1+len(got))
	}
	if live := e.clock.live(); live != 0 {
		t.Fatalf("%d timers left", live)
	}
}

// The rules arrive on a retry: the search follows them from then on (open
// "off", 60/60: near at 61 s and worldwide at 121 s) and stops asking.
func TestRegionSearchRulesArriveLate(t *testing.T) {
	e := newSearchEnv(t, "", errors.New("timeout"))
	calls := 0
	e.n.regionRPC = func(context.Context) ([]byte, error) {
		calls++
		if calls < 3 {
			return nil, errors.New("timeout")
		}
		return []byte(`{"version":1,"own_seconds":60,"nearby_seconds":60,"open":"off","enforced":true}`), nil
	}
	first := e.start("open")
	e.ack(first.cid, "T1")
	got := e.stagesOver(10*time.Minute, "T")
	// 21 s: asks worldwide (rules unknown; call 2 fails); 41 s: asks
	// worldwide, call 3 reads the rules: the server held it in its own
	// region, so near at 61 s and worldwide at 121 s.
	want := []string{"world@21s", "world@41s", "near@61s", "world@121s"}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("asked %v, want %v", got, want)
	}
	if calls != 3 {
		t.Fatalf("rpc calls %d", calls)
	}
}

// Rules "allowed" read late after a priority search already asked for
// worldwide: the search never narrows again.
func TestRegionSearchRulesLateNeverNarrow(t *testing.T) {
	e := newSearchEnv(t, "", errors.New("timeout"))
	calls := 0
	e.n.regionRPC = func(context.Context) ([]byte, error) {
		calls++
		if calls < 3 {
			return nil, errors.New("timeout")
		}
		return []byte(`{"version":1,"own_seconds":60,"nearby_seconds":60,"open":"allowed","enforced":false}`), nil
	}
	first := e.start("")
	e.ack(first.cid, "T1")
	got := e.stagesOver(10*time.Minute, "T")
	want := []string{"near@21s", "world@41s"}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("asked %v, want %v", got, want)
	}
}
