package main

// Test AI for online tests (netplay_testai.go): the flag, the handshake's
// agreement, which players the AI drives, replays, the Nakama client's
// tickets and pairings, and the fight screen's label.

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	lua "github.com/yuin/gopher-lua"
)

func TestParseTestAIFlag(t *testing.T) {
	for _, v := range []string{"0", "1", "4", "8", " 8 "} {
		f, err := parseTestAIFlag(v)
		if err != nil || !f.on {
			t.Errorf("%q: %v %+v", v, err, f)
		}
	}
	if f, _ := parseTestAIFlag("8"); f.level != 8 {
		t.Errorf("level %d", f.level)
	}
	if f, _ := parseTestAIFlag("0"); f.level != 0 || !f.on {
		t.Errorf("a person as a tester: %+v", f)
	}
	for _, v := range []string{"9", "-1", "true", "", "x", "1.5", "08x"} {
		if f, err := parseTestAIFlag(v); err == nil || f.on {
			t.Errorf("%q accepted: %+v", v, f)
		}
	}
}

func testAIClaimOf(level int) *NetplayTestAI { return &NetplayTestAI{Level: level} }

func TestAgreeTestAI(t *testing.T) {
	type tc struct {
		name         string
		server       *[2]int
		host, guest  *NetplayTestAI
		want         *NetplayTestAIAgreement
		wantErr      error
		wantAnyError bool
	}
	cases := []tc{
		{name: "p2p none", want: nil},
		{name: "p2p host only", host: testAIClaimOf(8), wantErr: errTestAIBothFlags},
		{name: "p2p guest only", guest: testAIClaimOf(8), wantErr: errTestAIBothFlags},
		{name: "p2p 8/0", host: testAIClaimOf(8), guest: testAIClaimOf(0), want: &NetplayTestAIAgreement{8, 0, "p2p"}},
		{name: "p2p 3/8", host: testAIClaimOf(3), guest: testAIClaimOf(8), want: &NetplayTestAIAgreement{3, 8, "p2p"}},
		{name: "p2p 0/0", host: testAIClaimOf(0), guest: testAIClaimOf(0), want: &NetplayTestAIAgreement{0, 0, "p2p"}},
		{name: "p2p out of range", host: testAIClaimOf(9), guest: testAIClaimOf(8), wantErr: errTestAIBadClaim},
		{name: "online normal", server: &[2]int{-1, -1}, want: nil},
		{name: "online equal", server: &[2]int{8, 4}, host: testAIClaimOf(8), guest: testAIClaimOf(4), want: &NetplayTestAIAgreement{8, 4, "server"}},
		{name: "online one tester", server: &[2]int{-1, 8}, guest: testAIClaimOf(8), want: &NetplayTestAIAgreement{-1, 8, "server"}},
		{name: "online level differs", server: &[2]int{8, 4}, host: testAIClaimOf(8), guest: testAIClaimOf(5), wantErr: errTestAIServer},
		{name: "online claim the server did not write", server: &[2]int{-1, -1}, host: testAIClaimOf(8), wantErr: errTestAIServer},
		{name: "online old server with both flags", server: &[2]int{-1, -1}, host: testAIClaimOf(8), guest: testAIClaimOf(8), wantErr: errTestAIServer},
		{name: "online server says tester, game has no flag", server: &[2]int{8, -1}, wantErr: errTestAIServer},
		{name: "online server out of range", server: &[2]int{12, -1}, host: testAIClaimOf(8), wantErr: errTestAIServer},
		{name: "online claim out of range", server: &[2]int{-1, -1}, host: testAIClaimOf(-3), wantErr: errTestAIBadClaim},
	}
	for _, c := range cases {
		got, err := agreeTestAI(c.server, c.host, c.guest)
		if c.wantErr != nil {
			if !errors.Is(err, c.wantErr) {
				t.Errorf("%s: error %v, want %v", c.name, err, c.wantErr)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		if (got == nil) != (c.want == nil) || (got != nil && *got != *c.want) {
			t.Errorf("%s: %+v, want %+v", c.name, got, c.want)
		}
	}
}

// A ranked session never runs with test AI, and an older peer (version 1)
// never gets an agreement it cannot apply.
func TestSessionTestAIRankedAndOldPeer(t *testing.T) {
	s := &System{}
	nc := &NetConnection{online: true, serverTestAI: &[2]int{8, 8}}
	if _, err := s.sessionTestAI(nc, testAIClaimOf(8), testAIClaimOf(8), false); !errors.Is(err, errTestAIOldPeer) {
		t.Errorf("old peer: %v", err)
	}
	s.rankedSet.Begin([2]string{"a", "b"}, RankedSetRules{BestOf: 3})
	if _, err := s.sessionTestAI(nc, testAIClaimOf(8), testAIClaimOf(8), true); !errors.Is(err, errTestAIRanked) {
		t.Errorf("ranked: %v", err)
	}
	// A tournament set is not ranked: the server's levels apply.
	var ts System
	ts.rankedSet.BeginTournament([2]string{"a", "b"}, RankedSetRules{BestOf: 3}, RankedSetTournament{ID: "t1", Set: "W1-1", Gen: 1}, false, false)
	if a, err := ts.sessionTestAI(nc, testAIClaimOf(8), testAIClaimOf(8), true); err != nil || a == nil {
		t.Errorf("tournament set: %+v %v", a, err)
	}
	// A ranked session without test AI is unchanged.
	if a, err := s.sessionTestAI(&NetConnection{online: true, serverTestAI: &[2]int{-1, -1}}, nil, nil, false); a != nil || err != nil {
		t.Errorf("ranked without test AI: %v %v", a, err)
	}
	// An online connection without server values counts as no tester.
	if _, err := s.sessionTestAI(&NetConnection{online: true}, testAIClaimOf(8), testAIClaimOf(8), true); !errors.Is(err, errTestAIServer) {
		t.Errorf("online without values: %v", err)
	}
}

// tapConn records what one side writes.
type tapConn struct {
	net.Conn
	mu  sync.Mutex
	buf bytes.Buffer
}

func (c *tapConn) Write(p []byte) (int, error) {
	c.mu.Lock()
	c.buf.Write(p)
	c.mu.Unlock()
	return c.Conn.Write(p)
}

// firstFrame decodes the first length-prefixed JSON frame written.
func (c *tapConn) firstFrame(t *testing.T) (SyncHandshake, map[string]any) {
	t.Helper()
	c.mu.Lock()
	defer c.mu.Unlock()
	b := c.buf.Bytes()
	if len(b) < 4 {
		t.Fatalf("nothing written")
	}
	n := int(binary.LittleEndian.Uint32(b[:4]))
	if len(b) < 4+n {
		t.Fatalf("short frame")
	}
	var h SyncHandshake
	var raw map[string]any
	if err := json.Unmarshal(b[4:4+n], &h); err != nil {
		t.Fatal(err)
	}
	_ = json.Unmarshal(b[4:4+n], &raw)
	return h, raw
}

// syncPairTestAI is syncPair with the server's values and the bytes each
// side wrote.
func syncPairTestAI(t *testing.T, host, guest *System, online bool, server *[2]int) (herr, gerr error, hostTap, guestTap *tapConn) {
	t.Helper()
	a, b := net.Pipe()
	t.Cleanup(func() { a.Close(); b.Close() })
	hostTap, guestTap = &tapConn{Conn: a}, &tapConn{Conn: b}
	hc := &NetConnection{conn: hostTap, host: true, online: online, serverTestAI: server}
	gc := &NetConnection{conn: guestTap, online: online, serverTestAI: server}
	errs := make(chan error, 1)
	go func() {
		_, err := guest.synchronizeNetplayConfig(gc)
		errs <- err
	}()
	_, herr = host.synchronizeNetplayConfig(hc)
	if herr != nil {
		a.Close()
	}
	return herr, <-errs, hostTap, guestTap
}

func testAISystem(level int) *System {
	s := rulesTestSystem(2, 99, 100, false)
	if level >= 0 {
		s.testAIFlag = testAIFlag{on: true, level: level}
	}
	return s
}

func TestHandshakeTestAIP2P(t *testing.T) {
	savedWarning := sys.sessionWarning
	defer func() { sys.sessionWarning = savedWarning }()

	// Both flags: both games agree, version 2 on the wire.
	host, guest := testAISystem(8), testAISystem(0)
	herr, gerr, ht, gt := syncPairTestAI(t, host, guest, false, nil)
	if herr != nil || gerr != nil {
		t.Fatalf("sync: host %v, guest %v", herr, gerr)
	}
	want := NetplayTestAIAgreement{Host: 8, Guest: 0, Source: "p2p"}
	for name, s := range map[string]*System{"host": host, "guest": guest} {
		if a := s.netplayTestAI(); a == nil || *a != want {
			t.Errorf("%s: %+v", name, a)
		}
		if h := s.currentReplayHeader(); h == nil || h.TestAI == nil || *h.TestAI != want || h.FormatVersion != replayFormatTestAIVersion {
			t.Errorf("%s replay header: %+v", name, h)
		}
	}
	if p, _ := ht.firstFrame(t); p.SyncVersion != syncTestAIVersion || p.TestAI == nil || p.TestAI.Level != 8 {
		t.Errorf("host sent %+v", p)
	}
	// A person testing (level 0) runs no CPU: version 1, with the claim and
	// test_ai_known, which older games ignore.
	if p, _ := gt.firstFrame(t); p.SyncVersion != syncConfigVersion || p.TestAI == nil || p.TestAI.Level != 0 || !p.TestAIKnown {
		t.Errorf("guest sent %+v", p)
	}
	endSessions(t, host, guest)
	if host.netplayTestAI() != nil {
		t.Errorf("the agreement outlived the session")
	}

	// One flag (either side): both games stop, and the guest replied first
	// (the host is not left waiting).
	for _, flags := range [][2]int{{8, -1}, {-1, 8}} {
		host, guest := testAISystem(flags[0]), testAISystem(flags[1])
		herr, gerr, _, gt := syncPairTestAI(t, host, guest, false, nil)
		if !errors.Is(herr, errTestAIBothFlags) || !errors.Is(gerr, errTestAIBothFlags) {
			t.Errorf("flags %v: host %v, guest %v", flags, herr, gerr)
		}
		if p, _ := gt.firstFrame(t); p.SyncVersion == 0 {
			t.Errorf("flags %v: the guest did not reply", flags)
		}
		if host.netplayOverride.Active || guest.netplayOverride.Active {
			t.Errorf("flags %v: a session started", flags)
		}
	}

	// No flags: version 1 on the wire, byte for byte the same field set as
	// before (no test_ai), and no agreement.
	host, guest = testAISystem(-1), testAISystem(-1)
	herr, gerr, ht, gt = syncPairTestAI(t, host, guest, false, nil)
	if herr != nil || gerr != nil {
		t.Fatalf("no flags: host %v, guest %v", herr, gerr)
	}
	for name, tap := range map[string]*tapConn{"host": ht, "guest": gt} {
		p, raw := tap.firstFrame(t)
		if p.SyncVersion != syncConfigVersion {
			t.Errorf("%s sent version %d", name, p.SyncVersion)
		}
		if _, ok := raw["test_ai"]; ok {
			t.Errorf("%s sent test_ai without the flag", name)
		}
	}
	if host.netplayTestAI() != nil || guest.netplayTestAI() != nil {
		t.Errorf("an agreement without flags")
	}
	if h := host.currentReplayHeader(); h.FormatVersion != replayFormatVersion || h.TestAI != nil {
		t.Errorf("replay header without test AI: %+v", h)
	}
	endSessions(t, host, guest)
}

func TestHandshakeTestAIOnline(t *testing.T) {
	savedWarning := sys.sessionWarning
	defer func() { sys.sessionWarning = savedWarning }()

	// The server allowed both: the claims match its values.
	host, guest := testAISystem(8), testAISystem(4)
	herr, gerr, _, _ := syncPairTestAI(t, host, guest, true, &[2]int{8, 4})
	if herr != nil || gerr != nil {
		t.Fatalf("match: host %v, guest %v", herr, gerr)
	}
	if a := guest.netplayTestAI(); a == nil || *a != (NetplayTestAIAgreement{8, 4, "server"}) {
		t.Errorf("agreement %+v", a)
	}
	endSessions(t, host, guest)

	// A normal player paired with a tester (a lobby): the normal game knows
	// from the server's values and sends version 2 without a claim.
	host, guest = testAISystem(8), testAISystem(-1)
	herr, gerr, _, gt := syncPairTestAI(t, host, guest, true, &[2]int{8, -1})
	if herr != nil || gerr != nil {
		t.Fatalf("tester vs player: host %v, guest %v", herr, gerr)
	}
	if p, raw := gt.firstFrame(t); p.SyncVersion != syncTestAIVersion || raw["test_ai"] != nil {
		t.Errorf("the normal game sent %+v", p)
	}
	if a := guest.netplayTestAI(); a == nil || *a != (NetplayTestAIAgreement{8, -1, "server"}) {
		t.Errorf("agreement %+v", a)
	}
	endSessions(t, host, guest)

	// A claim the server did not write: both stop.
	host, guest = testAISystem(8), testAISystem(4)
	herr, gerr, _, _ = syncPairTestAI(t, host, guest, true, &[2]int{8, -1})
	if !errors.Is(herr, errTestAIServer) || !errors.Is(gerr, errTestAIServer) {
		t.Errorf("mismatch: host %v, guest %v", herr, gerr)
	}

	// A ranked session: refused (the server never makes one; backstop).
	host, guest = testAISystem(8), testAISystem(8)
	for _, s := range []*System{host, guest} {
		s.rankedSet.Begin([2]string{"a", "b"}, RankedSetRules{BestOf: 3})
	}
	herr, gerr, _, _ = syncPairTestAI(t, host, guest, true, &[2]int{8, 8})
	if !errors.Is(herr, errTestAIRanked) || !errors.Is(gerr, errTestAIRanked) {
		t.Errorf("ranked: host %v, guest %v", herr, gerr)
	}
}

// oldGamePayload is what a game of version 1 sends (and what a new game
// without the flag sends in a session without testers).
func oldGamePayload(t *testing.T, s *System) SyncHandshake {
	t.Helper()
	strict, err := collectSyncSettings(&s.cfg, syncStrict)
	if err != nil {
		t.Fatal(err)
	}
	host, err := collectSyncSettings(&s.cfg, syncHost)
	if err != nil {
		t.Fatal(err)
	}
	return SyncHandshake{SyncVersion: 1, Strict: strict, Host: host, RollbackPort: s.cfg.Netplay.Rollback.Port,
		ContentFingerprint: s.currentContentFingerprint()}
}

func TestHandshakeTestAIOldPeer(t *testing.T) {
	savedWarning := sys.sessionWarning
	defer func() { sys.sessionWarning = savedWarning }()

	// A new host with the flag, an old guest (written by hand). The old
	// guest refuses version 2 as its code does ("Sync config version
	// mismatch") after replying; the new host refuses the old reply.
	host := testAISystem(8)
	old := testAISystem(-1)
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	oldErr := make(chan error, 1)
	go func() {
		peer := &NetConnection{conn: b}
		var got SyncHandshake
		if err := peer.readJSON(&got); err != nil {
			oldErr <- err
			return
		}
		if err := peer.writeJSON(oldGamePayload(t, old)); err != nil {
			oldErr <- err
			return
		}
		if got.SyncVersion != 1 { // the old game's check
			oldErr <- Error("Sync config version mismatch")
			return
		}
		oldErr <- nil
	}()
	_, herr := host.synchronizeNetplayConfig(&NetConnection{conn: a, host: true, online: true, serverTestAI: &[2]int{8, -1}})
	if !errors.Is(herr, errTestAIOldPeer) {
		t.Errorf("new host: %v", herr)
	}
	if err := <-oldErr; err == nil || err.Error() != "Sync config version mismatch" {
		t.Errorf("old guest: %v", err)
	}
	if host.netplayOverride.Active {
		t.Errorf("a session started with an old guest")
	}

	// An old host (written by hand) and a new guest with the flag: the guest
	// replies (version 2), then stops.
	guest := testAISystem(8)
	a2, b2 := net.Pipe()
	defer a2.Close()
	defer b2.Close()
	reply := make(chan SyncHandshake, 1)
	go func() {
		peer := &NetConnection{conn: a2}
		if err := peer.writeJSON(oldGamePayload(t, old)); err != nil {
			close(reply)
			return
		}
		var got SyncHandshake
		if err := peer.readJSON(&got); err != nil {
			close(reply)
			return
		}
		reply <- got
	}()
	_, gerr := guest.synchronizeNetplayConfig(&NetConnection{conn: b2, online: true, serverTestAI: &[2]int{-1, 8}})
	if !errors.Is(gerr, errTestAIOldPeer) {
		t.Errorf("new guest: %v", gerr)
	}
	if got, ok := <-reply; !ok || got.SyncVersion != syncTestAIVersion || got.TestAI == nil || got.TestAI.Level != 8 {
		t.Errorf("the guest's reply: %+v %v", got, ok)
	}
	// Over Host Game / Join Game the same old host fails the flagged guest
	// with the older-version message (a new game without the flag says
	// test_ai_known: the both-flags message, TestHandshakeTestAIP2P).
	a3, b3 := net.Pipe()
	defer a3.Close()
	defer b3.Close()
	go func() {
		peer := &NetConnection{conn: a3}
		_ = peer.writeJSON(oldGamePayload(t, old))
		var got SyncHandshake
		_ = peer.readJSON(&got)
	}()
	if _, err := testAISystem(8).synchronizeNetplayConfig(&NetConnection{conn: b3}); !errors.Is(err, errTestAIOldPeer) {
		t.Errorf("p2p old host: %v", err)
	}
	// So does a person testing (level 0) over Host Game / Join Game.
	a4, b4 := net.Pipe()
	defer a4.Close()
	defer b4.Close()
	go func() {
		peer := &NetConnection{conn: a4}
		_ = peer.writeJSON(oldGamePayload(t, old))
		var got SyncHandshake
		_ = peer.readJSON(&got)
	}()
	if _, err := testAISystem(0).synchronizeNetplayConfig(&NetConnection{conn: b4}); !errors.Is(err, errTestAIOldPeer) {
		t.Errorf("p2p old host, level 0: %v", err)
	}
}

// Online, a person testing (level 0) and an older game play: no CPU runs,
// the tester's game sends version 1 (which the older game takes), and the
// session's replay file stays format 2.
func TestHandshakeTestAILevelZeroOldPeer(t *testing.T) {
	savedWarning := sys.sessionWarning
	defer func() { sys.sessionWarning = savedWarning }()
	host := testAISystem(0)
	old := testAISystem(-1)
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	oldErr := make(chan error, 1)
	go func() {
		peer := &NetConnection{conn: b}
		var got SyncHandshake
		if err := peer.readJSON(&got); err != nil {
			oldErr <- err
			return
		}
		if got.SyncVersion != 1 { // the old game's check
			oldErr <- Error("Sync config version mismatch")
			return
		}
		reply := oldGamePayload(t, old)
		reply.Strict = withSyncValue(reply.Strict, "Netplay.RollbackNetcode", "1") // online
		oldErr <- peer.writeJSON(reply)
	}()
	_, herr := host.synchronizeNetplayConfig(&NetConnection{conn: a, host: true, online: true, serverTestAI: &[2]int{0, -1}})
	if herr != nil {
		t.Fatalf("tester host: %v", herr)
	}
	if err := <-oldErr; err != nil {
		t.Fatalf("old guest: %v", err)
	}
	if a := host.netplayTestAI(); a == nil || *a != (NetplayTestAIAgreement{0, -1, "server"}) {
		t.Errorf("agreement %+v", a)
	}
	if h := host.currentReplayHeader(); h == nil || h.FormatVersion != replayFormatVersion || h.TestAI != nil {
		t.Errorf("replay header: %+v", h)
	}
	endSessions(t, host)
}

// A version 2 handshake with an invalid level is refused; other versions
// keep the old message. Version 1 may claim level 0 only.
func TestPeerTestAIClaim(t *testing.T) {
	if c, knows, err := peerTestAIClaim(SyncHandshake{SyncVersion: 1}); c != nil || knows || err != nil {
		t.Errorf("v1: %v %v %v", c, knows, err)
	}
	if c, knows, err := peerTestAIClaim(SyncHandshake{SyncVersion: 1, TestAIKnown: true}); c != nil || !knows || err != nil {
		t.Errorf("v1 known: %v %v %v", c, knows, err)
	}
	if c, knows, err := peerTestAIClaim(SyncHandshake{SyncVersion: 1, TestAIKnown: true, TestAI: testAIClaimOf(0)}); c == nil || c.Level != 0 || !knows || err != nil {
		t.Errorf("v1 level 0: %v %v %v", c, knows, err)
	}
	for _, lv := range []int{1, 8, -1} {
		if _, _, err := peerTestAIClaim(SyncHandshake{SyncVersion: 1, TestAIKnown: true, TestAI: testAIClaimOf(lv)}); !errors.Is(err, errTestAIBadClaim) {
			t.Errorf("v1 level %d: %v", lv, err)
		}
	}
	if c, knows, err := peerTestAIClaim(SyncHandshake{SyncVersion: 2}); c != nil || !knows || err != nil {
		t.Errorf("v2 without a claim: %v %v %v", c, knows, err)
	}
	if c, _, err := peerTestAIClaim(SyncHandshake{SyncVersion: 2, TestAI: testAIClaimOf(5)}); c == nil || c.Level != 5 || err != nil {
		t.Errorf("v2 level 5: %v %v", c, err)
	}
	for _, lv := range []int{-1, 9, 100} {
		if _, _, err := peerTestAIClaim(SyncHandshake{SyncVersion: 2, TestAI: testAIClaimOf(lv)}); !errors.Is(err, errTestAIBadClaim) {
			t.Errorf("v2 level %d: %v", lv, err)
		}
	}
	if _, _, err := peerTestAIClaim(SyncHandshake{SyncVersion: 3}); err == nil || err.Error() != "Sync config version mismatch" {
		t.Errorf("v3: %v", err)
	}
}

func TestTestAIPlayers(t *testing.T) {
	n := MaxPlayerNo
	identity := func() []int {
		r := make([]int, n)
		for i := range r {
			r[i] = i
		}
		return r
	}
	none := make([]bool, n)
	human := make([]float32, n)

	// Single: P1 host, P2 guest.
	got := testAIPlayers([2]int{8, 0}, [2]int{0, 1}, human, identity(), none)
	if got[0] != 8 || got[1] != 0 {
		t.Errorf("single host AI: %v", got)
	}
	got = testAIPlayers([2]int{-1, 4}, [2]int{0, 1}, human, identity(), none)
	if got[0] != 0 || got[1] != 4 {
		t.Errorf("single guest AI: %v", got)
	}

	// Simul/Tag: P3 reads side 1's slot (start.lua remaps P3/5/7 to P1's
	// controls), P4 side 2's; P5 is a CPU partner the scripts set.
	remap := identity()
	remap[2], remap[3], remap[4], remap[5] = 0, 1, 0, 1
	levels := make([]float32, n)
	levels[4] = 3 // a CPU partner keeps its own level
	got = testAIPlayers([2]int{8, 0}, [2]int{0, 1}, levels, remap, none)
	if got[0] != 8 || got[2] != 8 || got[4] != 0 || got[1] != 0 || got[3] != 0 {
		t.Errorf("simul: %v", got)
	}
	// Attached characters are never players.
	remapAttached := identity()
	remapAttached[MaxSimul*2] = 0
	if got := testAIPlayers([2]int{8, 8}, [2]int{0, 1}, human, remapAttached, none); got[MaxSimul*2] != 0 {
		t.Errorf("attached: %v", got)
	}

	// Co-op: both humans on side 1 (P1 the host, P3 the guest).
	coop := identity()
	coop[2] = 1
	coop[1] = 5 // side 2 is a CPU team reading no machine's slot
	coopLevels := make([]float32, n)
	coopLevels[1] = 8
	got = testAIPlayers([2]int{-1, 6}, [2]int{0, 1}, coopLevels, coop, none)
	if got[0] != 0 || got[2] != 6 || got[1] != 0 {
		t.Errorf("co-op: %v", got)
	}

	// Delay netplay slots on the guest: {remIn, locIn}.
	got = testAIPlayers([2]int{8, -1}, [2]int{1, 0}, human, identity(), none)
	if got[1] != 8 || got[0] != 0 {
		t.Errorf("swapped slots: %v", got)
	}

	// Idempotent: a second apply (a reload) finds the level it set.
	applied := make([]bool, n)
	applied[0] = true
	levels2 := make([]float32, n)
	levels2[0] = 8
	got = testAIPlayers([2]int{8, -1}, [2]int{0, 1}, levels2, identity(), applied)
	if got[0] != 8 {
		t.Errorf("reload: %v", got)
	}
}

// testAIState saves the sys fields the apply/restore tests change.
func saveTestAIState(t *testing.T) {
	t.Helper()
	savedAI, savedApplied, savedRemap := sys.aiLevel, sys.testAIApplied, sys.inputRemap
	savedChars := sys.chars
	savedOverride, savedNC, savedRF, savedRB := sys.netplayOverride, sys.netConnection, sys.replayFile, sys.rollback.session
	savedFlag := sys.testAIFlag
	t.Cleanup(func() {
		sys.aiLevel, sys.testAIApplied, sys.inputRemap = savedAI, savedApplied, savedRemap
		sys.chars = savedChars
		sys.netplayOverride, sys.netConnection, sys.replayFile, sys.rollback.session = savedOverride, savedNC, savedRF, savedRB
		sys.testAIFlag = savedFlag
	})
	sys.aiLevel = [MaxPlayerNo]float32{}
	sys.testAIApplied = [MaxPlayerNo]bool{}
	for i := range sys.inputRemap {
		sys.inputRemap[i] = i
	}
	sys.chars = [len(sys.chars)][]*Char{}
	sys.netplayOverride = SessionConfigOverride{}
	sys.netConnection, sys.replayFile, sys.rollback.session = nil, nil, nil
}

func TestApplyRestoreTestAI(t *testing.T) {
	saveTestAIState(t)
	p1 := &Char{playerNo: 0, controller: 0}
	p1helper := &Char{playerNo: 0, controller: 0, helperIndex: 1}
	p2 := &Char{playerNo: 1, controller: 1}
	sys.chars[0] = []*Char{p1, p1helper}
	sys.chars[1] = []*Char{p2}

	// Delay netplay, this game is the guest: its slot is locIn.
	sys.netConnection = &NetConnection{host: false, locIn: 1, remIn: 0}
	sys.netplayOverride = SessionConfigOverride{Active: true, Source: "netplay",
		TestAI: &NetplayTestAIAgreement{Host: -1, Guest: 8, Source: "p2p"}}
	sys.applyTestAI()
	if sys.aiLevel[1] != 8 || !sys.testAIApplied[1] || p2.controller != ^1 {
		t.Fatalf("guest's player: level %v applied %v controller %d", sys.aiLevel[1], sys.testAIApplied[1], p2.controller)
	}
	if sys.aiLevel[0] != 0 || sys.testAIApplied[0] || p1.controller != 0 {
		t.Fatalf("host's player changed")
	}
	if got := currentTestAIPlayers(); len(got) != MaxSimul*2 || got[1] != 8 || got[0] != 0 {
		t.Errorf("stream levels %v", got)
	}
	// The host's game drives the same player as CPU (rollback slots).
	sys.aiLevel, sys.testAIApplied = [MaxPlayerNo]float32{}, [MaxPlayerNo]bool{}
	p2.controller = 1
	sys.netConnection = &NetConnection{host: true, locIn: 0, remIn: 1}
	sys.rollback.session = &RollbackSession{}
	sys.applyTestAI()
	sys.applyTestAI() // a reload: idempotent
	if sys.aiLevel[1] != 8 || p2.controller != ^1 || sys.aiLevel[0] != 0 {
		t.Fatalf("host side: %v", sys.aiLevel[:2])
	}

	// The remap and IsHost treat the player test AI drives as human.
	nc := &NetConnection{}
	if h, g := nc.GetHostGuestRemap(); h != 0 || g != 1 {
		t.Errorf("remap %d %d", h, g)
	}
	sys.aiLevel[0] = 8
	sys.testAIApplied[0] = true
	if h, g := nc.GetHostGuestRemap(); h != 0 || g != 1 {
		t.Errorf("remap with both AI: %d %d", h, g)
	}
	if !p1.isHost() || p2.isHost() {
		t.Errorf("isHost: p1 %v p2 %v", p1.isHost(), p2.isHost())
	}

	// Restore: only the slots test AI set.
	sys.aiLevel[3] = 5 // a CPU partner of the scripts
	sys.restoreTestAI()
	if sys.aiLevel[0] != 0 || sys.aiLevel[1] != 0 || sys.aiLevel[3] != 5 {
		t.Errorf("restore: %v", sys.aiLevel[:4])
	}
	if p1.controller != 0 || p1helper.controller != 0 || p2.controller != 1 || sys.testAIApplied[0] || sys.testAIApplied[1] {
		t.Errorf("restore controllers %d %d %d", p1.controller, p1helper.controller, p2.controller)
	}
	if currentTestAIPlayers() != nil {
		t.Errorf("stream levels after restore")
	}

	// No agreement, or an offline sync test: nothing.
	sys.netplayOverride = SessionConfigOverride{}
	sys.applyTestAI()
	if sys.aiLevel[0] != 0 || sys.aiLevel[1] != 0 {
		t.Errorf("applied without an agreement")
	}
}

// A spectator (or a match replay) applies the stream's test_ai_players; a
// session replay file its agreement.
func TestSpectatorAppliesTestAIPlayers(t *testing.T) {
	saveTestAIState(t)
	buf := NewNakamaReplayBuffer()
	header := ReplayStreamHeader{Version: replayStreamVersion, Stream: "s", TestAIPlayers: []float32{0, 8, 0, 8}}
	data, err := json.Marshal(header)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"test_ai_players":[0,8,0,8]`) {
		t.Fatalf("header JSON %s", data)
	}
	var back ReplayStreamHeader
	if err := json.Unmarshal(data, &back); err != nil || len(back.TestAIPlayers) != 4 {
		t.Fatalf("round trip %v %v", back.TestAIPlayers, err)
	}
	if b, _ := json.Marshal(ReplayStreamHeader{}); strings.Contains(string(b), "test_ai") {
		t.Errorf("a header without test AI carries the field: %s", b)
	}
	buf.ApplyHeader(back)
	sys.replayFile = &ReplayFile{liveBuffer: buf}
	sys.chars[1] = []*Char{{playerNo: 1, controller: 1}}
	sys.applyTestAI()
	if sys.aiLevel[1] != 8 || sys.aiLevel[3] != 8 || sys.aiLevel[0] != 0 || sys.chars[1][0].controller != ^1 {
		t.Errorf("spectator: %v", sys.aiLevel[:4])
	}
	sys.restoreTestAI()
	// Bad values from a hostile header are ignored.
	if got := testAIStreamLevels([]float32{9, -1, 2.5, 3, 0, 0, 0, 0, 8, 8}); got[0] != 0 || got[1] != 0 || got[2] != 0 || got[3] != 3 || got[8] != 0 {
		t.Errorf("hostile levels %v", got)
	}

	// A session replay file: host slot 0.
	sys.replayFile = &ReplayFile{testAI: &NetplayTestAIAgreement{Host: 7, Guest: -1, Source: "server"}}
	sys.applyTestAI()
	if sys.aiLevel[0] != 7 || sys.aiLevel[1] != 0 {
		t.Errorf("session replay: %v", sys.aiLevel[:2])
	}
}

func TestReplayHeaderTestAIFormat(t *testing.T) {
	dir := t.TempDir()
	write := func(name string, h *ReplayHeader) string {
		path := filepath.Join(dir, name)
		f, err := os.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := writeReplayHeader(f, h); err != nil {
			t.Fatal(err)
		}
		f.Close()
		return path
	}
	read := func(path string) (*ReplayHeader, error) {
		f, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		return readReplayHeader(f)
	}
	agreement := &NetplayTestAIAgreement{Host: 8, Guest: 0, Source: "p2p"}
	h, err := read(write("v3", &ReplayHeader{SyncVersion: 1, TestAI: agreement}))
	if err != nil || h.FormatVersion != replayFormatTestAIVersion || h.TestAI == nil || *h.TestAI != *agreement {
		t.Fatalf("v3: %+v %v", h, err)
	}
	h, err = read(write("v2", &ReplayHeader{SyncVersion: 1}))
	if err != nil || h.FormatVersion != replayFormatVersion || h.TestAI != nil {
		t.Fatalf("v2: %+v %v", h, err)
	}
	// Format 3 without an agreement is refused.
	path := filepath.Join(dir, "bad")
	var b bytes.Buffer
	b.WriteString(replayMagic)
	body := []byte(`{"format_version":3,"sync_version":1}`)
	binary.Write(&b, binary.LittleEndian, replayFormatTestAIVersion)
	binary.Write(&b, binary.LittleEndian, uint32(len(body)))
	b.Write(body)
	if err := os.WriteFile(path, b.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := read(path); err == nil {
		t.Errorf("format 3 without test_ai was read")
	}
	// A format 2 file cannot carry an agreement.
	b.Reset()
	b.WriteString(replayMagic)
	body = []byte(`{"format_version":2,"sync_version":1,"test_ai":{"host":8,"guest":8,"source":"p2p"}}`)
	binary.Write(&b, binary.LittleEndian, replayFormatVersion)
	binary.Write(&b, binary.LittleEndian, uint32(len(body)))
	b.Write(body)
	if err := os.WriteFile(path, b.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	if h, err := read(path); err != nil || h.TestAI != nil {
		t.Errorf("format 2 with test_ai: %+v %v", h, err)
	}
	// The format version 4 is unknown.
	b.Reset()
	b.WriteString(replayMagic)
	binary.Write(&b, binary.LittleEndian, uint16(4))
	binary.Write(&b, binary.LittleEndian, uint32(len(body)))
	b.Write(body)
	os.WriteFile(path, b.Bytes(), 0o644)
	if _, err := read(path); err == nil || !strings.Contains(err.Error(), "unsupported replay format version") {
		t.Errorf("v4: %v", err)
	}
}

func testAIClient(t *testing.T) *NakamaClient {
	t.Helper()
	a, b := net.Pipe()
	t.Cleanup(func() { a.Close(); b.Close() })
	return &NakamaClient{conn: a, writeQueue: make(chan []byte, 1), closed: make(chan struct{})}
}

func TestMatchmakeTestAITicket(t *testing.T) {
	saved := sys.testAIFlag
	defer func() { sys.testAIFlag = saved }()

	decode := func(n *NakamaClient) (string, map[string]string) {
		var env struct {
			Add struct {
				Query            string            `json:"query"`
				StringProperties map[string]string `json:"string_properties"`
			} `json:"matchmaker_add"`
		}
		if err := json.Unmarshal(<-n.writeQueue, &env); err != nil {
			t.Fatal(err)
		}
		return env.Add.Query, env.Add.StringProperties
	}

	// Without the flag: no request.
	sys.testAIFlag = testAIFlag{}
	n := testAIClient(t)
	if err := n.Matchmake(NakamaMatchmakerRequest{Mode: "unranked", Game: "g", GameBuild: "b", Region: "r"}); err != nil {
		t.Fatal(err)
	}
	if q, p := decode(n); p["test_ai_req"] != "" || strings.Contains(q, "test_") {
		t.Errorf("without the flag: %q %v", q, p)
	}

	// With it: test_ai_req, not in the query.
	sys.testAIFlag = testAIFlag{on: true, level: 6}
	n = testAIClient(t)
	if err := n.Matchmake(NakamaMatchmakerRequest{Mode: "unranked", Game: "g", GameBuild: "b", Region: "r"}); err != nil {
		t.Fatal(err)
	}
	if q, p := decode(n); p["test_ai_req"] != "6" || strings.Contains(q, "test_") {
		t.Errorf("with the flag: %q %v", q, p)
	}

	// Ranked with the flag: refused, nothing sent.
	n = testAIClient(t)
	if err := n.Matchmake(NakamaMatchmakerRequest{Mode: "ranked", Game: "g"}); !errors.Is(err, errTestAIRanked) {
		t.Errorf("ranked: %v", err)
	}
	if len(n.writeQueue) != 0 {
		t.Errorf("a ranked ticket was sent")
	}

	// A lobby join carries test_ai; a script's own test_ai is not passed on.
	n = testAIClient(t)
	if err := n.JoinMatchWithMetadata("m", "", map[string]string{"code": "ABC"}); err != nil {
		t.Fatal(err)
	}
	var join struct {
		Join struct {
			Metadata map[string]string `json:"metadata"`
		} `json:"match_join"`
	}
	if err := json.Unmarshal(<-n.writeQueue, &join); err != nil {
		t.Fatal(err)
	}
	if join.Join.Metadata["test_ai"] != "6" || join.Join.Metadata["code"] != "ABC" {
		t.Errorf("join metadata %v", join.Join.Metadata)
	}
	sys.testAIFlag = testAIFlag{}
	n = testAIClient(t)
	if err := n.JoinMatchWithMetadata("m", "", map[string]string{"test_ai": "8"}); err != nil {
		t.Fatal(err)
	}
	// A fresh value: Unmarshal would merge into the earlier map.
	join.Join.Metadata = nil
	if err := json.Unmarshal(<-n.writeQueue, &join); err != nil {
		t.Fatal(err)
	}
	if _, ok := join.Join.Metadata["test_ai"]; ok {
		t.Errorf("a join without the flag carries test_ai: %v", join.Join.Metadata)
	}
}

func TestPairingTestAI(t *testing.T) {
	user := func(session, user string, props map[string]string) NakamaMatchUser {
		var u NakamaMatchUser
		u.Presence.SessionID, u.Presence.UserID = session, user
		u.StringProperties = props
		u.mergeProperties()
		return u
	}
	m := &NakamaMatchmakerMatched{MatchID: "m", Users: []NakamaMatchUser{
		user("s1", "u1", map[string]string{"test_ai": "8", "mode": "unranked"}),
		user("s2", "u2", map[string]string{"test_ai": "0", "mode": "unranked"}),
	}}
	m.Self = m.Users[1]
	p := matchmakerPairing(m)
	if p == nil || p.Host || p.TestAI == nil || *p.TestAI != [2]int{8, 0} || p.selfTestAI() != 0 || p.peerTestAI() != 8 {
		t.Fatalf("guest pairing: %+v", p)
	}
	m.Self = m.Users[0]
	if p := matchmakerPairing(m); !p.Host || p.selfTestAI() != 8 || p.peerTestAI() != 0 {
		t.Errorf("host pairing: %+v", p)
	}
	// Normal tickets (and bad values): no test AI.
	m.Users[0] = user("s1", "u1", map[string]string{"test_ai": "x"})
	m.Users[1] = user("s2", "u2", nil)
	m.Self = m.Users[1]
	if p := matchmakerPairing(m); p.TestAI != nil || p.selfTestAI() != -1 || p.peerTestAI() != -1 {
		t.Errorf("normal pairing: %+v", p.TestAI)
	}
	var nilPairing *NakamaPairing
	if nilPairing.testAILevels() != [2]int{-1, -1} {
		t.Errorf("nil pairing")
	}

	// A lobby pairing reads the lobby's current pairing (player 1 hosts).
	n := &NakamaClient{}
	n.lobbyState = map[string]any{"current": map[string]any{
		"player1": "u1", "player2": "u2", "player1_test_ai": float64(8),
	}}
	n.SetPairing("", "u2", true)
	if n.pairing.TestAI == nil || *n.pairing.TestAI != [2]int{8, -1} {
		t.Errorf("lobby host: %+v", n.pairing.TestAI)
	}
	n.SetPairing("", "u1", false)
	if n.pairing.TestAI == nil || *n.pairing.TestAI != [2]int{8, -1} || n.pairing.selfTestAI() != -1 || n.pairing.peerTestAI() != 8 {
		t.Errorf("lobby guest: %+v", n.pairing.TestAI)
	}
	// Another pairing than the lobby's current one, or no testers: none.
	n.SetPairing("", "u3", true)
	if n.pairing.TestAI != nil {
		t.Errorf("another pairing: %+v", n.pairing.TestAI)
	}
	n.lobbyState = map[string]any{"current": map[string]any{"player1": "u1", "player2": "u2", "player2_test_ai": float64(11)}}
	n.SetPairing("", "u2", true)
	if n.pairing.TestAI != nil {
		t.Errorf("bad level: %+v", n.pairing.TestAI)
	}
}

func TestFightScreenTestAILabel(t *testing.T) {
	saveTestAIState(t)
	savedNames := [2]string{sys.cgi[0].lifebarname, sys.cgi[1].lifebarname}
	defer func() {
		sys.cgi[0].lifebarname, sys.cgi[1].lifebarname = savedNames[0], savedNames[1]
		setOnlineMatchNames("", "", "", "")
	}()
	sys.cgi[0].lifebarname, sys.cgi[1].lifebarname = "Ryu", "Ken"
	sys.netConnection = &NetConnection{}
	setOnlineMatchNames("KAI", "", "", "")
	font := bitmapFont("ABCDEFGHIJKLMNOPQRSTUVWXYZKenRyu")
	if got := fightScreenNameFor(0, 0, 0, font, 0); got != "KAI" {
		t.Errorf("no test AI: %q", got)
	}
	sys.testAIApplied[0], sys.testAIApplied[1] = true, true
	sys.aiLevel[0], sys.aiLevel[1] = 8, 8
	if got := fightScreenNameFor(0, 0, 0, font, 0); got != "TEST AI KAI" {
		t.Errorf("online name: %q", got)
	}
	if got := fightScreenNameFor(1, 0, 1, font, 0); got != "TEST AI Ken" {
		t.Errorf("character name: %q", got)
	}
	if got := fightScreenNameFor(0, 1, 0, font, 0); got != "Ryu" {
		t.Errorf("another slot: %q", got)
	}
	// A font without the label's letters draws the short one, or the name
	// alone.
	if got := fightScreenNameFor(0, 0, 0, bitmapFont("KAICPU"), 0); got != "CPU KAI" {
		t.Errorf("font with the short label only: %q", got)
	}
	if got := fightScreenNameFor(0, 0, 0, bitmapFont("KAI"), 0); got != "KAI" {
		t.Errorf("font without the label: %q", got)
	}
	// The notice shows whatever the fonts draw.
	sys.chars[0] = []*Char{{playerNo: 0}}
	sys.chars[1] = []*Char{{playerNo: 1}}
	if got := sys.testAINotice(); got != "TEST AI: P1 level 8, P2 level 8" {
		t.Errorf("notice: %q", got)
	}
	// A level turned off since (ModifyPlayer ailevel = 0, a Replay++
	// takeover): no label, no notice for that player.
	sys.aiLevel[1] = 0
	if got := fightScreenNameFor(1, 0, 1, font, 0); got != "Ken" {
		t.Errorf("level turned off: %q", got)
	}
	if got := sys.testAINotice(); got != "TEST AI: P1 level 8" {
		t.Errorf("notice after the level was turned off: %q", got)
	}
	// Offline: never.
	sys.netConnection = nil
	if got := fightScreenNameFor(0, 0, 0, font, 0); got != "Ryu" {
		t.Errorf("offline: %q", got)
	}
	if got := sys.testAINotice(); got != "" {
		t.Errorf("offline notice: %q", got)
	}
}

// The learned CBR layer never drives in netplay, so test AI is the engine's
// and the character's own AI on both games.
func TestCBRStaysOffWithTestAI(t *testing.T) {
	saveTestAIState(t)
	sys.netConnection = &NetConnection{}
	if cbrLive() || cbrCanDrive() {
		t.Errorf("CBR live in netplay")
	}
	sys.netConnection = nil
	sys.replayFile = &ReplayFile{liveBuffer: NewNakamaReplayBuffer()}
	if cbrCanDrive() {
		t.Errorf("CBR drives in a live replay")
	}
}

// Ranked results are never claimed with test AI.
func TestTestAIInSession(t *testing.T) {
	saveTestAIState(t)
	sys.testAIFlag = testAIFlag{}
	if sys.testAIInSession() {
		t.Errorf("without the flag")
	}
	sys.testAIFlag = testAIFlag{on: true, level: 0}
	if !sys.testAIInSession() {
		t.Errorf("with the flag")
	}
	sys.testAIFlag = testAIFlag{}
	sys.netplayOverride = SessionConfigOverride{Active: true, TestAI: &NetplayTestAIAgreement{Host: 8, Guest: -1}}
	if !sys.testAIInSession() {
		t.Errorf("a session with test AI")
	}
	if a := (&NetplayTestAIAgreement{Host: 8, Guest: -1, Source: "server"}).String(); !strings.Contains(a, "CPU level 8") || !strings.Contains(a, "allowed by the server") {
		t.Errorf("log line %q", a)
	}
}

// Who is an older game: one that sends version 1 without test_ai_known.
// Host Game / Join Game test AI needs a game that knows it on both sides;
// online, a person testing (level 0) with an older game runs no CPU.
func TestSessionTestAIPeerKnows(t *testing.T) {
	s := &System{}
	p2p := &NetConnection{}
	if _, err := s.sessionTestAI(p2p, testAIClaimOf(8), nil, false); !errors.Is(err, errTestAIOldPeer) {
		t.Errorf("p2p CPU, old peer: %v", err)
	}
	if _, err := s.sessionTestAI(p2p, nil, testAIClaimOf(0), false); !errors.Is(err, errTestAIOldPeer) {
		t.Errorf("p2p level 0, old peer: %v", err)
	}
	if _, err := s.sessionTestAI(p2p, testAIClaimOf(8), nil, true); !errors.Is(err, errTestAIBothFlags) {
		t.Errorf("p2p CPU, new peer without the flag: %v", err)
	}
	online := &NetConnection{online: true, serverTestAI: &[2]int{0, -1}}
	if a, err := s.sessionTestAI(online, testAIClaimOf(0), nil, false); err != nil || a == nil || a.any() {
		t.Errorf("online level 0, old peer: %+v %v", a, err)
	}
	online.serverTestAI = &[2]int{-1, 5}
	if _, err := s.sessionTestAI(online, nil, testAIClaimOf(5), false); !errors.Is(err, errTestAIOldPeer) {
		t.Errorf("online CPU, old peer: %v", err)
	}
	if v := handshakeVersion(testAIClaimOf(0), &[2]int{0, -1}); v != syncConfigVersion {
		t.Errorf("level 0 version %d", v)
	}
	if v := handshakeVersion(nil, &[2]int{0, 3}); v != syncTestAIVersion {
		t.Errorf("paired with a CPU: version %d", v)
	}
}

// A stream with test_ai_players is version 2, and so is a match replay
// file's version 3; newer spectators refuse a version above the ones they
// know.
func TestTestAIStreamVersions(t *testing.T) {
	if v := testAIStreamVersion(nil); v != replayStreamVersion {
		t.Errorf("no levels: %d", v)
	}
	if v := testAIStreamVersion([]float32{0, 0}); v != replayStreamVersion {
		t.Errorf("zero levels: %d", v)
	}
	if v := testAIStreamVersion([]float32{0, 8}); v != replayStreamTestAIVersion {
		t.Errorf("a level: %d", v)
	}
	stream := &RollbackReplayStream{}
	stream.Begin(ReplayStreamStart{TestAIPlayers: []float32{8, 0}})
	if stream.header.Version != replayStreamTestAIVersion {
		t.Errorf("published version %d", stream.header.Version)
	}
	stream.Begin(ReplayStreamStart{})
	if stream.header.Version != replayStreamVersion {
		t.Errorf("published version without test AI %d", stream.header.Version)
	}
	for v, ok := range map[uint16]bool{replayStreamVersion: true, replayStreamTestAIVersion: true, replayStreamTestAIVersion + 1: false} {
		buf := NewNakamaReplayBuffer()
		buf.ApplyHeader(ReplayStreamHeader{Version: v, InputCount: REPLAY_NUM_INPUTS, InputBytes: REPLAY_INPUT_BYTES, Stream: "s"})
		if _, err := NewLiveReplayFile(buf); (err == nil) != ok {
			t.Errorf("stream version %d: %v", v, err)
		}
	}

	// Match replay files: version 3 is read, 4 is not.
	dir := t.TempDir()
	write := func(version int) string {
		header, _ := json.Marshal(ReplayStreamHeader{Version: replayStreamTestAIVersion, InputCount: REPLAY_NUM_INPUTS,
			InputBytes: REPLAY_INPUT_BYTES, Stream: "s", TestAIPlayers: []float32{8}})
		payload := make([]byte, REPLAY_NUM_INPUTS*REPLAY_INPUT_BYTES)
		frames, _ := json.Marshal(matchReplayFrames{Type: "frames", ReplayStreamChunk: ReplayStreamChunk{FrameCount: 1, Payload: payload, Stream: "s"}})
		lines := []string{
			`{"type":"match","format":"` + matchReplayFormat + `","version":` + strconv.Itoa(version) + `}`,
			`{"type":"session","header":` + string(header) + `}`,
			string(frames),
			`{"type":"end","final_frame":1}`,
		}
		path := filepath.Join(dir, strconv.Itoa(version)+".replay")
		if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		return path
	}
	if _, err := readMatchReplayFile(write(matchReplayTestAIVersion)); err != nil {
		t.Errorf("version 3: %v", err)
	}
	if _, err := readMatchReplayFile(write(matchReplayTestAIVersion + 1)); err == nil || !strings.Contains(err.Error(), "newer version") {
		t.Errorf("version 4: %v", err)
	}
}

// A token-only matchmaker match (the server's matched hook did not make the
// session) carries no test AI; a lobby pairing reads the lobby state of its
// own match, or the levels the scripts give.
func TestPairingTestAISources(t *testing.T) {
	user := func(session, user string, props map[string]string) NakamaMatchUser {
		var u NakamaMatchUser
		u.Presence.SessionID, u.Presence.UserID = session, user
		u.StringProperties = props
		u.mergeProperties()
		return u
	}
	m := &NakamaMatchmakerMatched{Token: "t", Users: []NakamaMatchUser{
		user("s1", "u1", map[string]string{"test_ai": "8"}),
		user("s2", "u2", nil),
	}}
	m.Self = m.Users[1]
	if p := matchmakerPairing(m); p == nil || p.TestAI != nil {
		t.Errorf("token-only match: %+v", p)
	}

	n := &NakamaClient{}
	n.lobbyState = map[string]any{"current": map[string]any{"player1": "u1", "player2": "u2", "player1_test_ai": float64(8)}}
	n.lobbyStateMatch = "lobby-a"
	n.SetPairing("lobby-b", "u2", true)
	if n.pairing.TestAI != nil {
		t.Errorf("another match's lobby state: %+v", n.pairing.TestAI)
	}
	n.SetPairing("lobby-a", "u2", true)
	if n.pairing.TestAI == nil || *n.pairing.TestAI != [2]int{8, -1} {
		t.Errorf("the match's lobby state: %+v", n.pairing.TestAI)
	}
	// The scripts' levels win over the newest state.
	n.SetPairingTestAI([2]int{3, 0})
	if n.pairing.TestAI == nil || *n.pairing.TestAI != [2]int{3, 0} {
		t.Errorf("the scripts' levels: %+v", n.pairing.TestAI)
	}
	n.SetPairingTestAI([2]int{-1, -1})
	if n.pairing.TestAI != nil {
		t.Errorf("no testers: %+v", n.pairing.TestAI)
	}

	l := lua.NewState()
	defer l.Close()
	tbl := l.NewTable()
	tbl.RawSetString("player1", lua.LNumber(8))
	tbl.RawSetString("player2", lua.LNumber(9))
	if got := scriptPairTestAI(tbl); got != [2]int{8, -1} {
		t.Errorf("script levels %v", got)
	}
	tbl = l.NewTable()
	tbl.RawSetString("player2", lua.LNumber(0))
	tbl.RawSetString("player1", lua.LString("8"))
	if got := scriptPairTestAI(tbl); got != [2]int{-1, 0} {
		t.Errorf("script levels %v", got)
	}
}

// The offline rollback sync test runs the flag's CPU level on both input
// slots (so GGPO's checksums check the CPU path); a person's level, or no
// sync test, gives none.
func TestTestAIDesyncTest(t *testing.T) {
	saveTestAIState(t)
	savedFrames, savedLogged := sys.cfg.Netplay.Rollback.DesyncTestFrames, sys.testAIDesyncLogged
	defer func() { sys.cfg.Netplay.Rollback.DesyncTestFrames, sys.testAIDesyncLogged = savedFrames, savedLogged }()
	sys.chars[0] = []*Char{{playerNo: 0}}
	sys.chars[1] = []*Char{{playerNo: 1}}

	sys.cfg.Netplay.Rollback.DesyncTestFrames = 0
	sys.testAIFlag = testAIFlag{on: true, level: 6}
	if got := sys.testAILevelsNow(); got != nil {
		t.Errorf("without the sync test: %v", got)
	}
	sys.cfg.Netplay.Rollback.DesyncTestFrames = 4
	sys.applyTestAI()
	if sys.aiLevel[0] != 6 || sys.aiLevel[1] != 6 || sys.chars[1][0].controller != ^1 {
		t.Errorf("sync test: %v", sys.aiLevel[:2])
	}
	sys.restoreTestAI()
	sys.testAIFlag = testAIFlag{on: true, level: 0}
	if got := sys.testAILevelsNow(); got != nil {
		t.Errorf("level 0: %v", got)
	}
	sys.testAIFlag = testAIFlag{}
	if got := sys.testAILevelsNow(); got != nil {
		t.Errorf("no flag: %v", got)
	}
}
