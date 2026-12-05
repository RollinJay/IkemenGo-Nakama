package main

// Region priority searches: own region first, then the own and nearby
// regions, then worldwide (nakama/modules/ikemen_regions.lua).
//
// Nakama's Lua runtime cannot change a matchmaker ticket after it is added,
// so the game runs the stages: when a stage starts it removes its ticket and
// adds a new one that asks for that stage (region_stage). The server writes
// the region terms of every ticket, sets the waits and whether OPEN is
// allowed (IKEMEN_REGION_MATCHING, read with the ikemen_region_info RPC),
// and checks them. The game writes no region terms of its own: its tickets
// keep today's +properties.region:<id> query term, which a server with
// region priority replaces and an older server keeps, so on an older server
// a search is today's single ticket.
//
// What a ticket of a search carries, outside its query: region_client "1",
// region_search ("priority" or "open"), region_stage ("own", "near",
// "world") and region_search_id (16 hex characters, the same on every
// ticket of one search).
//
// Replacing a ticket never leaves two live: the old one is removed, the
// server's answer awaited, and only then the new one added. Each request of
// a search has its own cid, so the replies are told apart:
//   - the ticket of the add being waited for makes it the live ticket; when
//     the search was matched or cancelled meanwhile, it is removed at once;
//   - the empty answer to a remove lets the next ticket go;
//   - an error answer to a remove is never reported (the ticket was most
//     likely matched a moment ago): the search waits 5 s for the match, and
//     adds the next ticket if none came;
//   - an error answer to an add (the server refused the ticket) is
//     reported, and ends the search;
//   - answers to the removes of a search that ended are dropped.
// A match or a cancel ends the search: the live ticket, if it is not the
// matched one, is removed, and an add still unanswered is removed once its
// ticket arrives (strayAdds).

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"log"
	"time"

	"github.com/ikemen-engine/Ikemen-GO/nakama/hostproto"
)

const (
	nakamaRegionInfoRPC   = "ikemen_region_info"
	regionRulesTimeout    = 3 * time.Second
	regionStageMargin     = time.Second     // after the server's boundary, for latency
	regionRemoveLostWait  = 5 * time.Second // after a failed remove, for a match
	regionDefaultOwn      = 20
	regionDefaultNearby   = 20
	regionSearchPriority  = "priority"
	regionSearchOpen      = "open"
	regionStageOwn        = "own"
	regionStageNear       = "near"
	regionStageWorld      = "world"
	regionOpenAllowed     = "allowed"
	regionOpenOff         = "off"
	regionOpenOnly        = "only"
	regionRulesMaxSeconds = 300
	// Rules not read: after the default timetable, worldwide is asked
	// again this often, up to the longest waits a server can set (own +
	// nearby, each at most regionRulesMaxSeconds), because a server under
	// open "off" clamps every ticket by its own clock.
	regionUnknownRepeat = 20 * time.Second
	regionUnknownUntil  = 2 * regionRulesMaxSeconds * time.Second
)

// searchTimer is what time.AfterFunc returns (a fake in tests).
type searchTimer interface{ Stop() bool }

// regionRules are the server's region rules (the ikemen_region_info RPC).
type regionRules struct {
	Known  bool   // read from the server; false: the defaults
	Legacy bool   // the server has no region priority: one ticket, as before
	Own    int    // seconds of own region only
	Nearby int    // seconds of own and nearby regions
	Open   string // "allowed", "off" or "only"
}

func defaultRegionRules() *regionRules {
	return &regionRules{Own: regionDefaultOwn, Nearby: regionDefaultNearby, Open: regionOpenAllowed}
}

// parseRegionRules reads the RPC's answer; nil when it is not one.
func parseRegionRules(body []byte) *regionRules {
	var reply struct {
		Version       int    `json:"version"`
		OwnSeconds    *int   `json:"own_seconds"`
		NearbySeconds *int   `json:"nearby_seconds"`
		Open          string `json:"open"`
	}
	if json.Unmarshal(body, &reply) != nil || reply.Version < 1 || reply.OwnSeconds == nil || reply.NearbySeconds == nil {
		return nil
	}
	clamp := func(v int) int { return min(max(v, 0), regionRulesMaxSeconds) }
	r := &regionRules{Known: true, Own: clamp(*reply.OwnSeconds), Nearby: clamp(*reply.NearbySeconds), Open: reply.Open}
	if r.Open != regionOpenOff && r.Open != regionOpenOnly {
		r.Open = regionOpenAllowed
	}
	return r
}

// regionStep is one stage of a search's timetable: the stage, from start
// after the search began.
type regionStep struct {
	stage string
	start time.Duration
}

// regionTimetable is the stages a search goes through. Rules not known
// (yet): the priority timetable whatever the choice, then worldwide again
// every regionUnknownRepeat up to regionUnknownUntil, so that a server that
// turned OPEN off, with waits of its own, can still widen a search it
// clamped. Legacy: none.
func regionTimetable(r *regionRules, choice, region string) []regionStep {
	if r.Legacy {
		return nil
	}
	if r.Known && (r.Open == regionOpenOnly || r.Open == regionOpenAllowed && choice == regionSearchOpen) {
		return []regionStep{{regionStageWorld, 0}}
	}
	var steps []regionStep
	at := time.Duration(0)
	if r.Own > 0 {
		steps = append(steps, regionStep{regionStageOwn, 0})
		at = time.Duration(r.Own) * time.Second
	}
	if r.Nearby > 0 && len(hostproto.NearbyRegions(region)) > 0 {
		steps = append(steps, regionStep{regionStageNear, at})
		at += time.Duration(r.Nearby) * time.Second
	}
	if len(steps) == 0 {
		at = 0
	}
	steps = append(steps, regionStep{regionStageWorld, at})
	if !r.Known {
		for at += regionUnknownRepeat; at <= regionUnknownUntil; at += regionUnknownRepeat {
			steps = append(steps, regionStep{regionStageWorld, at})
		}
	}
	return steps
}

var regionStageRank = map[string]int{regionStageOwn: 1, regionStageNear: 2, regionStageWorld: 3}

// grantedStage is the stage the server gives a ticket asking for asked at
// the timetable step starting at at, as far as the rules tell: under "only"
// worldwide, under "off" no wider than the server's clock allows at that
// step; otherwise (or with rules not known) the stage asked for.
func grantedStage(r *regionRules, choice, region, asked string, at time.Duration) string {
	if !r.Known || r.Legacy {
		return asked
	}
	switch r.Open {
	case regionOpenOnly:
		return regionStageWorld
	case regionOpenOff:
		clock := ""
		for _, step := range regionTimetable(r, choice, region) {
			if clock == "" || step.start <= at {
				clock = step.stage
			}
		}
		if clock != "" && regionStageRank[clock] < regionStageRank[asked] {
			return clock
		}
	}
	return asked
}

// askedStage is the stage a ticket asks for at a step of the timetable: an
// OPEN search asks for worldwide, unless the server runs OPEN as MY REGION
// FIRST.
func askedStage(r *regionRules, choice, step string) string {
	if choice == regionSearchOpen && !(r.Known && r.Open == regionOpenOff) {
		return regionStageWorld
	}
	return step
}

// nakamaSearch is one region search.
type nakamaSearch struct {
	id      string
	add     map[string]any // the first ticket's payload
	region  string
	choice  string
	rules   *regionRules
	started time.Time
	stage   string        // the stage of the live (or pending) ticket
	at      time.Duration // the timetable start of the live ticket's step
	want    *regionStep   // the step to add next
	ticket  string        // the live ticket
	// fetching: an ikemen_region_info call of this search is running.
	fetching bool
	// The cids of the add and the remove waiting for the server's answer.
	addCID, removeCID string
	removeLost        time.Time // a remove failed: wait for a match until then
	timer             searchTimer
}

func (n *NakamaClient) nowLocked() time.Time {
	if n.searchNow != nil {
		return n.searchNow()
	}
	return time.Now()
}

func (n *NakamaClient) afterLocked(d time.Duration, fn func()) searchTimer {
	if n.searchAfter != nil {
		return n.searchAfter(d, fn)
	}
	return time.AfterFunc(d, fn)
}

func newSearchID() string {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "0000000000000000"
	}
	return hex.EncodeToString(b)
}

// ticketPayload is the search's ticket asking for stage.
func (s *nakamaSearch) ticketPayload(stage string) map[string]any {
	out := make(map[string]any, len(s.add))
	for k, v := range s.add {
		out[k] = v
	}
	props := map[string]string{}
	for k, v := range s.add["string_properties"].(map[string]string) {
		props[k] = v
	}
	props["region_client"] = "1"
	props["region_search"] = s.choice
	props["region_stage"] = stage
	props["region_search_id"] = s.id
	out["string_properties"] = props
	return out
}

// startSearch sends the first ticket of a region search and starts it.
func (n *NakamaClient) startSearch(req NakamaMatchmakerRequest, add map[string]any) error {
	choice := regionSearchPriority
	if req.RegionSearch == regionSearchOpen {
		choice = regionSearchOpen
	}
	n.mu.Lock()
	// A search still running is replaced (online.f_findMatch cancels it first).
	removeOld := n.stopSearchLocked()
	rules := n.regionRules
	fetch := rules == nil
	if fetch {
		rules = defaultRegionRules()
	}
	s := &nakamaSearch{id: newSearchID(), add: add, region: req.Region, choice: choice, rules: rules, started: n.nowLocked()}
	s.stage = askedStage(rules, choice, regionStageOwn)
	if steps := regionTimetable(rules, choice, req.Region); len(steps) > 0 {
		s.stage = askedStage(rules, choice, steps[0].stage)
	}
	s.addCID = n.nextCID()
	n.search = s
	payload := s.ticketPayload(s.stage)
	cid := s.addCID
	n.mu.Unlock()
	removeOld()
	if err := n.sendEnvelopeCID(cid, "matchmaker_add", payload); err != nil {
		n.mu.Lock()
		if n.search == s {
			n.search = nil
		}
		n.mu.Unlock()
		return err
	}
	if fetch {
		n.fetchRegionRules(s)
	}
	return nil
}

// fetchRegionRules asks the server for its region rules, in the background.
func (n *NakamaClient) fetchRegionRules(s *nakamaSearch) {
	run := n.searchGo
	if run == nil {
		run = SafeGo
	}
	call := n.regionRPC
	if call == nil {
		call = func(ctx context.Context) ([]byte, error) {
			return n.CallRPC(ctx, nakamaRegionInfoRPC, map[string]any{})
		}
	}
	n.mu.Lock()
	s.fetching = true
	n.mu.Unlock()
	run(func() {
		ctx, cancel := context.WithTimeout(context.Background(), regionRulesTimeout)
		defer cancel()
		body, err := call(ctx)
		var rules *regionRules
		cache := true
		switch {
		case err == nil:
			if rules = parseRegionRules(body); rules == nil {
				log.Printf("Nakama: the server's region rules are not readable: %.200s", body)
				rules, cache = defaultRegionRules(), false
			}
		case nakamaRPCMissing(err):
			// Modules from before region priority: one ticket, as before.
			rules = &regionRules{Known: true, Legacy: true}
		default:
			log.Printf("Nakama: the server's region rules: %v (the default waits apply)", err)
			rules, cache = defaultRegionRules(), false
		}
		n.mu.Lock()
		s.fetching = false
		if cache {
			n.regionRules = rules
		}
		if n.search == s {
			s.rules = rules
			// No ticket now: the server already applied its rules to the
			// first one. Only the timers follow the new timetable.
			if s.ticket != "" && s.addCID == "" && s.removeCID == "" {
				n.armLocked(s)
			}
		}
		n.mu.Unlock()
	})
}

// armLocked sets the timer for the search's next step, if any. With the
// rules known, a step that would not widen what the server gave the live
// ticket is skipped (rules read late never narrow a search); with the rules
// not known every step goes, since what the server gave is not known.
func (n *NakamaClient) armLocked(s *nakamaSearch) {
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
	}
	granted := regionStageRank[grantedStage(s.rules, s.choice, s.region, s.stage, s.at)]
	for _, step := range regionTimetable(s.rules, s.choice, s.region) {
		if step.start > s.at && (!s.rules.Known || regionStageRank[askedStage(s.rules, s.choice, step.stage)] > granted) {
			step := step
			d := s.started.Add(step.start + regionStageMargin).Sub(n.nowLocked())
			s.timer = n.afterLocked(max(d, 0), func() { n.searchTimerFired(s, step) })
			return
		}
	}
}

func (n *NakamaClient) searchTimerFired(s *nakamaSearch, step regionStep) {
	n.mu.Lock()
	if n.search != s {
		n.mu.Unlock()
		return
	}
	s.timer = nil
	if s.want == nil || step.start > s.want.start {
		s.want = &step
	}
	// Rules not read yet: ask again at each step (3 a minute at most, under
	// the RPC's limit), so that the search follows them once they come.
	refetch := !s.rules.Known && !s.fetching
	n.mu.Unlock()
	n.searchStep(s)
	if refetch {
		n.fetchRegionRules(s)
	}
}

// searchStep sends what the search needs next: one request at a time.
func (n *NakamaClient) searchStep(s *nakamaSearch) {
	n.mu.Lock()
	if s.want != nil && s.want.start <= s.at {
		s.want = nil // a step already sent
	}
	if n.search != s || s.addCID != "" || s.removeCID != "" || s.want == nil {
		n.mu.Unlock()
		return
	}
	if s.ticket != "" {
		cid := n.nextCID()
		s.removeCID = cid
		ticket := s.ticket
		n.mu.Unlock()
		if err := n.sendEnvelopeCID(cid, "matchmaker_remove", map[string]any{"ticket": ticket}); err != nil {
			n.searchFailed(s, err)
		}
		return
	}
	if wait := s.removeLost.Sub(n.nowLocked()); wait > 0 {
		if s.timer == nil {
			s.timer = n.afterLocked(wait, func() {
				n.mu.Lock()
				if n.search == s {
					s.timer = nil
				}
				n.mu.Unlock()
				n.searchStep(s)
			})
		}
		n.mu.Unlock()
		return
	}
	step := *s.want
	s.want = nil
	s.at = step.start
	s.stage = askedStage(s.rules, s.choice, step.stage)
	s.addCID = n.nextCID()
	cid := s.addCID
	payload := s.ticketPayload(s.stage)
	n.mu.Unlock()
	if err := n.sendEnvelopeCID(cid, "matchmaker_add", payload); err != nil {
		n.searchFailed(s, err)
	}
}

// searchFailed ends a search whose request could not be sent (the
// connection is going), and says so as any matchmaking error.
func (n *NakamaClient) searchFailed(s *nakamaSearch, err error) {
	n.mu.Lock()
	if n.search != s {
		n.mu.Unlock()
		return
	}
	n.endSearchLocked()
	n.mu.Unlock()
	n.emit(NakamaEvent{Type: "error", Error: err})
}

// quietRemoveLocked removes ticket; its answer is dropped. Returns the
// request to send once the lock is released.
func (n *NakamaClient) quietRemoveLocked(ticket string) func() {
	if ticket == "" {
		return func() {}
	}
	if n.quietCIDs == nil {
		n.quietCIDs = map[string]bool{}
	}
	cid := n.nextCID()
	n.quietCIDs[cid] = true
	return func() {
		_ = n.sendEnvelopeCID(cid, "matchmaker_remove", map[string]any{"ticket": ticket})
	}
}

// stopSearchLocked ends the running search: its live ticket is removed (by
// the returned request, to send once the lock is released), an add still
// unanswered is removed when its ticket arrives, and the answers of the
// search's requests are dropped.
func (n *NakamaClient) stopSearchLocked() func() {
	s := n.search
	if s == nil {
		return func() {}
	}
	n.search = nil
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
	}
	if s.addCID != "" {
		if n.strayAdds == nil {
			n.strayAdds = map[string]bool{}
		}
		n.strayAdds[s.addCID] = true
	}
	if s.removeCID != "" {
		if n.quietCIDs == nil {
			n.quietCIDs = map[string]bool{}
		}
		n.quietCIDs[s.removeCID] = true
	}
	if n.ticket == s.ticket {
		n.ticket = ""
	}
	return n.quietRemoveLocked(s.ticket)
}

// endSearchLocked forgets the search and every request of it (the
// connection ends: the server forgets the tickets with it).
func (n *NakamaClient) endSearchLocked() {
	if n.search != nil && n.search.timer != nil {
		n.search.timer.Stop()
	}
	n.search = nil
	n.strayAdds = nil
	n.quietCIDs = nil
}

// cancelSearch cancels a running region search; false when none runs.
func (n *NakamaClient) cancelSearch() bool {
	n.mu.Lock()
	if n.search == nil {
		n.mu.Unlock()
		return false
	}
	send := n.stopSearchLocked()
	n.mu.Unlock()
	send()
	return true
}

// searchMatched ends the search when the matchmaker paired this player: a
// live ticket that is not the matched one is removed.
func (n *NakamaClient) searchMatched(matched string) {
	n.mu.Lock()
	s := n.search
	if s == nil {
		n.mu.Unlock()
		return
	}
	if s.ticket == matched {
		s.ticket = ""
	}
	send := n.stopSearchLocked()
	n.mu.Unlock()
	send()
}

// handleSearchReply takes the server's answers to a search's requests by
// their cid; false for any other message.
func (n *NakamaClient) handleSearchReply(raw map[string]json.RawMessage) bool {
	var cid string
	if v, ok := raw["cid"]; !ok || json.Unmarshal(v, &cid) != nil || cid == "" {
		return false
	}
	_, isError := raw["error"]
	var ticket string
	if v, ok := raw["matchmaker_ticket"]; ok {
		var p struct {
			Ticket string `json:"ticket"`
		}
		_ = json.Unmarshal(v, &p)
		ticket = p.Ticket
	}
	n.mu.Lock()
	if n.quietCIDs[cid] {
		delete(n.quietCIDs, cid)
		n.mu.Unlock()
		return true
	}
	if n.strayAdds[cid] {
		delete(n.strayAdds, cid)
		send := n.quietRemoveLocked(ticket)
		n.mu.Unlock()
		send()
		return true
	}
	s := n.search
	if s == nil {
		n.mu.Unlock()
		return false
	}
	switch cid {
	case s.addCID:
		s.addCID = ""
		if isError || ticket == "" {
			// The server refused the ticket: reported as before, and the
			// search ends.
			n.search = nil
			if s.timer != nil {
				s.timer.Stop()
			}
			n.mu.Unlock()
			return false
		}
		s.ticket = ticket
		n.ticket = ticket
		n.armLocked(s)
		n.mu.Unlock()
		n.emit(NakamaEvent{Type: "matchmaker_ticket", Ticket: ticket, Raw: raw})
		n.searchStep(s)
		return true
	case s.removeCID:
		s.removeCID = ""
		if n.ticket == s.ticket {
			n.ticket = ""
		}
		s.ticket = ""
		if isError {
			// Most likely matched a moment ago: the match decides.
			s.removeLost = n.nowLocked().Add(regionRemoveLostWait)
		}
		n.mu.Unlock()
		n.searchStep(s)
		return true
	}
	n.mu.Unlock()
	return false
}

// searchStatusLocked is the stage and the forced rule Status reports: the
// stage the server gives the live ticket as far as the rules tell
// (grantedStage), and "only", or "off" when the player chose OPEN (the
// rule holds their search to the stages).
func (n *NakamaClient) searchStatusLocked() (stage, forced string) {
	s := n.search
	if s == nil || s.rules.Legacy {
		return "", ""
	}
	if s.rules.Known && (s.rules.Open == regionOpenOnly || s.rules.Open == regionOpenOff && s.choice == regionSearchOpen) {
		forced = s.rules.Open
	}
	return grantedStage(s.rules, s.choice, s.region, s.stage, s.at), forced
}
