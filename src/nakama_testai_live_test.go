package main

// Live test of test AI permission (netplay_testai.go,
// nakama/modules/ikemen_test_ai.lua) against a scratch Nakama (see
// nakama_live_test.go; NAKAMA_LIVE=1 and NAKAMA_PORT). The server must allow
// the accounts of two fixed device IDs and not a third:
//
//	NAKAMA_TEST_AI_DEVICES=<devA>,<devB>    allowed (IKEMEN_TEST_AI_USERS)
//	NAKAMA_TEST_AI_DENIED_DEVICE=<devC>     not allowed
//
// It skips without them.

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
)

func testAILiveDevices(t *testing.T) (a, b, c string) {
	t.Helper()
	fixedEnabled(t)
	devs := strings.Split(os.Getenv("NAKAMA_TEST_AI_DEVICES"), ",")
	denied := strings.TrimSpace(os.Getenv("NAKAMA_TEST_AI_DENIED_DEVICE"))
	if len(devs) != 2 || strings.TrimSpace(devs[0]) == "" || strings.TrimSpace(devs[1]) == "" || denied == "" {
		t.Skip("set NAKAMA_TEST_AI_DEVICES=<devA>,<devB> (allowed) and NAKAMA_TEST_AI_DENIED_DEVICE=<devC>")
	}
	return strings.TrimSpace(devs[0]), strings.TrimSpace(devs[1]), denied
}

func liveDeviceClient(t *testing.T, device string) (*NakamaClient, *evRecorder) {
	t.Helper()
	c := NewNakamaClient(NakamaConfig{Host: "127.0.0.1", Port: livePort(), ServerKey: liveServerKey(), DeviceID: device, Game: "g", GameBuild: "1.0.0", Region: "r", RequestTTL: 5 * time.Second})
	rec := newRecorder()
	c.SetEventHandler(rec.fn)
	if err := c.Connect(context.Background()); err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(c.Disconnect)
	return c, rec
}

// withTestAIFlag runs fn as a game launched with -netplay-ai level (level
// < 0: without the flag).
func withTestAIFlag(level int, fn func()) {
	saved := sys.testAIFlag
	defer func() { sys.testAIFlag = saved }()
	if level < 0 {
		sys.testAIFlag = testAIFlag{}
	} else {
		sys.testAIFlag = testAIFlag{on: true, level: level}
	}
	fn()
}

type testAIAnswer struct {
	Enabled  bool   `json:"enabled"`
	Allowed  bool   `json:"allowed"`
	UserID   string `json:"user_id"`
	MaxLevel int    `json:"max_level"`
}

func checkTestAILive(t *testing.T, c *NakamaClient) testAIAnswer {
	t.Helper()
	body, err := c.CheckTestAI(context.Background())
	if err != nil {
		t.Fatalf("ikemen_test_ai: %v", err)
	}
	var a testAIAnswer
	if err := json.Unmarshal(body, &a); err != nil {
		t.Fatalf("ikemen_test_ai answer %s: %v", body, err)
	}
	return a
}

func TestNakamaLive_TestAIPermission(t *testing.T) {
	devA, _, devC := testAILiveDevices(t)
	a, _ := liveDeviceClient(t, devA)
	c, _ := liveDeviceClient(t, devC)
	n, _ := liveClient(t)
	if got := checkTestAILive(t, a); !got.Enabled || !got.Allowed || got.UserID != a.Session().UserID || got.MaxLevel != 8 {
		t.Fatalf("A: %+v", got)
	}
	if got := checkTestAILive(t, c); !got.Enabled || got.Allowed || got.UserID != c.Session().UserID {
		t.Fatalf("C: %+v", got)
	}
	if got := checkTestAILive(t, n); got.Allowed {
		t.Fatalf("a new account: %+v", got)
	}
}

func matchedOrError(ev NakamaEvent) bool {
	return ev.Type == "matchmaker_matched" || ev.Type == "error"
}

// Two allowed testers meet, and each game's pairing has both levels as the
// server wrote them (the host first).
func TestNakamaLive_TestAITestersMeet(t *testing.T) {
	devA, devB, _ := testAILiveDevices(t)
	a, recA := liveDeviceClient(t, devA)
	b, recB := liveDeviceClient(t, devB)
	game := "tai-" + randID()
	withTestAIFlag(8, func() {
		if err := a.Matchmake(NakamaMatchmakerRequest{Mode: "unranked", Game: game, GameBuild: "1.0.0", Region: "r"}); err != nil {
			t.Fatal(err)
		}
	})
	withTestAIFlag(0, func() {
		if err := b.Matchmake(NakamaMatchmakerRequest{Mode: "unranked", Game: game, GameBuild: "1.0.0", Region: "r"}); err != nil {
			t.Fatal(err)
		}
	})
	evA, okA := recA.waitFor(t, 10*time.Second, matchedOrError)
	evB, okB := recB.waitFor(t, 10*time.Second, matchedOrError)
	if !okA || !okB || evA.Type != "matchmaker_matched" || evB.Type != "matchmaker_matched" {
		t.Fatalf("not matched: A %+v, B %+v", evA, evB)
	}
	pa, pb := matchmakerPairing(evA.Matchmaker), matchmakerPairing(evB.Matchmaker)
	if pa == nil || pb == nil || pa.TestAI == nil || pb.TestAI == nil || *pa.TestAI != *pb.TestAI {
		t.Fatalf("pairings: A %+v, B %+v", pa, pb)
	}
	if pa.selfTestAI() != 8 || pa.peerTestAI() != 0 || pb.selfTestAI() != 0 || pb.peerTestAI() != 8 {
		t.Fatalf("levels: A self %d peer %d, B self %d peer %d", pa.selfTestAI(), pa.peerTestAI(), pb.selfTestAI(), pb.peerTestAI())
	}
	// Both games would agree in the handshake.
	host, guest := testAIClaimFor(pa, 8, 0)
	agreement, err := agreeTestAI(pa.TestAI, host, guest)
	if err != nil || agreement == nil || agreement.Source != "server" {
		t.Fatalf("agreement: %+v %v", agreement, err)
	}
	t.Logf("matched; levels host/guest %v; %s", *pa.TestAI, agreement)
}

// testAIClaimFor returns the host's and the guest's claims for a pairing
// seen by A (A's level levelA, B's levelB).
func testAIClaimFor(pa *NakamaPairing, levelA, levelB int) (host, guest *NetplayTestAI) {
	if pa.Host {
		return &NetplayTestAI{Level: levelA}, &NetplayTestAI{Level: levelB}
	}
	return &NetplayTestAI{Level: levelB}, &NetplayTestAI{Level: levelA}
}

// A tester never meets a player, whichever queues first.
func TestNakamaLive_TestAIPoolSeparation(t *testing.T) {
	devA, _, _ := testAILiveDevices(t)
	for _, testerFirst := range []bool{true, false} {
		a, recA := liveDeviceClient(t, devA)
		p, recP := liveClient(t)
		game := "tai-" + randID()
		queue := func(c *NakamaClient, level int) {
			withTestAIFlag(level, func() {
				if err := c.Matchmake(NakamaMatchmakerRequest{Mode: "unranked", Game: game, GameBuild: "1.0.0", Region: "r"}); err != nil {
					t.Fatal(err)
				}
			})
		}
		if testerFirst {
			queue(a, 8)
			time.Sleep(300 * time.Millisecond)
			queue(p, -1)
		} else {
			queue(p, -1)
			time.Sleep(300 * time.Millisecond)
			queue(a, 8)
		}
		if ev, ok := recA.waitFor(t, 8*time.Second, matchedOrError); ok {
			t.Fatalf("tester first %v: A got %+v", testerFirst, ev)
		}
		if ev, ok := recP.waitFor(t, time.Second, matchedOrError); ok {
			t.Fatalf("tester first %v: the player got %+v", testerFirst, ev)
		}
		_ = a.CancelMatchmaking()
		_ = p.CancelMatchmaking()
		a.Disconnect()
		p.Disconnect()
	}
}

// A denied account's ticket and a ranked ticket that asks for test AI are
// refused; ranked players still pair ranked.
func TestNakamaLive_TestAIRefusals(t *testing.T) {
	devA, devB, devC := testAILiveDevices(t)
	c, recC := liveDeviceClient(t, devC)
	withTestAIFlag(8, func() {
		if err := c.Matchmake(NakamaMatchmakerRequest{Mode: "unranked", Game: "tai-" + randID(), GameBuild: "1.0.0", Region: "r"}); err != nil {
			t.Fatal(err)
		}
	})
	ev, ok := recC.waitFor(t, 5*time.Second, matchedOrError)
	if !ok || ev.Type != "error" || !strings.Contains(ev.Error.Error(), "not allowed") {
		t.Fatalf("denied ticket: %+v", ev)
	}

	a, recA := liveDeviceClient(t, devA)
	// The game refuses by itself.
	withTestAIFlag(8, func() {
		if err := a.Matchmake(NakamaMatchmakerRequest{Mode: "ranked", Game: "tai-" + randID(), GameBuild: "1.0.0", Region: "r"}); err != errTestAIRanked {
			t.Fatalf("game's ranked refusal: %v", err)
		}
	})
	// A ranked ticket sent with the request anyway.
	game := "tai-" + randID()
	if err := a.sendEnvelope("matchmaker_add", map[string]any{
		"query":     "+properties.game:" + game + " +properties.mode:ranked",
		"min_count": 2, "max_count": 2, "count_multiple": 1,
		"string_properties":  map[string]string{"game": game, "build": "1.0.0", "mode": "ranked", "test_ai_req": "8"},
		"numeric_properties": map[string]float64{"elo": 1000, "elo_range": 100},
	}); err != nil {
		t.Fatal(err)
	}
	ev, ok = recA.waitFor(t, 5*time.Second, matchedOrError)
	if !ok || ev.Type != "error" || !strings.Contains(ev.Error.Error(), "ranked") {
		t.Fatalf("raw ranked ticket: %+v", ev)
	}

	// Two testers without the flag still play ranked.
	a2, recA2 := liveDeviceClient(t, devA)
	b2, recB2 := liveDeviceClient(t, devB)
	game = "tai-" + randID()
	withTestAIFlag(-1, func() {
		for _, cl := range []*NakamaClient{a2, b2} {
			if err := cl.Matchmake(NakamaMatchmakerRequest{Mode: "ranked", Game: game, GameBuild: "1.0.0", Region: "r"}); err != nil {
				t.Fatal(err)
			}
		}
	})
	evA, okA := recA2.waitFor(t, 10*time.Second, matchedOrError)
	_, okB := recB2.waitFor(t, 10*time.Second, matchedOrError)
	if !okA || !okB || evA.Type != "matchmaker_matched" || evA.Matchmaker.SessionMode() != "ranked" {
		t.Fatalf("ranked without the flag: %+v", evA)
	}
	if p := matchmakerPairing(evA.Matchmaker); p == nil || p.TestAI != nil {
		t.Fatalf("ranked pairing has test AI: %+v", p)
	}
}

// Lobby joins: refused for a denied account, the level in the member list
// and the pairing for an allowed one.
func TestNakamaLive_TestAILobby(t *testing.T) {
	devA, devB, devC := testAILiveDevices(t)
	a, recA := liveDeviceClient(t, devA)
	b, recB := liveDeviceClient(t, devB)
	c, recC := liveDeviceClient(t, devC)
	id := createLobby(t, a, "queue")
	joinWith := func(cl *NakamaClient, rec *evRecorder, level int) NakamaEvent {
		var err error
		withTestAIFlag(level, func() { err = cl.JoinMatchWithMetadata(id, "", map[string]string{}) })
		if err != nil {
			t.Fatal(err)
		}
		ev, _ := rec.waitFor(t, 4*time.Second, func(ev NakamaEvent) bool { return ev.Type == "match_joined" || ev.Type == "error" })
		return ev
	}
	if ev := joinWith(c, recC, 8); ev.Type != "error" || !strings.Contains(ev.Error.Error(), "not allowed") {
		t.Fatalf("denied join: %+v", ev)
	}
	if ev := joinWith(a, recA, 8); ev.Type != "match_joined" {
		t.Fatalf("A's join: %+v", ev)
	}
	time.Sleep(250 * time.Millisecond)
	if ev := joinWith(b, recB, 0); ev.Type != "match_joined" {
		t.Fatalf("B's join: %+v", ev)
	}
	st := waitLobby(t, b, "members with test AI", func(st map[string]any) bool {
		members, _ := st["members"].([]any)
		n := 0
		for _, m := range members {
			if mm, ok := m.(map[string]any); ok && mm["test_ai"] != nil {
				n++
			}
		}
		return n == 2
	})
	ready(t, a, true)
	ready(t, b, true)
	st = waitLobby(t, b, "playing", lobbyPhase("playing"))
	cur, _ := st["current"].(map[string]any)
	if cur == nil || testAILevelOf(cur["player1_test_ai"]) < 0 || testAILevelOf(cur["player2_test_ai"]) < 0 {
		t.Fatalf("current: %v", cur)
	}
	p1, _ := cur["player1"].(string)
	host := p1 == b.Session().UserID
	peer := a.Session().UserID
	if !host {
		peer = p1
	}
	b.SetPairing(b.CurrentMatchID(), peer, host)
	pairing, ok := b.Pairing()
	if !ok || pairing.TestAI == nil || pairing.selfTestAI() != 0 || pairing.peerTestAI() != 8 {
		t.Fatalf("B's pairing: %+v", pairing)
	}
	t.Logf("lobby pairing levels host/guest %v", *pairing.TestAI)

	// A player who is not a tester cannot join a lobby with a test AI.
	p, recP := liveClient(t)
	if ev := joinWith(p, recP, -1); ev.Type != "error" || !strings.Contains(ev.Error.Error(), "only testers") {
		t.Fatalf("a player's join: %+v", ev)
	}
}

// Parties are refused: a party's matchmaker ticket would go around the
// MatchmakerAdd hook (and so around every test AI check).
func TestNakamaLive_TestAINoParties(t *testing.T) {
	devA, _, _ := testAILiveDevices(t)
	a, recA := liveDeviceClient(t, devA)
	if err := a.sendEnvelope("party_create", map[string]any{"open": true, "max_size": 1}); err != nil {
		t.Fatal(err)
	}
	ev, ok := recA.waitFor(t, 5*time.Second, func(ev NakamaEvent) bool { return ev.Type == "error" || ev.Raw["party"] != nil })
	if !ok || ev.Type != "error" || !strings.Contains(ev.Error.Error(), "Parties are not used") {
		t.Fatalf("party_create: %+v", ev)
	}
}
