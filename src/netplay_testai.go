package main

import (
	"errors"
	"fmt"
	"log"
	"math"
	"strconv"
	"strings"
)

// Test AI for online tests.
//
// A game launched with -netplay-ai <level> lets the engine's CPU AI drive the
// players it would drive with its own controller in a netplay session (Host
// Game / Join Game, Quick Match, a lobby match), so that a developer or a
// server runner can run online tests without anyone at the keyboard. Level 0
// joins as a tester played by a person (to face a test AI).
//
// The AI runs inside the simulation: a CPU player's character changes state
// through its own AI code (AILevel triggers) and the engine's button jam, both
// fed by the engine's random numbers. Its buttons cannot be sent over the
// wire like a pad's, so both games run that player as CPU at the same level.
// The session handshake carries what each game asks for; both games apply the
// same agreement at the same point of each fight, before its first frame, and
// aiLevel is part of the rollback state from there. The learned CBR layer
// never drives in netplay (cbrLive), so the AI is the engine's and the
// character's own on both machines.
//
// Who may use it:
//   - Host Game / Join Game (no server): only when both games were launched
//     with the flag (each states it in the handshake).
//   - Nakama: only accounts the server runner allows
//     (nakama/modules/ikemen_test_ai.lua: IKEMEN_TEST_AI,
//     IKEMEN_TEST_AI_USERS). The server writes each tester's level into the
//     matchmaker ticket or the lobby member list; both games check that the
//     claims in the handshake are exactly what the server wrote.
//   - Never in ranked play.

const (
	// syncTestAIVersion is the handshake version of a game that knows about
	// test AI and has a reason to say so (its own flag, or a server pairing
	// with a tester). A game without either sends syncConfigVersion, as
	// before, so normal sessions with older games are unchanged. An older
	// game refuses version 2 ("Sync config version mismatch") before any
	// frame runs.
	syncTestAIVersion uint16 = 2
	// replayFormatTestAIVersion is the format of a session replay file
	// (IKRPLCFG) of a session with test AI; older engines refuse it.
	replayFormatTestAIVersion uint16 = 3
	// testAIMaxLevel is the highest AI level.
	testAIMaxLevel = 8
)

var (
	errTestAIBothFlags = errors.New("Test AI needs both games started with -netplay-ai")
	errTestAIOldPeer   = errors.New("Test AI: the other game is an older version that cannot run test AI")
	errTestAIServer    = errors.New("Test AI does not match what the server allowed")
	errTestAIRanked    = errors.New("Test AI is never used in ranked matches")
	errTestAIBadClaim  = errors.New("Test AI: the other game sent an invalid test AI level")
)

// testAIFlag is the -netplay-ai launch flag.
type testAIFlag struct {
	on    bool
	level int
}

// parseTestAIFlag reads the value of -netplay-ai: a whole number from 0 to 8.
func parseTestAIFlag(value string) (testAIFlag, error) {
	v := strings.TrimSpace(value)
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 || n > testAIMaxLevel {
		return testAIFlag{}, fmt.Errorf("-netplay-ai: %q is not a level from 0 to %d (1-%d: CPU level, 0: a person as a tester)", value, testAIMaxLevel, testAIMaxLevel)
	}
	return testAIFlag{on: true, level: n}, nil
}

// NetplayTestAI is what a game says about itself in the handshake.
type NetplayTestAI struct {
	Level int `json:"level"` // 0 = a person (tester), 1-8 = CPU level
}

// NetplayTestAIAgreement is what both games agreed for the session. Host and
// Guest are -1 (no flag), 0 (a person) or 1-8 (CPU level).
type NetplayTestAIAgreement struct {
	Host   int    `json:"host"`
	Guest  int    `json:"guest"`
	Source string `json:"source"` // "p2p" (both flags) or "server" (Nakama allowed it)
}

// valid reports whether the agreement's levels are in range.
func (a *NetplayTestAIAgreement) valid() bool {
	return a != nil && a.Host >= -1 && a.Host <= testAIMaxLevel && a.Guest >= -1 && a.Guest <= testAIMaxLevel &&
		(a.Host >= 0 || a.Guest >= 0)
}

// any reports whether a CPU level applies to a side.
func (a *NetplayTestAIAgreement) any() bool {
	return a != nil && (a.Host > 0 || a.Guest > 0)
}

func (a *NetplayTestAIAgreement) clone() *NetplayTestAIAgreement {
	if a == nil {
		return nil
	}
	c := *a
	return &c
}

func testAISideText(level int) string {
	switch {
	case level > 0:
		return fmt.Sprintf("CPU level %d", level)
	case level == 0:
		return "a person"
	}
	return "no test AI"
}

// String is the session's log line (no user IDs, no keys).
func (a *NetplayTestAIAgreement) String() string {
	how := "both games started with -netplay-ai"
	if a.Source == "server" {
		how = "allowed by the server"
	}
	return fmt.Sprintf("host: %s, guest: %s; %s", testAISideText(a.Host), testAISideText(a.Guest), how)
}

// testAIClaim is what this game says about itself, nil without the flag.
func (s *System) testAIClaim() *NetplayTestAI {
	if !s.testAIFlag.on {
		return nil
	}
	return &NetplayTestAI{Level: s.testAIFlag.level}
}

// serverTestAIFor is the server's values for the session nc (host, guest;
// -1 = not a tester), nil for a session without a server (Host Game / Join
// Game).
func serverTestAIFor(nc *NetConnection) *[2]int {
	if nc == nil || !nc.online {
		return nil
	}
	if nc.serverTestAI != nil {
		v := *nc.serverTestAI
		return &v
	}
	return &[2]int{-1, -1}
}

// handshakeVersion is the sync version this game sends: version 2 when it
// has the flag or the server paired it with a tester, else version 1.
func handshakeVersion(claim *NetplayTestAI, server *[2]int) uint16 {
	if claim != nil || (server != nil && (server[0] >= 0 || server[1] >= 0)) {
		return syncTestAIVersion
	}
	return syncConfigVersion
}

// peerTestAIClaim reads the other game's handshake: its claim (nil when it
// has no flag) and whether it knows about test AI (version 2).
func peerTestAIClaim(p SyncHandshake) (claim *NetplayTestAI, knows bool, err error) {
	switch p.SyncVersion {
	case syncConfigVersion:
		return nil, false, nil
	case syncTestAIVersion:
		if p.TestAI != nil && (p.TestAI.Level < 0 || p.TestAI.Level > testAIMaxLevel) {
			return nil, true, errTestAIBadClaim
		}
		return p.TestAI, true, nil
	}
	return nil, false, Error("Sync config version mismatch")
}

// agreeTestAI decides the session's test AI from the server's values (nil
// for a session without a server) and each game's claim (nil = no flag).
// Both games call it with the same inputs, so both succeed or both fail.
func agreeTestAI(server *[2]int, hostClaim, guestClaim *NetplayTestAI) (*NetplayTestAIAgreement, error) {
	level := func(c *NetplayTestAI) int {
		if c == nil {
			return -1
		}
		return c.Level
	}
	h, g := level(hostClaim), level(guestClaim)
	for _, v := range []int{h, g} {
		if v < -1 || v > testAIMaxLevel {
			return nil, errTestAIBadClaim
		}
	}
	if server == nil {
		switch {
		case h < 0 && g < 0:
			return nil, nil
		case h < 0 || g < 0:
			return nil, errTestAIBothFlags
		}
		return &NetplayTestAIAgreement{Host: h, Guest: g, Source: "p2p"}, nil
	}
	sh, sg := server[0], server[1]
	if sh < -1 || sh > testAIMaxLevel || sg < -1 || sg > testAIMaxLevel {
		return nil, errTestAIServer
	}
	if h != sh || g != sg {
		return nil, errTestAIServer
	}
	if h < 0 && g < 0 {
		return nil, nil
	}
	return &NetplayTestAIAgreement{Host: h, Guest: g, Source: "server"}, nil
}

// sessionTestAI decides the session's test AI once both handshakes are
// known: the agreement, or why the session does not start.
func (s *System) sessionTestAI(nc *NetConnection, hostClaim, guestClaim *NetplayTestAI, peerKnows bool) (*NetplayTestAIAgreement, error) {
	agreement, err := agreeTestAI(serverTestAIFor(nc), hostClaim, guestClaim)
	if err != nil {
		return nil, err
	}
	if agreement == nil {
		return nil, nil
	}
	// An older game would run that player from its (empty) inputs.
	if !peerKnows {
		return nil, errTestAIOldPeer
	}
	// Ranked: the set the matchmaker began (both games read it from the same
	// matched tickets), or the session the matchmaker made as ranked.
	if nc != nil && nc.online && (s.rankedSet.Active() || (s.nakama != nil && s.nakama.RankedSession())) {
		return nil, errTestAIRanked
	}
	return agreement, nil
}

// noteTestAIFailure keeps err as the session's warning (getSessionWarning)
// and returns it.
func (s *System) noteTestAIFailure(err error) error {
	if s.sessionWarning == "" {
		s.sessionWarning = err.Error()
	}
	return err
}

// netplayTestAI is the session's agreement, nil without test AI.
func (s *System) netplayTestAI() *NetplayTestAIAgreement {
	if !s.netplayOverride.Active {
		return nil
	}
	return s.netplayOverride.TestAI
}

// testAIInSession reports whether this game has the flag or plays a session
// with test AI: ranked play is refused then.
func (s *System) testAIInSession() bool {
	return s.testAIFlag.on || s.netplayTestAI() != nil
}

// testAIPlayers returns the level test AI gives each player (0: untouched):
// the players whose input slot (inputRemap) is the host's slot (slots[0])
// get levels[0], the guest's (slots[1]) levels[1], when the level is above
// 0. A player counts only while it is human (Lua left aiLevel 0) or test AI
// set it earlier (applied): a CPU partner keeps its own level. Attached
// characters (above MaxSimul*2) are never players.
func testAIPlayers(levels [2]int, slots [2]int, aiLevel []float32, inputRemap []int, applied []bool) []float32 {
	out := make([]float32, len(aiLevel))
	for pn := range aiLevel {
		if pn >= MaxSimul*2 || pn >= len(inputRemap) {
			break
		}
		if aiLevel[pn] != 0 && (pn >= len(applied) || !applied[pn]) {
			continue
		}
		for side := 0; side < 2; side++ {
			if levels[side] > 0 && inputRemap[pn] == slots[side] {
				out[pn] = float32(Min(levels[side], testAIMaxLevel))
				break
			}
		}
	}
	return out
}

// testAIStreamLevels reads a stream header's test_ai_players: per player, a
// level from 0 to 8 (anything else counts as 0).
func testAIStreamLevels(levels []float32) []float32 {
	out := make([]float32, MaxPlayerNo)
	for pn, lv := range levels {
		if pn >= MaxSimul*2 {
			break
		}
		f := float64(lv)
		if math.IsNaN(f) || f != math.Trunc(f) || f < 0 || f > testAIMaxLevel {
			continue
		}
		out[pn] = lv
	}
	return out
}

// testAILevelsNow returns the level test AI gives each player in the fight
// about to start, or nil when it gives none.
func (s *System) testAILevelsNow() []float32 {
	applied := s.testAIApplied[:]
	if rf := s.replayFile; rf != nil {
		// A live replay (a watched lobby match) or a match replay: the
		// stream says which players the AI drove.
		if rf.liveBuffer != nil {
			if header := rf.liveBuffer.Header(); header != nil && len(header.TestAIPlayers) > 0 {
				return testAIStreamLevels(header.TestAIPlayers)
			}
			return nil
		}
		// A session replay file: its agreement, host slot 0.
		if a := rf.testAI; a.any() {
			return testAIPlayers([2]int{a.Host, a.Guest}, [2]int{0, 1}, s.aiLevel[:], s.inputRemap[:], applied)
		}
		return nil
	}
	a := s.netplayTestAI()
	if !a.any() {
		return nil
	}
	var slots [2]int
	switch {
	case s.rollback.session != nil && !s.rollback.session.syncTest:
		// GGPO's input 0 is the host's, 1 the guest's.
		slots = [2]int{0, 1}
	case s.netConnection != nil:
		nc := s.netConnection
		if nc.host {
			slots = [2]int{nc.locIn, nc.remIn}
		} else {
			slots = [2]int{nc.remIn, nc.locIn}
		}
	default:
		return nil
	}
	return testAIPlayers([2]int{a.Host, a.Guest}, slots, s.aiLevel[:], s.inputRemap[:], applied)
}

// applyTestAI makes the players test AI drives CPU players at its level, for
// the fight about to start (after its characters are loaded, before its first
// frame). Both games of a session do it at the same point with the same
// data. Characters loaded later (Turns members) read aiLevel when they are
// made.
func (s *System) applyTestAI() {
	levels := s.testAILevelsNow()
	for pn, lv := range levels {
		if lv <= 0 || pn >= len(s.aiLevel) {
			continue
		}
		s.aiLevel[pn] = lv
		s.testAIApplied[pn] = true
		for _, c := range s.chars[pn] {
			if c != nil {
				c.controller = ^pn
			}
		}
	}
}

// restoreTestAI gives the players test AI drove back to the scripts as
// humans once the match is over, so that no level reaches the menus or the
// next session's input slots.
func (s *System) restoreTestAI() {
	for pn, on := range s.testAIApplied {
		if !on {
			continue
		}
		s.testAIApplied[pn] = false
		if pn < len(s.aiLevel) {
			s.aiLevel[pn] = 0
		}
		for _, c := range s.chars[pn] {
			if c != nil {
				c.controller = pn
			}
		}
	}
}

// currentTestAIPlayers returns the level test AI gave each player of the
// fight (nil when it drives none), for the stream header.
func currentTestAIPlayers() []float32 {
	var out []float32
	for pn, on := range sys.testAIApplied {
		if on && pn < len(sys.aiLevel) {
			if out == nil {
				out = make([]float32, MaxSimul*2)
			}
			if pn < len(out) {
				out[pn] = sys.aiLevel[pn]
			}
		}
	}
	return out
}

// testAIHuman reports whether player pn counts as human in a netplay
// session: Lua left it human, or test AI drives it.
func testAIHuman(pn int) bool {
	if pn < 0 || pn >= len(sys.aiLevel) {
		return false
	}
	return sys.aiLevel[pn] == 0 || (pn < len(sys.testAIApplied) && sys.testAIApplied[pn])
}

// testAINameLabel is the prefix the fight screen draws before the name of a
// player test AI drives.
const testAINameLabel = "TEST AI "

// testAIName returns name with the test AI label for player charpn when test
// AI drives it and font f draws the label; name otherwise.
func testAIName(name string, charpn int, f *Fnt, bank int32) string {
	if charpn < 0 || charpn >= len(sys.testAIApplied) || !sys.testAIApplied[charpn] {
		return name
	}
	if !fontDrawsAll(f, bank, testAINameLabel) {
		return name
	}
	return testAINameLabel + name
}

// logTestAIFlag writes the startup line for the flag (once).
func logTestAIFlag(f testAIFlag) {
	if f.on {
		log.Printf("Test AI flag: -netplay-ai %d (netplay sessions only; the other game and the server must allow it)", f.level)
	}
}

// beginSessionTestAI records the session's agreement (after
// beginSessionOverride) and logs it once per session.
func (s *System) beginSessionTestAI(a *NetplayTestAIAgreement) {
	s.netplayOverride.TestAI = a.clone()
	if a != nil {
		log.Printf("Netplay test AI: on (%s)", a)
	}
}

// testAITicketRequest is the test_ai_req a matchmaker ticket or a lobby join
// carries for this game's flag: its level, or "" without the flag.
func testAITicketRequest() string {
	if !sys.testAIFlag.on {
		return ""
	}
	return strconv.Itoa(sys.testAIFlag.level)
}
