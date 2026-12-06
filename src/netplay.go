package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// This defines the number of frames to store for the net buffer inputs (digital and analog)
	NETBUF_NUM_FRAMES int32 = 32

	// Replay files store the same payload for both delay-based and rollback netplay:
	// 2 bytes of digital inputs followed by 6 bytes of signed analog axes per controller.
	REPLAY_NUM_INPUTS  = MaxSimul * 2
	REPLAY_INPUT_BYTES = 2 + 6

	syncConfigVersion     uint16 = 1
	replayFormatVersion   uint16 = 2
	replayMagic                  = "IKRPLCFG"
	replaySyncMagic              = "IKRPLSYN"
	replaySyncSearchLimit        = int64(64 << 20)

	netLoadingPollTimeout = time.Millisecond
	// Bound for the session handshake over an attached stream (AttachStream).
	netStreamHandshakeTimeout = 10 * time.Second

	netLoadingReadyToken byte = 0xC7
	netLoadingAckToken   byte = 0x7C
)

type LoadingPhase uint8

const (
	LP_Idle LoadingPhase = iota
	LP_HostReadySent
	LP_GuestReadySent
)

type NetState int

const (
	NS_Stop NetState = iota
	NS_Playing
	NS_End
	NS_Stopped
	NS_Error
)

type SyncScope string

const (
	syncStrict SyncScope = "strict"
	syncHost   SyncScope = "host"
)

type SyncSetting struct {
	Path  string `json:"path"`
	Value string `json:"value"`
}

type SyncHandshake struct {
	SyncVersion        uint16        `json:"sync_version"`
	Strict             []SyncSetting `json:"strict,omitempty"`
	Host               []SyncSetting `json:"host,omitempty"`
	RollbackPort       int           `json:"rollback_port,omitempty"`
	ContentFingerprint string        `json:"content_fingerprint,omitempty"`
	// TestAI: this game was launched with -netplay-ai (netplay_testai.go):
	// any level with syncTestAIVersion, level 0 with syncConfigVersion.
	// TestAIKnown: this game knows about test AI (older games ignore it).
	TestAI      *NetplayTestAI `json:"test_ai,omitempty"`
	TestAIKnown bool           `json:"test_ai_known,omitempty"`
}

type ReplayHeader struct {
	FormatVersion      uint16        `json:"format_version"`
	SyncVersion        uint16        `json:"sync_version"`
	Strict             []SyncSetting `json:"strict,omitempty"`
	Host               []SyncSetting `json:"host,omitempty"`
	ContentFingerprint string        `json:"content_fingerprint,omitempty"`
	// TestAI is the session's test AI (netplay_testai.go); a session replay
	// file with it has format replayFormatTestAIVersion.
	TestAI *NetplayTestAIAgreement `json:"test_ai,omitempty"`
}

type SessionConfigOverride struct {
	Active             bool
	Source             string
	Strict             []SyncSetting
	OriginalHost       []SyncSetting
	AppliedHost        []SyncSetting
	SyncVersion        uint16
	ContentFingerprint string
	// TestAI is what both games agreed about test AI for the session
	// (netplay_testai.go), nil without it.
	TestAI *NetplayTestAIAgreement
}

// -----------------------------------------------------------------------------
// Replay payload encoding
// -----------------------------------------------------------------------------

func writeReplayInput(w io.Writer, ibit InputBits, axes [6]int8) error {
	var buf [REPLAY_INPUT_BYTES]byte
	binary.LittleEndian.PutUint16(buf[:2], uint16(ibit))
	for i := 0; i < len(axes); i++ {
		buf[2+i] = byte(axes[i])
	}
	_, err := w.Write(buf[:])
	return err
}

func readReplayInput(r io.Reader, ibit *InputBits, axes *[6]int8) error {
	var buf [REPLAY_INPUT_BYTES]byte
	if _, err := io.ReadFull(r, buf[:]); err != nil {
		return err
	}
	*ibit = InputBits(int16(binary.LittleEndian.Uint16(buf[:2])))
	for i := 0; i < len(axes); i++ {
		axes[i] = int8(buf[2+i])
	}
	return nil
}

// -----------------------------------------------------------------------------
// Net input ring buffer
// -----------------------------------------------------------------------------

// NetBuffer holds the inputs that are sent between players
type NetBuffer struct {
	buf              [NETBUF_NUM_FRAMES]InputBits
	axisBuf          [NETBUF_NUM_FRAMES][6]int8
	curT, inpT, senT int32
	InputReader      *InputReader
}

func NewNetBuffer() NetBuffer {
	return NetBuffer{
		InputReader: NewInputReader(),
	}
}

func (nb *NetBuffer) reset(time int32) {
	nb.curT, nb.inpT, nb.senT = time, time, time
	nb.InputReader.Reset()
}

// Convert local player's key inputs into input bits for sending, with the
// bits of extra that are not keys (IB_READY).
func (nb *NetBuffer) writeNetBuffer(in int, extra InputBits) {
	if nb.inpT-nb.curT < NETBUF_NUM_FRAMES {
		idx := nb.inpT & (NETBUF_NUM_FRAMES - 1)
		nb.buf[idx].KeysToBits(nb.InputReader.LocalInput(in))
		nb.buf[idx] |= extra &^ IB_keys
		nb.axisBuf[idx] = nb.InputReader.LocalAnalogInput(in)
		nb.inpT++
	}
}

// current returns the bits of the frame the menus run on now, and whether
// there is one.
func (nb *NetBuffer) current() (InputBits, bool) {
	if nb.curT < nb.inpT {
		return nb.buf[nb.curT&(NETBUF_NUM_FRAMES-1)], true
	}
	return 0, false
}

// Read input bits from the net buffer
func (nb *NetBuffer) readNetBuffer() [14]bool {
	if nb.curT < nb.inpT {
		return nb.buf[nb.curT&(NETBUF_NUM_FRAMES-1)].BitsToKeys()
	}
	return [14]bool{}
}

func (nb *NetBuffer) readNetBufferAnalog() [6]int8 {
	if nb.curT < nb.inpT {
		return nb.axisBuf[nb.curT&(NETBUF_NUM_FRAMES-1)]
	}
	return [6]int8{}
}

// -----------------------------------------------------------------------------
// Netplay connection
// -----------------------------------------------------------------------------

// NetConnection manages the communication between players
type NetConnection struct {
	ln *net.TCPListener
	// conn is the TCP connection from Accept/Connect, or the stream given to
	// AttachStream (the Nakama P2P session stream). Only net.Conn is used.
	conn               net.Conn
	connMu             sync.Mutex // guards the handshake goroutine's publication of conn
	attachErr          atomic.Pointer[error]
	st                 NetState
	sendEnd            chan bool
	recvEnd            chan bool
	buf                [MaxSimul * 2]NetBuffer // We skip attached characters here because they never have human inputs
	locIn              int
	remIn              int
	time               int32
	stoppedStarted     time.Time
	delay              int32
	recording          *os.File
	host               bool
	preMatchTime       int32
	closing            chan struct{}
	closeOnce          sync.Once
	uiInputDebounced   bool
	headerWritten      bool
	loadingPhase       LoadingPhase
	loadingStarted     time.Time
	rollbackLocalPort  int
	rollbackRemotePort int
	syncSeed           int32
	replayHeader       *ReplayHeader
	// ready: IB_READY in the frames this game sends from now on
	// (nakama.setReady).
	ready bool
	// rollback: the session's fights run with rollback netcode. online: a
	// session that Nakama paired (nakama.enterNetPlay), which always runs
	// with rollback netcode, whatever each player's Netplay.RollbackNetcode
	// says: that option is not compared between the two players for it.
	rollback bool
	online   bool
	// serverTestAI: the test AI levels the server wrote for the host and the
	// guest of an online session (-1: not a tester), from the pairing
	// (nakama.enterNetPlay); see netplay_testai.go.
	serverTestAI *[2]int
	// stopLogged: Running logged that the session stopped running.
	stopLogged bool
	// matchEnded: the scripts ended the rollback match that just ran
	// (endMatch, as the online rematch choice does once a match is over;
	// not a match that ended because GGPO lost the other player, see
	// RollbackSystem.noteMatchEnded). The rollback loop reports such a
	// match as quit (sys.esc), but the session goes on: the
	// synchronization after the match is not a cancellation. The next
	// Synchronize clears it.
	matchEnded bool
	// awaitFrame, when set, replaces sys.await in update (tests).
	awaitFrame func(fps int) bool
}

func NewNetConnection() *NetConnection {
	nc := &NetConnection{
		st:      NS_Stop,
		sendEnd: make(chan bool, 1),
		recvEnd: make(chan bool, 1),
		closing: make(chan struct{}),
	}
	nc.sendEnd <- true
	nc.recvEnd <- true

	for i := range nc.buf {
		nc.buf[i] = NewNetBuffer()
	}

	return nc
}

func (nc *NetConnection) isClosing() bool {
	if nc == nil || nc.closing == nil {
		return true
	}
	select {
	case <-nc.closing:
		return true
	default:
		return false
	}
}

func (nc *NetConnection) Close() {
	if nc == nil {
		return
	}
	// Reset any pending loading rendezvous.
	nc.loadingPhase = LP_Idle
	// Ensure connect/accept goroutines stop retrying/handshaking.
	nc.closeOnce.Do(func() {
		if nc.closing != nil {
			close(nc.closing)
		}
	})
	// Ensure send/recv goroutines can exit even if they have nothing to write.
	if nc.st == NS_Playing {
		nc.st = NS_End
	}
	if nc.ln != nil {
		nc.ln.Close()
		nc.ln = nil
	}
	if nc.conn != nil {
		nc.conn.Close()
	}
	if nc.sendEnd != nil {
		<-nc.sendEnd
		close(nc.sendEnd)
		nc.sendEnd = nil
	}
	if nc.recvEnd != nil {
		<-nc.recvEnd
		close(nc.recvEnd)
		nc.recvEnd = nil
	}
	if nc.recording != nil {
		nc.recording.Close()
		nc.recording = nil
		nc.headerWritten = false
	}
	nc.conn = nil
	nc.uiInputDebounced = false
	nc.rollbackLocalPort = 0
	nc.rollbackRemotePort = 0
}

// cancelled reports whether Esc (sys.esc) ends the session: not when it
// only reports a match the scripts ended (matchEnded).
func (nc *NetConnection) cancelled() bool {
	return sys.esc && !nc.matchEnded
}

func (nc *NetConnection) end() {
	if nc.st != NS_Error {
		nc.st = NS_End
	}
	nc.Close()
}

// Abort the whole session so Lua can display the warning without another TCP sync.
func (nc *NetConnection) fail(err error) {
	if sys.sessionWarning == "" {
		sys.sessionWarning = err.Error()
	}
	sys.esc = true
	if nc != nil {
		nc.end()
	}
}

func (nc *NetConnection) Stop() (err error) {
	if nc.isClosing() {
		return nil
	}
	defer func() {
		if err != nil {
			nc.fail(err)
		}
	}()
	if nc.cancelled() {
		nc.end()
	} else {
		if nc.conn == nil {
			return Error("Cannot connect to the other player")
		}
		// Bound both the final write and the drain of the peer's input stream.
		conn := nc.conn
		if err = conn.SetDeadline(time.Now().Add(time.Duration(sys.cfg.Netplay.SyncTimeout) * time.Millisecond)); err != nil {
			return err
		}
		defer conn.SetDeadline(time.Time{})
		if nc.st != NS_End && nc.st != NS_Error {
			nc.st = NS_Stop
		}
		<-nc.sendEnd
		nc.sendEnd <- true
		<-nc.recvEnd
		nc.recvEnd <- true
		if nc.st == NS_Error {
			return Error("Netplay input synchronization failed or timed out")
		}
	}
	return nil
}

func (nc *NetConnection) GetHostGuestRemap() (host, guest int) {
	host, guest = -1, -1
	for i := range sys.aiLevel {
		// A player test AI drives is a human's player (netplay_testai.go).
		if testAIHuman(i) {
			if host < 0 {
				host = i
			} else if guest < 0 {
				guest = i
			}
		}
	}
	if host < 0 {
		host = 0
	}
	if guest < 0 {
		guest = (host + 1) % len(nc.buf)
	}
	return
}

func (nc *NetConnection) Accept(port int) error {
	ln, err := net.Listen("tcp", net.JoinHostPort("", Itoa(port)))
	if err != nil {
		return err
	}

	tcpLn, ok := ln.(*net.TCPListener)
	if !ok {
		ln.Close()
		return fmt.Errorf("failed to cast net.Listener to *net.TCPListener")
	}

	nc.ln = tcpLn
	nc.host = true
	nc.conn = nil // Make sure this is a new connection
	nc.locIn, nc.remIn = nc.GetHostGuestRemap()

	lnLocal := nc.ln
	SafeGo(func() {
		defer lnLocal.Close()

		tempConn, err := lnLocal.AcceptTCP()
		if err != nil {
			return
		}

		if nc.isClosing() {
			tempConn.Close()
			return
		}

		// Don't allow the handshake to block forever (important when shutting down).
		_ = tempConn.SetDeadline(time.Now().Add(2 * time.Second))

		if nc.rollback && sys.rollback.session != nil {
			sys.rollback.session.remoteIp = tempConn.RemoteAddr().(*net.TCPAddr).IP.String()
		}

		//Send handshake
		if _, err := tempConn.Write([]byte("IKEMENGO")); err != nil {
			tempConn.Close()
			return
		}

		// Wait for client acknowledgment
		ack := make([]byte, 8) // Length of our "password"
		_, err = io.ReadFull(tempConn, ack)
		if err != nil || string(ack) != "IKEMENGO" {
			tempConn.Close()
			return
		}

		// Handshake complete; clear deadlines for normal play.
		_ = tempConn.SetDeadline(time.Time{})

		// Handshake complete. Make temp connection permanent
		if nc.isClosing() {
			tempConn.Close()
			return
		}
		nc.publishConn(netsimWrapConn(tempConn))
	})

	return nil
}

func (nc *NetConnection) Connect(server string, port int) {
	nc.host = false
	nc.conn = nil // Make sure this is a new connection
	nc.remIn, nc.locIn = nc.GetHostGuestRemap()

	SafeGo(func() {
		d := net.Dialer{Timeout: 1 * time.Second}
		for {
			if nc.isClosing() {
				return
			}
			tempConn, err := d.Dial("tcp", net.JoinHostPort(server, Itoa(port)))
			if err != nil {
				time.Sleep(100 * time.Millisecond)
				continue
			}

			tcpConn := tempConn.(*net.TCPConn)
			if nc.isClosing() {
				tcpConn.Close()
				return
			}

			// Don't allow the handshake to block forever (important when shutting down).
			_ = tcpConn.SetDeadline(time.Now().Add(2 * time.Second))

			// Wait for host handshake
			buf := make([]byte, 8)
			_, err = io.ReadFull(tcpConn, buf)
			if err != nil || string(buf) != "IKEMENGO" {
				tcpConn.Close()
				time.Sleep(100 * time.Millisecond)
				continue
			}

			// Send acknowledgment
			if _, err := tcpConn.Write([]byte("IKEMENGO")); err != nil {
				tcpConn.Close()
				time.Sleep(100 * time.Millisecond)
				continue
			}

			// Handshake complete; clear deadlines for normal play.
			_ = tcpConn.SetDeadline(time.Time{})

			// Handshake complete. Make temp connection permanent
			if nc.isClosing() {
				tcpConn.Close()
				return
			}
			nc.publishConn(netsimWrapConn(tcpConn))
			return
		}
	})
}

// AttachStream starts the session over an already-connected stream, such as
// the Nakama P2P stream, instead of listening or dialing. The handshake is the
// same as Accept/Connect: the host sends it first and the guest echoes it.
func (nc *NetConnection) AttachStream(stream net.Conn, host bool) {
	nc.host = host
	nc.conn = nil // Make sure this is a new connection
	if host {
		nc.locIn, nc.remIn = nc.GetHostGuestRemap()
	} else {
		nc.remIn, nc.locIn = nc.GetHostGuestRemap()
	}
	SafeGo(func() {
		_ = stream.SetDeadline(time.Now().Add(netStreamHandshakeTimeout))
		magic := []byte("IKEMENGO")
		buf := make([]byte, len(magic))
		var err error
		if host {
			if _, err = stream.Write(magic); err == nil {
				_, err = io.ReadFull(stream, buf)
			}
		} else if _, err = io.ReadFull(stream, buf); err == nil && string(buf) == string(magic) {
			_, err = stream.Write(magic)
		}
		if err == nil && string(buf) != string(magic) {
			err = Error("Unexpected netplay handshake from the other player")
		}
		_ = stream.SetDeadline(time.Time{})
		if err != nil || nc.isClosing() {
			stream.Close()
			if err != nil {
				nc.attachErr.Store(&err)
			}
			return
		}
		nc.publishConn(stream)
	})
}

// publishConn hands a connection finished by a handshake goroutine to the
// main thread, which picks it up through hasConn/IsConnected.
func (nc *NetConnection) publishConn(c net.Conn) {
	nc.connMu.Lock()
	nc.conn = c
	nc.connMu.Unlock()
}

func (nc *NetConnection) hasConn() bool {
	nc.connMu.Lock()
	defer nc.connMu.Unlock()
	return nc.conn != nil
}

// AttachError reports why an AttachStream handshake failed, if it did.
func (nc *NetConnection) AttachError() error {
	if nc == nil {
		return nil
	}
	if err := nc.attachErr.Load(); err != nil {
		return *err
	}
	return nil
}

func (nc *NetConnection) IsConnected() bool {
	if nc == nil {
		return false
	}
	connected := nc.hasConn()
	// Stop a held button from registering as a fresh press and auto-accepting the first menu.
	if connected && !nc.uiInputDebounced {
		nc.uiInputDebounced = true
		sys.uiResetTokenGuard()
	} else if !connected {
		nc.uiInputDebounced = false
	}
	return connected
}

// Wire primitives
func (nc *NetConnection) readI8() (int8, error) {
	b := [1]byte{}
	if _, err := io.ReadFull(nc.conn, b[:]); err != nil {
		return 0, err
	}
	return int8(b[0]), nil
}

func (nc *NetConnection) writeI8(i8 int8) error {
	b := [...]byte{byte(i8)}
	if _, err := nc.conn.Write(b[:]); err != nil {
		return err
	}
	return nil
}

func (nc *NetConnection) writeU8(u8 byte) error {
	_, err := nc.conn.Write([]byte{u8})
	return err
}

func (nc *NetConnection) readI16() (int16, error) {
	b := [2]byte{}
	if _, err := io.ReadFull(nc.conn, b[:]); err != nil {
		return 0, err
	}
	return int16(b[0]) | int16(b[1])<<8, nil
}

func (nc *NetConnection) writeI16(i16 int16) error {
	b := [...]byte{byte(i16), byte(i16 >> 8)}
	if _, err := nc.conn.Write(b[:]); err != nil {
		return err
	}
	return nil
}

func (nc *NetConnection) readI32() (int32, error) {
	b := [4]byte{}
	if _, err := io.ReadFull(nc.conn, b[:]); err != nil {
		return 0, err
	}
	return int32(b[0]) | int32(b[1])<<8 | int32(b[2])<<16 | int32(b[3])<<24, nil
}

func (nc *NetConnection) writeI32(i32 int32) error {
	b := [...]byte{byte(i32), byte(i32 >> 8), byte(i32 >> 16), byte(i32 >> 24)}
	if _, err := nc.conn.Write(b[:]); err != nil {
		return err
	}
	return nil
}

func (nc *NetConnection) writeBytes(data []byte) error {
	if err := nc.writeI32(int32(len(data))); err != nil {
		return err
	}
	_, err := nc.conn.Write(data)
	return err
}

func (nc *NetConnection) readBytes() ([]byte, error) {
	n, err := nc.readI32()
	if err != nil {
		return nil, err
	}
	if n < 0 || n > 1<<20 {
		return nil, Error("Invalid synchronization payload")
	}
	buf := make([]byte, n)
	_, err = io.ReadFull(nc.conn, buf)
	return buf, err
}

func (nc *NetConnection) writeJSON(v interface{}) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return nc.writeBytes(data)
}

func (nc *NetConnection) readJSON(v interface{}) error {
	data, err := nc.readBytes()
	if err != nil {
		return err
	}
	return json.Unmarshal(data, v)
}

// Gameplay-facing netplay API
func (nc *NetConnection) readNetInput(i int) [14]bool {
	if i >= 0 && i < len(nc.buf) {
		return nc.buf[sys.inputRemap[i]].readNetBuffer()
	}
	return [14]bool{}
}

func (nc *NetConnection) readNetInputAnalog(i int) [6]int8 {
	if i >= 0 && i < len(nc.buf) {
		return nc.buf[sys.inputRemap[i]].readNetBufferAnalog()
	}
	return [6]int8{}
}

// SetReady sets whether the frames this game sends from now on carry
// IB_READY (nakama.setReady).
func (nc *NetConnection) SetReady(ready bool) {
	if nc != nil {
		nc.ready = ready
	}
}

func (nc *NetConnection) readyBits() InputBits {
	if nc.ready {
		return IB_READY
	}
	return 0
}

// slotReady reports whether IB_READY is up for input slot slot in the frame
// the menus run on now.
func (nc *NetConnection) slotReady(slot int) bool {
	if slot < 0 || slot >= len(nc.buf) {
		return false
	}
	bits, ok := nc.buf[slot].current()
	return ok && bits&IB_READY != 0
}

// Ready reports whether IB_READY is up in the frame the menus run on now
// for the inputs read as player's (1 or more, as readNetInput's player
// index plus one), or with player 0, for both games of the session.
func (nc *NetConnection) Ready(player int) bool {
	if nc == nil {
		return false
	}
	if player <= 0 {
		return nc.slotReady(nc.locIn) && nc.slotReady(nc.remIn)
	}
	if player > len(sys.inputRemap) {
		return false
	}
	return nc.slotReady(sys.inputRemap[player-1])
}

// Running reports whether the session's menus advance in step with the
// other game: the input streams run and nothing ended them.
func (nc *NetConnection) Running() bool {
	if nc == nil {
		return false
	}
	running := nc.st == NS_Playing && !nc.isClosing() && nc.hasConn()
	if !running && !nc.stopLogged {
		nc.stopLogged = true
		log.Printf("Netplay session: the menus no longer run in step (state %d, closing %t, connected %t, esc %t)",
			nc.st, nc.isClosing(), nc.hasConn(), sys.esc)
	} else if running {
		nc.stopLogged = false
	}
	return running
}

func (nc *NetConnection) AnyButton() bool {
	for _, nb := range nc.buf {
		if nb.buf[nb.curT&(NETBUF_NUM_FRAMES-1)]&IB_anybutton != 0 {
			return true
		}
	}
	return false
}

func (nc *NetConnection) Synchronize() (err error) {
	// Deferred resynchronization also runs after the user cancels a match.
	if nc.cancelled() {
		log.Printf("Netplay synchronization: the session was cancelled")
		nc.end()
		return Error("Netplay session cancelled")
	}
	defer func() {
		// The match the scripts ended has been synchronized after.
		nc.matchEnded = false
		if err != nil {
			log.Printf("Netplay synchronization failed: %v", err)
		}
		// Cancellation during update already closes the session without a warning.
		if err != nil && !nc.isClosing() {
			nc.fail(err)
		}
	}()
	if !nc.IsConnected() || nc.st == NS_Error {
		return Error("Cannot connect to the other player")
	}
	// Reset any pending loading rendezvous so it can't interfere with gameplay sync.
	nc.ResetLoadingPhase()
	// A screen that waited for both games' ready bits has ended.
	nc.ready = false
	if err = nc.Stop(); err != nil {
		return err
	}
	conn := nc.conn
	if err = conn.SetDeadline(time.Now().Add(time.Duration(sys.cfg.Netplay.SyncTimeout) * time.Millisecond)); err != nil {
		return err
	}
	defer conn.SetDeadline(time.Time{})

	header, err := sys.synchronizeNetplayConfig(nc)
	if err != nil {
		return err
	}
	nc.replayHeader = header
	if nc.recording != nil && !nc.headerWritten && header != nil {
		if err := writeReplayHeader(nc.recording, header); err != nil {
			return err
		}
		nc.headerWritten = true
	}

	// Synchronize to host's random seed
	var seed int32
	if nc.host {
		seed = Random()
		if err := nc.writeI32(seed); err != nil {
			return err
		}
	} else {
		var err error
		if seed, err = nc.readI32(); err != nil {
			return err
		}
	}
	Srand(seed)
	nc.syncSeed = seed

	// Synchronize to host's pre-match time
	var pmTime int32
	if nc.host {
		pmTime = sys.preMatchTime
		if err := nc.writeI32(pmTime); err != nil {
			return err
		}
	} else {
		var err error
		if pmTime, err = nc.readI32(); err != nil {
			return err
		}
	}
	nc.preMatchTime = pmTime

	// Write seed and pre-match time to replay file
	if nc.recording != nil {
		if off, err := nc.recording.Seek(0, io.SeekCurrent); err == nil {
			log.Printf("Replay sync write: offset=%d seed=%d pmTime=%d gameRunning=%t rollback=%t",
				off, seed, pmTime, sys.gameRunning, nc.rollback)
		}
		if err := writeReplaySync(nc.recording, seed, pmTime); err != nil {
			return err
		}
	}

	// Verify connection time synchronization
	if err := nc.writeI32(nc.time); err != nil {
		return err
	}
	if tmp, err := nc.readI32(); err != nil {
		return err
	} else if tmp != nc.time {
		return Error("Synchronization error")
	}
	if sys.rollback.session != nil {
		sys.rollback.session.netTime = nc.time
	}

	// Reset local and remote input buffers for the current time
	nc.buf[nc.locIn].reset(nc.time)
	nc.buf[nc.remIn].reset(nc.time)
	nc.startInputStreams()

	// Update delay-netplay state after sync. Skip rollback-entry samples;
	// replay frames are appended later from the authoritative GGPO timeline.
	nc.update(sys.rollback.session == nil)
	if nc.st == NS_Error {
		return Error("Netplay input synchronization failed or timed out")
	}
	// update pumps window events and can cancel/close TCP while waiting for input.
	// Do not let runMatch proceed to rollback setup with a closed connection.
	if nc.cancelled() || sys.gameEnd || nc.isClosing() {
		nc.end()
		return Error("Netplay session cancelled")
	}

	// Log status
	log.Printf("Network synchronized: seed=%d pmTime=%d time=%d host=%v", seed, pmTime, nc.time, nc.host)

	return nil
}

// startInputStreams sets the session playing and starts the goroutines that
// send this game's input frames and receive the other game's, from the
// buffers' current time on. Stop ends them.
func (nc *NetConnection) startInputStreams() {
	nc.st = NS_Playing

	// Start sending inputs to remote peer in a goroutine
	sendBuf := &nc.buf[nc.locIn]
	<-nc.sendEnd
	SafeGo(func() {
		nb := sendBuf
		defer func() {
			nc.sendEnd <- true
		}()
		for nc.st == NS_Playing {
			// Check if there are unsent frames
			if nb.senT < nb.inpT {
				// One write per frame (digital inputs, then analog axes) so each
				// frame leaves as one TCP segment or one KCP datagram.
				idx := nb.senT & (NETBUF_NUM_FRAMES - 1)
				var frame [REPLAY_INPUT_BYTES]byte
				binary.LittleEndian.PutUint16(frame[:2], uint16(nb.buf[idx]))
				for j, axis := range nb.axisBuf[idx] {
					frame[2+j] = byte(axis)
				}
				if _, err := nc.conn.Write(frame[:]); err != nil {
					nc.st = NS_Error
					return
				}
				nb.senT++
			}
			time.Sleep(time.Millisecond)
		}
		// Write termination signal to indicate no more input frames
		if err := nc.writeI16(-1); err != nil {
			nc.st = NS_Error
		}
	})

	// Start receiving inputs from remote peer in a goroutine
	recvBuf := &nc.buf[nc.remIn]
	<-nc.recvEnd
	SafeGo(func() {
		nb := recvBuf
		defer func() {
			nc.recvEnd <- true
		}()
		for nc.st == NS_Playing {
			// Check if there is space in the input buffer
			if nb.inpT-nb.curT < NETBUF_NUM_FRAMES {
				if tmp, err := nc.readI16(); err != nil {
					nc.st = NS_Error
					return
				} else {
					// Read digital inputs
					nb.buf[nb.inpT&(NETBUF_NUM_FRAMES-1)] = InputBits(tmp)
					if tmp < 0 {
						// If remote sent termination signal
						nc.st = NS_Stopped
						return
					} else {
						// Read analog inputs
						for j := 0; j < len(nb.axisBuf[nb.inpT&(NETBUF_NUM_FRAMES-1)]); j++ {
							if tmp2, err := nc.readI8(); err != nil {
								nc.st = NS_Error
								return
							} else {
								nb.axisBuf[nb.inpT&(NETBUF_NUM_FRAMES-1)][j] = tmp2
							}
						}
						nb.inpT++
						nb.senT = nb.inpT
					}
				}
			}
			time.Sleep(time.Millisecond)
		}

		// Consume complete frames. Analog bytes may also contain 0xffff;
		// only a digital-input word can be the termination marker.
		if err := nc.drainInputs(); err != nil {
			nc.st = NS_Error
		}
	})
}

// joinInputStreams waits for the input goroutines to end, so the frames
// they sent and received are all counted (senT, inpT). Only once the other
// game ended its stream (NS_Stopped): the receiver has returned then and
// the sender only writes its own end marker. That write has no connection
// deadline outside Stop and Synchronize, so the wait is bounded: false
// when the goroutines did not end within timeout (the other game stopped
// reading).
func (nc *NetConnection) joinInputStreams(timeout time.Duration) bool {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	for _, ch := range []chan bool{nc.sendEnd, nc.recvEnd} {
		if ch == nil {
			continue
		}
		select {
		case v := <-ch:
			ch <- v
		case <-timer.C:
			return false
		}
	}
	return true
}

// await waits for the next frame as the game loop does (sys.await).
func (nc *NetConnection) await(fps int) bool {
	if nc.awaitFrame != nil {
		return nc.awaitFrame(fps)
	}
	return sys.await(fps)
}

func (nc *NetConnection) drainInputs() error {
	for {
		input, err := nc.readI16()
		if err != nil {
			return err
		}
		if input == -1 {
			return nil
		}
		if _, err := io.CopyN(io.Discard, nc.conn, REPLAY_INPUT_BYTES-2); err != nil {
			return err
		}
	}
}

func (nc *NetConnection) ResetLoadingPhase() {
	if nc == nil {
		return
	}
	nc.loadingPhase = LP_Idle
	nc.loadingStarted = time.Time{}
}

func (nc *NetConnection) tryReadU8() (byte, bool, error) {
	if nc == nil || nc.conn == nil {
		return 0, false, Error("Cannot connect to the other player")
	}
	b := [1]byte{}
	_ = nc.conn.SetReadDeadline(time.Now().Add(netLoadingPollTimeout))
	n, err := nc.conn.Read(b[:])
	_ = nc.conn.SetReadDeadline(time.Time{})
	if n > 0 {
		return b[0], true, nil
	}
	if err != nil {
		var ne net.Error
		if errors.As(err, &ne) && ne.Timeout() {
			return 0, false, nil
		}
		return 0, false, err
	}
	return 0, false, nil
}

func (nc *NetConnection) finishLoadingBarrier() {
	nc.ResetLoadingPhase()
	nc.time = 0
	nc.stoppedStarted = time.Time{}
}

// Handshake for both peers finished loading
func (nc *NetConnection) LoadingReady() (ready bool, err error) {
	defer func() {
		if err != nil {
			nc.fail(err)
		}
	}()
	if sys.esc || sys.gameEnd {
		return false, nil
	}
	if nc == nil || !nc.IsConnected() || nc.st == NS_Error {
		return false, Error("Cannot connect to the other player")
	}
	if nc.loadingStarted.IsZero() {
		nc.loadingStarted = time.Now()
	}
	if time.Since(nc.loadingStarted) >= time.Duration(sys.cfg.Netplay.LoadingTimeout)*time.Millisecond {
		return false, Error("Timed out waiting for the other player to finish loading")
	}
	if err := nc.Stop(); err != nil {
		return false, err
	}
	conn := nc.conn
	if err := conn.SetWriteDeadline(time.Now().Add(time.Duration(sys.cfg.Netplay.SyncTimeout) * time.Millisecond)); err != nil {
		return false, err
	}
	defer conn.SetWriteDeadline(time.Time{})

	// Host
	if nc.host {
		switch nc.loadingPhase {
		case LP_Idle:
			if err := nc.writeU8(netLoadingReadyToken); err != nil {
				nc.loadingPhase = LP_Idle
				return false, err
			}
			nc.loadingPhase = LP_HostReadySent
			return false, nil
		case LP_HostReadySent:
			v, ok, err := nc.tryReadU8()
			if err != nil {
				nc.loadingPhase = LP_Idle
				return false, err
			}
			if !ok {
				return false, nil
			}
			if v != netLoadingReadyToken {
				nc.loadingPhase = LP_Idle
				return false, Error("Synchronization error")
			}
			if err := nc.writeU8(netLoadingAckToken); err != nil {
				nc.loadingPhase = LP_Idle
				return false, err
			}
			nc.finishLoadingBarrier()
			return true, nil
		}
		nc.loadingPhase = LP_Idle
		return false, Error("Synchronization error")
	}

	// Guest waits for host readiness, replies with its own readiness, then waits for the host ACK
	switch nc.loadingPhase {
	case LP_Idle:
		v, ok, err := nc.tryReadU8()
		if err != nil {
			nc.loadingPhase = LP_Idle
			return false, err
		}
		if !ok {
			return false, nil
		}
		if v != netLoadingReadyToken {
			nc.loadingPhase = LP_Idle
			return false, Error("Synchronization error")
		}
		if err := nc.writeU8(netLoadingReadyToken); err != nil {
			nc.loadingPhase = LP_Idle
			return false, err
		}
		nc.loadingPhase = LP_GuestReadySent
		return false, nil
	case LP_GuestReadySent:
		v, ok, err := nc.tryReadU8()
		if err != nil {
			nc.loadingPhase = LP_Idle
			return false, err
		}
		if !ok {
			return false, nil
		}
		if v != netLoadingAckToken {
			nc.loadingPhase = LP_Idle
			return false, Error("Synchronization error")
		}
		nc.finishLoadingBarrier()
		return true, nil
	}
	nc.loadingPhase = LP_Idle
	return false, Error("Synchronization error")
}

func (nc *NetConnection) Update() bool {
	return nc.update(true)
}

// Advance delay-netplay by one frame. Skip recording the final sync frame before rollback,
// since it belongs to neither the pre-match replay nor the rollback match replay.
func (nc *NetConnection) update(recordReplay bool) bool {
	if nc.st != NS_Stopped {
		nc.stoppedStarted = time.Time{}
	}

	if !sys.gameEnd {
		switch nc.st {
		case NS_Stopped:
			if nc.stoppedStarted.IsZero() {
				nc.stoppedStarted = time.Now()
			}
			if time.Since(nc.stoppedStarted) >= time.Duration(sys.cfg.Netplay.LoadingTimeout)*time.Millisecond {
				nc.fail(Error("Timed out waiting for netplay phase transition"))
				break
			}
			fallthrough
		case NS_Playing:
			waitStarted := time.Now()
			for {
				// Determine the earliest frame that has been processed by both local and remote buffers
				foo := Min(nc.buf[nc.locIn].senT, nc.buf[nc.remIn].senT)

				// Calculate network delay difference between local and remote input buffers
				tmp := nc.buf[nc.remIn].inpT + nc.delay>>3 - nc.buf[nc.locIn].inpT

				// Adjust local buffer to synchronize with remote
				if tmp >= 0 {
					// Local buffer is behind. Advance it
					nc.buf[nc.locIn].writeNetBuffer(0, nc.readyBits())
					if nc.delay > 0 {
						nc.delay--
					}
				} else if tmp < -1 {
					// Local buffer is ahead. Increase delay to catch up
					nc.delay += 4
				}

				// Break loop if we have reached the frame that both buffers have sent
				if nc.time >= foo {
					if nc.cancelled() || !nc.await(sys.gameRenderSpeed()) {
						break
					}
					if nc.st == NS_Playing {
						// TCP can remain established while packets stop arriving.
						if time.Since(waitStarted) >= time.Duration(sys.cfg.Netplay.SyncTimeout)*time.Millisecond {
							nc.fail(Error("Timed out waiting for netplay input"))
							break
						}
						continue
					}
					// The other game may have advanced on this frame and
					// ended its stream (its next Stop) while this one
					// waited: the frame it advanced with arrived before its
					// end marker. Advance on it too, or the two games are
					// one frame apart at the next Synchronize (its time
					// check fails). Only frames both games sent count.
					if nc.st != NS_Stopped {
						break
					}
					if !nc.joinInputStreams(time.Duration(sys.cfg.Netplay.SyncTimeout) * time.Millisecond) {
						nc.fail(Error("Timed out waiting for netplay input"))
						break
					}
					if nc.time >= Min(nc.buf[nc.locIn].senT, nc.buf[nc.remIn].senT) {
						break
					}
				}

				// Update current frame time for local and remote buffers
				nc.buf[nc.locIn].curT = nc.time
				nc.buf[nc.remIn].curT = nc.time

				// Write inputs to replay file
				if recordReplay && nc.recording != nil {
					for i := range nc.buf {
						ringIdx := nc.time & (NETBUF_NUM_FRAMES - 1)
						if err := writeReplayInput(nc.recording, nc.buf[i].buf[ringIdx], nc.buf[i].axisBuf[ringIdx]); err != nil {
							log.Printf("Error while writing replay input for controller %d: %v", i, err)
							nc.recording = nil
							break
						}
					}
				}

				nc.time++

				// Ensure local buffer writes any remaining frames
				if nc.time >= foo {
					nc.buf[nc.locIn].writeNetBuffer(0, nc.readyBits())
				}

				break
			}
		case NS_End, NS_Error:
			sys.esc = true
			nc.matchEnded = false
		}
	}

	if nc.cancelled() {
		nc.end()
	}

	return !sys.gameEnd
}

// -----------------------------------------------------------------------------
// Replay file handling
// -----------------------------------------------------------------------------

func writeReplayHeader(w io.Writer, header *ReplayHeader) error {
	if header == nil {
		return nil
	}
	body, err := json.Marshal(header)
	if err != nil {
		return err
	}
	if _, err := w.Write([]byte(replayMagic)); err != nil {
		return err
	}
	version := replayFormatVersion
	if header.TestAI.any() {
		version = replayFormatTestAIVersion
	}
	if err := binary.Write(w, binary.LittleEndian, version); err != nil {
		return err
	}
	if err := binary.Write(w, binary.LittleEndian, uint32(len(body))); err != nil {
		return err
	}
	_, err = w.Write(body)
	return err
}

func readReplayHeader(f *os.File) (*ReplayHeader, error) {
	if f == nil {
		return nil, nil
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}

	magic := make([]byte, len(replayMagic))
	if _, err := io.ReadFull(f, magic); err != nil {
		if err == io.EOF || err == io.ErrUnexpectedEOF {
			return nil, fmt.Errorf("missing replay header")
		}
		return nil, err
	}
	if string(magic) != replayMagic {
		return nil, fmt.Errorf("invalid replay header magic")
	}

	var version uint16
	if err := binary.Read(f, binary.LittleEndian, &version); err != nil {
		return nil, err
	}
	if version != replayFormatVersion && version != replayFormatTestAIVersion {
		return nil, fmt.Errorf("unsupported replay format version: %d", version)
	}
	var size uint32
	if err := binary.Read(f, binary.LittleEndian, &size); err != nil {
		return nil, err
	}
	const maxReplayHeaderSize = 4 << 20
	if size == 0 || int64(size) > maxReplayHeaderSize {
		return nil, fmt.Errorf("invalid replay header size: %d", size)
	}
	body := make([]byte, size)
	if _, err := io.ReadFull(f, body); err != nil {
		return nil, err
	}

	var header ReplayHeader
	if err := json.Unmarshal(body, &header); err != nil {
		return nil, err
	}
	header.FormatVersion = version
	switch {
	case version == replayFormatTestAIVersion && !header.TestAI.valid():
		return nil, fmt.Errorf("replay format version %d without a valid test AI agreement", version)
	case version != replayFormatTestAIVersion:
		// Only a file of the test AI format applies it.
		header.TestAI = nil
	}
	return &header, nil
}

func writeReplaySync(w io.Writer, seed, pmTime int32) error {
	if _, err := w.Write([]byte(replaySyncMagic)); err != nil {
		return err
	}
	if err := binary.Write(w, binary.LittleEndian, seed); err != nil {
		return err
	}
	return binary.Write(w, binary.LittleEndian, pmTime)
}

type ReplayFile struct {
	file *os.File
	// Live replays (a watched lobby match) read a NakamaReplayBuffer instead
	// of a file; see replay_live.go.
	liveBuffer         *NakamaReplayBuffer
	liveFrame          int32
	liveStarted        bool
	liveEnded          bool
	liveCatchUp        bool
	liveRebuffering    bool  // waiting for a cushion (liveRebuffer)
	liveDelay          int32 // the live stream's delay (frames)
	ibit               [REPLAY_NUM_INPUTS]InputBits
	iaxes              [REPLAY_NUM_INPUTS][6]int8
	preMatchTime       int32
	strictSettings     []SyncSetting
	hostSettings       []SyncSetting
	contentFingerprint string
	// testAI: a session replay file's test AI agreement (format 3).
	testAI *NetplayTestAIAgreement

	// A match replay file (replay_match.go) plays like a live stream whose
	// sessions have all arrived: fromFile, with the sessions after the
	// current one in fileSegments.
	fromFile     bool
	fileSegments []*NakamaReplayBuffer

	// frameUsed: the match ran on the current frame's inputs since it was
	// read (runMatch sets it for each frame drawn in which the match ran). A
	// live replay reads its next frame only then, so pausing it keeps its
	// place.
	frameUsed bool
	// local: the current session was played offline (ReplayStreamHeader.Local).
	local bool

	// The viewer rewound a live stream (replay_live_seek.go) and has not
	// played back up to its cushion yet: it does not catch up by itself.
	liveRewound bool
	// The viewer is fast-forwarding a live stream (liveSpeedFPS), and the
	// cushion target last logged (liveTarget): for the log.
	liveFastForward  bool
	liveLoggedTarget int32
	// The viewer asked to go back to live (the watch window's live.key:
	// liveSeekState.goLive): it plays fast (liveSpeedFPS) until it is at its
	// cushion target, never past it, and stops there.
	liveJump bool
	// Why the replay stopped before its end, which the fight's end clears
	// from sys.esc: failure, when it could not play on (liveFail), or
	// viewerLeft, when the viewer left it (Esc). See replayStopped.
	failure    string
	viewerLeft bool
}

func NewLiveReplayFile(buffer *NakamaReplayBuffer) (*ReplayFile, error) {
	if buffer == nil {
		return nil, errors.New("nil live replay buffer")
	}
	header := buffer.Header()
	if header == nil {
		return nil, errors.New("live replay header has not been received")
	}
	if header.InputCount != REPLAY_NUM_INPUTS || header.InputBytes != REPLAY_INPUT_BYTES {
		return nil, fmt.Errorf("unsupported live replay input format: count=%d bytes=%d", header.InputCount, header.InputBytes)
	}
	if header.Version > replayStreamTestAIVersion {
		return nil, fmt.Errorf("the stream was published by a newer version of the game (stream version %d)", header.Version)
	}
	rf := &ReplayFile{
		liveBuffer:         buffer,
		strictSettings:     nil,
		hostSettings:       nil,
		contentFingerprint: "",
	}
	if header.ReplayHeader != nil {
		rf.strictSettings = cloneSyncSettings(header.ReplayHeader.Strict)
		rf.hostSettings = cloneSyncSettings(header.ReplayHeader.Host)
		rf.contentFingerprint = header.ReplayHeader.ContentFingerprint
	}
	return rf, nil
}

func OpenReplayFile(filename string) *ReplayFile {
	rf, err := os.Open(filename)
	if err != nil {
		log.Printf("Failed to open replay file %s: %v", filename, err)
		return nil
	}
	header, err := readReplayHeader(rf)
	if err != nil {
		log.Printf("Failed to read replay header %s: %v", filename, err)
		rf.Close()
		return nil
	}

	out := &ReplayFile{file: rf}
	if header.SyncVersion != syncConfigVersion {
		log.Printf("Replay sync config version mismatch: replay=%d engine=%d", header.SyncVersion, syncConfigVersion)
		rf.Close()
		return nil
	}
	out.strictSettings = cloneSyncSettings(header.Strict)
	out.hostSettings = cloneSyncSettings(header.Host)
	out.contentFingerprint = header.ContentFingerprint
	out.testAI = header.TestAI.clone()
	if out.testAI != nil {
		log.Printf("Replay test AI: %s", out.testAI)
	}

	log.Printf("Replay file opened: %s", filename)
	return out
}

func (rf *ReplayFile) Close() {
	// A live stream's rewind lets go of its saved states with it.
	liveSeekRelease(rf)
	rf.liveBuffer = nil
	if rf.file != nil {
		rf.file.Close()
		rf.file = nil
	}
}

// Read input buttons from replay input
func (rf *ReplayFile) readReplayInput(i int) [14]bool {
	if i >= 0 && i < len(rf.ibit) {
		return rf.ibit[sys.inputRemap[i]].BitsToKeys()
	}
	return [14]bool{}
}

func (rf *ReplayFile) readReplayInputAnalog(i int) [6]int8 {
	if i >= 0 && i < len(rf.ibit) {
		remap := sys.inputRemap[i] // we'll be using this a lot

		// New replay file, read in the axes too
		if remap >= 0 && remap < len(rf.iaxes) {
			return rf.iaxes[remap]
		}
	}
	return [6]int8{}
}

// Ready is NetConnection.Ready for the session being replayed: player's
// inputs, or with player 0, both games' (the two input slots of a session
// are the only ones that carry IB_READY).
func (rf *ReplayFile) Ready(player int) bool {
	if rf == nil {
		return false
	}
	if player <= 0 {
		n := 0
		for _, b := range rf.ibit {
			if b&IB_READY != 0 {
				n++
			}
		}
		return n >= 2
	}
	if player > len(sys.inputRemap) {
		return false
	}
	slot := sys.inputRemap[player-1]
	return slot >= 0 && slot < len(rf.ibit) && rf.ibit[slot]&IB_READY != 0
}

func (rf *ReplayFile) AnyButton() bool {
	for _, b := range rf.ibit {
		if b&IB_anybutton != 0 {
			return true
		}
	}
	return false
}

func seekReplaySyncMarker(f *os.File) (int64, error) {
	start, err := f.Seek(0, io.SeekCurrent)
	if err != nil {
		return 0, err
	}
	data, err := io.ReadAll(io.LimitReader(f, replaySyncSearchLimit))
	if err != nil {
		_, _ = f.Seek(start, io.SeekStart)
		return 0, err
	}
	idx := bytes.Index(data, []byte(replaySyncMagic))
	if idx < 0 {
		_, _ = f.Seek(start, io.SeekStart)
		return 0, fmt.Errorf("replay sync marker not found from offset %d", start)
	}
	skipped := int64(idx)
	_, err = f.Seek(start+skipped+int64(len(replaySyncMagic)), io.SeekStart)
	return skipped, err
}

func (rf *ReplayFile) readReplaySync() (seed, pmTime int32, err error) {
	if rf == nil || rf.file == nil {
		return 0, 0, io.ErrClosedPipe
	}

	start, _ := rf.file.Seek(0, io.SeekCurrent)
	skipped, err := seekReplaySyncMarker(rf.file)
	if err != nil {
		return 0, 0, err
	}
	if skipped > 0 {
		log.Printf("Replay sync read: skipped %d byte(s) to recover sync marker from offset %d", skipped, start)
	}

	if err := binary.Read(rf.file, binary.LittleEndian, &seed); err != nil {
		return 0, 0, err
	}
	if err := binary.Read(rf.file, binary.LittleEndian, &pmTime); err != nil {
		return 0, 0, err
	}
	if off, err := rf.file.Seek(0, io.SeekCurrent); err == nil {
		log.Printf("Replay sync read: offset=%d seed=%d pmTime=%d", off, seed, pmTime)
	}
	return seed, pmTime, nil
}

func (rf *ReplayFile) atReplaySyncMarker() bool {
	if rf == nil || rf.file == nil {
		return false
	}
	pos, err := rf.file.Seek(0, io.SeekCurrent)
	if err != nil {
		return false
	}
	var magic [len(replaySyncMagic)]byte
	_, err = io.ReadFull(rf.file, magic[:])
	_, _ = rf.file.Seek(pos, io.SeekStart)
	return err == nil && string(magic[:]) == replaySyncMagic
}

// Read system variables from replay file
func (rf *ReplayFile) Synchronize() {
	if rf.liveBuffer != nil {
		rf.liveSynchronize()
		return
	}
	if rf.file != nil {
		seed, pmTime, err := rf.readReplaySync()
		if err != nil {
			log.Printf("Replay synchronization failed: %v", err)
			sys.esc = true
			rf.Close()
			return
		}
		Srand(seed)
		rf.preMatchTime = pmTime
		sys.preMatchTime = pmTime
		rf.Update()
		// Log status
		log.Printf("Replay synchronized: seed=%d pmTime=%d", seed, pmTime)
	}
}

// Read a chunk of inputs from the replay file
func (rf *ReplayFile) Update() bool {
	if rf.liveBuffer != nil {
		if rf.liveStarted && !rf.frameUsed {
			return !sys.gameEnd
		}
		rf.frameUsed = false
		return rf.liveUpdate()
	}
	if rf.file == nil {
		sys.esc = true
	} else {
		if sys.oldNextAddTime > 0 {
			if rf.atReplaySyncMarker() {
				rf.ibit = [REPLAY_NUM_INPUTS]InputBits{}
				rf.iaxes = [REPLAY_NUM_INPUTS][6]int8{}
				return !sys.gameEnd
			}
			rf.ibit = [REPLAY_NUM_INPUTS]InputBits{}
			rf.iaxes = [REPLAY_NUM_INPUTS][6]int8{}

			for i := 0; i < len(rf.ibit); i++ {
				if err := readReplayInput(rf.file, &rf.ibit[i], &rf.iaxes[i]); err != nil {
					if err == io.EOF || err == io.ErrUnexpectedEOF {
						log.Printf("Closing replay file")
					} else {
						log.Printf("Error while reading replay input for controller %d: %v", i, err)
					}
					sys.esc = true
					break
				}
			}
		}

		if sys.esc {
			log.Printf("Closing replay file")
			rf.Close()
		}
	}
	return !sys.gameEnd
}

// -----------------------------------------------------------------------------
// Deterministic config helpers
// -----------------------------------------------------------------------------

func cloneSyncSettings(in []SyncSetting) []SyncSetting {
	out := make([]SyncSetting, len(in))
	copy(out, in)
	return out
}

func formatSyncValue(v reflect.Value) (string, error) {
	for v.Kind() == reflect.Ptr {
		if v.IsNil() {
			return "", nil
		}
		v = v.Elem()
	}
	switch v.Kind() {
	case reflect.Bool:
		if v.Bool() {
			return "1", nil
		}
		return "0", nil
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return strconv.FormatInt(v.Int(), 10), nil
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return strconv.FormatUint(v.Uint(), 10), nil
	case reflect.Float32, reflect.Float64:
		return strconv.FormatFloat(v.Float(), 'f', -1, 64), nil
	case reflect.String:
		return v.String(), nil
	case reflect.Slice, reflect.Array:
		parts := make([]string, 0, v.Len())
		for i := 0; i < v.Len(); i++ {
			s, err := formatSyncValue(v.Index(i))
			if err != nil {
				return "", err
			}
			parts = append(parts, s)
		}
		return strings.Join(parts, ", "), nil
	default:
		return "", fmt.Errorf("unsupported sync value kind: %s", v.Kind())
	}
}

func collectSyncSettings(cfg *Config, scope SyncScope) ([]SyncSetting, error) {
	out := make([]SyncSetting, 0, 64)

	var walk func(v reflect.Value, path []string) error
	walk = func(v reflect.Value, path []string) error {
		for v.Kind() == reflect.Ptr {
			if v.IsNil() {
				return nil
			}
			v = v.Elem()
		}
		if !v.IsValid() || v.Kind() != reflect.Struct {
			return nil
		}

		t := v.Type()
		for i := 0; i < t.NumField(); i++ {
			sf := t.Field(i)
			if sf.PkgPath != "" {
				continue
			}

			iniTag := sf.Tag.Get("ini")
			syncTag := sf.Tag.Get("sync")
			fv := v.Field(i)

			if strings.HasPrefix(strings.ToLower(iniTag), "map:") {
				if syncTag != string(scope) {
					continue
				}
				if fv.Kind() != reflect.Map || fv.IsNil() {
					continue
				}
				keys := fv.MapKeys()
				sort.Slice(keys, func(i, j int) bool {
					return strings.ToLower(keys[i].String()) < strings.ToLower(keys[j].String())
				})
				for _, mk := range keys {
					mv := fv.MapIndex(mk)
					s, err := formatSyncValue(mv)
					if err != nil {
						return fmt.Errorf("%s: %w", strings.Join(append(path, mk.String()), "."), err)
					}
					out = append(out, SyncSetting{
						Path:  strings.Join(append(path, mk.String()), "."),
						Value: s,
					})
				}
				continue
			}

			if iniTag == "" {
				if fv.Kind() == reflect.Struct || (fv.Kind() == reflect.Ptr && fv.Type().Elem().Kind() == reflect.Struct) {
					if err := walk(fv, path); err != nil {
						return err
					}
				}
				continue
			}

			nextPath := append(path, iniTag)
			if syncTag == string(scope) {
				s, err := formatSyncValue(fv)
				if err != nil {
					return fmt.Errorf("%s: %w", strings.Join(nextPath, "."), err)
				}
				out = append(out, SyncSetting{
					Path:  strings.Join(nextPath, "."),
					Value: s,
				})
				continue
			}

			if fv.Kind() == reflect.Struct || (fv.Kind() == reflect.Ptr && fv.Type().Elem().Kind() == reflect.Struct) {
				if err := walk(fv, nextPath); err != nil {
					return err
				}
			}
		}
		return nil
	}

	if err := walk(reflect.ValueOf(cfg).Elem(), nil); err != nil {
		return nil, err
	}

	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, nil
}

// withSyncValue returns settings with the value of path replaced by value
// (settings itself is left as it is).
func withSyncValue(settings []SyncSetting, path, value string) []SyncSetting {
	out := cloneSyncSettings(settings)
	for i := range out {
		if out[i].Path == path {
			out[i].Value = value
		}
	}
	return out
}

func settingsToMap(in []SyncSetting) map[string]string {
	out := make(map[string]string, len(in))
	for _, s := range in {
		out[s.Path] = s.Value
	}
	return out
}

func verifySyncSettings(expected, actual []SyncSetting) []string {
	exp := settingsToMap(expected)
	got := settingsToMap(actual)
	out := make([]string, 0, 8)

	for path, ev := range exp {
		gv, ok := got[path]
		if !ok {
			out = append(out, fmt.Sprintf("%s missing (expected=%s)", path, ev))
			continue
		}
		if gv != ev {
			out = append(out, fmt.Sprintf("%s mismatch (expected=%s actual=%s)", path, ev, gv))
		}
	}
	for path, gv := range got {
		if _, ok := exp[path]; !ok {
			out = append(out, fmt.Sprintf("%s unexpected (actual=%s)", path, gv))
		}
	}

	sort.Strings(out)
	return out
}

func logSyncVerification(prefix string, expected, actual []SyncSetting) {
	issues := verifySyncSettings(expected, actual)
	if len(issues) == 0 {
		log.Printf("%s: OK (%d settings)", prefix, len(expected))
		return
	}
	log.Printf("%s: %d issue(s)", prefix, len(issues))
	for _, issue := range issues {
		log.Printf("%s: %s", prefix, issue)
	}
}

func normalizeRatioKey(w, h int64) string {
	if w == 0 || h == 0 {
		return "invalid"
	}
	if w < 0 {
		w = -w
	}
	if h < 0 {
		h = -h
	}
	gcd := func(a, b int64) int64 {
		for b != 0 {
			a, b = b, a%b
		}
		if a == 0 {
			return 1
		}
		return a
	}
	g := gcd(w, h)
	return fmt.Sprintf("%d:%d", w/g, h/g)
}

func effectiveFightAspectKey(m map[string]string) (string, error) {
	parse := func(path string) (int64, error) {
		v, ok := m[path]
		if !ok {
			return 0, fmt.Errorf("missing %s", path)
		}
		return strconv.ParseInt(strings.TrimSpace(v), 10, 64)
	}

	fw, err := parse("Video.FightAspectWidth")
	if err != nil {
		return "", err
	}
	fh, err := parse("Video.FightAspectHeight")
	if err != nil {
		return "", err
	}

	switch {
	case fw == -1 && fh == -1:
		return "stage", nil
	case fw == 0 && fh == 0:
		gw, err := parse("Video.GameWidth")
		if err != nil {
			return "", err
		}
		gh, err := parse("Video.GameHeight")
		if err != nil {
			return "", err
		}
		return "resolution:" + normalizeRatioKey(gw, gh), nil
	default:
		return "custom:" + normalizeRatioKey(fw, fh), nil
	}
}

func validateStrictCompatibility(local, remote []SyncSetting, replayMode bool) error {
	localMap := settingsToMap(local)
	remoteMap := settingsToMap(remote)
	if len(localMap) != len(remoteMap) {
		return Error("Sync strict config schema mismatch")
	}
	for path := range localMap {
		if _, ok := remoteMap[path]; !ok {
			return Error("Sync strict config schema mismatch")
		}
	}

	ignoreDirect := map[string]bool{
		"Video.GameWidth":         true,
		"Video.GameHeight":        true,
		"Video.FightAspectWidth":  true,
		"Video.FightAspectHeight": true,
	}
	if replayMode {
		ignoreDirect["Netplay.RollbackNetcode"] = true
	}

	for path, lv := range localMap {
		if ignoreDirect[path] {
			continue
		}
		rv, ok := remoteMap[path]
		if !ok {
			continue
		}
		if lv != rv {
			sys.sessionWarning = fmt.Sprintf(
				sys.motif.WarningInfo.Text.Text["config"],
				fmt.Sprintf("%s (local=%s remote=%s)", path, lv, rv),
			)
			return Error(sys.sessionWarning)
		}
	}

	la, lerr := effectiveFightAspectKey(localMap)
	ra, rerr := effectiveFightAspectKey(remoteMap)
	if lerr == nil && rerr == nil && la != ra {
		sys.sessionWarning = fmt.Sprintf(sys.motif.WarningInfo.Text.Text["config"], fmt.Sprintf("effective fight aspect differs (local=%s remote=%s)", la, ra))
		return Error(sys.sessionWarning)
	}

	return nil
}

func validateHostSignature(local, remote []SyncSetting) error {
	localMap := settingsToMap(local)
	remoteMap := settingsToMap(remote)
	if len(localMap) != len(remoteMap) {
		return Error("Sync host config schema mismatch")
	}
	for path := range localMap {
		if _, ok := remoteMap[path]; !ok {
			return Error("Sync host config schema mismatch")
		}
	}
	return nil
}

func applySyncSettings(cfg *Config, settings []SyncSetting, strict bool) error {
	for _, s := range settings {
		if err := SetValue(cfg, s.Path, s.Value); err != nil {
			if strict {
				return fmt.Errorf("%s: %w", s.Path, err)
			}
			log.Printf("Ignoring sync setting %s during best-effort apply: %v", s.Path, err)
		}
	}
	cfg.normalize()
	sys.onSyncConfigChanged()
	return nil
}

func validateContentFingerprint(local, remote string) error {
	if local != "" && remote != "" && local != remote {
		return Error("Content/build mismatch between peers")
	}
	return nil
}

// -----------------------------------------------------------------------------
// System deterministic/session lifecycle
// -----------------------------------------------------------------------------

func (s *System) onSyncConfigChanged() {
	s.rollbackConfig = s.cfg.Netplay.Rollback
	if s.rollback.session != nil {
		s.rollback.session.config = s.cfg.Netplay.Rollback
	}
}

func (s *System) currentContentFingerprint() string {
	if s == nil {
		return ""
	}

	h := sha256.New()
	writeField := func(label, value string) {
		_, _ = h.Write([]byte(label))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write([]byte(value))
		_, _ = h.Write([]byte{0})
	}
	writeFile := func(label, filename string) {
		if strings.TrimSpace(filename) == "" {
			writeField(label+":state", "absent")
			return
		}
		f, err := OpenFile(filename)
		if err != nil {
			log.Printf("Content fingerprint could not open %q: %v", filename, err)
			writeField(label+":state", "open-error")
			return
		}
		defer f.Close()
		if _, err := io.Copy(h, f); err != nil {
			log.Printf("Content fingerprint could not read %q: %v", filename, err)
			writeField(label+":state", "read-error")
			return
		}
		writeField(label+":state", "ok")
	}

	writeField("engine.version", Version)
	writeField("sync.version", strconv.Itoa(int(syncConfigVersion)))

	// These definitions establish the active engine/match environment before
	// rollback starts. Hash their contents rather than their absolute filesystem
	// locations so two installations can agree on identical content.
	writeFile("motif.def", s.motif.Def)
	// The default fight screen and every alternative lifebar the motif lists,
	// whichever one this player chose (Config.Lifebar): the choice only changes
	// drawing, so players with different choices must still agree.
	writeFile("fight_screen.def", s.fightScreen.gameplayDef())
	if base := s.fightScreen.gameplayDef(); base != "" && sameDefPath(base, motifFightDef()) {
		for i, c := range lifebarChoicesFrom(s.motif.Def, base)[1:] {
			writeFile(fmt.Sprintf("fight_screen.alt.%d", i+1), c.Def)
		}
	}

	// The first synchronize() runs right after connecting, before character
	// select, and later syncs reuse the session override. Characters/stages
	// loaded at that moment are leftovers from earlier local play, so hashing
	// them made peers with different histories mismatch while never covering the
	// real match. Hash the roster definition instead.
	writeFile("select.def", s.motif.Files.Select)

	// mugencompat lives in each character's and stage's own .def, which the
	// digest does not cover, and it changes how players push and meet the
	// screen edge, so peers must agree on it. Hash the value of every
	// character and stage named in select.def that sets one, by its path
	// (entries added later by local play are left out, see
	// mugenCompatRosterFrom). Nothing is added when no entry sets one, so the
	// digest of content that does not use the feature is unchanged.
	if roster := s.mugenCompatRoster(); roster != "" {
		writeField("mugencompat", roster)
	}

	// Common FightFX affect the match environment even though no character
	// owns them: those the fight screen loads at startup, and the configured
	// Common.Fx, which the first match loads and which then stay loaded. The
	// configured ones are resolved here as the loader resolves them, so that
	// the digest does not change with a client's first match (a client that
	// has played and one that has not must agree). Character FightFX stay in
	// the map after a match and are left out, like the characters. The paths
	// are sorted, as the map's iteration order is random.
	commonFX := make([]string, 0, len(s.ffx))
	seenFX := make(map[string]struct{}, len(s.ffx))
	addFX := func(filename string) {
		if filename == "" {
			return
		}
		if _, ok := seenFX[filename]; ok {
			return
		}
		seenFX[filename] = struct{}{}
		commonFX = append(commonFX, filename)
	}
	for _, ffx := range s.ffx {
		if ffx != nil && !ffx.isCharFX {
			addFX(ffx.fileName)
		}
	}
	for _, key := range SortedKeys(s.cfg.Common.Fx) {
		for _, v := range s.cfg.Common.Fx[key] {
			_ = LoadFile(&v, []string{s.fightScreen.gameplayDef(), s.motif.Def, "", "data/"}, "", func(filename string) error {
				addFX(filename)
				return nil
			})
		}
	}
	sort.Strings(commonFX)
	for i, filename := range commonFX {
		writeFile(fmt.Sprintf("common.fx.%d", i), filename)
	}

	return hex.EncodeToString(h.Sum(nil))
}

func (s *System) beginSessionOverride(source string, strict, host []SyncSetting, contentFingerprint string) error {
	if s.netplayOverride.Active {
		return nil
	}
	originalHost, err := collectSyncSettings(&s.cfg, syncHost)
	if err != nil {
		return err
	}
	if host, err = sessionHostSettings(originalHost, host); err != nil {
		return err
	}
	if err := applySyncSettings(&s.cfg, host, source == "netplay"); err != nil {
		// A setting that failed leaves none of the session's applied.
		_ = applySyncSettings(&s.cfg, originalHost, false)
		return err
	}
	appliedHost, err := collectSyncSettings(&s.cfg, syncHost)
	if err != nil {
		return err
	}
	s.netplayOverride = SessionConfigOverride{
		Active:       true,
		Source:       source,
		Strict:       cloneSyncSettings(strict),
		OriginalHost: originalHost,
		// The session's host settings as they apply, the common ones included
		// (a replay of the session records them).
		AppliedHost:        cloneSyncSettings(appliedHost),
		SyncVersion:        syncConfigVersion,
		ContentFingerprint: contentFingerprint,
	}
	log.Printf("%s sync config override started: strict=%d host=%d fingerprint=%q",
		strings.Title(source), len(strict), len(host), contentFingerprint)
	// The session's host settings: the host's, and this game's common ones.
	expected := cloneSyncSettings(host)
	for _, st := range originalHost {
		if isCommonSyncPath(st.Path) {
			expected = append(expected, st)
		}
	}
	logSyncVerification(strings.Title(source)+" host override verification", expected, appliedHost)
	return nil
}

// localOnlySyncPaths are host settings (sync:"host", so that the settings
// list, which both games compare, stays the same for every version) that
// this game never takes from a netplay host or a replay file: they are its
// own debug switches. StateLogsEnabled and GgpoLogsEnabled write logs to this
// computer's disk; DesyncTest makes this game check saved states and stop on
// an error in a rollback frame; DesyncTestFrames and DesyncTestAI apply only
// to the offline sync test. None of them changes what is simulated or sent:
// a netplay session compares the checksums of LiveChecksum, which do not
// depend on them, so the two games may differ in them.
var localOnlySyncPaths = map[string]bool{
	"netplay.rollback.statelogsenabled": true,
	"netplay.rollback.ggpologsenabled":  true,
	"netplay.rollback.desynctest":       true,
	"netplay.rollback.desynctestframes": true,
	"netplay.rollback.desynctestai":     true,
}

func isLocalOnlySyncPath(path string) bool {
	return localOnlySyncPaths[strings.ToLower(path)]
}

// sessionHostSettings returns the host settings of a netplay host or a
// replay file that this game applies for the session: only settings this
// game has as host settings, other than its own debug switches
// (localOnlySyncPaths), which keep this game's values. The common files and
// code (Common.*: state, command, animation, constant and FightFX files, Lua
// modules and the Lua code the game runs every frame) are never taken from a
// host or a file, which can come from anyone: they must be the same as this
// game's, or the session does not start.
func sessionHostSettings(local, incoming []SyncSetting) ([]SyncSetting, error) {
	localValues := settingsToMap(local)
	remoteValues := settingsToMap(incoming)
	mismatch := func(path string) error {
		format := sys.motif.WarningInfo.Text.Text["config"]
		if format == "" {
			format = "Netplay/replay startup config mismatch:\n%s"
		}
		sys.sessionWarning = fmt.Sprintf(format, path+" differs")
		return Error(sys.sessionWarning)
	}
	for path := range localValues {
		if _, ok := remoteValues[path]; isCommonSyncPath(path) && !ok {
			return nil, mismatch(path)
		}
	}
	out := make([]SyncSetting, 0, len(incoming))
	for _, st := range incoming {
		lv, ok := localValues[st.Path]
		switch {
		case isCommonSyncPath(st.Path) && (!ok || st.Value != lv):
			return nil, mismatch(st.Path)
		case !ok:
			log.Printf("Ignoring sync setting %s: not a host setting of this game", st.Path)
		case isLocalOnlySyncPath(st.Path):
			// This game's own value stays.
		case !isCommonSyncPath(st.Path):
			out = append(out, st)
		}
	}
	return out, nil
}

// isCommonSyncPath reports whether a sync setting is one of the common files
// and code (Common.*).
func isCommonSyncPath(path string) bool {
	return strings.HasPrefix(strings.ToLower(path), "common.")
}

func (s *System) endSyncSessionOverride() error {
	if !s.netplayOverride.Active {
		return nil
	}
	source := s.netplayOverride.Source
	expected := cloneSyncSettings(s.netplayOverride.OriginalHost)
	if err := applySyncSettings(&s.cfg, s.netplayOverride.OriginalHost, false); err != nil {
		return err
	}
	restoredHost, err := collectSyncSettings(&s.cfg, syncHost)
	if err != nil {
		return err
	}
	logSyncVerification(strings.Title(source)+" host restore verification", expected, restoredHost)
	s.netplayOverride = SessionConfigOverride{}
	return nil
}

func (s *System) currentReplayHeader() *ReplayHeader {
	if !s.netplayOverride.Active {
		return nil
	}
	// Only a session in which a CPU drives a player is format 3: one with a
	// person testing (level 0) plays on older engines too.
	format := replayFormatVersion
	var testAI *NetplayTestAIAgreement
	if s.netplayOverride.TestAI.any() {
		format = replayFormatTestAIVersion
		testAI = s.netplayOverride.TestAI.clone()
	}
	return &ReplayHeader{
		FormatVersion:      format,
		SyncVersion:        s.netplayOverride.SyncVersion,
		Strict:             cloneSyncSettings(s.netplayOverride.Strict),
		Host:               cloneSyncSettings(s.netplayOverride.AppliedHost),
		ContentFingerprint: s.netplayOverride.ContentFingerprint,
		TestAI:             testAI,
	}
}

func (s *System) popSessionWarning() string {
	text := s.sessionWarning
	s.sessionWarning = ""
	return text
}

// Finds a free UDP port for a localhost guest. Best effort: GGPO opens the socket later.
func pickLoopbackRollbackPort(hostPort int) (int, error) {
	for i := 0; i < 10; i++ {
		conn, err := net.ListenUDP("udp4",
			&net.UDPAddr{IP: net.IPv4zero, Port: 0})
		if err != nil {
			return 0, err
		}

		port := conn.LocalAddr().(*net.UDPAddr).Port
		conn.Close()

		if port != hostPort {
			return port, nil
		}
	}
	return 0, fmt.Errorf("could not allocate a distinct UDP port")
}

// rollbackPortBusy reports whether another program holds this game's
// rollback UDP port now. The ports are agreed here but bound when the match
// starts, so a port that another program (or another game on this PC) holds
// would fail only then, after the other game was told to use it. This
// game's own Nakama P2P socket on the port is not another program while it
// is in a match (preMatchSetup uses or releases it then); one left open
// after the match is.
func (s *System) rollbackPortBusy(nc *NetConnection, port int) bool {
	if nc.online {
		return false
	}
	if s.nakama != nil && s.nakama.CurrentMatchID() != "" {
		if p2p := s.nakama.P2P(); p2p != nil && p2p.LocalPort() == port {
			return false
		}
	}
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero, Port: port})
	if err != nil {
		return true
	}
	conn.Close()
	return false
}

// busyHostRollbackPort is the rollback port a host advertises when another
// program holds its port and the guest is remote: the guest then says why,
// rather than that the connection closed. (A host whose Rollback.Port is 0
// sends it too.)
const busyHostRollbackPort = 0

func (s *System) synchronizeNetplayConfig(nc *NetConnection) (*ReplayHeader, error) {
	// The rules for this session (netplay_rules.go); a script's are used
	// once.
	rules, rulesSource, expectServerRules := s.sessionMatchRules(nc)
	s.pendingMatchRules, s.pendingMatchRulesSource = nil, ""
	if s.netplayOverride.Active {
		return s.currentReplayHeader(), nil
	}

	localStrict, err := collectSyncSettings(&s.cfg, syncStrict)
	if err != nil {
		return nil, err
	}
	if nc.online {
		// Both games of a Nakama session use rollback netcode, whatever
		// their options say; the session (and its replays) record that.
		localStrict = withSyncValue(localStrict, "Netplay.RollbackNetcode", "1")
	}
	localHost, err := collectSyncSettings(&s.cfg, syncHost)
	if err != nil {
		return nil, err
	}
	localFingerprint := s.currentContentFingerprint()
	localRollbackPort := s.cfg.Netplay.Rollback.Port
	// Test AI (netplay_testai.go): this game's claim, and the version that
	// says whether this game knows about test AI.
	localTestAI := s.testAIClaim()
	localVersion := handshakeVersion(localTestAI, serverTestAIFor(nc))

	if nc.host && !rules.Empty() {
		// The host sends the session's rules in place of its own options;
		// the guest, of any version, applies them as host settings.
		if localHost, err = rules.hostSettings(&s.cfg); err != nil {
			return nil, err
		}
		log.Printf("Netplay sync config: the %s rules apply: %s", rulesSource, rules)
	}

	// An invalid port is reported below, after the guest's reply.
	if nc.host && nc.rollback && localRollbackPort >= 1 && localRollbackPort <= 65535 &&
		s.rollbackPortBusy(nc, localRollbackPort) {
		// A guest on this PC gets another free port, as the guest does
		// below; a remote guest's forwarding setup expects this one.
		remoteIP := addrIP(nc.conn.RemoteAddr())
		if remoteIP.To4() == nil || !remoteIP.IsLoopback() {
			busyErr := fmt.Errorf("Cannot use UDP port %d for rollback: another program uses it.\nClose that program, or change Rollback.Port.", localRollbackPort)
			// Port 0 tells the guest why (busyHostRollbackPort); its
			// reply is read so that it is not cut off.
			if err := nc.writeJSON(SyncHandshake{
				SyncVersion:        localVersion,
				Strict:             localStrict,
				Host:               localHost,
				RollbackPort:       busyHostRollbackPort,
				ContentFingerprint: localFingerprint,
				TestAI:             localTestAI,
				TestAIKnown:        true,
			}); err == nil {
				var guestPayload SyncHandshake
				_ = nc.readJSON(&guestPayload)
			}
			return nil, busyErr
		}
		busyPort := localRollbackPort
		if localRollbackPort, err = pickLoopbackRollbackPort(busyPort); err != nil {
			return nil, err
		}
		log.Printf("Localhost rollback: UDP port %d is in use, using %d", busyPort, localRollbackPort)
	}

	if nc.host {
		hostPayload := SyncHandshake{
			SyncVersion:        localVersion,
			Strict:             localStrict,
			Host:               localHost,
			RollbackPort:       localRollbackPort,
			ContentFingerprint: localFingerprint,
			TestAI:             localTestAI,
			TestAIKnown:        true,
		}
		log.Printf("Netplay sync config host->peer: sending strict=%d host=%d fingerprint=%q",
			len(localStrict), len(localHost), localFingerprint)
		if err := nc.writeJSON(hostPayload); err != nil {
			return nil, err
		}

		var guestPayload SyncHandshake
		if err := nc.readJSON(&guestPayload); err != nil {
			return nil, err
		}
		log.Printf("Netplay sync config peer->host ack: strict=%d host=%d fingerprint=%q",
			len(guestPayload.Strict), len(guestPayload.Host), guestPayload.ContentFingerprint)
		guestTestAI, guestKnows, err := peerTestAIClaim(guestPayload)
		if err != nil {
			return nil, s.noteTestAIFailure(err)
		}
		testAI, err := s.sessionTestAI(nc, localTestAI, guestTestAI, guestKnows)
		if err != nil {
			return nil, s.noteTestAIFailure(err)
		}
		if err := validateHostSignature(localHost, guestPayload.Host); err != nil {
			return nil, err
		}
		if err := validateStrictCompatibility(localStrict, guestPayload.Strict, false); err != nil {
			return nil, err
		}
		// The peer's common files and code must be this game's (see
		// sessionHostSettings); the peer checks the same.
		if _, err := sessionHostSettings(localHost, guestPayload.Host); err != nil {
			return nil, err
		}
		if err := validateContentFingerprint(localFingerprint, guestPayload.ContentFingerprint); err != nil {
			return nil, err
		}
		if nc.rollback {
			if localRollbackPort < 1 || localRollbackPort > 65535 {
				return nil, fmt.Errorf("invalid local rollback UDP port %d", localRollbackPort)
			}
			if guestPayload.RollbackPort < 1 || guestPayload.RollbackPort > 65535 {
				return nil, fmt.Errorf("peer advertised invalid rollback UDP port %d", guestPayload.RollbackPort)
			}
		}
		if err := s.beginSessionOverride("netplay", localStrict, localHost, localFingerprint); err != nil {
			return nil, err
		}
		s.beginSessionTestAI(testAI)
		if nc.rollback {
			nc.rollbackLocalPort = localRollbackPort
			nc.rollbackRemotePort = guestPayload.RollbackPort
		}
		return s.currentReplayHeader(), nil
	}

	var hostPayload SyncHandshake
	if err := nc.readJSON(&hostPayload); err != nil {
		return nil, err
	}
	log.Printf("Netplay sync config host->peer received: strict=%d host=%d fingerprint=%q",
		len(hostPayload.Strict), len(hostPayload.Host), hostPayload.ContentFingerprint)
	// The host applies the server's ranked rules; the matchmaker pairs only
	// games that do (ranked_gen), so a difference means a changed game,
	// whose rules the set must not be played by: the session does not
	// start (after the reply, so that the host is not left waiting).
	var rankedRulesErr error
	if expectServerRules {
		if diff := rules.differences(&s.cfg, hostPayload.Host); len(diff) > 0 {
			which := "the server's ranked rules"
			if s.rankedSet.IsTournament() {
				which = "the tournament's rules"
			}
			log.Printf("Netplay sync config: the host does not apply %s: %s", which, strings.Join(diff, ", "))
			s.sessionWarning = "The other game does not play by " + which + ":\n" + strings.Join(diff, "\n")
			rankedRulesErr = Error(s.sessionWarning)
		}
	} else if !rules.Empty() {
		// A casual session's rules (a quick match's, a lobby's) that the
		// host does not apply: an older host plays by its own options, as
		// both games then do. For the log only.
		if diff := rules.differences(&s.cfg, hostPayload.Host); len(diff) > 0 {
			log.Printf("Netplay sync config: the host does not apply the %s rules (an older game?): %s", rulesSource, strings.Join(diff, ", "))
		}
	}

	guestPayload := SyncHandshake{
		SyncVersion:        localVersion,
		Strict:             localStrict,
		Host:               localHost,
		RollbackPort:       localRollbackPort,
		ContentFingerprint: localFingerprint,
		TestAI:             localTestAI,
		TestAIKnown:        true,
	}
	sendGuestPayload := func() error {
		log.Printf("Netplay sync config peer->host ack: sending strict=%d host=%d fingerprint=%q",
			len(guestPayload.Strict), len(guestPayload.Host), localFingerprint)
		return nc.writeJSON(guestPayload)
	}

	hostTestAI, hostKnows, verr := peerTestAIClaim(hostPayload)
	if verr != nil {
		if err := sendGuestPayload(); err != nil {
			return nil, err
		}
		return nil, s.noteTestAIFailure(verr)
	}
	// The host decides the same from the same values (after this reply).
	testAI, terr := s.sessionTestAI(nc, hostTestAI, localTestAI, hostKnows)
	if terr != nil {
		if err := sendGuestPayload(); err != nil {
			return nil, err
		}
		return nil, s.noteTestAIFailure(terr)
	}
	if rankedRulesErr != nil {
		if err := sendGuestPayload(); err != nil {
			return nil, err
		}
		return nil, rankedRulesErr
	}
	if err := validateHostSignature(localHost, hostPayload.Host); err != nil {
		if werr := sendGuestPayload(); werr != nil {
			return nil, werr
		}
		return nil, err
	}
	if err := validateStrictCompatibility(localStrict, hostPayload.Strict, false); err != nil {
		if werr := sendGuestPayload(); werr != nil {
			return nil, werr
		}
		return nil, err
	}
	if _, err := sessionHostSettings(localHost, hostPayload.Host); err != nil {
		if werr := sendGuestPayload(); werr != nil {
			return nil, werr
		}
		return nil, err
	}
	if err := validateContentFingerprint(localFingerprint, hostPayload.ContentFingerprint); err != nil {
		if werr := sendGuestPayload(); werr != nil {
			return nil, werr
		}
		return nil, err
	}
	if nc.rollback {
		if localRollbackPort < 1 || localRollbackPort > 65535 {
			if werr := sendGuestPayload(); werr != nil {
				return nil, werr
			}
			return nil, fmt.Errorf("invalid local rollback UDP port %d", localRollbackPort)
		}
		if hostPayload.RollbackPort < 1 || hostPayload.RollbackPort > 65535 {
			if werr := sendGuestPayload(); werr != nil {
				return nil, werr
			}
			if hostPayload.RollbackPort == busyHostRollbackPort {
				return nil, Error("The host cannot use its rollback UDP port: another program on the host's PC uses it,\nor the host's Rollback.Port is not valid.")
			}
			return nil, fmt.Errorf("host advertised invalid rollback UDP port %d", hostPayload.RollbackPort)
		}
		// Only a localhost host or guest uses an automatic port, when its
		// port is busy (or, for the guest, equal to the host's): remote peers
		// keep their forwarding setup.
		// The fork's online sessions run over the Nakama P2P link, whose
		// address is a *net.UDPAddr: a direct connection's is a *net.TCPAddr.
		remoteIP := addrIP(nc.conn.RemoteAddr())
		if remoteIP.To4() != nil && remoteIP.IsLoopback() && (localRollbackPort == hostPayload.RollbackPort || s.rollbackPortBusy(nc, localRollbackPort)) {
			configuredPort := localRollbackPort
			localRollbackPort, err = pickLoopbackRollbackPort(hostPayload.RollbackPort)
			if err != nil {
				return nil, err
			}
			guestPayload.RollbackPort = localRollbackPort
			log.Printf("Localhost rollback: using UDP port %d instead of %d", localRollbackPort, configuredPort)
		}
	}
	if err := s.beginSessionOverride("netplay", hostPayload.Strict, hostPayload.Host, hostPayload.ContentFingerprint); err != nil {
		return nil, err
	}
	s.beginSessionTestAI(testAI)

	if err := sendGuestPayload(); err != nil {
		return nil, err
	}
	if nc.rollback {
		nc.rollbackLocalPort = localRollbackPort
		nc.rollbackRemotePort = hostPayload.RollbackPort
	}

	return s.currentReplayHeader(), nil
}

func (s *System) beginReplaySession(rf *ReplayFile) error {
	if rf == nil {
		return nil
	}
	log.Printf("Replay sync header loaded: strict=%d host=%d fingerprint=%q",
		len(rf.strictSettings), len(rf.hostSettings), rf.contentFingerprint)
	if len(rf.hostSettings) == 0 && len(rf.strictSettings) == 0 {
		log.Printf("Replay sync config: no header settings to apply")
		return nil
	}

	localStrict, err := collectSyncSettings(&s.cfg, syncStrict)
	if err != nil {
		return err
	}
	if err := validateStrictCompatibility(localStrict, rf.strictSettings, true); err != nil {
		log.Printf("Replay strict compatibility check failed: %v", err)
		return err
	}
	log.Printf("Replay strict compatibility check: OK")
	return s.beginSessionOverride("replay", rf.strictSettings, rf.hostSettings, rf.contentFingerprint)
}

// addrIP is the IP of a connection's address, whatever kind it is (TCP for
// a direct connection, UDP for the Nakama P2P link); nil when it has none.
func addrIP(addr net.Addr) net.IP {
	switch a := addr.(type) {
	case *net.TCPAddr:
		return a.IP
	case *net.UDPAddr:
		return a.IP
	case nil:
		return nil
	}
	if host, _, err := net.SplitHostPort(addr.String()); err == nil {
		return net.ParseIP(host)
	}
	return nil
}
