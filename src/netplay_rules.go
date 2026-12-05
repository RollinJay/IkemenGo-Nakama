package main

import (
	"fmt"
	"strconv"
	"strings"

	lua "github.com/yuin/gopher-lua"
)

// NetplayMatchRules are the match rules the host of a netplay session puts
// in the settings it sends the other game (synchronizeNetplayConfig), over
// its own options, so that both games play by them:
//   - in a ranked session, the server's rules (IKEMEN_RANKED_RULES,
//     nakama/modules/ikemen_match_rules.lua), which the matched tickets carry;
//   - in a lobby pairing, the lobby's rules, which its creator chose
//     (setNetplayMatchRules, external/script/lobby.lua).
//
// Quick matches and the old host/join P2P play by the host's own options.
// The guest applies the host's settings as it always has, so a game older
// than these rules plays by them too. A nil field leaves the host's option.
type NetplayMatchRules struct {
	Rounds       *int  `json:"rounds,omitempty"`         // Options.Match.Wins, Options.Simul.Match.Wins and Options.Tag.Match.Wins: 1 to 10
	Time         *int  `json:"time,omitempty"`           // Options.Time: 10 to 999, or -1 for none
	Life         *int  `json:"life,omitempty"`           // Options.Life: 10 to 300 (percent)
	GameSpeed    *int  `json:"game_speed,omitempty"`     // Options.GameSpeed: -9 to 9
	MaxDrawGames *int  `json:"max_draw_games,omitempty"` // Options.Match.MaxDrawGames: -1 to 10
	AutoGuard    *bool `json:"auto_guard,omitempty"`
	GuardBreak   *bool `json:"guard_break,omitempty"`
	Dizzy        *bool `json:"dizzy,omitempty"`
	RedLife      *bool `json:"red_life,omitempty"`
}

// netplayRuleField is a field of NetplayMatchRules as the server and the
// lobbies name it.
type netplayRuleField struct {
	key      string
	low, max int // for numbers
	isBool   bool
	isTime   bool
	intField func(r *NetplayMatchRules) **int
	boolFld  func(r *NetplayMatchRules) **bool
}

var netplayRuleFields = []netplayRuleField{
	{key: "rounds", low: 1, max: 10, intField: func(r *NetplayMatchRules) **int { return &r.Rounds }},
	{key: "time", isTime: true, intField: func(r *NetplayMatchRules) **int { return &r.Time }},
	{key: "life", low: 10, max: 300, intField: func(r *NetplayMatchRules) **int { return &r.Life }},
	{key: "game_speed", low: -9, max: 9, intField: func(r *NetplayMatchRules) **int { return &r.GameSpeed }},
	{key: "max_draw_games", low: -1, max: 10, intField: func(r *NetplayMatchRules) **int { return &r.MaxDrawGames }},
	{key: "auto_guard", isBool: true, boolFld: func(r *NetplayMatchRules) **bool { return &r.AutoGuard }},
	{key: "guard_break", isBool: true, boolFld: func(r *NetplayMatchRules) **bool { return &r.GuardBreak }},
	{key: "dizzy", isBool: true, boolFld: func(r *NetplayMatchRules) **bool { return &r.Dizzy }},
	{key: "red_life", isBool: true, boolFld: func(r *NetplayMatchRules) **bool { return &r.RedLife }},
}

func parseRuleBool(s string) (bool, bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "1", "true", "yes", "on":
		return true, true
	case "0", "false", "no", "off":
		return false, true
	}
	return false, false
}

// clampRuleInt is the value of a number field within its range, as the
// server clamps it; ok is false for a value that is not set (0 for rounds,
// time and life, which have no 0) or not a number.
func (f netplayRuleField) clampRuleInt(s string) (int, bool) {
	v, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil || v != v {
		return 0, false
	}
	n := int(v)
	if v < 0 && float64(n) != v {
		n-- // floor, as the server does
	}
	if f.isTime {
		switch {
		case n == 0:
			return 0, false
		case n < 0:
			return -1, true
		case n < 10:
			return 10, true
		case n > 999:
			return 999, true
		}
		return n, true
	}
	if n == 0 && f.low > 0 {
		return 0, false
	}
	if n < f.low {
		n = f.low
	}
	if n > f.max {
		n = f.max
	}
	return n, true
}

// parseNetplayMatchRules reads match rules: get returns a field's value by
// its key (rounds, time, life, game_speed, max_draw_games, auto_guard,
// guard_break, dizzy, red_life). Values out of range are clamped; a field
// that is missing or not a value of it is left unset.
func parseNetplayMatchRules(get func(key string) (string, bool)) NetplayMatchRules {
	var r NetplayMatchRules
	for _, f := range netplayRuleFields {
		s, ok := get(f.key)
		if !ok {
			continue
		}
		if f.isBool {
			if b, ok := parseRuleBool(s); ok {
				*f.boolFld(&r) = &b
			}
			continue
		}
		if n, ok := f.clampRuleInt(s); ok {
			*f.intField(&r) = &n
		}
	}
	return r
}

// rankedMatchRulesVersion is the version of the rules in ranked tickets
// (ranked_rules) that this game reads.
const rankedMatchRulesVersion = "1"

// rankedClientGeneration is what this game sends as ranked_client: it puts
// the server's match rules in the ranked sessions it hosts. The server
// pairs ranked tickets of one generation only (ranked_gen).
const rankedClientGeneration = "2"

// rankedRulesFromProperties reads the server's rules from a matched ticket's
// properties: the set's rules (the defaults where the ticket has none, never
// this game's options) and, when the ticket carries the server's rules of a
// version this game knows (ranked_rules), the match rules, with FromServer
// true.
func rankedRulesFromProperties(props map[string]any) (set RankedSetRules) {
	str := func(key string) (string, bool) {
		switch v := props[key].(type) {
		case string:
			return v, true
		case float64:
			return strconv.FormatFloat(v, 'f', -1, 64), true
		case bool:
			return strconv.FormatBool(v), true
		}
		return "", false
	}
	set = RankedSetRules{BestOf: 3}
	if s, ok := str("ranked_best_of"); ok {
		if n, err := strconv.ParseFloat(strings.TrimSpace(s), 64); err == nil {
			set.BestOf = int(n)
		}
	}
	if s, ok := str("ranked_switch_sides"); ok {
		set.SwitchSides, _ = parseRuleBool(s)
	}
	if s, ok := str("ranked_winner_keeps_selection"); ok {
		set.WinnerKeepsSelection, _ = parseRuleBool(s)
	}
	set.BestOf = normalizeRankedBestOf(set.BestOf)
	if v, _ := str("ranked_rules"); v == rankedMatchRulesVersion {
		set.FromServer = true
		set.Match = parseNetplayMatchRules(func(key string) (string, bool) { return str("ranked_" + key) })
	}
	return set
}

// Empty reports whether no rule is set.
func (r NetplayMatchRules) Empty() bool {
	for _, f := range netplayRuleFields {
		if f.isBool && *f.boolFld(&r) != nil || !f.isBool && *f.intField(&r) != nil {
			return false
		}
	}
	return true
}

// defaultGameSpeedStep is Options.GameSpeedStep's default
// (resources/defaultConfig.ini): the step a game_speed rule counts in.
const defaultGameSpeedStep = 5

// applyTo sets cfg's options to the rules.
func (r NetplayMatchRules) applyTo(cfg *Config) {
	if r.Rounds != nil {
		cfg.Options.Match.Wins = int32(*r.Rounds)
		cfg.Options.Simul.Match.Wins = int32(*r.Rounds)
		cfg.Options.Tag.Match.Wins = int32(*r.Rounds)
	}
	if r.Time != nil {
		cfg.Options.Time = int32(*r.Time)
	}
	if r.Life != nil {
		cfg.Options.Life = float32(*r.Life)
	}
	if r.GameSpeed != nil {
		// The speed is 60 + GameSpeed*GameSpeedStep frames a second: the
		// step is the default one, so that the host's own step (a config
		// value) cannot change the speed the rules set.
		cfg.Options.GameSpeed = *r.GameSpeed
		cfg.Options.GameSpeedStep = defaultGameSpeedStep
	}
	if r.MaxDrawGames != nil {
		cfg.Options.Match.MaxDrawGames = int32(*r.MaxDrawGames)
	}
	if r.AutoGuard != nil {
		cfg.Options.AutoGuard = *r.AutoGuard
	}
	if r.GuardBreak != nil {
		cfg.Options.GuardBreak = *r.GuardBreak
	}
	if r.Dizzy != nil {
		cfg.Options.Dizzy = *r.Dizzy
	}
	if r.RedLife != nil {
		cfg.Options.RedLife = *r.RedLife
	}
}

// hostSettings are cfg's host settings with the rules applied (cfg itself
// is left as it is).
func (r NetplayMatchRules) hostSettings(cfg *Config) ([]SyncSetting, error) {
	c := *cfg
	r.applyTo(&c)
	return collectSyncSettings(&c, syncHost)
}

// paths are the host settings the rules set.
func (r NetplayMatchRules) paths() []string {
	var out []string
	if r.Rounds != nil {
		out = append(out, "Options.Match.Wins", "Options.Simul.Match.Wins", "Options.Tag.Match.Wins")
	}
	add := func(set bool, path string) {
		if set {
			out = append(out, path)
		}
	}
	add(r.Time != nil, "Options.Time")
	add(r.Life != nil, "Options.Life")
	add(r.GameSpeed != nil, "Options.GameSpeed")
	add(r.GameSpeed != nil, "Options.GameSpeedStep")
	add(r.MaxDrawGames != nil, "Options.Match.MaxDrawGames")
	add(r.AutoGuard != nil, "Options.AutoGuard")
	add(r.GuardBreak != nil, "Options.GuardBreak")
	add(r.Dizzy != nil, "Options.Dizzy")
	add(r.RedLife != nil, "Options.RedLife")
	return out
}

// differences lists the rules that the host settings received do not
// follow (a guest's check of a host that should have applied them).
func (r NetplayMatchRules) differences(cfg *Config, host []SyncSetting) []string {
	expected, err := r.hostSettings(cfg)
	if err != nil {
		return []string{err.Error()}
	}
	want := settingsToMap(expected)
	got := settingsToMap(host)
	var out []string
	for _, path := range r.paths() {
		if got[path] != want[path] {
			out = append(out, fmt.Sprintf("%s=%s (rules say %s)", path, got[path], want[path]))
		}
	}
	return out
}

// String is the rules for the log: "rounds=2 time=99 ...".
func (r NetplayMatchRules) String() string {
	var parts []string
	for _, f := range netplayRuleFields {
		if f.isBool {
			if b := *f.boolFld(&r); b != nil {
				parts = append(parts, fmt.Sprintf("%s=%v", f.key, *b))
			}
		} else if n := *f.intField(&r); n != nil {
			parts = append(parts, fmt.Sprintf("%s=%d", f.key, *n))
		}
	}
	if len(parts) == 0 {
		return "none"
	}
	return strings.Join(parts, " ")
}

// sessionMatchRules are the rules this game, as the host of the session nc,
// applies, and where they come from: the server's in a ranked session or a
// tournament set, otherwise those a script set for the session (a lobby
// pairing, setNetplayMatchRules). expectFromServer is true for a ranked
// session with the server's rules, and for a tournament set, whose guest
// checks that the host applied them.
func (s *System) sessionMatchRules(nc *NetConnection) (rules NetplayMatchRules, source string, expectFromServer bool) {
	if nc != nil && nc.online && s.rankedSet.Active() {
		if set := s.rankedSet.Rules(); set.FromServer {
			// A tournament set's rules are those frozen in its call,
			// which both games read from the server.
			if s.rankedSet.IsTournament() {
				return set.Match, "tournament (server)", true
			}
			return set.Match, "ranked (server)", true
		}
		// A ranked session on a server without rules: the host's options,
		// as before.
		return NetplayMatchRules{}, "", false
	}
	if s.pendingMatchRules != nil {
		return *s.pendingMatchRules, s.pendingMatchRulesSource, false
	}
	return NetplayMatchRules{}, "", false
}

// netplayMatchRulesTable is the rules as a Lua table: {rounds = 2, ...},
// with the fields that are set.
func netplayMatchRulesTable(l *lua.LState, r NetplayMatchRules) *lua.LTable {
	t := l.NewTable()
	for _, f := range netplayRuleFields {
		if f.isBool {
			if b := *f.boolFld(&r); b != nil {
				t.RawSetString(f.key, lua.LBool(*b))
			}
		} else if n := *f.intField(&r); n != nil {
			t.RawSetString(f.key, lua.LNumber(*n))
		}
	}
	return t
}

// netplayMatchRulesFromLua reads rules from a Lua table of that shape.
func netplayMatchRulesFromLua(t *lua.LTable) NetplayMatchRules {
	return parseNetplayMatchRules(func(key string) (string, bool) {
		switch v := t.RawGetString(key).(type) {
		case lua.LNumber:
			return strconv.FormatFloat(float64(v), 'f', -1, 64), true
		case lua.LBool:
			return strconv.FormatBool(bool(v)), true
		case lua.LString:
			return string(v), true
		}
		return "", false
	})
}

// clamped is the rules with each value within its range, as the server
// clamps them (a 0 rounds, time or life is left unset).
func (r NetplayMatchRules) clamped() NetplayMatchRules {
	return parseNetplayMatchRules(r.value)
}

// value is a field's value by its key, as text.
func (r NetplayMatchRules) value(key string) (string, bool) {
	for _, f := range netplayRuleFields {
		if f.key != key {
			continue
		}
		if f.isBool {
			if b := *f.boolFld(&r); b != nil {
				return strconv.FormatBool(*b), true
			}
		} else if n := *f.intField(&r); n != nil {
			return strconv.Itoa(*n), true
		}
	}
	return "", false
}

// fields are the rules that are set, by key, as JSON values.
func (r NetplayMatchRules) fields() map[string]any {
	out := map[string]any{}
	for _, f := range netplayRuleFields {
		if f.isBool {
			if b := *f.boolFld(&r); b != nil {
				out[f.key] = *b
			}
		} else if n := *f.intField(&r); n != nil {
			out[f.key] = *n
		}
	}
	return out
}

// applyLocalMatchRules sets this game's options to rules for local matches
// (a tournament set played on a setup, external/script/tournament.lua):
// the options from before are kept, once, and come back with
// applyLocalMatchRules(nil). Applying other rules over rules starts again
// from the kept options. The options file is not changed: Config.Save
// writes the INI file, which the rules leave alone (applySyncSettings and
// normalize write only the player's own values into it), so a save while
// the rules apply (the pause menu's key configuration) keeps the player's
// own options. Refused during a netplay session, whose override
// keeps options of its own. Reports whether the options changed.
func (s *System) applyLocalMatchRules(rules *NetplayMatchRules) (bool, error) {
	if s.netplayOverride.Active {
		return false, Error("local match rules cannot be set during a netplay session")
	}
	if rules == nil {
		if s.localRulesSaved == nil {
			return false, nil
		}
		saved := s.localRulesSaved
		s.localRulesSaved = nil
		return true, applySyncSettings(&s.cfg, saved, false)
	}
	if s.localRulesSaved == nil {
		saved, err := collectSyncSettings(&s.cfg, syncHost)
		if err != nil {
			return false, err
		}
		s.localRulesSaved = saved
	} else if err := applySyncSettings(&s.cfg, s.localRulesSaved, false); err != nil {
		return false, err
	}
	// Clamped here and not by normalize, which writes the options it
	// clamps (game speed among them) into the INI file.
	rules.clamped().applyTo(&s.cfg)
	return true, nil
}
