package main

// Who sets the rules of a netplay match (netplay_rules.go): the server in a
// ranked session, never a player's options; the lobby's host in a lobby
// pairing; the host's own options in other sessions. The host sends the
// rules in its host settings, so the guest plays by them whatever its
// version.

import (
	"encoding/json"
	"net"
	"os"
	"reflect"
	"regexp"
	"strings"
	"testing"
)

func rulesFromMap(m map[string]string) NetplayMatchRules {
	return parseNetplayMatchRules(func(k string) (string, bool) { v, ok := m[k]; return v, ok })
}

// Values out of range are clamped as the server clamps them; 0 rounds, time
// or life and values that are not numbers or booleans are left unset.
func TestNetplayMatchRulesParseClamps(t *testing.T) {
	cases := []struct {
		in   map[string]string
		want string
	}{
		{map[string]string{}, "none"},
		{map[string]string{"rounds": "3", "time": "60", "life": "150", "game_speed": "2", "max_draw_games": "0",
			"auto_guard": "true", "guard_break": "1", "dizzy": "false", "red_life": "no"},
			"rounds=3 time=60 life=150 game_speed=2 max_draw_games=0 auto_guard=true guard_break=true dizzy=false red_life=false"},
		{map[string]string{"rounds": "50", "time": "5000", "life": "1", "game_speed": "-20", "max_draw_games": "99"},
			"rounds=10 time=999 life=10 game_speed=-9 max_draw_games=10"},
		{map[string]string{"rounds": "0", "time": "0", "life": "0"}, "none"},
		{map[string]string{"time": "-7", "rounds": "-2"}, "rounds=1 time=-1"},
		{map[string]string{"time": "3"}, "time=10"},
		{map[string]string{"rounds": "two", "dizzy": "maybe", "life": "2.5e2"}, "life=250"},
	}
	for _, c := range cases {
		if got := rulesFromMap(c.in).String(); got != c.want {
			t.Errorf("%v: %s, want %s", c.in, got, c.want)
		}
	}
}

// A ranked set's rules come from the matched ticket the server wrote them
// into, never from this game's options; a ticket from an older server (no
// ranked_rules) gives its set fields and no match rules, and a ticket of an
// unknown rules version gives no match rules either.
func TestRankedRulesFromProperties(t *testing.T) {
	oldOptions := sys.cfg.Netplay.Ranked
	t.Cleanup(func() { sys.cfg.Netplay.Ranked = oldOptions })
	sys.cfg.Netplay.Ranked.BestOf = 9
	sys.cfg.Netplay.Ranked.SwitchSides = true

	server := map[string]any{
		"ranked_best_of": "5", "ranked_switch_sides": "true", "ranked_winner_keeps_selection": "false",
		"ranked_rules": "1", "ranked_rounds": "3", "ranked_time": "-1", "ranked_life": "120",
		"ranked_game_speed": "0", "ranked_max_draw_games": "1", "ranked_auto_guard": "false",
		"ranked_guard_break": "true", "ranked_dizzy": "false", "ranked_red_life": "true",
	}
	got := rankedRulesFromProperties(server)
	if got.BestOf != 5 || !got.SwitchSides || got.WinnerKeepsSelection || !got.FromServer {
		t.Fatalf("server ticket: %+v", got)
	}
	if want := "rounds=3 time=-1 life=120 game_speed=0 max_draw_games=1 auto_guard=false guard_break=true dizzy=false red_life=true"; got.Match.String() != want {
		t.Fatalf("server match rules %s, want %s", got.Match, want)
	}

	// An older server: the first ticket's set fields (an older game's
	// options, which both games read), no match rules.
	old := rankedRulesFromProperties(map[string]any{"ranked_best_of": "7", "ranked_switch_sides": "false"})
	if old.BestOf != 7 || old.SwitchSides || old.FromServer || !old.Match.Empty() {
		t.Fatalf("old server ticket: %+v", old)
	}
	// Nothing at all: the defaults, not this game's options (best of 9).
	none := rankedRulesFromProperties(map[string]any{})
	if none.BestOf != 3 || none.SwitchSides || none.FromServer {
		t.Fatalf("empty ticket: %+v", none)
	}
	// A rules version this game does not know.
	future := rankedRulesFromProperties(map[string]any{"ranked_rules": "2", "ranked_rounds": "4", "ranked_best_of": 4.0})
	if future.FromServer || !future.Match.Empty() || future.BestOf != 5 {
		t.Fatalf("future ticket: %+v", future)
	}
}

// Both games agree on a ranked session only between tickets of one ranked
// generation, as the server decides.
func TestSessionModeRankedGeneration(t *testing.T) {
	user := func(props map[string]any) NakamaMatchUser { return NakamaMatchUser{Properties: props} }
	base := func(gen string) map[string]any {
		p := map[string]any{"mode": "ranked", "game": "g", "build": "b", "ranked_best_of": "3"}
		if gen != "" {
			p["ranked_gen"] = gen
		}
		return p
	}
	for _, c := range []struct {
		a, b string
		want string
	}{
		{"2", "2", "ranked"}, {"", "", "ranked"}, {"2", "1", "unranked"}, {"1", "", "unranked"},
	} {
		m := &NakamaMatchmakerMatched{Users: []NakamaMatchUser{user(base(c.a)), user(base(c.b))}}
		if got := m.SessionMode(); got != c.want {
			t.Errorf("gen %q and %q: %s, want %s", c.a, c.b, got, c.want)
		}
	}
}

// syncPair runs synchronizeNetplayConfig between a host and a guest game
// over a pipe and returns their errors.
func syncPair(t *testing.T, host, guest *System, online bool) (error, error) {
	t.Helper()
	a, b := net.Pipe()
	t.Cleanup(func() { a.Close(); b.Close() })
	hc := &NetConnection{conn: a, host: true, online: online}
	gc := &NetConnection{conn: b, online: online}
	errs := make(chan error, 1)
	go func() {
		_, err := guest.synchronizeNetplayConfig(gc)
		errs <- err
	}()
	_, herr := host.synchronizeNetplayConfig(hc)
	if herr != nil {
		a.Close()
	}
	return herr, <-errs
}

func rulesTestSystem(rounds int32, time int32, life float32, guardBreak bool) *System {
	s := &System{}
	s.cfg = syncTestConfig("print('ok')", life)
	s.cfg.Options.Match.Wins = rounds
	s.cfg.Options.Simul.Match.Wins = rounds
	s.cfg.Options.Tag.Match.Wins = rounds
	s.cfg.Options.Time = time
	s.cfg.Options.GuardBreak = guardBreak
	s.cfg.Options.GameSpeed = 0
	s.cfg.Options.Match.MaxDrawGames = 1
	s.cfg.Options.RedLife = true
	s.cfg.Netplay.Rollback.Port = 7550
	return s
}

func endSessions(t *testing.T, systems ...*System) {
	for _, s := range systems {
		if err := s.endSyncSessionOverride(); err != nil {
			t.Fatal(err)
		}
	}
}

// In a ranked session with the server's rules, the host sends them in place
// of its own options and both games play by them; afterwards each game has
// its own options back. A host whose own options differ changes nothing.
func TestRankedSessionAppliesServerRules(t *testing.T) {
	host := rulesTestSystem(5, 30, 300, true) // a player who changed their options
	guest := rulesTestSystem(4, 45, 50, false)
	server := rankedRulesFromProperties(map[string]any{
		"ranked_best_of": "3", "ranked_rules": "1", "ranked_rounds": "2", "ranked_time": "99",
		"ranked_life": "100", "ranked_guard_break": "false",
	})
	for _, s := range []*System{host, guest} {
		s.rankedSet.Reset()
		s.rankedSet.Begin([2]string{"a", "b"}, server)
	}
	herr, gerr := syncPair(t, host, guest, true)
	if herr != nil || gerr != nil {
		t.Fatalf("sync: host %v, guest %v", herr, gerr)
	}
	for name, s := range map[string]*System{"host": host, "guest": guest} {
		o := s.cfg.Options
		if o.Match.Wins != 2 || o.Simul.Match.Wins != 2 || o.Tag.Match.Wins != 2 || o.Time != 99 || o.Life != 100 || o.GuardBreak {
			t.Errorf("%s plays rounds %d/%d/%d time %d life %v guard break %v, want the server's 2 99 100 false",
				name, o.Match.Wins, o.Simul.Match.Wins, o.Tag.Match.Wins, o.Time, o.Life, o.GuardBreak)
		}
	}
	endSessions(t, host, guest)
	if host.cfg.Options.Match.Wins != 5 || host.cfg.Options.Life != 300 || guest.cfg.Options.Time != 45 {
		t.Fatalf("options not restored: host rounds %d life %v, guest time %d",
			host.cfg.Options.Match.Wins, host.cfg.Options.Life, guest.cfg.Options.Time)
	}
}

// A ranked session on an older server (no rules in the tickets) plays by
// the host's options, as before; so do quick matches and the old host/join
// P2P, whose host's options apply to both games.
func TestSessionWithoutRulesUsesHostOptions(t *testing.T) {
	for _, c := range []struct {
		name   string
		ranked bool
		online bool
	}{
		{"ranked on an older server", true, true},
		{"quick match", false, true},
		{"host/join P2P", false, false},
	} {
		host := rulesTestSystem(3, 60, 120, true)
		guest := rulesTestSystem(2, 99, 100, false)
		if c.ranked {
			old := rankedRulesFromProperties(map[string]any{"ranked_best_of": "3"})
			host.rankedSet.Begin([2]string{"a", "b"}, old)
			guest.rankedSet.Begin([2]string{"a", "b"}, old)
		}
		herr, gerr := syncPair(t, host, guest, c.online)
		if herr != nil || gerr != nil {
			t.Fatalf("%s: host %v, guest %v", c.name, herr, gerr)
		}
		o := guest.cfg.Options
		if o.Match.Wins != 3 || o.Time != 60 || o.Life != 120 || !o.GuardBreak {
			t.Errorf("%s: guest plays rounds %d time %d life %v guard break %v, want the host's 3 60 120 true",
				c.name, o.Match.Wins, o.Time, o.Life, o.GuardBreak)
		}
		endSessions(t, host, guest)
	}
}

// A lobby pairing: the lobby's rules (setNetplayMatchRules) apply when this
// game hosts, over its own options, and are used once; the guest's own
// rules are not used (the host's settings win).
func TestLobbyRulesPropagateFromHost(t *testing.T) {
	host := rulesTestSystem(5, 30, 300, true)
	guest := rulesTestSystem(4, 45, 50, false)
	lobbyRules := rulesFromMap(map[string]string{"rounds": "1", "time": "-1", "life": "80", "guard_break": "false", "game_speed": "3"})
	host.pendingMatchRules, host.pendingMatchRulesSource = &lobbyRules, "lobby"
	other := rulesFromMap(map[string]string{"rounds": "9"})
	guest.pendingMatchRules, guest.pendingMatchRulesSource = &other, "lobby"
	herr, gerr := syncPair(t, host, guest, true)
	if herr != nil || gerr != nil {
		t.Fatalf("sync: host %v, guest %v", herr, gerr)
	}
	for name, s := range map[string]*System{"host": host, "guest": guest} {
		o := s.cfg.Options
		if o.Match.Wins != 1 || o.Time != -1 || o.Life != 80 || o.GuardBreak || o.GameSpeed != 3 {
			t.Errorf("%s plays rounds %d time %d life %v guard break %v speed %d, want the lobby's 1 -1 80 false 3",
				name, o.Match.Wins, o.Time, o.Life, o.GuardBreak, o.GameSpeed)
		}
	}
	if host.pendingMatchRules != nil || guest.pendingMatchRules != nil {
		t.Fatal("the lobby's rules were not used once")
	}
	endSessions(t, host, guest)

	// The next session without rules: the host's options again.
	herr, gerr = syncPair(t, host, guest, true)
	if herr != nil || gerr != nil {
		t.Fatalf("second sync: host %v, guest %v", herr, gerr)
	}
	if guest.cfg.Options.Match.Wins != 5 || guest.cfg.Options.Life != 300 {
		t.Fatalf("second session: guest rounds %d life %v, want the host's 5 300", guest.cfg.Options.Match.Wins, guest.cfg.Options.Life)
	}
	endSessions(t, host, guest)
}

// A game_speed rule counts in the default step: a host whose own
// Options.GameSpeedStep (a config value) differs cannot change the speed
// the rules set, and the guest plays the same speed.
func TestGameSpeedRulePinsTheStep(t *testing.T) {
	host := rulesTestSystem(2, 99, 100, false)
	host.cfg.Options.GameSpeedStep = 30
	guest := rulesTestSystem(2, 99, 100, false)
	guest.cfg.Options.GameSpeedStep = 1
	rules := rulesFromMap(map[string]string{"game_speed": "2"})
	host.pendingMatchRules, host.pendingMatchRulesSource = &rules, "lobby"
	herr, gerr := syncPair(t, host, guest, true)
	if herr != nil || gerr != nil {
		t.Fatalf("sync: host %v, guest %v", herr, gerr)
	}
	for name, s := range map[string]*System{"host": host, "guest": guest} {
		if o := s.cfg.Options; o.GameSpeed != 2 || o.GameSpeedStep != defaultGameSpeedStep {
			t.Errorf("%s plays speed %d step %d, want 2 step %d", name, o.GameSpeed, o.GameSpeedStep, defaultGameSpeedStep)
		}
	}
	endSessions(t, host, guest)
	if host.cfg.Options.GameSpeedStep != 30 || guest.cfg.Options.GameSpeedStep != 1 {
		t.Fatalf("steps not restored: host %d guest %d", host.cfg.Options.GameSpeedStep, guest.cfg.Options.GameSpeedStep)
	}
	// Without a game_speed rule, the host's own speed and step apply.
	if p := (NetplayMatchRules{}).paths(); len(p) != 0 {
		t.Fatalf("paths of no rules: %v", p)
	}
}

// In a ranked session a script's rules (a mod, the command line's -rounds,
// -time and -draws flags) do not replace the server's, and are used up; on
// an older server they do not replace the host's options either.
func TestRankedSessionIgnoresScriptRules(t *testing.T) {
	for _, withServer := range []bool{true, false} {
		host := rulesTestSystem(5, 30, 300, true)
		guest := rulesTestSystem(2, 99, 100, false)
		props := map[string]any{"ranked_best_of": "3"}
		if withServer {
			props = map[string]any{"ranked_best_of": "3", "ranked_rules": "1", "ranked_rounds": "3", "ranked_time": "45"}
		}
		set := rankedRulesFromProperties(props)
		host.rankedSet.Begin([2]string{"a", "b"}, set)
		guest.rankedSet.Begin([2]string{"a", "b"}, set)
		mine := rulesFromMap(map[string]string{"rounds": "1", "time": "10"})
		host.pendingMatchRules, host.pendingMatchRulesSource = &mine, "command line"
		herr, gerr := syncPair(t, host, guest, true)
		if herr != nil || gerr != nil {
			t.Fatalf("server rules %v: host %v, guest %v", withServer, herr, gerr)
		}
		wantRounds, wantTime := int32(5), int32(30) // the host's options
		if withServer {
			wantRounds, wantTime = 3, 45
		}
		for name, s := range map[string]*System{"host": host, "guest": guest} {
			if o := s.cfg.Options; o.Match.Wins != wantRounds || o.Time != wantTime {
				t.Errorf("server rules %v: %s plays rounds %d time %d, want %d %d", withServer, name, o.Match.Wins, o.Time, wantRounds, wantTime)
			}
		}
		if host.pendingMatchRules != nil {
			t.Fatalf("server rules %v: the script's rules were kept", withServer)
		}
		endSessions(t, host, guest)
	}
}

// A ranked guest whose host does not put the server's rules in the session
// (a changed game) does not start it: the set is not played by the host's
// own options.
func TestRankedGuestRefusesHostWithoutServerRules(t *testing.T) {
	host := rulesTestSystem(5, 30, 300, true)
	guest := rulesTestSystem(2, 99, 100, false)
	server := rankedRulesFromProperties(map[string]any{
		"ranked_best_of": "3", "ranked_rules": "1", "ranked_rounds": "2", "ranked_time": "99",
		"ranked_life": "100", "ranked_guard_break": "false",
	})
	// Only the guest knows the set: the host sends its own options.
	guest.rankedSet.Begin([2]string{"a", "b"}, server)
	herr, gerr := syncPair(t, host, guest, true)
	if herr != nil {
		t.Fatalf("host: %v", herr)
	}
	if gerr == nil || !strings.Contains(gerr.Error(), "ranked rules") {
		t.Fatalf("guest: %v, want a refusal for the server's ranked rules", gerr)
	}
	if guest.netplayOverride.Active {
		t.Fatal("the guest applied the host's settings")
	}
	if guest.cfg.Options.Match.Wins != 2 || guest.cfg.Options.Life != 100 {
		t.Fatalf("guest options changed: rounds %d life %v", guest.cfg.Options.Match.Wins, guest.cfg.Options.Life)
	}
	endSessions(t, host)
}

// The host settings with the rules applied keep the list of paths (the
// session's schema, which games compare) and change only the rules' values.
func TestMatchRulesKeepSyncSchema(t *testing.T) {
	s := rulesTestSystem(2, 99, 100, false)
	own, err := collectSyncSettings(&s.cfg, syncHost)
	if err != nil {
		t.Fatal(err)
	}
	r := rulesFromMap(map[string]string{"rounds": "4", "life": "200"})
	with, err := r.hostSettings(&s.cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := validateHostSignature(own, with); err != nil {
		t.Fatalf("schema changed: %v", err)
	}
	changed := map[string]bool{}
	ownMap := settingsToMap(own)
	for _, st := range with {
		if ownMap[st.Path] != st.Value {
			changed[st.Path] = true
		}
	}
	want := []string{"Options.Life", "Options.Match.Wins", "Options.Simul.Match.Wins", "Options.Tag.Match.Wins"}
	if len(changed) != len(want) {
		t.Fatalf("changed %v, want %v", changed, want)
	}
	for _, p := range want {
		if !changed[p] {
			t.Fatalf("changed %v, want %v", changed, want)
		}
	}
	if s.cfg.Options.Life != 100 {
		t.Fatal("hostSettings changed the game's own options")
	}
	if diff := r.differences(&s.cfg, own); len(diff) != 4 {
		t.Fatalf("differences of a host without the rules: %v", diff)
	}
	if diff := r.differences(&s.cfg, with); len(diff) != 0 {
		t.Fatalf("differences of a host with the rules: %v", diff)
	}
}

// The -server profile's ranked rules go to the modules as one value,
// clamped, with the profile's set rules.
func TestRankedRulesEnv(t *testing.T) {
	var c IkemenServerConfig
	c.RankedBestOf = 4
	c.RankedSwitchSides = true
	rounds, time, life, guard := 20, 5, 0, true
	c.RankedRules = NetplayMatchRules{Rounds: &rounds, Time: &time, Life: &life, GuardBreak: &guard}
	c = normalizeServerConfig(c)
	var got map[string]map[string]any
	if err := json.Unmarshal([]byte(rankedRulesEnv(c)), &got); err != nil {
		t.Fatal(err)
	}
	d := got["default"]
	// The profile turns an even set length down (3), as it always did.
	if d["best_of"] != 3.0 || d["switch_sides"] != true || d["winner_keeps_selection"] != false ||
		d["rounds"] != 10.0 || d["time"] != 10.0 || d["guard_break"] != true {
		t.Fatalf("IKEMEN_RANKED_RULES %v", got)
	}
	if _, ok := d["life"]; ok {
		t.Fatalf("life 0 should be left to the modules' default: %v", d)
	}
	if !strings.Contains(string(nakamaServerYAML(c, "m")), "IKEMEN_RANKED_RULES=") {
		t.Fatal("the settings file has no ranked rules")
	}
}

// A matchmaker ticket says that this game applies the server's ranked rules
// (ranked_client), outside its query, and carries the default set fields:
// the server writes its own rules over them.
func TestMatchmakeTicketRankedClient(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	n := &NakamaClient{conn: a, writeQueue: make(chan []byte, 1), closed: make(chan struct{})}
	if err := n.Matchmake(NakamaMatchmakerRequest{Mode: "ranked", Game: "g", GameBuild: "b", Region: "r", RankedBestOf: 3}); err != nil {
		t.Fatal(err)
	}
	var env struct {
		Add struct {
			Query            string            `json:"query"`
			StringProperties map[string]string `json:"string_properties"`
		} `json:"matchmaker_add"`
	}
	if err := json.Unmarshal(<-n.writeQueue, &env); err != nil {
		t.Fatal(err)
	}
	p := env.Add.StringProperties
	if p["ranked_client"] != rankedClientGeneration || p["ranked_best_of"] != "3" || p["ranked_switch_sides"] != "false" {
		t.Fatalf("properties %v", p)
	}
	if strings.Contains(env.Add.Query, "ranked_client") || !strings.Contains(env.Add.Query, "+properties.mode:ranked") {
		t.Fatalf("query %q", env.Add.Query)
	}
}

// A tournament set's rules on a setup (applyLocalMatchRules): applying them
// and then nil gives this game's own options back; a second apply keeps the
// options from before the first; a netplay session refuses them; and a
// save while they apply writes the player's own options, not the rules.
func TestApplyLocalMatchRules(t *testing.T) {
	s := rulesTestSystem(2, 99, 100, false)
	if err := s.cfg.SetValueUpdate("Options.Time", "99"); err != nil {
		t.Fatal(err)
	}
	// As a loaded config is (this bare one settles in two passes).
	s.cfg.normalize()
	s.cfg.normalize()
	before := syncTestSettings(t, s.cfg)
	if changed, err := s.applyLocalMatchRules(nil); err != nil || changed {
		t.Fatalf("nil with nothing applied: changed %v err %v", changed, err)
	}
	first := rulesFromMap(map[string]string{"rounds": "3", "time": "60", "guard_break": "true"})
	if changed, err := s.applyLocalMatchRules(&first); err != nil || !changed {
		t.Fatalf("apply: changed %v err %v", changed, err)
	}
	if o := s.cfg.Options; o.Match.Wins != 3 || o.Time != 60 || !o.GuardBreak || o.Life != 100 {
		t.Fatalf("rules not applied: wins %d time %d guard break %v life %v", o.Match.Wins, o.Time, o.GuardBreak, o.Life)
	}
	// A save while the rules apply keeps the player's own options.
	path := t.TempDir() + "/config.ini"
	if err := s.cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	saved, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(saved), "99") || strings.Contains(string(saved), "60") {
		t.Fatalf("the save wrote the rules:\n%s", saved)
	}
	// The second apply starts from the options before the first: rules it
	// leaves out are the player's again.
	second := rulesFromMap(map[string]string{"life": "150"})
	if _, err := s.applyLocalMatchRules(&second); err != nil {
		t.Fatal(err)
	}
	if o := s.cfg.Options; o.Match.Wins != 2 || o.Time != 99 || o.GuardBreak || o.Life != 150 {
		t.Fatalf("second apply: wins %d time %d guard break %v life %v", o.Match.Wins, o.Time, o.GuardBreak, o.Life)
	}
	if changed, err := s.applyLocalMatchRules(nil); err != nil || !changed {
		t.Fatalf("restore: changed %v err %v", changed, err)
	}
	if after := syncTestSettings(t, s.cfg); !reflect.DeepEqual(after, before) {
		t.Fatalf("options not restored:\nbefore %v\nafter  %v", before, after)
	}
	if s.localRulesSaved != nil {
		t.Fatal("saved options kept after the restore")
	}
	// Refused while a netplay session's override applies.
	s.netplayOverride.Active = true
	if _, err := s.applyLocalMatchRules(&first); err == nil {
		t.Fatal("rules applied during a netplay session")
	}
	if s.cfg.Options.Match.Wins != 2 {
		t.Fatal("a refused apply changed the options")
	}
}

// A game speed rule is not saved either: a save while it applies writes
// the player's own GameSpeed and GameSpeedStep (normalize writes the
// options it clamps into the INI file, so applying the rules must not
// call it).
func TestApplyLocalMatchRulesKeepsGameSpeedOutOfTheSave(t *testing.T) {
	s := rulesTestSystem(2, 99, 100, false)
	s.cfg.Options.GameSpeedStep = 3
	s.cfg.normalize()
	s.cfg.normalize()
	rules := rulesFromMap(map[string]string{"game_speed": "-3"})
	if _, err := s.applyLocalMatchRules(&rules); err != nil {
		t.Fatal(err)
	}
	if o := s.cfg.Options; o.GameSpeed != -3 || o.GameSpeedStep != defaultGameSpeedStep {
		t.Fatalf("rules not applied: speed %d step %d", o.GameSpeed, o.GameSpeedStep)
	}
	path := t.TempDir() + "/config.ini"
	if err := s.cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	saved, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(saved)
	if !regexp.MustCompile(`(?m)^\s*GameSpeed\s*=\s*0\s*$`).MatchString(text) ||
		!regexp.MustCompile(`(?m)^\s*GameSpeedStep\s*=\s*3\s*$`).MatchString(text) {
		t.Fatalf("the save wrote the game speed rule:\n%s", text)
	}
	if _, err := s.applyLocalMatchRules(nil); err != nil {
		t.Fatal(err)
	}
	if o := s.cfg.Options; o.GameSpeed != 0 || o.GameSpeedStep != 3 {
		t.Fatalf("not restored: speed %d step %d", o.GameSpeed, o.GameSpeedStep)
	}
}
