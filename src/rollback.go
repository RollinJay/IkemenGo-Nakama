package main

import (
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"log"
	"math"
	"net"
	"os"
	"strings"
	"time"

	ggpo "github.com/ikemen-engine/ggpo"
	"github.com/ikemen-engine/ggpo/transport"
)

type RollbackSystem struct {
	session          *RollbackSession
	netConnection    *NetConnection
	ggpoInputs       []InputBits
	ggpoAnalogInputs [][6]int8
	// syncTestInput reads the players' controllers in the offline sync
	// test, which has no netConnection.
	syncTestInput [2]InputReader
}

type RollbackProperties struct {
	Port                  int  `ini:"Port"`
	FrameDelay            int  `ini:"FrameDelay" sync:"host"`
	DisconnectNotifyStart int  `ini:"DisconnectNotifyStart" sync:"host"`
	DisconnectTimeout     int  `ini:"DisconnectTimeout" sync:"host"`
	StateLogsEnabled      bool `ini:"StateLogsEnabled" sync:"host"`
	GgpoLogsEnabled       bool `ini:"GgpoLogsEnabled" sync:"host"`
	SaveStageData         bool `ini:"SaveStageData" sync:"host"`
	DesyncTest            bool `ini:"DesyncTest" sync:"host"`
	DesyncTestFrames      int  `ini:"DesyncTestFrames" sync:"host"`
	DesyncTestAI          bool `ini:"DesyncTestAI" sync:"host"`
	// Local publication delay for the Nakama spectator stream; not gameplay state.
	ReplayBroadcastDelay int `ini:"ReplayBroadcastDelay"`
}

// netAddrIP returns the IP of a TCP or UDP address (the session may run over
// TCP or over the Nakama P2P stream).
func netAddrIP(addr net.Addr) net.IP {
	switch a := addr.(type) {
	case *net.TCPAddr:
		return a.IP
	case *net.UDPAddr:
		return a.IP
	}
	return nil
}

// TODO: Merge with system.go
func (rs *RollbackSystem) hijackRunMatch() bool {
	// Shared part up until this point already handled by sys.runMatch()

	// Reset variables
	rs.ggpoInputs = make([]InputBits, 2)
	rs.ggpoAnalogInputs = make([][6]int8, 2)

	// Initialize rollback network session and synchronize state
	if err := rs.preMatchSetup(); err != nil {
		log.Printf("Rollback startup failed: %v", err)
		rs.session.Close()
		sys.netConnection.fail(err)
		return false
	}
	syncDeadline := time.Now().Add(time.Duration(sys.cfg.Netplay.SyncTimeout) * time.Millisecond)

	var running bool

	// Loop until end of match
	// Not "sys.keepMatchRunning()" because rollback loop ends earlier than local loop
	for !sys.endMatch {
		rs.session.now = time.Now().UnixMilli()
		err := rs.session.backend.Idle(
			int(math.Max(0, float64(rs.session.next-rs.session.now-1))))
		if err != nil {
			panic(err)
		}
		// GGPO's disconnect timeout only runs after initial synchronization.
		// Before it, a closed session (the other game could not start
		// rollback, or quit) ends the wait.
		if rs.netConnection != nil && !rs.session.synchronized &&
			(rs.netConnection.st == NS_Error || rs.netConnection.st == NS_Stopped) {
			log.Printf("Rollback startup: the other player left before the match started")
			rs.netConnection.fail(Error("The other player could not start the match"))
			break
		}
		if rs.netConnection != nil && !rs.session.synchronized && time.Now().After(syncDeadline) {
			log.Printf("Rollback startup: timed out waiting for %s", net.JoinHostPort(rs.session.remoteIp, fmt.Sprint(rs.session.remotePort)))
			rs.netConnection.fail(fmt.Errorf("Timed out establishing rollback connection to %s (local UDP port %d).\nCheck UDP forwarding and firewall settings on both peers.",
				net.JoinHostPort(rs.session.remoteIp, fmt.Sprint(rs.session.remotePort)), rs.netConnection.rollbackLocalPort))
			break
		}

		// Desync/disconnect callbacks may request a session abort outside the normal input path.
		if sys.esc {
			break
		}

		// Sync speculative inputs and run a speculative frame
		running = rs.runFrame()

		if sys.fightLoopEnd && !sys.postMatchFlg {
			break
		}

		rs.session.next = rs.session.now + 1000/60

		if sys.esc || !running {
			break
		}

		// These are outside runFrame(), so they won't be needlessly executed during a rollback
		sys.tickSound()
		sys.cueDraw()
		sys.renderFrame()

		//rs.session.loopTimer.usToWaitThisLoop()
		running = sys.update()

		if sys.esc || !running {
			break
		}
	}

	rs.noteMatchEnded()
	rs.postMatchSetup()

	return false
}

// noteMatchEnded tells the netplay session that the scripts ended the match
// that just ran (endMatch: the online rematch choice). Such a match ends the
// rollback loop as quit (sys.esc, see simulateFrame), and game() reports it
// so, but the netplay session goes on to the menus after it. A match that
// ended because GGPO lost the other player (OnEvent sets sys.endMatch too)
// is not one: the session is cancelled, as it was before.
func (rs *RollbackSystem) noteMatchEnded() {
	if sys.endMatch && rs.netConnection != nil && (rs.session == nil || !rs.session.peerDisconnected) {
		rs.netConnection.matchEnded = true
	}
}

func (rs *RollbackSystem) preMatchSetup() error {
	if rs.session != nil && sys.netConnection != nil {
		if !sys.netConnection.IsConnected() || sys.netConnection.isClosing() || sys.esc || sys.gameEnd {
			return Error("Rollback connection was closed before startup")
		}
		// Use the actual peer address (also resolves client-side hostnames).
		remoteIP := netAddrIP(sys.netConnection.conn.RemoteAddr())
		localIP := netAddrIP(sys.netConnection.conn.LocalAddr())
		if remoteIP.To4() == nil {
			return Error("Rollback currently requires an IPv4 peer address")
		}

		localPort := sys.netConnection.rollbackLocalPort
		remotePort := sys.netConnection.rollbackRemotePort

		// A ready Nakama P2P socket is the preferred gameplay transport: GGPO
		// gets its own channel on the socket that already passed the NAT
		// handshake (and, for Nakama sessions, carries the netplay stream), so
		// nothing is rebound and the NAT mapping is kept.
		var gameplayConn net.PacketConn
		transportName := "legacy-udp"
		if sys.nakama != nil && sys.nakama.CurrentMatchID() != "" {
			p2p := sys.nakama.P2P()
			if p2p != nil && !sys.nakama.P2PReady() {
				// A failed/unfinished handshake must not block the match: release the
				// port and use the legacy UDP path to the TCP-negotiated endpoint.
				log.Printf("Nakama P2P not ready; falling back to legacy rollback UDP")
				sys.nakama.StopP2P()
				p2p = nil
			}
			if p2p != nil {
				conn, p2pRemote, err := sys.nakama.P2PGameplayConn()
				if err != nil {
					return fmt.Errorf("Nakama P2P transport is not ready: %w", err)
				}
				if p2pRemote == nil || p2pRemote.IP.To4() == nil || p2pRemote.Port < 1 || p2pRemote.Port > 65535 {
					_ = conn.Close()
					return Error("Nakama P2P transport returned an invalid remote endpoint")
				}
				gameplayConn = conn
				remoteIP = p2pRemote.IP.To4()
				remotePort = p2pRemote.Port
				transportName = "nakama-p2p"
			}
		}

		if gameplayConn == nil {
			if localPort < 1 || localPort > 65535 || remotePort < 1 || remotePort > 65535 {
				return Error("Rollback UDP ports were not negotiated")
			}
			// A local/proxy peer needs different UDP ports or packets loop back into our own rollback socket.
			if (remoteIP.IsLoopback() || remoteIP.Equal(localIP)) && localPort == remotePort {
				return fmt.Errorf("Cannot use UDP port %d for both rollback players on the same machine.\nUse 127.0.0.1 for automatic guest port selection, or configure different Rollback.Port values.", localPort)
			}
			// The simulated network (netsim.go) shapes GGPO's socket, which
			// is then bound here rather than by GGPO.
			if pr := netsimPairFor(netsimUDP); pr != nil {
				conn, err := net.ListenPacket("udp4", net.JoinHostPort("0.0.0.0", fmt.Sprint(localPort)))
				if err != nil {
					return fmt.Errorf("Cannot start rollback on UDP port %d: %w", localPort, err)
				}
				gameplayConn = netsimWrapPacketConn(conn, pr)
				transportName += "+netsim"
			}
		}

		rs.session.remoteIp = remoteIP.String()
		rs.session.remotePort = remotePort
		log.Printf("Rollback startup: session local=%s peer=%s; UDP transport=%s local=0.0.0.0:%d peer=%s",
			sys.netConnection.conn.LocalAddr(), sys.netConnection.conn.RemoteAddr(), transportName, localPort,
			net.JoinHostPort(rs.session.remoteIp, fmt.Sprint(remotePort)))
		var err error
		if rs.session.host != "" {
			// Initialize client as P2
			err = rs.session.InitP2(2, localPort, remotePort, rs.session.remoteIp, gameplayConn)
			rs.session.playerNo = 2
		} else {
			// Initialize host as P1
			err = rs.session.InitP1(2, localPort, remotePort, rs.session.remoteIp, gameplayConn)
			rs.session.playerNo = 1
		}
		if err != nil {
			if gameplayConn != nil {
				_ = gameplayConn.Close()
			}
			return fmt.Errorf("Cannot start rollback on UDP port %d: %w", localPort, err)
		}

		// Synchronize matchTime at match start
		sys.matchTime = rs.session.netTime //s.time = rs.session.netTime // Old typo?
		sys.preMatchTime = sys.netConnection.preMatchTime

		// Borrow netConnection replay recording
		rs.session.recording = sys.netConnection.recording

		// If Nakama has a joined relay/signaling match, the netplay host (P1)
		// publishes the rollback-resolved input stream through it; spectators
		// need one copy. The settlement delay is enforced by RollbackReplayStream
		// rather than by the transport, and a lobby sets it, the match
		// description, or no publication at all (nakama.setReplayPublish).
		// In a ranked session both players publish, whatever
		// setReplayPublish said, and the server keeps both streams for its
		// moderators (nakama/modules/ikemen_session.lua): with a short delay,
		// since nobody watches them, with the players' state at the start of
		// each session, as a match replay file has it, and with the list of
		// the match's files at the end. A session that lost the server's
		// connection (and goes on over the P2P path) publishes nothing.
		ranked := sys.nakama != nil && sys.nakama.RankedSession()
		if sys.nakama != nil && sys.nakama.CurrentMatchID() != "" && sys.nakama.IsConnected() && (rs.session.host == "" || ranked) {
			if publish := sys.nakama.ReplayPublish(); !publish.Disabled || ranked {
				stage := ""
				if sys.stage != nil {
					stage = sys.stage.def
				}
				delay := publish.DelaySeconds
				var startState []ReplayPlayerState
				if ranked {
					delay = rankedReplayDelaySeconds
					startState = matchStartState
				}
				rs.session.replayStream.SetDelay(delay)
				rs.session.replayStream.SetSink(&nakamaReplaySink{client: sys.nakama})
				rs.session.replayStream.Begin(ReplayStreamStart{
					Header:        sys.netConnection.replayHeader,
					Seed:          sys.netConnection.syncSeed,
					PreMatchTime:  sys.netConnection.preMatchTime,
					MatchTime:     sys.matchTime,
					Stage:         stage,
					Info:          publish.Info,
					Segment:       sys.nakama.nextReplaySegment(sys.roundNo),
					Rules:         currentMatchRules(),
					InputRemap:    currentInputRemap(),
					AILevels:      currentAILevels(),
					TestAIPlayers: currentTestAIPlayers(), // netplay_testai.go
					Context:       currentMatchContext(),
					StartState:    startState,
					Params:        currentMatchParams(),
				})
				if ranked {
					spec := matchContentFor(matchInfoCharDefs(publish.Info), stage)
					content := make(chan []ReplayContentItem, 1)
					go func() { content <- spec.manifest() }()
					rs.session.replayStream.SetContent(content)
				}
			}
		}

		// Match replays (replay_match.go) record every rollback session of
		// the match, whether or not a stream is published.
		if matchReplay.active() {
			stage := ""
			if sys.stage != nil {
				stage = sys.stage.def
			}
			matchReplay.beginSession(ReplayStreamStart{
				Header:        sys.netConnection.replayHeader,
				Seed:          sys.netConnection.syncSeed,
				PreMatchTime:  sys.netConnection.preMatchTime,
				MatchTime:     sys.matchTime,
				Stage:         stage,
				Rules:         currentMatchRules(),
				InputRemap:    currentInputRemap(),
				AILevels:      currentAILevels(),
				TestAIPlayers: currentTestAIPlayers(), // netplay_testai.go
				Context:       currentMatchContext(),
				StartState:    matchStartState,
				Params:        currentMatchParams(),
			}, sys.roundNo)
		}

		// Transfer the active netConnection to the rollback system
		rs.netConnection = sys.netConnection
		sys.netConnection = nil

	} else if sys.netConnection == nil && rs.session == nil {
		// If offline, initialize a local rollback sync test session
		session := NewRollbackSession(sys.cfg.Netplay.Rollback)
		rs.session = &session
		rs.session.InitSyncTest(2)
		rs.syncTestInput = [2]InputReader{}
	}

	// Reset rollback session timer
	rs.session.netTime = 0
	return nil
}

func (rs *RollbackSystem) postMatchSetup() {
	rs.session.SaveReplay()

	// sys.esc = true

	sys.netConnection = rs.netConnection
	rs.netConnection = nil
	rs.session.backend.Close()

	// Prep for the next match.
	if sys.netConnection != nil {
		newSession := NewRollbackSession(sys.cfg.Netplay.Rollback)
		host := rs.session.host
		remoteIp := rs.session.remoteIp
		remotePort := rs.session.remotePort

		rs.session = &newSession
		rs.session.host = host
		rs.session.remoteIp = remoteIp
		rs.session.remotePort = remotePort
	} else {
		rs.session = nil
	}
}

// Called once per frame by the main game loop
// Responsible for collecting local inputs and driving the GGPO backend forward
func (rs *RollbackSystem) runFrame() bool {
	var buffer []byte
	var ggpoerr error

	if sys.esc {
		return false
	}

	// The replay stream advances netTime every frame, so sync-test mode is the only test here.
	if rs.session.syncTest {
		if rs.session.config.DesyncTestAI {
			buffer = getAIInputs(0)
			ggpoerr = rs.session.backend.AddLocalInput(ggpo.PlayerHandle(0), buffer, len(buffer))
			buffer = getAIInputs(1)
			ggpoerr = rs.session.backend.AddLocalInput(ggpo.PlayerHandle(1), buffer, len(buffer))
		} else {
			buffer = rs.getInputs(0)
			ggpoerr = rs.session.backend.AddLocalInput(ggpo.PlayerHandle(0), buffer, len(buffer))
			buffer = rs.getInputs(1)
			ggpoerr = rs.session.backend.AddLocalInput(ggpo.PlayerHandle(1), buffer, len(buffer))
		}
	} else {
		buffer = rs.getInputs(0)
		ggpoerr = rs.session.backend.AddLocalInput(rs.session.currentPlayerHandle, buffer, len(buffer))
	}

	if ggpoerr == nil {
		// Get speculative inputs for the local player for this frame
		var values [][]byte
		disconnectFlags := 0
		values, ggpoerr = rs.session.backend.SyncInput(&disconnectFlags)

		if ggpoerr == nil {
			rs.ggpoInputs, rs.ggpoAnalogInputs = decodeInputs(values)

			// Record inputs against the rollback timeline. netTime is part of the saved state,
			// so any confirmed re-simulation overwrites earlier speculative data for the same frame.
			if rs.session.recording != nil || rs.session.replayStream != nil {
				rs.session.RecordReplayFrame(rs.session.netTime, rs.ggpoInputs, rs.ggpoAnalogInputs)
				rs.session.netTime++
			}

			// Commit this frame to GGPO even if this frame exits gameplay.
			keepRunning := rs.simulateFrame()

			defer func() {
				if re := recover(); re != nil {
					if rs.session.config.DesyncTest {
						rs.session.log.updateStateLogs()
						rs.session.log.saveStateLogs()
						panic("RaiseDesyncError")
					}
				}
			}()

			err := rs.session.backend.AdvanceFrame(rs.session.LiveChecksum())
			if err != nil {
				panic(err)
			}
			if sys.esc || !keepRunning {
				return false
			}
		}
	}

	return true
}

// Contains the logic for a single frame of the game
// Called by both runFrame for speculative execution, and AdvanceFrame for confirmed execution
func (rs *RollbackSystem) simulateFrame() bool {
	sys.frameStepFlag = false

	// Above 60 FPS game speed, one input can need more than one game tick.
	for {
		// If next round
		if !sys.runNextRound() {
			return false
		}

		// Update game state
		sys.action()

		// Update motif state
		sys.uiAction()

		frameDone := sys.addFrameTime(sys.turbo)

		// Break if finished
		if sys.fightLoopEnd && !sys.postMatchFlg {
			return false
		}

		// If end match selected from menu/end of attract mode match/etc
		if sys.endMatch {
			sys.esc = true
			return false
		} else if sys.esc {
			sys.endMatch = sys.netConnection != nil
			return false
		}

		if frameDone {
			return true
		}
	}
}

func getAIInputs(player int) []byte {
	var ib InputBits
	ib.SetInputAI(player)
	return append(encodeInputs(ib), make([]byte, 6)...)
}

func (ib *InputBits) SetInputAI(in int) {
	*ib = InputBits(Btoi(sys.aiInput[in].U()) |
		Btoi(sys.aiInput[in].D())<<1 |
		Btoi(sys.aiInput[in].L())<<2 |
		Btoi(sys.aiInput[in].R())<<3 |
		Btoi(sys.aiInput[in].a())<<4 |
		Btoi(sys.aiInput[in].b())<<5 |
		Btoi(sys.aiInput[in].c())<<6 |
		Btoi(sys.aiInput[in].x())<<7 |
		Btoi(sys.aiInput[in].y())<<8 |
		Btoi(sys.aiInput[in].z())<<9 |
		Btoi(sys.aiInput[in].s())<<10 |
		Btoi(sys.aiInput[in].d())<<11 |
		Btoi(sys.aiInput[in].w())<<12 |
		Btoi(sys.aiInput[in].m())<<13)
}

// maxRollbackFrameDelay bounds Netplay.Rollback.FrameDelay, a host setting
// the other player's game applies: GGPO's input queue pads the delay's
// frames at the start, and more than it holds (128) stops the game. The
// options menu offers 0 to 10.
const maxRollbackFrameDelay = 30

// rollbackFrameDelay is the frame delay a session uses: delay, within 0 and
// maxRollbackFrameDelay.
func rollbackFrameDelay(delay int) int {
	return Clamp(delay, 0, maxRollbackFrameDelay)
}

func readI16(b []byte) int16 {
	if len(b) < 2 {
		return 0
	}
	return int16(b[0]) | int16(b[1])<<8
}

func readI32(b []byte) int32 {
	if len(b) < 4 {
		return 0
	}
	return int32(b[0]) | int32(b[1])<<8 | int32(b[2])<<16 | int32(b[3])<<24
}

func decodeInputs(buffer [][]byte) ([]InputBits, [][6]int8) {
	var inputs = make([]InputBits, len(buffer))
	var analogInputs = make([][6]int8, len(buffer))
	for i, b := range buffer {
		inputs[i] = InputBits(readI16(b))
		for j := 0; j < len(analogInputs[i]); j++ {
			if len(b) < 8 {
				analogInputs[i][j] = 0
			} else {
				analogInputs[i][j] = int8(b[2+j])
			}
		}
	}
	return inputs, analogInputs
}

func writeI16(i16 int16) []byte {
	b := []byte{byte(i16), byte((i16 >> 8) & 0xFF)}
	return b
}

func writeI32(i32 int32) []byte {
	b := []byte{byte(i32), byte(i32 >> 8), byte(i32 >> 16), byte(i32 >> 24)}
	return b
}

func (rs *RollbackSystem) getInputs(player int) []byte {
	// Online, the local player plays on the first controller. The offline
	// sync test has no netConnection: each player plays on their own.
	ir, in := &rs.syncTestInput[player], player
	if rs.netConnection != nil {
		ir, in = rs.netConnection.buf[player].InputReader, 0
	}

	// Digital inputs
	var ib InputBits
	ib.KeysToBits(ir.LocalInput(in))
	bytes := writeI16(int16(ib))

	// Analog inputs
	sbyteAxes := ir.LocalAnalogInput(in)
	for i := 0; i < len(sbyteAxes); i++ {
		bytes = append(bytes, byte(sbyteAxes[i]))
	}

	return bytes
}

func (rs *RollbackSystem) readRollbackInput(controller int) [14]bool {
	if controller < 0 || controller >= len(sys.inputRemap) {
		return [14]bool{}
	}

	remap := sys.inputRemap[controller]
	if remap < 0 || remap >= len(rs.ggpoInputs) {
		return [14]bool{}
	}

	return rs.ggpoInputs[remap].BitsToKeys()
}

func (rs *RollbackSystem) readRollbackInputAnalog(controller int) [6]int8 {
	if controller < 0 || controller >= len(sys.inputRemap) {
		return [6]int8{}
	}

	remap := sys.inputRemap[controller]
	if remap < 0 || remap >= len(rs.ggpoInputs) {
		return [6]int8{}
	}

	return rs.ggpoAnalogInputs[remap]
}

func (rs *RollbackSystem) anyButton() bool {
	for _, b := range rs.ggpoInputs {
		if b&IB_anybutton != 0 {
			return true
		}
	}
	return false
}

// Logs are sized for the worst case scenario, where every frame of the buffer carries a max rollback
type RollbackLogger struct {
	filename   string
	currentLog strings.Builder
	logs       [(MaxSaveStates + 2) * (MaxSaveStates + 1)]string
}

func NewRollbackLogger(timestamp string) RollbackLogger {
	gl := RollbackLogger{filename: "save/logs/Rollback-State-" + timestamp + ".log"}
	return gl
}

func (g *RollbackLogger) logState(action string, stateIdx int, state *GameState) {
	//fmt.Fprintf(&g.currentLog, "State Logger: \n")
	fmt.Fprintf(&g.currentLog, "%s data for the state in slot %d\n", action, stateIdx)

	if state.isSpeculativeFrame {
		fmt.Fprintf(&g.currentLog, "Frame type: Speculative\n")
	} else {
		fmt.Fprintf(&g.currentLog, "Frame type: Confirmed\n")
	}

	fmt.Fprintf(&g.currentLog, "Checksum: %d\n", state.Checksum()) // Calls String() again. Minor issue
	fmt.Fprintf(&g.currentLog, "%s\n", state.String())
}

func (g *RollbackLogger) logRoundSkipCheck(fadeoutStart int32, anyButton, roundnotskip, skipEligible, matchEndDialogue bool) {
	if sys.rollback.session == nil || !sys.rollback.session.config.StateLogsEnabled {
		return
	}
	var inputs [2]InputBits
	copy(inputs[:], sys.rollback.ggpoInputs)
	fadeoutActive := false
	fadeoutRemain := int32(0)
	if sys.fightScreen.round != nil && sys.fightScreen.round.fadeOut != nil {
		fadeoutActive = sys.fightScreen.round.fadeOut.isActive()
		fadeoutRemain = sys.fightScreen.round.fadeOut.timeRemaining
	}
	fmt.Fprintf(&g.currentLog,
		"RoundSkipCheck MatchTime:%d InRollback:%t RoundState:%d Inputs:[%d/0x%04x %d/0x%04x] "+
			"Intro:%d WinPoseTime:%d WinWaitTime:%d WinSkipped:%t AnyButton:%t "+
			"RoundNotSkip:%t RoundNotOver:%t MatchEndDialogue:%t FadeoutStart:%d "+
			"FadeOutActive:%t FadeOutRemaining:%d SkipEligible:%t\n",
		sys.matchTime, sys.inRollback(), sys.roundState(),
		int16(inputs[0]), uint16(inputs[0]), int16(inputs[1]), uint16(inputs[1]),
		sys.intro, sys.winposetime, sys.winwaittime, sys.winskipped, anyButton,
		roundnotskip, sys.gsf(GSF_roundnotover), matchEndDialogue, fadeoutStart,
		fadeoutActive, fadeoutRemain, skipEligible)
}

func (g *RollbackLogger) logRoundAdvanceCheck(roundOver, tickFrame, motifEndActive, fightLoopEnd, holdPostMatch, canAdvance bool) {
	if sys.rollback.session == nil || !sys.rollback.session.config.StateLogsEnabled {
		return
	}
	fmt.Fprintf(&g.currentLog,
		"RoundAdvanceCheck MatchTime:%d InRollback:%t RoundState:%d Intro:%d "+
			"RoundOver:%t TickFrame:%t MotifEndActive:%t FightLoopEnd:%t "+
			"HoldPostMatch:%t CanAdvance:%t "+
			"TickCount:%d OldTickCount:%d TickCountF:%v NextAddTime:%v "+
			"FrameStep:%t Paused:%t RoundFreeze:%t DialogueActive:%t\n",
		sys.matchTime, sys.inRollback(), sys.roundState(), sys.intro,
		roundOver, tickFrame, motifEndActive, fightLoopEnd, holdPostMatch, canAdvance,
		sys.tickCount, sys.oldTickCount, sys.tickCountF, sys.nextAddTime,
		sys.frameStepFlag, sys.paused, sys.gsf(GSF_roundfreeze),
		sys.motif.di.active)
}

func (g *RollbackLogger) Write(p []byte) (n int, err error) {
	g.currentLog.WriteString(string(p))
	return len(p), nil
}

// Updates state logs using a ring buffer
func (g *RollbackLogger) updateStateLogs() {
	tmp := g.logs
	for i := 0; i < len(g.logs)-1; i++ {
		g.logs[i] = tmp[i+1]
	}
	g.logs[len(g.logs)-1] = g.currentLog.String()
	g.currentLog.Reset()
}

func (g *RollbackLogger) saveStateLogs() {
	// Header indicating the number of entries captured
	// Each save and each load writes one, so this is not quite a frame count
	fullLog := fmt.Sprintf("Writing save state data from the last %d entries.\n\n", len(g.logs))
	// Collect all the logs in the buffer
	for i := range g.logs {
		fullLog += g.logs[i]
	}
	// Save file
	err := os.WriteFile(g.filename, []byte(fullLog), 0666)
	if err != nil {
		fmt.Println(err)
	}
}

type RollbackSession struct {
	backend             ggpo.Backend
	saveStates          map[int]*GameState
	now                 int64
	next                int64
	players             []ggpo.Player
	handles             []ggpo.PlayerHandle
	recording           *os.File
	connected           bool
	host                string
	playerNo            int
	syncProgress        int
	synchronized        bool
	syncTest            bool
	run                 int
	remoteIp            string
	remotePort          int
	currentPlayer       int
	currentPlayerHandle ggpo.PlayerHandle
	remotePlayerHandle  ggpo.PlayerHandle
	loopTimer           LoopTimer
	inputs              map[int][MaxPlayerNo]InputBits
	analogInputs        map[int][MaxPlayerNo][6]int8
	config              RollbackProperties
	log                 RollbackLogger
	timestamp           string
	netTime             int32
	replayInputs        [][REPLAY_NUM_INPUTS]InputBits
	replayAnalogInputs  [][REPLAY_NUM_INPUTS][6]int8
	lastConfirmedInput  [MaxPlayerNo]InputBits
	inputBits           []InputBits
	inRollback          bool
	replaySaved         bool
	replayStream        *RollbackReplayStream
	// peerDisconnected: GGPO lost the other player during this match
	// (EventCodeDisconnectedFromPeer); each match has a new session.
	peerDisconnected bool
}

func (rs *RollbackSession) SetInput(time int32, player int, input InputBits, axes [6]int8) {
	if _, ok := rs.inputs[int(time)]; !ok {
		rs.inputs[int(time)] = [MaxPlayerNo]InputBits{}
		rs.analogInputs[int(time)] = [MaxPlayerNo][6]int8{}
	}
	inputArr := rs.inputs[int(time)]
	analogInputs := rs.analogInputs[int(time)]
	inputArr[player] = input
	analogInputs[player] = axes
	rs.inputs[int(time)] = inputArr
	rs.analogInputs[int(time)] = analogInputs
}

func (rs *RollbackSession) ensureReplayFrame(frame int) {
	if frame < len(rs.replayInputs) {
		return
	}
	if frame > len(rs.replayInputs) {
		log.Printf("Rollback replay frame gap detected: expected frame %d, got %d; padding missing frames with zeros", len(rs.replayInputs), frame)
	}
	missing := frame - len(rs.replayInputs) + 1
	rs.replayInputs = append(rs.replayInputs, make([][REPLAY_NUM_INPUTS]InputBits, missing)...)
	rs.replayAnalogInputs = append(rs.replayAnalogInputs, make([][REPLAY_NUM_INPUTS][6]int8, missing)...)
}

func (rs *RollbackSession) RecordReplayFrame(time int32, inputs []InputBits, axes [][6]int8) {
	if rs == nil || time < 0 {
		return
	}
	frame := int(time)
	rs.ensureReplayFrame(frame)

	// Always clear the frame first so any overwritten rollback frame keeps zeroes in slots not present in the current input payload.
	rs.replayInputs[frame] = [REPLAY_NUM_INPUTS]InputBits{}
	rs.replayAnalogInputs[frame] = [REPLAY_NUM_INPUTS][6]int8{}

	for i := 0; i < REPLAY_NUM_INPUTS; i++ {
		if i < len(inputs) {
			rs.replayInputs[frame][i] = inputs[i]
		}

		if i < len(axes) {
			rs.replayAnalogInputs[frame][i] = axes[i]
		}
	}

	if rs.replayStream != nil {
		rs.replayStream.PublishReady(rs)
	}
}

func (rs *RollbackSession) TruncateReplayFrom(time int32) {
	if rs == nil {
		return
	}
	frame := int(time)
	if frame < 0 {
		frame = 0
	}
	if rs.replayStream != nil {
		rs.replayStream.NoteTruncate(time)
	}
	if frame < len(rs.replayInputs) {
		rs.replayInputs = rs.replayInputs[:frame]
	}
	if frame < len(rs.replayAnalogInputs) {
		rs.replayAnalogInputs = rs.replayAnalogInputs[:frame]
	}
}

func (rs *RollbackSession) SaveReplay() {
	if rs == nil || rs.replaySaved {
		return
	}

	// Never append the same rollback replay twice.
	rs.replaySaved = true

	frameCount := int(rs.netTime)
	if frameCount > 0 && rs.recording != nil && (len(rs.replayInputs) == 0 || len(rs.replayAnalogInputs) == 0) {
		frameCount = 0
	}

	if rs.replayStream != nil {
		rs.replayStream.End(int32(frameCount), rs)
	}
	if !rs.syncTest {
		matchReplay.endSession(rs, frameCount)
	}

	if rs.recording == nil || frameCount <= 0 {
		return
	}

	if len(rs.replayInputs) < frameCount || len(rs.replayAnalogInputs) < frameCount {
		frameCount = len(rs.replayInputs)
		if len(rs.replayAnalogInputs) < frameCount {
			frameCount = len(rs.replayAnalogInputs)
		}
		log.Printf("Missing rollback replay frames after frame %d; truncating replay at this point", frameCount)
	}

	for frame := 0; frame < frameCount; frame++ {
		inputFrame := rs.replayInputs[frame]
		axisFrame := rs.replayAnalogInputs[frame]
		for i := 0; i < REPLAY_NUM_INPUTS; i++ {
			if err := writeReplayInput(rs.recording, inputFrame[i], axisFrame[i]); err != nil {
				log.Printf("Error while writing rollback replay frame %d controller %d: %v", frame, i, err)
				return
			}
		}
	}
}

type LoopTimer struct {
	lastAdvantage      float32
	usPergameLoop      time.Duration
	usExtraToWait      int
	framesToSpreadWait int
	waitCount          time.Duration
	timeWait           time.Duration
	waitTotal          time.Duration
}

func NewLoopTimer(fps uint32, framesToSpread uint32) LoopTimer {
	return LoopTimer{
		framesToSpreadWait: int(framesToSpread),
		usPergameLoop:      time.Second / time.Duration(fps),
	}
}

func (lt *LoopTimer) OnGGPOTimeSyncEvent(framesAhead float32) {
	lt.waitTotal = time.Duration(float32(time.Second/60) * framesAhead)
	lt.lastAdvantage = float32(time.Second/60) * framesAhead

	if sys.intro > 0 && sys.tickCount == 0 {
		// Wait longer during the start of each round, allowing both players to load assets
		if lt.lastAdvantage < 0 {
			lt.timeWait = time.Duration(lt.lastAdvantage) / time.Duration(lt.framesToSpreadWait)
			lt.waitCount = time.Duration(lt.framesToSpreadWait)
		}
	} else {
		// Normal waiting time
		lt.lastAdvantage /= 4
		lt.timeWait = time.Duration(lt.lastAdvantage) / time.Duration(lt.framesToSpreadWait)
		lt.waitCount = time.Duration(lt.framesToSpreadWait)
	}
}

func (lt *LoopTimer) usToWaitThisLoop() time.Duration {
	if lt.waitCount > 0 {
		lt.waitCount--
		return lt.usPergameLoop + lt.timeWait
	}
	return lt.usPergameLoop
}

func (r *RollbackSession) Close() {
	if r.backend != nil {
		r.backend.Close()
	}
}

func (r *RollbackSession) IsConnected() bool {
	return r.connected
}

func (r *RollbackSession) SaveGameState(stateIdx int) int {
	sys.savePool.curStateID = stateIdx
	sys.rollbackStateID = stateIdx
	oldest := (stateIdx + 1) % (MaxSaveStates + 2)
	// These slots are no longer restorable; drop their snapshots before freeing pooled data.
	delete(r.saveStates, oldest)
	delete(r.saveStates, stateIdx)
	sys.savePool.Free(oldest)
	sys.savePool.Free(stateIdx)

	r.saveStates[stateIdx] = sys.statePool.gameStatePool.Get().(*GameState)
	r.saveStates[stateIdx].SaveState(stateIdx)

	if r.config.DesyncTest {
		if r.config.StateLogsEnabled {
			r.log.logState("Saving", stateIdx, r.saveStates[stateIdx])
			r.log.updateStateLogs()
		}
		return r.saveStates[stateIdx].Checksum()
	} else {
		if r.config.StateLogsEnabled {
			r.log.logState("Saving", stateIdx, r.saveStates[stateIdx])
			r.log.updateStateLogs()
		}
		return ggpo.DefaultChecksum
	}
}

func (r *RollbackSession) LoadGameState(stateIdx int) {
	sys.loadPool.curStateID = stateIdx
	sys.loadPool.Free(stateIdx)

	r.saveStates[stateIdx].LoadState(stateIdx)

	if r.config.DesyncTest && r.config.StateLogsEnabled {
		r.log.logState("Loading", stateIdx, r.saveStates[stateIdx])
	}

	// Drop the entry alongside the Put, or a later Get can hand out a GameState this map still points at
	sys.statePool.gameStatePool.Put(r.saveStates[stateIdx])
	delete(r.saveStates, stateIdx)
}

// Called when the GGPO backend needs the game to simulate a single frame
// This can happen multiple times per displayed frame during a rollback
func (r *RollbackSession) AdvanceFrame(flags int) {
	// This flag allows the game logic to re-run while knowing it's in a rollback
	// Will be useful later
	r.inRollback = true
	defer func() {
		r.inRollback = false
	}()

	// Make sure we fetch the inputs from GGPO and use these to update
	// the game state instead of reading from the keyboard.
	// Get the confirmed inputs from the GGPO backend for the frame being simulated
	var disconnectFlags int
	inputs, ggpoerr := r.backend.SyncInput(&disconnectFlags)

	// Run frame again using confirmed inputs
	if ggpoerr == nil {
		sys.rollback.ggpoInputs, sys.rollback.ggpoAnalogInputs = decodeInputs(inputs)
		if r.recording != nil || r.replayStream != nil {
			r.RecordReplayFrame(r.netTime, sys.rollback.ggpoInputs, sys.rollback.ggpoAnalogInputs)
			r.netTime++
		}
		// As in runFrame(): commit rollback re-simulated frames to GGPO even if this frame exits gameplay.
		_ = sys.rollback.simulateFrame()
		defer func() {
			if re := recover(); re != nil {
				if r.config.DesyncTest {
					r.log.updateStateLogs()
					r.log.saveStateLogs()
					panic("RaiseDesyncError")
				}
			}
		}()

		// Notify GGPO that frame has advanced
		err := r.backend.AdvanceFrame(r.LiveChecksum())
		if err != nil {
			panic(err)
		}
	}
}

func (r *RollbackSession) OnEvent(info *ggpo.Event) {
	switch info.Code {
	case ggpo.EventCodeConnectedToPeer:
		r.connected = true
	case ggpo.EventCodeSynchronizingWithPeer:
		r.syncProgress = 100 * (info.Count / info.Total)
	case ggpo.EventCodeSynchronizedWithPeer:
		r.syncProgress = 100
		r.synchronized = true
	case ggpo.EventCodeRunning:
		fmt.Println("EventCodeRunning")
	case ggpo.EventCodeDisconnectedFromPeer:
		if sys.postMatchFlg {
			return
		}
		if r.config.StateLogsEnabled {
			r.log.saveStateLogs()
		}
		fmt.Println("EventCodeDisconnectedFromPeer")
		sys.endMatch = true
		// The match ends because the other player is gone, not because
		// the scripts ended it (noteMatchEnded).
		r.peerDisconnected = true
		r.SaveReplay()
		if sys.sessionWarning == "" {
			sys.sessionWarning = fmt.Sprintf(sys.motif.WarningInfo.Text.Text["disconnect"], int(info.Player))
		}
	case ggpo.EventCodeTimeSync:
		fmt.Printf("EventCodeTimeSync: FramesAhead %f TimeSyncPeriodInFrames: %d\n", info.FramesAhead, info.TimeSyncPeriodInFrames)
		r.loopTimer.OnGGPOTimeSyncEvent(info.FramesAhead)
	case ggpo.EventCodeDesync:
		if r.config.StateLogsEnabled {
			r.log.saveStateLogs()
		}
		fmt.Println("EventCodeDesync")
		log.Printf("Rollback desync detected")
		sys.esc = true
		r.SaveReplay()
		sys.sessionWarning = sys.motif.WarningInfo.Text.Text["desync"]
	case ggpo.EventCodeConnectionInterrupted:
		fmt.Println("EventCodeconnectionInterrupted")
	case ggpo.EventCodeConnectionResumed:
		fmt.Println("EventCodeconnectionInterrupted")
	}
}

func NewRollbackSession(config RollbackProperties) RollbackSession {
	r := RollbackSession{}
	r.saveStates = make(map[int]*GameState)
	r.players = make([]ggpo.Player, 2)       // MaxPlayerNo
	r.handles = make([]ggpo.PlayerHandle, 2) // MaxPlayerNo
	r.config = config
	r.loopTimer = NewLoopTimer(60, 100)
	r.timestamp = time.Now().Format("2006-01-02_15-04-05")
	r.log = NewRollbackLogger(r.timestamp)
	delaySeconds := config.ReplayBroadcastDelay
	if delaySeconds <= 0 {
		delaySeconds = replayStreamDelaySeconds
	}
	r.replayStream = NewRollbackReplayStream(delaySeconds, nil)
	r.replayInputs = make([][REPLAY_NUM_INPUTS]InputBits, 0)
	r.replayAnalogInputs = make([][REPLAY_NUM_INPUTS][6]int8, 0)
	r.inputs = make(map[int][MaxPlayerNo]InputBits)
	r.analogInputs = make(map[int][MaxPlayerNo][6]int8)
	return r

}

func encodeInputs(inputs InputBits) []byte {
	return writeI16(int16(inputs))
}

func (rs *RollbackSession) LiveChecksum() uint32 {
	// System variables. Check always
	buf := writeI32(sys.randseed)
	buf = append(buf, writeI32(sys.matchTime)...)
	buf = append(buf, writeI32(sys.curRoundTime)...)
	for i := range sys.scorePoints {
		buf = binary.BigEndian.AppendUint32(buf, math.Float32bits(sys.scorePoints[i]))
		buf = binary.BigEndian.AppendUint32(buf, uint32(sys.comboCount[i]))
	}

	// Round start checks. Ensure both players have the same selection
	if sys.roundState() == 1 {
		// Stage
		stageHash := crc32.ChecksumIEEE([]byte(sys.stage.name))
		buf = binary.BigEndian.AppendUint32(buf, stageHash)

		// Characters
		for i := range sys.chars {
			if len(sys.chars[i]) == 0 {
				continue
			}
			c := sys.chars[i][0]
			nameHash := crc32.ChecksumIEEE([]byte(c.name))
			buf = binary.BigEndian.AppendUint32(buf, nameHash)
		}

		// CharGlobalInfo
		// Checking selected palette is a little overzealous and makes palette modules desync
		//for i := range sys.cgi {
		//	buf = binary.BigEndian.AppendUint32(buf, uint32(sys.cgi[i].palno))
		//}
	}

	// During fight checks
	// Checking life during intros may cause trouble with Turns mode life refill
	if sys.roundState() == 2 || sys.roundState() == 3 {
		// Character data
		for i := range sys.chars {
			if len(sys.chars[i]) == 0 {
				continue
			}
			c := sys.chars[i][0]
			buf = binary.BigEndian.AppendUint32(buf, uint32(c.life))
			buf = binary.BigEndian.AppendUint32(buf, uint32(c.redLife))
			buf = binary.BigEndian.AppendUint32(buf, uint32(c.dizzyPoints))
			buf = binary.BigEndian.AppendUint32(buf, uint32(c.guardPoints))
			buf = binary.BigEndian.AppendUint32(buf, uint32(c.power))
			buf = binary.BigEndian.AppendUint32(buf, uint32(c.animNo))
			//buf = binary.BigEndian.AppendUint32(buf, math.Float32bits(cc.pos[0])) // These might add float operation errors
			//buf = binary.BigEndian.AppendUint32(buf, math.Float32bits(cc.pos[1]))
			//buf = binary.BigEndian.AppendUint32(buf, math.Float32bits(cc.pos[2]))
		}
	}

	return crc32.ChecksumIEEE(buf)
}

func (rs *RollbackSession) Input(time int32, player int) (input InputBits) {
	inputs := rs.inputs[int(time)]
	input = inputs[player]
	return
}

func (rs *RollbackSession) AnyButton() bool {
	for i := 0; i < len(rs.inputs[len(rs.inputs)-1]); i++ {
		if rs.Input(sys.matchTime, i)&IB_anybutton != 0 {
			return true
		}
	}
	return false
}

func (rs *RollbackSession) InitP1(numPlayers int, localPort int, remotePort int, remoteIp string, preboundConn ...net.PacketConn) error {
	if rs.config.GgpoLogsEnabled {
		logFileName := fmt.Sprintf("save/logs/Rollback-%s.log", rs.timestamp)
		f, err := os.OpenFile(logFileName, os.O_CREATE|os.O_RDWR, 0666)
		if err != nil {
			panic(err)
		}
		logger := log.New(f, "Logger:", log.Ldate|log.Ltime|log.Lshortfile)
		ggpo.EnableLogs()
		ggpo.SetLogger(logger)
	}

	var inputBits InputBits = 0
	var inputAxes [6]int8 = [6]int8{}
	var inputSize int = len(encodeInputs(inputBits)) + len(inputAxes)

	player := ggpo.NewLocalPlayer(20, 1)
	player2 := ggpo.NewRemotePlayer(20, 2, remoteIp, remotePort)
	rs.players = append(rs.players, player)
	rs.players = append(rs.players, player2)

	peer := ggpo.NewPeer(rs, localPort, numPlayers, inputSize)
	rs.backend = &peer

	if len(preboundConn) > 0 && preboundConn[0] != nil {
		connection := transport.NewUdpFromPacketConn(&peer, preboundConn[0])
		if err := peer.InitializeConnection(connection); err != nil {
			return err
		}
	} else if err := peer.InitializeConnection(); err != nil {
		return err
	}

	var handle ggpo.PlayerHandle
	result := peer.AddPlayer(&player, &handle)
	if result != nil {
		panic("panic")
	}
	rs.handles = append(rs.handles, handle)
	var handle2 ggpo.PlayerHandle
	result = peer.AddPlayer(&player2, &handle2)
	if result != nil {
		panic("panic")
	}
	rs.handles = append(rs.handles, handle2)
	rs.currentPlayer = int(handle)
	rs.currentPlayerHandle = handle
	rs.remotePlayerHandle = handle2

	peer.SetDisconnectTimeout(rs.config.DisconnectTimeout)
	peer.SetDisconnectNotifyStart(rs.config.DisconnectNotifyStart)
	peer.SetFrameDelay(handle, rollbackFrameDelay(rs.config.FrameDelay))

	peer.Start()
	return nil
}

func (rs *RollbackSession) InitP2(numPlayers int, localPort int, remotePort int, remoteIp string, preboundConn ...net.PacketConn) error {
	if rs.config.GgpoLogsEnabled {
		logFileName := fmt.Sprintf("save/logs/Rollback-%s.log", rs.timestamp)
		f, err := os.OpenFile(logFileName, os.O_CREATE|os.O_RDWR, 0666)
		if err != nil {
			panic(err)
		}
		logger := log.New(f, "Logger:", log.Ldate|log.Ltime|log.Lshortfile)
		ggpo.EnableLogs()
		ggpo.SetLogger(logger)
	}

	var inputBits InputBits = 0
	var inputAxes [6]int8 = [6]int8{}
	var inputSize int = len(encodeInputs(inputBits)) + len(inputAxes)

	player := ggpo.NewRemotePlayer(20, 1, remoteIp, remotePort)
	player2 := ggpo.NewLocalPlayer(20, 2)
	rs.players = append(rs.players, player)
	rs.players = append(rs.players, player2)

	peer := ggpo.NewPeer(rs, localPort, numPlayers, inputSize)
	rs.backend = &peer

	if len(preboundConn) > 0 && preboundConn[0] != nil {
		connection := transport.NewUdpFromPacketConn(&peer, preboundConn[0])
		if err := peer.InitializeConnection(connection); err != nil {
			return err
		}
	} else if err := peer.InitializeConnection(); err != nil {
		return err
	}

	var handle ggpo.PlayerHandle
	result := peer.AddPlayer(&player, &handle)
	if result != nil {
		panic("panic")
	}
	rs.handles = append(rs.handles, handle)
	var handle2 ggpo.PlayerHandle
	result = peer.AddPlayer(&player2, &handle2)
	if result != nil {
		panic("panic")
	}
	rs.handles = append(rs.handles, handle2)
	rs.currentPlayer = int(handle2)
	rs.currentPlayerHandle = handle2
	rs.remotePlayerHandle = handle

	peer.SetDisconnectTimeout(rs.config.DisconnectTimeout)
	peer.SetDisconnectNotifyStart(rs.config.DisconnectNotifyStart)
	peer.SetFrameDelay(handle2, rollbackFrameDelay(rs.config.FrameDelay))

	peer.Start()
	return nil
}

func (rs *RollbackSession) InitSyncTest(numPlayers int) {
	rs.syncTest = true
	if rs.config.GgpoLogsEnabled {
		logFileName := fmt.Sprintf("save/logs/Rollback-Desync-Test-%s.log", rs.timestamp)
		f, err := os.OpenFile(logFileName, os.O_CREATE|os.O_RDWR, 0666)
		if err != nil {
			panic(err)
		}
		logger := log.New(f, "Logger:", log.Ldate|log.Ltime|log.Lshortfile)
		ggpo.EnableLogs()
		ggpo.SetLogger(logger)
	}

	var inputBits InputBits = 0
	var inputAxes [6]int8 = [6]int8{}
	var inputSize int = len(encodeInputs(inputBits)) + len(inputAxes)

	player := ggpo.NewLocalPlayer(20, 1)
	player2 := ggpo.NewLocalPlayer(20, 2)
	rs.players = append(rs.players, player)
	rs.players = append(rs.players, player2)

	//peer := ggpo.NewPeer(sys.rollbackNetwork, localPort, numPlayers, inputSize)
	peer := ggpo.NewSyncTest(rs, numPlayers, rs.config.DesyncTestFrames, inputSize, true)
	rs.backend = &peer

	//
	peer.InitializeConnection()
	peer.Start()

	var handle ggpo.PlayerHandle
	result := peer.AddPlayer(&player, &handle)
	if result != nil {
		panic("panic")
	}
	rs.handles = append(rs.handles, handle)
	var handle2 ggpo.PlayerHandle
	result = peer.AddPlayer(&player2, &handle2)
	if result != nil {
		panic("panic")
	}
	rs.handles = append(rs.handles, handle2)

	peer.SetDisconnectTimeout(3000)
	peer.SetDisconnectNotifyStart(1000)
}
