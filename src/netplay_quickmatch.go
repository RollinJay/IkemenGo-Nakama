package main

import (
	"fmt"
	"sort"
	"strconv"
)

// Quick match rules: the casual rules a player chooses before a quick match
// search (external/script/lobby.lua, lobby.f_matchSettings). Each rule is
// "Any" (not set) or a value. A ticket carries the values as numeric
// properties, qm_<rule key> (qm_rounds, qm_time, ...; a boolean is 0 or 1),
// and its query keeps away tickets with another value of the same rule:
//
//	-properties.qm_rounds:<2 -properties.qm_rounds:>2
//
// A ticket without the property (Any, or an older game) is not kept away,
// so a player with Any meets players with any values. Two tickets with
// different values each keep the other away, so they never meet, also when
// the server checks only one ticket's query against the other (Nakama's
// matchmaker.rev_precision, false by default). A ticket with values also
// asks for tickets of games that know these rules (qm_client), since an
// older game hosting the session would play by its own options; as the
// older game's query accepts it, the server's matchmaker hook adds to an
// older game's query a clause that keeps tickets with rules (qm_rules)
// away (nakama/modules/ikemen_matchmaker.lua).
//
// When two tickets are matched, both games work out the session's rules from
// the two tickets (quickMatchRulesOf): a rule one player set is played by
// its value, a rule both left at Any by the host's own options. Should two
// tickets with different values meet (a server that checks one query only),
// the first ticket's value wins: the first player hosts on both games.

// quickMatchClientVersion is what this game sends as qm_client: it knows
// the qm_* rules and plays a quick match by them.
const quickMatchClientVersion = "1"

// quickMatchPropertyPrefix starts the ticket property of each rule.
const quickMatchPropertyPrefix = "qm_"

// quickMatchTicket is the ticket's part for the rules: the numeric
// properties and the query clauses (sorted).
func quickMatchTicket(r NetplayMatchRules) (props map[string]float64, query []string) {
	props = map[string]float64{}
	r = r.clamped()
	for _, f := range netplayRuleFields {
		var v int
		if f.isBool {
			b := *f.boolFld(&r)
			if b == nil {
				continue
			}
			if *b {
				v = 1
			}
		} else {
			n := *f.intField(&r)
			if n == nil {
				continue
			}
			v = *n
		}
		key := quickMatchPropertyPrefix + f.key
		props[key] = float64(v)
		query = append(query,
			fmt.Sprintf("-properties.%s:<%d", key, v),
			fmt.Sprintf("-properties.%s:>%d", key, v))
	}
	if len(props) > 0 {
		query = append(query, "+properties.qm_client:"+quickMatchClientVersion)
	}
	sort.Strings(query)
	return props, query
}

// quickMatchRulesFromProperties reads a matched ticket's rules (its qm_*
// properties); a rule it does not carry is Any.
func quickMatchRulesFromProperties(props map[string]any) NetplayMatchRules {
	return parseNetplayMatchRules(func(key string) (string, bool) {
		switch v := props[quickMatchPropertyPrefix+key].(type) {
		case float64:
			return strconv.FormatFloat(v, 'f', -1, 64), true
		case string:
			return v, true
		case bool:
			return strconv.FormatBool(v), true
		}
		return "", false
	})
}

// mergeQuickMatchRules is the session's rules from the host's (first) and
// the guest's: each rule set in either, the host's value where both set it.
func mergeQuickMatchRules(host, guest NetplayMatchRules) NetplayMatchRules {
	out := host
	for _, f := range netplayRuleFields {
		if f.isBool {
			if p := f.boolFld(&out); *p == nil {
				*p = *f.boolFld(&guest)
			}
		} else if p := f.intField(&out); *p == nil {
			*p = *f.intField(&guest)
		}
	}
	return out
}

// quickMatchRulesOf is the rules of a matched quick match: nil for a ranked
// session (the server's rules) or a match of other than two players. Every
// game of the pair gets the same answer: Nakama sends all of them the users
// in one order.
func quickMatchRulesOf(m *NakamaMatchmakerMatched) *NetplayMatchRules {
	if m == nil || len(m.Users) != 2 || m.SessionMode() == "ranked" {
		return nil
	}
	r := mergeQuickMatchRules(
		quickMatchRulesFromProperties(m.Users[0].Properties),
		quickMatchRulesFromProperties(m.Users[1].Properties))
	return &r
}
