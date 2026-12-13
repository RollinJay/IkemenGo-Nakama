package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log"
	"sort"
	"strconv"
	"strings"
	"time"

	lua "github.com/yuin/gopher-lua"
)

func gameOptionInt(path string) int {
	value, err := sys.cfg.GetValue(path)
	if err != nil {
		return 0
	}
	switch v := value.(type) {
	case int:
		return v
	case int32:
		return int(v)
	case int64:
		return int(v)
	case float64:
		return int(v)
	default:
		return 0
	}
}

func gameOptionBool(path string) bool {
	value, err := sys.cfg.GetValue(path)
	if err != nil {
		return false
	}
	b, ok := value.(bool)
	return ok && b
}

// nakamaLuaHandlers holds the Lua event handlers: one per event set with
// nakama.on(event, fn), and any number set with nakama.on(event, fn, name).
// A script that names its handler (the lobby screens do) keeps it when
// another script sets the unnamed handler of the same event.
type nakamaLuaHandlers struct {
	unnamed map[string]*lua.LFunction
	named   map[string]map[string]*lua.LFunction
}

func newNakamaLuaHandlers() *nakamaLuaHandlers {
	return &nakamaLuaHandlers{
		unnamed: make(map[string]*lua.LFunction),
		named:   make(map[string]map[string]*lua.LFunction),
	}
}

// set installs fn for event (name "" is the unnamed handler); a nil fn
// removes a named handler.
func (h *nakamaLuaHandlers) set(event, name string, fn *lua.LFunction) {
	if name == "" {
		h.unnamed[event] = fn
		return
	}
	if fn == nil {
		delete(h.named[event], name)
		return
	}
	if h.named[event] == nil {
		h.named[event] = make(map[string]*lua.LFunction)
	}
	h.named[event][name] = fn
}

// forEvent returns the handlers of event: the unnamed one first, then the
// named ones in name order.
func (h *nakamaLuaHandlers) forEvent(event string) []*lua.LFunction {
	var out []*lua.LFunction
	if fn := h.unnamed[event]; fn != nil {
		out = append(out, fn)
	}
	names := make([]string, 0, len(h.named[event]))
	for name := range h.named[event] {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		out = append(out, h.named[event][name])
	}
	return out
}

// runBeforeLuaExit makes Lua's os.exit call before first. gopher-lua's
// os.exit ends the process at once, past System.shutdown, and the scripts
// end the game that way (the window closed in a fight, the end of a
// -nakama-match run).
func runBeforeLuaExit(l *lua.LState, before func()) {
	osLib, ok := l.GetGlobal("os").(*lua.LTable)
	if !ok {
		return
	}
	if exit, ok := osLib.RawGetString("exit").(*lua.LFunction); ok && exit.IsG {
		osLib.RawSetString("exit", l.NewFunction(func(l *lua.LState) int {
			before()
			return exit.GFunction(l)
		}))
	}
}

func nakamaScriptInit(l *lua.LState) {
	// The router ports P2P sessions opened close when the game exits.
	runBeforeLuaExit(l, releaseRouterPorts)
	// -profile's files are finished on the way out too (profiling.go).
	runBeforeLuaExit(l, stopProfiling)
	api := l.NewTable()
	callbacks := newNakamaLuaHandlers()
	// The answers to ranked claims (nakama_ranked_queue.go) reach Lua as
	// "ranked_result", connected or not.
	rankedClaims.setListener(func(a rankedAnswer) {
		ev := NakamaEvent{Type: "ranked_result", Payload: a.luaPayload(), Error: a.Err}
		select {
		case sys.mainThreadTask <- func() { nakamaDispatchLuaEvent(l, callbacks, ev) }:
		default:
			log.Printf("Nakama main-thread event queue is full; dropping %q", ev.Type)
		}
	})
	// The answers to tournament sets' claims reach Lua as
	// "tournament_result".
	tournamentClaims.setListener(func(a rankedAnswer) {
		ev := NakamaEvent{Type: "tournament_result", Payload: a.tournamentLuaPayload(), Error: a.Err}
		select {
		case sys.mainThreadTask <- func() { nakamaDispatchLuaEvent(l, callbacks, ev) }:
		default:
			log.Printf("Nakama main-thread event queue is full; dropping %q", ev.Type)
		}
	})

	api.RawSetString("connect", l.NewFunction(func(l *lua.LState) int {
		cfg := NakamaConfig{
			Host:       "127.0.0.1",
			Port:       7350,
			ServerKey:  "defaultkey",
			UseTLS:     false,
			Status:     true,
			DeviceID:   "",
			Username:   "",
			Game:       "",
			GameBuild:  "",
			Region:     "",
			RequestTTL: defaultNakamaRequestTTL,
		}
		stunServers := []string(nil)

		// Start from the shipped server profile so a game can simply call
		// nakama.connect() or provide a partial table of overrides. Developers can
		// select another profile with -nakama-server or server_id = "...".
		if loaded, stun, err := defaultNakamaClientConfig(); err == nil {
			cfg = loaded
			stunServers = stun
		} else if sys.cmdFlags != nil {
			log.Printf("Nakama server profile unavailable; using local development fallback: %v", err)
		}

		if l.GetTop() >= 1 && l.Get(1) != lua.LNil {
			t := tableArg(l, 1)
			if serverID := luaStringField(t, "server_id", ""); serverID != "" {
				// A shipped profile or a listed server (with its device id
				// scope).
				if d, err := serverDirectoryFor(nakamaProfilesPath()); err == nil {
					if profile, ok := d.lookup(serverID); ok {
						cfg = profile.clientConfig()
						stunServers = append([]string(nil), profile.STUNServers...)
					}
				}
			}
			cfg.Host = luaStringField(t, "host", cfg.Host)
			cfg.Port = luaIntField(t, "port", cfg.Port)
			cfg.ServerKey = luaStringField(t, "server_key", cfg.ServerKey)
			cfg.UseTLS = luaBoolField(t, "ssl", cfg.UseTLS)
			cfg.Status = luaBoolField(t, "status", cfg.Status)
			cfg.DeviceID = luaStringField(t, "device_id", cfg.DeviceID)
			cfg.Username = luaStringField(t, "username", cfg.Username)
			cfg.Game = luaStringField(t, "game", cfg.Game)
			cfg.GameBuild = luaStringField(t, "build", cfg.GameBuild)
			if region := luaStringField(t, "region", cfg.Region); region != cfg.Region {
				// Another region than the profile's: its label is the table's.
				cfg.Region, cfg.RegionLabel = region, luaStringField(t, "region_label", "")
			} else {
				cfg.RegionLabel = luaStringField(t, "region_label", cfg.RegionLabel)
			}
			if timeout := luaIntField(t, "timeout_ms", int(cfg.RequestTTL/time.Millisecond)); timeout > 0 {
				cfg.RequestTTL = time.Duration(timeout) * time.Millisecond
			}
		}

		if sys.nakama != nil {
			sys.nakama.Disconnect()
		}
		n := NewNakamaClient(cfg)
		n.SetSTUNServers(stunServers)
		n.SetEventHandler(func(ev NakamaEvent) {
			// Realtime events are parsed off-thread. gopher-lua stays on IKEMEN's main thread.
			// Events of a client that nakama.connect has since replaced are dropped
			// there; a disconnected client's events (a failed reconnect, the result
			// of a name change) still reach Lua.
			task := func() {
				if sys.nakama != n {
					return
				}
				nakamaDispatchLua(l, callbacks, ev)
			}
			select {
			case sys.mainThreadTask <- task:
			default:
				log.Printf("Nakama main-thread event queue is full; dropping %q", ev.Type)
			}
		})
		sys.nakama = n
		SafeGo(func() {
			if err := n.Connect(context.Background()); err != nil {
				n.emit(NakamaEvent{Type: "error", Error: err})
				return
			}
			// The first sign-in on the chosen server makes the choice
			// sticky (nakama_serverlist.go).
			if d := currentServerDirectory(); d != nil {
				d.markLoggedIn(cfg)
			}
			n.emit(NakamaEvent{Type: "connected"})
			// Claims that wait for an answer go again at once.
			rankedClaims.reconnected()
			tournamentClaims.reconnected()
		})
		return 0
	}))

	nakamaServerListInit(l, api, callbacks)
	nakamaRoomInit(l, api, func() *serverDirectory {
		d, err := serverDirectoryFor(nakamaProfilesPath())
		if err != nil {
			return nil
		}
		return d
	})

	api.RawSetString("disconnect", l.NewFunction(func(*lua.LState) int {
		if sys.nakama != nil {
			sys.nakama.Disconnect()
		}
		return 0
	}))

	// on(event, fn[, name]): fn handles event. Without a name it replaces the
	// event's handler; with a name it is kept beside the others, and
	// on(event, nil, name) removes it.
	api.RawSetString("on", l.NewFunction(func(l *lua.LState) int {
		event := strArg(l, 1)
		name := optionalLuaString(l, 3, "")
		fn, ok := l.Get(2).(*lua.LFunction)
		if !ok && !(name != "" && l.Get(2) == lua.LNil) {
			l.RaiseError("nakama.on requires a function")
		}
		callbacks.set(event, name, fn)
		return 0
	}))

	api.RawSetString("matchmake", l.NewFunction(func(l *lua.LState) int {
		if sys.nakama == nil {
			l.RaiseError("nakama is not connected")
		}
		mode := optionalLuaString(l, 1, "unranked")
		// nakama.matchmake(mode, {rules = {...}}): the second argument may
		// instead be a table of options. rules are the player's quick match
		// rules (netplay_quickmatch.go: {rounds, time, life, game_speed,
		// max_draw_games, auto_guard, guard_break, dizzy, red_life}, each
		// optional, a rule left out is Any); an unranked search only.
		// matching is a ranked search's scope: 'near' (players near this
		// player's level) or 'open' (any ranked player); the server decides
		// what each means (nakama/modules/ikemen_matchmaker.lua).
		// region_search is the REGION choice of either mode: 'priority' (MY
		// REGION FIRST: own region, then nearby, then worldwide; the
		// default) or 'open' (worldwide from the start). nakama_search.go.
		var quickRules NetplayMatchRules
		scope := ""
		regionSearch := ""
		if opts, ok := l.Get(2).(*lua.LTable); ok {
			if s, ok := opts.RawGetString("region_search").(lua.LString); ok && strings.EqualFold(strings.TrimSpace(string(s)), "open") {
				regionSearch = "open"
			}
			if t, ok := opts.RawGetString("rules").(*lua.LTable); ok && mode != "ranked" {
				quickRules = netplayMatchRulesFromLua(t)
			}
			if s, ok := opts.RawGetString("matching").(lua.LString); ok && mode == "ranked" {
				scope = normalizeRankedScope(string(s))
			}
			l.Replace(2, lua.LNil)
		}
		// The ranked rules are the server's (it writes them into the
		// ticket); the player's Netplay.Ranked options no longer choose
		// them. The defaults keep the ticket as an older server expects.
		req := NakamaMatchmakerRequest{
			Mode:                       mode,
			Elo:                        optionalLuaInt(l, 2, 1000),
			EloRange:                   optionalLuaInt(l, 3, 100),
			Game:                       optionalLuaString(l, 4, ""),
			GameBuild:                  optionalLuaString(l, 5, ""),
			Region:                     optionalLuaString(l, 6, ""),
			MinCount:                   2,
			MaxCount:                   2,
			RankedBestOf:               3,
			RankedSwitchSides:          false,
			RankedWinnerKeepsSelection: false,
			QuickMatchRules:            quickRules,
			RankedScope:                scope,
			RegionSearch:               regionSearch,
		}
		if err := sys.nakama.Matchmake(req); err != nil {
			l.RaiseError(err.Error())
		}
		return 0
	}))

	api.RawSetString("cancelMatchmaking", l.NewFunction(func(l *lua.LState) int {
		if sys.nakama != nil {
			if err := sys.nakama.CancelMatchmaking(); err != nil {
				l.RaiseError(err.Error())
			}
		}
		return 0
	}))

	api.RawSetString("joinMatch", l.NewFunction(func(l *lua.LState) int {
		if sys.nakama == nil {
			l.RaiseError("nakama is not connected")
		}
		matchID := optionalLuaString(l, 1, "")
		token := optionalLuaString(l, 2, "")
		metadata := map[string]string{}
		if l.GetTop() >= 3 && l.Get(3) != lua.LNil {
			t := tableArg(l, 3)
			// code is the room ID a private lobby asks for.
			for _, key := range []string{"game", "build", "code"} {
				value := luaStringField(t, key, "")
				if value != "" {
					metadata[key] = value
				}
			}
		}
		if err := sys.nakama.JoinMatchWithMetadata(matchID, token, metadata); err != nil {
			l.RaiseError(err.Error())
		}
		return 0
	}))

	api.RawSetString("leaveMatch", l.NewFunction(func(l *lua.LState) int {
		if sys.nakama != nil {
			if err := sys.nakama.LeaveMatch(); err != nil {
				l.RaiseError(err.Error())
			}
		}
		return 0
	}))

	api.RawSetString("startP2P", l.NewFunction(func(l *lua.LState) int {
		if sys.nakama == nil {
			l.RaiseError("nakama is not connected")
		}
		port := optionalLuaInt(l, 1, sys.cfg.Netplay.Rollback.Port)
		stun := optionalLuaString(l, 2, "")
		var servers []string
		if stun != "" {
			for _, entry := range strings.Split(stun, ",") {
				entry = strings.TrimSpace(entry)
				if entry != "" {
					servers = append(servers, entry)
				}
			}
		}
		if err := sys.nakama.StartP2P(port, servers); err != nil {
			l.RaiseError(err.Error())
		}
		return 0
	}))

	api.RawSetString("stopP2P", l.NewFunction(func(l *lua.LState) int {
		if sys.nakama != nil {
			sys.nakama.StopP2P()
		}
		return 0
	}))

	// startWatchLink(hostUserId) opens a direct watch link to the host of the
	// lobby match this member watches (the pairing's player 1): the host
	// then sends the match's stream peer to peer, and the lobby stops
	// relaying it to this member (see nakama_watch_p2p.go). It returns at
	// once and connects in the background; until it does, or when it cannot,
	// the stream keeps coming through the lobby. It returns true, or false
	// and why when the link cannot start. A link to the same host that is
	// still open is kept.
	api.RawSetString("startWatchLink", l.NewFunction(func(l *lua.LState) int {
		if sys.nakama == nil {
			l.Push(lua.LFalse)
			l.Push(lua.LString("nakama is not connected"))
			return 2
		}
		if err := sys.nakama.watchP2P.StartWatchLink(strings.TrimSpace(l.OptString(1, ""))); err != nil {
			l.Push(lua.LFalse)
			l.Push(lua.LString(err.Error()))
			return 2
		}
		l.Push(lua.LTrue)
		return 1
	}))

	// stopWatchLink() closes the watch link; the lobby relays the stream to
	// this member again.
	api.RawSetString("stopWatchLink", l.NewFunction(func(l *lua.LState) int {
		if sys.nakama != nil {
			sys.nakama.watchP2P.StopWatchLink()
		}
		return 0
	}))

	// status returns a snapshot for UI polling: connected, matchmaking,
	// match_id, p2p (none, connecting, ready, failed, closed), host and peer
	// when the pairing is known, and the last reported error.
	api.RawSetString("status", l.NewFunction(func(l *lua.LState) int {
		t := l.NewTable()
		if sys.nakama == nil {
			t.RawSetString("connected", lua.LFalse)
			t.RawSetString("matchmaking", lua.LFalse)
			t.RawSetString("match_id", lua.LString(""))
			t.RawSetString("p2p", lua.LString("none"))
			t.RawSetString("watch_links", lua.LNumber(0))
			l.Push(t)
			return 1
		}
		st := sys.nakama.Status()
		t.RawSetString("connected", lua.LBool(st.Connected))
		t.RawSetString("matchmaking", lua.LBool(st.Matchmaking))
		t.RawSetString("match_id", lua.LString(st.MatchID))
		t.RawSetString("p2p", lua.LString(st.P2P))
		if st.Pairing != nil {
			t.RawSetString("host", lua.LBool(st.Pairing.Host))
			t.RawSetString("peer", lua.LString(st.Pairing.PeerUserID))
			// match_rules: a quick match's rules, from both players'
			// tickets (an empty table: the host's own options).
			if st.Pairing.Rules != nil {
				t.RawSetString("match_rules", netplayMatchRulesTable(l, *st.Pairing.Rules))
			}
			// peer_rank: what the server wrote into the other player's
			// ranked ticket for the found screen (rank_name, rank_level,
			// rank_label, rank_title, rank_tier, rank_step).
			if st.Pairing.PeerRank != nil {
				t.RawSetString("peer_rank", toLValue(l, st.Pairing.PeerRank))
			}
			// test_ai and peer_test_ai: the test AI level the server wrote
			// for this player and for the other one (0: a person as a
			// tester; absent: not a tester). netplay_testai.go.
			if v := st.Pairing.selfTestAI(); v >= 0 {
				t.RawSetString("test_ai", lua.LNumber(v))
			}
			if v := st.Pairing.peerTestAI(); v >= 0 {
				t.RawSetString("peer_test_ai", lua.LNumber(v))
			}
		}
		if st.LastError != "" {
			t.RawSetString("error", lua.LString(st.LastError))
		}
		// rtt_ms: last measured server round trip (nakama.ping), -1 until known.
		rtt := -1
		if st.RTT > 0 {
			rtt = int(st.RTT / time.Millisecond)
		}
		t.RawSetString("rtt_ms", lua.LNumber(rtt))
		t.RawSetString("region", lua.LString(st.Region))
		// region_label: the region's name (the server profile's, else the
		// region table's, else the id). search_stage: the region stage of
		// the search ('own', 'near', 'world'; '' without one, or on a
		// server without region priority; under 'off' no wider than the
		// server's clock allows). search_forced: 'only' (the server makes
		// every search worldwide) or 'off' (the player chose OPEN, which
		// the server runs as MY REGION FIRST), else ''.
		t.RawSetString("region_label", lua.LString(st.RegionLabel))
		t.RawSetString("search_stage", lua.LString(st.SearchStage))
		t.RawSetString("search_forced", lua.LString(st.SearchForced))
		t.RawSetString("game", lua.LString(st.Game))
		t.RawSetString("build", lua.LString(st.GameBuild))
		// connection: wired, wifi, mobile or "" (unknown).
		t.RawSetString("connection", lua.LString(st.Connection))
		// p2p_rtt_ms: round trip to the paired player over the P2P path, -1
		// until measured.
		p2pRTT := -1
		if st.P2PRTT > 0 {
			p2pRTT = int(st.P2PRTT / time.Millisecond)
		}
		t.RawSetString("p2p_rtt_ms", lua.LNumber(p2pRTT))
		// p2p_stage: what the P2P handshake tries by now: direct, extras
		// (also IPv6 and a port the router opens) or relay (also the relay
		// through the server). p2p_route: what the connection runs over once
		// made: direct, ipv6 or relay; "" before.
		t.RawSetString("p2p_stage", lua.LString(st.P2PStage))
		t.RawSetString("p2p_route", lua.LString(st.P2PRoute))
		// p2p_route_name: the route by kind ("direct-host", "direct-vpn",
		// "direct-srflx", "direct-prflx", "direct-predicted",
		// "direct-router", "direct-ipv6", "relay-udp", "relay-ws"; "" before
		// one works), and p2p_upgrades: how many times the session changed
		// route after the first (a relayed match that found a direct path).
		routeName, upgrades := sys.nakama.p2pRoute()
		t.RawSetString("p2p_route_name", lua.LString(routeName))
		t.RawSetString("p2p_upgrades", lua.LNumber(upgrades))
		// p2p_error: why the P2P handshake failed, when known: "old_peer"
		// (the other player's game is an older version); "" otherwise.
		t.RawSetString("p2p_error", lua.LString(st.P2PError))
		// slow: why this player's matches have more delay, when others
		// cannot connect to this computer directly: "hide", "router",
		// "blocked" or "unknown" (src/nakama_p2p.go); "" when that is not
		// so, or the reason is on the others' side.
		t.RawSetString("slow", lua.LString(st.Slow))
		// netplay: none, connecting, connected or failed (session handshake
		// over the P2P stream; see nakama.enterNetPlay).
		netplay := "none"
		if nc := sys.netConnection; nc != nil {
			switch {
			case nc.hasConn():
				netplay = "connected"
			case nc.AttachError() != nil:
				netplay = "failed"
				t.RawSetString("netplay_error", lua.LString(nc.AttachError().Error()))
			default:
				netplay = "connecting"
			}
		}
		t.RawSetString("netplay", lua.LString(netplay))
		// watch_links: the lobby members this client, as the host of a
		// match, sends its stream to directly (startWatchLink).
		t.RawSetString("watch_links", lua.LNumber(st.WatchLinks))
		l.Push(t)
		return 1
	}))

	// localOffset([epoch]) is the device zone's UTC offset in seconds at
	// epoch (Unix seconds UTC, whole seconds; now when left out):
	// time.Local's, or, on a device whose time.Local is UTC while it names
	// another zone (Android), that zone's; 0 when neither gives one.
	// tournament.lua shows the server's start times with
	// os.date("!*t", epoch + offset), so neither the device clock nor Lua's
	// zone handling matters. It needs no connection and changes nothing
	// (nakama_region_tz.go, localOffsetAt).
	api.RawSetString("localOffset", l.NewFunction(func(l *lua.LState) int {
		epoch := time.Now().Unix()
		if v, ok := l.Get(1).(lua.LNumber); ok {
			epoch = int64(v)
		}
		l.Push(lua.LNumber(localOffsetAt(epoch, time.Local, localOffsetZone)))
		return 1
	}))

	api.RawSetString("clearError", l.NewFunction(func(*lua.LState) int {
		if sys.nakama != nil {
			sys.nakama.ClearLastError()
		}
		return 0
	}))

	// setPairing(peerUserId, host[, testAI]) records a pairing made outside
	// the matchmaker (a lobby pairing), before startP2P and enterNetPlay.
	// testAI is {player1 = level, player2 = level} from the lobby state the
	// pairing was made from (its current pairing's player1_test_ai and
	// player2_test_ai; absent: not a tester; netplay_testai.go).
	api.RawSetString("setPairing", l.NewFunction(func(l *lua.LState) int {
		if sys.nakama == nil {
			l.RaiseError("nakama is not connected")
		}
		sys.nakama.SetPairing(sys.nakama.CurrentMatchID(), strArg(l, 1), boolArg(l, 2))
		if t, ok := l.Get(3).(*lua.LTable); ok {
			sys.nakama.SetPairingTestAI(scriptPairTestAI(t))
		}
		return 0
	}))

	// enterNetPlay([host]) is enterNetPlay() for a Nakama pairing: the session
	// stream runs over the hole-punched P2P socket instead of a TCP connection
	// to an IP address. host defaults to the pairing's role. connected() turns
	// true once both sides finish the session handshake.
	api.RawSetString("enterNetPlay", l.NewFunction(func(l *lua.LState) int {
		if sys.nakama == nil {
			l.RaiseError("nakama is not connected")
		}
		if sys.netConnection != nil {
			l.RaiseError("\nConnection already established.\n")
		}
		var host bool
		pairing, paired := sys.nakama.Pairing()
		if l.GetTop() >= 1 && l.Get(1) != lua.LNil {
			host = boolArg(l, 1)
		} else if paired {
			host = pairing.Host
		} else {
			l.RaiseError("nakama.enterNetPlay: the host role is unknown; pass true or false")
		}
		// The test AI levels the server wrote for the pairing's host and
		// guest (netplay_testai.go); none without a pairing.
		serverTestAI := [2]int{-1, -1}
		if paired {
			serverTestAI = pairing.testAILevels()
		}
		stream, err := sys.nakama.OpenP2PStream()
		if err != nil {
			l.RaiseError("%s", err.Error())
		}
		// Mirrors enterNetPlay in script.go, except that a Nakama session
		// always uses rollback netcode: the Netcode option (delay-based or
		// rollback) is for Host Game / Join Game, and is not compared
		// between the two players here.
		sys.sessionWarning = ""
		sys.chars = [len(sys.chars)][]*Char{}
		sys.netConnection = NewNetConnection()
		sys.netConnection.online = true
		sys.netConnection.rollback = true
		sys.netConnection.serverTestAI = &serverTestAI
		rs := NewRollbackSession(sys.cfg.Netplay.Rollback)
		sys.rollback.session = &rs
		if !host {
			// A non-empty host marks the guest side (see preMatchSetup).
			sys.rollback.session.host = nakamaP2PHostLabel
		}
		sys.netConnection.AttachStream(stream, host)
		return 0
	}))

	api.RawSetString("p2pReady", l.NewFunction(func(l *lua.LState) int {
		if sys.nakama == nil {
			l.Push(lua.LFalse)
			return 1
		}
		l.Push(lua.LBool(sys.nakama.P2PReady()))
		return 1
	}))

	// replayStatus() describes the replay stream that startSpectatorReplay
	// would play: the first stream of the latest match received (see
	// NakamaClient.WatchReplayBuffer). Its header's delay_frames, frame_rate,
	// stream id, segment, stage (the stage's definition file) and match_info
	// (the publisher's match description, decoded), buffered_through (frames
	// received without gaps), ready (enough is buffered to start watching),
	// ended and final_frame, reset_reason, and transport: how the stream
	// arrives, "p2p" (the watch link, startWatchLink) or "server" (the
	// lobby's relay). Without a header, only buffered_through, ended and
	// transport ("") are set.
	api.RawSetString("replayStatus", l.NewFunction(func(l *lua.LState) int {
		if sys.nakama == nil {
			l.RaiseError("nakama is not connected")
		}
		buffer := sys.nakama.WatchReplayBuffer()
		t := l.NewTable()
		t.RawSetString("transport", lua.LString(""))
		t.RawSetString("buffered_through", lua.LNumber(buffer.BufferedThrough()))
		if header := buffer.Header(); header != nil {
			t.RawSetString("delay_frames", lua.LNumber(header.DelayFrames))
			t.RawSetString("ready", lua.LBool(liveReplayReady(buffer)))
			t.RawSetString("loading", lua.LBool(sys.nakamaSpectatorLoading))
			t.RawSetString("frame_rate", lua.LNumber(header.FrameRate))
			t.RawSetString("stream", lua.LString(header.Stream))
			t.RawSetString("segment", lua.LNumber(header.Segment))
			t.RawSetString("stage", lua.LString(header.Stage))
			t.RawSetString("transport", lua.LString(sys.nakama.watchP2P.ViewerTransport()))
			t.RawSetString("hole_seq", lua.LNumber(sys.nakama.watchP2P.HoleSeq()))
			if len(header.MatchInfo) > 0 {
				var info any
				if json.Unmarshal(header.MatchInfo, &info) == nil {
					t.RawSetString("match_info", toLValue(l, info))
				}
			}
		}
		if finalFrame, ended := buffer.FinalFrame(); ended {
			t.RawSetString("final_frame", lua.LNumber(finalFrame))
			t.RawSetString("ended", lua.LTrue)
		} else {
			t.RawSetString("ended", lua.LFalse)
		}
		if reason := buffer.ResetReason(); reason != "" {
			t.RawSetString("reset_reason", lua.LString(reason))
		}
		l.Push(t)
		return 1
	}))

	// startSpectatorReplay([options]) starts the live replay of the stream that
	// replayStatus describes; see nakama/README.md. It returns false while the
	// stream is not ready yet, and then shows the engine's spectator loading
	// screen and starts the replay once it is, unless options.wait is false.
	api.RawSetString("startSpectatorReplay", l.NewFunction(func(l *lua.LState) int {
		if sys.nakama == nil {
			l.RaiseError("nakama is not connected")
		}
		wait := true
		if l.GetTop() >= 1 && l.Get(1) != lua.LNil {
			wait = luaBoolField(tableArg(l, 1), "wait", true)
		}
		if sys.replayFile != nil {
			l.RaiseError("a replay is already active")
		}
		if sys.netConnection != nil || sys.rollback.session != nil {
			l.RaiseError("cannot start spectator replay during an active match")
		}
		buffer := sys.nakama.WatchReplayBuffer()
		header := buffer.Header()
		if header == nil {
			l.RaiseError("no live replay has been received")
		}
		if reason := buffer.ResetReason(); reason != "" {
			l.RaiseError("live replay stream was reset: %s", reason)
		}
		if !liveReplayReady(buffer) {
			if wait {
				sys.beginNakamaSpectatorLoading()
			}
			l.Push(lua.LFalse)
			return 1
		}
		rf, err := NewLiveReplayFile(buffer)
		if err != nil {
			l.RaiseError(err.Error())
		}
		// The players' games checked each other's content; a spectator's must
		// match it too, or the replay would not reproduce the match.
		if err := validateContentFingerprint(sys.currentContentFingerprint(), rf.contentFingerprint); err != nil {
			rf.Close()
			l.RaiseError("%s", err.Error())
		}
		if err := sys.beginReplaySession(rf); err != nil {
			rf.Close()
			l.RaiseError(err.Error())
		}
		sys.sessionWarning = ""
		sys.replayFile = rf
		l.Push(lua.LTrue)
		return 1
	}))

	// setReplayPublish([options]) decides how this client publishes the replay
	// stream of its next rollback matches as the netplay host: options.enabled
	// (default true), options.delay (seconds, default
	// Netplay.Rollback.ReplayBroadcastDelay) and options.info (a table sent to
	// spectators in the stream header). Without options it restores the
	// defaults.
	api.RawSetString("setReplayPublish", l.NewFunction(func(l *lua.LState) int {
		if sys.nakama == nil {
			l.RaiseError("nakama is not connected")
		}
		publish := NakamaReplayPublish{}
		if l.GetTop() >= 1 && l.Get(1) != lua.LNil {
			t := tableArg(l, 1)
			publish.Disabled = !luaBoolField(t, "enabled", true)
			publish.DelaySeconds = luaIntField(t, "delay", 0)
			if info := t.RawGetString("info"); info != lua.LNil {
				data, err := json.Marshal(luaRematchValueToAny(info))
				if err != nil {
					l.RaiseError("encode replay info: %v", err)
				}
				publish.Info = data
			}
		}
		sys.nakama.SetReplayPublish(publish)
		return 0
	}))

	// setReplayInfo(table) replaces only the match description of
	// setReplayPublish, for example once the characters are chosen.
	api.RawSetString("setReplayInfo", l.NewFunction(func(l *lua.LState) int {
		if sys.nakama == nil {
			l.RaiseError("nakama is not connected")
		}
		var info json.RawMessage
		if l.GetTop() >= 1 && l.Get(1) != lua.LNil {
			data, err := json.Marshal(luaRematchValueToAny(l.Get(1)))
			if err != nil {
				l.RaiseError("encode replay info: %v", err)
			}
			info = data
		}
		sys.nakama.SetReplayInfo(info)
		return 0
	}))

	// getAccount() reads the account. Emits "account" with payload user_id,
	// username and display_name (empty until a name has been chosen with
	// setAccountName), or with error.
	api.RawSetString("getAccount", l.NewFunction(func(l *lua.LState) int {
		if sys.nakama == nil {
			l.RaiseError("nakama is not connected")
		}
		n := sys.nakama
		SafeGo(func() {
			account, err := n.GetAccount(context.Background())
			n.emit(NakamaEvent{Type: "account", Payload: map[string]any{
				"user_id":      account.UserID,
				"username":     account.Username,
				"display_name": account.DisplayName,
			}, Error: err})
		})
		return 0
	}))

	// setAccountName(name) sets the player's online name, the account's
	// display name (2 to 16 characters without control characters; names
	// need not be unique). The game chooses which characters it accepts
	// before calling it (nameMissing). Emits "account_name" with
	// payload.display_name, or with error and payload.reason: invalid (the
	// server refused the name) or failed. payload.name is the name asked for.
	api.RawSetString("setAccountName", l.NewFunction(func(l *lua.LState) int {
		if sys.nakama == nil {
			l.RaiseError("nakama is not connected")
		}
		name := strArg(l, 1)
		n := sys.nakama
		SafeGo(func() {
			displayName, err := n.SetAccountName(context.Background(), name)
			// name: the name asked for, which tells this reply from a late
			// one to an earlier request.
			payload := map[string]any{"display_name": displayName, "name": name}
			if err != nil {
				if nakamaRPCErrorCode(err) == 3 {
					payload["reason"] = "invalid"
				} else {
					payload["reason"] = "failed"
				}
			}
			n.emit(NakamaEvent{Type: "account_name", Payload: payload, Error: err})
		})
		return 0
	}))

	// displayName() returns the player's online name as last read
	// (getAccount) or set (setAccountName), or "" before either.
	api.RawSetString("displayName", l.NewFunction(func(l *lua.LState) int {
		if sys.nakama == nil {
			l.Push(lua.LString(""))
			return 1
		}
		l.Push(lua.LString(sys.nakama.DisplayName()))
		return 1
	}))

	// getUsers({user_id, ...}) reads other accounts. Emits "users" with
	// payload.users, a list of {user_id, username, display_name}, or with
	// error.
	api.RawSetString("getUsers", l.NewFunction(func(l *lua.LState) int {
		if sys.nakama == nil {
			l.RaiseError("nakama is not connected")
		}
		var ids []string
		if t, ok := l.Get(1).(*lua.LTable); ok {
			t.ForEach(func(_, v lua.LValue) {
				if s, ok := v.(lua.LString); ok && s != "" {
					ids = append(ids, string(s))
				}
			})
		}
		n := sys.nakama
		SafeGo(func() {
			users, err := n.GetUsers(context.Background(), ids)
			list := make([]any, 0, len(users))
			for _, u := range users {
				list = append(list, map[string]any{
					"user_id":      u.UserID,
					"username":     u.Username,
					"display_name": u.DisplayName,
				})
			}
			n.emit(NakamaEvent{Type: "users", Payload: map[string]any{"users": list}, Error: err})
		})
		return 0
	}))

	// nameMissing(name) returns the characters of name, each once and
	// separated by spaces, that the fight screen's name fonts cannot draw
	// (every team-mode layout's first name slot on both sides), or "" when
	// the lifebar can show the name. Online names are chosen from the
	// characters the lifebar can show. Characters outside ASCII are written
	// as code points (U+00E9), since the fonts that show the message may
	// lack them too.
	api.RawSetString("nameMissing", l.NewFunction(func(l *lua.LState) int {
		missing := lifebarNameMissing(&sys.fightScreen, strArg(l, 1))
		parts := make([]string, len(missing))
		for i, r := range missing {
			if r < 0x80 {
				parts[i] = string(r)
			} else {
				parts[i] = fmt.Sprintf("U+%04X", r)
			}
		}
		l.Push(lua.LString(strings.Join(parts, " ")))
		return 1
	}))

	// setMatchNames(name1, name2[, user1, user2]) sets the names the fight
	// screen shows for the players on sides 1 and 2 in place of the names of
	// the characters they play as (nakama_hud.go); an empty name leaves the
	// character's name. With the players' user IDs, a ranked set that
	// switches sides moves each name with its player. Without arguments it
	// clears the names. Set them for an online match or a watched match and
	// clear them afterwards; they show only in netplay, live replays and
	// match replays.
	api.RawSetString("setMatchNames", l.NewFunction(func(l *lua.LState) int {
		setOnlineMatchNames(optionalLuaString(l, 1, ""), optionalLuaString(l, 2, ""),
			optionalLuaString(l, 3, ""), optionalLuaString(l, 4, ""))
		return 0
	}))

	// matchNames() returns the names set for the players now on sides 1 and
	// 2 (after a ranked side switch, for example), "" for none. The fight
	// screen shows them only in netplay, live replays and match replays, and
	// only when the name slot's font can draw them.
	api.RawSetString("matchNames", l.NewFunction(func(l *lua.LState) int {
		l.Push(lua.LString(onlineNameForSide(0)))
		l.Push(lua.LString(onlineNameForSide(1)))
		return 2
	}))

	// matchUsers() returns the user IDs set with the names for the players
	// now on sides 1 and 2 (after a ranked side switch, for example), "" for
	// none.
	api.RawSetString("matchUsers", l.NewFunction(func(l *lua.LState) int {
		l.Push(lua.LString(onlineUserForSide(0)))
		l.Push(lua.LString(onlineUserForSide(1)))
		return 2
	}))

	api.RawSetString("rankedSet", l.NewFunction(func(l *lua.LState) int {
		state := l.NewTable()
		state.RawSetString("active", lua.LBool(sys.rankedSet.Active()))
		state.RawSetString("best_of", lua.LNumber(sys.rankedSet.BestOf()))
		state.RawSetString("matches", lua.LNumber(sys.rankedSet.MatchesPlayed()))
		state.RawSetString("p1_wins", lua.LNumber(sys.rankedSet.Wins(0)))
		state.RawSetString("p2_wins", lua.LNumber(sys.rankedSet.Wins(1)))
		state.RawSetString("p1_side", lua.LNumber(sys.rankedSet.SideForPlayer(0)))
		state.RawSetString("p2_side", lua.LNumber(sys.rankedSet.SideForPlayer(1)))
		state.RawSetString("p1_id", lua.LString(sys.rankedSet.players[0]))
		state.RawSetString("p2_id", lua.LString(sys.rankedSet.players[1]))
		state.RawSetString("switch_sides", lua.LBool(sys.rankedSet.Rules().SwitchSides))
		state.RawSetString("winner_keeps_selection", lua.LBool(sys.rankedSet.Rules().WinnerKeepsSelection))
		// server_rules: the set is played by the server's match rules,
		// rules (rounds, time, life, game_speed, max_draw_games,
		// auto_guard, guard_break, dizzy, red_life: those it sets).
		state.RawSetString("server_rules", lua.LBool(sys.rankedSet.Rules().FromServer))
		state.RawSetString("rules", netplayMatchRulesTable(l, sys.rankedSet.Rules().Match))
		state.RawSetString("winner", lua.LNumber(sys.rankedSet.SetWinner()+1))
		state.RawSetString("last_winner", lua.LNumber(sys.rankedSet.LastWinner()+1))
		state.RawSetString("set", lua.LNumber(sys.rankedSet.Number()))
		state.RawSetString("match_id", lua.LString(sys.rankedSet.MatchID()))
		// kind: "ranked" or "tournament" for an active set, "" for none.
		// A tournament set also has tournament = {id, set, gen}, and local
		// when it is played on a setup.
		if sys.rankedSet.Active() {
			if sys.rankedSet.IsTournament() {
				state.RawSetString("kind", lua.LString(rankedSetKindTournament))
				ts := sys.rankedSet.Tournament()
				tt := l.NewTable()
				tt.RawSetString("id", lua.LString(ts.ID))
				tt.RawSetString("set", lua.LString(ts.Set))
				tt.RawSetString("gen", lua.LNumber(ts.Gen))
				state.RawSetString("tournament", tt)
				state.RawSetString("local", lua.LBool(sys.rankedSet.Local()))
			} else {
				state.RawSetString("kind", lua.LString("ranked"))
			}
		} else {
			state.RawSetString("kind", lua.LString(""))
		}
		l.Push(state)
		return 1
	}))

	// beginSet{kind = "tournament", id, set, gen, players = {a_user,
	// b_user}, host = "a" | "b", best_of, switch_sides, winner_keeps,
	// rules, local} begins a tournament set in the ranked set
	// (nakama/README.md, Tournaments (phase 3)): the set is counted,
	// sides are switched and the winner keeps their pick as in a ranked
	// set, and the guest checks that the host plays by rules (the call's
	// frozen rules). host is the player on side 1 (the session's host),
	// "a" by default. Call it after joining the call's session (joinMatch)
	// and before enterNetPlay. local = true is a set played on a setup: no
	// session, no claim. Returns true, or false and why.
	api.RawSetString("beginSet", l.NewFunction(func(l *lua.LState) int {
		fail := func(msg string) int {
			l.Push(lua.LFalse)
			l.Push(lua.LString(msg))
			return 2
		}
		t, ok := l.Get(1).(*lua.LTable)
		if !ok {
			return fail("beginSet takes a table")
		}
		if luaStringField(t, "kind", "") != rankedSetKindTournament {
			return fail("beginSet begins tournament sets only")
		}
		ts := RankedSetTournament{ID: luaStringField(t, "id", ""), Set: luaStringField(t, "set", "")}
		if ts.ID == "" || ts.Set == "" {
			return fail("beginSet needs the tournament id and the set id")
		}
		gen, ok := t.RawGetString("gen").(lua.LNumber)
		if !ok || gen < 1 || float64(gen) != float64(int(gen)) {
			return fail("beginSet needs the set's gen, a whole number from 1")
		}
		ts.Gen = int(gen)
		var players [2]string
		if pt, ok := t.RawGetString("players").(*lua.LTable); ok {
			players[0] = lua.LVAsString(pt.RawGetInt(1))
			players[1] = lua.LVAsString(pt.RawGetInt(2))
		}
		if players[0] == "" || players[1] == "" || players[0] == players[1] {
			return fail("beginSet needs two players, a then b")
		}
		host := luaStringField(t, "host", "a")
		if host != "a" && host != "b" {
			return fail("host must be a or b")
		}
		local := lua.LVAsBool(t.RawGetString("local"))
		rules := RankedSetRules{
			BestOf:               int(lua.LVAsNumber(t.RawGetString("best_of"))),
			SwitchSides:          lua.LVAsBool(t.RawGetString("switch_sides")),
			WinnerKeepsSelection: lua.LVAsBool(t.RawGetString("winner_keeps")),
		}
		matchID := ""
		if !local {
			if sys.nakama == nil || sys.nakama.Session() == nil || sys.nakama.Session().UserID == "" {
				return fail("nakama is not connected")
			}
			if matchID = sys.nakama.CurrentMatchID(); matchID == "" {
				return fail("not in the set's session")
			}
			if me := sys.nakama.Session().UserID; me != players[0] && me != players[1] {
				return fail("this account does not play the set")
			}
			// The call's frozen rules: the host plays by them and the
			// guest checks it (netplay_rules.go).
			rules.FromServer = true
			if rt, ok := t.RawGetString("rules").(*lua.LTable); ok {
				rules.Match = netplayMatchRulesFromLua(rt)
			}
		}
		sys.rankedSet.BeginTournament(players, rules, ts, host == "b", local)
		sys.rankedSet.SetMatchID(matchID)
		log.Printf("Nakama tournament set %s: begun (best of %d, switch sides %v, winner keeps selection %v, host %s, local %v)",
			tournamentSetID(ts), sys.rankedSet.BestOf(), rules.SwitchSides, rules.WinnerKeepsSelection, host, local)
		l.Push(lua.LTrue)
		return 1
	}))

	// submitRankedSet() claims the winner of the ranked set just decided
	// (rankedSet().winner) with the server, once per set: the server rates
	// the set when both players' claims agree (nakama/README.md, Ranked
	// sets). Returns true and the set's id when it sends the claim, false
	// when the set is not decided or was claimed already, or the game is
	// not signed in. The claim goes at once, and again until the server's
	// answer is final (nakama_ranked_queue.go). Each answer emits
	// "ranked_result": payload {set_id, status, final, sends, and the
	// server's answer}, status settled, disputed, void, refused, open (the
	// other player's claim has not come), error (no answer: error says why)
	// or expired (a day old, no longer sent).
	//
	// For a tournament set (beginSet) it claims with the tournament
	// instead (ikemen_tournament_claim {id, set, gen, winner, scores}),
	// test AI or not, and returns true and "t:<id>:<set>:<gen>"; a local
	// set is never claimed. Each answer emits "tournament_result": {set_id,
	// id, set, gen, status, final, sends, answer}, status recorded,
	// disputed, superseded, waiting (not final), refused, error or expired.
	api.RawSetString("submitRankedSet", l.NewFunction(func(l *lua.LState) int {
		if sys.nakama == nil {
			l.Push(lua.LFalse)
			return 1
		}
		n := sys.nakama
		session := n.Session()
		if session == nil || session.UserID == "" {
			l.Push(lua.LFalse)
			return 1
		}
		// A tournament set is claimed with the tournament
		// (ikemen_tournament_claim), never as a ranked set. Test AI may
		// play it: the server allowed it at READY.
		if sys.rankedSet.IsTournament() {
			winner, scores, ok := sys.rankedSet.ClaimTournament()
			if !ok {
				l.Push(lua.LFalse)
				return 1
			}
			ts := sys.rankedSet.Tournament()
			setID := tournamentSetID(ts)
			log.Printf("Nakama tournament set %s: claiming %s %v", setID, winner, scores)
			tournamentClaims.add(rankedPendingClaim{
				SetID:      setID,
				MatchID:    ts.ID,
				Winner:     winner,
				UserID:     session.UserID,
				Server:     pendingServerOf(n),
				Kind:       rankedSetKindTournament,
				Tournament: &tournamentClaimInfo{ID: ts.ID, Set: ts.Set, Gen: ts.Gen, Winner: winner, Scores: scores},
			}, n)
			l.Push(lua.LTrue)
			l.Push(lua.LString(setID))
			return 2
		}
		// Never a ranked result with test AI (netplay_testai.go).
		if sys.testAIInSession() {
			log.Printf("Nakama ranked set: no claim, test AI is on")
			l.Push(lua.LFalse)
			return 1
		}
		winner, ok := sys.rankedSet.Claim()
		if !ok {
			l.Push(lua.LFalse)
			return 1
		}
		claim := NakamaRankedClaim{MatchID: sys.rankedSet.MatchID(), Set: sys.rankedSet.Number(), Winner: winner}
		if claim.MatchID == "" {
			claim.MatchID = n.CurrentMatchID()
		}
		if claim.Set < 1 {
			claim.Set = 1
		}
		setID := rankedSetID(claim.MatchID, claim.Set)
		log.Printf("Nakama ranked set %s: claiming %s", setID, claim.Winner)
		rankedClaims.add(rankedPendingClaim{
			SetID:   setID,
			MatchID: claim.MatchID,
			Set:     claim.Set,
			Winner:  claim.Winner,
			UserID:  session.UserID,
			Server:  pendingServerOf(n),
		}, n)
		l.Push(lua.LTrue)
		l.Push(lua.LString(setID))
		return 2
	}))

	// tournamentClaims() lists the tournament claims that wait for a final
	// answer: {set_id, id, set, gen, created (Unix time), sends, next
	// (seconds until sent again)}.
	api.RawSetString("tournamentClaims", l.NewFunction(func(l *lua.LState) int {
		t := l.NewTable()
		now := time.Now()
		for _, c := range tournamentClaims.pending() {
			e := l.NewTable()
			e.RawSetString("set_id", lua.LString(c.SetID))
			if c.Tournament != nil {
				e.RawSetString("id", lua.LString(c.Tournament.ID))
				e.RawSetString("set", lua.LString(c.Tournament.Set))
				e.RawSetString("gen", lua.LNumber(c.Tournament.Gen))
			}
			e.RawSetString("created", lua.LNumber(c.Created))
			e.RawSetString("sends", lua.LNumber(c.Sends))
			next := c.next.Sub(now).Seconds()
			if next < 0 {
				next = 0
			}
			e.RawSetString("next", lua.LNumber(next))
			t.Append(e)
		}
		l.Push(t)
		return 1
	}))

	// resumeTournamentClaims() reads the tournament claims an earlier run
	// left in save/tournament_claims.json (the first time) and sends every
	// claim now. online.lua calls it next to resumeRankedClaims.
	api.RawSetString("resumeTournamentClaims", l.NewFunction(func(l *lua.LState) int {
		tournamentClaims.resume()
		return 0
	}))

	// rankedClaims() lists the claims that wait for a final answer: {set_id,
	// match_id, set, created (Unix time), sends, next (seconds until sent
	// again)}.
	api.RawSetString("rankedClaims", l.NewFunction(func(l *lua.LState) int {
		t := l.NewTable()
		now := time.Now()
		for _, c := range rankedClaims.pending() {
			e := l.NewTable()
			e.RawSetString("set_id", lua.LString(c.SetID))
			e.RawSetString("match_id", lua.LString(c.MatchID))
			e.RawSetString("set", lua.LNumber(c.Set))
			e.RawSetString("created", lua.LNumber(c.Created))
			e.RawSetString("sends", lua.LNumber(c.Sends))
			next := c.next.Sub(now).Seconds()
			if next < 0 {
				next = 0
			}
			e.RawSetString("next", lua.LNumber(next))
			t.Append(e)
		}
		l.Push(t)
		return 1
	}))

	// resumeRankedClaims() reads the claims an earlier run of the game left
	// in save/ranked_pending.json (the first time) and sends every claim now.
	// online.lua calls it when the game starts.
	api.RawSetString("resumeRankedClaims", l.NewFunction(func(l *lua.LState) int {
		rankedClaims.resume()
		return 0
	}))

	api.RawSetString("rankedSetRecordMatch", l.NewFunction(func(l *lua.LState) int {
		// Test AI never plays a ranked set; a tournament set records its
		// games with it (the server allowed it at READY).
		if !sys.rankedSet.Active() || (!sys.rankedSet.IsTournament() && sys.testAIInSession()) {
			l.Push(lua.LBool(false))
			return 1
		}
		complete := sys.rankedSet.RecordMatch(int(numArg(l, 1)))
		l.Push(lua.LBool(complete))
		return 1
	}))

	api.RawSetString("rankedSetForfeit", l.NewFunction(func(l *lua.LState) int {
		if !sys.rankedSet.Active() {
			l.Push(lua.LBool(false))
			return 1
		}
		complete := sys.rankedSet.Forfeit(int(numArg(l, 1)) - 1)
		l.Push(lua.LBool(complete))
		return 1
	}))

	api.RawSetString("rankedSetStartNextSet", l.NewFunction(func(l *lua.LState) int {
		if sys.rankedSet.StartNextSet() {
			l.Push(lua.LTrue)
		} else {
			l.Push(lua.LFalse)
		}
		return 1
	}))

	api.RawSetString("rankedSetSelectionLocked", l.NewFunction(func(l *lua.LState) int {
		player := int(numArg(l, 1)) - 1
		token := optionalLuaString(l, 2, "")
		if player < 0 || player > 1 || token == "" {
			l.Push(lua.LBool(false))
			return 1
		}
		locked := sys.rankedSet.WinnerSelectionLocked(player) && sys.rankedSet.SelectionToken(player) != "" && sys.rankedSet.SelectionToken(player) == token
		l.Push(lua.LBool(locked))
		return 1
	}))

	api.RawSetString("currentMatch", l.NewFunction(func(l *lua.LState) int {
		if sys.nakama == nil {
			l.Push(lua.LString(""))
			return 1
		}
		l.Push(lua.LString(sys.nakama.CurrentMatchID()))
		return 1
	}))

	api.RawSetString("userId", l.NewFunction(func(l *lua.LState) int {
		if sys.nakama == nil || sys.nakama.Session() == nil {
			l.Push(lua.LString(""))
			return 1
		}
		l.Push(lua.LString(sys.nakama.Session().UserID))
		return 1
	}))

	api.RawSetString("username", l.NewFunction(func(l *lua.LState) int {
		if sys.nakama == nil || sys.nakama.Session() == nil {
			l.Push(lua.LString(""))
			return 1
		}
		l.Push(lua.LString(sys.nakama.Session().Username))
		return 1
	}))

	// localSide reports which physical side (1/2) this machine controls in the
	// current netplay session, or 0 outside netplay.
	api.RawSetString("localSide", l.NewFunction(func(l *lua.LState) int {
		side := 0
		switch {
		case sys.rollback.session != nil && sys.rollback.session.playerNo > 0:
			side = sys.rollback.session.playerNo
		case sys.netConnection != nil:
			side = 2
			if sys.netConnection.host {
				side = 1
			}
		case sys.rollback.netConnection != nil:
			side = 2
			if sys.rollback.netConnection.host {
				side = 1
			}
		}
		l.Push(lua.LNumber(side))
		return 1
	}))

	// inRollback is true while GGPO re-simulates frames; UI code with side
	// effects (network sends, menu state) must not run during re-simulation.
	api.RawSetString("inRollback", l.NewFunction(func(l *lua.LState) int {
		l.Push(lua.LBool(sys.inRollback()))
		return 1
	}))

	// The ready bit (IB_READY, src/input.go): between fights, a netplay
	// session's menus run in step on the input bits both games send each
	// frame, and a screen that waits for both games (the screen after a
	// ranked set, online.lua) cannot end on what one game alone knows. Each
	// game raises its ready bit instead, and both leave the screen on the
	// first frame both bits are up: both games read the same bits for the
	// same frames.
	//
	// setReady(ready) raises (true) or lowers (false) this game's ready bit
	// in the frames it sends from now on. synchronize() lowers it.
	api.RawSetString("setReady", l.NewFunction(func(l *lua.LState) int {
		if sys.netConnection != nil {
			sys.netConnection.SetReady(boolArg(l, 1))
		}
		return 0
	}))

	// ready([player]) is whether the ready bit is up in the frame the menus
	// run on now: for both games of the session without player, or for the
	// inputs read as player's (1, 2, as getInput numbers them). It reads the
	// bits of the session, or of the session's replay being played (which
	// recorded them). false outside a session.
	api.RawSetString("ready", l.NewFunction(func(l *lua.LState) int {
		player := optionalLuaInt(l, 1, 0)
		switch {
		case sys.replayFile != nil:
			l.Push(lua.LBool(sys.replayFile.Ready(player)))
		case sys.netConnection != nil:
			l.Push(lua.LBool(sys.netConnection.Ready(player)))
		default:
			l.Push(lua.LFalse)
		}
		return 1
	}))

	// endNetPlay() ends the netplay session as Esc in its menus does: its
	// screens close (esc() turns true) and the script that opened it calls
	// exitNetPlay() as after any session; the other game sees it end.
	// start.lua calls it when the players chose Exit or Forfeit after a
	// match, on the same frame in both games.
	api.RawSetString("endNetPlay", l.NewFunction(func(l *lua.LState) int {
		if sys.netConnection != nil {
			sys.netConnection.end()
		}
		return 0
	}))

	// sessionFrame() returns the number of the session's frame the menus run
	// on now (-1 without a running session, or while a replay plays) and
	// whether the menus advance in step with the other game: true while the
	// session runs (or its replay plays), false once the other player has
	// left it, or it has ended. Each refresh() of a running session is one
	// frame of both games.
	api.RawSetString("sessionFrame", l.NewFunction(func(l *lua.LState) int {
		switch {
		case sys.replayFile != nil:
			l.Push(lua.LNumber(-1))
			l.Push(lua.LTrue)
		case sys.netConnection != nil && sys.netConnection.Running():
			l.Push(lua.LNumber(sys.netConnection.time))
			l.Push(lua.LTrue)
		default:
			l.Push(lua.LNumber(-1))
			l.Push(lua.LFalse)
		}
		return 2
	}))

	api.RawSetString("rematchChoice", l.NewFunction(func(l *lua.LState) int {
		if sys.nakama == nil {
			l.RaiseError("nakama is not connected")
		}
		action := strings.ToLower(strings.TrimSpace(strArg(l, 1)))
		if action != "rematch" && action != "select" && action != "exit" && action != "forfeit" && action != "new_set" {
			l.RaiseError("nakama.rematchChoice action must be rematch, select, exit, forfeit, or new_set")
		}
		body := map[string]any{
			"version": 1,
			"action":  action,
		}
		if round := optionalLuaInt(l, 3, 0); round > 0 {
			body["round"] = round
		}
		if l.GetTop() >= 2 && l.Get(2) != lua.LNil {
			body["snapshot"] = luaRematchValueToAny(l.Get(2))
		}
		if l.GetTop() >= 4 && l.Get(4) != lua.LNil {
			body["set_final"] = l.Get(4) == lua.LTrue
		}
		// The prompt ran out without a decision (the server may turn it
		// into a forfeit in a ranked set).
		if l.GetTop() >= 5 && l.Get(5) == lua.LTrue {
			body["timeout"] = true
		}
		data, err := json.Marshal(body)
		if err != nil {
			l.RaiseError("encode rematch choice: %v", err)
		}
		if err := sys.nakama.SendMatchData(nakamaRematchChoiceOp, data, true); err != nil {
			l.RaiseError(err.Error())
		}
		return 0
	}))

	api.RawSetString("sendMatchData", l.NewFunction(func(l *lua.LState) int {
		if sys.nakama == nil {
			l.RaiseError("nakama is not connected")
		}
		op := uint32(numArg(l, 1))
		data := []byte(strArg(l, 2))
		reliable := optionalLuaBool(l, 3, false)
		if err := sys.nakama.SendMatchData(op, data, reliable); err != nil {
			l.RaiseError(err.Error())
		}
		return 0
	}))

	api.RawSetString("sendMatchDataBase64", l.NewFunction(func(l *lua.LState) int {
		if sys.nakama == nil {
			l.RaiseError("nakama is not connected")
		}
		op := uint32(numArg(l, 1))
		encoded := strArg(l, 2)
		data, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil {
			l.RaiseError("invalid base64 match data: %v", err)
		}
		reliable := optionalLuaBool(l, 3, false)
		if err := sys.nakama.SendMatchData(op, data, reliable); err != nil {
			l.RaiseError(err.Error())
		}
		return 0
	}))

	api.RawSetString("joinChat", l.NewFunction(func(l *lua.LState) int {
		if sys.nakama == nil {
			l.RaiseError("nakama is not connected")
		}
		target := strArg(l, 1)
		channelType := optionalLuaInt(l, 2, 1)
		persistence := optionalLuaBool(l, 3, true)
		hidden := optionalLuaBool(l, 4, false)
		if err := sys.nakama.JoinChat(target, channelType, persistence, hidden); err != nil {
			l.RaiseError(err.Error())
		}
		return 0
	}))

	api.RawSetString("sendChat", l.NewFunction(func(l *lua.LState) int {
		if sys.nakama == nil {
			l.RaiseError("nakama is not connected")
		}
		channelID := strArg(l, 1)
		message := strArg(l, 2)
		if err := sys.nakama.SendChat(channelID, map[string]string{"message": message}); err != nil {
			l.RaiseError(err.Error())
		}
		return 0
	}))

	api.RawSetString("listLobbies", l.NewFunction(func(l *lua.LState) int {
		if sys.nakama == nil {
			l.RaiseError("nakama is not connected")
		}
		// Default to lobbies only: matchmade 1v1 sessions are authoritative matches too.
		query := optionalLuaString(l, 1, "+label.kind:ikemen-lobby")
		label := optionalLuaString(l, 2, "")
		minSize := optionalLuaInt(l, 3, 1)
		maxSize := optionalLuaInt(l, 4, 8)
		limit := optionalLuaInt(l, 5, 100)
		n := sys.nakama
		SafeGo(func() {
			matches, err := n.ListMatches(context.Background(), true, query, label, minSize, maxSize, limit)
			// Each match gets label_data, its label decoded, so Lua needs no JSON parser.
			decodeLobbyLabels(matches)
			n.emit(NakamaEvent{Type: "lobby_list", Payload: matches, Raw: map[string]json.RawMessage{}, Error: err})
		})
		return 0
	}))

	api.RawSetString("createLobby", l.NewFunction(func(l *lua.LState) int {
		if sys.nakama == nil {
			l.RaiseError("nakama is not connected")
		}
		cfg := NakamaLobbyConfig{
			Game:       sys.nakama.cfg.Game,
			GameBuild:  sys.nakama.cfg.GameBuild,
			Format:     "queue",
			MaxPlayers: 8,
			MaxGames:   3,
			Rules:      map[string]any{},
		}
		if l.GetTop() >= 1 && l.Get(1) != lua.LNil {
			t := tableArg(l, 1)
			cfg.Name = luaStringField(t, "name", "")
			cfg.Game = luaStringField(t, "game", cfg.Game)
			cfg.GameBuild = luaStringField(t, "build", cfg.GameBuild)
			cfg.Format = luaStringField(t, "format", cfg.Format)
			cfg.MaxPlayers = luaIntField(t, "max_players", cfg.MaxPlayers)
			cfg.MaxGames = luaIntField(t, "max_games", cfg.MaxGames)
			if rules := t.RawGetString("rules"); rules != lua.LNil {
				cfg.Rules = luaTableToAny(rules)
			}
			if settings := t.RawGetString("settings"); settings != lua.LNil {
				cfg.Settings = luaTableToAny(settings)
			}
		}
		n := sys.nakama
		SafeGo(func() {
			id, code, err := n.CreateLobbyWithCode(context.Background(), cfg)
			n.emit(NakamaEvent{Type: "lobby_created", MatchID: id, Payload: map[string]any{"match_id": id, "code": code}, Error: err})
		})
		return 0
	}))

	// findLobby(code): resolves a room ID. Emits "lobby_found" with match_id
	// (or error). Joining a private lobby also needs the code:
	// nakama.joinMatch(match_id, nil, {code = code}).
	api.RawSetString("findLobby", l.NewFunction(func(l *lua.LState) int {
		if sys.nakama == nil {
			l.RaiseError("nakama is not connected")
		}
		code := strArg(l, 1)
		n := sys.nakama
		SafeGo(func() {
			id, err := n.FindLobby(context.Background(), code)
			n.emit(NakamaEvent{Type: "lobby_found", MatchID: id, Payload: map[string]any{"match_id": id, "code": code}, Error: err})
		})
		return 0
	}))

	// lobbyState([version]) returns the latest state of the joined lobby and
	// its version. With the version from a previous call it returns nil and
	// the same version while nothing has changed.
	api.RawSetString("lobbyState", l.NewFunction(func(l *lua.LState) int {
		if sys.nakama == nil {
			l.Push(lua.LNil)
			l.Push(lua.LNumber(0))
			return 2
		}
		state, version, ok := sys.nakama.LobbyState()
		since := int64(optionalLuaInt(l, 1, -1))
		if !ok || version == since {
			l.Push(lua.LNil)
		} else {
			l.Push(toLValue(l, state))
		}
		l.Push(lua.LNumber(version))
		return 2
	}))

	// lobbyEvents() returns and clears the queued lobby events (chat,
	// notices, errors, kicked), oldest first.
	api.RawSetString("lobbyEvents", l.NewFunction(func(l *lua.LState) int {
		t := l.NewTable()
		if sys.nakama != nil {
			for _, ev := range sys.nakama.LobbyEvents() {
				t.Append(toLValue(l, ev))
			}
		}
		l.Push(t)
		return 1
	}))

	// lobbySend(kind[, fields]) sends a lobby command: ready, chat, member,
	// settings, start, kick, host, pair_failed, no_contest.
	api.RawSetString("lobbySend", l.NewFunction(func(l *lua.LState) int {
		if sys.nakama == nil {
			l.RaiseError("nakama is not connected")
		}
		kind := strArg(l, 1)
		fields := map[string]any{}
		if l.GetTop() >= 2 && l.Get(2) != lua.LNil {
			fields = luaTableToAny(l.Get(2))
		}
		if err := sys.nakama.SendLobbyCommand(kind, fields); err != nil {
			l.RaiseError("%s", err.Error())
		}
		return 0
	}))

	// ping() measures the server round trip; status().rtt_ms has the result.
	api.RawSetString("ping", l.NewFunction(func(l *lua.LState) int {
		if sys.nakama != nil {
			_ = sys.nakama.Ping()
		}
		return 0
	}))

	api.RawSetString("getRating", l.NewFunction(func(l *lua.LState) int {
		if sys.nakama == nil {
			l.RaiseError("nakama is not connected")
		}
		game := optionalLuaString(l, 1, sys.nakama.cfg.Game)
		n := sys.nakama
		SafeGo(func() {
			body, err := n.GetRating(context.Background(), game)
			n.emit(NakamaEvent{Type: "rating", Payload: rpcAnswer(body), Error: err})
		})
		return 0
	}))

	// getLeaderboard([limit[, cursor[, game]]]) asks for a page of the game's
	// leaderboard (ikemen_leaderboard); the "leaderboard" event brings it:
	// payload {label, records, cursor, mine}, or error.
	api.RawSetString("getLeaderboard", l.NewFunction(func(l *lua.LState) int {
		if sys.nakama == nil {
			l.RaiseError("nakama is not connected")
		}
		n := sys.nakama
		req := n.leaderboardRequest(optionalLuaString(l, 3, ""), optionalLuaInt(l, 1, 10), optionalLuaString(l, 2, ""))
		SafeGo(func() {
			body, err := n.GetLeaderboard(context.Background(), req.Game, req.Limit, req.Cursor)
			n.emit(NakamaEvent{Type: "leaderboard", Payload: rpcAnswer(body), Error: err})
		})
		return 0
	}))

	// getRankingInfo([game]) asks how ranking works in the game
	// (ikemen_ranking_info); the "ranking_info" event brings it: payload
	// {system, system_name, label, placement, levels, tiers, titles,
	// matching}, or error (an older server has no such RPC).
	api.RawSetString("getRankingInfo", l.NewFunction(func(l *lua.LState) int {
		if sys.nakama == nil {
			l.RaiseError("nakama is not connected")
		}
		game := optionalLuaString(l, 1, sys.nakama.cfg.Game)
		n := sys.nakama
		SafeGo(func() {
			body, err := n.GetRankingInfo(context.Background(), game)
			n.emit(NakamaEvent{Type: "ranking_info", Payload: rpcAnswer(body), Error: err})
		})
		return 0
	}))

	// checkTestAI() asks the server whether this account may use test AI
	// (ikemen_test_ai, netplay_testai.go); the "test_ai" event brings the
	// answer: payload {enabled, allowed, user_id, max_level}, or error (a
	// server whose modules predate test AI has no such RPC).
	api.RawSetString("checkTestAI", l.NewFunction(func(l *lua.LState) int {
		if sys.nakama == nil {
			l.RaiseError("nakama is not connected")
		}
		n := sys.nakama
		SafeGo(func() {
			body, err := n.CheckTestAI(context.Background())
			n.emit(NakamaEvent{Type: "test_ai", Payload: rpcAnswer(body), Error: err})
		})
		return 0
	}))

	// rpc(id, payload[, tag]) calls one of the server's tournament RPCs
	// (ikemen_tournament_*, nakama/README.md, Tournaments) with payload (a
	// table, sent as JSON: lists stay lists, so scores = {2, 1} arrives as
	// [2, 1]); the "rpc" event brings the answer: payload {id, tag, answer,
	// code} (code: the server's error code, 0 on success), and error when
	// the call failed. Returns true, or false and why the call was not made:
	// only tournament RPCs can be called this way, and only while connected.
	api.RawSetString("rpc", l.NewFunction(func(l *lua.LState) int {
		id := strArg(l, 1)
		if !nakamaRPCAllowed(id) {
			l.Push(lua.LFalse)
			l.Push(lua.LString("nakama.rpc only calls ikemen_tournament_* RPCs"))
			return 2
		}
		payload, err := nakamaRPCPayload(l.Get(2))
		if err != nil {
			l.Push(lua.LFalse)
			l.Push(lua.LString(err.Error()))
			return 2
		}
		if sys.nakama == nil || !sys.nakama.IsConnected() {
			l.Push(lua.LFalse)
			l.Push(lua.LString("nakama is not connected"))
			return 2
		}
		tag := optionalLuaString(l, 3, "")
		n := sys.nakama
		SafeGo(func() {
			body, err := n.CallRPC(context.Background(), id, payload)
			n.emit(NakamaEvent{Type: "rpc", Payload: nakamaRPCEventPayload(id, tag, body, err), Error: err})
		})
		l.Push(lua.LTrue)
		return 1
	}))

	api.RawSetString("submitResult", l.NewFunction(func(l *lua.LState) int {
		if sys.nakama == nil {
			l.RaiseError("nakama is not connected")
		}
		req := NakamaResultRequest{
			MatchID:    strArg(l, 1),
			OpponentID: strArg(l, 2),
			Game:       optionalLuaString(l, 3, sys.nakama.cfg.Game),
			Result:     int(numArg(l, 4)),
			ReplayHash: optionalLuaString(l, 5, ""),
		}
		if req.Result != 0 && req.Result != 1 {
			l.RaiseError("nakama.submitResult result must be 0 or 1")
		}
		n := sys.nakama
		SafeGo(func() {
			body, err := n.SubmitResult(context.Background(), req)
			n.emit(NakamaEvent{Type: "result", Payload: rpcAnswer(body), Error: err})
		})
		return 0
	}))

	api.RawSetString("reportLobbyResult", l.NewFunction(func(l *lua.LState) int {
		if sys.nakama == nil {
			l.RaiseError("nakama is not connected")
		}
		winner := strArg(l, 1)
		loser := strArg(l, 2)
		var err error
		if l.GetTop() >= 3 && l.Get(3) != lua.LNil {
			// The pairing's seq from lobby state: a late report cannot land on a newer pairing.
			err = sys.nakama.ReportLobbyResultSeq(winner, loser, int64(numArg(l, 3)))
		} else {
			err = sys.nakama.ReportLobbyResult(winner, loser)
		}
		if err != nil {
			l.RaiseError("%s", err.Error())
		}
		return 0
	}))

	l.SetGlobal("nakama", api)
}

// nakamaServerListInit adds the server list functions to the nakama table
// (nakama_serverlist.go, spec §2.3):
//
//	serverList() -> {state, auto, auto_allowed, auto_available, pick_due, selected,
//	    selected_name, default, title, sticky, better, better_name, list_seq,
//	    stale, updated, disabled, notice, notice_id, flag_server, servers = {{id,
//	    name, region, region_label, operator, ping_ms, source, selected,
//	    official, host, port}, ...}}
//	refreshServers(ping[, {force = bool, delay_ms = n}])  async; "servers" events
//	selectServer(id)     id or "auto"; true, or false and the error
//	setAutoAllowed(bool) the answer to the first-run notice
//	serverReady() -> bool false only while an automatic pick runs
//	addServer({name, address, ssl, server_key}) -> id, or nil and the error
//	removeServer(id) -> true, or nil and the error (added servers only)
//
// Without a profiles file the functions answer as for a game with one
// server: nothing to choose.
func nakamaServerListInit(l *lua.LState, api *lua.LTable, callbacks *nakamaLuaHandlers) {
	serverDirNotify = func() {
		ev := NakamaEvent{Type: "servers"}
		select {
		case sys.mainThreadTask <- func() { nakamaDispatchLuaEvent(l, callbacks, ev) }:
		default:
		}
	}
	dir := func() *serverDirectory {
		d, err := serverDirectoryFor(nakamaProfilesPath())
		if err != nil {
			return nil
		}
		return d
	}
	api.RawSetString("serverList", l.NewFunction(func(l *lua.LState) int {
		var v serverListView
		if d := dir(); d != nil {
			v = d.view()
		} else {
			v.State = "idle"
		}
		l.Push(serverListLuaTable(l, v))
		return 1
	}))
	api.RawSetString("refreshServers", l.NewFunction(func(l *lua.LState) int {
		ping := optionalLuaBool(l, 1, false)
		force, delay := false, 0
		if t, ok := l.Get(2).(*lua.LTable); ok {
			force = luaBoolField(t, "force", false)
			delay = luaIntField(t, "delay_ms", 0)
		}
		if d := dir(); d != nil {
			d.startRefresh(true, ping, force, time.Duration(max(0, delay))*time.Millisecond)
		}
		return 0
	}))
	api.RawSetString("selectServer", l.NewFunction(func(l *lua.LState) int {
		id := strings.TrimSpace(optionalLuaString(l, 1, ""))
		d := dir()
		if d == nil {
			l.Push(lua.LFalse)
			l.Push(lua.LString("no server profiles"))
			return 2
		}
		if err := d.selectServer(id); err != nil {
			l.Push(lua.LFalse)
			l.Push(lua.LString(err.Error()))
			return 2
		}
		// A connection to another server than the one now chosen ends: the
		// next nakama.connect() uses the new one. Another region of the same
		// server (the same host and port: the same account) keeps the
		// connection and takes the new region.
		if sys.nakama != nil && sys.nakama.IsConnected() {
			p, err := d.chosen()
			cfg := p.clientConfig()
			host, port := sys.nakama.hostPort()
			if err != nil || id == serverModeAuto || !strings.EqualFold(cfg.Host, host) || cfg.Port != port {
				sys.nakama.Disconnect()
			} else {
				sys.nakama.SetRegion(cfg.Region, cfg.RegionLabel)
			}
		}
		l.Push(lua.LTrue)
		return 1
	}))
	api.RawSetString("setAutoAllowed", l.NewFunction(func(l *lua.LState) int {
		if d := dir(); d != nil {
			d.setAutoAllowed(lua.LVAsBool(l.Get(1)))
		}
		return 0
	}))
	api.RawSetString("serverReady", l.NewFunction(func(l *lua.LState) int {
		ready := true
		if d := dir(); d != nil {
			ready = d.ready()
		}
		l.Push(lua.LBool(ready))
		return 1
	}))
	// Servers the player adds (nakama_serveradded.go).
	api.RawSetString("addServer", l.NewFunction(func(l *lua.LState) int {
		t, ok := l.Get(1).(*lua.LTable)
		d := dir()
		switch {
		case !ok:
			l.Push(lua.LNil)
			l.Push(lua.LString("addServer takes a table"))
			return 2
		case d == nil:
			l.Push(lua.LNil)
			l.Push(lua.LString("no server profiles"))
			return 2
		}
		var ssl *bool
		if v, ok := t.RawGetString("ssl").(lua.LBool); ok {
			b := bool(v)
			ssl = &b
		}
		id, err := d.addServer(luaStringField(t, "name", ""), luaStringField(t, "address", ""), ssl, luaStringField(t, "server_key", ""))
		if err != nil {
			l.Push(lua.LNil)
			l.Push(lua.LString(err.Error()))
			return 2
		}
		l.Push(lua.LString(id))
		return 1
	}))
	api.RawSetString("removeServer", l.NewFunction(func(l *lua.LState) int {
		id := strings.TrimSpace(optionalLuaString(l, 1, ""))
		d := dir()
		if d == nil {
			l.Push(lua.LNil)
			l.Push(lua.LString("no server profiles"))
			return 2
		}
		p, err := d.removeServer(id)
		if err != nil {
			l.Push(lua.LNil)
			l.Push(lua.LString(err.Error()))
			return 2
		}
		// A connection to the removed server ends.
		if sys.nakama != nil && sys.nakama.IsConnected() && strings.EqualFold(p.Host, sys.nakama.cfg.Host) && p.Port == sys.nakama.cfg.Port {
			sys.nakama.Disconnect()
		}
		l.Push(lua.LTrue)
		return 1
	}))
}

// serverListLuaTable is nakama.serverList()'s table for v.
func serverListLuaTable(l *lua.LState, v serverListView) *lua.LTable {
	t := l.NewTable()
	t.RawSetString("state", lua.LString(v.State))
	t.RawSetString("auto", lua.LBool(v.Auto))
	if v.AutoAllowed != nil {
		t.RawSetString("auto_allowed", lua.LBool(*v.AutoAllowed))
	}
	t.RawSetString("auto_available", lua.LBool(v.AutoAvailable))
	t.RawSetString("pick_due", lua.LBool(v.PickDue))
	t.RawSetString("selected", lua.LString(v.Selected))
	t.RawSetString("selected_name", lua.LString(v.SelectedName))
	t.RawSetString("default", lua.LString(v.Default))
	t.RawSetString("title", lua.LString(v.Title))
	t.RawSetString("sticky", lua.LBool(v.Sticky))
	if v.Better != "" {
		t.RawSetString("better", lua.LString(v.Better))
		t.RawSetString("better_name", lua.LString(v.BetterName))
	}
	if v.ListSeq != 0 {
		t.RawSetString("list_seq", lua.LNumber(v.ListSeq))
		t.RawSetString("updated", lua.LString(v.Updated))
	}
	t.RawSetString("stale", lua.LBool(v.Stale))
	t.RawSetString("disabled", lua.LBool(v.Disabled))
	if v.Notice != "" {
		t.RawSetString("notice", lua.LString(v.Notice))
	}
	t.RawSetString("notice_id", lua.LNumber(v.NoticeID))
	if v.FlagServer != "" {
		t.RawSetString("flag_server", lua.LString(v.FlagServer))
	}
	// groups: how many distinct servers the rows are (the region rows of
	// one server are one).
	t.RawSetString("groups", lua.LNumber(v.Groups))
	servers := l.NewTable()
	for _, s := range v.Servers {
		e := l.NewTable()
		e.RawSetString("id", lua.LString(s.ID))
		e.RawSetString("name", lua.LString(s.Name))
		e.RawSetString("region", lua.LString(s.Region))
		e.RawSetString("region_label", lua.LString(s.RegionLabel))
		e.RawSetString("operator", lua.LString(s.Operator))
		e.RawSetString("ping_ms", lua.LNumber(s.PingMs))
		e.RawSetString("source", lua.LString(s.Source))
		e.RawSetString("selected", lua.LBool(s.Selected))
		e.RawSetString("official", lua.LBool(s.Official))
		// same_account: another region row of the selected server.
		e.RawSetString("same_account", lua.LBool(s.SameAccount))
		// room: a friend's room, listed until the player leaves it.
		if s.Room {
			e.RawSetString("room", lua.LTrue)
		}
		if s.Host != "" {
			e.RawSetString("host", lua.LString(s.Host))
			e.RawSetString("port", lua.LNumber(s.Port))
		}
		servers.Append(e)
	}
	t.RawSetString("servers", servers)
	return t
}

// rpcAnswer is an RPC's JSON answer as an event payload (a Lua table), or
// nil when there is none.
func rpcAnswer(body []byte) any {
	var v any
	if len(body) == 0 || json.Unmarshal(body, &v) != nil {
		return nil
	}
	return v
}

// nakamaRPCPrefix is the only RPC id prefix scripts may call with
// nakama.rpc: the tournament RPCs.
const nakamaRPCPrefix = "ikemen_tournament_"

// nakamaRPCAllowed reports whether a script may call RPC id: a tournament
// RPC, named with lowercase letters, digits and underscores only, so that
// the id cannot reach another path of the server's API.
func nakamaRPCAllowed(id string) bool {
	if !strings.HasPrefix(id, nakamaRPCPrefix) || len(id) == len(nakamaRPCPrefix) {
		return false
	}
	for _, r := range id {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '_' {
			return false
		}
	}
	return true
}

// nakamaRPCPayload is a script's RPC payload as JSON values: a table, with
// lists kept as lists (luaToJsonValue, so that scores = {2, 1} is not lost
// as luaTableToAny would lose it). The payload itself must be an object: a
// list is refused, and an empty table is the empty object.
func nakamaRPCPayload(v lua.LValue) (any, error) {
	t, ok := v.(*lua.LTable)
	if !ok {
		return nil, fmt.Errorf("nakama.rpc payload must be a table")
	}
	out, err := luaToJsonValue(t, nil)
	if err != nil {
		return nil, err
	}
	switch x := out.(type) {
	case map[string]any:
		return x, nil
	case []any:
		if len(x) == 0 {
			return map[string]any{}, nil
		}
	}
	return nil, fmt.Errorf("nakama.rpc payload must be an object, not a list")
}

// nakamaRPCEventPayload is the "rpc" event's payload: {id, tag, answer,
// code}. answer is the RPC's JSON answer (left out when there is none),
// code the server's error code (0 when the call succeeded, or failed
// without one).
func nakamaRPCEventPayload(id, tag string, body []byte, err error) map[string]any {
	out := map[string]any{"id": id, "tag": tag, "code": int64(0)}
	if err == nil {
		if answer := rpcAnswer(body); answer != nil {
			out["answer"] = answer
		}
	} else {
		out["code"] = int64(nakamaRPCErrorCode(err))
	}
	return out
}

// rankedSetID is the id of a ranked session's set (as ikemen_ranked.lua's
// set_id): the session's match id for its first set, "<match id>#<n>" for
// its n-th.
func rankedSetID(matchID string, set int) string {
	if strings.Contains(matchID, "#") || set <= 1 {
		return matchID
	}
	return matchID + "#" + strconv.Itoa(set)
}

func optionalLuaString(l *lua.LState, index int, fallback string) string {
	if index < 1 || index > l.GetTop() || l.Get(index) == lua.LNil {
		return fallback
	}
	return l.ToString(index)
}

func optionalLuaInt(l *lua.LState, index, fallback int) int {
	if index < 1 || index > l.GetTop() || l.Get(index) == lua.LNil {
		return fallback
	}
	if n, ok := l.Get(index).(lua.LNumber); ok {
		return int(n)
	}
	return fallback
}

func optionalLuaBool(l *lua.LState, index int, fallback bool) bool {
	if index < 1 || index > l.GetTop() || l.Get(index) == lua.LNil {
		return fallback
	}
	return l.ToBool(index)
}

func luaStringField(t *lua.LTable, key, fallback string) string {
	v := t.RawGetString(key)
	if v == lua.LNil {
		return fallback
	}
	return v.String()
}

func luaRematchTableToAny(value *lua.LTable) any {
	if value == nil {
		return nil
	}
	numeric := map[int]any{}
	stringsMap := map[string]any{}
	maxIndex := 0
	hasNonPositiveNumeric := false
	value.ForEach(func(key, val lua.LValue) {
		switch key := key.(type) {
		case lua.LNumber:
			i := int(key)
			if lua.LNumber(i) != key || i < 1 {
				hasNonPositiveNumeric = true
				return
			}
			numeric[i] = luaRematchValueToAny(val)
			if i > maxIndex {
				maxIndex = i
			}
		case lua.LString:
			stringsMap[string(key)] = luaRematchValueToAny(val)
		}
	})
	if len(stringsMap) == 0 && !hasNonPositiveNumeric && maxIndex > 0 && len(numeric) == maxIndex {
		arr := make([]any, maxIndex)
		for i := 1; i <= maxIndex; i++ {
			arr[i-1] = numeric[i]
		}
		return arr
	}
	for i, v := range numeric {
		stringsMap[strconv.Itoa(i)] = v
	}
	return stringsMap
}

func luaRematchValueToAny(value lua.LValue) any {
	switch value.Type() {
	case lua.LTString:
		return value.String()
	case lua.LTNumber:
		if n, ok := value.(lua.LNumber); ok {
			return float64(n)
		}
		return float64(0)
	case lua.LTBool:
		if b, ok := value.(lua.LBool); ok {
			return bool(b)
		}
		return false
	case lua.LTTable:
		return luaRematchTableToAny(value.(*lua.LTable))
	default:
		return value.String()
	}
}

func luaIntField(t *lua.LTable, key string, fallback int) int {
	v := t.RawGetString(key)
	if n, ok := v.(lua.LNumber); ok {
		return int(n)
	}
	return fallback
}

func luaBoolField(t *lua.LTable, key string, fallback bool) bool {
	v := t.RawGetString(key)
	if v == lua.LNil {
		return fallback
	}
	if b, ok := v.(lua.LBool); ok {
		return bool(b)
	}
	return fallback
}

func luaTableToAny(value lua.LValue) map[string]any {
	t, ok := value.(*lua.LTable)
	if !ok {
		return map[string]any{}
	}
	out := map[string]any{}
	t.ForEach(func(key, value lua.LValue) {
		if key.Type() != lua.LTString {
			return
		}
		out[key.String()] = luaValueToAny(value)
	})
	return out
}

func luaValueToAny(value lua.LValue) any {
	switch value.Type() {
	case lua.LTString:
		return value.String()
	case lua.LTNumber:
		if n, ok := value.(lua.LNumber); ok {
			return float64(n)
		}
		return float64(0)
	case lua.LTBool:
		if b, ok := value.(lua.LBool); ok {
			return bool(b)
		}
		return false
	case lua.LTTable:
		return luaTableToAny(value)
	default:
		return value.String()
	}
}

func nakamaDispatchLua(l *lua.LState, callbacks *nakamaLuaHandlers, ev NakamaEvent) {
	// Matchmaker results are immediately joined into the Nakama relay match. The
	// relay is only the rendezvous/signalling/replay channel; GGPO gameplay remains
	// separate and will use the P2P transport once that layer is attached.
	if ev.Type == "matchmaker_matched" && ev.Matchmaker != nil && sys.nakama != nil {
		// The matched ticket contains the negotiated rules; capture them before joining.
		if len(ev.Matchmaker.Users) >= 2 {
			var players [2]string
			players[0] = ev.Matchmaker.Users[0].Presence.UserID
			players[1] = ev.Matchmaker.Users[1].Presence.UserID
			// A ranked pair whose tickets differ plays an unranked session.
			// Both games read the rules from the first ticket, which the
			// server wrote them into (netplay_rules.go).
			if ev.Matchmaker.SessionMode() == "ranked" {
				rules := rankedRulesFromProperties(ev.Matchmaker.Users[0].Properties)
				if rules.FromServer {
					log.Printf("Nakama ranked set: the server's rules: best of %d, switch sides %v, winner keeps selection %v, %s",
						rules.BestOf, rules.SwitchSides, rules.WinnerKeepsSelection, rules.Match)
				}
				sys.rankedSet.Begin(players, rules)
				sys.rankedSet.SetMatchID(ev.Matchmaker.MatchID)
			} else {
				sys.rankedSet.Reset()
			}
		}
		if err := sys.nakama.JoinMatch(ev.Matchmaker.MatchID, ev.Matchmaker.Token); err != nil {
			nakamaDispatchLuaEvent(l, callbacks, NakamaEvent{Type: "error", Error: err})
		}
	}
	if ev.Type == "match_joined" && sys.rollback.session != nil && sys.nakama != nil {
		sys.rollback.session.replayStream.SetSink(&nakamaReplaySink{client: sys.nakama})
	}
	if ev.Type == "match_data" && ev.MatchData != nil && uint32(ev.MatchData.OpCode) == nakamaSignalOp {
		// The signal was already applied by the network goroutine (NakamaClient.deliverSignal).
		nakamaDispatchLuaEvent(l, callbacks, NakamaEvent{Type: "p2p_signal", MatchID: ev.MatchID, MatchData: ev.MatchData})
	}
	nakamaDispatchLuaEvent(l, callbacks, ev)
}

func nakamaDispatchLuaEvent(l *lua.LState, callbacks *nakamaLuaHandlers, ev NakamaEvent) {
	fns := callbacks.forEvent(ev.Type)
	if len(fns) == 0 {
		return
	}
	args := []lua.LValue{lua.LString(ev.Type)}
	t := l.NewTable()
	t.RawSetString("type", lua.LString(ev.Type))
	if ev.Ticket != "" {
		t.RawSetString("ticket", lua.LString(ev.Ticket))
	}
	if ev.MatchID != "" {
		t.RawSetString("match_id", lua.LString(ev.MatchID))
	}
	if ev.MatchToken != "" {
		t.RawSetString("token", lua.LString(ev.MatchToken))
	}
	if ev.ChannelID != "" {
		t.RawSetString("channel_id", lua.LString(ev.ChannelID))
	}
	if ev.Error != nil {
		t.RawSetString("error", lua.LString(ev.Error.Error()))
	}
	if ev.Matchmaker != nil {
		t.RawSetString("matchmaker", toLValue(l, ev.Matchmaker))
	}
	if ev.MatchData != nil {
		t.RawSetString("match_data", toLValue(l, ev.MatchData))
	}
	if ev.ChannelMessage != nil {
		t.RawSetString("chat", toLValue(l, ev.ChannelMessage))
	}
	if ev.Payload != nil {
		t.RawSetString("payload", toLValue(l, ev.Payload))
	}
	args = append(args, t)
	for _, fn := range fns {
		if err := l.CallByParam(lua.P{Fn: fn, NRet: 0, Protect: true}, args...); err != nil {
			log.Printf("Nakama Lua event handler %q failed: %v", ev.Type, err)
		}
	}
}
