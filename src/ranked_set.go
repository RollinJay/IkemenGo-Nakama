package main

import "strconv"

// RankedSetRules describes the rules of a ranked set: the server's
// (IKEMEN_RANKED_RULES), which the matched tickets carry, never the player's
// options (rankedRulesFromProperties). It is presentation/session state and
// is intentionally outside rollback state.
type RankedSetRules struct {
	BestOf               int
	SwitchSides          bool
	WinnerKeepsSelection bool
	// FromServer is true when the tickets carried the server's match rules
	// (a server with ikemen_match_rules.lua): Match are then the rules the
	// host puts in the session. A ranked session on an older server plays
	// by the host's options, as it always did.
	FromServer bool
	Match      NetplayMatchRules
}

// RankedSet tracks a best-of-N series between two player identities. Side
// assignment is separate from player identity so a set can swap physical sides
// between matches without changing who owns the set score.
type RankedSet struct {
	active      bool
	rules       RankedSetRules
	players     [2]string // stable player identity: [0]=player A, [1]=player B
	sidePlayers [2]int    // player index occupying side 1/2; values are 0/1
	wins        [2]int
	matches     int
	winner      int // player index, -1 until set completion
	lastWinner  int // player index who won the immediately preceding match
	selection   [2]string
	// The ranked session's match id, the set's number in the session (1 for
	// the first, then one more for each "Play Another Set"), and whether this
	// set's result was claimed with the server (nakama.submitRankedSet).
	matchID   string
	number    int
	submitted bool
	// kind is "" for a ranked set (the matchmaker's) and "tournament" for
	// a tournament set (nakama.beginSet). tournament names that set.
	// local is a tournament set played on a setup, with no session and no
	// claim.
	kind       string
	tournament RankedSetTournament
	local      bool
}

// RankedSetTournament names the tournament set a RankedSet of kind
// "tournament" plays: the tournament's id, the set's id and its gen.
type RankedSetTournament struct {
	ID  string
	Set string
	Gen int
}

// rankedSetKindTournament is the kind of a tournament set.
const rankedSetKindTournament = "tournament"

func normalizeRankedBestOf(bestOf int) int {
	if bestOf < 1 {
		bestOf = 3
	}
	if bestOf%2 == 0 {
		bestOf++
	}
	if bestOf > 99 {
		bestOf = 99
	}
	return bestOf
}

func (r *RankedSet) Begin(players [2]string, rules RankedSetRules) {
	rules.BestOf = normalizeRankedBestOf(rules.BestOf)
	r.number = 1
	r.matchID = ""
	r.submitted = false
	r.active = true
	r.rules = rules
	r.players = players
	r.sidePlayers = [2]int{0, 1}
	r.wins = [2]int{0, 0}
	r.matches = 0
	r.winner = -1
	r.lastWinner = -1
	r.selection = [2]string{"", ""}
	r.kind = ""
	r.tournament = RankedSetTournament{}
	r.local = false
}

// BeginTournament begins a tournament set. players are the set's a and b
// (in that order, so a claim names them as the server does). hostB puts
// b on side 1 for the first game: side 1 is the session's host. local is
// a set played on a setup: it has no session and is never claimed.
func (r *RankedSet) BeginTournament(players [2]string, rules RankedSetRules, t RankedSetTournament, hostB, local bool) {
	r.Begin(players, rules)
	r.kind = rankedSetKindTournament
	r.tournament = t
	r.local = local
	if hostB {
		r.sidePlayers = [2]int{1, 0}
	}
}

// Kind is "" for a ranked set and "tournament" for a tournament set.
func (r *RankedSet) Kind() string {
	if r == nil {
		return ""
	}
	return r.kind
}

// IsTournament reports whether the active set is a tournament set.
func (r *RankedSet) IsTournament() bool {
	return r.Active() && r.kind == rankedSetKindTournament
}

// Tournament names the tournament set (zero for a ranked set).
func (r *RankedSet) Tournament() RankedSetTournament {
	if r == nil {
		return RankedSetTournament{}
	}
	return r.tournament
}

// Local reports whether the set is a tournament set played on a setup.
func (r *RankedSet) Local() bool { return r != nil && r.local }

func (r *RankedSet) Reset() {
	*r = RankedSet{}
	r.winner = -1
	r.lastWinner = -1
}

func (r *RankedSet) Active() bool { return r != nil && r.active }

func (r *RankedSet) Rules() RankedSetRules {
	if r == nil {
		return RankedSetRules{BestOf: 3}
	}
	return r.rules
}

func (r *RankedSet) BestOf() int { return normalizeRankedBestOf(r.rules.BestOf) }

func (r *RankedSet) MatchesPlayed() int {
	if r == nil {
		return 0
	}
	return r.matches
}

func (r *RankedSet) Wins(player int) int {
	if r == nil || player < 0 || player > 1 {
		return 0
	}
	return r.wins[player]
}

func (r *RankedSet) SetWinner() int {
	if r == nil {
		return -1
	}
	return r.winner
}

func (r *RankedSet) LastWinner() int {
	if r == nil {
		return -1
	}
	return r.lastWinner
}

// PlayerForSide returns the stable player identity currently occupying a game side.
func (r *RankedSet) PlayerForSide(side int) string {
	if r == nil || side < 1 || side > 2 || !r.active {
		return ""
	}
	return r.players[r.sidePlayers[side-1]]
}

// SideForPlayer returns the game side currently assigned to a player identity.
// It returns 0 when the player is not part of the active set.
func (r *RankedSet) SideForPlayer(player int) int {
	if r == nil || player < 0 || player > 1 || !r.active {
		return 0
	}
	for side, owner := range r.sidePlayers {
		if owner == player {
			return side + 1
		}
	}
	return 0
}

// RecordMatch records the winner of one match. winnerSide is the physical game
// side (1 or 2). It returns true when the series is now complete.
// Forfeit ends the active set in favor of the other stable player without
// changing the match score. The forfeiting player loses the set immediately;
// the result remains available through SetWinner() until Reset() or StartNextSet().
func (r *RankedSet) Forfeit(player int) bool {
	if r == nil || !r.active || player < 0 || player > 1 {
		return false
	}
	r.winner = 1 - player
	r.lastWinner = r.winner
	return true
}

// StartNextSet resets the score and side assignment while retaining the same
// two stable players and negotiated rules. It is used after a completed ranked
// set when both players elect to play another set.
//
// A tournament set is one set: the next set is a new call.
func (r *RankedSet) StartNextSet() bool {
	if r == nil || !r.active || r.winner < 0 || r.kind == rankedSetKindTournament {
		return false
	}
	r.sidePlayers = [2]int{0, 1}
	r.wins = [2]int{0, 0}
	r.matches = 0
	r.winner = -1
	r.lastWinner = -1
	r.selection = [2]string{"", ""}
	r.number++
	r.submitted = false
	return true
}

// SetMatchID names the ranked session the set is played in.
func (r *RankedSet) SetMatchID(matchID string) {
	if r != nil {
		r.matchID = matchID
	}
}

// MatchID is the ranked session's match id ("" when unknown).
func (r *RankedSet) MatchID() string {
	if r == nil {
		return ""
	}
	return r.matchID
}

// Number is the set's number in its session: 1 for the first set.
func (r *RankedSet) Number() int {
	if r == nil || r.number < 1 {
		return 1
	}
	return r.number
}

// Claim returns the winner of a decided set to claim with the server, once:
// false when the set is not decided or was claimed already.
func (r *RankedSet) Claim() (winner string, ok bool) {
	if r == nil || !r.active || r.winner < 0 || r.submitted {
		return "", false
	}
	r.submitted = true
	return r.players[r.winner], true
}

// ClaimTournament returns a decided tournament set's result to claim with
// the server, once: the winner ("a" or "b") and the games ({a's, b's}).
// scores is nil when the set ended by a forfeit before its last game: the
// server takes a score only when the winner won the set's games. ok is
// false for a ranked set, a local set, a set not decided, or one claimed
// already.
func (r *RankedSet) ClaimTournament() (winner string, scores []int, ok bool) {
	if r == nil || r.kind != rankedSetKindTournament || r.local {
		return "", nil, false
	}
	if _, ok := r.Claim(); !ok {
		return "", nil, false
	}
	winner = "a"
	if r.winner == 1 {
		winner = "b"
	}
	need := r.BestOf()/2 + 1
	if r.wins[r.winner] == need && r.wins[1-r.winner] < need {
		scores = []int{r.wins[0], r.wins[1]}
	}
	return winner, scores, true
}

func (r *RankedSet) RecordMatch(winnerSide int) bool {
	if r == nil || !r.active || winnerSide < 1 || winnerSide > 2 {
		return false
	}
	player := r.sidePlayers[winnerSide-1]
	r.wins[player]++
	r.matches++
	r.lastWinner = player

	needed := r.BestOf()/2 + 1
	if r.wins[player] >= needed {
		r.winner = player
		return true
	}

	if r.rules.SwitchSides {
		r.sidePlayers[0], r.sidePlayers[1] = r.sidePlayers[1], r.sidePlayers[0]
	}
	return false
}

// SetSelectionToken records a character/team selection signature for a player.
// The signature deliberately excludes palettes so a winner can keep the same
// character/team while changing colors.
func (r *RankedSet) SetSelectionToken(player int, token string) {
	if r == nil || player < 0 || player > 1 {
		return
	}
	r.selection[player] = token
}

func (r *RankedSet) SelectionToken(player int) string {
	if r == nil || player < 0 || player > 1 {
		return ""
	}
	return r.selection[player]
}

// WinnerSelectionLocked reports whether a player's prior selection must be
// preserved. Only the previous match winner is subject to this rule.
func (r *RankedSet) WinnerSelectionLocked(player int) bool {
	return r != nil && r.active && r.rules.WinnerKeepsSelection && r.lastWinner == player
}

// tournamentSetID is the id a tournament set's claim goes by:
// "t:<tournament id>:<set id>:<gen>".
func tournamentSetID(t RankedSetTournament) string {
	return "t:" + t.ID + ":" + t.Set + ":" + strconv.Itoa(t.Gen)
}
