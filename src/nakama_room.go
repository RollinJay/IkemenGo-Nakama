package main

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/ikemen-engine/Ikemen-GO/nakama/hostproto"
	lua "github.com/yuin/gopher-lua"
)

// Rooms: private servers for friends, whom a code lets in from anywhere
// and which need no other server. The program nakama-room, which comes
// with the game, hosts or joins one (nakama/room): WireGuard within that
// program, which can reach the room's game server and nothing else of
// either computer. While the player is in a room its server is in the
// server list, and it is the one in use until they leave it or choose
// another.

const (
	roomServerIDPrefix = "room-"
	roomTextMax        = 48

	roomStarting = "starting" // looking for the room, or starting it
	roomOpen     = "open"     // its server can be played on
	roomWaiting  = "waiting"  // the connection to its host was lost

	roomTypeLobby      = "lobby"
	roomTypeTournament = "tournament"
	roomTypeServer     = "server"
)

// roomState is what the game knows of the room the player is in.
type roomState struct {
	State    string // "" when in none
	Hosting  bool
	Findable bool // hosting: friends elsewhere can find it
	Type     string
	Code     string
	Name     string
	Guests   int
	Problem  string // why it ended, or cannot be found yet
	Slow     string // why others cannot connect to this computer directly (nakama/room's Event.Cause)
	InUse    bool   // its server is the one to play on
	// RelayFull: the shared relay has given all it may this month, so
	// hidden players go a slower way until a community has its own.
	RelayFull bool

	port     int
	match    string // for matches in it (nakama/room's Match)
	key      string
	id       string
	deviceID string
}

// roomEvent is a line of nakama-room's output (nakama/room's Event).
type roomEvent struct {
	Event   string `json:"event"`
	Code    string `json:"code"`
	Address string `json:"address"`
	Match   string `json:"match"`
	Guests  int    `json:"guests"`
	Text    string `json:"text"`
	Cause   string `json:"cause"`
	Info    struct {
		Name string `json:"name"`
		Kind string `json:"kind"`
		Type string `json:"type"`
		Game string `json:"game"`
		Key  string `json:"key"`
	} `json:"info"`
}

type gameRoom struct {
	mu     sync.Mutex
	st     roomState
	game   string
	quit   io.Closer // nakama-room's standard input: it ends when this does
	serial int       // of the program running, to tell an old one's output
}

var currentRoom gameRoom

// stunServer is the room's only STUN server, which gives its players their
// addresses in it (p2pRoomPrefix).
func (st roomState) stunServer() string {
	if roomSTUN := st.match; strings.HasPrefix(roomSTUN, p2pRoomPrefix) {
		return roomSTUN
	}
	return p2pRoomPrefix // no match starts without it
}

func isRoomServerID(id string) bool { return strings.HasPrefix(id, roomServerIDPrefix) }

// roomText is text from another player as it is shown: one line.
func roomText(s string) string {
	s = strings.TrimSpace(strings.Map(func(r rune) rune {
		if !unicode.IsPrint(r) {
			return -1
		}
		return r
	}, s))
	if r := []rune(s); len(r) > roomTextMax {
		s = string(r[:roomTextMax])
	}
	return s
}

// roomProgram is the nakama-room that came with the game: one in its own
// folder or lib folder only.
func roomProgram() (string, error) {
	name := "nakama-room"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	if real, err := filepath.EvalSymlinks(exe); err == nil {
		exe = real
	}
	for _, dir := range []string{"", "lib"} {
		p := filepath.Join(filepath.Dir(exe), dir, name)
		if fi, err := os.Stat(p); err == nil && fi.Mode().IsRegular() {
			return p, nil
		}
	}
	return "", errors.New("the program nakama-room, which makes the rooms, is not in the game's folder")
}

// roomShownPath is there when the player does not hide their address in
// rooms, for less delay.
const roomShownPath = "save/room_show_ip"

func roomHidden() bool {
	_, err := os.Stat(roomShownPath)
	return err != nil
}

func setRoomHidden(hidden bool) error {
	if hidden {
		if err := os.Remove(roomShownPath); !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(roomShownPath), 0o755); err != nil {
		return err
	}
	return os.WriteFile(roomShownPath, []byte("1\n"), 0o644)
}

// roomRelayPath holds the address of the player's own relay (nakama/room's
// RelaySetup), which their rooms and the guests in them use instead of the
// shared one.
const roomRelayPath = "save/room_relay"

// roomRelayTipPath is there when the player said no to being asked to set
// one up.
const roomRelayTipPath = "save/room_relay_tip_off"

func roomRelay() string {
	b, err := os.ReadFile(roomRelayPath)
	url := strings.TrimSpace(string(b))
	if err != nil || !strings.HasPrefix(url, "https://") || len(url) > 300 || strings.ContainsAny(url, " \t") {
		return ""
	}
	return url
}

func setRoomRelay(url string) error {
	if url == "" {
		if err := os.Remove(roomRelayPath); !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	if !strings.HasPrefix(url, "https://") || len(url) > 300 {
		return errors.New("not a relay's address")
	}
	if err := os.MkdirAll(filepath.Dir(roomRelayPath), 0o755); err != nil {
		return err
	}
	return os.WriteFile(roomRelayPath, []byte(url+"\n"), 0o644)
}

func roomRelayTipOff() bool {
	_, err := os.Stat(roomRelayTipPath)
	return err == nil
}

func setRoomRelayTipOff() error {
	if err := os.MkdirAll(filepath.Dir(roomRelayTipPath), 0o755); err != nil {
		return err
	}
	return os.WriteFile(roomRelayTipPath, []byte("1\n"), 0o644)
}

// relaySetupState is how setting up the player's own relay goes.
type relaySetupState struct {
	State   string // "", "working", "asking", "done" or "failed"
	Text    string // what is being done, or why it failed
	URL     string
	Ready   bool // it answers already
	OldKeys int  // asking: whether to remove this many keys that it no longer uses
}

var relaySetup struct {
	mu     sync.Mutex
	st     relaySetupState
	answer io.WriteCloser // nakama-room's standard input
}

// answerRelaySetup tells nakama-room whether to remove the relay's old keys.
func answerRelaySetup(remove bool) error {
	relaySetup.mu.Lock()
	defer relaySetup.mu.Unlock()
	if relaySetup.st.State != "asking" || relaySetup.answer == nil {
		return errors.New("nothing is asked")
	}
	answer := "keep\n"
	if remove {
		answer = "remove\n"
	}
	_, err := io.WriteString(relaySetup.answer, answer)
	_ = relaySetup.answer.Close()
	relaySetup.answer = nil
	relaySetup.st.State = "working"
	return err
}

func currentRelaySetup() relaySetupState {
	relaySetup.mu.Lock()
	defer relaySetup.mu.Unlock()
	return relaySetup.st
}

// startRelaySetup has nakama-room put a relay on the player's Cloudflare
// account, with their API token, which goes to it alone.
func startRelaySetup(token string) error {
	token = strings.TrimSpace(token)
	if token == "" || len(token) > 400 || strings.ContainsAny(token, " \t\r\n") {
		return errors.New("that is not a Cloudflare API token")
	}
	program, err := roomProgram()
	if err != nil {
		return err
	}
	relaySetup.mu.Lock()
	if relaySetup.st.State == "working" || relaySetup.st.State == "asking" {
		relaySetup.mu.Unlock()
		return errors.New("it is being set up already")
	}
	relaySetup.st = relaySetupState{State: "working", Text: "Starting"}
	relaySetup.mu.Unlock()
	cmd := exec.Command(program, "relay")
	cmd.Stderr = os.Stderr
	hideConsole(cmd)
	in, err := cmd.StdinPipe()
	var out io.ReadCloser
	if err == nil {
		out, err = cmd.StdoutPipe()
	}
	if err == nil {
		err = cmd.Start()
	}
	if err == nil {
		// Kept open for the answer, if it asks.
		_, err = io.WriteString(in, token+"\n")
	}
	if err != nil {
		if in != nil {
			_ = in.Close()
		}
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
		relaySetup.mu.Lock()
		relaySetup.st = relaySetupState{State: "failed", Text: err.Error()}
		relaySetup.mu.Unlock()
		return err
	}
	relaySetup.mu.Lock()
	relaySetup.answer = in
	relaySetup.mu.Unlock()
	SafeGo(func() {
		st := readRelaySetup(out, func(st relaySetupState) {
			relaySetup.mu.Lock()
			relaySetup.st = st
			if st.State == "asking" && st.OldKeys == 0 && relaySetup.answer != nil {
				// Left unanswered: the keys are kept.
				_ = relaySetup.answer.Close()
				relaySetup.answer = nil
				relaySetup.st.State = "working"
			}
			relaySetup.mu.Unlock()
			roomChanged()
		})
		relaySetup.mu.Lock()
		if relaySetup.answer != nil {
			_ = relaySetup.answer.Close()
			relaySetup.answer = nil
		}
		relaySetup.mu.Unlock()
		_ = cmd.Wait()
		if st.State != "done" && st.State != "failed" {
			st = relaySetupState{State: "failed", Text: "The setup ended early."}
		}
		if st.State == "done" {
			if err := setRoomRelay(st.URL); err != nil {
				st = relaySetupState{State: "failed", Text: err.Error()}
			}
		}
		relaySetup.mu.Lock()
		relaySetup.st = st
		relaySetup.mu.Unlock()
		roomChanged()
	})
	return nil
}

// readRelaySetup reads what nakama-room relay prints, and tells each
// change; it returns the last.
func readRelaySetup(out io.Reader, changed func(relaySetupState)) relaySetupState {
	st := relaySetupState{State: "working"}
	lines := bufio.NewScanner(out)
	lines.Buffer(nil, 64*1024)
	for lines.Scan() {
		var e struct {
			Event string `json:"event"`
			Text  string `json:"text"`
			URL   string `json:"url"`
			Ready bool   `json:"ready"`
			Ask   string `json:"ask"`
			Count int    `json:"count"`
		}
		if json.Unmarshal(lines.Bytes(), &e) != nil {
			continue
		}
		switch e.Event {
		case "step":
			st.State, st.OldKeys = "working", 0
			st.Text = roomText(e.Text)
		case "ask":
			st.State, st.OldKeys = "asking", e.Count
			if e.Ask != "old_keys" || e.Count <= 0 || e.Count > 1000 {
				st.OldKeys = 0 // not a question for the player
			}
		case "failed":
			st = relaySetupState{State: "failed", Text: strings.TrimSpace(e.Text)}
		case "done":
			if !strings.HasPrefix(e.URL, "https://") || len(e.URL) > 300 {
				st = relaySetupState{State: "failed", Text: "Cloudflare gave no address."}
				break
			}
			st = relaySetupState{State: "done", URL: e.URL, Ready: e.Ready}
		default:
			continue
		}
		changed(st)
	}
	return st
}

// cloudflarePages are the pages that a player who sets up a relay needs.
var cloudflarePages = map[string]string{
	"signup": "https://dash.cloudflare.com/sign-up",
	"tokens": "https://dash.cloudflare.com/profile/api-tokens",
}

// openWebPage opens one of them in the player's web browser.
func openWebPage(url string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	case "darwin":
		cmd = exec.Command("open", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	SafeGo(func() { _ = cmd.Wait() })
	return nil
}

func (r *gameRoom) state() roomState {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.st
}

// host opens a room.
func (r *gameRoom) host(name, kind, game string) error {
	if name = roomText(name); name == "" {
		name = "Room"
	}
	return r.start(roomState{State: roomStarting, Hosting: true, Name: name, Type: kind}, game,
		"host", "-kind=ikemen", "-name="+name, "-type="+kind, "-game="+game)
}

// join goes into the room of a code.
func (r *gameRoom) join(code, game string) error {
	if code = strings.TrimSpace(code); code == "" || strings.HasPrefix(code, "-") || len(code) > 300 {
		return errors.New("a room code has 16 letters and digits, such as ABCD-EFGH-JKMN-PQRS")
	}
	return r.start(roomState{State: roomStarting, Code: code}, game, "join", code)
}

func (r *gameRoom) start(st roomState, game string, args ...string) error {
	program, err := roomProgram()
	if err != nil {
		return err
	}
	r.leave()
	if !roomHidden() {
		args = append(args, "-hide=false")
	}
	if url := roomRelay(); url != "" {
		args = append(args, "-turn="+url)
	}
	cmd := exec.Command(program, args...)
	cmd.Stderr = os.Stderr
	hideConsole(cmd)
	in, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	r.mu.Lock()
	r.serial++
	serial := r.serial
	r.st, r.game, r.quit = st, game, in
	r.mu.Unlock()
	SafeGo(func() {
		lines := bufio.NewScanner(out)
		lines.Buffer(nil, 64*1024)
		for lines.Scan() {
			var e roomEvent
			if json.Unmarshal(lines.Bytes(), &e) == nil {
				r.event(serial, e)
			}
		}
		_, _ = io.Copy(io.Discard, out)
		_ = cmd.Wait()
		r.end(serial, "The room ended.")
	})
	roomChanged()
	return nil
}

// leave leaves the room, or closes it.
func (r *gameRoom) leave() {
	r.mu.Lock()
	serial := r.serial
	r.mu.Unlock()
	r.end(serial, "")
}

// end is the end of the room; problem is why, "" for the player's wish.
func (r *gameRoom) end(serial int, problem string) {
	r.mu.Lock()
	if r.serial != serial {
		r.mu.Unlock()
		return
	}
	r.serial++
	old := r.st
	if problem != "" && old.Problem != "" && old.State == roomStarting {
		problem = old.Problem
	}
	if r.quit != nil {
		_ = r.quit.Close()
		r.quit = nil
	}
	r.st = roomState{Problem: problem}
	r.mu.Unlock()
	if old.State == "" {
		return
	}
	roomChanged()
	// A connection to the room's server ends with it.
	if old.port != 0 {
		select {
		case sys.mainThreadTask <- func() {
			if sys.nakama != nil && sys.nakama.IsConnected() {
				if host, port := sys.nakama.hostPort(); host == "127.0.0.1" && port == old.port {
					sys.nakama.Disconnect()
				}
			}
		}:
		default:
		}
	}
}

func (r *gameRoom) event(serial int, e roomEvent) {
	r.mu.Lock()
	if r.serial != serial {
		r.mu.Unlock()
		return
	}
	st := &r.st
	fail := ""
	switch e.Event {
	case "hosting", "ready":
		// What a room says of itself comes from its host.
		_, portText, _ := net.SplitHostPort(e.Address)
		port, err := strconv.Atoi(portText)
		switch {
		case err != nil || port < 1 || port > 65535 || validAddedKey(e.Info.Key) != nil:
			fail = "The room's server cannot be used."
		case e.Info.Kind != "ikemen":
			fail = "That room is for another program."
		case e.Info.Game != r.game:
			fail = "That room is for another game: " + roomText(e.Info.Game)
		}
		if fail != "" {
			break
		}
		if st.Hosting {
			st.Code = e.Code
		}
		st.Name, st.Type = roomText(e.Info.Name), e.Info.Type
		if st.Type != roomTypeLobby && st.Type != roomTypeTournament {
			st.Type = roomTypeServer
		}
		st.port, st.match, st.key, st.Problem = port, e.Match, e.Info.Key, ""
		if st.id == "" {
			// The room's address is this computer's, so the player's
			// account in it goes with its code: they come back as
			// themselves, and their account elsewhere stays theirs.
			sum := sha256.Sum256([]byte(roomCodeKey(st.Code)))
			st.id = roomServerIDPrefix + hex.EncodeToString(sum[:16])
			install, err := loadOrCreateNakamaDeviceID()
			if err != nil {
				fail = err.Error()
				break
			}
			st.deviceID = deriveNakamaDeviceID(install, st.id, 1)
			st.InUse = true
		}
		st.State = roomOpen
	case "found":
		st.Findable, st.Problem = true, ""
	case "unfound":
		st.Findable = false
		st.Problem = "Still looking for the room..."
		if st.Hosting {
			st.Problem = "Friends elsewhere cannot find the room yet. Those on your network can."
		}
	case "guest", "left":
		st.Guests = e.Guests
	case "slow":
		st.Slow = slowCause(e.Cause)
	case "relay":
		st.RelayFull = e.Cause == "full"
	case "lost":
		st.State = roomWaiting
	case "failed":
		fail = roomText(e.Text)
	}
	r.mu.Unlock()
	if fail != "" {
		log.Printf("Room: %s", fail)
		r.end(serial, fail)
		return
	}
	roomChanged()
}

// roomCodeKey is a code without what players may write differently.
func roomCodeKey(code string) string {
	code, _, _ = strings.Cut(code, "@")
	return strings.NewReplacer("-", "", " ", "", "O", "0", "I", "1", "L", "1").Replace(strings.ToUpper(code))
}

func roomChanged() {
	if serverDirNotify != nil {
		serverDirNotify()
	}
}

// use sets whether the room's server is the one to play on; false when
// there is none.
func (r *gameRoom) use(on bool) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.st.InUse = on && r.st.port != 0
	return r.st.port != 0
}

// roomCandidate is the room's server for the server list, and whether it
// is the one in use. It counts as one that the player added.
func (d *serverDirectory) roomCandidate() (c serverCandidate, inUse, ok bool) {
	st := currentRoom.state()
	if st.port == 0 {
		return c, false, false
	}
	def := d.shippedDefault()
	return serverCandidate{Profile: NakamaServerProfile{
		ID: st.id, Name: st.Name, Host: "127.0.0.1", Port: st.port, ServerKey: st.key,
		Status: true, Game: def.Game, Build: def.Build,
		STUNServers:   []string{st.stunServer()},
		DeviceID:      st.deviceID,
		DeviceIDScope: hostproto.DeviceIDScopeServer,
	}, Source: serverSourceAdded}, st.InUse, true
}

// nakamaRoomInit adds the rooms' functions to the nakama table:
//
//	room() -> {state, hosting, findable, type, code, name, guests, problem,
//	    slow, in_use, id}; state is "" (in none), "starting", "open" or "waiting"
//	hostRoom({name, type}) -> true, or nil and the error; type is "lobby",
//	    "tournament" or "server"
//	joinRoom(code) -> true, or nil and the error
//	copyRoomCode() -> whether the room's code is now on the clipboard
//	leaveRoom()
//	roomHidden([hidden]) -> whether the next room hides this computer's
//	    address from the others in it (as usual), which adds delay
//	roomRelay([url]) -> the player's own relay, or "" for the shared one
//	    (url "" stops using it)
//	relayTipOff([true]) -> whether the player said no to being asked to set
//	    one up
//	setUpRelay(token) -> true, or nil and the error: puts a relay on the
//	    player's Cloudflare account with their API token (nakama/room's
//	    RelaySetup); it becomes theirs when it is done
//	relaySetup() -> {state ("", "working", "asking", "done", "failed"), text,
//	    url, ready, old_keys}: "asking" whether to remove old_keys keys that
//	    the relay, set up again, no longer uses
//	relayOldKeys(remove) -> true, or nil and the error: answers it
//	openCloudflare(page) -> whether "signup" or "tokens" opened in the web
//	    browser
//
// Changes come as "servers" events.
func nakamaRoomInit(l *lua.LState, api *lua.LTable, dir func() *serverDirectory) {
	runBeforeLuaExit(l, func() {
		currentRoom.leave()
		time.Sleep(100 * time.Millisecond) // it says goodbye
	})
	result := func(l *lua.LState, err error) int {
		if err != nil {
			l.Push(lua.LNil)
			l.Push(lua.LString(err.Error()))
			return 2
		}
		l.Push(lua.LTrue)
		return 1
	}
	game := func() (string, error) {
		d := dir()
		if d == nil {
			return "", fmt.Errorf("the game has no %s", defaultNakamaProfilePath)
		}
		return roomText(d.shippedDefault().Game), nil
	}
	api.RawSetString("room", l.NewFunction(func(l *lua.LState) int {
		st := currentRoom.state()
		t := l.NewTable()
		t.RawSetString("state", lua.LString(st.State))
		t.RawSetString("hosting", lua.LBool(st.Hosting))
		t.RawSetString("findable", lua.LBool(st.Findable))
		t.RawSetString("type", lua.LString(st.Type))
		t.RawSetString("code", lua.LString(st.Code))
		t.RawSetString("name", lua.LString(st.Name))
		t.RawSetString("guests", lua.LNumber(st.Guests))
		t.RawSetString("slow", lua.LString(st.Slow))
		t.RawSetString("problem", lua.LString(st.Problem))
		t.RawSetString("in_use", lua.LBool(st.InUse))
		t.RawSetString("id", lua.LString(st.id))
		t.RawSetString("relay_full", lua.LBool(st.RelayFull))
		l.Push(t)
		return 1
	}))
	api.RawSetString("hostRoom", l.NewFunction(func(l *lua.LState) int {
		g, err := game()
		if err == nil {
			t, _ := l.Get(1).(*lua.LTable)
			if t == nil {
				t = l.NewTable()
			}
			kind := luaStringField(t, "type", roomTypeServer)
			if kind != roomTypeLobby && kind != roomTypeTournament {
				kind = roomTypeServer
			}
			err = currentRoom.host(luaStringField(t, "name", ""), kind, g)
		}
		return result(l, err)
	}))
	api.RawSetString("joinRoom", l.NewFunction(func(l *lua.LState) int {
		g, err := game()
		if err == nil {
			err = currentRoom.join(optionalLuaString(l, 1, ""), g)
		}
		return result(l, err)
	}))
	api.RawSetString("copyRoomCode", l.NewFunction(func(l *lua.LState) int {
		code := currentRoom.state().Code
		l.Push(lua.LBool(code != "" && sys.window != nil && sys.window.SetClipboardString(code)))
		return 1
	}))
	api.RawSetString("roomHidden", l.NewFunction(func(l *lua.LState) int {
		if l.GetTop() >= 1 {
			if err := setRoomHidden(l.ToBool(1)); err != nil {
				log.Printf("Room: %v", err)
			}
		}
		l.Push(lua.LBool(roomHidden()))
		return 1
	}))
	api.RawSetString("roomRelay", l.NewFunction(func(l *lua.LState) int {
		if l.GetTop() >= 1 {
			if err := setRoomRelay(l.ToString(1)); err != nil {
				log.Printf("Room: %v", err)
			}
		}
		l.Push(lua.LString(roomRelay()))
		return 1
	}))
	api.RawSetString("relayTipOff", l.NewFunction(func(l *lua.LState) int {
		if l.GetTop() >= 1 && l.ToBool(1) {
			if err := setRoomRelayTipOff(); err != nil {
				log.Printf("Room: %v", err)
			}
		}
		l.Push(lua.LBool(roomRelayTipOff()))
		return 1
	}))
	api.RawSetString("setUpRelay", l.NewFunction(func(l *lua.LState) int {
		return result(l, startRelaySetup(optionalLuaString(l, 1, "")))
	}))
	api.RawSetString("relaySetup", l.NewFunction(func(l *lua.LState) int {
		st := currentRelaySetup()
		t := l.NewTable()
		t.RawSetString("state", lua.LString(st.State))
		t.RawSetString("text", lua.LString(st.Text))
		t.RawSetString("url", lua.LString(st.URL))
		t.RawSetString("ready", lua.LBool(st.Ready))
		t.RawSetString("old_keys", lua.LNumber(st.OldKeys))
		l.Push(t)
		return 1
	}))
	api.RawSetString("relayOldKeys", l.NewFunction(func(l *lua.LState) int {
		return result(l, answerRelaySetup(l.ToBool(1)))
	}))
	api.RawSetString("openCloudflare", l.NewFunction(func(l *lua.LState) int {
		url, ok := cloudflarePages[l.ToString(1)]
		l.Push(lua.LBool(ok && openWebPage(url) == nil))
		return 1
	}))
	api.RawSetString("leaveRoom", l.NewFunction(func(*lua.LState) int {
		currentRoom.leave()
		return 0
	}))
}
