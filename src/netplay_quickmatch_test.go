package main

import (
	"encoding/json"
	"net"
	"reflect"
	"strings"
	"testing"

	lua "github.com/yuin/gopher-lua"
)

// A ticket carries each rule set as a qm_* number (a boolean as 0 or 1),
// clamped as the server clamps rules, and a query that keeps away tickets
// with another value of it; with no rule set (Any) it carries nothing and
// asks for nothing.
func TestQuickMatchTicket(t *testing.T) {
	props, query := quickMatchTicket(rulesFromMap(map[string]string{
		"rounds": "3", "time": "-1", "life": "500", "game_speed": "-2", "auto_guard": "true", "dizzy": "false",
	}))
	want := map[string]float64{
		"qm_rounds": 3, "qm_time": -1, "qm_life": 300, "qm_game_speed": -2, "qm_auto_guard": 1, "qm_dizzy": 0,
	}
	if !reflect.DeepEqual(props, want) {
		t.Fatalf("properties %v, want %v", props, want)
	}
	wantQuery := []string{
		"+properties.qm_client:1",
		"-properties.qm_auto_guard:<1", "-properties.qm_auto_guard:>1",
		"-properties.qm_dizzy:<0", "-properties.qm_dizzy:>0",
		"-properties.qm_game_speed:<-2", "-properties.qm_game_speed:>-2",
		"-properties.qm_life:<300", "-properties.qm_life:>300",
		"-properties.qm_rounds:<3", "-properties.qm_rounds:>3",
		"-properties.qm_time:<-1", "-properties.qm_time:>-1",
	}
	if !reflect.DeepEqual(query, wantQuery) {
		t.Fatalf("query\n%q\nwant\n%q", query, wantQuery)
	}

	props, query = quickMatchTicket(NetplayMatchRules{})
	if len(props) != 0 || len(query) != 0 {
		t.Fatalf("Any: properties %v query %v, want none", props, query)
	}
}

// The session's rules: a rule one player set is played by its value, one
// both set by the host's (the first ticket's; the matchmaker only lets equal
// values meet, unless it checks one query only), one neither set is not set
// (the host's own options).
func TestQuickMatchMerge(t *testing.T) {
	host := rulesFromMap(map[string]string{"rounds": "3", "auto_guard": "true", "life": "150"})
	guest := rulesFromMap(map[string]string{"time": "60", "auto_guard": "false", "life": "150", "red_life": "false"})
	got := mergeQuickMatchRules(host, guest)
	want := rulesFromMap(map[string]string{"rounds": "3", "time": "60", "auto_guard": "true", "life": "150", "red_life": "false"})
	if got.String() != want.String() {
		t.Fatalf("merged %s, want %s", got, want)
	}
	if !mergeQuickMatchRules(NetplayMatchRules{}, NetplayMatchRules{}).Empty() {
		t.Fatal("Any and Any: rules set")
	}
	// The host's own rules are not changed by the merge.
	if host.Time != nil {
		t.Fatal("the merge wrote into the host's rules")
	}
}

// matchedJSON is a matchmaker_matched message as Nakama sends it: numbers
// of numeric_properties arrive as JSON numbers.
func matchedJSON(t *testing.T, self int, users ...string) *NakamaMatchmakerMatched {
	t.Helper()
	var m NakamaMatchmakerMatched
	body := `{"match_id":"m","users":[` + strings.Join(users, ",") + `],"self":` + users[self] + `}`
	if err := json.Unmarshal([]byte(body), &m); err != nil {
		t.Fatal(err)
	}
	for i := range m.Users {
		m.Users[i].mergeProperties()
	}
	m.Self.mergeProperties()
	return &m
}

// Both games of a quick match work out the same rules from the matched
// tickets, and their pairing carries them; a ranked session's pairing has
// none (the server's rules apply).
func TestQuickMatchRulesOfMatched(t *testing.T) {
	a := `{"presence":{"user_id":"a","session_id":"sa"},"string_properties":{"mode":"unranked","qm_client":"1"},"numeric_properties":{"qm_rounds":3,"qm_guard_break":1}}`
	b := `{"presence":{"user_id":"b","session_id":"sb"},"string_properties":{"mode":"unranked","qm_client":"1"},"numeric_properties":{"qm_time":-1,"qm_rounds":3}}`
	// An older game: no qm_* properties, Any.
	old := `{"presence":{"user_id":"c","session_id":"sc"},"string_properties":{"mode":"unranked"},"numeric_properties":{"elo":1000}}`
	want := "rounds=3 time=-1 guard_break=true"
	for self := 0; self < 2; self++ {
		p := matchmakerPairing(matchedJSON(t, self, a, b))
		if p == nil || p.Rules == nil || p.Rules.String() != want {
			t.Fatalf("game %d: pairing %+v, want rules %s", self, p, want)
		}
		if p.Host != (self == 0) {
			t.Fatalf("game %d hosts: %v", self, p.Host)
		}
	}
	if r := quickMatchRulesOf(matchedJSON(t, 0, old, a)); r == nil || r.String() != "rounds=3 guard_break=true" {
		t.Fatalf("older host and a player with rules: %v", r)
	}
	if r := quickMatchRulesOf(matchedJSON(t, 0, old, old)); r == nil || !r.Empty() {
		t.Fatalf("two older games: %v, want no rules", r)
	}
	ra := `{"presence":{"user_id":"a","session_id":"sa"},"string_properties":{"mode":"ranked","game":"g","build":"b","ranked_best_of":"3","ranked_gen":"2"},"numeric_properties":{"qm_rounds":5}}`
	rb := `{"presence":{"user_id":"b","session_id":"sb"},"string_properties":{"mode":"ranked","game":"g","build":"b","ranked_best_of":"3","ranked_gen":"2"}}`
	if p := matchmakerPairing(matchedJSON(t, 0, ra, rb)); p == nil || p.Rules != nil {
		t.Fatalf("ranked pairing: %+v, want no quick match rules", p)
	}
}

func readMatchmakerAdd(t *testing.T, n *NakamaClient) (query string, str map[string]string, num map[string]float64) {
	t.Helper()
	var env struct {
		Add struct {
			Query             string             `json:"query"`
			StringProperties  map[string]string  `json:"string_properties"`
			NumericProperties map[string]float64 `json:"numeric_properties"`
		} `json:"matchmaker_add"`
	}
	if err := json.Unmarshal(<-n.writeQueue, &env); err != nil {
		t.Fatal(err)
	}
	return env.Add.Query, env.Add.StringProperties, env.Add.NumericProperties
}

// A cancelled search forgets its ticket: Nakama's reply to matchmaker_remove
// does not say which ticket went, and a ticket kept was removed again by the
// cancel before the next search, whose "ticket not found" error then stopped
// that search (a player who cancels to change the match settings).
func TestCancelMatchmakingForgetsTicket(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	n := &NakamaClient{conn: a, writeQueue: make(chan []byte, 2), closed: make(chan struct{}), ticket: "t1"}
	if err := n.CancelMatchmaking(); err != nil {
		t.Fatal(err)
	}
	var env struct {
		Remove struct {
			Ticket string `json:"ticket"`
		} `json:"matchmaker_remove"`
	}
	if err := json.Unmarshal(<-n.writeQueue, &env); err != nil || env.Remove.Ticket != "t1" {
		t.Fatalf("matchmaker_remove %+v (%v)", env, err)
	}
	if n.ticket != "" || n.Status().Matchmaking {
		t.Fatalf("ticket %q kept after the cancel", n.ticket)
	}
	if err := n.CancelMatchmaking(); err != nil {
		t.Fatal(err)
	}
	select {
	case body := <-n.writeQueue:
		t.Fatalf("second cancel sent %s", body)
	default:
	}
}

// An unranked ticket carries the player's quick match rules and says the
// game knows them (qm_client, in the query only with rules); a ranked
// ticket carries none.
func TestMatchmakeTicketQuickMatchRules(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	n := &NakamaClient{conn: a, writeQueue: make(chan []byte, 1), closed: make(chan struct{})}
	rules := rulesFromMap(map[string]string{"rounds": "2", "red_life": "false"})
	if err := n.Matchmake(NakamaMatchmakerRequest{Mode: "unranked", Game: "g", GameBuild: "b", QuickMatchRules: rules}); err != nil {
		t.Fatal(err)
	}
	query, str, num := readMatchmakerAdd(t, n)
	if str["qm_client"] != quickMatchClientVersion || str["qm_rules"] != "1" || num["qm_rounds"] != 2 || num["qm_red_life"] != 0 {
		t.Fatalf("properties %v %v", str, num)
	}
	for _, clause := range []string{"+properties.mode:unranked", "+properties.qm_client:1",
		"-properties.qm_rounds:<2", "-properties.qm_rounds:>2", "-properties.qm_red_life:<0", "-properties.qm_red_life:>0"} {
		if !strings.Contains(query, clause) {
			t.Fatalf("query %q has no %q", query, clause)
		}
	}

	// Any: qm_client in the properties, nothing in the query.
	if err := n.Matchmake(NakamaMatchmakerRequest{Mode: "unranked", Game: "g", GameBuild: "b"}); err != nil {
		t.Fatal(err)
	}
	query, str, num = readMatchmakerAdd(t, n)
	if str["qm_client"] != quickMatchClientVersion || str["qm_rules"] != "" || strings.Contains(query, "qm_") {
		t.Fatalf("Any: properties %v, query %q", str, query)
	}
	for key := range num {
		if strings.HasPrefix(key, "qm_") {
			t.Fatalf("Any: property %s", key)
		}
	}

	// Ranked: no quick match rules, whatever the request says.
	if err := n.Matchmake(NakamaMatchmakerRequest{Mode: "ranked", Game: "g", GameBuild: "b", QuickMatchRules: rules}); err != nil {
		t.Fatal(err)
	}
	query, str, num = readMatchmakerAdd(t, n)
	if strings.Contains(query, "qm_") || str["qm_client"] != "" || num["qm_rounds"] != 0 {
		t.Fatalf("ranked: properties %v %v, query %q", str, num, query)
	}
}

// A quick match plays by the merged rules: the host sends them, the guest
// (whatever its own options) plays them too; both games set them
// (online.f_sessionRules), and the guest's copy only checks the host.
func TestQuickMatchSessionPlaysMergedRules(t *testing.T) {
	host := rulesTestSystem(5, 30, 300, true)
	guest := rulesTestSystem(4, 45, 50, false)
	merged := mergeQuickMatchRules(rulesFromMap(map[string]string{"rounds": "2"}), rulesFromMap(map[string]string{"time": "90", "guard_break": "false"}))
	for _, s := range []*System{host, guest} {
		r := merged
		s.pendingMatchRules, s.pendingMatchRulesSource = &r, "quick match"
	}
	herr, gerr := syncPair(t, host, guest, true)
	if herr != nil || gerr != nil {
		t.Fatalf("sync: host %v, guest %v", herr, gerr)
	}
	for name, s := range map[string]*System{"host": host, "guest": guest} {
		o := s.cfg.Options
		// Rounds and time from the tickets; life is the host's option.
		if o.Match.Wins != 2 || o.Time != 90 || o.GuardBreak || o.Life != 300 {
			t.Errorf("%s plays rounds %d time %d guard break %v life %v, want 2 90 false 300",
				name, o.Match.Wins, o.Time, o.GuardBreak, o.Life)
		}
	}
	endSessions(t, host, guest)
}

// The P2P host's match settings: setNetplayMatchRules(rules, 'host menu')
// before synchronize() makes the host send them, and the guest of the old
// host/join P2P (no rules of its own, no Nakama) plays by them.
func TestHostMenuRulesApplied(t *testing.T) {
	l := lua.NewState()
	defer l.Close()
	systemScriptInit(l)
	savedRules, savedSource := sys.pendingMatchRules, sys.pendingMatchRulesSource
	defer func() { sys.pendingMatchRules, sys.pendingMatchRulesSource = savedRules, savedSource }()
	if err := l.DoString(`setNetplayMatchRules({rounds = 1, life = 75, auto_guard = true, game_speed = 2}, 'host menu')`); err != nil {
		t.Fatal(err)
	}
	if sys.pendingMatchRules == nil || sys.pendingMatchRulesSource != "host menu" ||
		sys.pendingMatchRules.String() != "rounds=1 life=75 game_speed=2 auto_guard=true" {
		t.Fatalf("pending %v from %q", sys.pendingMatchRules, sys.pendingMatchRulesSource)
	}
	host := rulesTestSystem(3, 60, 120, true)
	guest := rulesTestSystem(2, 99, 100, false)
	host.pendingMatchRules, host.pendingMatchRulesSource = sys.pendingMatchRules, sys.pendingMatchRulesSource
	herr, gerr := syncPair(t, host, guest, false)
	if herr != nil || gerr != nil {
		t.Fatalf("sync: host %v, guest %v", herr, gerr)
	}
	o := guest.cfg.Options
	if o.Match.Wins != 1 || o.Life != 75 || !o.AutoGuard || o.GameSpeed != 2 || o.Time != 60 || !o.GuardBreak {
		t.Errorf("guest plays rounds %d life %v auto guard %v speed %d time %d guard break %v, want the host menu's 1 75 true 2 and the host's 60 true",
			o.Match.Wins, o.Life, o.AutoGuard, o.GameSpeed, o.Time, o.GuardBreak)
	}
	endSessions(t, host, guest)

	// "Default" everywhere: an empty table clears the rules (the host's
	// options, as before the screen).
	if err := l.DoString(`setNetplayMatchRules({}, 'host menu')`); err != nil {
		t.Fatal(err)
	}
	if sys.pendingMatchRules != nil {
		t.Fatalf("empty rules left %v", sys.pendingMatchRules)
	}
}
